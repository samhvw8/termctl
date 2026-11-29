package harness

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"

	"github.com/samhvw8/termctl/internal/term"
)

const (
	// streamSteady is how long a status stream must stay up to count as working again: its failures
	// are forgotten, and the next end is logged again.
	streamSteady = 30.0
)

// streamRetry is the wait before a status stream that ended is opened again: the first wait, then
// every later one until the stream stays up for streamSteady.
var streamRetry = []float64{5, 30}

// statusStream is one terminal server's pushed program status (term.StatusStreamer), kept by the
// watcher across rounds. While it is up, the watcher reads status from its cache, and asks the
// backend (term.StatusReader) only for panes the stream has said nothing about since it opened:
// once each, to seed the cache. When it ends, the watcher polls as before and opens it again later.
type statusStream struct {
	name     string
	conn     *streamConn // nil while closed
	openedAt float64
	fails    int     // ends in a row that came before streamSteady
	retryAt  float64 // when a closed stream may be opened again
	down     bool    // its end was logged; the next one is not, until it stays up for streamSteady
}

// streamConn is one open stream. Its reader goroutine owns the writes; the watcher reads under mu.
type streamConn struct {
	cancel context.CancelFunc
	mu     sync.Mutex
	cache  map[string]term.ProgramStatus // pane ID -> status; a pane with none is left out
	known  map[string]bool               // panes seeded, or reported by the stream
	ended  bool
	err    error // why it ended, when the backend said
}

// streamKey names a backend's server: its name and ServerRef, as memoKey does for a pane list.
func streamKey(b term.Backend) string {
	ref := b.ServerRef()
	keys := make([]string, 0, len(ref))
	for k := range ref {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var s strings.Builder
	s.WriteString(b.Name())
	for _, k := range keys {
		fmt.Fprintf(&s, "\x00%s=%s", k, ref[k])
	}
	return s.String()
}

// covers: the backend's stream reports p (term.StreamCoverage; every pane when it does not say).
func covers(b term.Backend, p *term.Pane) bool {
	c, ok := b.(term.StreamCoverage)
	return !ok || c.StreamCovers(p)
}

// streamable: a backend the watcher reads status from through a stream. It must also be a
// StatusReader, to seed the stream and to poll while it is down.
func streamable(b term.Backend) (term.StatusStreamer, bool) {
	s, ok := b.(term.StatusStreamer)
	_, reads := b.(term.StatusReader)
	return s, ok && reads
}

// open starts the stream and its reader. A blocked event sends on kick (without waiting), so the
// watcher looks at that pane's screen at once.
// handled, when set (tests: Tasks.streamHandled), is called after each event is handled.
func (s *statusStream) open(sr term.StatusStreamer, kick chan<- struct{}, handled func(term.StatusEvent)) error {
	ctx, cancel := context.WithCancel(context.Background())
	ch, err := sr.StreamStatus(ctx)
	if err != nil {
		cancel()
		return err
	}
	c := &streamConn{cancel: cancel, cache: map[string]term.ProgramStatus{}, known: map[string]bool{}}
	s.conn = c
	go func() {
		for ev := range ch {
			c.handle(ev, kick)
			if handled != nil {
				handled(ev)
			}
		}
		c.mu.Lock()
		c.ended = true
		c.mu.Unlock()
	}()
	return nil
}

// handle applies one event to the cache; a blocked status kicks the watcher.
func (c *streamConn) handle(ev term.StatusEvent, kick chan<- struct{}) {
	if ev.Err != nil {
		c.mu.Lock()
		c.ended, c.err = true, ev.Err
		c.mu.Unlock()
		return
	}
	c.mu.Lock()
	if ev.Status.State == "" {
		delete(c.cache, ev.PaneID)
	} else {
		c.cache[ev.PaneID] = ev.Status
	}
	c.known[ev.PaneID] = true // what it reports now is newer than any seed
	c.mu.Unlock()
	if ev.Status.Blocked() {
		select {
		case kick <- struct{}{}:
		default:
		}
	}
}

func (s *statusStream) close() {
	if s.conn != nil {
		s.conn.cancel()
		s.conn = nil
	}
}

// up: the stream is open and has not ended.
func (s *statusStream) up() bool {
	if s.conn == nil {
		return false
	}
	s.conn.mu.Lock()
	defer s.conn.mu.Unlock()
	return !s.conn.ended
}

// cached is what the stream knows of these panes.
func (s *statusStream) cached(panes []*term.Pane) map[string]term.ProgramStatus {
	out := map[string]term.ProgramStatus{}
	if s.conn == nil {
		return out
	}
	s.conn.mu.Lock()
	defer s.conn.mu.Unlock()
	for _, p := range panes {
		if st, ok := s.conn.cache[p.ID]; ok {
			out[p.ID] = st
		}
	}
	return out
}

// unseeded are the panes the stream has said nothing about, and no seed has read yet.
func (s *statusStream) unseeded(panes []*term.Pane) []*term.Pane {
	var out []*term.Pane
	s.conn.mu.Lock()
	defer s.conn.mu.Unlock()
	for _, p := range panes {
		if !s.conn.known[p.ID] {
			out = append(out, p)
		}
	}
	return out
}

// seed records a read of panes that were unseeded: a pane the stream reported on meanwhile keeps
// what the stream said, which is newer.
func (s *statusStream) seed(panes []*term.Pane, st map[string]term.ProgramStatus) {
	s.conn.mu.Lock()
	defer s.conn.mu.Unlock()
	for _, p := range panes {
		if s.conn.known[p.ID] {
			continue
		}
		s.conn.known[p.ID] = true
		if v, ok := st[p.ID]; ok && v.State != "" {
			s.conn.cache[p.ID] = v
		}
	}
}

// unknown is the part of st about panes the stream has not reported on.
func (s *statusStream) unknown(st map[string]term.ProgramStatus) map[string]term.ProgramStatus {
	out := map[string]term.ProgramStatus{}
	s.conn.mu.Lock()
	defer s.conn.mu.Unlock()
	for id, v := range st {
		if !s.conn.known[id] {
			out[id] = v
		}
	}
	return out
}

// group is one backend's workers, in the order the backends first appear.
type group struct {
	b     term.Backend
	key   string
	panes []*term.Pane
}

func groupByServer(ws []worker) []*group {
	var out []*group
	by := map[string]*group{}
	for _, w := range ws {
		k := streamKey(w.b)
		g := by[k]
		if g == nil {
			g = &group{b: w.b, key: k}
			by[k] = g
			out = append(out, g)
		}
		g.panes = append(g.panes, w.p)
	}
	return out
}

// tendStreams runs once a round: it notices streams that ended (logged once, then polled), opens
// those that may open (the first time, or after their retry wait), and forgets the failures of one
// that stayed up for streamSteady.
func (w *watchState) tendStreams(ws []worker) {
	w.forgetUnwatched(ws)
	now := w.t.clock().Now()
	for _, g := range groupByServer(ws) {
		sr, ok := streamable(g.b)
		if !ok {
			continue
		}
		s := w.streams[g.key]
		if s == nil {
			s = &statusStream{name: g.b.Name()}
			w.streams[g.key] = s
		}
		if s.conn != nil && !s.up() {
			err := s.conn.err
			s.close()
			if now-s.openedAt < streamSteady {
				s.fails++
			} else {
				s.fails = 1
			}
			wait := streamRetry[min(s.fails, len(streamRetry))-1]
			s.retryAt = now + wait
			if !s.down {
				s.down = true
				why := "it ended"
				if err != nil {
					why = err.Error()
				}
				w.say(fmt.Sprintf("status: the %s status stream ended (%s); polling until it reopens, in %gs", s.name, why, wait))
			}
		}
		if s.conn != nil && now-s.openedAt >= streamSteady {
			s.fails, s.down = 0, false
		}
		if s.conn == nil && now >= s.retryAt && coversAny(g) {
			if err := s.open(sr, w.kick, w.t.streamHandled); err != nil {
				s.fails++
				wait := streamRetry[min(s.fails, len(streamRetry))-1]
				s.retryAt = now + wait
				if !s.down {
					s.down = true
					w.say(fmt.Sprintf("status: the %s status stream did not open (%s); polling, trying again in %gs", s.name, err, wait))
				}
				continue
			}
			s.openedAt = now
		}
	}
}

// forgetUnwatched drops what each open stream keeps of panes this round does not watch (council
// review O4), so its cache and seeded set do not grow with every pane that ever reported. A pane
// watched again is seeded again.
func (w *watchState) forgetUnwatched(ws []worker) {
	keep := map[string]map[string]bool{}
	for _, g := range groupByServer(ws) {
		ids := map[string]bool{}
		for _, p := range g.panes {
			ids[p.ID] = true
		}
		keep[g.key] = ids
	}
	for key, s := range w.streams {
		if s.conn != nil {
			s.conn.keepOnly(keep[key])
		}
	}
}

// keepOnly drops the cache and seed entries of panes not in ids.
func (c *streamConn) keepOnly(ids map[string]bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for id := range c.cache {
		if !ids[id] {
			delete(c.cache, id)
		}
	}
	for id := range c.known {
		if !ids[id] {
			delete(c.known, id)
		}
	}
}

// coversAny: the group has a pane its stream reports; a stream for none is not opened.
func coversAny(g *group) bool {
	for _, p := range g.panes {
		if covers(g.b, p) {
			return true
		}
	}
	return false
}

// statuses is a round's program status of its workers: from the stream of a backend whose stream is
// up, for the panes it covers (seeding the panes it does not know yet with one read), and by a read
// (programStatuses) for the rest.
func (w *watchState) statuses(ws []worker) map[string]term.ProgramStatus {
	out := map[string]term.ProgramStatus{}
	var rest []worker
	for _, g := range groupByServer(ws) {
		s := w.streams[g.key]
		if s == nil || !s.up() {
			continue
		}
		var mine []*term.Pane
		for _, p := range g.panes {
			if covers(g.b, p) {
				mine = append(mine, p)
			}
		}
		if need := s.unseeded(mine); len(need) > 0 {
			st, err := g.b.(term.StatusReader).ProgramStatuses(need)
			if err != nil {
				w.statusErr(err) // left unseeded: the next round reads them again
				for id, v := range s.unknown(st) {
					out[id] = v // this round only, and never over what the stream said
				}
			} else {
				s.seed(need, st)
			}
		}
		// after the seed: a pane the stream reported while the seed read ran keeps what the stream
		// said (council review F7)
		for id, v := range s.cached(mine) {
			out[id] = v
		}
	}
	for _, x := range ws {
		if s := w.streams[streamKey(x.b)]; s == nil || !s.up() || !covers(x.b, x.p) {
			rest = append(rest, x)
		}
	}
	for id, v := range programStatuses(rest, w.statusErr) {
		out[id] = v
	}
	return out
}

// pushed are the workers whose status comes from a stream that is up and covers them.
func (w *watchState) pushed(ws []worker) (out []worker) {
	for _, x := range ws {
		if s := w.streams[streamKey(x.b)]; s != nil && s.up() && covers(x.b, x.p) {
			out = append(out, x)
		}
	}
	return out
}

// streamed is the cached status of workers from pushed.
func (w *watchState) streamed(ws []worker) map[string]term.ProgramStatus {
	out := map[string]term.ProgramStatus{}
	for _, g := range groupByServer(ws) {
		if s := w.streams[g.key]; s != nil {
			for id, v := range s.cached(g.panes) {
				out[id] = v
			}
		}
	}
	return out
}

func (w *watchState) closeStreams() {
	for _, s := range w.streams {
		s.close()
	}
}
