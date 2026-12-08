package worker

import (
	"context"
	"fmt"
	"strings"
	"time"

	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
)

// MaxText caps what is forwarded to NotaKilat.
const MaxText = 2000

// Skip reports why a message is not forwarded ("" = forward it).
// Only one-to-one text or button replies from other people are handled
// (ADR 0012 §3): no groups, status, broadcast, newsletters or own messages.
func Skip(info types.MessageInfo, text string) string {
	switch {
	case info.IsFromMe:
		return "own message"
	case info.IsGroup:
		return "group"
	case info.Chat.Server == types.BroadcastServer:
		return "status/broadcast"
	case info.Chat.Server == types.NewsletterServer:
		return "newsletter"
	case strings.TrimSpace(text) == "":
		return "not text"
	}
	return ""
}

// Text pulls the user-visible text out of a message: plain text, a link
// preview text, or the label of a tapped button / list row.
func Text(msg *waE2E.Message) string {
	if msg == nil {
		return ""
	}
	var text string
	switch {
	case msg.GetConversation() != "":
		text = msg.GetConversation()
	case msg.GetExtendedTextMessage().GetText() != "":
		text = msg.GetExtendedTextMessage().GetText()
	case msg.GetButtonsResponseMessage().GetSelectedDisplayText() != "":
		text = msg.GetButtonsResponseMessage().GetSelectedDisplayText()
	case msg.GetTemplateButtonReplyMessage().GetSelectedDisplayText() != "":
		text = msg.GetTemplateButtonReplyMessage().GetSelectedDisplayText()
	case msg.GetListResponseMessage().GetTitle() != "":
		text = msg.GetListResponseMessage().GetTitle()
	}
	text = strings.TrimSpace(text)
	if len(text) > MaxText {
		text = text[:MaxText]
	}
	return text
}

// LIDResolver maps a hidden-user id (LID) to the phone-number JID.
type LIDResolver interface {
	GetPNForLID(ctx context.Context, lid types.JID) (types.JID, error)
}

// SenderPhone is the sender's phone number in digits ("6281234567890"), or ""
// when only a LID is known (ADR 0012 §4). Codes and *cek* are never matched
// against a LID: NotaKilat answers "Kirim dari WhatsApp yang nomornya terdaftar".
func SenderPhone(ctx context.Context, info types.MessageInfo, lids LIDResolver) string {
	if info.Sender.Server == types.DefaultUserServer && info.Sender.User != "" {
		return info.Sender.User
	}
	if info.SenderAlt.Server == types.DefaultUserServer && info.SenderAlt.User != "" {
		return info.SenderAlt.User
	}
	if info.Sender.Server == types.HiddenUserServer && lids != nil {
		pn, err := lids.GetPNForLID(ctx, info.Sender.ToNonAD())
		if err == nil && pn.Server == types.DefaultUserServer && pn.User != "" {
			return pn.User
		}
	}
	return ""
}

// StatusReport is what a whatsmeow event says about a number's health.
type StatusReport struct {
	Status string // aman | terbatas | diblokir | logout
	Detail string
	Until  time.Time
}

// StatusFromEvent maps whatsmeow events to the number status NotaKilat keeps
// (ADR 0012 §6). WhatsApp has no "is this number safe" API, so the status is
// inferred from these signals. ok=false: the event says nothing about health.
func StatusFromEvent(evt any, now time.Time) (StatusReport, bool) {
	switch e := evt.(type) {
	case *events.Connected:
		return StatusReport{Status: "aman"}, true
	case *events.LoggedOut:
		switch e.Reason {
		case events.ConnectFailureMainDeviceGone, events.ConnectFailureUnknownLogout:
			// 403 "LOCKED" / 406 "BANNED" in the WhatsApp web code.
			return StatusReport{Status: "diblokir", Detail: "LoggedOut " + e.Reason.String()}, true
		}
		return StatusReport{Status: "logout", Detail: "LoggedOut " + e.Reason.String()}, true
	case *events.TemporaryBan:
		r := StatusReport{Status: "terbatas", Detail: fmt.Sprintf("TemporaryBan kode %d", int(e.Code))}
		if e.Expire > 0 {
			r.Until = now.Add(e.Expire)
		}
		return r, true
	case *events.ConnectFailure:
		switch {
		case e.Reason == events.ConnectFailureTempBanned:
			return StatusReport{Status: "terbatas", Detail: "ConnectFailure " + e.Reason.String()}, true
		case e.Reason == events.ConnectFailureMainDeviceGone || e.Reason == events.ConnectFailureUnknownLogout:
			return StatusReport{Status: "diblokir", Detail: "ConnectFailure " + e.Reason.String()}, true
		case e.Reason == events.ConnectFailureLoggedOut:
			return StatusReport{Status: "logout", Detail: "ConnectFailure " + e.Reason.String()}, true
		}
	case *events.NotifyAccountReachoutTimelock:
		if !e.IsActive {
			return StatusReport{Status: "aman"}, true
		}
		r := StatusReport{Status: "terbatas", Detail: "Dibatasi menghubungi nomor baru (" + e.EnforcementType + ")"}
		if !e.TimeEnforcementEnds.IsZero() {
			r.Until = e.TimeEnforcementEnds.Time
		}
		return r, true
	case *events.ClientOutdated:
		return StatusReport{Status: "terbatas", Detail: "ClientOutdated: update whatsmeow lalu deploy ulang worker"}, true
	case *events.StreamReplaced:
		return StatusReport{Status: "terbatas", Detail: "StreamReplaced: ada worker lain yang memakai sesi ini"}, true
	}
	return StatusReport{}, false
}
