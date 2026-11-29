package e2e

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/samhvw8/termctl/internal/term"
)

// The Rex backend's status stream (rex events) on a private server: an OSC 7501 blocked printed in
// a block reaches the stream within 2 s, with its kind and message; a clear gives "no status"; and
// the stream ends with a reason when the server goes away. It logs the latency of the stream next to
// one ProgramStatuses read (a rex do process), the numbers in .okf/architecture/backends.md.
func TestRexStatusStream(t *testing.T) {
	r := newRexRig(t)
	for _, kv := range r.env {
		if k, v, _ := strings.Cut(kv, "="); k == "REX_RUNTIME_DIR" {
			t.Setenv(k, v)
		}
	}
	t.Setenv("REX_SERVER", r.addr)
	t.Setenv("REX_BIN_DIR", filepath.Dir(r.bin))
	for _, k := range []string{"REX_SESSION", "REX_BLOCK", "REX_CLIENT"} {
		t.Setenv(k, "")
	}
	b := term.NewRex()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	events, err := b.StreamStatus(ctx)
	if err != nil {
		t.Fatal(err)
	}

	// rex events may not be subscribed yet when StreamStatus returns, and a report sent before is not
	// replayed: each report repeats every 0.1 s until the test has seen it (the seen files), so the
	// first event can never be missed (council review F15). The latency is still that of the first one.
	go1, go2 := filepath.Join(r.dir, "go1"), filepath.Join(r.dir, "go2")
	seen1, seen2 := filepath.Join(r.dir, "seen1"), filepath.Join(r.dir, "seen2")
	script := "until [ -e " + go1 + " ]; do sleep 0.02; done; " +
		"until [ -e " + seen1 + " ]; do printf '\\033]7501;state=blocked:kind=permission:msg=UnVuIHg/\\007'; sleep 0.1; done; " +
		"until [ -e " + go2 + " ]; do sleep 0.02; done; " +
		"until [ -e " + seen2 + " ]; do printf '\\033]7501;state=clear\\007'; sleep 0.1; done; sleep 600"
	var win struct {
		BlockIDs []string `json:"block_ids"`
	}
	json.Unmarshal([]byte(r.rex("window", "new", "-s", r.session, "--focus=false", "--json", "--shell=none", "--", "/bin/sh", "-c", script)), &win)
	if len(win.BlockIDs) != 1 {
		t.Fatal("no block")
	}
	pane := "rex:" + uuid(win.BlockIDs[0])

	next := func(what string, until time.Time, match func(term.StatusEvent) bool) term.StatusEvent {
		t.Helper()
		for {
			select {
			case ev, ok := <-events:
				if !ok {
					t.Fatalf("%s: the stream closed", what)
				}
				if match(ev) {
					return ev
				}
			case <-time.After(time.Until(until)):
				t.Fatalf("%s: not on the stream in time", what)
			}
		}
	}
	start := time.Now()
	os.WriteFile(go1, nil, 0o600)
	ev := next("blocked", start.Add(2*time.Second), func(ev term.StatusEvent) bool { return ev.PaneID == pane && ev.Status.State != "" })
	streamed := time.Since(start)
	os.WriteFile(seen1, nil, 0o600)
	if ev.Status != (term.ProgramStatus{State: "blocked", Kind: "permission", Msg: "Run x?"}) {
		t.Fatalf("status %+v", ev.Status)
	}

	panes, err := b.ListPanes()
	if err != nil {
		t.Fatal(err)
	}
	var p *term.Pane
	for _, x := range panes {
		if x.ID == pane {
			p = x
		}
	}
	if p == nil {
		t.Fatalf("%s is not listed", pane)
	}
	start = time.Now()
	st, err := b.ProgramStatuses([]*term.Pane{p})
	read := time.Since(start)
	if err != nil || st[pane] != ev.Status {
		t.Fatalf("the read says %+v (%v), the stream %+v", st[pane], err, ev.Status)
	}
	t.Logf("blocked: on the stream %v after the printf was let go (incl. a 20 ms poll in the block); one ProgramStatuses read: %v", streamed.Round(time.Millisecond), read.Round(time.Millisecond))

	start = time.Now()
	os.WriteFile(go2, nil, 0o600)
	next("clear", start.Add(2*time.Second), func(ev term.StatusEvent) bool { return ev.PaneID == pane && ev.Status.State == "" })
	os.WriteFile(seen2, nil, 0o600)

	r.rex("server", "stop")
	ev = next("the end", time.Now().Add(5*time.Second), func(ev term.StatusEvent) bool { return ev.Err != nil })
	t.Logf("the end: %v", ev.Err)
	select {
	case _, ok := <-events:
		if ok {
			t.Fatal("an event after the end")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the stream did not close after the server went away")
	}
}
