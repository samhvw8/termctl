package main

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/samhvw8/termctl/internal/channel"
)

type pluginConfig struct {
	Token                 string
	APIBase               string
	PollTimeout           int
	BotUsername           string
	RequireMentionInGroup bool
	WebhookSecret         string
	WebhookOnly           bool
	StateDir              string
}

func loadPluginConfig() (pluginConfig, error) {
	tok := strings.TrimSpace(os.Getenv("TELEGRAM_BOT_TOKEN"))
	if tok == "" {
		return pluginConfig{}, fmt.Errorf("TELEGRAM_BOT_TOKEN is required")
	}
	base := strings.TrimRight(strings.TrimSpace(os.Getenv("TELEGRAM_API_BASE")), "/")
	if base == "" {
		base = "https://api.telegram.org"
	}
	poll := 25
	if raw := strings.TrimSpace(os.Getenv("TELEGRAM_POLL_TIMEOUT")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n >= 0 && n <= 60 {
			poll = n
		}
	}
	reqMention := true
	if strings.EqualFold(strings.TrimSpace(os.Getenv("TELEGRAM_REQUIRE_MENTION_IN_GROUP")), "false") ||
		strings.TrimSpace(os.Getenv("TELEGRAM_REQUIRE_MENTION_IN_GROUP")) == "0" {
		reqMention = false
	}
	stateDir := strings.TrimSpace(os.Getenv("TERMCTL_PLUGIN_STATE_DIR"))
	if stateDir == "" {
		stateDir = os.TempDir()
	}
	return pluginConfig{
		Token:                 tok,
		APIBase:               base,
		PollTimeout:           poll,
		BotUsername:           strings.TrimPrefix(strings.TrimSpace(os.Getenv("TELEGRAM_BOT_USERNAME")), "@"),
		RequireMentionInGroup: reqMention,
		WebhookSecret:         strings.TrimSpace(os.Getenv("TELEGRAM_WEBHOOK_SECRET")),
		WebhookOnly:           os.Getenv("TELEGRAM_WEBHOOK_ONLY") == "1",
		StateDir:              stateDir,
	}, nil
}

type tgClient struct {
	cfg    pluginConfig
	http   *http.Client
	outMu  sync.Mutex
	out    io.Writer
	offset int64
}

func newTGClient(cfg pluginConfig, out io.Writer) *tgClient {
	c := &tgClient{
		cfg:  cfg,
		http: &http.Client{Timeout: time.Duration(cfg.PollTimeout+15) * time.Second},
		out:  out,
	}
	c.loadOffset()
	return c
}

func (c *tgClient) emit(f channel.Frame) error {
	c.outMu.Lock()
	defer c.outMu.Unlock()
	return channel.EncodeFrame(c.out, f)
}

func (c *tgClient) offsetPath() string {
	return filepath.Join(c.cfg.StateDir, "telegram-offset.json")
}

func (c *tgClient) loadOffset() {
	raw, err := os.ReadFile(c.offsetPath())
	if err != nil {
		return
	}
	var st struct {
		Offset int64 `json:"offset"`
	}
	if json.Unmarshal(raw, &st) == nil && st.Offset > 0 {
		c.offset = st.Offset
	}
}

func (c *tgClient) saveOffset(next int64) {
	c.offset = next
	_ = os.MkdirAll(c.cfg.StateDir, 0o755)
	raw, _ := json.Marshal(struct {
		Offset int64 `json:"offset"`
	}{Offset: next})
	tmp := c.offsetPath() + ".tmp"
	if os.WriteFile(tmp, raw, 0o644) == nil {
		_ = os.Rename(tmp, c.offsetPath())
	}
}

type tgUser struct {
	ID        int64  `json:"id"`
	IsBot     bool   `json:"is_bot"`
	Username  string `json:"username"`
	FirstName string `json:"first_name"`
}

type tgChat struct {
	ID    int64  `json:"id"`
	Type  string `json:"type"`
	Title string `json:"title"`
}

type tgMessage struct {
	MessageID       int64      `json:"message_id"`
	MessageThreadID int64      `json:"message_thread_id"`
	From            *tgUser    `json:"from"`
	Chat            tgChat     `json:"chat"`
	Text            string     `json:"text"`
	Caption         string     `json:"caption"`
	ReplyToMessage  *tgMessage `json:"reply_to_message"`
}

type tgUpdate struct {
	UpdateID int64      `json:"update_id"`
	Message  *tgUpdateM `json:"-"`
	RawMsg   *tgMessage `json:"message"`
}

type tgUpdateM = tgMessage

func (c *tgClient) apiURL(method string) string {
	return fmt.Sprintf("%s/bot%s/%s", c.cfg.APIBase, c.cfg.Token, method)
}

func (c *tgClient) fetchBotUsername(ctx context.Context) {
	if c.cfg.BotUsername != "" {
		return
	}
	req, err := http.NewRequestWithContext(ctx, "GET", c.apiURL("getMe"), nil)
	if err != nil {
		return
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return
	}
	defer resp.Body.Close()
	var res struct {
		OK     bool   `json:"ok"`
		Result tgUser `json:"result"`
	}
	if json.NewDecoder(resp.Body).Decode(&res) == nil && res.OK && res.Result.Username != "" {
		c.cfg.BotUsername = res.Result.Username
	}
}

func (c *tgClient) handleUpdate(upd tgUpdate) {
	msg := upd.RawMsg
	if msg == nil || msg.From == nil || msg.From.IsBot {
		return
	}
	text := msg.Text
	if text == "" {
		text = msg.Caption
	}
	text = strings.TrimSpace(text)
	if text == "" {
		return
	}
	if (msg.Chat.Type == "group" || msg.Chat.Type == "supergroup") && c.cfg.RequireMentionInGroup {
		mentioned := false
		if c.cfg.BotUsername != "" {
			tag := "@" + strings.ToLower(c.cfg.BotUsername)
			if strings.Contains(strings.ToLower(text), tag) {
				mentioned = true
				text = stripBotMention(text, "@"+c.cfg.BotUsername)
			}
		}
		if !mentioned && msg.ReplyToMessage != nil && msg.ReplyToMessage.From != nil && msg.ReplyToMessage.From.IsBot {
			mentioned = true
		}
		if !mentioned {
			return
		}
	}
	if strings.TrimSpace(text) == "" {
		return
	}
	name := msg.From.Username
	if name == "" {
		name = msg.From.FirstName
	}
	thread := ""
	if msg.MessageThreadID != 0 {
		thread = strconv.FormatInt(msg.MessageThreadID, 10)
	}
	_ = c.emit(channel.Frame{
		Type:     "inbound",
		Adapter:  "telegram",
		Channel:  strconv.FormatInt(msg.Chat.ID, 10),
		Thread:   thread,
		UserID:   strconv.FormatInt(msg.From.ID, 10),
		UserName: name,
		Text:     text,
		EventID:  strconv.FormatInt(msg.MessageID, 10),
	})
}

func stripBotMention(text, mention string) string {
	lowText := strings.ToLower(text)
	lowTag := strings.ToLower(mention)
	var b strings.Builder
	for i := 0; i < len(text); {
		if strings.HasPrefix(lowText[i:], lowTag) {
			i += len(lowTag)
			continue
		}
		b.WriteByte(text[i])
		i++
	}
	return strings.TrimSpace(b.String())
}

func (c *tgClient) pollLoop(ctx context.Context) {
	c.fetchBotUsername(ctx)
	for ctx.Err() == nil {
		url := fmt.Sprintf("%s?timeout=%d&offset=%d", c.apiURL("getUpdates"), c.cfg.PollTimeout, c.offset)
		req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
		if err != nil {
			return
		}
		resp, err := c.http.Do(req)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			_ = c.emit(channel.Frame{Type: "log", Text: "getUpdates error: " + err.Error()})
			select {
			case <-ctx.Done():
				return
			case <-time.After(2 * time.Second):
			}
			continue
		}
		var out struct {
			OK          bool       `json:"ok"`
			Result      []tgUpdate `json:"result"`
			Description string     `json:"description"`
		}
		err = json.NewDecoder(resp.Body).Decode(&out)
		resp.Body.Close()
		if err != nil || !out.OK {
			select {
			case <-ctx.Done():
				return
			case <-time.After(2 * time.Second):
			}
			continue
		}
		maxID := c.offset - 1
		for _, upd := range out.Result {
			c.handleUpdate(upd)
			if upd.UpdateID >= maxID+1 {
				maxID = upd.UpdateID
			}
		}
		if maxID >= c.offset {
			c.saveOffset(maxID + 1)
		}
	}
}

func chunkText(s string, maxRunes int) []string {
	runes := []rune(strings.TrimSpace(s))
	if len(runes) == 0 {
		return nil
	}
	var out []string
	for len(runes) > maxRunes {
		split := maxRunes
		for i := maxRunes; i > maxRunes/2; i-- {
			if runes[i-1] == '\n' {
				split = i
				break
			}
		}
		out = append(out, strings.TrimSpace(string(runes[:split])))
		runes = runes[split:]
	}
	if rest := strings.TrimSpace(string(runes)); rest != "" {
		out = append(out, rest)
	}
	return out
}

func (c *tgClient) handleSend(ctx context.Context, f channel.Frame) {
	chatID, err := strconv.ParseInt(strings.TrimSpace(f.Channel), 10, 64)
	if err != nil {
		_ = c.emit(channel.Frame{Type: "nack", OutboxID: f.OutboxID, Error: fmt.Sprintf("invalid telegram chat_id %q", f.Channel)})
		return
	}
	var threadID int64
	if f.Thread != "" {
		threadID, _ = strconv.ParseInt(strings.TrimSpace(f.Thread), 10, 64)
	}
	var replyID int64
	if f.ReplyTo != "" {
		replyID, _ = strconv.ParseInt(strings.TrimSpace(f.ReplyTo), 10, 64)
	}

	chunks := chunkText(f.Text, 4000)
	for i, chunk := range chunks {
		payload := map[string]any{
			"chat_id": chatID,
			"text":    chunk,
		}
		if threadID != 0 {
			payload["message_thread_id"] = threadID
		}
		if i == 0 && replyID != 0 {
			payload["reply_to_message_id"] = replyID
		}
		raw, _ := json.Marshal(payload)
		req, _ := http.NewRequestWithContext(ctx, "POST", c.apiURL("sendMessage"), bytes.NewReader(raw))
		req.Header.Set("Content-Type", "application/json")
		resp, err := c.http.Do(req)
		if err != nil {
			_ = c.emit(channel.Frame{Type: "nack", OutboxID: f.OutboxID, Error: err.Error(), RetryAfter: 3})
			return
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()

		var tgResp struct {
			OK          bool   `json:"ok"`
			Description string `json:"description"`
			Parameters  struct {
				RetryAfter float64 `json:"retry_after"`
			} `json:"parameters"`
		}
		_ = json.Unmarshal(body, &tgResp)
		if resp.StatusCode == http.StatusTooManyRequests || tgResp.Parameters.RetryAfter > 0 {
			ra := tgResp.Parameters.RetryAfter
			if ra < 1 {
				ra = 2
			}
			_ = c.emit(channel.Frame{Type: "nack", OutboxID: f.OutboxID, Error: "telegram 429: " + tgResp.Description, RetryAfter: ra})
			return
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 || !tgResp.OK {
			msg := tgResp.Description
			if msg == "" {
				msg = fmt.Sprintf("HTTP %d", resp.StatusCode)
			}
			_ = c.emit(channel.Frame{Type: "nack", OutboxID: f.OutboxID, Error: msg, RetryAfter: 2})
			return
		}
	}
	_ = c.emit(channel.Frame{Type: "ack", OutboxID: f.OutboxID})
}

func headerGet(headers map[string]string, name string) string {
	for k, v := range headers {
		if strings.EqualFold(k, name) {
			return v
		}
	}
	return ""
}

func (c *tgClient) handleHTTP(f channel.Frame) {
	if c.cfg.WebhookSecret != "" {
		got := strings.TrimSpace(headerGet(f.Headers, "X-Telegram-Bot-Api-Secret-Token"))
		if subtle.ConstantTimeCompare([]byte(got), []byte(c.cfg.WebhookSecret)) != 1 {
			_ = c.emit(channel.Frame{Type: "http_res", ID: f.ID, Status: http.StatusUnauthorized, Body: `{"error":"invalid secret token"}`})
			return
		}
	}
	var upd tgUpdate
	if err := json.Unmarshal([]byte(f.Body), &upd); err != nil {
		_ = c.emit(channel.Frame{Type: "http_res", ID: f.ID, Status: http.StatusBadRequest, Body: `{"error":"invalid json"}`})
		return
	}
	c.handleUpdate(upd)
	_ = c.emit(channel.Frame{Type: "http_res", ID: f.ID, Status: http.StatusOK, Body: `{"ok":true}`})
}

func main() {
	cfg, err := loadPluginConfig()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	client := newTGClient(cfg, os.Stdout)
	_ = client.emit(channel.Frame{Type: "ready", Adapter: "telegram"})

	if !cfg.WebhookOnly {
		go client.pollLoop(ctx)
	}

	sc := channel.NewScanner(os.Stdin)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var f channel.Frame
		if json.Unmarshal([]byte(line), &f) != nil {
			continue
		}
		switch f.Type {
		case "send":
			client.handleSend(ctx, f)
		case "http":
			client.handleHTTP(f)
		}
	}
}
