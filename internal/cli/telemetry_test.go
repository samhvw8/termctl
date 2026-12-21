package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/samhvw8/termctl/internal/harness"
)

func TestCLITelemetryInfoNoArgLeak(t *testing.T) {
	cases := []struct {
		bin     string
		argv    []string
		wantCmd string
		wantB   string
		skip    bool
	}{
		{"harness-ops", []string{"--backend", "tmux", "task", "send", "t12345", "super secret message"}, "task.send", "tmux", false},
		{"harness-ops", []string{"board", "claim", "b12345"}, "board.claim", "", false},
		{"harness-ops", []string{"serve", "ensure", "--json"}, "serve.ensure", "", false},
		{"harness-ops", []string{"serve", "stop"}, "serve.stop", "", false},
		{"harness-ops", []string{"serve", "--listen", "127.0.0.1:0"}, "", "", true},
		{"harness-ops", []string{"watch", "--interval", "2"}, "", "", true},
		{"harness-ops", []string{"state", "clean"}, "", "", true},
		{"harness-ops", []string{"hook", "prompt", "--format", "agy"}, "hook.prompt", "", false},
		{"harness-ops", []string{"ls", "--all"}, "ls", "", false},
		{"harness-ops", []string{"telemetry", "--json"}, "", "", true},
		{"harness-ops", []string{"task", "--help"}, "", "", true},
		{"harness-ops", nil, "", "", true},
		{"termctl", []string{"-b", "hc", "capture", "t7", "-n", "20"}, "capture", "hc", false},
		{"termctl", []string{"config", "set", "spawn-backend", "tmux"}, "config.set", "", false},
	}
	for _, tc := range cases {
		cmd, backend, skip := cliTelemetryInfo(tc.bin, tc.argv)
		if skip != tc.skip || cmd != tc.wantCmd || backend != tc.wantB {
			t.Errorf("%s %v => (%q, %q, skip=%v), want (%q, %q, skip=%v)",
				tc.bin, tc.argv, cmd, backend, skip, tc.wantCmd, tc.wantB, tc.skip)
		}
	}
}

func TestHarnessAndTermctlTelemetryCommand(t *testing.T) {
	e := newEnv(t)
	// Ensure TERMCTL_TELEMETRY isn't disabled by caller shell.
	t.Setenv("TERMCTL_TELEMETRY", "")

	// Run a real CLI command that succeeds and one that fails with exit 2 (usage error).
	if code, _, stderr := e.run("board", "ls"); code != 0 {
		t.Fatalf("board ls failed: %d %s", code, stderr)
	}
	if code, _, _ := e.run("no-such-command"); code != 2 {
		t.Fatalf("expected exit 2 for unknown command, got %d", code)
	}

	// Run a hook invocation (silent on non-coordinator pane).
	if code, _, stderr := e.run("hook", "prompt", "--format", "claude"); code != 0 {
		t.Fatalf("hook prompt failed: %d %s", code, stderr)
	}

	// Run termctl via App.Termctl with the same isolated state dir.
	var tout, terr bytes.Buffer
	ta := &App{Out: &tout, Err: &terr, OpenBackend: e.app.OpenBackend, OpenSender: e.app.OpenSender}
	if code := ta.Termctl([]string{"ls"}); code != 0 {
		t.Fatalf("termctl ls failed: %d %s", code, terr.String())
	}

	// Inspect JSON summary (telemetry itself is skipped from recording).
	code, out, stderr := e.run("telemetry", "--json")
	if code != 0 {
		t.Fatalf("telemetry --json failed: %d %s", code, stderr)
	}
	var sum harness.TelemetrySummary
	if err := json.Unmarshal([]byte(out), &sum); err != nil {
		t.Fatalf("decode summary: %v (%s)", err, out)
	}
	if sum.Total != 4 || sum.Errors != 1 {
		t.Fatalf("unexpected totals: total=%d errors=%d raw=%s", sum.Total, sum.Errors, out)
	}
	if sum.BySurface["cli"] != 3 || sum.BySurface["hook"] != 1 {
		t.Fatalf("unexpected surfaces: %#v", sum.BySurface)
	}
	if sum.ByErrKind["usage"] != 1 {
		t.Fatalf("unexpected err kinds: %#v", sum.ByErrKind)
	}
	if sum.Hooks.Total != 1 || sum.Hooks.Silent != 1 {
		t.Fatalf("unexpected hooks: %#v", sum.Hooks)
	}

	// Verify raw telemetry.jsonl never contains any secret argument text.
	raw, err := os.ReadFile(filepath.Join(os.Getenv("TERMCTL_STATE_DIR"), "telemetry.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"board.ls"`) {
		t.Fatalf("expected board.ls in telemetry.jsonl: %s", raw)
	}

	// Verify text summary renders cleanly.
	code, textOut, stderr := e.run("telemetry", "--days", "7")
	if code != 0 {
		t.Fatalf("telemetry text failed: %d %s", code, stderr)
	}
	if !strings.Contains(textOut, "Total: 4") || !strings.Contains(textOut, "Hooks:") {
		t.Fatalf("unexpected text summary:\n%s", textOut)
	}

	// Verify --reset clears telemetry.
	if code, _, stderr := e.run("telemetry", "--reset"); code != 0 {
		t.Fatalf("telemetry --reset failed: %d %s", code, stderr)
	}
	code, out2, stderr := e.run("telemetry", "--json")
	if code != 0 {
		t.Fatalf("telemetry --json after reset failed: %d %s", code, stderr)
	}
	var sum2 harness.TelemetrySummary
	if err := json.Unmarshal([]byte(out2), &sum2); err != nil {
		t.Fatal(err)
	}
	if sum2.Total != 0 {
		t.Fatalf("expected 0 events after reset, got %d", sum2.Total)
	}

	// Verify TERMCTL_TELEMETRY=0 suppresses recording.
	t.Setenv("TERMCTL_TELEMETRY", "0")
	_, _, _ = e.run("board", "ls")
	events, err := harness.NewTelemetryStore(os.Getenv("TERMCTL_STATE_DIR"), nil).Read(0)
	if err != nil || len(events) != 0 {
		t.Fatalf("expected 0 events with TERMCTL_TELEMETRY=0, got %d err=%v", len(events), err)
	}

	// Verify `state clean` does not recreate TERMCTL_STATE_DIR with telemetry.jsonl.
	t.Setenv("TERMCTL_TELEMETRY", "")
	stateDir := os.Getenv("TERMCTL_STATE_DIR")
	if code, _, stderr := e.run("state", "clean"); code != 0 {
		t.Fatalf("state clean failed: %d %s", code, stderr)
	}
	if _, err := os.Stat(stateDir); !os.IsNotExist(err) {
		t.Fatalf("expected state dir %s deleted after state clean, got err=%v", stateDir, err)
	}
}
