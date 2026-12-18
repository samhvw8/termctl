package harness

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/samhvw8/termctl/internal/term"
	"github.com/samhvw8/termctl/internal/termtest"
)

// claudeTaskBoxBusy is a real Claude Code 2.1.335 screen (task t68126d, 2026-12-04) whose task box sits
// between the busy line and the input box: the busy line is 13 lines from the bottom. The busy line is
// the real one from the same pane at 16:07 ("Ruminating… (50m 25s · ↓ 24.7k tokens)"), when a stall
// notice fired while it worked.
var claudeTaskBoxBusy = []string{
	"│ ~/work/uatc2. I'll remove it only after Sam says yes.                              │",
	"╰────────────────────────────────────────────────────────────────────────────────────╯",
	"✻ Ruminating… (50m 25s · ↓ 24.7k tokens)",
	"╭──────────────────────────────────────────────────────────────────────────────────✕─╮",
	"│ ─ task t68126d: Read the file /Users/samhv/.local/state/termctl/projects/workspa…  │",
	"│ ─ Long message; read the file /Users/samhv/.local/state/termctl/projects/workspa…  │",
	"│ ─ task t68126d: From Sinzi: before you build, check open PRs by others so we do …  │",
	"│ ─ Long message; read the file /Users/samhv/.local/state/termctl/projects/workspa…  │",
	"│ ─ Long message; read the file /Users/samhv/.local/state/termctl/projects/workspa…  │",
	"╰────────────────────────────────────────────────────────────────────────────────────╯",
	"                          190456 tokens · Update available · run mise upgrade claude",
	"──────────────────────────────────────────────────────────────────────────────────────",
	"❯ ",
	"──────────────────────────────────────────────────────────────────────────────────────",
	"  ◆ Opus 5.5 · Med | ◎ STE Lite | # Task t68126d leaf brief     ◷ 16h44m | v 2.1.335",
}

// The busy line is looked for in the lines above the input box, not in a fixed number of lines from the
// bottom: the task box pushed it out of the last 12 on a real screen.
func TestClaudeBusyAboveATaskBox(t *testing.T) {
	t.Parallel()
	p := Profiles["claude"]
	if !p.IsBusy(claudeTaskBoxBusy) {
		t.Fatal("a busy line above the task box read as not busy")
	}
	footer, above := p.busyParts(claudeTaskBoxBusy)
	if footer || !above {
		t.Fatalf("busyParts = footer %v, above %v; want the match above the box", footer, above)
	}
	idle := append([]string{}, claudeTaskBoxBusy...)
	idle[2] = "✻ Sautéed for 56m 9s"
	if p.IsBusy(idle) {
		t.Fatal("the done line read as busy")
	}
}

// runTicking runs n watcher rounds of the busy task, stallTick apart; tick moves the busy line's timer
// each round, as a live turn does, or leaves it frozen, as a dead turn's last line does.
func runTicking(t *testing.T, r *rig, x *Task, n int, tick bool) {
	t.Helper()
	for i := 0; i < n; i++ {
		s := 7
		if tick {
			s += i * int(stallTick)
		}
		r.b.State[r.pane(x).ID].Log = []string{"some earlier output", fmt.Sprintf("✻ Ruminating… (%ds · ↓ 24.7k tokens)", s)}
		if err := watchFor(r, 1); err != nil {
			t.Fatal(err)
		}
		r.clock.T += stallTick
	}
}

// A busy line whose timer counts up is work even when the terminal's status says idle (a stale status, or
// the status of another program in the pane): no stall notice while it ticks.
func TestTickingBusyLineIsWorkWhateverTheStatusSays(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	x := idleClaudeTask(t, r)
	r.b.Statuses = map[string]term.ProgramStatus{r.pane(x).ID: {State: "idle"}}
	runTicking(t, r, x, 2*stallRounds, true)
	if n := stallNotes(r); len(n) != 0 {
		t.Fatalf("a ticking turn was told stalled: %q", n)
	}
}

// A busy line that never changes is not work: a quoted line or a crashed turn's last line must not hide a
// dead worker forever. The notice says what it saw.
func TestFrozenBusyLineStallsWithEvidence(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	x := idleClaudeTask(t, r)
	runTicking(t, r, x, 2*stallRounds, false)
	notes := stallNotes(r)
	if len(notes) != 1 {
		t.Fatalf("notes %q, want one stall notice for a frozen busy line", notes)
	}
	if want := "(evidence: status=none, screen=stale-busy, view=unchanged)"; !strings.Contains(notes[0], want) {
		t.Fatalf("notice %q lacks %q", notes[0], want)
	}
}

// A plain idle stall names its evidence too, with the terminal's own status.
func TestStallNoticeNamesTheStatus(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	x := idleClaudeTask(t, r)
	r.b.Statuses = map[string]term.ProgramStatus{r.pane(x).ID: {State: "idle"}}
	watchFor(r, stallRounds+2)
	notes := stallNotes(r)
	if want := "(evidence: status=idle, screen=not-busy, view=unchanged)"; len(notes) != 1 || !strings.Contains(notes[0], want) {
		t.Fatalf("notes %q, want one with %q", notes, want)
	}
}

type agyFooterBackend struct {
	*termtest.Fake
	footers map[string][]string
}

func (a *agyFooterBackend) Capture(p *term.Pane, n int) ([]string, error) {
	lines, err := a.Fake.Capture(p, n)
	if err != nil {
		return nil, err
	}
	if f := a.footers[p.ID]; len(f) > 0 {
		lines = append(lines, f...)
	}
	return lines, nil
}

func TestAgyFooterIdleOverridesStaleNativeWorking(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	rule := strings.Repeat("─", 40)
	ab := &agyFooterBackend{
		Fake: r.b,
		footers: map[string][]string{
			r.owner.ID: {
				"  ● [15:45:47] bash teams-watch.sh 900 running",
				rule,
				"◆ Orchestrator (Neon) | ◎ Auto | ✻ idle | # Task | v 1.5.32",
			},
		},
	}
	r.tasks.Backend = ab
	r.tasks.Factory = func(string, map[string]string) (term.Backend, error) { return ab, nil }
	r.owner.Process = "agy"
	r.b.Natives[r.owner.ID] = "working: Claude Session Setup And Agents Deployment"
	holdWakeableWatcher(t, r.tasks, r.owner.ID)

	x := r.mustNew(t, nil, NewOpts{Title: "worker"})
	if _, err := r.as(r.pane(x)).Done(x.ID, "ok", "finished fast", ""); err != nil {
		t.Fatal(err)
	}
	// Stale native "working" must be overridden by ✻ idle footer -> delivers immediately (not held 600s).
	if n, err := r.tasks.FlushOwner(r.owner.ID, nil); err != nil || n != 1 {
		t.Fatalf("FlushOwner with ✻ idle footer: n=%d err=%v (expected immediate delivery)", n, err)
	}
	if len(r.b.Texts(r.owner.ID)) != 1 {
		t.Fatalf("expected 1 delivered notice, got %v", r.b.Texts(r.owner.ID))
	}

	ops := NewOps(ab, nil, r.clock, r.tasks.Reg.Root)
	if err := ops.WaitIdle(r.owner, 2, Profiles["agy"]); err != nil {
		t.Fatalf("WaitIdle with ✻ idle footer failed: %v", err)
	}
	if got := ops.Status(r.owner, r.b.Natives[r.owner.ID]); got != "idle" {
		t.Fatalf("Ops.Status = %q, want idle", got)
	}

	// Native "blocked" must NEVER be overridden by footer idle.
	r.b.Natives[r.owner.ID] = "blocked: Run command?"
	if busy, err := ops.busy(r.owner, Profiles["agy"]); err != nil || !busy {
		t.Fatalf("native blocked must stay busy: busy=%v err=%v", busy, err)
	}

	// Live ✻ working footer must still hold notices before idleWait.
	r.b.Natives[r.owner.ID] = "working: running"
	r.b.State[r.owner.ID].Log = []string{"⣷  Working..."}
	ab.footers[r.owner.ID] = []string{
		"◆ Orchestrator (Neon) | ◎ Auto | ✻ working | # Task | v 1.6.0",
	}
	x2 := r.mustNew(t, nil, NewOpts{Title: "worker2"})
	if _, err := r.as(r.pane(x2)).Done(x2.ID, "ok", "second", ""); err != nil {
		t.Fatal(err)
	}
	if n, err := r.tasks.FlushOwner(r.owner.ID, nil); err != nil || n != 0 {
		t.Fatalf("FlushOwner while ✻ working footer active: n=%d err=%v, want 0 (held)", n, err)
	}
}

func TestAgyFooterIdleSuppressesStaleAboveDisagree(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.other.Process = "agy"
	ab := &agyFooterBackend{
		Fake: r.b,
		footers: map[string][]string{
			r.other.ID: {
				"◆ Orchestrator (Neon) | ◎ Auto | ✻ idle | # Done | v 1.5.32",
			},
		},
	}
	r.tasks.Backend = ab
	r.tasks.Factory = func(string, map[string]string) (term.Backend, error) { return ab, nil }
	if _, _, err := r.tasks.Attach(AttachOpts{Target: r.other.ID, Name: "worker-agy"}); err != nil {
		t.Fatal(err)
	}
	r.b.State[r.other.ID].Log = []string{
		"Quoted line: esc to cancel in previous output",
	}
	r.b.Statuses = map[string]term.ProgramStatus{r.other.ID: {State: "done"}}

	d := r.data()
	leases := []*Lease{paneLease(d, r.other.ID)}
	sigs := screenSource{r.tasks}.Signals(leases)
	if len(sigs) != 1 {
		t.Fatalf("got %d signals, want 1", len(sigs))
	}
	if sigs[0].Working || sigs[0].Disagree || !sigs[0].Idle {
		t.Fatalf("unexpected signal for idle agy with quoted busy text: %+v", sigs[0])
	}
}

func TestStallLoggedExactlyOnce(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	x := idleClaudeTask(t, r)
	var logs []string
	r.tasks.stallSay = func(msg string) {
		logs = append(logs, msg)
	}
	d := r.data()
	l := d.leaseOf(d.Jobs[x.ID])
	sig := Signal{
		Task:     x.ID,
		Lease:    l.ID,
		Pane:     l.Pane,
		Kind:     "clear",
		Idle:     true,
		At:       r.clock.Now(),
		Evidence: "status=none, screen=not-busy, view=unchanged",
		Tail:     []string{"last line"},
	}
	if err := r.tasks.apply([]Signal{sig}, true); err != nil {
		t.Fatal(err)
	}
	r.clock.T += stallAfter + 5
	sig.At = r.clock.Now()
	if err := r.tasks.apply([]Signal{sig}, true); err != nil {
		t.Fatal(err)
	}
	stallHeaders := 0
	for _, ln := range logs {
		if strings.HasPrefix(ln, "stall ") {
			stallHeaders++
		}
	}
	if stallHeaders != 1 {
		t.Fatalf("expected exactly 1 stall header logged, got %d: %v", stallHeaders, logs)
	}
}

func TestIdleOnlyMsgSkipsDraftWarningWhileUncalibratedCodexIsBusy(t *testing.T) {
	r := newRig(t)
	r.other.Process = "codex"
	r.b.State[r.other.ID].Log = []string{
		"• Running tests...",
		"  esc to interrupt",
	}
	r.b.Natives[r.other.ID] = "working"

	var warns []string
	old := Warn
	Warn = func(m string) { warns = append(warns, m) }
	defer func() { Warn = old }()

	ops := r.tasks.ops(r.b, r.owner)
	for i := 0; i < 3; i++ {
		_, err := ops.Msg(r.other, "notice text", MsgOpts{IdleOnly: true})
		if !errors.Is(err, ErrBusy) {
			t.Fatalf("try %d: got %v, want ErrBusy", i, err)
		}
	}
	for _, w := range warns {
		if strings.Contains(w, "cannot read the input line") {
			t.Fatalf("unexpected draft warning while busy under IdleOnly: %v", warns)
		}
	}

	// Once idle on an uncalibrated pane without prompt match, delivery works with one uncalibrated draft warning.
	r.b.Natives[r.other.ID] = "idle"
	if _, err := ops.Msg(r.other, "notice text", MsgOpts{IdleOnly: true}); err != nil {
		t.Fatalf("idle codex delivery failed: %v", err)
	}
	if !r.b.Has("text", r.other.ID) {
		t.Fatal("expected message typed once codex turned idle")
	}
}
