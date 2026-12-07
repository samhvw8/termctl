package harness

import (
	"fmt"
	"strings"
	"testing"

	"github.com/samhvw8/termctl/internal/term"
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
