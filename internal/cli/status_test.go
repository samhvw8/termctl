package cli

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/samhvw8/termctl/internal/term"
	"github.com/samhvw8/termctl/internal/termtest"
)

type failingStatusBackend struct{ *termtest.Fake }

func (f failingStatusBackend) ProgramStatuses([]*term.Pane) (map[string]term.ProgramStatus, error) {
	return nil, term.BackendErr("status unavailable")
}

func TestTermctlLsFillsProgramStatus(t *testing.T) {
	e := layoutEnv(t)
	e.b.Statuses = map[string]term.ProgramStatus{
		"fake:1": {State: "blocked", Kind: "permission", Msg: "Run x?"},
		"fake:9": {State: "idle"},
	}

	code, out, stderr := e.termctl("ls")
	if code != 0 || stderr != "" {
		t.Fatalf("ls: code=%d stderr=%q", code, stderr)
	}
	if e.b.StatusCalls != 1 {
		t.Fatalf("StatusCalls = %d, want 1", e.b.StatusCalls)
	}
	header := strings.SplitN(out, "\n", 2)[0]
	if !strings.Contains(header, "STATUS") {
		t.Fatalf("missing STATUS column: %q", header)
	}
	if !strings.Contains(out, "blocked: Run x?") || !strings.Contains(out, "idle") {
		t.Fatalf("missing status values in ls:\n%s", out)
	}

	code, out, stderr = e.termctl("ls", "--json")
	if code != 0 || stderr != "" {
		t.Fatalf("ls --json: code=%d stderr=%q", code, stderr)
	}
	var rows []paneJSON
	if err := json.Unmarshal([]byte(out), &rows); err != nil {
		t.Fatal(err, out)
	}
	if rows[0].Status != "blocked: Run x?" || rows[1].Status != "" || rows[3].Status != "idle" {
		t.Fatalf("unexpected statuses: %+v", rows)
	}

	// Non-StatusReader backend leaves status empty.
	e2 := layoutEnv(t)
	e2.b.Statuses = map[string]term.ProgramStatus{"fake:1": {State: "working"}}
	e2.app.OpenBackend = func(*Options, string) (term.Backend, error) { return termtest.Basic{Backend: e2.b}, nil }
	code, out, _ = e2.termctl("ls", "--json")
	if code != 0 {
		t.Fatal(code)
	}
	rows = nil
	if err := json.Unmarshal([]byte(out), &rows); err != nil {
		t.Fatal(err)
	}
	for _, r := range rows {
		if r.Status != "" {
			t.Fatalf("non-StatusReader should leave status empty, got %+v", r)
		}
	}
}

func TestTermctlStatusCommand(t *testing.T) {
	e := layoutEnv(t)
	e.b.Statuses = map[string]term.ProgramStatus{
		"fake:1": {State: "blocked", Kind: "permission", Msg: "Run x?"},
	}

	// All panes table.
	code, out, stderr := e.termctl("status")
	if code != 0 || stderr != "" {
		t.Fatalf("status: code=%d stderr=%q", code, stderr)
	}
	if !strings.Contains(out, "STATE") || !strings.Contains(out, "blocked") || !strings.Contains(out, "permission") || !strings.Contains(out, "Run x?") {
		t.Fatalf("unexpected status table:\n%s", out)
	}
	if !strings.Contains(out, "fake:2") || !strings.Contains(out, "-") {
		t.Fatalf("expected '-' for supported-but-empty pane:\n%s", out)
	}

	// All panes JSON array.
	code, out, _ = e.termctl("status", "--json")
	if code != 0 {
		t.Fatal(code)
	}
	var rows []statusRow
	if err := json.Unmarshal([]byte(out), &rows); err != nil || len(rows) != 4 {
		t.Fatalf("status --json: %v %s", err, out)
	}
	if rows[0].State != "blocked" || rows[0].Kind != "permission" || rows[0].Msg != "Run x?" || !rows[0].Supported {
		t.Fatalf("unexpected row[0]: %+v", rows[0])
	}

	// Single target (including self) returns single JSON object.
	code, out, stderr = e.termctl("status", "me", "--json")
	if code != 0 || stderr != "" {
		t.Fatalf("status me --json: code=%d stderr=%q", code, stderr)
	}
	var one statusRow
	if err := json.Unmarshal([]byte(out), &one); err != nil || one.ID != "fake:9" || !one.Supported {
		t.Fatalf("status me: %v %+v %s", err, one, out)
	}

	// Unsupported backend (non-StatusReader).
	e2 := layoutEnv(t)
	e2.app.OpenBackend = func(*Options, string) (term.Backend, error) { return termtest.Basic{Backend: e2.b}, nil }
	code, out, _ = e2.termctl("status")
	if code != 0 || !strings.Contains(out, "(unsupported)") {
		t.Fatalf("unsupported table: code=%d out=%q", code, out)
	}
	code, out, _ = e2.termctl("status", "target", "--json")
	if code != 0 {
		t.Fatal(code)
	}
	one = statusRow{}
	if err := json.Unmarshal([]byte(out), &one); err != nil || one.Supported || one.State != "" {
		t.Fatalf("unsupported json: %v %+v", err, one)
	}

	// ProgramStatuses error propagates as exit 1.
	e3 := layoutEnv(t)
	e3.app.OpenBackend = func(*Options, string) (term.Backend, error) { return failingStatusBackend{e3.b}, nil }
	if code, _, stderr := e3.termctl("status"); code != 1 || !strings.Contains(stderr, "status unavailable") {
		t.Fatalf("expected exit 1, got %d %q", code, stderr)
	}

	// Usage errors.
	if code, _, _ := e.termctl("status", "target", "--all"); code != 2 {
		t.Fatalf("status target --all: got %d, want 2", code)
	}
	if code, _, _ := e.termctl("status", "target", "extra"); code != 2 {
		t.Fatalf("status extra arg: got %d, want 2", code)
	}
}

func TestHarnessLsBatchesStatusReader(t *testing.T) {
	e := newEnv(t)
	e.b.Statuses = map[string]term.ProgramStatus{
		"fake:1": {State: "working", Msg: "compiling"},
		"fake:9": {State: "idle"},
	}
	code, out, stderr := e.run("ls", "--json")
	if code != 0 || stderr != "" {
		t.Fatalf("ls --json: code=%d stderr=%q", code, stderr)
	}
	if e.b.StatusCalls != 1 {
		t.Fatalf("StatusCalls = %d, want 1", e.b.StatusCalls)
	}
	var rows []row
	if err := json.Unmarshal([]byte(out), &rows); err != nil {
		t.Fatal(err)
	}
	if rows[0].Status != "working: compiling" || rows[3].Status != "idle" {
		t.Fatalf("unexpected statuses: %+v", rows)
	}
}

func TestHarnessStatusCommand(t *testing.T) {
	e := newEnv(t)
	e.b.Statuses = map[string]term.ProgramStatus{
		"fake:1": {State: "blocked", Kind: "permission", Msg: "Run x?"},
	}
	// fake:9 is claude; give it a claude idle prompt on screen and no OSC 7501 status -> screen fallback.
	e.b.State["fake:9"].Log = []string{"❯ ", "? for shortcuts"}

	code, out, stderr := e.run("status", "--json")
	if code != 0 || stderr != "" {
		t.Fatalf("status --json: code=%d stderr=%q", code, stderr)
	}
	var rows []harnessStatusRow
	if err := json.Unmarshal([]byte(out), &rows); err != nil || len(rows) != 4 {
		t.Fatalf("status --json: %v %s", err, out)
	}
	if rows[0].State != "blocked" || rows[0].Kind != "permission" || rows[0].Msg != "Run x?" || rows[0].Source != "terminal" {
		t.Fatalf("row[0] terminal: %+v", rows[0])
	}
	if rows[1].State != "" || rows[1].Source != "none" {
		t.Fatalf("row[1] none: %+v", rows[1])
	}
	if rows[3].State != "idle" || rows[3].Source != "screen" {
		t.Fatalf("row[3] screen: %+v", rows[3])
	}

	// Single target returns single JSON object and table renders '?' when unknown.
	code, out, _ = e.run("status", "target", "--json")
	if code != 0 {
		t.Fatal(code)
	}
	var one harnessStatusRow
	if err := json.Unmarshal([]byte(out), &one); err != nil || one.PaneID != "fake:1" || one.Source != "terminal" {
		t.Fatalf("single target json: %v %+v", err, one)
	}
	code, out, _ = e.run("status")
	if code != 0 || !strings.Contains(out, "SOURCE") || !strings.Contains(out, "terminal") || !strings.Contains(out, "screen") || !strings.Contains(out, "?") {
		t.Fatalf("status table:\n%s", out)
	}

	// Error and usage exits.
	e2 := newEnv(t)
	e2.app.OpenBackend = func(*Options, string) (term.Backend, error) { return failingStatusBackend{e2.b}, nil }
	if code, _, _ := e2.run("status"); code != 1 {
		t.Fatalf("expected exit 1, got %d", code)
	}
	if code, _, _ := e.run("status", "target", "--all"); code != 2 {
		t.Fatalf("expected exit 2, got %d", code)
	}
}

func TestArrangeTakeRecognizesBlockedWithMsg(t *testing.T) {
	e := layoutEnv(t)
	e.b.Focused = "1"
	e.b.Natives["fake:2"] = "blocked: Run x?"
	code, out, stderr := e.run("arrange", "--take")
	if code != 0 || stderr != "" {
		t.Fatalf("arrange --take: code=%d stderr=%q", code, stderr)
	}
	if !strings.Contains(out, "took fake:2") || !strings.Contains(out, "(waits on you)") {
		t.Fatalf("expected fake:2 to wait on user, got %q", out)
	}

	e.b.Focused = "1"
	e.b.Natives["fake:2"] = "done: finished"
	code, out, stderr = e.run("arrange", "--take")
	if code != 0 || stderr != "" || !strings.Contains(out, "took fake:2") || !strings.Contains(out, "(waits on you)") {
		t.Fatalf("done with msg: code=%d out=%q stderr=%q", code, out, stderr)
	}
}
