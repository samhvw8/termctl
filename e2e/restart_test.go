package e2e

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// claudeCmd runs the fake as claude, so its pane reads as Claude Code.
func claudeCmd(t *testing.T, log string) string {
	t.Helper()
	bin := filepath.Join(binDir, "claude", "claude")
	if _, err := os.Stat(bin); err != nil {
		if err := os.MkdirAll(filepath.Dir(bin), 0o755); err != nil {
			t.Fatal(err)
		}
		copyFile(t, filepath.Join(binDir, "fakeharness"), bin)
	}
	return bin + " " + log
}

func scopeJSON(t *testing.T, r *rig, name string) map[string]any {
	t.Helper()
	code, out, stderr := r.ops(r.harness, "scope", "show", name, "--json")
	if code != 0 {
		t.Fatal(stderr)
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(out), &m); err != nil {
		t.Fatal(err)
	}
	return m
}

// A harness stopped and started again in its pane takes its scope up with the same session, and not with another.
func TestRestartedHarnessKeepsItsScope(t *testing.T) {
	r := newRig(t)
	w := tmux(t, "new-window", "-d", "-P", "-F", "#{pane_id}", "--", "env PS1='$ ' bash --norc --noprofile")
	start := func() {
		tmux(t, "send-keys", "-t", w, claudeCmd(t, filepath.Join(r.tmp, "w.log")), "Enter")
		waitFor(t, "claude in front", func() bool { return tmux(t, "display-message", "-p", "-t", w, "#{pane_current_command}") == "claude" })
	}
	start()
	if code, _, stderr := r.ops(r.harness, "attach", "tmux:"+w, "--name", "area", "--sub-depth", "1", "--tree-max", "5"); code != 0 {
		t.Fatal(stderr)
	}
	const own, other = "053aced6-7b32-4c5d-ab0d-8fcf850e1cae", "11111111-7b32-4c5d-ab0d-8fcf850e1cae"
	call := func(session string) {
		t.Setenv("CLAUDE_CODE_SESSION_ID", session)
		if code, _, stderr := r.ops(w, "whoami"); code != 0 {
			t.Fatal(stderr)
		}
	}
	call(own)
	first := scopeJSON(t, r, "area")
	tmux(t, "send-keys", "-t", w, "C-d")
	waitFor(t, "exited", func() bool { return scopeJSON(t, r, "area")["state"] == "exited" })
	if _, out, _ := r.ops(r.harness, "resume", "area"); !strings.Contains(out, "claude --resume "+own) {
		t.Fatal(out)
	}
	start()
	call(other)
	if s := scopeJSON(t, r, "area"); s["state"] != "exited" {
		t.Fatalf("a stranger inherited the role: %v", s)
	}
	call(own)
	s := scopeJSON(t, r, "area")
	for _, k := range []string{"state", "lease", "sub_depth", "tree_max", "owner"} {
		if s[k] != first[k] {
			t.Fatalf("%s: %v, was %v", k, s[k], first[k])
		}
	}
}
