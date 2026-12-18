package e2e

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestFactoryAdversarialBoardContentionAndTTLReclaim(t *testing.T) {
	r := newRig(t)

	postSpec := func(title, paths string) string {
		t.Helper()
		code, out, errOut := r.ops(r.harness, "board", "post",
			"--title", title,
			"--oracle", "go test ./...",
			"--paths", paths,
			"--project", r.tmp,
			"--risk", "medium",
			"--json",
		)
		if code != 0 {
			t.Fatalf("board post %q failed (%d): %s %s", title, code, out, errOut)
		}
		var it struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal([]byte(out), &it); err != nil {
			t.Fatalf("decode board post: %v (%s)", err, out)
		}
		return it.ID
	}

	id1 := postSpec("Hardening server", "internal/web/server.go")
	id2 := postSpec("Overlapping web glob", "internal/web/*.go")
	id3 := postSpec("Disjoint TUI keys", "internal/tui/keys.go")

	// Worker 1 (r.harness) claims spec 1 with a short 1s TTL.
	if code, out, errOut := r.ops(r.harness, "board", "claim", id1, "--ttl", "1s", "--json"); code != 0 {
		t.Fatalf("worker 1 claim id1 failed (%d): %s %s", code, out, errOut)
	}

	// Worker 2 (r.sender) is refused on overlapping spec 2, but can claim disjoint spec 3.
	if code, out, _ := r.ops(r.sender, "board", "claim", id2, "--ttl", "30s", "--json"); code == 0 {
		t.Fatalf("expected overlapping claim on %s to be refused, got output %s", id2, out)
	}
	if code, out, errOut := r.ops(r.sender, "board", "claim", id3, "--ttl", "30s", "--json"); code != 0 {
		t.Fatalf("worker 2 claim disjoint id3 failed (%d): %s %s", code, out, errOut)
	}

	// After spec 1 TTL expires, Worker 2 reclaims it and moves it through verify -> needs-human -> done.
	time.Sleep(1300 * time.Millisecond)
	if code, out, errOut := r.ops(r.sender, "board", "claim", id1, "--ttl", "30s", "--json"); code != 0 {
		t.Fatalf("worker 2 TTL reclaim id1 failed (%d): %s %s", code, out, errOut)
	}
	if code, out, errOut := r.ops(r.sender, "board", "release", id1, "--status", "verify", "--summary", "checks pass", "--json"); code != 0 {
		t.Fatalf("release verify failed (%d): %s %s", code, out, errOut)
	}
	if code, out, errOut := r.ops(r.sender, "board", "release", id1, "--status", "needs-human", "--force", "--json"); code != 0 {
		t.Fatalf("release needs-human failed (%d): %s %s", code, out, errOut)
	}
	if code, out, errOut := r.ops(r.sender, "board", "release", id1, "--status", "done", "--force", "--json"); code != 0 {
		t.Fatalf("release done failed (%d): %s %s", code, out, errOut)
	}

	code, out, errOut := r.ops(r.sender, "board", "show", id1, "--json")
	if code != 0 {
		t.Fatalf("board show %s failed (%d): %s %s", id1, code, out, errOut)
	}
	var finalItem struct {
		Status string `json:"status"`
	}
	if err := json.Unmarshal([]byte(out), &finalItem); err != nil {
		t.Fatalf("decode board show: %v", err)
	}
	if finalItem.Status != "done" {
		t.Fatalf("expected final status=done, got %q", finalItem.Status)
	}
}

func TestAdversarialAskWebServeAndSanitizedWakeup(t *testing.T) {
	r := newRig(t)

	// Worker creates an ask with ANSI/OSC/newline injection and a poisoned system artifact path.
	code, out, errOut := r.ops(r.harness, "ask",
		"--title", "Ship\x1b]52;c;YQ==\x07\nInjected",
		"--summary", "Line1\x1b[31mRed\x1b[0m\r\nLine2",
		"--artifact", "/etc/passwd",
		"--project", "/etc",
		"--risk", "high",
		"--option", "*Approve:Proceed",
		"--json",
	)
	if code != 0 {
		t.Fatalf("ask failed (%d): %s %s", code, out, errOut)
	}
	var askResp struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal([]byte(out), &askResp); err != nil {
		t.Fatalf("decode ask: %v (%s)", err, out)
	}

	bin := filepath.Join(binDir, "harness-ops")
	const tok = "adv-secret-token"
	cmd := exec.Command(bin, "--backend", "tmux", "-L", r.socket, "serve",
		"--listen", "127.0.0.1:0",
		"--token", tok,
		"--require-auth",
	)
	cmd.Env = append(os.Environ(), "TERMCTL_STATE_DIR="+filepath.Join(r.tmp, "state"))
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})

	sc := bufio.NewScanner(stdout)
	if !sc.Scan() {
		t.Fatalf("serve did not emit listening URL: %v", sc.Err())
	}
	line := sc.Text()
	idx := strings.Index(line, "http://")
	if idx < 0 {
		t.Fatalf("unexpected serve line: %q", line)
	}
	baseURL := strings.TrimSpace(line[idx:])
	host := strings.TrimPrefix(baseURL, "http://")

	// 1. Unauthenticated access must return 401.
	resp, err := http.Get(baseURL + "/api/snapshot")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 unauthenticated GET /api/snapshot, got %d", resp.StatusCode)
	}

	authedReq := func(method, path, body string, extra map[string]string) *http.Response {
		t.Helper()
		var bodyR io.Reader
		if body != "" {
			bodyR = strings.NewReader(body)
		}
		req, err := http.NewRequest(method, baseURL+path, bodyR)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+tok)
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		for k, v := range extra {
			req.Header.Set(k, v)
		}
		r2, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		return r2
	}

	// 2. Backend isolation: /api/snapshot must only return tmux panes from this private socket.
	resp = authedReq("GET", "/api/snapshot", "", nil)
	if resp.StatusCode != 200 {
		t.Fatalf("snapshot failed: %d", resp.StatusCode)
	}
	var snap struct {
		Fleet []struct {
			Backend string `json:"backend"`
		} `json:"fleet"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&snap)
	resp.Body.Close()
	if len(snap.Fleet) == 0 {
		t.Fatal("expected live tmux panes in snapshot")
	}
	for _, fp := range snap.Fleet {
		if fp.Backend != "tmux" {
			t.Fatalf("scoped serve leaked non-tmux pane backend=%q", fp.Backend)
		}
	}

	// 3. Poisoned Origin/Referer on cookie-style POST (without Bearer) must return 403.
	for _, hdrs := range []map[string]string{
		{"Origin": "http://evil.com@" + host},
		{"Referer": "https://evil.com/csrf"},
	} {
		req, _ := http.NewRequest("POST", baseURL+"/api/board", strings.NewReader(`{"title":"x","oracle":"y"}`))
		req.Header.Set("Content-Type", "application/json")
		for k, v := range hdrs {
			req.Header.Set(k, v)
		}
		r2, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		r2.Body.Close()
		if r2.StatusCode != http.StatusForbidden {
			t.Fatalf("expected 403 for CSRF header %v, got %d", hdrs, r2.StatusCode)
		}
	}

	// 4. Poisoned /etc/passwd artifact preview must be blank.
	resp = authedReq("GET", "/api/inbox/"+askResp.ID, "", nil)
	if resp.StatusCode != 200 {
		t.Fatalf("get ask failed: %d", resp.StatusCode)
	}
	var detail struct {
		ArtifactPreview string `json:"artifact_preview"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&detail)
	resp.Body.Close()
	if detail.ArtifactPreview != "" {
		t.Fatalf("leaked /etc/passwd preview: %q", detail.ArtifactPreview)
	}

	// 5. Replying with escape sequences & newlines delivers a sanitized single-line notice.
	resp = authedReq("POST", "/api/inbox/"+askResp.ID+"/reply", `{"text":"ship\u001b]52;c;evil\u0007\nrm -rf /"}`, nil)
	if resp.StatusCode != 200 {
		t.Fatalf("reply failed: %d", resp.StatusCode)
	}
	resp.Body.Close()

	waitFor(t, "sanitized ask reply notice on worker log", func() bool {
		lines := readLog(r.log)
		joined := strings.Join(lines, "\n")
		return strings.Contains(joined, "ship") && strings.Contains(joined, "rm -rf /")
	})
	for _, logLine := range readLog(r.log) {
		if strings.ContainsRune(logLine, '\x1b') || strings.ContainsRune(logLine, '\x07') {
			t.Fatalf("raw escape/BEL leaked into worker log: %q", logLine)
		}
		if strings.HasPrefix(strings.TrimSpace(logLine), "rm -rf /") {
			t.Fatalf("newline broke reply notice into separate command line: %q", logLine)
		}
	}
}

func TestMobileNarrowTUITriageE2E(t *testing.T) {
	r := newRig(t)

	// Seed an ask with OSC/CSI payload and a board item.
	code, out, errOut := r.ops(r.harness, "ask",
		"--title", "Narrow\x1b]52;c;YQ==\x07MobileAsk",
		"--summary", "Tap\x1b[31mapprove\x1b[0m",
		"--body", "Extra\x07body line 1",
		"--risk", "high",
		"--option", "*Approve",
		"--json",
	)
	if code != 0 {
		t.Fatalf("ask failed (%d): %s %s", code, out, errOut)
	}
	var askResp struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal([]byte(out), &askResp); err != nil {
		t.Fatalf("decode ask: %v (%s)", err, out)
	}
	if code, out, errOut := r.ops(r.sender, "board", "post", "--title", "NarrowSpec", "--oracle", "go test", "--risk", "low"); code != 0 {
		t.Fatalf("board post failed (%d): %s %s", code, out, errOut)
	}

	stateDir := filepath.Join(r.tmp, "state")
	bin := filepath.Join(binDir, "harness-ops")
	uiCmd := fmt.Sprintf("env TERMCTL_STATE_DIR=%q %q --backend tmux -L %q ui", stateDir, bin, r.socket)
	tuiPane := strings.TrimSpace(r.tmux("new-window", "-P", "-F", "#{pane_id}", "-n", "tui-mobile", uiCmd))
	// Force narrow 50x24 mobile dimensions so renderDetail/renderList hit narrow layout.
	_ = r.tmux("resize-window", "-t", tuiPane, "-x", "50", "-y", "24")

	waitFor(t, "50x24 TUI renders Inbox(1)", func() bool {
		scr := r.tmux("capture-pane", "-p", "-t", tuiPane)
		return strings.Contains(scr, "termctl") && strings.Contains(scr, "Inbox(1)")
	})

	// Toggle preview (p), verify no raw BEL/OSC sequences leaked, then approve (a) and quit (q).
	_ = r.tmux("send-keys", "-t", tuiPane, "p")
	waitFor(t, "TUI renders Extra body preview", func() bool {
		scr := r.tmux("capture-pane", "-p", "-t", tuiPane)
		return strings.Contains(scr, "Extra")
	})
	rawEscScr := r.tmux("capture-pane", "-p", "-e", "-t", tuiPane)
	if strings.Contains(rawEscScr, "\x1b]") || strings.Contains(rawEscScr, "\x07") {
		t.Fatalf("50x24 TUI leaked untrusted OSC/BEL sequence: %q", rawEscScr)
	}

	_ = r.tmux("send-keys", "-t", tuiPane, "a")
	waitFor(t, "ask answered by narrow TUI", func() bool {
		c, s, _ := r.ops(r.sender, "inbox", "show", askResp.ID, "--json")
		if c != 0 {
			return false
		}
		var item struct {
			Status string `json:"status"`
		}
		_ = json.Unmarshal([]byte(s), &item)
		return item.Status == "answered"
	})

	_ = r.tmux("send-keys", "-t", tuiPane, "q")
}
