// Package httpapi is the worker's small internal HTTP server.
//
//	GET  /healthz     → 200 {"status":"ok","numbers":[...]} (for the Docker healthcheck)
//	POST /admin/pair  → pair a new number; body {"phone":"0812..."} for a pair
//	                    code, or {} to print a QR code in the log.
//
// Not meant for the internet: bind it to the Docker network / localhost.
// /admin/pair needs "Authorization: Bearer <WA_ADMIN_TOKEN>", or comes from
// localhost when no token is set.
package httpapi

import (
	"crypto/subtle"
	"encoding/json"
	"net"
	"net/http"
	"strings"

	"github.com/yusufardbill/wa-notifier-jobs/internal/worker"
)

type Pairer interface {
	Pair(phone string) (worker.PairResult, error)
	Health() []worker.NumberHealth
}

func Handler(w Pairer, adminToken string) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(rw http.ResponseWriter, _ *http.Request) {
		writeJSON(rw, http.StatusOK, map[string]any{"status": "ok", "numbers": w.Health()})
	})
	mux.HandleFunc("POST /admin/pair", func(rw http.ResponseWriter, r *http.Request) {
		if !allowed(r, adminToken) {
			writeJSON(rw, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
			return
		}
		var body struct {
			Phone string `json:"phone"`
		}
		_ = json.NewDecoder(http.MaxBytesReader(rw, r.Body, 4096)).Decode(&body)
		result, err := w.Pair(body.Phone)
		if err != nil {
			writeJSON(rw, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(rw, http.StatusOK, result)
	})
	return mux
}

func allowed(r *http.Request, token string) bool {
	if token != "" {
		got := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		return subtle.ConstantTimeCompare([]byte(got), []byte(token)) == 1
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return false
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func writeJSON(rw http.ResponseWriter, status int, v any) {
	rw.Header().Set("Content-Type", "application/json")
	rw.WriteHeader(status)
	_ = json.NewEncoder(rw).Encode(v)
}
