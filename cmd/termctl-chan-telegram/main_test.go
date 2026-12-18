package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/samhvw8/termctl/internal/channel"
)

func TestTelegramPollForumThreadMentionChunkAndRateLimit(t *testing.T) {
	t.Parallel()
	var sentBodies []map[string]any
	var hitCount atomic.Int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/getMe"):
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ok":     true,
				"result": map[string]any{"id": 999, "is_bot": true, "username": "opsbot"},
			})
		case strings.HasSuffix(r.URL.Path, "/sendMessage"):
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			n := hitCount.Add(1)
			if n == 1 && body["text"] == "trigger-429" {
				w.WriteHeader(http.StatusTooManyRequests)
				_ = json.NewEncoder(w).Encode(map[string]any{
					"ok":          false,
					"description": "Too Many Requests",
					"parameters":  map[string]any{"retry_after": 3},
				})
				return
			}
			sentBodies = append(sentBodies, body)
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": map[string]any{"message_id": 77}})
		}
	}))
	defer srv.Close()

	var out bytes.Buffer
	cfg := pluginConfig{
		Token:                 "123:abc",
		APIBase:               srv.URL,
		PollTimeout:           1,
		BotUsername:           "opsbot",
		RequireMentionInGroup: true,
		StateDir:              t.TempDir(),
	}
	c := newTGClient(cfg, &out)

	// 1. Group message without mention is ignored; with mention strips @opsbot and keeps message_thread_id.
	c.handleUpdate(tgUpdate{
		UpdateID: 1,
		RawMsg: &tgMessage{
			MessageID: 10,
			From:      &tgUser{ID: 42, Username: "sam"},
			Chat:      tgChat{ID: -1001, Type: "supergroup"},
			Text:      "chatter without mention",
		},
	})
	c.handleUpdate(tgUpdate{
		UpdateID: 2,
		RawMsg: &tgMessage{
			MessageID:       11,
			MessageThreadID: 55,
			From:            &tgUser{ID: 42, Username: "sam"},
			Chat:            tgChat{ID: -1001, Type: "supergroup"},
			Text:            "@opsbot run deploy",
		},
	})

	// 2. 429 triggers nack with retry_after=3.
	c.handleSend(context.Background(), channel.Frame{
		Type:     "send",
		OutboxID: "o1",
		Channel:  "-1001",
		Thread:   "55",
		Text:     "trigger-429",
	})

	// 3. Long message (>4000 runes) chunks cleanly preserving thread_id & reply_to_message_id on chunk 0.
	longMsg := strings.Repeat("a", 4100) + "\n" + strings.Repeat("b", 100)
	c.handleSend(context.Background(), channel.Frame{
		Type:     "send",
		OutboxID: "o2",
		Channel:  "-1001",
		Thread:   "55",
		ReplyTo:  "11",
		Text:     longMsg,
	})

	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 3 {
		t.Fatalf("expected 3 frames (inbound, nack, ack), got %d: %v", len(lines), lines)
	}
	var f0, f1, f2 channel.Frame
	_ = json.Unmarshal([]byte(lines[0]), &f0)
	_ = json.Unmarshal([]byte(lines[1]), &f1)
	_ = json.Unmarshal([]byte(lines[2]), &f2)
	if f0.Type != "inbound" || f0.Text != "run deploy" || f0.Thread != "55" {
		t.Fatalf("unexpected inbound frame: %+v", f0)
	}
	if f1.Type != "nack" || f1.RetryAfter != 3 {
		t.Fatalf("unexpected nack frame: %+v", f1)
	}
	if f2.Type != "ack" || f2.OutboxID != "o2" {
		t.Fatalf("unexpected ack frame: %+v", f2)
	}
	if len(sentBodies) != 2 {
		t.Fatalf("expected 2 Telegram sendMessage chunks, got %d", len(sentBodies))
	}
	if sentBodies[0]["message_thread_id"] != float64(55) || sentBodies[0]["reply_to_message_id"] != float64(11) {
		t.Fatalf("chunk 0 missing thread/reply IDs: %+v", sentBodies[0])
	}
}
