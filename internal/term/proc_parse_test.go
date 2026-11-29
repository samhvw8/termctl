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
	if k := kids[100]; len(k) != 1 || k[0] != (proc{10023, "claude"}) {
		t.Fatalf("ppid 100: %+v", kids)
	}
	if k := kids[456]; len(k) != 1 || k[0] != (proc{4567, "claude"}) {
		t.Fatalf("ppid 456: %+v", kids)
	}
	if k := kids[1]; len(k) != 1 || k[0].name != "zsh" {
		t.Fatalf("ppid 1: %+v", kids)
	}
	by := parseByTTY("10023 100 claude\n 4567   456 /x/omp\n  9 ?? launchd\n")
	if p := by["100"]; len(p) != 1 || p[0] != (proc{10023, "claude"}) {
		t.Fatalf("tty 100: %+v", by)
	}
	if p := by["456"]; len(p) != 1 || p[0] != (proc{4567, "omp"}) {
		t.Fatalf("tty 456: %+v", by)
	}
	if _, ok := by["??"]; ok {
		t.Fatal("?? is no tty")
	}
}
