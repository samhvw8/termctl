package e2e

import (
	"bufio"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func startServeWithChannels(t *testing.T, r *rig, token, cfgPath string) string {
	t.Helper()
	bin := filepath.Join(binDir, "harness-ops")
	cmd := exec.Command(bin, "--backend", "tmux", "-L", r.socket, "serve",
		"--listen", "127.0.0.1:0",
		"--token", token,
		"--require-auth",
		"--channels-config", cfgPath,
	)
	cmd.Env = append(os.Environ(),
		"TERMCTL_STATE_DIR="+filepath.Join(r.tmp, "state"),
		"PATH="+binDir+":"+os.Getenv("PATH"),
	)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	var errBuf strings.Builder
	cmd.Stderr = &errBuf
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		if t.Failed() && errBuf.Len() > 0 {
			t.Logf("serve stderr:\n%s", errBuf.String())
		}
	})

	sc := bufio.NewScanner(stdout)
	if !sc.Scan() {
		t.Fatalf("serve did not emit listening URL: %v stderr=%s", sc.Err(), errBuf.String())
	}
	line := sc.Text()
	idx := strings.Index(line, "http://")
	if idx < 0 {
		t.Fatalf("unexpected serve line: %q", line)
	}
	return strings.TrimSpace(line[idx:])
}

func TestChannelTelegramAndTeamsFullLoopE2E(t *testing.T) {
	r := newRig(t)

	// Attach r.harness as the durable supervisor scope.
	if code, out, errOut := r.ops(r.sender, "attach", "tmux:"+r.harness, "--name", "supervisor"); code != 0 {
		t.Fatalf("attach supervisor failed (%d): %s %s", code, out, errOut)
	}

	// Put a draft on the supervisor input line so inbound Telegram messages queue until cleared.
	_ = r.tmux("send-keys", "-t", r.harness, "unsent draft")
	waitFor(t, "supervisor pane shows draft", func() bool {
		return strings.Contains(r.tmux("capture-pane", "-p", "-t", r.harness), "unsent draft")
	})

	// Mock Telegram Bot API (unauthorized user + 2 allowlisted messages in topic thread 5).
	var tgMu sync.Mutex
	var tgUpdatesDelivered bool
	var tgSent []map[string]any
	tgSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		tgMu.Lock()
		defer tgMu.Unlock()
		switch {
		case strings.HasSuffix(req.URL.Path, "/getMe"):
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": map[string]any{"id": 1, "is_bot": true, "username": "opsbot"}})
		case strings.HasSuffix(req.URL.Path, "/getUpdates"):
			var updates []any
			if !tgUpdatesDelivered {
				tgUpdatesDelivered = true
				updates = []any{
					map[string]any{
						"update_id": 1,
						"message": map[string]any{
							"message_id": 500,
							"from":       map[string]any{"id": 999, "username": "intruder"},
							"chat":       map[string]any{"id": -10077, "type": "supergroup"},
							"text":       "@opsbot drop me intruder",
						},
					},
					map[string]any{
						"update_id": 2,
						"message": map[string]any{
							"message_id":        501,
							"message_thread_id": 5,
							"from":              map[string]any{"id": 101, "username": "sam"},
							"chat":              map[string]any{"id": -10077, "type": "supergroup"},
							"text":              "@opsbot first queued task",
						},
					},
					map[string]any{
						"update_id": 3,
						"message": map[string]any{
							"message_id":        502,
							"message_thread_id": 5,
							"from":              map[string]any{"id": 101, "username": "sam"},
							"chat":              map[string]any{"id": -10077, "type": "supergroup"},
							"text":              "@opsbot second queued task",
						},
					},
				}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": updates})
		case strings.HasSuffix(req.URL.Path, "/sendMessage"):
			var body map[string]any
			_ = json.NewDecoder(req.Body).Decode(&body)
			tgSent = append(tgSent, body)
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": map[string]any{"message_id": 900}})
		}
	}))
	defer tgSrv.Close()

	// Mock MS Teams Workflows reply webhook receiver.
	var teamsMu sync.Mutex
	var teamsSent []string
	teamsReplySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(req.Body).Decode(&body)
		teamsMu.Lock()
		if s, ok := body["text"].(string); ok {
			teamsSent = append(teamsSent, s)
		}
		teamsMu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	defer teamsReplySrv.Close()

	hmacKey := []byte("teams-e2e-hmac-secret")
	cfgPath := filepath.Join(r.tmp, "channels.toml")
	cfgTOML := fmt.Sprintf(`
default_target = "supervisor"
flush_interval = "200ms"

[[plugins]]
name = "telegram"
command = [%q]
allowed_users = ["101"]
env = { TELEGRAM_BOT_TOKEN = "tg-tok", TELEGRAM_API_BASE = %q, TELEGRAM_POLL_TIMEOUT = "1", TELEGRAM_BOT_USERNAME = "opsbot" }

[[plugins]]
name = "teams"
command = [%q]
webhook = true
allowed_users = ["aad-1"]
env = { TEAMS_MODE = "webhook", TEAMS_HMAC_SECRET = %q, TEAMS_REPLY_WEBHOOK_URL = %q }
`,
		filepath.Join(binDir, "termctl-chan-telegram"), tgSrv.URL,
		filepath.Join(binDir, "termctl-chan-teams"), base64.StdEncoding.EncodeToString(hmacKey), teamsReplySrv.URL,
	)
	if err := os.WriteFile(cfgPath, []byte(cfgTOML), 0o644); err != nil {
		t.Fatal(err)
	}

	baseURL := startServeWithChannels(t, r, "bridge-tok", cfgPath)

	// Wait until Telegram updates are ingested into channels.json (still held from typing by draft).
	var tgChanID string
	waitFor(t, "telegram chan thread recorded", func() bool {
		c, out, _ := r.ops(r.sender, "channel", "ls", "--adapter", "telegram", "--json")
		if c != 0 {
			return false
		}
		var threads []struct {
			ID string `json:"id"`
		}
		if json.Unmarshal([]byte(out), &threads) != nil || len(threads) == 0 {
			return false
		}
		tgChanID = threads[0].ID
		return true
	})

	// While draft stays on supervisor input line, messages must stay queued out of r.log.
	time.Sleep(350 * time.Millisecond)
	if joined := strings.Join(readLog(r.log), "\n"); strings.Contains(joined, "first queued task") || strings.Contains(joined, "intruder") {
		t.Fatalf("message bypassed draft gate or allowlist: %q", joined)
	}

	// Clear draft on supervisor pane -> flusher dequeues queued messages into r.log.
	_ = r.tmux("send-keys", "-t", r.harness, "C-u")
	waitFor(t, "queued telegram messages dequeued to supervisor pane", func() bool {
		joined := strings.Join(readLog(r.log), "\n")
		return strings.Contains(joined, "first queued task") && strings.Contains(joined, "second queued task")
	})
	if strings.Contains(strings.Join(readLog(r.log), "\n"), "intruder") {
		t.Fatal("unauthorized telegram user reached supervisor pane")
	}

	// Supervisor replies to Telegram chan:<id> via normal `msg`.
	if code, out, errOut := r.ops(r.harness, "msg", tgChanID, "Staging is live"); code != 0 {
		t.Fatalf("msg %s failed (%d): %s %s", tgChanID, code, out, errOut)
	}
	waitFor(t, "mock telegram sendMessage receives reply", func() bool {
		tgMu.Lock()
		defer tgMu.Unlock()
		return len(tgSent) == 1
	})
	tgMu.Lock()
	if tgSent[0]["text"] != "Staging is live" || tgSent[0]["message_thread_id"] != float64(5) {
		t.Fatalf("unexpected telegram sendMessage payload: %+v", tgSent[0])
	}
	tgMu.Unlock()

	// Wait for Teams plugin readiness, verify invalid HMAC -> 401, valid HMAC -> supervisor pane + reply.
	teamsPayload := `{"id":"t-act-1","type":"message","text":"<at>Ops</at> check prod","from":{"id":"aad-1","name":"Sam"},"conversation":{"id":"19:conv"},"channelData":{"channel":{"id":"19:prod"}}}`
	waitFor(t, "teams webhook plugin ready", func() bool {
		req, _ := http.NewRequest("POST", baseURL+"/hooks/teams", strings.NewReader(teamsPayload))
		req.Header.Set("Authorization", "HMAC invalid")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			return false
		}
		resp.Body.Close()
		return resp.StatusCode == 401
	})

	mac := hmac.New(sha256.New, hmacKey)
	_, _ = mac.Write([]byte(teamsPayload))
	reqOK, _ := http.NewRequest("POST", baseURL+"/hooks/teams", strings.NewReader(teamsPayload))
	reqOK.Header.Set("Authorization", "HMAC "+base64.StdEncoding.EncodeToString(mac.Sum(nil)))
	respOK, err := http.DefaultClient.Do(reqOK)
	if err != nil || respOK.StatusCode != 200 {
		t.Fatalf("valid teams webhook failed: %v %v", err, respOK)
	}
	respOK.Body.Close()

	waitFor(t, "teams message arrives at supervisor pane", func() bool {
		return strings.Contains(strings.Join(readLog(r.log), "\n"), "check prod")
	})

	code, out, errOut := r.ops(r.sender, "channel", "ls", "--adapter", "teams", "--json")
	if code != 0 {
		t.Fatalf("channel ls teams failed (%d): %s %s", code, out, errOut)
	}
	var teamsThreads []struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal([]byte(out), &teamsThreads)
	if len(teamsThreads) == 0 {
		t.Fatalf("expected teams thread, got %s", out)
	}
	if code, out, errOut := r.ops(r.harness, "msg", teamsThreads[0].ID, "Prod healthy"); code != 0 {
		t.Fatalf("msg %s failed (%d): %s %s", teamsThreads[0].ID, code, out, errOut)
	}
	waitFor(t, "teams Workflows receiver gets reply", func() bool {
		teamsMu.Lock()
		defer teamsMu.Unlock()
		return len(teamsSent) == 1 && teamsSent[0] == "Prod healthy"
	})
}

func TestChannelBunPluginAndHTTPSSEShape2E2E(t *testing.T) {
	bunPath, err := exec.LookPath("bun")
	if err != nil {
		t.Skip("bun not on PATH")
	}
	r := newRig(t)
	if code, out, errOut := r.ops(r.sender, "attach", "tmux:"+r.harness, "--name", "supervisor"); code != 0 {
		t.Fatalf("attach supervisor failed (%d): %s %s", code, out, errOut)
	}

	echoScript, err := filepath.Abs("../plugins/chan-echo-ts/index.ts")
	if err != nil {
		t.Fatal(err)
	}
	echoSentLog := filepath.Join(r.tmp, "echo-sent.ndjson")
	cfgPath := filepath.Join(r.tmp, "channels.toml")
	cfgTOML := fmt.Sprintf(`
default_target = "supervisor"
flush_interval = "200ms"

[[routes]]
adapter = "slack-ext"
target_scope = "supervisor"
allowed_users = ["U1"]

[[plugins]]
name = "echo-ts"
command = [%q, "run", %q]
webhook = true
allow_all = true
env = { ECHO_SENT_LOG = %q }
`, bunPath, echoScript, echoSentLog)
	if err := os.WriteFile(cfgPath, []byte(cfgTOML), 0o644); err != nil {
		t.Fatal(err)
	}

	baseURL := startServeWithChannels(t, r, "bun-tok", cfgPath)

	// 1. Shape 1 live Bun plugin via POST /hooks/echo-ts.
	waitFor(t, "echo-ts bun plugin ready", func() bool {
		resp, err := http.Post(baseURL+"/hooks/echo-ts", "application/json", strings.NewReader(`{"channel":"room-1","user_id":"b1","text":"hi from bun","event_id":"bun-1"}`))
		if err != nil {
			return false
		}
		resp.Body.Close()
		return resp.StatusCode == 200
	})
	waitFor(t, "bun inbound arrives in supervisor pane", func() bool {
		return strings.Contains(strings.Join(readLog(r.log), "\n"), "hi from bun")
	})

	_, out, _ := r.ops(r.sender, "channel", "ls", "--adapter", "echo-ts", "--json")
	var echoThreads []struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal([]byte(out), &echoThreads)
	if len(echoThreads) == 0 {
		t.Fatalf("expected echo-ts thread, got %s", out)
	}
	if code, mOut, mErr := r.ops(r.harness, "msg", echoThreads[0].ID, "bun ack ok"); code != 0 {
		t.Fatalf("msg bun failed (%d): %s %s", code, mOut, mErr)
	}
	waitFor(t, "bun plugin receives outbound and writes sent log", func() bool {
		raw, err := os.ReadFile(echoSentLog)
		return err == nil && strings.Contains(string(raw), "bun ack ok")
	})

	// 2. Shape 2 HTTP + SSE API directly for slack-ext adapter.
	inReq, _ := http.NewRequest("POST", baseURL+"/api/channels/inbound", strings.NewReader(`{"adapter":"slack-ext","channel":"C99","user_id":"U1","text":"hi via http","event_id":"http-1"}`))
	inReq.Header.Set("Authorization", "Bearer bun-tok")
	inReq.Header.Set("Content-Type", "application/json")
	inResp, err := http.DefaultClient.Do(inReq)
	if err != nil || inResp.StatusCode != 200 {
		t.Fatalf("Shape 2 inbound failed: %v %v", err, inResp)
	}
	var inParsed struct {
		Thread struct {
			ID string `json:"id"`
		} `json:"thread"`
	}
	_ = json.NewDecoder(inResp.Body).Decode(&inParsed)
	inResp.Body.Close()

	waitFor(t, "shape 2 inbound arrives in supervisor pane", func() bool {
		return strings.Contains(strings.Join(readLog(r.log), "\n"), "hi via http")
	})

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	sseReq, _ := http.NewRequestWithContext(ctx, "GET", baseURL+"/api/channels/outbox/stream?adapter=slack-ext", nil)
	sseReq.Header.Set("Authorization", "Bearer bun-tok")
	sseResp, err := http.DefaultClient.Do(sseReq)
	if err != nil {
		t.Fatal(err)
	}
	defer sseResp.Body.Close()
	sc := bufio.NewScanner(sseResp.Body)
	if !sc.Scan() || !strings.Contains(sc.Text(), "event: ready") {
		t.Fatalf("expected SSE ready, got %q", sc.Text())
	}

	if code, mOut, mErr := r.ops(r.harness, "msg", inParsed.Thread.ID, "sse ack ok"); code != 0 {
		t.Fatalf("msg slack-ext failed (%d): %s %s", code, mOut, mErr)
	}
	sawOutbox := false
	for sc.Scan() {
		if strings.Contains(sc.Text(), "event: outbox") {
			sawOutbox = true
			break
		}
	}
	if !sawOutbox {
		t.Fatalf("expected outbox SSE event: err=%v", sc.Err())
	}

	claimReq, _ := http.NewRequest("POST", baseURL+"/api/channels/outbox/claim", strings.NewReader(`{"adapter":"slack-ext"}`))
	claimReq.Header.Set("Authorization", "Bearer bun-tok")
	claimReq.Header.Set("Content-Type", "application/json")
	claimResp, err := http.DefaultClient.Do(claimReq)
	if err != nil || claimResp.StatusCode != 200 {
		t.Fatalf("claim failed: %v %v", err, claimResp)
	}
	var claimed struct {
		Item *struct {
			ID       string `json:"id"`
			Text     string `json:"text"`
			ClaimSeq uint64 `json:"claim_seq"`
		} `json:"item"`
	}
	_ = json.NewDecoder(claimResp.Body).Decode(&claimed)
	claimResp.Body.Close()
	if claimed.Item == nil || claimed.Item.Text != "sse ack ok" {
		t.Fatalf("unexpected claimed item: %+v", claimed)
	}

	ackBody := fmt.Sprintf(`{"claim_seq":%d}`, claimed.Item.ClaimSeq)
	ackReq, _ := http.NewRequest("POST", baseURL+"/api/channels/outbox/"+claimed.Item.ID+"/ack", strings.NewReader(ackBody))
	ackReq.Header.Set("Authorization", "Bearer bun-tok")
	ackReq.Header.Set("Content-Type", "application/json")
	ackResp, err := http.DefaultClient.Do(ackReq)
	if err != nil || ackResp.StatusCode != 200 {
		t.Fatalf("ack failed: %v %v", err, ackResp)
	}
	ackResp.Body.Close()
}
