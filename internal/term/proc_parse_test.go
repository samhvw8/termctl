package term

import "testing"

// A shell with an agent below it (backgrounded, or stopped with Ctrl-Z) is the shell; only a launcher
// is named after the agent below it (council review F1).
func TestRexAgentOnlyBelowALauncher(t *testing.T) {
	below := map[int]string{10: "claude", 20: "claude", 30: "claude"}
	cases := []struct {
		r    rexRow
		want string
	}{
		{rexRow{Name: "zsh", Path: "/bin/zsh", Argv0: "-zsh", Pid: 10}, "zsh"},
		{rexRow{Name: "ccp", Path: "/m/bin/ccp", Argv0: "ccp", Pid: 20}, "claude"},
		{rexRow{Name: "ccp", Pid: 21}, "ccp"},
		{rexRow{Name: "claude", Pid: 30}, "claude"},
	}
	for _, c := range cases {
		if got := rexAgent(c.r, below); got != c.want {
			t.Errorf("%+v: %q, want %q", c.r, got, c.want)
		}
	}
}

// The comm column is found by position: the second field's text can sit inside the first
// (council review F2).
func TestPsLinesParseByPosition(t *testing.T) {
	kids := parseKids("10023 100 claude\n 4567   456 /Applications/My App/claude\n  77 1 zsh\nbad\n")
	if k := kids[100]; len(k) != 1 || k[0] != (proc{pid: 10023, name: "claude"}) {
		t.Fatalf("ppid 100: %+v", kids)
	}
	if k := kids[456]; len(k) != 1 || k[0] != (proc{pid: 4567, name: "claude"}) {
		t.Fatalf("ppid 456: %+v", kids)
	}
	if k := kids[1]; len(k) != 1 || k[0].name != "zsh" {
		t.Fatalf("ppid 1: %+v", kids)
	}
	by := parseByTTY("10023 100 100 100 claude\n 4567   456 1 456 /x/my omp\n  9 9 0 ?? launchd\n")
	if p := by["100"]; len(p) != 1 || p[0] != (proc{10023, "claude", true}) {
		t.Fatalf("tty 100: %+v", by)
	}
	if p := by["456"]; len(p) != 1 || p[0] != (proc{4567, "my omp", false}) {
		t.Fatalf("tty 456: %+v", by)
	}
	if _, ok := by["??"]; ok {
		t.Fatal("?? is no tty")
	}
}

// A pane is named after its tty's foreground process group (council review O1): a stopped or
// backgrounded claude under a shell is the shell, a claude with a busy tool shell is claude, and a
// launcher shares its group with the agent it runs.
func TestPaneNamedAfterForegroundGroup(t *testing.T) {
	cases := []struct{ name, ps, want string }{
		{"stopped claude, foreground zsh", "  100   100   100 ttys001 /bin/zsh\n  200   200   100 ttys001 claude\n", "zsh"},
		{"backgrounded claude, foreground vim", "100 100 300 ttys001 zsh\n200 200 300 ttys001 claude\n300 300 300 ttys001 vim\n", "vim"},
		{"foreground claude with a child bash", "100 100 200 ttys002 /bin/zsh\n200 200 200 ttys002 claude\n300 200 200 ttys002 /bin/bash\n", "claude"},
		{"foreground ccp with claude in its group", "100 100 200 ttys003 zsh\n200 200 200 ttys003 ccp\n210 200 200 ttys003 /x/My App/claude\n220 200 200 ttys003 node\n", "claude"},
		{"no foreground group known", "100 100 0 ttys004 zsh\n200 200 0 ttys004 claude\n", "zsh"},
	}
	for _, c := range cases {
		by := parseByTTY(c.ps)
		if len(by) != 1 {
			t.Fatalf("%s: %+v", c.name, by)
		}
		for _, procs := range by {
			if got := mainProcess(procs).name; got != c.want {
				t.Errorf("%s: %q, want %q", c.name, got, c.want)
			}
		}
	}
}
