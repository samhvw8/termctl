package main

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/samhvw8/termctl/internal/channel"
)

type teamsConfig struct {
	Mode             string // "webhook" or "bot"
	HMACSecret       []byte
	ReplyWebhookURL  string
	AppID            string
	AppSecret        string
	TenantID         string
	JWKSURL          string
	TokenURL         string
	DefaultService   string
	AllowInsecureURL bool
}

func loadTeamsConfig() (teamsConfig, error) {
	mode := strings.ToLower(strings.TrimSpace(os.Getenv("TEAMS_MODE")))
	hmacRaw := strings.TrimSpace(os.Getenv("TEAMS_HMAC_SECRET"))
	appID := strings.TrimSpace(os.Getenv("TEAMS_APP_ID"))
	appSecret := strings.TrimSpace(os.Getenv("TEAMS_APP_SECRET"))
	if mode == "" {
		switch {
		case hmacRaw != "":
			mode = "webhook"
		case appID != "" && appSecret != "":
			mode = "bot"
		default:
			return teamsConfig{}, fmt.Errorf("set TEAMS_HMAC_SECRET (webhook mode) or TEAMS_APP_ID + TEAMS_APP_SECRET (bot mode)")
		}
	}
	var hmacBytes []byte
	if mode == "webhook" {
		b, err := base64.StdEncoding.DecodeString(hmacRaw)
		if err != nil || len(b) == 0 {
			return teamsConfig{}, fmt.Errorf("TEAMS_HMAC_SECRET must be base64")
		}
		hmacBytes = b
	} else if mode == "bot" {
		if appID == "" || appSecret == "" {
			return teamsConfig{}, fmt.Errorf("TEAMS_APP_ID and TEAMS_APP_SECRET are required in bot mode")
		}
	} else {
		return teamsConfig{}, fmt.Errorf("unknown TEAMS_MODE %q (use webhook or bot)", mode)
	}
	tenant := strings.TrimSpace(os.Getenv("TEAMS_TENANT_ID"))
	if tenant == "" {
		tenant = "botframework.com"
	}
	tokenURL := strings.TrimSpace(os.Getenv("TEAMS_TOKEN_URL"))
	if tokenURL == "" {
		tokenURL = fmt.Sprintf("https://login.microsoftonline.com/%s/oauth2/v2.0/token", tenant)
	}
	return teamsConfig{
		Mode:             mode,
		HMACSecret:       hmacBytes,
		ReplyWebhookURL:  strings.TrimSpace(os.Getenv("TEAMS_REPLY_WEBHOOK_URL")),
		AppID:            appID,
		AppSecret:        appSecret,
		TenantID:         tenant,
		JWKSURL:          strings.TrimSpace(os.Getenv("TEAMS_JWKS_URL")),
		TokenURL:         tokenURL,
		DefaultService:   strings.TrimSpace(os.Getenv("TEAMS_SERVICE_URL")),
		AllowInsecureURL: os.Getenv("TEAMS_ALLOW_INSECURE_SERVICE_URL") == "1",
	}, nil
}

type teamsPlugin struct {
	cfg   teamsConfig
	http  *http.Client
	jwks  *jwksCache
	outMu sync.Mutex
	out   io.Writer

	tokMu    sync.Mutex
	tokVal   string
	tokUntil time.Time
}

func newTeamsPlugin(cfg teamsConfig, out io.Writer) *teamsPlugin {
	return &teamsPlugin{
		cfg:  cfg,
		http: &http.Client{Timeout: 15 * time.Second},
		jwks: newJWKSCache(cfg.JWKSURL),
		out:  out,
	}
}

func (p *teamsPlugin) emit(f channel.Frame) error {
	p.outMu.Lock()
	defer p.outMu.Unlock()
	return channel.EncodeFrame(p.out, f)
}

var atTagRE = regexp.MustCompile(`(?is)<at>.*?</at>`)

func stripAtMentions(s string) string {
	cleaned := atTagRE.ReplaceAllString(s, " ")
	return strings.TrimSpace(strings.Join(strings.Fields(cleaned), " "))
}

type teamsActivity struct {
	ID         string `json:"id"`
	Type       string `json:"type"`
	Text       string `json:"text"`
	ServiceURL string `json:"serviceUrl"`
	ReplyToID  string `json:"replyToId"`
	From       struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	} `json:"from"`
	Conversation struct {
		ID string `json:"id"`
	} `json:"conversation"`
	ChannelData struct {
		Channel struct {
			ID string `json:"id"`
		} `json:"channel"`
	} `json:"channelData"`
}

func headerLookup(h map[string]string, name string) string {
	for k, v := range h {
		if strings.EqualFold(k, name) {
			return v
		}
	}
	return ""
}

func verifyTeamsHMAC(secret []byte, authHeader, rawBody string) bool {
	if !strings.HasPrefix(authHeader, "HMAC ") {
		return false
	}
	gotB64 := strings.TrimSpace(strings.TrimPrefix(authHeader, "HMAC "))
	gotMAC, err := base64.StdEncoding.DecodeString(gotB64)
	if err != nil {
		return false
	}
	mac := hmac.New(sha256.New, secret)
	_, _ = mac.Write([]byte(rawBody))
	return hmac.Equal(gotMAC, mac.Sum(nil))
}

func (p *teamsPlugin) handleHTTP(ctx context.Context, f channel.Frame) {
	if p.cfg.Mode == "webhook" {
		if !verifyTeamsHMAC(p.cfg.HMACSecret, headerLookup(f.Headers, "Authorization"), f.Body) {
			_ = p.emit(channel.Frame{Type: "http_res", ID: f.ID, Status: http.StatusUnauthorized, Body: `{"error":"invalid HMAC"}`})
			return
		}
	} else {
		if err := verifyBotJWT(ctx, p.jwks, headerLookup(f.Headers, "Authorization"), p.cfg.AppID, time.Now()); err != nil {
			_ = p.emit(channel.Frame{Type: "http_res", ID: f.ID, Status: http.StatusUnauthorized, Body: fmt.Sprintf(`{"error":%q}`, err.Error())})
			return
		}
	}

	var act teamsActivity
	if err := json.Unmarshal([]byte(f.Body), &act); err != nil {
		_ = p.emit(channel.Frame{Type: "http_res", ID: f.ID, Status: http.StatusBadRequest, Body: `{"error":"invalid JSON"}`})
		return
	}
	text := stripAtMentions(act.Text)
	if text == "" {
		_ = p.emit(channel.Frame{Type: "http_res", ID: f.ID, Status: http.StatusOK, Body: `{}`})
		return
	}
	chanKey := act.ChannelData.Channel.ID
	if chanKey == "" {
		chanKey = act.Conversation.ID
	}
	threadID := act.ReplyToID
	if threadID == "" {
		threadID = act.ID
	}
	meta := map[string]string{
		"conversation_id": act.Conversation.ID,
	}
	if p.cfg.Mode == "bot" {
		safeURL, err := validateServiceURL(act.ServiceURL, p.cfg.AllowInsecureURL)
		if err != nil {
			_ = p.emit(channel.Frame{Type: "http_res", ID: f.ID, Status: http.StatusForbidden, Body: fmt.Sprintf(`{"error":%q}`, err.Error())})
			return
		}
		meta["service_url"] = safeURL
	}
	_ = p.emit(channel.Frame{
		Type:     "inbound",
		Adapter:  "teams",
		Channel:  chanKey,
		Thread:   threadID,
		UserID:   act.From.ID,
		UserName: act.From.Name,
		Text:     text,
		EventID:  act.ID,
		Meta:     meta,
	})
	if p.cfg.Mode == "webhook" {
		_ = p.emit(channel.Frame{Type: "http_res", ID: f.ID, Status: http.StatusOK, Body: `{"type":"message","text":"Queued for agent."}`})
		return
	}
	_ = p.emit(channel.Frame{Type: "http_res", ID: f.ID, Status: http.StatusOK, Body: `{}`})
}

func (p *teamsPlugin) botAccessToken(ctx context.Context) (string, error) {
	p.tokMu.Lock()
	defer p.tokMu.Unlock()
	if p.tokVal != "" && time.Now().Add(time.Minute).Before(p.tokUntil) {
		return p.tokVal, nil
	}
	form := url.Values{
		"grant_type":    {"client_credentials"},
		"client_id":     {p.cfg.AppID},
		"client_secret": {p.cfg.AppSecret},
		"scope":         {"https://api.botframework.com/.default"},
	}
	req, err := http.NewRequestWithContext(ctx, "POST", p.cfg.TokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := p.http.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("token endpoint HTTP %d", resp.StatusCode)
	}
	var out struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int    `json:"expires_in"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil || out.AccessToken == "" {
		return "", fmt.Errorf("invalid token response")
	}
	exp := time.Duration(out.ExpiresIn) * time.Second
	if exp <= 0 {
		exp = 10 * time.Minute
	}
	p.tokVal = out.AccessToken
	p.tokUntil = time.Now().Add(exp)
	return p.tokVal, nil
}

func parseRetryAfter(resp *http.Response) float64 {
	if ra := strings.TrimSpace(resp.Header.Get("Retry-After")); ra != "" {
		if sec, err := strconv.ParseFloat(ra, 64); err == nil && sec > 0 {
			return sec
		}
	}
	return 2
}

func (p *teamsPlugin) handleSend(ctx context.Context, f channel.Frame) {
	if p.cfg.Mode == "webhook" {
		if p.cfg.ReplyWebhookURL == "" {
			_ = p.emit(channel.Frame{Type: "nack", OutboxID: f.OutboxID, Error: "TEAMS_REPLY_WEBHOOK_URL is not configured"})
			return
		}
		payload, _ := json.Marshal(map[string]any{
			"type": "message",
			"text": f.Text,
			"meta": f.Meta,
		})
		req, err := http.NewRequestWithContext(ctx, "POST", p.cfg.ReplyWebhookURL, bytes.NewReader(payload))
		if err != nil {
			_ = p.emit(channel.Frame{Type: "nack", OutboxID: f.OutboxID, Error: err.Error(), RetryAfter: 2})
			return
		}
		req.Header.Set("Content-Type", "application/json")
		resp, err := p.http.Do(req)
		if err != nil {
			_ = p.emit(channel.Frame{Type: "nack", OutboxID: f.OutboxID, Error: err.Error(), RetryAfter: 2})
			return
		}
		resp.Body.Close()
		if resp.StatusCode == http.StatusTooManyRequests {
			_ = p.emit(channel.Frame{Type: "nack", OutboxID: f.OutboxID, Error: "teams webhook 429", RetryAfter: parseRetryAfter(resp)})
			return
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			_ = p.emit(channel.Frame{Type: "nack", OutboxID: f.OutboxID, Error: fmt.Sprintf("teams webhook HTTP %d", resp.StatusCode), RetryAfter: 2})
			return
		}
		_ = p.emit(channel.Frame{Type: "ack", OutboxID: f.OutboxID})
		return
	}

	rawSvc := p.cfg.DefaultService
	if f.Meta != nil && f.Meta["service_url"] != "" {
		rawSvc = f.Meta["service_url"]
	}
	svcURL, err := validateServiceURL(rawSvc, p.cfg.AllowInsecureURL)
	if err != nil {
		_ = p.emit(channel.Frame{Type: "nack", OutboxID: f.OutboxID, Error: err.Error()})
		return
	}
	convID := f.Channel
	if f.Meta != nil && f.Meta["conversation_id"] != "" {
		convID = f.Meta["conversation_id"]
	}
	tok, err := p.botAccessToken(ctx)
	if err != nil {
		_ = p.emit(channel.Frame{Type: "nack", OutboxID: f.OutboxID, Error: err.Error(), RetryAfter: 2})
		return
	}
	endpoint := fmt.Sprintf("%s/v3/conversations/%s/activities", svcURL, url.PathEscape(convID))
	if f.Thread != "" {
		endpoint += "/" + url.PathEscape(f.Thread)
	}
	body := map[string]any{
		"type":      "message",
		"text":      f.Text,
		"replyToId": f.ReplyTo,
	}
	raw, _ := json.Marshal(body)
	req, _ := http.NewRequestWithContext(ctx, "POST", endpoint, bytes.NewReader(raw))
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("Content-Type", "application/json")
	resp, err := p.http.Do(req)
	if err != nil {
		_ = p.emit(channel.Frame{Type: "nack", OutboxID: f.OutboxID, Error: err.Error(), RetryAfter: 2})
		return
	}
	resp.Body.Close()
	if resp.StatusCode == http.StatusTooManyRequests {
		_ = p.emit(channel.Frame{Type: "nack", OutboxID: f.OutboxID, Error: "botframework 429", RetryAfter: parseRetryAfter(resp)})
		return
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		_ = p.emit(channel.Frame{Type: "nack", OutboxID: f.OutboxID, Error: fmt.Sprintf("botframework HTTP %d", resp.StatusCode), RetryAfter: 2})
		return
	}
	_ = p.emit(channel.Frame{Type: "ack", OutboxID: f.OutboxID})
}

func main() {
	cfg, err := loadTeamsConfig()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	plugin := newTeamsPlugin(cfg, os.Stdout)
	_ = plugin.emit(channel.Frame{Type: "ready", Adapter: "teams"})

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
		case "http":
			plugin.handleHTTP(ctx, f)
		case "send":
			plugin.handleSend(ctx, f)
		}
	}
}
