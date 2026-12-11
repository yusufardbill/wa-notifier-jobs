// Package flask talks to the CekServis web app over its signed internal API.
//
// Every request carries X-NK-Timestamp (unix seconds) and X-NK-Signature =
// hex(HMAC-SHA256(secret, timestamp + raw body)). CekServis refuses a wrong
// signature or a clock skew above 60 seconds, so keep the VPS clock in sync.
// "NK" is the historical name (NotaKilat); the headers stay as they are
// because the web app checks them.
package flask

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"time"
)

// Sign returns the signature CekServis expects for body at timestamp ts.
func Sign(secret, ts string, body []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(ts))
	mac.Write(body)
	return hex.EncodeToString(mac.Sum(nil))
}

type Client struct {
	BaseURL string
	Secret  string
	HTTP    *http.Client
	// Retries for network errors and 5xx. CekServis dedups messages by id.
	Retries int
	Now     func() time.Time
}

func New(baseURL, secret string, timeout time.Duration) *Client {
	return &Client{BaseURL: baseURL, Secret: secret, HTTP: &http.Client{Timeout: timeout}, Retries: 3, Now: time.Now}
}

// ErrRejected is a 4xx from CekServis: retrying will not help.
var ErrRejected = errors.New("ditolak CekServis")

func (c *Client) post(ctx context.Context, path string, payload, out any) error {
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	var last error
	for attempt := 0; attempt <= c.Retries; attempt++ {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(time.Duration(attempt*attempt) * time.Second):
			}
		}
		ts := strconv.FormatInt(c.Now().Unix(), 10)
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.BaseURL+path, bytes.NewReader(body))
		if err != nil {
			return err
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-NK-Timestamp", ts)
		req.Header.Set("X-NK-Signature", Sign(c.Secret, ts, body))
		resp, err := c.HTTP.Do(req)
		if err != nil {
			last = err
			continue
		}
		data, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		resp.Body.Close()
		if resp.StatusCode >= 500 {
			last = fmt.Errorf("%s: HTTP %d", path, resp.StatusCode)
			continue
		}
		if resp.StatusCode >= 400 {
			return fmt.Errorf("%w: %s HTTP %d %s", ErrRejected, path, resp.StatusCode, bytes.TrimSpace(data))
		}
		if out != nil {
			if err := json.Unmarshal(data, out); err != nil {
				return fmt.Errorf("%s: %w", path, err)
			}
		}
		return nil
	}
	return last
}

type Inbound struct {
	MessageID string  `json:"message_id"`
	FromPhone *string `json:"from_phone"` // nil: sender number unknown (LID without mapping)
	ToPhone   string  `json:"to_phone"`
	Text      string  `json:"text"`
	Timestamp int64   `json:"timestamp"`
}

// Inbound hands one message to CekServis and returns the reply ("" = none).
func (c *Client) Inbound(ctx context.Context, msg Inbound) (string, error) {
	var out struct {
		Reply *string `json:"reply"`
	}
	if err := c.post(ctx, "/internal/wa/inbound", msg, &out); err != nil {
		return "", err
	}
	if out.Reply == nil {
		return "", nil
	}
	return *out.Reply, nil
}

type Status struct {
	Phone  string `json:"phone"`
	Status string `json:"status"` // aman | terbatas | diblokir | logout
	Detail string `json:"detail,omitempty"`
	Until  int64  `json:"until,omitempty"` // unix seconds, 0 = unknown
}

func (c *Client) Status(ctx context.Context, s Status) error {
	return c.post(ctx, "/internal/wa/status", s, nil)
}

type Heartbeat struct {
	Phone       string `json:"phone"`
	Connected   bool   `json:"connected"`
	SentHour    int    `json:"sent_hour"`
	FailedHour  int    `json:"failed_hour"`
	LastConnect int64  `json:"last_connect,omitempty"`
}

type HeartbeatReply struct {
	Status string `json:"status"`
	Role   string `json:"role"`
}

func (c *Client) Heartbeat(ctx context.Context, h Heartbeat) (HeartbeatReply, error) {
	var out HeartbeatReply
	err := c.post(ctx, "/internal/wa/heartbeat", h, &out)
	return out, err
}

// Register tells CekServis a number was just paired; it joins as standby.
func (c *Client) Register(ctx context.Context, phone, label string) error {
	return c.post(ctx, "/internal/wa/register", map[string]string{"phone": phone, "label": label}, nil)
}
