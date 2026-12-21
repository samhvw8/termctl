package e2e

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestServeEnsureSingletonStatusAndStop(t *testing.T) {
	stateDir := filepath.Join(t.TempDir(), "state")
	bin := filepath.Join(binDir, "harness-ops")

	run := func(args ...string) (int, string, string) {
		t.Helper()
		cmd := exec.Command(bin, args...)
		cmd.Env = append(os.Environ(), "TERMCTL_STATE_DIR="+stateDir)
		var out, errb bytes.Buffer
		cmd.Stdout, cmd.Stderr = &out, &errb
		err := cmd.Run()
		code := 0
		if ee, ok := err.(*exec.ExitError); ok {
			code = ee.ExitCode()
		} else if err != nil {
			t.Fatal(err)
		}
		return code, out.String(), errb.String()
	}
	defer func() {
		_, _, _ = run("serve", "stop")
	}()

	// 1. Start singleton server on ephemeral loopback port.
	code, out, stderr := run("--backend", "tmux", "-L", "termctl-nonexistent-e2e-sock", "serve", "ensure", "--listen", "127.0.0.1:0", "--json")
	if code != 0 {
		t.Fatalf("serve ensure 1 failed: code=%d out=%q stderr=%q", code, out, stderr)
	}
	var info1 struct {
		PID   int    `json:"pid"`
		Addr  string `json:"addr"`
		URL   string `json:"url"`
		Token string `json:"token"`
	}
	if err := json.Unmarshal([]byte(out), &info1); err != nil {
		t.Fatalf("parse info1: %v (%q)", err, out)
	}
	if info1.PID <= 0 || info1.Addr == "" || len(info1.Token) < 16 {
		t.Fatalf("bad info1: %+v", info1)
	}

	// Verify serve.json is 0600.
	st, err := os.Stat(filepath.Join(stateDir, "serve.json"))
	if err != nil {
		t.Fatal(err)
	}
	if st.Mode().Perm() != 0o600 {
		t.Fatalf("serve.json perm = %o, want 0600", st.Mode().Perm())
	}

	// 2. Second ensure reuses the exact same PID and URL.
	code, out2, stderr2 := run("--backend", "tmux", "-L", "termctl-nonexistent-e2e-sock", "serve", "ensure", "--listen", "127.0.0.1:0", "--json")
	if code != 0 {
		t.Fatalf("serve ensure 2 failed: code=%d out=%q stderr=%q", code, out2, stderr2)
	}
	var info2 struct {
		PID int    `json:"pid"`
		URL string `json:"url"`
	}
	if err := json.Unmarshal([]byte(out2), &info2); err != nil {
		t.Fatal(err)
	}
	if info2.PID != info1.PID || info2.URL != info1.URL {
		t.Fatalf("ensure did not reuse singleton: first=%+v second=%+v", info1, info2)
	}

	// 3. Unauthenticated snapshot is refused (401); authenticated succeeds (200).
	resp, err := http.Get(info1.URL + "/api/snapshot?fleet=0")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated snapshot = %d, want 401", resp.StatusCode)
	}

	req, _ := http.NewRequest("GET", info1.URL+"/api/snapshot?fleet=0", nil)
	req.Header.Set("Authorization", "Bearer "+info1.Token)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("authenticated snapshot = %d, want 200", resp.StatusCode)
	}

	// 4. Raw HTTP/1.0 SSE attaches cleanly.
	conn, err := net.DialTimeout("tcp", info1.Addr, 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	_, _ = fmt.Fprintf(conn, "GET /api/events HTTP/1.0\r\nHost: %s\r\nAccept: text/event-stream\r\nAuthorization: Bearer %s\r\n\r\n", info1.Addr, info1.Token)
	br := bufio.NewReader(conn)
	sawReady := false
	for i := 0; i < 20; i++ {
		line, err := br.ReadString('\n')
		if err != nil {
			t.Fatalf("SSE read error: %v", err)
		}
		if strings.HasPrefix(line, "event: ready") {
			sawReady = true
			break
		}
	}
	if !sawReady {
		t.Fatal("missing event: ready")
	}

	// 5. Status reports running; stop shuts down and removes serve.json.
	code, stOut, _ := run("serve", "status", "--json")
	if code != 0 || !strings.Contains(stOut, `"running":true`) {
		t.Fatalf("serve status: code=%d out=%q", code, stOut)
	}
	code, stopOut, stopErr := run("serve", "stop", "--json")
	if code != 0 || !strings.Contains(stopOut, `"stopped":true`) {
		t.Fatalf("serve stop: code=%d out=%q err=%q", code, stopOut, stopErr)
	}
	if _, err := os.Stat(filepath.Join(stateDir, "serve.json")); !os.IsNotExist(err) {
		t.Fatalf("expected serve.json removed after stop, err=%v", err)
	}
}
