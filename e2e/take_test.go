package e2e

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"
)

// arrange active and arrange --take on real tmux, the way a key binding runs them: tmux run-shell,
// so the focus is tmux's current pane. Every pane keeps its PID; take steps through the panes and
// moves the focus with it.
func TestActiveArrangeAndTakeOnTmux(t *testing.T) {
	r := newRig(t)
	first := tmux(t, "new-window", "-P", "-F", "#{pane_id}", "-n", "work", "--", "sleep 300")
	win, _ := paneState(t, first)
	panes := []string{first}
	for i := 0; i < 4; i++ {
		panes = append(panes, tmux(t, "split-window", "-d", "-P", "-F", "#{pane_id}", "-t", first, "--", "sleep 300"))
		tmux(t, "select-layout", "-t", win, "tiled")
	}
	pids := map[string]string{}
	for _, p := range panes {
		_, pids[p] = paneState(t, p)
	}
	alive := func(step string) {
		t.Helper()
		for _, p := range panes {
			if w, pid := paneState(t, p); pid != pids[p] || w != win {
				t.Fatalf("%s: %s now pid %s in %s, want %s in %s", step, p, pid, w, pids[p], win)
			}
		}
	}
	runShell := func(bin string, args ...string) string {
		t.Helper()
		cmd := fmt.Sprintf("TERMCTL_STATE_DIR=%s %s --backend tmux -L %s %s 2>&1", filepath.Join(r.tmp, "state"), filepath.Join(binDir, bin), socket, strings.Join(args, " "))
		return tmux(t, "run-shell", cmd)
	}
	mainOf := func() string { return strings.Fields(tmux(t, "list-panes", "-t", win, "-F", "#{pane_id}"))[0] }
	active := func() string { return tmux(t, "display-message", "-p", "#{pane_id}") }

	tmux(t, "select-window", "-t", win)
	tmux(t, "select-pane", "-t", panes[3])
	out := runShell("termctl", "arrange", "active", "--layout", "main-left")
	if !strings.Contains(out, "as main-left, main tmux:"+panes[3]) || mainOf() != panes[3] {
		t.Fatalf("arrange active: %q, first pane %s", out, mainOf())
	}
	alive("arrange active")

	seen := map[string]bool{}
	for i := 0; i < len(panes); i++ {
		before := active()
		out := runShell("harness-ops", "arrange", "--take")
		now := active()
		if !strings.Contains(out, "took tmux:"+now) || now == before || mainOf() != now {
			t.Fatalf("take %d: %q, focus %s -> %s, main %s", i, out, before, now, mainOf())
		}
		seen[now] = true
		alive(fmt.Sprintf("take %d", i))
	}
	if len(seen) != len(panes) {
		t.Fatalf("take visited %d of %d panes: %v", len(seen), len(panes), seen)
	}
	for _, want := range []string{"main-left", "tiled", "main-top"} {
		out := runShell("termctl", "arrange", "active", "--layout", "next")
		if !strings.Contains(out, "as "+want) || tmux(t, "show-options", "-w", "-q", "-v", "-t", win, "@termctl_layout") != want {
			t.Fatalf("next: %q, want %s", out, want)
		}
		alive("next " + want)
	}
}
