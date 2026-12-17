package e2e

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestFactoryBoardE2E(t *testing.T) {
	r := newRig(t)

	code, out1, stderr := r.ops(r.sender, "board", "post",
		"--title", "Fix parser",
		"--oracle", "go test ./internal/cli",
		"--paths", "internal/cli/args.go",
		"--risk", "low",
	)
	if code != 0 {
		t.Fatalf("board post 1: %d err=%s", code, stderr)
	}
	id1 := strings.TrimSpace(out1)

	code, out2, stderr := r.ops(r.sender, "board", "post",
		"--title", "Refactor cli",
		"--oracle", "go test ./internal/cli",
		"--paths", "internal/cli/*",
		"--risk", "medium",
	)
	if code != 0 {
		t.Fatalf("board post 2: %d err=%s", code, stderr)
	}
	id2 := strings.TrimSpace(out2)

	if code, _, stderr := r.ops(r.sender, "board", "claim", id1, "--owner", "worker-1", "--ttl", "10m"); code != 0 {
		t.Fatalf("claim 1: %d err=%s", code, stderr)
	}
	if code, _, _ := r.ops(r.sender, "board", "claim", id2, "--owner", "worker-2", "--ttl", "10m"); code != 6 {
		t.Fatalf("overlapping claim should exit 6, got %d", code)
	}
	if code, _, stderr := r.ops(r.sender, "board", "renew", id1, "--owner", "worker-1", "--ttl", "20m"); code != 0 {
		t.Fatalf("renew: %d err=%s", code, stderr)
	}
	if code, _, stderr := r.ops(r.sender, "board", "release", id1, "--owner", "worker-1", "--status", "done", "--summary", "all green"); code != 0 {
		t.Fatalf("release: %d err=%s", code, stderr)
	}
	code, showOut, stderr := r.ops(r.sender, "board", "show", id1, "--json")
	if code != 0 {
		t.Fatalf("show: %d err=%s", code, stderr)
	}
	var got struct {
		Status  string `json:"status"`
		Summary string `json:"summary"`
	}
	if err := json.Unmarshal([]byte(showOut), &got); err != nil || got.Status != "done" || got.Summary != "all green" {
		t.Fatalf("unexpected board show: %s err=%v", showOut, err)
	}
}

func TestAskAndInboxReplyE2E(t *testing.T) {
	r := newRig(t)

	// Fakeharness pane creates an async ask; replying from sender delivers wake-up text to fakeh.
	code, out, stderr := r.ops(r.harness, "ask",
		"--title", "Pick rollout",
		"--summary", "Canary or full?",
		"--option", "*Canary:10%",
		"--option", "Full:100%",
	)
	if code != 0 {
		t.Fatalf("ask: %d err=%s", code, stderr)
	}
	askID := strings.TrimSpace(out)

	if code, _, stderr := r.ops(r.sender, "inbox", "reply", askID, "--pick", "1", "--note", "watch errors", "--by", "e2e"); code != 0 {
		t.Fatalf("inbox reply: %d err=%s", code, stderr)
	}
	waitFor(t, "inbox reply notice in fakeharness log", func() bool {
		lines := readLog(r.log)
		joined := strings.Join(lines, "\n")
		return strings.Contains(joined, askID) && strings.Contains(joined, "Canary") && strings.Contains(joined, "watch errors")
	})

	// Synchronous ask --wait unblocks when inbox reply arrives.
	waitDone := make(chan struct {
		code int
		out  string
		err  string
	}, 1)
	go func() {
		c, o, e := r.ops(r.harness, "ask", "--title", "Blocking approval", "--option", "Allow", "--wait", "--timeout", "10", "--json")
		waitDone <- struct {
			code int
			out  string
			err  string
		}{c, o, e}
	}()

	var waitAskID string
	waitFor(t, "blocking ask appears in inbox", func() bool {
		c, o, _ := r.ops(r.sender, "inbox", "ls", "--json")
		if c != 0 {
			return false
		}
		var items []struct {
			ID     string `json:"id"`
			Status string `json:"status"`
			Title  string `json:"title"`
		}
		if json.Unmarshal([]byte(o), &items) != nil {
			return false
		}
		for _, it := range items {
			if it.Status == "pending" && it.Title == "Blocking approval" {
				waitAskID = it.ID
				return true
			}
		}
		return false
	})
	if code, _, stderr := r.ops(r.sender, "inbox", "reply", waitAskID, "--pick", "1", "--by", "e2e"); code != 0 {
		t.Fatalf("reply to waiting ask: %d err=%s", code, stderr)
	}
	res := <-waitDone
	if res.code != 0 || !strings.Contains(res.out, `"status": "answered"`) {
		t.Fatalf("ask --wait result: code=%d out=%s err=%s", res.code, res.out, res.err)
	}
}

func TestInteractiveTUIInTmuxE2E(t *testing.T) {
	r := newRig(t)

	code, out, stderr := r.ops(r.harness, "ask",
		"--title", "TUI decision test",
		"--summary", "Approve via TUI?",
		"--option", "*Proceed",
		"--option", "Skip",
	)
	if code != 0 {
		t.Fatalf("ask: %d err=%s", code, stderr)
	}
	askID := strings.TrimSpace(out)

	if code, _, stderr := r.ops(r.sender, "board", "post", "--title", "TUI board item", "--oracle", "true"); code != 0 {
		t.Fatalf("board post: %d err=%s", code, stderr)
	}

	bin := filepath.Join(binDir, "harness-ops")
	stateDir := filepath.Join(r.tmp, "state")
	uiCmd := fmt.Sprintf("env TERMCTL_STATE_DIR=%q %q --backend tmux -L %q ui", stateDir, bin, r.socket)
	uiPane := r.tmux("new-window", "-d", "-P", "-F", "#{pane_id}", "-n", "tui", "--", "sh", "-c", uiCmd)

	waitFor(t, "TUI renders Inbox(1)", func() bool {
		cap := r.tmux("capture-pane", "-p", "-t", uiPane)
		return strings.Contains(cap, "Inbox(1)") && strings.Contains(cap, "TUI decision test")
	})

	// Pick option 1, switch to Board tab, then quit with q.
	r.tmux("send-keys", "-t", uiPane, "1")
	waitFor(t, "TUI answered item", func() bool {
		c, o, _ := r.ops(r.sender, "inbox", "show", askID, "--json")
		return c == 0 && strings.Contains(o, `"status": "answered"`)
	})
	r.tmux("send-keys", "-t", uiPane, "Tab")
	waitFor(t, "TUI switches to Board tab", func() bool {
		cap := r.tmux("capture-pane", "-p", "-t", uiPane)
		return strings.Contains(cap, "TUI board item")
	})
	r.tmux("send-keys", "-t", uiPane, "q")
	waitFor(t, "TUI exits cleanly", func() bool {
		out, err := exec.Command("tmux", "-L", r.socket, "list-panes", "-a", "-F", "#{pane_id}").CombinedOutput()
		if err != nil {
			return false
		}
		return !strings.Contains(string(out), uiPane)
	})
}

func TestWebInboxServeE2E(t *testing.T) {
	r := newRig(t)

	code, out, stderr := r.ops(r.harness, "ask",
		"--title", "Web approval test",
		"--summary", "Ship from web?",
		"--option", "*Yes",
	)
	if code != 0 {
		t.Fatalf("ask: %d err=%s", code, stderr)
	}
	askID := strings.TrimSpace(out)

	bin := filepath.Join(binDir, "harness-ops")
	cmd := exec.Command(bin, "--backend", "tmux", "-L", r.socket, "serve", "--listen", "127.0.0.1:0", "--token", "secret123")
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "ITERM_SESSION_ID=") && !strings.HasPrefix(kv, "REX_") && (!strings.HasPrefix(kv, "TMUX") || strings.HasPrefix(kv, "TMUX_TMPDIR=")) {
			cmd.Env = append(cmd.Env, kv)
		}
	}
	cmd.Env = append(cmd.Env, "TERMCTL_STATE_DIR="+filepath.Join(r.tmp, "state"))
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
		t.Fatalf("serve did not print listening URL: err=%v", sc.Err())
	}
	line := sc.Text()
	baseURL := strings.TrimSpace(strings.TrimPrefix(line, "listening on "))
	if !strings.HasPrefix(baseURL, "http://127.0.0.1:") {
		t.Fatalf("unexpected serve line: %q", line)
	}

	// Unauthenticated /api/snapshot returns 401; GET / returns 200 HTML.
	resp, err := http.Get(baseURL + "/")
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("GET /: resp=%v err=%v", resp, err)
	}
	resp.Body.Close()

	resp, err = http.Get(baseURL + "/api/snapshot")
	if err != nil || resp.StatusCode != 401 {
		t.Fatalf("unauth /api/snapshot: resp=%v err=%v", resp, err)
	}
	resp.Body.Close()

	// Bearer token snapshot & reply.
	req, _ := http.NewRequest("GET", baseURL+"/api/snapshot", nil)
	req.Header.Set("Authorization", "Bearer secret123")
	resp, err = http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("auth /api/snapshot: resp=%v err=%v", resp, err)
	}
	resp.Body.Close()

	repReq, _ := http.NewRequest("POST", baseURL+"/api/inbox/"+askID+"/reply", strings.NewReader(`{"pick":"1"}`))
	repReq.Header.Set("Authorization", "Bearer secret123")
	repReq.Header.Set("Content-Type", "application/json")
	resp, err = http.DefaultClient.Do(repReq)
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("POST reply: resp=%v err=%v", resp, err)
	}
	resp.Body.Close()

	waitFor(t, "web reply delivered to fakeharness", func() bool {
		return strings.Contains(strings.Join(readLog(r.log), "\n"), askID)
	})

	// PNG screenshot of real tmux pane.
	imgReq, err := http.NewRequest("GET", baseURL+"/api/panes/tmux/"+url.PathEscape("tmux:"+r.harness)+"/image?px=10", nil)
	if err != nil {
		t.Fatal(err)
	}
	imgReq.Header.Set("Authorization", "Bearer secret123")
	resp, err = http.DefaultClient.Do(imgReq)
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("GET pane image: resp=%v err=%v", resp, err)
	}
	var img bytes.Buffer
	_, _ = img.ReadFrom(resp.Body)
	resp.Body.Close()
	if !bytes.HasPrefix(img.Bytes(), []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}) {
		t.Fatalf("invalid PNG bytes (%d bytes)", img.Len())
	}
	_ = time.Millisecond
}
