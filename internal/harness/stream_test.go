package harness

import (
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/samhvw8/termctl/internal/term"
	"github.com/samhvw8/termctl/internal/termtest"
)

// streamProbe is a probe whose backend also pushes status (term.StatusStreamer), as Rex does.
type streamProbe struct {
	*probe
	*termtest.Stream
	mu     sync.Mutex
	sentAt []time.Time // real time of each DIALOG notice, for the real-clock test
}

func (s *streamProbe) SendText(pane *term.Pane, text string) error {
	if strings.Contains(text, "DIALOG") {
		s.mu.Lock()
		s.sentAt = append(s.sentAt, time.Now())
		s.mu.Unlock()
	}
	return s.probe.SendText(pane, text)
}

func streamTasks(r *rig, s *streamProbe) *Tasks {
	ts := r.as(r.owner)
	ts.Backend = s
	ts.streamHandled = s.Stream.Handled
	ts.Factory = func(string, map[string]string) (term.Backend, error) { return s, nil }
	return ts
}

// streamRig: a task's worker on a backend whose status read costs a process (Rex), which also pushes
// status. When the worker's screen is first read, its dialog opens and the stream reports it blocked.
func streamRig(t *testing.T) (*rig, *Task, *streamProbe) {
	r := newRig(t)
	x := r.mustNew(t, nil, NewOpts{})
	r.pane(x).Process = "claude"
	r.b.CostlyStatus = true
	p := &probe{Fake: r.b, clock: r.clock}
	s := &streamProbe{probe: p, Stream: &termtest.Stream{}}
	pushed := false
	p.onCapture = func(pane *term.Pane) {
		if pane.ID == x.Pane && !pushed {
			pushed = true
			r.b.State[x.Pane].Dialog = &termtest.Dialog{Body: "touch x", Options: []string{"Yes", "No"}, Selected: 1}
			s.Push(x.Pane, term.ProgramStatus{State: "blocked", Kind: "permission", Msg: "Run touch x?"})
		}
	}
	return r, x, s
}

// A blocked status the stream pushes gets the worker's screen read and the DIALOG notice at once, not
// at the next round; and with the stream up, the costly status read runs only to seed the stream.
func TestPushedBlockedStatusReadsTheScreenAtOnce(t *testing.T) {
	t.Parallel()
	r, _, s := streamRig(t)
	ts := streamTasks(r, s)
	start := r.clock.T
	if err := ts.Watch(WatchOpts{Rounds: 3, Interval: 3, StatusEvery: 1}); err != nil {
		t.Fatal(err)
	}
	got := s.probe.sentAt[r.owner.ID]
	if len(got) != 1 || got[0]-start >= 1 {
		t.Fatalf("want one notice before the next round (3 s); sent at %v (start %v)", got, start)
	}
	if notes := ownerNotes(r); len(notes) != 1 || !strings.Contains(notes[0], "the harness reports: Run touch x?") {
		t.Fatalf("%q", notes)
	}
	if s.Opens != 1 || s.polls != 1 {
		t.Fatalf("stream opens %d, status reads %d; want 1 and 1 (the seed only)", s.Opens, s.polls)
	}
}

// With the real clock, a pushed blocked status ends the wait between rounds at once.
func TestPushedBlockedStatusWakesTheWatcher(t *testing.T) {
	// Not parallel: asserts wall-clock <1s under RealClock; parallel -race load can add scheduling delay.
	r, _, s := streamRig(t)
	ts := streamTasks(r, s)
	ts.Clock = RealClock{}
	start := time.Now()
	if err := ts.Watch(WatchOpts{Rounds: 2, Interval: 3, StatusEvery: -1}); err != nil {
		t.Fatal(err)
	}
	if len(s.sentAt) != 1 || s.sentAt[0].Sub(start) > time.Second {
		t.Fatalf("want one notice within a second; sent %v after the start", func() []time.Duration {
			var d []time.Duration
			for _, at := range s.sentAt {
				d = append(d, at.Sub(start))
			}
			return d
		}())
	}
}

// A stream that ends is logged once; the watcher polls (one read per round) until it opens the stream
// again, 5 s later, and seeds it. A stream that ends again before it stayed up for 30 s waits 30 s.
func TestStatusStreamEndFallsBackToPollingAndReopens(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	x := r.mustNew(t, nil, NewOpts{})
	r.pane(x).Process = "claude"
	r.b.CostlyStatus = true
	p := &probe{Fake: r.b, clock: r.clock}
	s := &streamProbe{probe: p, Stream: &termtest.Stream{}}
	ts := streamTasks(r, s)
	var logs []string
	round := 0
	type seen struct{ opens, polls int }
	var at []seen
	err := ts.Watch(WatchOpts{Rounds: 8, Interval: 3, StatusEvery: 1, Log: func(m string) { logs = append(logs, m) },
		Restart: func() bool {
			round++
			if round > 1 {
				at = append(at, seen{s.Opens, s.polls}) // after round-1
			}
			if round == 2 || round == 5 {
				s.End(errors.New("rex events: server went away"))
			}
			return false
		}})
	if err != nil {
		t.Fatal(err)
	}
	at = append(at, seen{s.Opens, s.polls})
	// rounds start at 0, 3, 6, ... s. Round 1 opens and seeds; the end before round 2 makes rounds 2 and
	// 3 poll; round 4 (9 s, past 3+5) opens again and seeds; the end before round 5, 3 s after that
	// open, waits 30 s: rounds 5 to 8 poll.
	want := []seen{{1, 1}, {1, 2}, {1, 3}, {2, 4}, {2, 5}, {2, 6}, {2, 7}, {2, 8}}
	for i := range want {
		if i >= len(at) || at[i] != want[i] {
			t.Fatalf("after each round (opens, reads): %v, want %v", at, want)
		}
	}
	var ended []string
	for _, l := range logs {
		if strings.Contains(l, "status stream ended") {
			ended = append(ended, l)
		}
	}
	if len(ended) != 1 || !strings.Contains(ended[0], "server went away") || !strings.Contains(ended[0], "in 5s") {
		t.Fatalf("want the end logged once, with its reason: %q", ended)
	}
}

// A stream that cannot open leaves the watcher polling, as before, and is tried again later.
func TestStatusStreamThatCannotOpenPolls(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	x := r.mustNew(t, nil, NewOpts{})
	r.pane(x).Process = "claude"
	r.b.CostlyStatus = true
	p := &probe{Fake: r.b, clock: r.clock}
	s := &streamProbe{probe: p, Stream: &termtest.Stream{Fail: errors.New("no Rex server is running")}}
	ts := streamTasks(r, s)
	var logs []string
	if err := ts.Watch(WatchOpts{Rounds: 4, Interval: 3, StatusEvery: 1, Log: func(m string) { logs = append(logs, m) }}); err != nil {
		t.Fatal(err)
	}
	if s.polls != 4 || s.Opens != 2 { // tries at 0 s and 9 s (0+5 falls between rounds)
		t.Fatalf("reads %d, opens %d", s.polls, s.Opens)
	}
	n := 0
	for _, l := range logs {
		if strings.Contains(l, "did not open") {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("want one log line for the failed opens: %q", logs)
	}
}
