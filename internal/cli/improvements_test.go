package cli

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/samhvw8/termctl/internal/harness"
	"github.com/samhvw8/termctl/internal/term"
	"github.com/samhvw8/termctl/internal/termtest"
)

func TestPositionalTaskProgressAndDone(t *testing.T) {
	e := newEnv(t)
	me := e.app.OpenSender
	id := e.newTask(t, "ergo", "/w")
	e.as(t, id)

	code, out, stderr := e.run("task", "progress", id, "halfway", "done", "--notify")
	if code != 0 || !strings.Contains(out, "progress noted") {
		t.Fatalf("positional progress: code=%d out=%q err=%q", code, out, stderr)
	}
	// Passing both positional text and --summary is rejected.
	if code, _, _ := e.run("task", "progress", id, "--summary", "a", "b"); code != 2 {
		t.Fatalf("expected exit 2 when both --summary and positional given, got %d", code)
	}
	// Verify progress text landed.
	e.app.OpenSender = me
	if code, out, _ := e.run("task", "show", id); code != 0 || !strings.Contains(out, "halfway done") {
		t.Fatalf("expected progress 'halfway done' in show: %s", out)
	}

	e.as(t, id)
	code, out, stderr = e.run("task", "done", id, "all", "tests", "green")
	if code != 0 || !strings.Contains(out, "ready") {
		t.Fatalf("positional done: code=%d out=%q err=%q", code, out, stderr)
	}
	e.app.OpenSender = me
	if code, out, _ := e.run("task", "show", id); code != 0 || !strings.Contains(out, "all tests green") {
		t.Fatalf("expected summary 'all tests green' in show: %s", out)
	}

	// Omitting --status with --summary prints usage hint and exits 2.
	id2 := e.newTask(t, "ergo2", "/w")
	e.as(t, id2)
	code, _, stderr = e.run("task", "done", id2, "--summary", "no status")
	if code != 2 || !strings.Contains(stderr, "--status ok|failed|blocked") {
		t.Fatalf("expected exit 2 usage hint for missing --status, got code=%d stderr=%q", code, stderr)
	}
}

func TestUnknownCommandSuggestions(t *testing.T) {
	e := newEnv(t)
	cases := []struct {
		args []string
		want string
	}{
		{[]string{"list"}, "unknown command 'list'; did you mean 'ls'?"},
		{[]string{"version"}, "unknown command 'version'; did you mean '--version'?"},
		{[]string{"screen"}, "unknown command 'screen'; did you mean 'read'?"},
		{[]string{"task", "status"}, "unknown task command 'status'; did you mean 'task show <id>' or 'task ls'?"},
		{[]string{"scope", "attach"}, "did you mean 'harness-ops attach <pane>'?"},
		{[]string{"scope", "detach"}, "did you mean 'harness-ops detach <scope>'?"},
	}
	for _, tc := range cases {
		code, _, stderr := e.run(tc.args...)
		if code != 2 || !strings.Contains(stderr, tc.want) {
			t.Errorf("%v: code=%d stderr=%q, want %q", tc.args, code, stderr, tc.want)
		}
	}
	if code, out, stderr := e.run("--version"); code != 0 || strings.TrimSpace(out) != Version {
		t.Errorf("--version: code=%d out=%q stderr=%q, want %q", code, out, stderr, Version)
	}
}

func TestTaskWaitWarnsOnCoordinatorAndLead(t *testing.T) {
	e := newEnv(t)
	id := e.newTask(t, "child", "/w")
	// Finish child immediately so task wait returns without blocking.
	me := e.app.OpenSender
	e.as(t, id)
	if code, _, stderr := e.run("task", "done", id, "done"); code != 0 {
		t.Fatalf("done failed: %s", stderr)
	}
	e.app.OpenSender = me
	// Register caller pane as coordinator.
	if err := harness.NewRegistry("").Update(func(d *harness.Data) error {
		d.Coordinators[e.b.Me.ID] = &harness.Coordinator{Pane: e.b.Me.ID, Name: "root"}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	code, _, stderr := e.run("task", "wait", id, "--timeout", "1")
	if code != 0 || !strings.Contains(stderr, "task wait blocks incoming messages") {
		t.Fatalf("expected coordinator warning on task wait: code=%d stderr=%q", code, stderr)
	}
	// --force silences the warning.
	id2 := e.newTask(t, "child2", "/w")
	e.as(t, id2)
	if code, _, stderr := e.run("task", "done", id2, "done2"); code != 0 {
		t.Fatalf("done2 failed: %s", stderr)
	}
	e.app.OpenSender = me
	code, _, stderr = e.run("task", "wait", id2, "--timeout", "1", "--force")
	if code != 0 || strings.Contains(stderr, "task wait blocks incoming messages") {
		t.Fatalf("expected --force to silence warning: code=%d stderr=%q", code, stderr)
	}
}

func TestStateGCAndScopeActiveWorkers(t *testing.T) {
	e := newEnv(t)
	deadPane := "fake:999"
	now := e.app.Clock.Now()
	if err := harness.NewRegistry("").Update(func(d *harness.Data) error {
		// Stale lease (>60s old, dead pane) with open job -> should be pruned.
		d.Leases["lstale"] = &harness.Lease{
			ID: "lstale", Owner: e.b.Me.ID, Pane: deadPane, Job: "tstale",
			State: "active", Started: now - 120,
		}
		d.Jobs["tstale"] = &harness.Job{
			ID: "tstale", Lease: "lstale", Title: "stale", Status: "running", Started: now - 120,
		}
		// Fresh lease (<60s old, dead pane) -> must NOT be pruned.
		d.Leases["lfresh"] = &harness.Lease{
			ID: "lfresh", Owner: e.b.Me.ID, Pane: "fake:998", Job: "tfresh",
			State: "active", Started: now - 10,
		}
		d.Jobs["tfresh"] = &harness.Job{
			ID: "tfresh", Lease: "lfresh", Title: "fresh", Status: "running", Started: now - 10,
		}
		// Live pane lease (area lead) -> must NOT be pruned.
		leadPane := e.b.Panes[1].ID
		d.Leases["lalive"] = &harness.Lease{
			ID: "lalive", Owner: e.b.Me.ID, Pane: leadPane, Scope: "salive",
			State: "active", SubDepth: 1, Started: now - 300,
		}
		d.Scopes["salive"] = &harness.Scope{
			ID: "salive", Name: "lead-scope", Project: "/w", Lease: "lalive", Created: now - 300,
		}
		// One active child worker owned by live lead-scope.
		d.Leases["lchild"] = &harness.Lease{
			ID: "lchild", Owner: leadPane, Pane: e.b.Panes[2].ID, Job: "tchild",
			State: "active", Started: now - 300,
		}
		d.Jobs["tchild"] = &harness.Job{
			ID: "tchild", Lease: "lchild", Title: "worker", Status: "running", Started: now - 300,
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	// Verify scope ActiveWorkers appears in scope ls --json and scope show.
	code, out, stderr := e.run("scope", "ls", "--all", "--json")
	if code != 0 {
		t.Fatalf("scope ls --json: %d %s", code, stderr)
	}
	var scopes []harness.ScopeView
	if err := json.Unmarshal([]byte(out), &scopes); err != nil {
		t.Fatalf("unmarshal scopes: %v", err)
	}
	if len(scopes) != 1 || scopes[0].ActiveWorkers != 1 {
		t.Fatalf("expected ActiveWorkers=1 on lead-scope, got: %+v", scopes)
	}
	if code, out, _ := e.run("scope", "ls", "--all"); code != 0 || !strings.Contains(out, "[1w]") {
		t.Fatalf("expected [1w] in scope ls output: %q", out)
	}
	if code, out, _ := e.run("scope", "show", "salive"); code != 0 || !strings.Contains(out, "workers:") {
		t.Fatalf("expected workers line in scope show: %q", out)
	}

	// Enable Factory for state gc (ControlPlane.RunGC discovers backends via Factory).
	e.app.Factory = func(string, map[string]string) (term.Backend, error) { return e.b, nil }

	// Dry run leaves state untouched.
	code, out, stderr = e.run("state", "gc", "--dry-run", "--json")
	if code != 0 {
		t.Fatalf("state gc --dry-run: %d %s", code, stderr)
	}
	var dry harness.GCResult
	if err := json.Unmarshal([]byte(out), &dry); err != nil {
		t.Fatal(err)
	}
	if !dry.DryRun || dry.PrunedLeases != 1 || dry.PrunedJobs != 1 {
		t.Fatalf("unexpected dry run result: %+v", dry)
	}
	d, _ := harness.NewRegistry("").Read()
	if d.Leases["lstale"].State != "active" || d.Jobs["tstale"].Status != "running" {
		t.Fatalf("dry-run mutated state: lease=%s job=%s", d.Leases["lstale"].State, d.Jobs["tstale"].Status)
	}

	// Real gc marks only lstale/tstale as lost.
	code, out, stderr = e.run("state", "gc", "--json")
	if code != 0 {
		t.Fatalf("state gc: %d %s", code, stderr)
	}
	var real harness.GCResult
	if err := json.Unmarshal([]byte(out), &real); err != nil {
		t.Fatal(err)
	}
	if real.DryRun || real.PrunedLeases != 1 || real.PrunedJobs != 1 {
		t.Fatalf("unexpected real gc result: %+v", real)
	}
	d, _ = harness.NewRegistry("").Read()
	if d.Leases["lstale"].State != "lost" || d.Jobs["tstale"].Status != "lost" {
		t.Fatalf("stale not marked lost: lease=%s job=%s", d.Leases["lstale"].State, d.Jobs["tstale"].Status)
	}
	if d.Leases["lfresh"].State != "active" || d.Leases["lalive"].State != "active" {
		t.Fatalf("fresh or live lease wrongly pruned: fresh=%s alive=%s", d.Leases["lfresh"].State, d.Leases["lalive"].State)
	}
}

func TestSendBusyLeadHintAndTelemetry(t *testing.T) {
	e := newEnv(t)
	t.Setenv("TERMCTL_TELEMETRY", "")
	leadPane := e.b.Panes[1]
	leadPane.Process = "omp"
	e.b.State[leadPane.ID].Input = "unsent draft"
	if err := harness.NewRegistry("").Update(func(d *harness.Data) error {
		d.Leases["llead"] = &harness.Lease{
			ID: "llead", Owner: e.b.Me.ID, Pane: leadPane.ID, Scope: "slead",
			State: "active", SubDepth: 1, Started: e.app.Clock.Now() - 60,
		}
		d.Scopes["slead"] = &harness.Scope{
			ID: "slead", Name: "mob", Project: "/w", Lease: "llead", Created: e.app.Clock.Now() - 60,
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	// OpenBackend must find leadPane.
	code, _, stderr := e.run("send", leadPane.ID, "status check")
	if code != term.CodeDraft || !strings.Contains(stderr, "busy with 0 active harness-ops workers") {
		t.Fatalf("expected draft + busy-lead hint: code=%d stderr=%q", code, stderr)
	}
	code, out, stderr := e.run("telemetry", "--json")
	if code != 0 {
		t.Fatalf("telemetry failed: %d %s", code, stderr)
	}
	var sum harness.TelemetrySummary
	if err := json.Unmarshal([]byte(out), &sum); err != nil {
		t.Fatal(err)
	}
	if sum.LeadBusyNoWorkers != 1 || sum.ByHarness["omp"] != 1 {
		t.Fatalf("expected LeadBusyNoWorkers=1 and ByHarness[omp]=1, got %+v", sum)
	}
	code, txt, _ := e.run("telemetry")
	if code != 0 || !strings.Contains(txt, "LeadBusyNoWorkers: 1") || !strings.Contains(txt, "Harnesses: omp=1") {
		t.Fatalf("telemetry text missing new lines: %q", txt)
	}
}

func TestArchiveCLIAndRetentionConfig(t *testing.T) {
	e := newEnv(t)
	e.app.Clock = &termtest.Clock{T: 1_700_000_000}
	now := e.app.Clock.Now()
	leadPane := e.b.Panes[1]
	if err := harness.NewRegistry("").Update(func(d *harness.Data) error {
		d.Leases["ldone"] = &harness.Lease{
			ID: "ldone", Owner: e.b.Me.ID, Pane: leadPane.ID, Job: "tdone",
			State: "active", Started: now - 3600,
		}
		d.Jobs["tdone"] = &harness.Job{
			ID: "tdone", Lease: "ldone", Title: "done work", Status: "done", Started: now - 3600,
		}
		d.Leases["llost"] = &harness.Lease{
			ID: "llost", Owner: e.b.Me.ID, Pane: "fake:gone", Job: "tlost",
			State: "ended", Started: now - 3600, Ended: now - 3600,
		}
		d.Jobs["tlost"] = &harness.Job{
			ID: "tlost", Lease: "llost", Title: "lost work", Status: "lost", Started: now - 3600, Ended: now - 3600,
		}
		d.Leases["lsc"] = &harness.Lease{
			ID: "lsc", Owner: "fake:other-owner", Pane: leadPane.ID, Scope: "sforce",
			State: "active", SubDepth: 1, Started: now - 3600,
		}
		d.Scopes["sforce"] = &harness.Scope{
			ID: "sforce", Name: "other-lead", Project: "/other", Lease: "lsc", Created: now - 3600,
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	// Config keys validate and persist.
	if code, _, stderr := e.run("config", "set", "gc-archive-after", "14d"); code != 0 {
		t.Fatalf("set gc-archive-after: %d %s", code, stderr)
	}
	if code, out, _ := e.run("config", "get", "gc-archive-after"); code != 0 || strings.TrimSpace(out) != "14d" {
		t.Fatalf("get gc-archive-after: %d %q", code, out)
	}
	if code, _, _ := e.run("config", "set", "gc-purge-after", "off"); code != 0 {
		t.Fatalf("set gc-purge-after off: %d", code)
	}
	if code, _, _ := e.run("config", "set", "gc-archive-after", "-5d"); code != 2 {
		t.Fatalf("expected usage error on negative retention duration, got %d", code)
	}

	// task archive <id> works without closing the live pane.
	code, out, stderr := e.run("task", "archive", "tdone")
	if code != 0 || !strings.Contains(out, "archived task tdone") {
		t.Fatalf("task archive tdone: %d out=%q err=%q", code, out, stderr)
	}
	if e.b.Has("close", leadPane.ID) {
		t.Fatalf("task archive must not close live pane")
	}

	// state gc --archive-settled archives remaining terminal task (tlost) and prints summary.
	code, out, stderr = e.run("state", "gc", "--archive-settled", "--archive-after", "7d", "--purge-after", "30d", "--json")
	if code != 0 {
		t.Fatalf("state gc --archive-settled: %d %s", code, stderr)
	}
	var res harness.GCResult
	if err := json.Unmarshal([]byte(out), &res); err != nil {
		t.Fatal(err)
	}
	if res.ArchivedJobs != 1 {
		t.Fatalf("expected 1 archived job (tlost), got %+v", res)
	}

	// detach --force drops an active scope owned by someone else without closing the pane.
	code, _, _ = e.run("detach", "other-lead")
	if code == 0 {
		t.Fatalf("expected non-force detach of foreign scope to fail")
	}
	code, out, stderr = e.run("detach", "other-lead", "--force")
	if code != 0 || !strings.Contains(out, "detached other-lead") {
		t.Fatalf("detach --force: %d out=%q err=%q", code, out, stderr)
	}
	d, _ := harness.NewRegistry("").Read()
	if !d.Scopes["sforce"].Dropped || d.Scopes["sforce"].DroppedAt == 0 {
		t.Fatalf("expected sforce dropped with DroppedAt set, got %+v", d.Scopes["sforce"])
	}

	// Headless / Sender == nil: scope archive, task archive --settled, and detach --force must succeed.
	if err := harness.NewRegistry("").Update(func(d *harness.Data) error {
		d.Leases["lhead"] = &harness.Lease{
			ID: "lhead", Owner: "fake:gone", Pane: leadPane.ID, Scope: "shead",
			State: "active", SubDepth: 1, Started: now - 3600,
		}
		d.Scopes["shead"] = &harness.Scope{
			ID: "shead", Name: "head-lead", Project: "/other", Lease: "lhead", Created: now - 3600,
		}
		d.Leases["lhead2"] = &harness.Lease{
			ID: "lhead2", Owner: "fake:gone", Pane: leadPane.ID, Scope: "shead2",
			State: "active", SubDepth: 1, Started: now - 3600,
		}
		d.Scopes["shead2"] = &harness.Scope{
			ID: "shead2", Name: "head-lead2", Project: "/other", Lease: "lhead2", Created: now - 3600,
		}
		d.Leases["lset"] = &harness.Lease{
			ID: "lset", Owner: "fake:gone", Pane: leadPane.ID, Job: "tset",
			State: "ended", Started: now - 100, Ended: now - 100,
		}
		d.Jobs["tset"] = &harness.Job{
			ID: "tset", Lease: "lset", Title: "settled no backend", Status: "done", Started: now - 100, Ended: now - 100,
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	e.app.OpenSender = func(*Options, term.Backend) (*term.Pane, error) { return nil, term.TargetErr("no sender pane") }
	code, out, stderr = e.run("scope", "archive", "head-lead")
	if code != 0 || !strings.Contains(out, "archived scope head-lead") {
		t.Fatalf("scope archive: %d out=%q err=%q", code, out, stderr)
	}
	code, out, stderr = e.run("detach", "head-lead2", "--force")
	if code != 0 || !strings.Contains(out, "detached head-lead2") {
		t.Fatalf("headless detach --force: %d out=%q err=%q", code, out, stderr)
	}
	e.app.Factory = func(string, map[string]string) (term.Backend, error) {
		return nil, term.BackendErr("no backend available")
	}
	code, out, stderr = e.run("task", "archive", "--settled")
	if code != 0 || !strings.Contains(out, "archived 1 settled task(s)") {
		t.Fatalf("headless task archive --settled: %d out=%q err=%q", code, out, stderr)
	}
}
