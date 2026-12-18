package channel

import (
	"bufio"
	"encoding/json"
	"errors"
	"io"
	"net/http"
)

const MaxFrameBytes = 2 * 1024 * 1024

// ErrNoWebhookPlugin indicates no live webhook-capable plugin is registered for the adapter.
var ErrNoWebhookPlugin = errors.New("no active webhook plugin for adapter")

// Frame is one newline-delimited JSON envelope exchanged between Bridge and a stdio channel plugin.
type Frame struct {
	Type string `json:"type"` // ready, inbound, send, ack, nack, http, http_res, log

	ID         string            `json:"id,omitempty"`
	OutboxID   string            `json:"outbox_id,omitempty"`
	Adapter    string            `json:"adapter,omitempty"`
	Channel    string            `json:"channel,omitempty"`
	Thread     string            `json:"thread,omitempty"`
	UserID     string            `json:"user_id,omitempty"`
	UserName   string            `json:"user_name,omitempty"`
	Text       string            `json:"text,omitempty"`
	EventID    string            `json:"event_id,omitempty"`
	ReplyTo    string            `json:"reply_to,omitempty"`
	Meta       map[string]string `json:"meta,omitempty"`
	RetryAfter float64           `json:"retry_after,omitempty"`
	Error      string            `json:"error,omitempty"`

	// HTTP webhook forwarding fields (http / http_res)
	Method  string            `json:"method,omitempty"`
	Path    string            `json:"path,omitempty"`
	Query   string            `json:"query,omitempty"`
	Headers map[string]string `json:"headers,omitempty"`
	Body    string            `json:"body,omitempty"`
	Status  int               `json:"status,omitempty"`
}

// HTTPWebhookRequest is an inbound platform webhook forwarded to a plugin.
type HTTPWebhookRequest struct {
	Method  string
	Path    string
	Query   string
	Headers map[string]string
	Body    string
}

// HTTPWebhookResponse is the synchronous HTTP response returned by a webhook plugin.
type HTTPWebhookResponse struct {
	Status  int
	Headers map[string]string
	Body    string
}

// EncodeFrame writes f as one JSON line terminated by '\n'.
func EncodeFrame(w io.Writer, f Frame) error {
	raw, err := json.Marshal(f)
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	_, err = w.Write(raw)
	return err
}

// NewScanner returns an NDJSON line scanner with a 2 MiB max frame size.
func NewScanner(r io.Reader) *bufio.Scanner {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64*1024), MaxFrameBytes)
	return sc
}

// FlattenHeaders normalizes incoming HTTP headers into a lowercase single-value map.
func FlattenHeaders(h http.Header) map[string]string {
	out := make(map[string]string, len(h))
	for k, vals := range h {
		if len(vals) > 0 {
			out[k] = vals[0]
		}
	}
	return out
}
