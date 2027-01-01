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
	if code != 0 || !strings.Contains(out, "[meta-coordinator:e2e]") || !strings.Contains(out, "SwarmWait") || !strings.Contains(out, "skill: meta-coordinator") || strings.Contains(out, "<meta-coordinator-restore>") {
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

func TestAutoPromoteAndOptOutEndToEnd(t *testing.T) {
	r := newRig(t)
	caller, _ := r.lead()
	stateDir := filepath.Join(r.tmp, "state")
	cfgPath := filepath.Join(r.tmp, "config")
	r.extraEnv = []string{"TERMCTL_CONFIG=" + cfgPath}

	runHookAs := func(pane, event, stdin string, extra ...string) (int, string, string) {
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
		cmd.Env = append(cmd.Env, fmt.Sprintf("TMUX=%s,%s,0", r.socketPath, pid), "TMUX_PANE="+pane, "TERMCTL_STATE_DIR="+stateDir, "TERMCTL_CONFIG="+cfgPath)
		cmd.Env = append(cmd.Env, extra...)
		err := cmd.Run()
		code := 0
		if ee, ok := err.(*exec.ExitError); ok {
			code = ee.ExitCode()
		} else if err != nil {
			t.Fatal(err)
		}
		return code, out.String(), errb.String()
	}

	// 1. Fresh pane is silent.
	if code, out, stderr := runHookAs(caller, "prompt", `{"session_id":"e2e-ap-1"}`); code != 0 || out != "" {
		t.Fatalf("fresh caller should be silent: code=%d out=%q err=%q", code, out, stderr)
	}

	// 2. Spawning a worker via task new auto-promotes caller to Area Lead.
	workerLog := filepath.Join(r.tmp, "ap-worker.log")
	code, out, stderr := r.ops(caller, "task", "new", "generic", "--title", "ap-fix", "--brief", "do work", "--cwd", r.tmp, "--command", fakeCmd(workerLog), "--timeout", "60")
	if code != 0 {
		t.Fatalf("task new: code=%d out=%q err=%q", code, out, stderr)
	}
	tid := strings.Fields(out)[0]
	code, showOut, stderr := r.ops(caller, "task", "show", "--json", tid)
	if code != 0 {
		t.Fatalf("task show: code=%d out=%q err=%q", code, showOut, stderr)
	}
	var workerPane string
	for _, line := range strings.Split(showOut, "\n") {
		if strings.Contains(line, `"pane"`) {
			_, rest, _ := strings.Cut(line, ":")
			workerPane = strings.TrimPrefix(strings.Trim(strings.TrimSpace(rest), `",`), "tmux:")
			break
		}
	}
	if workerPane == "" {
		t.Fatalf("could not parse worker pane from %s", showOut)
	}
	if code, hOut, hErr := runHookAs(caller, "prompt", `{"session_id":"e2e-ap-1"}`); code != 0 || !strings.Contains(hOut, "[area-lead:") {
		t.Fatalf("expected [area-lead:] after task new: code=%d out=%q err=%q", code, hOut, hErr)
	}
	if code, stOut, stErr := r.ops(caller, "coordinator", "status"); code != 0 || !strings.Contains(stOut, "auto-lead: on") {
		t.Fatalf("expected auto-lead: on in status: code=%d out=%q err=%q", code, stOut, stErr)
	}

	// 3. Worker replying via msg to caller does NOT get promoted.
	if code, _, mErr := r.ops(workerPane, "msg", "tmux:"+caller, "status update"); code != 0 {
		t.Fatalf("worker msg up: code=%d err=%q", code, mErr)
	}
	if code, hOut, hErr := runHookAs(workerPane, "prompt", `{"session_id":"e2e-ap-w"}`); code != 0 || hOut != "" {
		t.Fatalf("worker replying up must stay silent: code=%d out=%q err=%q", code, hOut, hErr)
	}

	// 4. Attaching a lead (--sub-depth 1) upgrades caller to Sub-Coordinator.
	leadLog := filepath.Join(r.tmp, "ap-lead.log")
	subLead := r.tmux("new-window", "-d", "-P", "-F", "#{pane_id}", "-n", "sub-lead", "--", ompCmd(leadLog))
	waitFor(t, "sub-lead prompt", func() bool { return strings.Contains(r.tmux("capture-pane", "-p", "-t", subLead), "╰─") })
	if code, out, stderr := r.ops(caller, "attach", "tmux:"+subLead, "--name", "seg-a", "--sub-depth", "1"); code != 0 {
		t.Fatalf("attach --sub-depth 1: code=%d out=%q err=%q", code, out, stderr)
	}
	if code, hOut, hErr := runHookAs(caller, "prompt", `{"session_id":"e2e-ap-1"}`); code != 0 || !strings.Contains(hOut, "[meta-coordinator:") {
		t.Fatalf("expected [meta-coordinator:] after attach --sub-depth 1: code=%d out=%q err=%q", code, hOut, hErr)
	}

	// 5. Another fresh pane messaging the Sub-Coordinator becomes Lead Router.
	topLog := filepath.Join(r.tmp, "ap-top.log")
	topPane := r.tmux("new-window", "-d", "-P", "-F", "#{pane_id}", "-n", "top-router", "--", ompCmd(topLog))
	waitFor(t, "top-router prompt", func() bool { return strings.Contains(r.tmux("capture-pane", "-p", "-t", topPane), "╰─") })
	if code, _, mErr := r.ops(topPane, "msg", "tmux:"+caller, "route this"); code != 0 {
		t.Fatalf("top msg sub-coord: code=%d err=%q", code, mErr)
	}
	if code, hOut, hErr := runHookAs(topPane, "prompt", `{"session_id":"e2e-ap-top"}`); code != 0 || !strings.Contains(hOut, "[lead-router]") {
		t.Fatalf("expected [lead-router] after messaging sub-coord: code=%d out=%q err=%q", code, hOut, hErr)
	}

	// 6. coordinator off clears the role.
	if code, _, stderr := r.ops(topPane, "coordinator", "off"); code != 0 {
		t.Fatalf("coordinator off: code=%d err=%q", code, stderr)
	}
	if code, hOut, hErr := runHookAs(topPane, "prompt", `{"session_id":"e2e-ap-top"}`); code != 0 || hOut != "" {
		t.Fatalf("expected silent after coordinator off: code=%d out=%q err=%q", code, hOut, hErr)
	}

	// 7. Opt-out via TERMCTL_AUTO_ROLE=off and config space set auto-role off.
	optOutPane := r.tmux("new-window", "-d", "-P", "-F", "#{pane_id}", "-n", "opt-out", "--", ompCmd(filepath.Join(r.tmp, "opt.log")))
	waitFor(t, "opt-out prompt", func() bool { return strings.Contains(r.tmux("capture-pane", "-p", "-t", optOutPane), "╰─") })
	r.extraEnv = []string{"TERMCTL_CONFIG=" + cfgPath, "TERMCTL_AUTO_ROLE=off"}
	if code, out, stderr := r.ops(optOutPane, "task", "new", "generic", "--title", "no-promote", "--brief", "work", "--cwd", r.tmp, "--command", fakeCmd(filepath.Join(r.tmp, "np.log")), "--timeout", "60"); code != 0 {
		t.Fatalf("opt-out task new: code=%d out=%q err=%q", code, out, stderr)
	}
	if code, hOut, hErr := runHookAs(optOutPane, "prompt", `{"session_id":"e2e-ap-opt"}`, "TERMCTL_AUTO_ROLE=off"); code != 0 || hOut != "" {
		t.Fatalf("TERMCTL_AUTO_ROLE=off must silence auto-role hook: code=%d out=%q err=%q", code, hOut, hErr)
	}

	r.extraEnv = []string{"TERMCTL_CONFIG=" + cfgPath}
	if code, out, stderr := r.ops(optOutPane, "config", "space", r.tmp, "set", "auto-role", "off"); code != 0 {
		t.Fatalf("config space set off: code=%d out=%q err=%q", code, out, stderr)
	}
	if code, hOut, hErr := runHookAs(optOutPane, "prompt", fmt.Sprintf(`{"session_id":"e2e-ap-opt","cwd":%q}`, r.tmp)); code != 0 || hOut != "" {
		t.Fatalf("config space off must silence auto-role hook: code=%d out=%q err=%q", code, hOut, hErr)
	}
}
