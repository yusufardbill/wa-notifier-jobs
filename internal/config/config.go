// Package config reads the worker settings from the environment.
package config

import (
	"errors"
	"os"
	"strconv"
	"strings"
	"time"
)

type Config struct {
	// Base URL of the CekServis web app, e.g. https://cekservis.shaziadev.id.
	AppURL string
	// Shared secret for the HMAC on every /internal/wa/* call. Same value as
	// WA_WORKER_SECRET in CekServis.
	Secret string
	// whatsmeow session store. Default: SQLite file in /app/data.
	StoreDialect string
	StoreDSN     string
	// Internal HTTP port: /healthz and /admin/pair. Never expose publicly.
	HTTPAddr string
	// Token for /admin/pair. Empty: only requests from localhost are allowed.
	AdminToken string
	// Human-like reply timing (ADR 0012 §5).
	ReplyDelayMin time.Duration
	ReplyDelayMax time.Duration
	TypingPerChar time.Duration
	TypingMin     time.Duration
	TypingMax     time.Duration
	// How often each number reports to CekServis.
	HeartbeatEvery time.Duration
	// Waiting for CekServis to answer one message (the AI may take a while).
	InboundTimeout time.Duration
	LogLevel       string
	// Name shown on the phone under "Perangkat tertaut".
	DeviceName string
}

func env(key, def string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return def
}

func seconds(key string, def float64) time.Duration {
	v, err := strconv.ParseFloat(env(key, ""), 64)
	if err != nil {
		v = def
	}
	return time.Duration(v * float64(time.Second))
}

// Load reads the environment. Missing required values are an error.
func Load() (Config, error) {
	c := Config{
		AppURL:         strings.TrimRight(env("APP_URL", ""), "/"),
		Secret:         env("WA_WORKER_SECRET", ""),
		StoreDialect:   env("WA_STORE_DIALECT", "sqlite3"),
		StoreDSN:       env("WA_STORE_DSN", "file:/app/data/whatsmeow.db?_foreign_keys=on&_busy_timeout=5000"),
		HTTPAddr:       env("HTTP_ADDR", ":8080"),
		AdminToken:     env("WA_ADMIN_TOKEN", ""),
		ReplyDelayMin:  seconds("REPLY_DELAY_MIN", 1),
		ReplyDelayMax:  seconds("REPLY_DELAY_MAX", 8),
		TypingPerChar:  seconds("TYPING_PER_CHAR", 0.04),
		TypingMin:      seconds("TYPING_MIN", 1),
		TypingMax:      seconds("TYPING_MAX", 5),
		HeartbeatEvery: seconds("HEARTBEAT_SECONDS", 60),
		InboundTimeout: seconds("INBOUND_TIMEOUT", 30),
		LogLevel:       env("LOG_LEVEL", "INFO"),
		DeviceName:     env("DEVICE_NAME", "CekServis"),
	}
	var missing []string
	if c.AppURL == "" {
		missing = append(missing, "APP_URL")
	}
	if c.Secret == "" {
		missing = append(missing, "WA_WORKER_SECRET")
	}
	if len(missing) > 0 {
		return c, errors.New("env wajib belum diisi: " + strings.Join(missing, ", "))
	}
	if c.ReplyDelayMax < c.ReplyDelayMin {
		c.ReplyDelayMax = c.ReplyDelayMin
	}
	return c, nil
}
