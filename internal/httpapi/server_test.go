package httpapi

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/yusufardbill/wa-notifier-jobs/internal/worker"
)

type fake struct{ phone string }

func (f *fake) Pair(phone string) (worker.PairResult, error) {
	f.phone = phone
	return worker.PairResult{Code: "ABCD-EFGH", Message: "ok"}, nil
}
func (f *fake) Health() []worker.NumberHealth { return nil }

func TestPairNeedsToken(t *testing.T) {
	f := &fake{}
	h := Handler(f, "secret")
	req := httptest.NewRequest("POST", "/admin/pair", strings.NewReader(`{"phone":"0812"}`))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("no token: %d", rec.Code)
	}
	req = httptest.NewRequest("POST", "/admin/pair", strings.NewReader(`{"phone":"0812"}`))
	req.Header.Set("Authorization", "Bearer secret")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "ABCD-EFGH") || f.phone != "0812" {
		t.Fatalf("with token: %d %s", rec.Code, rec.Body)
	}
}

func TestPairWithoutTokenOnlyFromLocalhost(t *testing.T) {
	h := Handler(&fake{}, "")
	req := httptest.NewRequest("POST", "/admin/pair", strings.NewReader(`{}`))
	req.RemoteAddr = "10.0.0.5:1234"
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("remote: %d", rec.Code)
	}
	req.RemoteAddr = "127.0.0.1:1234"
	req.Body = http.NoBody
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("local: %d", rec.Code)
	}
}

func TestHealthz(t *testing.T) {
	rec := httptest.NewRecorder()
	Handler(&fake{}, "").ServeHTTP(rec, httptest.NewRequest("GET", "/healthz", nil))
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"ok"`) {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
}
