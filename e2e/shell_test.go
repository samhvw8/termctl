package e2e

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A message to a pane back at its shell was run by the shell as a command.
func TestMessageToAShellIsRefused(t *testing.T) {
	r := newRig(t)
	sh := tmux(t, "new-window", "-d", "-P", "-F", "#{pane_id}", "--", "env PS1='$ ' bash --norc --noprofile")
	hit := filepath.Join(r.tmp, "hit")
	waitFor(t, "shell prompt", func() bool { return strings.Contains(tmux(t, "capture-pane", "-p", "-t", sh), "$") })
	for _, force := range [][]string{nil, {"--force"}} {
		args := append(append([]string{"msg"}, force...), "tmux:"+sh, "x; touch "+hit+" #")
		code, _, stderr := r.ops(r.harness, args...)
		if code != 6 || !strings.Contains(stderr, "at a shell") {
			t.Fatalf("%v: exit %d %s", force, code, stderr)
		}
	}
	if _, err := os.Stat(hit); err == nil {
		t.Fatal("the shell ran the message")
	}
}
