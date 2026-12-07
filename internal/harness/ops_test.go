package harness

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/samhvw8/termctl/internal/term"
	"github.com/samhvw8/termctl/internal/termtest"
)

const tag = "fake:9 via harness-ops"

type opsRig struct {
	ops     *Ops
	b       *termtest.Fake
	t, o, m *term.Pane
	clock   *termtest.Clock
}

func newOps(t *testing.T) *opsRig {
	target := termtest.MakePane(1, "", "target", "~/w/t", "")
	other := termtest.MakePane(2, "", "other", "~/w/o", "")
	me := termtest.MakePane(9, "me-label", "", "~/w/me", "")
	b := termtest.New([]*term.Pane{target, other, me}, me)
	clock := &termtest.Clock{}
	return &opsRig{NewOps(b, me, clock, t.TempDir()), b, target, other, me, clock}
}

func wantCode(t *testing.T, err error, code int) {
	t.Helper()
	var e *term.Error
	if !errors.As(err, &e) || e.Code != code {
		t.Fatalf("want exit %d, got %v", code, err)
	}
}

func typed(r *opsRig) []string { return r.b.Typed(r.t.ID) }

func TestMsgSendsTaggedLineThenEnter(t *testing.T) {
	t.Parallel()
	r := newOps(t)
	if _, err := r.ops.Msg(r.t, "hello there", MsgOpts{}); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(typed(r), []string{"text:hello there — " + tag, "key:enter"}) {
		t.Fatal(typed(r))
	}
}

func TestMsgRefusesDraft(t *testing.T) {
	t.Parallel()
	r := newOps(t)
	r.b.State[r.t.ID].Input = "half typed"
	_, err := r.ops.Msg(r.t, "hello", MsgOpts{})
	wantCode(t, err, 4)
	if !strings.Contains(err.Error(), "half typed") || len(typed(r)) != 0 {
		t.Fatal(err, typed(r))
	}
}

// msg --force wipes a draft with ctrl-u before it types: a joined draft garbles the message.
func TestMsgForceWipesDraftThenSends(t *testing.T) {
	t.Parallel()
	r := newOps(t)
	r.b.State[r.t.ID].Input = "half typed"
	if _, err := r.ops.Msg(r.t, "hello", MsgOpts{Force: true}); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(typed(r), []string{"key:ctrl-u", "text:hello — " + tag, "key:enter"}) {
		t.Fatal(typed(r))
	}
}

// With no draft, --force types nothing extra.
func TestMsgForceWithoutDraftSendsNoCtrlU(t *testing.T) {
	t.Parallel()
	r := newOps(t)
	if _, err := r.ops.Msg(r.t, "hello", MsgOpts{Force: true}); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(typed(r), []string{"text:hello — " + tag, "key:enter"}) {
		t.Fatal(typed(r))
	}
}

func TestLongAndMultilineGoToFile(t *testing.T) {
	t.Parallel()
	for _, body := range []string{strings.Repeat("x", 801), "line one\nline two"} {
		r := newOps(t)
		if _, err := r.ops.Msg(r.t, body, MsgOpts{}); err != nil {
			t.Fatal(err)
		}
		line := strings.TrimPrefix(typed(r)[0], "text:")
		if !strings.HasPrefix(line, "Long message; read the file ") || !strings.HasSuffix(line, " — "+tag) || strings.Contains(line, "\n") {
			t.Fatal(line)
		}
		path := strings.TrimSuffix(strings.SplitN(line, "read the file ", 2)[1], " — "+tag)
		data, err := os.ReadFile(path)
		head, rest, _ := strings.Cut(string(data), "\n\n")
		if err != nil || !strings.HasPrefix(head, ProjectOf(r.m)+" · ") || !strings.HasPrefix(rest, tag+"\n\n") || !strings.Contains(rest, body) {
			t.Fatal(err, string(data))
		}
		if filepath.Base(filepath.Dir(path)) != "w-me" || filepath.Base(filepath.Dir(filepath.Dir(path))) != "projects" {
			t.Fatalf("the long message is not in the sender's project folder: %s", path)
		}
		entries, bad, err := r.ops.Journal.Read(Filter{})
		if err != nil || bad != 0 || len(entries) != 1 || entries[0].Event != "msg" || entries[0].File != path || entries[0].To != r.t.Address() {
			t.Fatalf("journal: %+v %d %v", entries, bad, err)
		}
	}
}

func TestMessageAtLimitStaysInline(t *testing.T) {
	t.Parallel()
	r := newOps(t)
	r.ops.Msg(r.t, strings.Repeat("y", 800), MsgOpts{})
	if strings.Contains(typed(r)[0], "Long message") {
		t.Fatal()
	}
}

func TestMessageIsSanitised(t *testing.T) {
	t.Parallel()
	r := newOps(t)
	r.ops.Msg(r.t, "a\rb\x1bc", MsgOpts{})
	if typed(r)[0] != "text:a bc — "+tag {
		t.Fatalf("%q", typed(r)[0])
	}
}

func TestEmptyMessageRefused(t *testing.T) {
	t.Parallel()
	r := newOps(t)
	_, err := r.ops.Msg(r.t, "   ", MsgOpts{})
	wantCode(t, err, 2)
}

func TestClearFirstOrdering(t *testing.T) {
	t.Parallel()
	r := newOps(t)
	if _, err := r.ops.Msg(r.t, "after clear", MsgOpts{ClearFirst: true, Timeout: 120}); err != nil {
		t.Fatal(err)
	}
	want := []string{"text:/clear", "key:enter", "text:after clear — " + tag, "key:enter"}
	if !reflect.DeepEqual(typed(r), want) {
		t.Fatal(typed(r))
	}
	// The message was typed only after the harness stopped being busy, and the wait polled the screen.
	enter, msg := -1, -1
	for i, e := range r.b.Events {
		if e.Pane == r.t.ID && e.Kind == "key" && enter < 0 {
			enter = i
		}
		if e.Pane == r.t.ID && e.Kind == "text" && strings.Contains(e.Text, "after clear") {
			msg = i
			if e.Busy != 0 {
				t.Fatal("typed while busy")
			}
		}
	}
	polled := false
	for _, e := range r.b.Events[enter:msg] {
		polled = polled || (e.Kind == "capture" && e.Pane == r.t.ID)
	}
	if !polled {
		t.Fatal("no poll between /clear and the message")
	}
}

func TestClearFirstRefusesDraftBeforeSending(t *testing.T) {
	t.Parallel()
	r := newOps(t)
	r.b.State[r.t.ID].Input = "draft"
	_, err := r.ops.Msg(r.t, "x", MsgOpts{ClearFirst: true})
	wantCode(t, err, 4)
	if len(typed(r)) != 0 {
		t.Fatal(typed(r))
	}
}

func TestClearFirstForceWipesDraft(t *testing.T) {
	t.Parallel()
	r := newOps(t)
	r.b.State[r.t.ID].Input = "draft"
	if _, err := r.ops.Msg(r.t, "x", MsgOpts{ClearFirst: true, Force: true, Timeout: 60}); err != nil {
		t.Fatal(err)
	}
	if typed(r)[0] != "key:ctrl-u" || typed(r)[1] != "text:/clear" {
		t.Fatal(typed(r))
	}
}

func TestClearFirstRefusesWhenSlashStaysInInput(t *testing.T) {
	t.Parallel()
	// Enter was ignored: /clear is still typed. Appending would recreate the original bug.
	r := newOps(t)
	r.b.KeepClearText = true
	_, err := r.ops.Msg(r.t, "x", MsgOpts{ClearFirst: true, Timeout: 60})
	wantCode(t, err, term.CodeTimeout) // /clear was typed: not a refusal, but the message never was
	if !strings.Contains(err.Error(), "the message itself was not typed") || !strings.Contains(err.Error(), "/clear") || !reflect.DeepEqual(r.b.Texts(r.t.ID), []string{"/clear"}) {
		t.Fatal(err, r.b.Texts(r.t.ID))
	}
}

func TestSlash(t *testing.T) {
	t.Parallel()
	r := newOps(t)
	if err := r.ops.Slash(r.t, "/compact", false, false, 0); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(typed(r), []string{"text:/compact", "key:enter"}) {
		t.Fatal(typed(r))
	}
	wantCode(t, r.ops.Slash(r.t, "clear", false, false, 0), 2)
	wantCode(t, r.ops.Slash(r.t, "/foo\nbar", false, false, 0), 2)
}

func TestSlashDraftRefusal(t *testing.T) {
	t.Parallel()
	r := newOps(t)
	r.b.State[r.t.ID].Input = "draft"
	wantCode(t, r.ops.Slash(r.t, "/compact", false, false, 0), 4)
	if len(typed(r)) != 0 {
		t.Fatal()
	}
}

func TestClearWaitsForIdle(t *testing.T) {
	t.Parallel()
	r := newOps(t)
	if err := r.ops.Clear(r.t, false, 60); err != nil {
		t.Fatal(err)
	}
	if r.b.State[r.t.ID].Busy != 0 {
		t.Fatal()
	}
}

func TestWaitIdleTimesOut(t *testing.T) {
	t.Parallel()
	r := newOps(t)
	r.b.State[r.t.ID].Busy = 1 << 30
	wantCode(t, r.ops.WaitIdle(r.t, 5, nil), 5)
}

// A plain shell draws "sh-3.2$", which the generic reader does not take for an input line, and no backend
// reports its status: it counts as idle once the screen is stable and a shell is the pane's foreground.
func TestWaitIdleTakesAShellInFrontAsIdle(t *testing.T) {
	t.Parallel()
	r := newOps(t)
	r.b.State[r.t.ID].ShellPrompt = "sh-3.2$ "
	r.t.Process = "python3" // the pane as spawn saw it; ListPanes says what runs now
	paneByID(r.b, r.t.ID).Process = "sh"
	start := r.clock.Now()
	if err := r.ops.WaitIdle(r.t, 30, Profiles["generic"]); err != nil {
		t.Fatal(err)
	}
	if took := r.clock.Now() - start; took > 5 {
		t.Fatalf("took %gs of the fake clock", took)
	}
	// a program in front of the shell (a command it runs) is not idle, however still its screen
	paneByID(r.b, r.t.ID).Process = "sleep"
	wantCode(t, r.ops.WaitIdle(r.t, 5, Profiles["generic"]), 5)
	// and a known harness never takes this rule
	paneByID(r.b, r.t.ID).Process = "sh"
	wantCode(t, r.ops.WaitIdle(r.t, 5, Profiles["omp"]), 5)
}

func TestMsgNeedsSender(t *testing.T) {
	t.Parallel()
	r := newOps(t)
	ops := NewOps(r.b, nil, r.clock, t.TempDir())
	_, err := ops.Msg(r.t, "hi", MsgOpts{})
	wantCode(t, err, 2)
}

func TestSelfAndAmbiguousTargets(t *testing.T) {
	t.Parallel()
	r := newOps(t)
	_, err := r.ops.Pick("me-label")
	wantCode(t, err, 2)
	if !strings.Contains(err.Error(), "own pane") {
		t.Fatal(err)
	}
	if p, err := r.ops.Pick("target"); err != nil || p.ID != r.t.ID {
		t.Fatal(p, err)
	}
	r.o.Title = "target"
	_, err = r.ops.Pick("target")
	wantCode(t, err, 2)
}

func TestSpawnWaitsReadyThenSubmits(t *testing.T) {
	t.Parallel()
	r := newOps(t)
	p, err := r.ops.Spawn("generic", "tab", "/tmp/x", SpawnOpts{Prompt: "do the thing", Label: "worker", Command: "fake-cmd --flag", Timeout: 60})
	if err != nil {
		t.Fatal(err)
	}
	if r.b.Events[0].Kind != "spawn" || r.b.Events[0].Text != "fake-cmd --flag|/tmp/x" {
		t.Fatal(r.b.Events[0])
	}
	if !r.b.Has("label", p.ID) || !reflect.DeepEqual(r.b.Typed(p.ID), []string{"text:do the thing", "key:enter"}) {
		t.Fatal(r.b.Typed(p.ID))
	}
}

func TestSpawnMultilinePromptGoesToFile(t *testing.T) {
	t.Parallel()
	r := newOps(t)
	p, _ := r.ops.Spawn("generic", "tab", "/tmp/x", SpawnOpts{Prompt: "a\nb", Command: "c", Timeout: 60})
	line := r.b.Typed(p.ID)[0]
	if !strings.Contains(strings.ToLower(line), "read the file") || strings.Contains(line, "\n") {
		t.Fatal(line)
	}
}

func TestSpawnUsage(t *testing.T) {
	t.Parallel()
	r := newOps(t)
	_, err := r.ops.Spawn("nonsense", "tab", "/tmp", SpawnOpts{})
	wantCode(t, err, 2)
	f := filepath.Join(t.TempDir(), "f")
	_, err = r.ops.Spawn("generic", "tab", "/tmp", SpawnOpts{Prompt: "a", PromptFile: f, Command: "c"})
	wantCode(t, err, 2)
}

func TestInterrupt(t *testing.T) {
	t.Parallel()
	claude := termtest.MakePane(1, "", "c", "", "claude")
	open := termtest.MakePane(2, "", "o", "", "opencode")
	b := termtest.New([]*term.Pane{claude, open}, nil)
	ops := NewOps(b, nil, &termtest.Clock{}, t.TempDir())
	keys, ok, err := ops.Interrupt(claude, "")
	if err != nil || !ok || !reflect.DeepEqual(keys, []string{"escape"}) || b.Typed(claude.ID)[0] != "key:escape" {
		t.Fatal(keys, ok, err)
	}
	keys, ok, _ = ops.Interrupt(claude, "ctrl-c")
	if !ok || keys[0] != "ctrl-c" {
		t.Fatal(keys, ok)
	}
	if _, ok, _ := ops.Interrupt(open, ""); ok {
		t.Fatal("opencode is not verified")
	}
}

func TestSubmitPressesEnterAgainWhenTheTextStays(t *testing.T) {
	t.Parallel()
	r := newOps(t)
	r.b.DropEnters = 1
	if _, err := r.ops.Msg(r.t, "long text", MsgOpts{}); err != nil {
		t.Fatal(err)
	}
	want := []string{"text:long text — " + tag, "key:enter", "key:enter"}
	if !reflect.DeepEqual(typed(r), want) {
		t.Fatal(typed(r))
	}
	if r.b.State[r.t.ID].Input != "" {
		t.Fatal("still in the input line")
	}
}

func TestSubmitFailsLoudlyWhenTheTextNeverGoes(t *testing.T) {
	t.Parallel()
	r := newOps(t)
	r.b.DropEnters = 100
	_, err := r.ops.Msg(r.t, "stuck", MsgOpts{})
	wantCode(t, err, term.CodeTimeout)
	if !strings.Contains(err.Error(), "not confirmed") {
		t.Fatal(err)
	}
}

// The incident: a message queued on a busy harness came back as a draft when the turn was interrupted,
// and interrupt said nothing, so the sender thought the target was working on it.
func TestInterruptReportsAQueuedMessagePutBack(t *testing.T) {
	t.Parallel()
	r := newOps(t)
	r.b.State[r.t.ID].Queued = tag + strings.Repeat(" padding", 30) + " read the brief"
	keys, _, err := r.ops.Interrupt(r.t, "")
	wantCode(t, err, term.CodeDraft)
	if len(keys) != 1 || !strings.Contains(err.Error(), "read the brief") || !strings.Contains(err.Error(), "not sent") {
		t.Fatal(keys, err)
	}
}

func TestInterruptWithAnEmptyLineIsFine(t *testing.T) {
	t.Parallel()
	r := newOps(t)
	if _, _, err := r.ops.Interrupt(r.t, ""); err != nil {
		t.Fatal(err)
	}
}

// A draft that was there before the interrupt is not news: warn, do not fail.
func TestInterruptLeavesAnOlderDraftAlone(t *testing.T) {
	r := newOps(t)
	r.b.State[r.t.ID].Input = "half typed"
	var warned []string
	old := Warn
	Warn = func(m string) { warned = append(warned, m) }
	defer func() { Warn = old }()
	if _, _, err := r.ops.Interrupt(r.t, "f1"); err != nil {
		t.Fatal(err)
	}
	if len(warned) != 1 || !strings.Contains(warned[0], "half typed") {
		t.Fatal(warned)
	}
}

func TestMsgSaysWhenTheTargetIsWorking(t *testing.T) {
	t.Parallel()
	r := newOps(t)
	sent, err := r.ops.Msg(r.t, "hello", MsgOpts{})
	if err != nil || sent.Busy {
		t.Fatal(sent, err)
	}
	r.b.Natives[r.t.ID] = "working"
	sent, err = r.ops.Msg(r.t, "hello", MsgOpts{})
	if err != nil || !sent.Busy {
		t.Fatal(sent, err)
	}
}

// An input line that cannot be read after typing is not proof the text went.
func TestSubmitWarnsWhenItCannotConfirm(t *testing.T) {
	r := newOps(t)
	blind := *Profiles["generic"]
	blind.ReadInput = func([]string) *string { return nil }
	var warned []string
	old := Warn
	Warn = func(m string) { warned = append(warned, m) }
	defer func() { Warn = old }()
	if err := r.ops.Submit(r.t, "hello", &blind); err != nil {
		t.Fatal(err)
	}
	if len(warned) != 1 || !strings.Contains(warned[0], "not confirmed") {
		t.Fatal(warned)
	}
}

// The trust screen from a real start of Claude Code on tmux (2026-11-18), and a screen that only quotes the words.
func TestStartupPromptReadsTheRealTrustScreen(t *testing.T) {
	t.Parallel()
	trust := []string{
		" Quick safety check: Is this a project you created or one you trust? (Like your",
		" own code, a well-known open source project, or work from your team). If not,",
		" take a moment to review what's in this folder first.",
		" Claude Code'll be able to read, edit, and execute files here.",
		" Security guide",
		" ❯ No, exit",
		"   Yes, I trust this folder",
		" Enter to confirm · Esc to cancel",
	}
	for _, c := range []struct {
		native string
		lines  []string
		want   string
	}{
		{"", trust, "trust this folder"},
		{"waiting: Trust this folder?", nil, "Trust this folder?"},
		{"waiting", nil, "waiting"},
		{"blocked: Trust this folder?", nil, "Trust this folder?"},
		{"blocked", nil, "blocked"},
		{"blocked: Trust?", []string{strings.Repeat("─", 40), "❯ ", strings.Repeat("─", 40)}, ""},
		{"idle", []string{"❯ ", "? for shortcuts"}, ""},
		{"working", nil, ""},
	} {
		if got := startupPrompt(c.native, c.lines, Profiles["claude"]); got != c.want {
			t.Errorf("startupPrompt(%q) = %q, want %q", c.native, got, c.want)
		}
	}
}

func TestDefaultTimingsUntagged(t *testing.T) {
	t.Parallel()
	if WatchInterval != 3.0 || IdleWatchInterval != 30.0 || workGrace != 15.0 ||
		startStable != 3.0 || startAsk != 2.0 || typedLook != 10.0 ||
		enterDelay != 0.4 || settle != 0.5 || submitSettle != 0.7 ||
		submitConfirm != 1.0 || poll != 0.25 || shellCheck != 1.0 {
		t.Fatalf("unexpected untagged production timing: WatchInterval=%v IdleWatchInterval=%v workGrace=%v startStable=%v startAsk=%v typedLook=%v enterDelay=%v settle=%v submitSettle=%v submitConfirm=%v poll=%v shellCheck=%v",
			WatchInterval, IdleWatchInterval, workGrace, startStable, startAsk, typedLook, enterDelay, settle, submitSettle, submitConfirm, poll, shellCheck)
	}
}

type anchoredVanishingFake struct {
	*termtest.Fake
	vanishID string
	anchors  []string
}

func (a *anchoredVanishingFake) SpawnAt(anchor *term.Pane, where, cmd, cwd, title string) (*term.Pane, error) {
	a.anchors = append(a.anchors, anchor.ID)
	if anchor.ID == a.vanishID {
		kept := a.Panes[:0]
		for _, p := range a.Panes {
			if p.ID != a.vanishID {
				kept = append(kept, p)
			}
		}
		a.Panes = kept
		return nil, term.BackendErr("can't find pane: %s", anchor.ID)
	}
	p, err := a.Fake.Spawn(where, cmd, cwd, title)
	if err == nil {
		p.Process = "zsh"
	}
	return p, err
}

func TestSpawnAutoRetriesWhenChosenAnchorCloses(t *testing.T) {
	t.Parallel()
	me := termtest.MakePane(1, "lead", "", "/w", "omp")
	me.IsSelf, me.Tab, me.Width, me.Height = true, "tab1", 100, 50
	sib := termtest.MakePane(2, "sib", "", "/w", "generic")
	sib.Tab, sib.Width, sib.Height = "tab1", 100, 50
	b := &anchoredVanishingFake{Fake: termtest.New([]*term.Pane{me, sib}, nil), vanishID: sib.ID}
	ops := NewOps(b, me, &termtest.Clock{}, t.TempDir())
	p, err := ops.Spawn("generic", "auto", "/w", SpawnOpts{Command: "x", Timeout: 10})
	if err != nil {
		t.Fatalf("expected retry on fallback anchor, got err=%v (anchors=%v)", err, b.anchors)
	}
	if p == nil || len(b.anchors) != 2 || b.anchors[0] != sib.ID || b.anchors[1] != me.ID {
		t.Fatalf("unexpected retry sequence: p=%+v anchors=%v", p, b.anchors)
	}
}
