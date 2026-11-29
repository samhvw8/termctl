package term

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"net"
	"strings"
	"time"
)

// StreamStatus makes HcBackend a StatusStreamer: it connects to the core's socket (the one the other
// calls use) and calls events.subscribe in plain mode, so the connection then carries only the reply
// (a snapshot of every terminal) and event notifications, one JSON line each. It turns those into
// StatusEvents. Connecting to a socket never starts a core, so with no core it fails at once, and no
// hc process runs per stream. The stream runs until ctx ends or the core stops (the socket closes),
// or nothing arrives for hcStreamQuiet: the core sends a heartbeat every 15 s. Checked against hc
// 0.1.22: a printf of OSC 7501 reaches the stream in milliseconds (e2e TestHcStatusStream), where a
// ProgramStatuses read costs an hc ls process.
func (b *HcBackend) StreamStatus(ctx context.Context) (<-chan StatusEvent, error) {
	conn, err := net.DialTimeout("unix", b.socket(), hcDialTimeout)
	if err != nil {
		return nil, BackendErr("hc events: herdr-core is not running; open Herdr first")
	}
	conn.SetWriteDeadline(time.Now().Add(CallTimeout))
	if _, err := conn.Write([]byte(hcSubscribe + "\n")); err != nil {
		conn.Close()
		return nil, BackendErr("hc events: %v", err)
	}
	conn.SetWriteDeadline(time.Time{})
	parent := ctx
	ctx, cancel := context.WithCancel(parent)
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	ch := make(chan StatusEvent, 64)
	go func() {
		defer close(ch)
		defer cancel()
		defer stop()
		s := newHcStatusStream()
		sc := bufio.NewScanner(quietReader{conn, hcStreamQuiet})
		sc.Buffer(make([]byte, 0, 64<<10), 32<<20) // a snapshot is one line with every terminal's record
		var bad error
	read:
		for sc.Scan() {
			evs, err := s.line(sc.Bytes())
			if err != nil {
				bad = err
				break
			}
			for _, ev := range evs {
				select {
				case ch <- ev:
				case <-ctx.Done():
					break read
				}
			}
		}
		scanErr := sc.Err()
		cancel()
		conn.Close()
		if parent.Err() != nil {
			return // the caller ended the stream: no reason to give
		}
		var end error
		var ne net.Error
		switch {
		case bad != nil:
			end = BackendErr("hc events: %v", bad)
		case errors.As(scanErr, &ne) && ne.Timeout():
			end = BackendErr("hc events: nothing from the core for %v, not even a heartbeat", hcStreamQuiet)
		case scanErr != nil:
			end = BackendErr("hc events: %v", scanErr)
		default:
			end = BackendErr("hc events: the stream ended (the core stopped)")
		}
		select {
		case ch <- StatusEvent{Err: end}:
		case <-parent.Done():
		}
	}()
	return ch, nil
}

// hcSubscribe asks for every terminal's events in plain mode: no hello first, so the reply carries no
// channel and the connection carries only notifications after it.
const hcSubscribe = `{"jsonrpc":"2.0","id":1,"method":"events.subscribe","params":{}}`

// hcStreamQuiet is how long a subscription may stay silent: the core sends a heartbeat every 15 s,
// so four missed ones mean the core hangs or the socket is dead.
var hcStreamQuiet = 60 * time.Second

// quietReader reads from a connection and fails when nothing arrives within d of the read.
type quietReader struct {
	c net.Conn
	d time.Duration
}

func (q quietReader) Read(p []byte) (int, error) {
	q.c.SetReadDeadline(time.Now().Add(q.d))
	return q.c.Read(p)
}

// hcStatusStream follows the status of each local terminal through hc events: snapshots (the first
// line, and every "missed" notification) set all of them, status events set one. It says only what
// changed, and drops events a snapshot already covers (seq not above the snapshot's).
type hcStatusStream struct {
	seq  int64
	last map[string]ProgramStatus // address -> the status last given
}

func newHcStatusStream() *hcStatusStream {
	return &hcStatusStream{seq: -1, last: map[string]ProgramStatus{}}
}

// hcStatus is a Terminal record's status, and a status event's: null when the program reports none.
type hcStatus struct {
	State string `json:"state"`
	Kind  string `json:"kind"`
	Msg   string `json:"msg"`
}

func (s *hcStatus) program() ProgramStatus {
	if s == nil {
		return ProgramStatus{}
	}
	return ProgramStatus{State: strings.ToLower(s.State), Kind: s.Kind, Msg: s.Msg}
}

// hcSnapTerminal is the part of a Terminal record that status uses.
type hcSnapTerminal struct {
	Address string    `json:"address"`
	Status  *hcStatus `json:"status"`
}

// hcEventLine is one line of an events.subscribe connection: the reply ({id, result: the snapshot})
// or a JSON-RPC notification (event, heartbeat, missed). hc events --json prints the same lines,
// with the bare result ({channel, seq, terminals}) first.
type hcEventLine struct {
	ID        *int64            `json:"id"`
	Result    *hcSubscribed     `json:"result"`
	Error     *hcRPCError       `json:"error"`
	Method    string            `json:"method"`
	Seq       *int64            `json:"seq"`
	Terminals []json.RawMessage `json:"terminals"`
	Params    struct {
		Seq       int64             `json:"seq"`
		Type      string            `json:"type"`
		Terminal  string            `json:"terminal"`
		Terminals []json.RawMessage `json:"terminals"`
		Data      struct {
			Status *hcStatus `json:"status"`
		} `json:"data"`
	} `json:"params"`
}

// hcSubscribed is the reply to events.subscribe: the snapshot.
type hcSubscribed struct {
	Seq       *int64            `json:"seq"`
	Terminals []json.RawMessage `json:"terminals"`
}

// hcRPCError is a JSON-RPC error reply.
type hcRPCError struct {
	Message string `json:"message"`
	Data    struct {
		Kind string `json:"kind"`
	} `json:"data"`
}

// hcLocal: a terminal of this core. A remote machine's terminal has an address with its host
// ("box/t7"), and its status is that machine's business.
func hcLocal(addr string) bool { return addr != "" && !strings.Contains(addr, "/") }

// StreamCovers makes HcBackend a StreamCoverage: hc events reports this core's terminals only, so a
// remote one is read each round as before (council review F6).
func (b *HcBackend) StreamCovers(p *Pane) bool { return hcLocal(p.Native) }

// line reads one line and gives the status changes it carries. A line that is not JSON, a heartbeat,
// or an event of another type gives nothing. An error means the line could not be applied (a
// snapshot in a shape this does not know): the stream must end, so that the caller reads again.
func (s *hcStatusStream) line(raw []byte) ([]StatusEvent, error) {
	var l hcEventLine
	if json.Unmarshal(raw, &l) != nil {
		return nil, nil
	}
	switch {
	case l.ID != nil && l.Error != nil: // events.subscribe refused
		return nil, errors.New("events.subscribe: " + l.Error.Message)
	case l.ID != nil && l.Result != nil && l.Result.Seq != nil: // the reply to events.subscribe
		return s.snapshot(*l.Result.Seq, l.Result.Terminals)
	case l.ID != nil:
		return nil, errors.New("events.subscribe: a reply this termctl does not read: " + Cut(string(raw), 80))
	case l.Method == "" && l.Seq != nil: // the first line of hc events --json
		return s.snapshot(*l.Seq, l.Terminals)
	case l.Method == "missed": // fell behind: a fresh snapshot replaces what was dropped
		return s.snapshot(l.Params.Seq, l.Params.Terminals)
	case l.Method == "event" && l.Params.Type == "status":
		if l.Params.Seq <= s.seq || !hcLocal(l.Params.Terminal) {
			return nil, nil
		}
		s.seq = l.Params.Seq
		if ev, ok := s.set(l.Params.Terminal, l.Params.Data.Status.program()); ok {
			return []StatusEvent{ev}, nil
		}
		return nil, nil
	case l.Method == "event" && (l.Params.Type == "finished" || l.Params.Type == "removed"):
		if l.Params.Seq <= s.seq {
			return nil, nil
		}
		s.seq = l.Params.Seq
		return s.forget(l.Params.Terminal), nil
	case l.Method == "event":
		if l.Params.Seq > s.seq {
			s.seq = l.Params.Seq
		}
	}
	return nil, nil
}

// forget drops a terminal that finished or was removed, and gives a zero status when it had one.
func (s *hcStatusStream) forget(addr string) []StatusEvent {
	prev, seen := s.last[addr]
	delete(s.last, addr)
	if !seen || prev.State == "" {
		return nil
	}
	return []StatusEvent{{PaneID: "hc:" + addr}}
}

// snapshot sets every local terminal it lists, and clears the ones given before that it no longer
// lists (they ended or were removed while the events were dropped).
func (s *hcStatusStream) snapshot(seq int64, terms []json.RawMessage) ([]StatusEvent, error) {
	seen := map[string]bool{}
	var out []StatusEvent
	for _, raw := range terms {
		var t hcSnapTerminal
		if err := json.Unmarshal(raw, &t); err != nil || t.Address == "" {
			return nil, errors.New("a snapshot lists terminals in a shape this termctl does not read: " + Cut(string(raw), 80))
		}
		if !hcLocal(t.Address) {
			continue
		}
		seen[t.Address] = true
		if ev, ok := s.set(t.Address, t.Status.program()); ok {
			out = append(out, ev)
		}
	}
	for addr, st := range s.last {
		if !seen[addr] && st.State != "" {
			if ev, ok := s.set(addr, ProgramStatus{}); ok {
				out = append(out, ev)
			}
		}
	}
	s.seq = seq
	return out, nil
}

// set records a terminal's status, and gives it when it is new. The first word on a terminal is
// always given, an empty one too: it tells the caller the terminal reports nothing, so it needs no read.
func (s *hcStatusStream) set(addr string, st ProgramStatus) (StatusEvent, bool) {
	if prev, seen := s.last[addr]; seen && prev == st {
		return StatusEvent{}, false
	}
	s.last[addr] = st
	return StatusEvent{PaneID: "hc:" + addr, Status: st}, true
}
