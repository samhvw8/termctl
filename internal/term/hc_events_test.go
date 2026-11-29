package term

import (
	"bufio"
	"context"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Lines as hc events --json printed them on a private core (hc 0.1.22, 2026-11-28); the snapshot is cut
// to the fields status uses, plus a few others. The missed line follows the schema README: a fresh snapshot.
const (
	hcEvSnapshot  = `{"channel":null,"seq":0,"terminals":[{"address":"t1","cols":200,"labels":{},"name":"p1","rows":120,"state":"live","status":null,"turn":0},{"address":"t2","name":"p2","state":"live","status":{"kind":"question","msg":"Run x?","state":"blocked"},"turn":0},{"address":"box/t7","name":"far","state":"live","status":{"state":"working"}}]}`
	hcEvFg        = `{"jsonrpc":"2.0","method":"event","params":{"data":{"argv":["/bin/sh"],"cwd":"/x","name":"bash","pid":52750},"seq":2,"terminal":"t1","type":"foreground"}}`
	hcEvWorking   = `{"jsonrpc":"2.0","method":"event","params":{"seq":3,"terminal":"t1","type":"status","data":{"records":{},"reported":true,"status":{"state":"working"}}}}`
	hcEvBlocked   = `{"jsonrpc":"2.0","method":"event","params":{"data":{"records":{},"reported":true,"status":{"kind":"permission","msg":"Run x?","state":"blocked"}},"seq":4,"terminal":"t1","type":"status"}}`
	hcEvTurn      = `{"jsonrpc":"2.0","method":"event","params":{"data":{"state":"blocked","turn":1},"seq":5,"terminal":"t1","type":"turn"}}`
	hcEvCleared   = `{"jsonrpc":"2.0","method":"event","params":{"data":{"records":{},"reported":true,"status":null},"seq":6,"terminal":"t1","type":"status"}}`
	hcEvStale     = `{"jsonrpc":"2.0","method":"event","params":{"data":{"records":{},"reported":true,"status":{"state":"working"}},"seq":6,"terminal":"t2","type":"status"}}`
	hcEvRemote    = `{"jsonrpc":"2.0","method":"event","params":{"data":{"records":{},"reported":true,"status":{"state":"blocked"}},"seq":7,"terminal":"box/t7","type":"status"}}`
	hcEvHeartbeat = `{"jsonrpc":"2.0","method":"heartbeat","params":{"seq":7}}`
	hcEvMissed    = `{"jsonrpc":"2.0","method":"missed","params":{"seq":57,"terminals":[{"address":"t1","state":"live","status":{"state":"done"}}]}}`
	hcEvOld       = `{"jsonrpc":"2.0","method":"event","params":{"data":{"records":{},"reported":true,"status":{"state":"error"}},"seq":50,"terminal":"t1","type":"status"}}`
	// the reply to events.subscribe on a private core's socket (hc 0.1.22, 2026-11-29), and a refusal
	hcEvReply     = `{"id":1,"jsonrpc":"2.0","result":{"channel":null,"seq":0,"terminals":[{"address":"t1","state":"live","status":null}]}}`
	hcEvRefused   = `{"id":1,"jsonrpc":"2.0","error":{"code":-32000,"data":{"kind":"machine_unknown"},"message":"machine_unknown"}}`
	hcEvFinished  = `{"jsonrpc":"2.0","method":"event","params":{"data":{"exit_code":0,"finished_ms":1795916775488,"reason":"exited","signal":null},"seq":7,"terminal":"t1","type":"finished"}}`
	hcEvRemovedT2 = `{"jsonrpc":"2.0","method":"event","params":{"data":{},"seq":8,"terminal":"t2","type":"removed"}}`
	hcEvMissedIDs = `{"jsonrpc":"2.0","method":"missed","params":{"seq":60,"terminals":["t1","t2"]}}`
)

func TestHcStatusStreamParsesEvents(t *testing.T) {
	s := newHcStatusStream()
	type ev = StatusEvent
	steps := []struct {
		name, line string
		want       []ev
	}{
		{"the snapshot gives every local terminal, one with no status too", hcEvSnapshot,
			[]ev{{PaneID: "hc:t1"}, {PaneID: "hc:t2", Status: ProgramStatus{State: "blocked", Kind: "question", Msg: "Run x?"}}}},
		{"foreground is not status", hcEvFg, nil},
		{"not JSON", "Error: core went away", nil},
		{"working", hcEvWorking, []ev{{PaneID: "hc:t1", Status: ProgramStatus{State: "working"}}}},
		{"the same again gives nothing", hcEvWorking, nil},
		{"blocked with its reason", hcEvBlocked, []ev{{PaneID: "hc:t1", Status: ProgramStatus{State: "blocked", Kind: "permission", Msg: "Run x?"}}}},
		{"turn is not status", hcEvTurn, nil},
		{"status null clears", hcEvCleared, []ev{{PaneID: "hc:t1"}}},
		{"an event the snapshot covers is dropped", hcEvStale, nil},
		{"a remote terminal is skipped", hcEvRemote, nil},
		{"heartbeat", hcEvHeartbeat, nil},
		{"missed sets what it lists and clears what it no longer lists", hcEvMissed,
			[]ev{{PaneID: "hc:t1", Status: ProgramStatus{State: "done"}}, {PaneID: "hc:t2"}}},
		{"an event older than the missed snapshot is dropped", hcEvOld, nil},
	}
	for _, st := range steps {
		got, err := s.line([]byte(st.line))
		if err != nil {
			t.Fatalf("%s: %v", st.name, err)
		}
		if len(got) != len(st.want) {
			t.Fatalf("%s: got %+v, want %+v", st.name, got, st.want)
		}
		for i := range got {
			if got[i] != st.want[i] {
				t.Fatalf("%s: got %+v, want %+v", st.name, got, st.want)
			}
		}
	}
	if evs, err := newHcStatusStream().line([]byte(hcEvReply)); err != nil || len(evs) != 1 || evs[0] != (StatusEvent{PaneID: "hc:t1"}) {
		t.Fatalf("the subscribe reply is the snapshot: %+v %v", evs, err)
	}
	if _, err := newHcStatusStream().line([]byte(hcEvRefused)); err == nil {
		t.Fatal("a refused subscribe must end the stream")
	}
	if _, err := s.line([]byte(hcEvMissedIDs)); err == nil {
		t.Fatal("a missed that lists only addresses must end the stream, so that the caller reads again")
	}
}

// TestHcStreamStatusStartsNoCore: with no core on the socket, StreamStatus fails and runs no hc,
// which would start a core.
func TestHcStreamStatusStartsNoCore(t *testing.T) {
	dir := t.TempDir()
	marker := filepath.Join(dir, "ran")
	if err := os.WriteFile(filepath.Join(dir, "hc"), []byte("#!/bin/sh\ntouch "+marker+"\nsleep 5\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	b := NewHc(filepath.Join(dir, "none.sock"))
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	ch, err := b.StreamStatus(ctx)
	if err == nil || ch != nil {
		t.Fatalf("StreamStatus with no core: %v %v", ch, err)
	}
	time.Sleep(100 * time.Millisecond)
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("StreamStatus ran hc with no core listening")
	}
}

// hc events reports this core's terminals only: a remote one ("box/t7") is not covered (council review F6).
func TestHcStreamCoversLocalTerminalsOnly(t *testing.T) {
	b := &HcBackend{}
	if !b.StreamCovers(&Pane{Native: "t7"}) || b.StreamCovers(&Pane{Native: "box/t7"}) {
		t.Fatal("covers local terminals only")
	}
}

// fakeCore listens on a unix socket as herdr-core does, checks the subscribe call, and writes lines.
func fakeCore(t *testing.T, lines ...string) (sock string, gone <-chan struct{}) {
	t.Helper()
	dir, err := os.MkdirTemp("", "hc") // t.TempDir holds the test name: too long for a socket path
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	sock = filepath.Join(dir, "c.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	closed := make(chan struct{})
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		req, err := bufio.NewReader(c).ReadString('\n')
		if err != nil || strings.TrimSpace(req) != hcSubscribe {
			t.Errorf("request %q (%v)", req, err)
			return
		}
		for _, l := range lines {
			if l == "HOLD" { // keep the connection open until the client closes it
				io.Copy(io.Discard, c)
				close(closed)
				return
			}
			c.Write([]byte(l + "\n"))
		}
	}()
	return sock, closed
}

func drain(t *testing.T, ch <-chan StatusEvent) (evs []StatusEvent, end error) {
	t.Helper()
	timeout := time.After(5 * time.Second)
	for {
		select {
		case ev, ok := <-ch:
			if !ok {
				return evs, end
			}
			if ev.Err != nil {
				end = ev.Err
			} else {
				evs = append(evs, ev)
			}
		case <-timeout:
			t.Fatal("the stream did not end")
		}
	}
}

// The stream is a direct events.subscribe on the core's socket (council review O3): the reply is the
// snapshot, events follow, and a closed socket ends the stream with a reason.
func TestHcStreamSubscribesOnTheSocket(t *testing.T) {
	sock, _ := fakeCore(t, hcEvReply, hcEvWorking)
	ch, err := NewHc(sock).StreamStatus(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	evs, end := drain(t, ch)
	want := []StatusEvent{{PaneID: "hc:t1"}, {PaneID: "hc:t1", Status: ProgramStatus{State: "working"}}}
	if len(evs) != 2 || evs[0] != want[0] || evs[1] != want[1] {
		t.Fatalf("events %+v", evs)
	}
	if end == nil || !strings.Contains(end.Error(), "core stopped") {
		t.Fatalf("end: %v", end)
	}
}

func TestHcStreamEndsOnARefusedSubscribe(t *testing.T) {
	sock, _ := fakeCore(t, hcEvRefused, "HOLD")
	ch, err := NewHc(sock).StreamStatus(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if _, end := drain(t, ch); end == nil || !strings.Contains(end.Error(), "machine_unknown") {
		t.Fatalf("end: %v", end)
	}
}

func TestHcStreamEndsWhenTheCoreFallsSilent(t *testing.T) {
	defer func(d time.Duration) { hcStreamQuiet = d }(hcStreamQuiet)
	hcStreamQuiet = 200 * time.Millisecond
	sock, _ := fakeCore(t, hcEvReply, "HOLD")
	ch, err := NewHc(sock).StreamStatus(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if _, end := drain(t, ch); end == nil || !strings.Contains(end.Error(), "heartbeat") {
		t.Fatalf("end: %v", end)
	}
}

// Ending the context closes the connection and the channel, with no reason given.
func TestHcStreamClosesTheSocketWhenTheCallerEnds(t *testing.T) {
	sock, gone := fakeCore(t, hcEvReply, "HOLD")
	ctx, cancel := context.WithCancel(context.Background())
	ch, err := NewHc(sock).StreamStatus(ctx)
	if err != nil {
		t.Fatal(err)
	}
	<-ch // the snapshot
	cancel()
	if _, end := drain(t, ch); end != nil {
		t.Fatalf("a caller's end gives no reason: %v", end)
	}
	select {
	case <-gone:
	case <-time.After(5 * time.Second):
		t.Fatal("the core still holds the connection")
	}
}

// A terminal that finishes or is removed is forgotten, with a zero status when it had one (council
// review O4).
func TestHcStatusStreamForgetsEndedTerminals(t *testing.T) {
	s := newHcStatusStream()
	s.line([]byte(hcEvSnapshot)) // t1 none, t2 blocked
	s.line([]byte(hcEvWorking))  // t1 working, seq 3
	evs, _ := s.line([]byte(hcEvFinished))
	if len(evs) != 1 || evs[0] != (StatusEvent{PaneID: "hc:t1"}) {
		t.Fatalf("finished: %+v", evs)
	}
	evs, _ = s.line([]byte(hcEvRemovedT2))
	if len(evs) != 1 || evs[0] != (StatusEvent{PaneID: "hc:t2"}) {
		t.Fatalf("removed: %+v", evs)
	}
	if len(s.last) != 0 {
		t.Fatalf("kept %v", s.last)
	}
}
