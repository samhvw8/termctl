package e2e

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestCoordinatorAndHookEndToEnd(t *testing.T) {
	r := newRig(t)
	lead, _ := r.lead()
	stateDir := filepath.Join(r.tmp, "state")
	tx := filepath.Join(r.tmp, "agy-transcript.jsonl")
	if err := os.WriteFile(tx, []byte(`{"step_index":0,"type":"USER_INPUT","content":"hello"}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	note := filepath.Join(r.tmp, "meta-coordinator.md")

	runHook := func(event, stdin string) (int, string, string) {
		t.Helper()
		cmd := exec.Command(filepath.Join(binDir, "harness-ops"), "hook", event)
		cmd.Stdin = strings.NewReader(stdin)
		var out, errb bytes.Buffer
		cmd.Stdout, cmd.Stderr = &out, &errb
		for _, kv := range os.Environ() {
			if !strings.HasPrefix(kv, "ITERM_SESSION_ID=") && !strings.HasPrefix(kv, "REX_") && (!strings.HasPrefix(kv, "TMUX") || strings.HasPrefix(kv, "TMUX_TMPDIR=")) {
				cmd.Env = append(cmd.Env, kv)
			}
		}
		pid := strings.TrimSpace(r.tmux("display-message", "-p", "#{pid}"))
		cmd.Env = append(cmd.Env, fmt.Sprintf("TMUX=%s,%s,0", r.socketPath, pid), "TMUX_PANE="+lead, "TERMCTL_STATE_DIR="+stateDir)
		err := cmd.Run()
		code := 0
		if ee, ok := err.(*exec.ExitError); ok {
			code = ee.ExitCode()
		} else if err != nil {
			t.Fatal(err)
		}
		return code, out.String(), errb.String()
	}

	payload := fmt.Sprintf(`{"session_id":"e2e-coord","harness":"agy","agy_transcript_path":%q}`, tx)

	// 1. Before coordinator on: hook is silent.
	if code, out, stderr := runHook("prompt", payload); code != 0 || out != "" {
		t.Fatalf("before on: code=%d out=%q stderr=%q", code, out, stderr)
	}

	// 2. Turn coordinator on.
	if code, out, stderr := r.ops(lead, "coordinator", "on", "--note", note); code != 0 || !strings.Contains(out, "meta-coordinator on") {
		t.Fatalf("coordinator on: code=%d out=%q stderr=%q", code, out, stderr)
	}
	if code, out, stderr := r.ops(lead, "coordinator", "status"); code != 0 || !strings.Contains(out, "meta-coordinator: on") || !strings.Contains(out, note) {
		t.Fatalf("coordinator status: code=%d out=%q stderr=%q", code, out, stderr)
	}

	// 3. Normal turn: compact anchor (auto-named from project folder "e2e").
	code, out, stderr := runHook("prompt", payload)
	if code != 0 || !strings.Contains(out, "[meta-coordinator:e2e]") || !strings.Contains(out, "native swarm") || !strings.Contains(out, "skill: meta-coordinator") || strings.Contains(out, "<meta-coordinator-restore>") {
		t.Fatalf("anchor: code=%d out=%q stderr=%q", code, out, stderr)
	}

	// 4. Append CHECKPOINT -> full restore once.
	f, err := os.OpenFile(tx, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString(`{"step_index":1,"type":"CHECKPOINT","content":"# Resuming"}` + "\n")
	f.Close()

	code, out, stderr = runHook("prompt", payload)
	if code != 0 || !strings.Contains(out, "<meta-coordinator-restore>") || !strings.Contains(out, note) || !strings.Contains(out, "load skill meta-coordinator") || strings.Contains(out, "skills/agent-ops/meta-coordinator.md") {
		t.Fatalf("post-checkpoint restore: code=%d out=%q stderr=%q", code, out, stderr)
	}

	// 5. Next turn: back to compact anchor.
	code, out, stderr = runHook("prompt", payload)
	if code != 0 || strings.Contains(out, "<meta-coordinator-restore>") || !strings.Contains(out, "[meta-coordinator:e2e]") {
		t.Fatalf("post-restore anchor: code=%d out=%q stderr=%q", code, out, stderr)
	}

	// 6. Turn coordinator off -> silent again.
	if code, out, stderr := r.ops(lead, "coordinator", "off"); code != 0 || !strings.Contains(out, "meta-coordinator off") {
		t.Fatalf("coordinator off: code=%d out=%q stderr=%q", code, out, stderr)
	}
	if code, out, stderr := runHook("prompt", payload); code != 0 || out != "" {
		t.Fatalf("after off: code=%d out=%q stderr=%q", code, out, stderr)
	}

	// 7. Software Factory claim detection on a standalone pane.
	code, out, stderr = r.ops(lead, "board", "post", "--title", "Fix hook lease", "--oracle", "go test ./internal/harness", "--paths", "internal/harness/hook.go", "--risk", "low")
	if code != 0 {
		t.Fatalf("board post: code=%d out=%q stderr=%q", code, out, stderr)
	}
	boardID := strings.TrimSpace(out)
	if code, out, stderr := r.ops(lead, "board", "claim", boardID, "--ttl", "30m"); code != 0 {
		t.Fatalf("board claim: code=%d out=%q stderr=%q", code, out, stderr)
	}
	if code, out, stderr := runHook("session-start", payload); code != 0 || !strings.Contains(out, "<factory-worker-restore>") || !strings.Contains(out, boardID) || !strings.Contains(out, "load skill software-factory") {
		t.Fatalf("factory session-start: code=%d out=%q stderr=%q", code, out, stderr)
	}
	if code, out, stderr := runHook("prompt", payload); code != 0 || !strings.Contains(out, "[factory:"+boardID+"]") || !strings.Contains(out, "skill: software-factory") {
		t.Fatalf("factory prompt: code=%d out=%q stderr=%q", code, out, stderr)
	}
	if code, out, stderr := r.ops(lead, "board", "release", boardID, "--status", "verify", "--summary", "done"); code != 0 {
		t.Fatalf("board release: code=%d out=%q stderr=%q", code, out, stderr)
	}
	if code, out, stderr := runHook("prompt", payload); code != 0 || out != "" {
		t.Fatalf("after board release: code=%d out=%q stderr=%q", code, out, stderr)
	}
}
