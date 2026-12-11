// Package worker holds every paired WhatsApp number in one process
// (ADR 0012). It only transports: each incoming message goes to CekServis,
// and the reply CekServis returns is sent back like a person would (wait,
// read, type, send). It never starts a conversation.
package worker

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"sync"
	"time"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/store/sqlstore"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	waLog "go.mau.fi/whatsmeow/util/log"
	"google.golang.org/protobuf/proto"

	"github.com/yusufardbill/wa-notifier-jobs/internal/config"
	"github.com/yusufardbill/wa-notifier-jobs/internal/flask"
)

// Number is one paired WhatsApp number and its connection.
type Number struct {
	Phone  string // digits, e.g. 6289900000002
	Client *whatsmeow.Client

	mu        sync.Mutex
	hourStart time.Time
	sent      int
	failed    int
	queues    map[string]chan *events.Message // one per chat: replies stay in order
	removed   bool
}

func (n *Number) countSend(ok bool) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if time.Since(n.hourStart) > time.Hour {
		n.hourStart, n.sent, n.failed = time.Now(), 0, 0
	}
	n.sent++
	if !ok {
		n.failed++
	}
}

func (n *Number) counts() (int, int) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if time.Since(n.hourStart) > time.Hour {
		n.hourStart, n.sent, n.failed = time.Now(), 0, 0
	}
	return n.sent, n.failed
}

// Manager owns the session store and all numbers.
type Manager struct {
	cfg       config.Config
	store     *sqlstore.Container
	app       *flask.Client
	log       *slog.Logger
	waLog     waLog.Logger
	rootCtx   context.Context
	mu        sync.RWMutex
	numbers   map[string]*Number
	pairing   sync.Mutex
	pairState map[string]string
}

func New(ctx context.Context, cfg config.Config, log *slog.Logger) (*Manager, error) {
	wlog := waLog.Stdout("whatsmeow", cfg.LogLevel, false)
	container, err := sqlstore.New(ctx, cfg.StoreDialect, cfg.StoreDSN, wlog.Sub("store"))
	if err != nil {
		return nil, fmt.Errorf("buka penyimpanan sesi: %w", err)
	}
	store.DeviceProps.Os = proto.String(cfg.DeviceName)
	return &Manager{
		cfg:       cfg,
		store:     container,
		app:       flask.New(cfg.AppURL, cfg.Secret, cfg.InboundTimeout+5*time.Second),
		log:       log,
		waLog:     wlog,
		rootCtx:   ctx,
		numbers:   map[string]*Number{},
		pairState: map[string]string{},
	}, nil
}

// Start connects every paired number found in the session store.
func (m *Manager) Start(ctx context.Context) error {
	devices, err := m.store.GetAllDevices(ctx)
	if err != nil {
		return err
	}
	if len(devices) == 0 {
		m.log.Warn("belum ada nomor yang dipasangkan; jalankan: wa-worker pair <nomor>")
	}
	for _, device := range devices {
		if device.ID == nil {
			continue
		}
		if err := m.attach(device); err != nil {
			m.log.Error("gagal menyambung nomor", "phone", device.ID.User, "err", err)
		}
	}
	go m.heartbeatLoop(ctx)
	return nil
}

func (m *Manager) attach(device *store.Device) error {
	client := whatsmeow.NewClient(device, m.waLog.Sub(device.ID.User))
	client.EnableAutoReconnect = true
	n := &Number{Phone: device.ID.User, Client: client, hourStart: time.Now(), queues: map[string]chan *events.Message{}}
	client.AddEventHandler(func(evt any) { m.handle(n, evt) })
	m.mu.Lock()
	m.numbers[n.Phone] = n
	m.mu.Unlock()
	m.log.Info("menyambung", "phone", n.Phone)
	return client.Connect()
}

// Stop disconnects every number (SIGTERM).
func (m *Manager) Stop() {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, n := range m.numbers {
		n.Client.Disconnect()
	}
}

func (m *Manager) handle(n *Number, evt any) {
	if report, ok := StatusFromEvent(evt, time.Now()); ok {
		m.reportStatus(n, report)
	}
	switch e := evt.(type) {
	case *events.Message:
		m.enqueue(n, e)
	case *events.LoggedOut:
		// whatsmeow deleted the session; this number needs pairing again.
		m.mu.Lock()
		n.removed = true
		delete(m.numbers, n.Phone)
		m.mu.Unlock()
		m.log.Error("nomor ter-logout, pasangkan ulang", "phone", n.Phone, "reason", e.Reason.String())
	}
}

func (m *Manager) reportStatus(n *Number, r StatusReport) {
	if r.Status != "aman" {
		m.log.Warn("status nomor", "phone", n.Phone, "status", r.Status, "detail", r.Detail)
	}
	s := flask.Status{Phone: n.Phone, Status: r.Status, Detail: r.Detail}
	if !r.Until.IsZero() {
		s.Until = r.Until.Unix()
	}
	go func() {
		ctx, cancel := context.WithTimeout(m.rootCtx, 30*time.Second)
		defer cancel()
		if err := m.app.Status(ctx, s); err != nil {
			m.log.Error("lapor status gagal", "phone", n.Phone, "err", err)
		}
	}()
}

// enqueue keeps one goroutine per chat, so replies to one person stay in
// order and never run in parallel (ADR 0012 §5).
func (m *Manager) enqueue(n *Number, e *events.Message) {
	text := Text(e.Message)
	if reason := Skip(e.Info, text); reason != "" {
		m.log.Debug("dilewati", "phone", n.Phone, "reason", reason)
		return
	}
	key := e.Info.Chat.String()
	n.mu.Lock()
	queue, ok := n.queues[key]
	if !ok {
		queue = make(chan *events.Message, 20)
		n.queues[key] = queue
		go m.drain(n, key, queue)
	}
	n.mu.Unlock()
	select {
	case queue <- e:
	default:
		m.log.Warn("antrean chat penuh, pesan dilewati", "phone", n.Phone)
	}
}

func (m *Manager) drain(n *Number, key string, queue chan *events.Message) {
	idle := time.NewTimer(10 * time.Minute)
	defer idle.Stop()
	for {
		select {
		case e := <-queue:
			m.process(n, e)
			idle.Reset(10 * time.Minute)
		case <-idle.C:
			n.mu.Lock()
			if len(queue) == 0 {
				delete(n.queues, key)
				n.mu.Unlock()
				return
			}
			n.mu.Unlock()
			idle.Reset(time.Minute)
		case <-m.rootCtx.Done():
			return
		}
	}
}

func (m *Manager) process(n *Number, e *events.Message) {
	ctx, cancel := context.WithTimeout(m.rootCtx, m.cfg.InboundTimeout+2*time.Minute)
	defer cancel()

	msg := flask.Inbound{
		MessageID: e.Info.ID,
		ToPhone:   n.Phone,
		Text:      Text(e.Message),
		Timestamp: e.Info.Timestamp.Unix(),
	}
	if phone := SenderPhone(ctx, e.Info, m.store.LIDMap); phone != "" {
		msg.FromPhone = &phone
	}
	// CekServis handles the message right away (a DAFTAR code is recorded
	// before any delay); only the reply waits.
	reply, err := m.app.Inbound(ctx, msg)
	if err != nil {
		m.log.Error("teruskan pesan gagal", "phone", n.Phone, "err", err)
		return
	}
	if reply == "" {
		return
	}
	m.replyLikeAPerson(ctx, n, e, reply)
}

func between(lo, hi time.Duration) time.Duration {
	if hi <= lo {
		return lo
	}
	return lo + time.Duration(rand.Int64N(int64(hi-lo)))
}

// TypingTime is how long "mengetik..." shows for a reply of this length.
func TypingTime(cfg config.Config, reply string) time.Duration {
	d := time.Duration(len([]rune(reply))) * cfg.TypingPerChar
	return min(max(d, cfg.TypingMin), cfg.TypingMax)
}

func sleep(ctx context.Context, d time.Duration) bool {
	select {
	case <-ctx.Done():
		return false
	case <-time.After(d):
		return true
	}
}

func (m *Manager) replyLikeAPerson(ctx context.Context, n *Number, e *events.Message, reply string) {
	cli := n.Client
	chat := e.Info.Chat
	if !sleep(ctx, between(m.cfg.ReplyDelayMin, m.cfg.ReplyDelayMax)) {
		return
	}
	if err := cli.MarkRead(ctx, []types.MessageID{e.Info.ID}, time.Now(), chat, e.Info.Sender); err != nil {
		m.log.Debug("tandai dibaca gagal", "err", err)
	}
	_ = cli.SendPresence(ctx, types.PresenceAvailable)
	_ = cli.SendChatPresence(ctx, chat, types.ChatPresenceComposing, types.ChatPresenceMediaText)
	sleep(ctx, TypingTime(m.cfg, reply))
	_ = cli.SendChatPresence(ctx, chat, types.ChatPresencePaused, types.ChatPresenceMediaText)

	_, err := cli.SendMessage(ctx, chat, &waE2E.Message{Conversation: proto.String(reply)})
	n.countSend(err == nil)
	if err != nil {
		m.log.Error("kirim balasan gagal", "phone", n.Phone, "err", err)
	}
}

func (m *Manager) heartbeatLoop(ctx context.Context) {
	ticker := time.NewTicker(m.cfg.HeartbeatEvery)
	defer ticker.Stop()
	m.heartbeatAll(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			m.heartbeatAll(ctx)
		}
	}
}

func (m *Manager) heartbeatAll(ctx context.Context) {
	for _, n := range m.Numbers() {
		sent, failed := n.counts()
		hb := flask.Heartbeat{
			Phone:      n.Phone,
			Connected:  n.Client.IsConnected() && n.Client.IsLoggedIn(),
			SentHour:   sent,
			FailedHour: failed,
		}
		if !n.Client.LastSuccessfulConnect.IsZero() {
			hb.LastConnect = n.Client.LastSuccessfulConnect.Unix()
		}
		hctx, cancel := context.WithTimeout(ctx, 20*time.Second)
		reply, err := m.app.Heartbeat(hctx, hb)
		cancel()
		if errors.Is(err, flask.ErrRejected) {
			// Unknown to CekServis (e.g. database reset): register it again.
			_ = m.app.Register(ctx, n.Phone, "")
			continue
		}
		if err != nil {
			m.log.Error("heartbeat gagal", "phone", n.Phone, "err", err)
			continue
		}
		m.log.Debug("heartbeat", "phone", n.Phone, "role", reply.Role, "status", reply.Status)
	}
}

// Numbers is a snapshot of the connected numbers.
func (m *Manager) Numbers() []*Number {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]*Number, 0, len(m.numbers))
	for _, n := range m.numbers {
		out = append(out, n)
	}
	return out
}

// NumberHealth is one line of /healthz.
type NumberHealth struct {
	Phone     string `json:"phone"`
	Connected bool   `json:"connected"`
	LoggedIn  bool   `json:"logged_in"`
	SentHour  int    `json:"sent_hour"`
	Failed    int    `json:"failed_hour"`
}

func (m *Manager) Health() []NumberHealth {
	out := []NumberHealth{}
	for _, n := range m.Numbers() {
		sent, failed := n.counts()
		out = append(out, NumberHealth{n.Phone, n.Client.IsConnected(), n.Client.IsLoggedIn(), sent, failed})
	}
	return out
}
