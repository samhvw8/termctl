package harness

import (
	"testing"
	"time"

	"github.com/samhvw8/termctl/internal/term"
	"github.com/samhvw8/termctl/internal/termtest"
)

// coverFake is the fake backend with a fake stream; onRead runs inside each status read.
type coverFake struct {
	*termtest.Fake
	*termtest.Stream
	onRead func()
}

func (c *coverFake) ProgramStatuses(panes []*term.Pane) (map[string]term.ProgramStatus, error) {
	if c.onRead != nil {
		c.onRead()
	}
	return c.Fake.ProgramStatuses(panes)
}

func openStream(t *testing.T, b *coverFake) *watchState {
	w := &watchState{say: func(string) {}, streams: map[string]*statusStream{}, kick: make(chan struct{}, 1)}
	s := &statusStream{name: "fake"}
	if err := s.open(b, w.kick, b.Stream.Handled); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.close)
	w.streams[streamKey(b)] = s
	return w
}

// A pane the stream does not cover (a remote hc terminal, "box/t7") is read every round, not seeded
// once and then read from a cache the stream never updates (council review F6).
func TestPaneTheStreamDoesNotCoverIsPolled(t *testing.T) {
	t.Parallel()
	local := termtest.MakePane(1, "", "local", "/w", "claude")
	remote := termtest.MakePane(2, "", "remote", "/w", "claude")
	f := termtest.New([]*term.Pane{local, remote}, nil)
	f.Statuses = map[string]term.ProgramStatus{remote.ID: {State: "working"}}
	b := &coverFake{Fake: f, Stream: &termtest.Stream{Covers: func(p *term.Pane) bool { return p.ID != remote.ID }}}
	w := openStream(t, b)
	ws := []worker{{b: b, p: local}, {b: b, p: remote}}
	if got := w.statuses(ws); got[remote.ID].State != "working" {
		t.Fatalf("round 1: %+v", got)
	}
	delete(f.Statuses, remote.ID)                               // the remote program went idle; no stream event says so
	f.Statuses[local.ID] = term.ProgramStatus{State: "blocked"} // the local one: only the stream says
	got := w.statuses(ws)
	if _, ok := got[remote.ID]; ok {
		t.Fatalf("round 2: the remote pane kept its first status: %+v", got)
	}
	if _, ok := got[local.ID]; ok {
		t.Fatalf("round 2: a covered, seeded pane is read from the stream, not again: %+v", got)
	}
	if f.StatusCalls != 3 {
		t.Fatalf("%d status reads, want 3 (the seed and the remote pane, then the remote pane)", f.StatusCalls)
	}
	if p := w.pushed(ws); len(p) != 1 || p[0].p.ID != local.ID {
		t.Fatalf("pushed: %+v", p)
	}
}

// A pane the stream reports on while the seed read runs keeps what the stream said in that round's
// result too, not only in the cache (council review F7).
func TestStreamReportDuringTheSeedWins(t *testing.T) {
	t.Parallel()
	p := termtest.MakePane(1, "", "w", "/w", "claude")
	f := termtest.New([]*term.Pane{p}, nil)
	f.Statuses = map[string]term.ProgramStatus{p.ID: {State: "blocked", Msg: "stale"}}
	b := &coverFake{Fake: f, Stream: &termtest.Stream{}}
	b.onRead = func() { b.Push(p.ID, term.ProgramStatus{}) } // cleared while the read runs
	w := openStream(t, b)
	if got := w.statuses([]worker{{b: b, p: p}}); got[p.ID].State != "" {
		t.Fatalf("the stale seed went into the round: %+v", got)
	}
}

// The watcher drops what a stream keeps of panes it no longer watches (council review O4): the cache and
// the seeded set held every pane that ever reported.
func TestStreamForgetsPanesNoLongerWatched(t *testing.T) {
	t.Parallel()
	a := termtest.MakePane(1, "", "a", "/w", "claude")
	c := termtest.MakePane(2, "", "c", "/w", "claude")
	f := termtest.New([]*term.Pane{a, c}, nil)
	b := &coverFake{Fake: f, Stream: &termtest.Stream{}}
	w := openStream(t, b)
	b.Push(a.ID, term.ProgramStatus{State: "working"})
	b.Push(c.ID, term.ProgramStatus{State: "working"})
	b.Push("fake:gone", term.ProgramStatus{State: "idle"}) // a pane nobody watches
	conn := w.streams[streamKey(b)].conn
	size := func() (int, int) { conn.mu.Lock(); defer conn.mu.Unlock(); return len(conn.cache), len(conn.known) }
	if n, k := size(); n != 3 || k != 3 {
		t.Fatalf("before: %d cached, %d known", n, k)
	}
	w.forgetUnwatched([]worker{{b: b, p: a}})
	if n, k := size(); n != 1 || k != 1 {
		t.Fatalf("one pane watched: %d cached, %d known", n, k)
	}
	if got := w.statuses([]worker{{b: b, p: a}}); got[a.ID].State != "working" {
		t.Fatalf("the watched pane keeps its status: %+v", got)
	}
	w.forgetUnwatched(nil)
	if n, k := size(); n != 0 || k != 0 {
		t.Fatalf("none watched: %d cached, %d known", n, k)
	}
}

// Polled workers (a free status read, iTerm2) keep their statusEvery polls while a stream kicks the
// watcher all the time (council review O6: every kick restarted the wait, and the polls waited for the
// round to end). Real clock: only it lets a kick cut a wait short. A kick every 100 ms, statusEvery 1 s,
// a 3 s wait: the polls at 1 s and 2 s must happen.
func TestFrequentKicksDoNotHoldOffPolls(t *testing.T) {
	t.Parallel()
	pr := termtest.MakePane(1, "", "pushed", "/w", "claude")
	fr := termtest.New([]*term.Pane{pr}, nil)
	fr.BackendName, fr.CostlyStatus = "rex", true
	b := &coverFake{Fake: fr, Stream: &termtest.Stream{}}
	w := openStream(t, b)
	pi := termtest.MakePane(2, "", "polled", "/w", "claude")
	fi := termtest.New([]*term.Pane{pi}, nil)
	fi.BackendName = "iterm"
	w.t = &Tasks{Clock: RealClock{}}
	w.seen = map[string]term.ProgramStatus{}
	w.ws = []worker{{b: b, p: pr}, {b: fi, p: pi}}
	stop := make(chan struct{})
	defer close(stop)
	go func() {
		tick := time.NewTicker(100 * time.Millisecond)
		defer tick.Stop()
		for {
			select {
			case <-stop:
				return
			case <-tick.C:
				select {
				case w.kick <- struct{}{}:
				default:
				}
			}
		}
	}()
	w.between(3, 1)
	n := fi.StatusCalls // the polls ran in between, on this goroutine
	if n < 2 {
		t.Fatalf("%d polls in a 3 s wait with statusEvery 1 s under a kick every 100 ms, want at least 2", n)
	}
}
