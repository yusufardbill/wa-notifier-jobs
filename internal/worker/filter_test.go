package worker

import (
	"context"
	"errors"
	"testing"
	"time"

	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"

	"github.com/yusufardbill/wa-notifier-jobs/internal/config"
)

func dm(user string) types.MessageInfo {
	jid := types.NewJID(user, types.DefaultUserServer)
	return types.MessageInfo{MessageSource: types.MessageSource{Chat: jid, Sender: jid}}
}

func TestSkip(t *testing.T) {
	group := dm("628111")
	group.IsGroup = true
	own := dm("628111")
	own.IsFromMe = true
	status := dm("628111")
	status.Chat = types.StatusBroadcastJID
	news := dm("628111")
	news.Chat = types.NewJID("1", types.NewsletterServer)

	cases := map[string]struct {
		info types.MessageInfo
		text string
		skip bool
	}{
		"dm text":    {dm("628111"), "cek", false},
		"group":      {group, "cek", true},
		"own":        {own, "cek", true},
		"status":     {status, "cek", true},
		"newsletter": {news, "cek", true},
		"no text":    {dm("628111"), "  ", true},
	}
	for name, c := range cases {
		if got := Skip(c.info, c.text) != ""; got != c.skip {
			t.Errorf("%s: skip=%v want %v", name, got, c.skip)
		}
	}
}

func TestText(t *testing.T) {
	if Text(&waE2E.Message{Conversation: proto.String(" cek ")}) != "cek" {
		t.Error("conversation")
	}
	ext := &waE2E.Message{ExtendedTextMessage: &waE2E.ExtendedTextMessage{Text: proto.String("DAFTAR 123456")}}
	if Text(ext) != "DAFTAR 123456" {
		t.Error("extended text")
	}
	btn := &waE2E.Message{ButtonsResponseMessage: &waE2E.ButtonsResponseMessage{
		Response: &waE2E.ButtonsResponseMessage_SelectedDisplayText{SelectedDisplayText: "Cek status"},
	}}
	if Text(btn) != "Cek status" {
		t.Error("button")
	}
	if Text(&waE2E.Message{ImageMessage: &waE2E.ImageMessage{}}) != "" {
		t.Error("image has no text")
	}
	if Text(nil) != "" {
		t.Error("nil")
	}
}

type fakeLIDs struct {
	pn  types.JID
	err error
}

func (f fakeLIDs) GetPNForLID(context.Context, types.JID) (types.JID, error) { return f.pn, f.err }

func TestSenderPhone(t *testing.T) {
	ctx := context.Background()
	if got := SenderPhone(ctx, dm("6281234"), nil); got != "6281234" {
		t.Errorf("plain number: %q", got)
	}
	lid := types.MessageInfo{MessageSource: types.MessageSource{Sender: types.NewJID("999", types.HiddenUserServer)}}
	withAlt := lid
	withAlt.SenderAlt = types.NewJID("6285555", types.DefaultUserServer)
	if got := SenderPhone(ctx, withAlt, nil); got != "6285555" {
		t.Errorf("SenderAlt: %q", got)
	}
	if got := SenderPhone(ctx, lid, fakeLIDs{pn: types.NewJID("6287777", types.DefaultUserServer)}); got != "6287777" {
		t.Errorf("LID map: %q", got)
	}
	if got := SenderPhone(ctx, lid, fakeLIDs{err: errors.New("none")}); got != "" {
		t.Errorf("unknown LID must be empty, got %q", got)
	}
}

func TestStatusFromEvent(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	cases := []struct {
		evt    any
		status string
	}{
		{&events.Connected{}, "aman"},
		{&events.LoggedOut{Reason: events.ConnectFailureLoggedOut}, "logout"},
		{&events.LoggedOut{Reason: events.ConnectFailureUnknownLogout}, "diblokir"},
		{&events.LoggedOut{Reason: events.ConnectFailureMainDeviceGone}, "diblokir"},
		{&events.ConnectFailure{Reason: events.ConnectFailureTempBanned}, "terbatas"},
		{&events.ConnectFailure{Reason: events.ConnectFailureUnknownLogout}, "diblokir"},
		{&events.TemporaryBan{Code: events.TempBanSentToTooManyPeople, Expire: time.Hour}, "terbatas"},
		{&events.NotifyAccountReachoutTimelock{IsActive: true}, "terbatas"},
		{&events.NotifyAccountReachoutTimelock{IsActive: false}, "aman"},
		{&events.ClientOutdated{}, "terbatas"},
		{&events.StreamReplaced{}, "terbatas"},
	}
	for _, c := range cases {
		r, ok := StatusFromEvent(c.evt, now)
		if !ok || r.Status != c.status {
			t.Errorf("%T: got %q ok=%v, want %q", c.evt, r.Status, ok, c.status)
		}
	}
	r, _ := StatusFromEvent(&events.TemporaryBan{Expire: time.Hour}, now)
	if !r.Until.Equal(now.Add(time.Hour)) {
		t.Errorf("ban until %v", r.Until)
	}
	if _, ok := StatusFromEvent(&events.Message{}, now); ok {
		t.Error("a message says nothing about health")
	}
	if _, ok := StatusFromEvent(&events.ConnectFailure{Reason: events.ConnectFailureServiceUnavailable}, now); ok {
		t.Error("server trouble is not the number's fault")
	}
}

func TestTypingTime(t *testing.T) {
	cfg := config.Config{TypingPerChar: 40 * time.Millisecond, TypingMin: time.Second, TypingMax: 5 * time.Second}
	if TypingTime(cfg, "ok") != time.Second {
		t.Error("short reply types at least 1s")
	}
	if TypingTime(cfg, string(make([]rune, 50))) != 2*time.Second {
		t.Error("50 chars = 2s")
	}
	if TypingTime(cfg, string(make([]rune, 1000))) != 5*time.Second {
		t.Error("long reply capped at 5s")
	}
}

func TestBetween(t *testing.T) {
	for range 100 {
		d := between(time.Second, 8*time.Second)
		if d < time.Second || d >= 8*time.Second {
			t.Fatalf("delay %v outside 1–8s", d)
		}
	}
}

func TestNormalizePhone(t *testing.T) {
	for in, want := range map[string]string{"0812-3456-7890": "6281234567890", "+62 812 3456 7890": "6281234567890", "81234567890": "6281234567890"} {
		if got, err := NormalizePhone(in); err != nil || got != want {
			t.Errorf("%s: %s %v", in, got, err)
		}
	}
	if _, err := NormalizePhone("+1 555 0100"); err == nil {
		t.Error("foreign number accepted")
	}
}
