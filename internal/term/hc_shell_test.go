package term

import "testing"

// A shell that runs a command is not a shell at its prompt: a harness under "sh -c" must still get messages.
func TestHcShellRunningACommandIsNotAPrompt(t *testing.T) {
	for _, c := range []struct {
		fg   hcForeground
		want string
	}{
		{hcForeground{Name: "sh", Argv: []string{"/bin/sh", "-c", "FAKE=1 fakeharness log"}}, "sh -c"},
		{hcForeground{Name: "zsh", Argv: []string{"-zsh", "-lc", "x; y"}}, "zsh -c"},
		{hcForeground{Name: "bash", Argv: []string{"/bin/sh"}}, "bash"},
		{hcForeground{Name: "zsh", Argv: []string{"/bin/zsh", "-l"}}, "zsh"},
		{hcForeground{Name: "claude", Argv: []string{"claude", "-c", "x"}}, "claude"},
	} {
		if got := hcProcess(&c.fg, ""); got != c.want {
			t.Errorf("%v: %q, want %q", c.fg.Argv, got, c.want)
		}
	}
	// hc names no foreground yet: only the command the terminal was started with
	b := &HcBackend{}
	for want, argv := range map[string][]string{"sh -c": {"/bin/sh", "-c", "fakeharness log"}, "sh": {"/bin/sh", "-l"}} {
		if got := b.pane(hcListEntry{Agent: "sh"}, &hcTerminal{Address: "t1", Argv: argv}, "").Process; got != want {
			t.Errorf("%v: %q, want %q", argv, got, want)
		}
	}
}
