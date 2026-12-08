package e2e

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/samhvw8/termctl/internal/term"
)

// TestTakeOnITerm2 is opt-in (TERMCTL_ITERM_TEST=1). It opens a scratch tab of four sleeps,
// focuses one, and runs arrange active and arrange --take as a hotkey would: with no
// ITERM_SESSION_ID, so the focus is the only way in. Take must step through every pane, make it
// main and focus it; each sleep keeps its PID. The focus goes back and the tab closes at the end.
func TestTakeOnITerm2(t *testing.T) {
	if os.Getenv("TERMCTL_ITERM_TEST") != "1" {
		t.Skip("set TERMCTL_ITERM_TEST=1")
	}
	tmp := t.TempDir()
	b, err := term.Make("iterm2", "", "")
	if err != nil {
		t.Fatal(err)
	}
	f := b.(term.Focuser)
	before, err := f.FocusedPane()
	if err != nil {
		t.Fatalf("iTerm2 must be the app in front: %v", err)
	}
	var made []*term.Pane
	t.Cleanup(func() {
		for _, p := range made {
			b.Close(p)
		}
		f.FocusPane(&term.Pane{Native: before})
	})
	spawn := func(at *term.Pane, where, name string) *term.Pane {
		t.Helper()
		var p *term.Pane
		var err error
		if at == nil {
			p, err = b.Spawn(where, "sleep 900", tmp, name)
		} else {
			p, err = b.(term.Anchored).SpawnAt(at, where, "sleep 900", tmp, name)
		}
		if err != nil {
			t.Fatal(err)
		}
		made = append(made, p)
		return p
	}
	a1 := spawn(nil, "tab", "termctl-take-1")
	for i, name := range []string{"termctl-take-2", "termctl-take-3", "termctl-take-4"} {
		spawn(made[i], "split", name)
	}
	listed := func() []*term.Pane {
		t.Helper()
		panes, err := b.ListPanes()
		if err != nil {
			t.Fatal(err)
		}
		var tab string
		for _, p := range panes {
			if p.ID == a1.ID {
				tab = p.Tab
			}
		}
		return term.TabPanes(panes, tab)
	}
	sleepPID := func(p *term.Pane) string {
		t.Helper()
		for i := 0; i < 50; i++ {
			out, _ := exec.Command("ps", "-t", p.TTY, "-o", "pid=,comm=").Output()
			for _, line := range strings.Split(string(out), "\n") {
				if f := strings.Fields(line); len(f) == 2 && f[1] == "sleep" {
					return f[0]
				}
			}
			time.Sleep(100 * time.Millisecond)
		}
		t.Fatalf("no sleep on %s", p.ID)
		return ""
	}
	pids := map[string]string{}
	for _, p := range listed() {
		pids[p.ID] = sleepPID(p)
	}
	alive := func(step string) {
		t.Helper()
		in := listed()
		if len(in) != 4 {
			t.Fatalf("%s: the scratch tab holds %d panes, want 4", step, len(in))
		}
		for _, p := range in {
			if got := sleepPID(p); got != pids[p.ID] {
				t.Fatalf("%s: %s runs sleep %s, want %s", step, p.ID, got, pids[p.ID])
			}
		}
	}
	run := func(bin string, args ...string) string {
		t.Helper()
		cmd := exec.Command(filepath.Join(binDir, bin), append([]string{"--backend", "iterm2"}, args...)...)
		for _, kv := range os.Environ() {
			if !strings.HasPrefix(kv, "ITERM_SESSION_ID=") {
				cmd.Env = append(cmd.Env, kv)
			}
		}
		cmd.Env = append(cmd.Env, "TERMCTL_STATE_DIR="+filepath.Join(tmp, "state"))
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%s %v: %s %v", bin, args, out, err)
		}
		t.Logf("%s %v: %s", bin, args, strings.TrimSpace(string(out)))
		return string(out)
	}
	focused := func() string {
		t.Helper()
		n, err := f.FocusedPane()
		if err != nil {
			t.Fatal(err)
		}
		return n
	}

	third := listed()[2]
	if err := f.FocusPane(third); err != nil {
		t.Fatal(err)
	}
	if got := focused(); got != third.Native {
		t.Fatalf("focused %s, want %s", got, third.Native)
	}
	run("termctl", "arrange", "active", "--layout", "main-left")
	if main := listed()[0]; main.ID != third.ID {
		t.Fatalf("main is %s, want the focused %s", main.ID, third.ID)
	}
	alive("arrange active")

	seen := map[string]bool{}
	for i := 0; i < 4; i++ {
		was := focused()
		run("harness-ops", "arrange", "--take")
		now := focused()
		if now == was || listed()[0].Native != now {
			t.Fatalf("take %d: focus %s -> %s, main %s", i, was, now, listed()[0].Native)
		}
		seen[now] = true
		alive("take")
	}
	if len(seen) != 4 {
		t.Fatalf("take visited %d of 4 panes", len(seen))
	}

	// --layout next reads the shape iTerm2 reports back and steps on; the focused pane stays main.
	lr := b.(term.LayoutReader)
	tab := listed()[0].Tab
	for _, want := range []string{"main-left", "tiled", "focus-left", "focus-wrap", "main-top", "main-left"} {
		fo := focused()
		run("termctl", "arrange", "active", "--layout", "next")
		got, err := lr.CurrentLayout(tab)
		if err != nil || got != want {
			t.Fatalf("next: tab reads as %q (%v), want %s", got, err, want)
		}
		if want != "tiled" && listed()[0].Native != fo {
			t.Fatalf("next %s: main is %s, want the focused %s", want, listed()[0].Native, fo)
		}
		alive("next " + want)
	}
}

// TestExpandAndLayoutsOnITerm2 is opt-in (TERMCTL_ITERM_TEST=1). It opens a 6-pane scratch tab,
// tests main-left and expand --mode cycle (lens -> focus-left -> focus-wrap -> tiled), and verifies
// that the focused pane grows while every other pane stays visible and every PID stays alive.
func TestExpandAndLayoutsOnITerm2(t *testing.T) {
	if os.Getenv("TERMCTL_ITERM_TEST") != "1" {
		t.Skip("set TERMCTL_ITERM_TEST=1")
	}
	tmp := t.TempDir()
	b, err := term.Make("iterm2", "", "")
	if err != nil {
		t.Fatal(err)
	}
	f := b.(term.Focuser)
	before, err := f.FocusedPane()
	if err != nil {
		t.Fatalf("iTerm2 must be the app in front: %v", err)
	}
	var made []*term.Pane
	t.Cleanup(func() {
		for _, p := range made {
			b.Close(p)
		}
		f.FocusPane(&term.Pane{Native: before})
	})
	spawn := func(at *term.Pane, where, name string) *term.Pane {
		t.Helper()
		var p *term.Pane
		var err error
		if at == nil {
			p, err = b.Spawn(where, "sleep 900", tmp, name)
		} else {
			p, err = b.(term.Anchored).SpawnAt(at, where, "sleep 900", tmp, name)
		}
		if err != nil {
			t.Fatal(err)
		}
		made = append(made, p)
		return p
	}
	a1 := spawn(nil, "tab", "termctl-exp-1")
	for i, name := range []string{"termctl-exp-2", "termctl-exp-3", "termctl-exp-4", "termctl-exp-5", "termctl-exp-6"} {
		spawn(made[i], "split", name)
	}
	listed := func() []*term.Pane {
		t.Helper()
		panes, err := b.ListPanes()
		if err != nil {
			t.Fatal(err)
		}
		var tab string
		for _, p := range panes {
			if p.ID == a1.ID {
				tab = p.Tab
			}
		}
		return term.TabPanes(panes, tab)
	}
	sleepPID := func(p *term.Pane) string {
		t.Helper()
		for i := 0; i < 50; i++ {
			out, _ := exec.Command("ps", "-t", p.TTY, "-o", "pid=,comm=").Output()
			for _, line := range strings.Split(string(out), "\n") {
				if f := strings.Fields(line); len(f) == 2 && f[1] == "sleep" {
					return f[0]
				}
			}
			time.Sleep(100 * time.Millisecond)
		}
		t.Fatalf("no sleep on %s", p.ID)
		return ""
	}
	pids := map[string]string{}
	for _, p := range listed() {
		pids[p.ID] = sleepPID(p)
	}
	aliveAndVisible := func(step string) {
		t.Helper()
		in := listed()
		if len(in) != 6 {
			t.Fatalf("%s: scratch tab holds %d panes, want 6", step, len(in))
		}
		for _, p := range in {
			if p.Width <= 0 || p.Height <= 0 {
				t.Fatalf("%s: %s collapsed to %dx%d", step, p.ID, p.Width, p.Height)
			}
			if got := sleepPID(p); got != pids[p.ID] {
				t.Fatalf("%s: %s runs sleep %s, want %s", step, p.ID, got, pids[p.ID])
			}
		}
	}
	run := func(args ...string) string {
		t.Helper()
		cmd := exec.Command(filepath.Join(binDir, "termctl"), append([]string{"--backend", "iterm2"}, args...)...)
		for _, kv := range os.Environ() {
			if !strings.HasPrefix(kv, "ITERM_SESSION_ID=") {
				cmd.Env = append(cmd.Env, kv)
			}
		}
		cmd.Env = append(cmd.Env, "TERMCTL_STATE_DIR="+filepath.Join(tmp, "state"))
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("termctl %v: %s %v", args, out, err)
		}
		t.Logf("termctl %v: %s", args, strings.TrimSpace(string(out)))
		return string(out)
	}

	target := listed()[2]
	if err := f.FocusPane(target); err != nil {
		t.Fatal(err)
	}
	run("arrange", "active", "--layout", "tiled")
	aliveAndVisible("tiled")

	var baseArea int
	for _, p := range listed() {
		if p.ID == target.ID {
			baseArea = p.Width * p.Height
		}
	}
	er := b.(term.ExpandReader)
	tab := listed()[0].Tab

	for _, want := range []string{"lens", "focus-left", "focus-wrap", "tiled"} {
		out := run("expand", "active", "--mode", "cycle")
		if !strings.Contains(out, "as "+want) {
			t.Fatalf("expand cycle: got %q, want %s", out, want)
		}
		aliveAndVisible("expand " + want)
		mode, nat, err := er.ExpandState(tab)
		if err != nil {
			t.Fatal(err)
		}
		if want == "tiled" {
			if mode != "" {
				t.Fatalf("after restore: ExpandState = (%q, %q), want empty", mode, nat)
			}
		} else {
			if mode != want || nat != target.Native {
				t.Fatalf("after %s: ExpandState = (%q, %q), want (%q, %q)", want, mode, nat, want, target.Native)
			}
			for _, p := range listed() {
				if p.ID == target.ID && p.Width*p.Height <= baseArea {
					t.Fatalf("%s: focused pane area %d did not grow past %d", want, p.Width*p.Height, baseArea)
				}
			}
		}
	}
}
