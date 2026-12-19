package web

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/samhvw8/termctl/internal/harness"
	"github.com/samhvw8/termctl/internal/term"
)

func (s *Server) handleChannelsList(w http.ResponseWriter, r *http.Request, _ string) {
	adapter := r.URL.Query().Get("adapter")
	st := s.cp.Channels()
	d, err := st.Read()
	if err != nil {
		writeTermError(w, err)
		return
	}
	threads, err := st.ListThreads(adapter)
	if err != nil {
		writeTermError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"default_target": d.DefaultTarget,
		"routes":         d.Routes,
		"threads":        threads,
	})
}

func (s *Server) handleChannelInbound(w http.ResponseWriter, r *http.Request, _ string) {
	var req harness.InboundEvent
	if err := decodeJSON(w, r, &req); err != nil {
		writeTermError(w, err)
		return
	}
	th, dedup, err := s.cp.DeliverInboundChannel(req)
	if err != nil {
		writeTermError(w, err)
		return
	}
	if !dedup {
		_, _ = s.cp.FlushPendingChannelNotices()
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"thread":       th,
		"deduplicated": dedup,
	})
}

func (s *Server) handleChannelOutboxList(w http.ResponseWriter, r *http.Request, _ string) {
	q := r.URL.Query()
	items, err := s.cp.Channels().ListOutbox(q.Get("adapter"), q.Get("status"))
	if err != nil {
		writeTermError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (s *Server) handleChannelOutboxClaim(w http.ResponseWriter, r *http.Request, _ string) {
	var req struct {
		Adapter  string  `json:"adapter"`
		PID      int     `json:"pid"`
		LeaseSec float64 `json:"lease_sec"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		writeTermError(w, err)
		return
	}
	it, err := s.cp.Channels().ClaimNextOutbound(req.Adapter, req.PID, req.LeaseSec)
	if err != nil {
		writeTermError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"item": it})
}

func (s *Server) channelsStamp() string {
	if st, err := os.Stat(filepath.Join(s.cp.Root, "channels.json")); err == nil {
		return fmt.Sprintf("%d:%d", st.ModTime().UnixNano(), st.Size())
	}
	return ""
}

func (s *Server) hasPendingOutbox(adapter string) bool {
	items, err := s.cp.Channels().ListOutbox(adapter, "pending")
	return err == nil && len(items) > 0
}

func (s *Server) handleChannelOutboxStream(w http.ResponseWriter, r *http.Request, _ string) {
	fl, ok := w.(http.Flusher)
	if !ok {
		writeError(w, http.StatusInternalServerError, "streaming unsupported")
		return
	}
	adapter := r.URL.Query().Get("adapter")
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	_, _ = fmt.Fprint(w, "event: ready\ndata: {}\n\n")
	if s.hasPendingOutbox(adapter) {
		_, _ = fmt.Fprintf(w, "event: outbox\ndata: {\"adapter\":%q,\"ts\":%d}\n\n", adapter, time.Now().Unix())
	}
	fl.Flush()

	last := s.channelsStamp()
	poll := time.NewTicker(350 * time.Millisecond)
	keep := time.NewTicker(15 * time.Second)
	defer poll.Stop()
	defer keep.Stop()

	for {
		select {
		case <-r.Context().Done():
			return
		case <-poll.C:
			cur := s.channelsStamp()
			if cur != last {
				last = cur
				if s.hasPendingOutbox(adapter) {
					_, _ = fmt.Fprintf(w, "event: outbox\ndata: {\"adapter\":%q,\"ts\":%d}\n\n", adapter, time.Now().Unix())
					fl.Flush()
				}
			}
		case <-keep.C:
			_, _ = fmt.Fprint(w, ": keepalive\n\n")
			fl.Flush()
		}
	}
}

func (s *Server) handleChannelOutboxAck(w http.ResponseWriter, r *http.Request, _ string) {
	id := r.PathValue("id")
	var req struct {
		ClaimSeq uint64 `json:"claim_seq"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		writeTermError(w, err)
		return
	}
	var (
		it  *harness.OutboxItem
		err error
	)
	if req.ClaimSeq > 0 {
		it, err = s.cp.Channels().AckOutboundFenced(id, req.ClaimSeq)
	} else {
		it, err = s.cp.Channels().AckOutbound(id)
	}
	if err != nil {
		writeTermError(w, err)
		return
	}
	if s.cfg.OnOutboundWake != nil {
		s.cfg.OnOutboundWake()
	}
	writeJSON(w, http.StatusOK, map[string]any{"item": it})
}

func (s *Server) handleChannelOutboxNack(w http.ResponseWriter, r *http.Request, _ string) {
	id := r.PathValue("id")
	var req struct {
		ClaimSeq   uint64  `json:"claim_seq"`
		Error      string  `json:"error"`
		RetryAfter float64 `json:"retry_after"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		writeTermError(w, err)
		return
	}
	var (
		it  *harness.OutboxItem
		err error
	)
	if req.ClaimSeq > 0 {
		it, err = s.cp.Channels().NackOutboundFenced(id, req.ClaimSeq, req.Error, req.RetryAfter)
	} else {
		it, err = s.cp.Channels().NackOutbound(id, req.Error, req.RetryAfter)
	}
	if err != nil {
		writeTermError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"item": it})
}

func (s *Server) handleWebhook(w http.ResponseWriter, r *http.Request) {
	adapter := strings.TrimSpace(r.PathValue("adapter"))
	if adapter == "" || s.cfg.Webhook == nil {
		writeError(w, http.StatusNotFound, "unknown webhook adapter")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	rawBody, err := io.ReadAll(r.Body)
	if err != nil {
		writeError(w, http.StatusRequestEntityTooLarge, "webhook payload too large")
		return
	}
	headers := make(map[string]string, len(r.Header))
	for k, vals := range r.Header {
		if len(vals) > 0 {
			headers[k] = vals[0]
		}
	}
	resp, err := s.cfg.Webhook.HandleWebhook(r.Context(), adapter, WebhookRequest{
		Method:  r.Method,
		Path:    r.URL.Path,
		Query:   r.URL.RawQuery,
		Headers: headers,
		Body:    string(rawBody),
	})
	if err != nil {
		if errors.Is(err, ErrUnknownWebhook) {
			writeError(w, http.StatusNotFound, err.Error())
			return
		}
		var te *term.Error
		if errors.As(err, &te) && te.Code == term.CodeTimeout {
			writeError(w, http.StatusGatewayTimeout, te.Msg)
			return
		}
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	for k, v := range resp.Headers {
		w.Header().Set(k, v)
	}
	if w.Header().Get("Content-Type") == "" {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
	}
	status := resp.Status
	if status == 0 {
		status = http.StatusOK
	}
	w.WriteHeader(status)
	_, _ = io.WriteString(w, resp.Body)
}
