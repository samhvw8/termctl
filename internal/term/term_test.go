package term

import (
	"errors"
	"strings"
	"testing"
)

func p(n, label, title, folder string) *Pane {
	return &Pane{ID: "fake:" + n, Backend: "fake", Native: n, Label: label, Title: title, Folder: folder}
}

func sample() []*Pane {
	return []*Pane{
		p("1", "alpha", "Build things", "~/w/one"),
		p("2", "", "Docs writer", "~/w/two"),
		p("3", "", "Docs reader", "~/w/three"),
		p("4", "", "alpha", "~/w/four"),
	}
}

func code(err error) int {
	var e *Error
	if errors.As(err, &e) {
		return e.Code
	}
	return -1
}

func TestResolveRules(t *testing.T) {
	cases := map[string]string{"alpha": "1", "docs writer": "2", "three": "3", "writ": "2", "fake:3": "3"}
	for target, want := range cases {
		got, err := Resolve(sample(), target)
		if err != nil || got.Native != want {
			t.Errorf("%s: got %v %v, want %s", target, got, err, want)
		}
	}
}

func TestResolveAmbiguousListsCandidates(t *testing.T) {
	_, err := Resolve(sample(), "docs")
	if code(err) != 2 || !strings.Contains(err.Error(), "matches 2") || !strings.Contains(err.Error(), "Docs writer") {
		t.Fatal(err)
	}
}

func TestResolveNoMatch(t *testing.T) {
	if _, err := Resolve(sample(), "nope"); code(err) != 2 {
		t.Fatal(err)
	}
}

func TestResolveIDPrefixNeedsFourChars(t *testing.T) {
	a, b := p("ABCDEF12", "", "", ""), p("ZZZZ9999", "", "", "")
	got, err := Resolve([]*Pane{a, b}, "abcd")
	if err != nil || got != a {
		t.Fatal(got, err)
	}
	if _, err := Resolve([]*Pane{a, b}, "abc"); code(err) != 2 {
		t.Fatal(err)
	}
}

func TestResolveTitleContainsBeforeIDPrefix(t *testing.T) {
	a, b := p("1", "", "abcd tools", ""), p("abcd9999", "", "", "")
	got, err := Resolve([]*Pane{a, b}, "abcd")
	if err != nil || got != a {
		t.Fatal(got, err)
	}
}

func TestAddress(t *testing.T) {
	it := &Pane{ID: "iterm2:UUID", Backend: "iterm2", Native: "UUID"}
	tm := &Pane{ID: "tmux:%3", Backend: "tmux", Native: "%3"}
	if it.Address() != "UUID" || tm.Address() != "tmux:%3" {
		t.Fatal(it.Address(), tm.Address())
	}
}

func TestDetectPriority(t *testing.T) {
	env := map[string]string{"ITERM_SESSION_ID": "w0:ABC", "TMUX": "/tmp/s,1,0", "REX_SESSION": "r"}
	get := func(k string) string { return env[k] }
	if Detect(get, false) != "tmux" {
		t.Fatal("tmux first")
	}
	delete(env, "TMUX")
	if Detect(get, false) != "rex" {
		t.Fatal("rex next")
	}
	delete(env, "REX_SESSION")
	if Detect(get, false) != "iterm2" {
		t.Fatal("iterm2 last")
	}
	none := func(string) string { return "" }
	// A Herdr terminal may inherit ITERM_SESSION_ID; tmux stays innermost. hc wins over rex and iterm2.
	if Detect(func(k string) string {
		if k == "HC_TERMINAL_ID" || k == "ITERM_SESSION_ID" || k == "REX_SESSION" {
			return "x"
		}
		return ""
	}, false) != "hc" {
		t.Fatal("HC_TERMINAL_ID with ITERM_SESSION_ID and REX_SESSION")
	}
	if Detect(func(k string) string {
		if k == "HC_TERMINAL_ID" || k == "TMUX" {
			return "x"
		}
		return ""
	}, false) != "tmux" {
		t.Fatal("TMUX stays innermost")
	}
	if Detect(none, false) != "" || Detect(none, true) != "iterm2" {
		t.Fatal("fallback")
	}
}

func TestGhosttySaysWhy(t *testing.T) {
	b, err := Make("ghostty", "", "")
	if err != nil {
		t.Fatal(err)
	}
	_, err = b.ListPanes()
	if code(err) != 1 || !strings.Contains(err.Error(), "not supported") || !strings.Contains(err.Error(), "Ghostty") {
		t.Fatal(err)
	}
}

func TestUnknownBackend(t *testing.T) {
	if _, err := Make("nope", "", ""); code(err) != 2 {
		t.Fatal(err)
	}
}

func TestITerm2BackendIsOnePerProcess(t *testing.T) {
	a, _ := Make("iterm2", "", "")
	b, _ := Make("iterm2", "", "")
	if a != b {
		t.Fatal("two iterm2 backends")
	}
}

func TestCheckTextRejectsLineBreaks(t *testing.T) {
	if code(CheckText("a\nb")) != 2 || code(CheckText("a\rb")) != 2 || CheckText("plain") != nil {
		t.Fatal("line breaks must be refused")
	}
}

func TestNormalizeKey(t *testing.T) {
	if k, err := NormalizeKey("Ctrl-C"); k != "ctrl-c" || err != nil {
		t.Fatal(k, err)
	}
	if _, err := NormalizeKey("nonsense-key"); code(err) != 2 {
		t.Fatal(err)
	}
}

func TestTrimScreenTurnsNulIntoSpaces(t *testing.T) {
	got := TrimScreen([]string{"a\x00b  ", "", "\x00\x00"}, 5)
	if len(got) != 1 || got[0] != "a b" {
		t.Fatalf("%q", got)
	}
}

func TestCleanTitle(t *testing.T) {
	if got := CleanTitle("⠧ π > hello   there"); got != "hello there" {
		t.Fatalf("%q", got)
	}
}

func TestShellQuote(t *testing.T) {
	if got := ShellQuote("a'b c"); got != `'a'"'"'b c'` {
		t.Fatal(got)
	}
	if got := ShellQuote("/bin/zsh"); got != "/bin/zsh" {
		t.Fatal(got)
	}
}

func TestITermKeyBytes(t *testing.T) {
	for key, want := range map[string]string{"enter": "\r", "escape": "\x1b", "ctrl-u": "\x15", "ctrl-c": "\x03"} {
		if got, err := iterm2KeyBytes(key); got != want || err != nil {
			t.Errorf("%s: %q %v", key, got, err)
		}
	}
}

func TestITermCommandKeepsAFailedSessionOpen(t *testing.T) {
	got := iterm2Command("/bin/zsh", "claude --model haiku")
	want := "/bin/zsh -lic " + ShellQuote("claude --model haiku; s=$?; [ $s -eq 0 ] || { echo \"termctl: command exited with status $s\"; sleep 8; }")
	if got != want {
		t.Fatalf("%s\nwant %s", got, want)
	}
}

func TestSetTitleSkipsBackendsWithoutTitler(t *testing.T) {
	var it Backend = &ITerm2Backend{}
	var tm Backend = &TmuxBackend{}
	if _, ok := it.(Titler); !ok {
		t.Fatal("ITerm2Backend must implement Titler")
	}
	if _, ok := tm.(Titler); !ok {
		t.Fatal("TmuxBackend must implement Titler")
	}
	for _, b := range []Backend{&RexBackend{}, &HcBackend{}, ghostty{}} {
		if _, ok := b.(Titler); ok {
			t.Fatalf("%s should not implement Titler", b.Name())
		}
		if err := SetTitle(b, &Pane{ID: b.Name() + ":1", Native: "1"}, "WORKER · t1 · x"); err != nil {
			t.Fatalf("%s SetTitle returned error %v, want nil", b.Name(), err)
		}
	}
}

type fakeDecorator struct {
	Backend
	called int
	pane   *Pane
	decor  PaneDecor
}

func (d *fakeDecorator) Decorate(p *Pane, dec PaneDecor) error {
	d.called++
	d.pane = p
	d.decor = dec
	return nil
}

type fakeTitler struct {
	Backend
	called int
	title  string
}

func (f *fakeTitler) SetTitle(_ *Pane, title string) error {
	f.called++
	f.title = title
	return nil
}

func TestPaneDecorFormatAndDispatch(t *testing.T) {
	cases := []struct {
		d    PaneDecor
		want string
	}{
		{PaneDecor{Job: "QA", Role: "LEAD", ID: "t1", Title: "port"}, "QA LEAD · t1 · port"},
		{PaneDecor{Job: "QA", ID: "t1", Title: "port"}, "QA · t1 · port"},
		{PaneDecor{Role: "WORKER", ID: "t1", Title: "port"}, "WORKER · t1 · port"},
		{PaneDecor{Role: "DEFER", ID: "t2"}, "DEFER · t2"},
		{PaneDecor{Job: "SUPERAGENT"}, "SUPERAGENT"},
		{PaneDecor{Job: "META-COORDINATOR"}, "META-COORDINATOR"},
		{PaneDecor{Text: "plain name"}, "plain name"},
		{PaneDecor{}, ""},
	}
	for _, c := range cases {
		if got := c.d.Format(); got != c.want {
			t.Errorf("%+v.Format() = %q, want %q", c.d, got, c.want)
		}
	}

	pane := &Pane{ID: "x:1", Native: "1"}
	dec := &fakeDecorator{}
	d := PaneDecor{Job: "QA", Role: "LEAD", ID: "t1", Title: "port"}
	if err := Decorate(dec, pane, d); err != nil {
		t.Fatal(err)
	}
	if dec.called != 1 || dec.decor != d {
		t.Fatalf("decorator called=%d decor=%+v", dec.called, dec.decor)
	}

	tit := &fakeTitler{}
	if err := Decorate(tit, pane, d); err != nil {
		t.Fatal(err)
	}
	if tit.called != 1 || tit.title != "QA LEAD · t1 · port" {
		t.Fatalf("titler called=%d title=%q", tit.called, tit.title)
	}
}

func TestEnvPaneID(t *testing.T) {
	mk := func(m map[string]string) func(string) string {
		return func(k string) string { return m[k] }
	}
	cases := []struct {
		name string
		env  map[string]string
		want string
	}{
		{"empty", map[string]string{}, ""},
		{"tmux", map[string]string{"TMUX": "/tmp/tmux-1/default,4321,0", "TMUX_PANE": "%7"}, "tmux:%7"},
		{"tmux missing pane falls through to hc", map[string]string{"TMUX": "/tmp/s,1,0", "HC_TERMINAL_ID": "t3"}, "hc:t3"},
		{"tmux wins over hc, rex, iterm2", map[string]string{"TMUX": "/tmp/s,1,0", "TMUX_PANE": "%2", "HC_TERMINAL_ID": "t3", "REX_SESSION": "r", "REX_BLOCK": "block:b1", "ITERM_SESSION_ID": "w0t0p0:ABC"}, "tmux:%2"},
		{"hc wins over rex and iterm2", map[string]string{"HC_TERMINAL_ID": "t9", "REX_SESSION": "r", "REX_BLOCK": "block:b1", "ITERM_SESSION_ID": "w0t0p0:ABC"}, "hc:t9"},
		{"rex strips prefix", map[string]string{"REX_SESSION": "session:1", "REX_BLOCK": "block:01a1-uuid"}, "rex:01a1-uuid"},
		{"rex bare uuid", map[string]string{"REX_SESSION": "session:1", "REX_BLOCK": "01a1-uuid"}, "rex:01a1-uuid"},
		{"rex missing block falls through to iterm2", map[string]string{"REX_SESSION": "session:1", "ITERM_SESSION_ID": "w0t0p0:DEAD-BEEF"}, "iterm2:DEAD-BEEF"},
		{"iterm2 strips colon prefix", map[string]string{"ITERM_SESSION_ID": "w0t1p0:ABCD-1234"}, "iterm2:ABCD-1234"},
		{"iterm2 bare id", map[string]string{"ITERM_SESSION_ID": "ABCD-1234"}, "iterm2:ABCD-1234"},
		{"iterm2 trailing colon only", map[string]string{"ITERM_SESSION_ID": "w0t1p0:"}, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := EnvPaneID(mk(c.env)); got != c.want {
				t.Errorf("EnvPaneID() = %q, want %q", got, c.want)
			}
		})
	}
}

func TestEnvServerRef(t *testing.T) {
	mk := func(m map[string]string) func(string) string {
		return func(k string) string { return m[k] }
	}
	if got := EnvServerRef(mk(map[string]string{"TMUX": "/tmp/tmux-1/default,4321,0"})); got["pid"] != "4321" || len(got) != 1 {
		t.Fatalf("tmux EnvServerRef = %v, want pid=4321", got)
	}
	if got := EnvServerRef(mk(map[string]string{"TMUX": "/tmp/only-socket"})); len(got) != 0 {
		t.Fatalf("malformed tmux EnvServerRef = %v, want empty", got)
	}
	if got := EnvServerRef(mk(map[string]string{"HC_TERMINAL_ID": "t1"})); len(got) != 0 {
		t.Fatalf("hc EnvServerRef = %v, want empty", got)
	}
}
