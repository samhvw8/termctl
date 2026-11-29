package term

import (
	"context"
	"os"
	"path/filepath"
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
