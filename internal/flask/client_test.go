package flask

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// Same value app/webhooks/internal_wa.py:sign produces in CekServis.
func TestSignMatchesCekServis(t *testing.T) {
	got := Sign("test-worker-secret", "1700000000", []byte(`{"message_id":"m1","text":"cek"}`))
	want := "756159e103a2ba926a50cbce4b89e85a546c37893e9119ca3555a34a10d6e15f"
	if got != want {
		t.Fatalf("signature %s, want %s", got, want)
	}
}

func TestInboundSignsAndReadsReply(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if r.Header.Get("X-NK-Signature") != Sign("s", r.Header.Get("X-NK-Timestamp"), body) {
			w.WriteHeader(401)
			return
		}
		var in Inbound
		_ = json.Unmarshal(body, &in)
		if in.FromPhone != nil {
			t.Errorf("from_phone should be null, got %v", *in.FromPhone)
		}
		_, _ = w.Write([]byte(`{"reply":"halo"}`))
	}))
	defer srv.Close()
	c := New(srv.URL, "s", time.Second)
	reply, err := c.Inbound(context.Background(), Inbound{MessageID: "m1", ToPhone: "62899", Text: "cek"})
	if err != nil || reply != "halo" {
		t.Fatalf("reply %q err %v", reply, err)
	}
}

func TestNullReplyIsEmpty(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"reply":null}`))
	}))
	defer srv.Close()
	reply, err := New(srv.URL, "s", time.Second).Inbound(context.Background(), Inbound{MessageID: "m"})
	if err != nil || reply != "" {
		t.Fatalf("reply %q err %v", reply, err)
	}
}

func TestRetriesServerErrorsButNotRejections(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls++
		if calls == 1 {
			w.WriteHeader(502)
			return
		}
		_, _ = w.Write([]byte(`{"reply":"ok"}`))
	}))
	defer srv.Close()
	c := New(srv.URL, "s", time.Second)
	if reply, err := c.Inbound(context.Background(), Inbound{MessageID: "m"}); err != nil || reply != "ok" || calls != 2 {
		t.Fatalf("reply %q err %v calls %d", reply, err, calls)
	}

	calls = 0
	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls++
		w.WriteHeader(401)
	}))
	defer bad.Close()
	_, err := New(bad.URL, "s", time.Second).Inbound(context.Background(), Inbound{MessageID: "m"})
	if !errors.Is(err, ErrRejected) || calls != 1 {
		t.Fatalf("err %v calls %d", err, calls)
	}
}
