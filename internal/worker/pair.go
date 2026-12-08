package worker

import (
	"context"
	"errors"
	"fmt"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/mdp/qrterminal/v3"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/types/events"
)

// PairTimeout is how long a pairing waits for the phone.
const PairTimeout = 3 * time.Minute

var digits = regexp.MustCompile(`\D`)

// NormalizePhone turns 0812-3456-7890 / +62 812... into 6281234567890.
func NormalizePhone(raw string) (string, error) {
	d := digits.ReplaceAllString(raw, "")
	switch {
	case strings.HasPrefix(d, "62"):
	case strings.HasPrefix(d, "0"):
		d = "62" + d[1:]
	case strings.HasPrefix(d, "8"):
		d = "62" + d
	default:
		return "", fmt.Errorf("nomor %q bukan nomor Indonesia", raw)
	}
	if len(d) < 10 || len(d) > 15 {
		return "", fmt.Errorf("nomor %q tidak valid", raw)
	}
	return d, nil
}

// PairResult is what /admin/pair returns.
type PairResult struct {
	Code    string `json:"code,omitempty"`
	Message string `json:"message"`
}

// Pair links a new number. With a phone it returns an 8-character pair code
// to type on that phone (WhatsApp > Perangkat tertaut > Tautkan dengan nomor
// telepon). Without a phone it prints QR codes to the log to scan instead.
// Success is finished in the background: the number is connected and
// registered with NotaKilat as standby ("cadangan"/"siaga").
func (m *Manager) Pair(phone string) (PairResult, error) {
	if !m.pairing.TryLock() {
		return PairResult{}, errors.New("pairing lain sedang berjalan, tunggu selesai")
	}
	unlock := sync.OnceFunc(m.pairing.Unlock)

	if phone != "" {
		var err error
		if phone, err = NormalizePhone(phone); err != nil {
			unlock()
			return PairResult{}, err
		}
		m.mu.RLock()
		_, exists := m.numbers[phone]
		m.mu.RUnlock()
		if exists {
			unlock()
			return PairResult{}, fmt.Errorf("nomor %s sudah tertaut", phone)
		}
	}

	ctx, cancel := context.WithTimeout(m.rootCtx, PairTimeout)
	device := m.store.NewDevice()
	client := whatsmeow.NewClient(device, m.waLog.Sub("pair"))
	var n *Number
	var nMu sync.Mutex
	client.AddEventHandler(func(evt any) {
		if ok, isPair := evt.(*events.PairSuccess); isPair {
			nMu.Lock()
			n = &Number{Phone: ok.ID.User, Client: client, hourStart: time.Now(), queues: map[string]chan *events.Message{}}
			nMu.Unlock()
			return
		}
		nMu.Lock()
		current := n
		nMu.Unlock()
		if current != nil {
			m.handle(current, evt)
		}
	})

	qrChan, err := client.GetQRChannel(ctx)
	if err != nil {
		cancel()
		unlock()
		return PairResult{}, err
	}
	if err := client.Connect(); err != nil {
		cancel()
		unlock()
		return PairResult{}, err
	}

	// Wait for the first QR code: the socket is ready for pairing then.
	first, ok := <-qrChan
	if !ok || first.Event != whatsmeow.QRChannelEventCode {
		client.Disconnect()
		cancel()
		unlock()
		return PairResult{}, fmt.Errorf("tidak bisa mulai pairing: %s", first.Event)
	}

	result := PairResult{}
	if phone != "" {
		code, err := client.PairPhone(ctx, phone, true, whatsmeow.PairClientChrome, "Chrome (Linux)")
		if err != nil {
			client.Disconnect()
			cancel()
			unlock()
			return PairResult{}, fmt.Errorf("pair code gagal: %w", err)
		}
		result.Code = code
		result.Message = "Di HP " + phone + ": WhatsApp > Perangkat tertaut > Tautkan perangkat > Tautkan dengan nomor telepon, lalu masukkan kode ini. Berlaku ±3 menit."
		m.log.Info("pair code dibuat", "phone", phone)
	} else {
		printQR(first.Code)
		result.Message = "QR tampil di log worker (docker logs -f). Scan dari HP: WhatsApp > Perangkat tertaut > Tautkan perangkat."
	}

	go func() {
		defer cancel()
		defer unlock()
		for item := range qrChan {
			switch {
			case item.Event == whatsmeow.QRChannelEventCode:
				if phone == "" {
					printQR(item.Code)
				}
			case item == whatsmeow.QRChannelSuccess:
				m.finishPair(client, &nMu, &n)
				return
			default:
				m.log.Error("pairing gagal", "event", item.Event, "err", item.Error)
				client.Disconnect()
				return
			}
		}
	}()
	return result, nil
}

func (m *Manager) finishPair(client *whatsmeow.Client, nMu *sync.Mutex, np **Number) {
	nMu.Lock()
	n := *np
	nMu.Unlock()
	if n == nil {
		m.log.Error("pairing sukses tanpa nomor")
		return
	}
	client.EnableAutoReconnect = true
	m.mu.Lock()
	m.numbers[n.Phone] = n
	m.mu.Unlock()
	m.log.Info("nomor tertaut", "phone", n.Phone)
	ctx, cancel := context.WithTimeout(m.rootCtx, 30*time.Second)
	defer cancel()
	if err := m.app.Register(ctx, n.Phone, ""); err != nil {
		m.log.Error("daftar nomor ke NotaKilat gagal (akan dicoba lagi lewat heartbeat)", "phone", n.Phone, "err", err)
	}
}

func printQR(code string) {
	fmt.Fprintln(os.Stdout, "==== Scan QR ini dari WhatsApp > Perangkat tertaut ====")
	qrterminal.GenerateHalfBlock(code, qrterminal.L, os.Stdout)
}
