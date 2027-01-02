package harness

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/samhvw8/termctl/internal/term"
	"github.com/samhvw8/termctl/internal/termtest"
)

func TestParseRetentionDuration(t *testing.T) {
	t.Parallel()
	cases := []struct {
		in   string
		want time.Duration
	}{
		{"0", 0},
		{"0s", 0},
		{"off", 0},
		{"OFF", 0},
		{"none", 0},
		{"never", 0},
		{"24h", 24 * time.Hour},
		{"30m", 30 * time.Minute},
		{"7d", 7 * 24 * time.Hour},
		{"2w", 14 * 24 * time.Hour},
		{"1mo", 30 * 24 * time.Hour},
		{"1.5d", 36 * time.Hour},
	}
	for _, tc := range cases {
		got, err := ParseRetentionDuration(tc.in)
		if err != nil {
			t.Fatalf("ParseRetentionDuration(%q) unexpected error: %v", tc.in, err)
		}
		if got != tc.want {
			t.Fatalf("ParseRetentionDuration(%q) = %v, want %v", tc.in, got, tc.want)
		}
	}
	for _, bad := range []string{"", "-1d", "-5s", "abc", "xd", "xw", "xmo"} {
		if _, err := ParseRetentionDuration(bad); err == nil {
			t.Fatalf("ParseRetentionDuration(%q) expected error, got nil", bad)
		}
	}
}

func TestGCThreeStageRetentionAndIntegrity(t *testing.T) {
	root := t.TempDir()
	reg := NewRegistry(root)
	clk := &termtest.Clock{T: 1_700_000_000}
	now := clk.Now()
	day := float64(24 * time.Hour / time.Second)

	liveLead := &term.Pane{ID: "fake:1", Title: "lead", Folder: "/repo", Process: "claude", IsSelf: true}
	liveWorker := &term.Pane{ID: "fake:2", Title: "worker", Folder: "/repo", Process: "agy"}
	b := termtest.New([]*term.Pane{liveLead, liveWorker}, liveLead)

	if err := reg.Update(func(d *Data) error {
		// Stage 1: stale dead lease + open job (>60s) and stale dead coordinator (>60s).
		d.Leases["ldead"] = &Lease{
			ID: "ldead", Owner: liveLead.ID, Pane: "fake:dead1", Job: "tdead",
			State: "active", Started: now - 120,
		}
		d.Jobs["tdead"] = &Job{
			ID: "tdead", Lease: "ldead", Title: "dead job", Status: "running", Started: now - 120,
		}
		d.Coordinators = map[string]*Coordinator{
			"fake:deadcoord": {Pane: "fake:deadcoord", Started: now - 120},
			liveLead.ID:      {Pane: liveLead.ID, Started: now - 120},
		}
		// Fresh dead lease (<60s): must NOT be touched.
		d.Leases["lfresh"] = &Lease{
			ID: "lfresh", Owner: liveLead.ID, Pane: "fake:fresh", Job: "tfresh",
			State: "active", Started: now - 10,
		}
		d.Jobs["tfresh"] = &Job{
			ID: "tfresh", Lease: "lfresh", Title: "fresh job", Status: "running", Started: now - 10,
		}

		// Stage 2: done job aged 10d (>7d, <30d) -> auto-archived, NOT purged.
		d.Leases["larch"] = &Lease{
			ID: "larch", Owner: liveLead.ID, Pane: liveWorker.ID, Job: "tarch",
			State: "active", Started: now - 10*day, Ended: now - 10*day,
		}
		d.Jobs["tarch"] = &Job{
			ID: "tarch", Lease: "larch", Title: "archive me", Status: "done",
			Started: now - 10*day, Ended: now - 10*day,
		}
		// Recent done job aged 2d (<7d) -> kept open.
		d.Leases["lrecent"] = &Lease{
			ID: "lrecent", Owner: liveLead.ID, Pane: liveWorker.ID, Job: "trecent",
			State: "ended", Started: now - 2*day, Ended: now - 2*day,
		}
		d.Jobs["trecent"] = &Job{
			ID: "trecent", Lease: "lrecent", Title: "recent done", Status: "done",
			Started: now - 2*day, Ended: now - 2*day,
		}
		// Inactive unbound scope aged 10d -> auto-archived (dropped), NOT purged yet.
		d.Scopes["sarch"] = &Scope{
			ID: "sarch", Name: "stale-scope", Project: "/repo",
			Created: now - 10*day,
		}
		// Active live scope -> must stay active.
		d.Leases["lscope"] = &Lease{
			ID: "lscope", Owner: liveLead.ID, Pane: liveLead.ID, Scope: "salive",
			State: "active", Started: now - 40*day,
		}
		d.Scopes["salive"] = &Scope{
			ID: "salive", Name: "live-scope", Project: "/repo", Lease: "lscope",
			Created: now - 40*day,
		}

		// Stage 3: closed job aged 40d (>30d) -> purged along with unreferenced lease, CreatedPane, and orphaned old notice.
		d.Leases["lold"] = &Lease{
			ID: "lold", Owner: liveLead.ID, Pane: "fake:old", Job: "told",
			State: "ended", Started: now - 40*day, Ended: now - 40*day,
		}
		d.Jobs["told"] = &Job{
			ID: "told", Lease: "lold", Title: "old closed", Status: "done", Closed: true,
			Started: now - 40*day, Ended: now - 40*day,
		}
		d.Created["fake:old"] = &CreatedPane{
			ForLease: "lold", CreatedAt: now - 40*day,
		}
		d.Created[liveWorker.ID] = &CreatedPane{
			ForLease: "larch", CreatedAt: now - 10*day,
		}
		d.Notices = []*Notice{
			{ID: "nold", Lease: "lold", Owner: liveLead.ID, Kind: "result", Text: "stale", Created: now - 40*day},
			{ID: "nnew", Lease: "larch", Owner: liveLead.ID, Kind: "result", Text: "recent", Created: now - 2*day},
		}
		// Dropped scope aged 40d -> purged.
		d.Scopes["sold"] = &Scope{
			ID: "sold", Name: "old-dropped", Project: "/repo",
			Dropped: true, DroppedAt: now - 40*day, Created: now - 45*day,
		}

		// Referential integrity: old ended parent/root leases referenced by a surviving recent job MUST survive!
		d.Leases["lroot"] = &Lease{
			ID: "lroot", Owner: liveLead.ID, Pane: "fake:root",
			State: "ended", Started: now - 50*day, Ended: now - 50*day,
		}
		d.Leases["lparent"] = &Lease{
			ID: "lparent", Owner: liveLead.ID, Pane: "fake:parent", Parent: "lroot", Root: "lroot",
			State: "ended", Started: now - 45*day, Ended: now - 45*day,
		}
		d.Leases["lchild"] = &Lease{
			ID: "lchild", Owner: "fake:parent", Pane: liveWorker.ID, Job: "tchild",
			Parent: "lparent", Root: "lroot", State: "ended",
			Started: now - 1*day, Ended: now - 1*day,
		}
		d.Jobs["tchild"] = &Job{
			ID: "tchild", Lease: "lchild", Title: "surviving child", Status: "done",
			Started: now - 1*day, Ended: now - 1*day,
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	// Board & inbox records for Stage 3 purge.
	bs := NewBoardStore(root, clk)
	oldItem, err := bs.Post(BoardPostOpts{Title: "old done", Oracle: "true", Project: "/repo"})
	if err != nil {
		t.Fatal(err)
	}
	if err := bs.Update(func(d *BoardData, _ float64) error {
		it := d.Items[oldItem.ID]
		it.Status = "done"
		it.CreatedAt = now - 40*day
		it.UpdatedAt = now - 40*day
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	newDone, err := bs.Post(BoardPostOpts{Title: "new done", Oracle: "true", Project: "/repo"})
	if err != nil {
		t.Fatal(err)
	}
	if err := bs.Update(func(d *BoardData, _ float64) error {
		it := d.Items[newDone.ID]
		it.Status = "done"
		it.CreatedAt = now - 5*day
		it.UpdatedAt = now - 5*day
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	is := NewInboxStore(root, clk)
	oldAsk, err := is.Ask(AskOpts{Title: "old ask", Project: "/repo"})
	if err != nil {
		t.Fatal(err)
	}
	if err := is.Update(func(d *InboxData, _ float64) error {
		it := d.Items[oldAsk.ID]
		it.Status = "dismissed"
		it.CreatedAt = now - 40*day
		it.UpdatedAt = now - 40*day
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	pendingAsk, err := is.Ask(AskOpts{Title: "old pending", Project: "/repo"})
	if err != nil {
		t.Fatal(err)
	}
	if err := is.Update(func(d *InboxData, _ float64) error {
		it := d.Items[pendingAsk.ID]
		it.CreatedAt = now - 40*day
		it.UpdatedAt = now - 40*day
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	cp := NewControlPlane(root, "", clk)
	cp.Factory = func(string, map[string]string) (term.Backend, error) { return b, nil }

	// Dry-run must report exact counts without mutating disk.
	dry, err := cp.RunGC(GCOptions{
		DryRun:       true,
		ArchiveAfter: DefaultGCArchiveAfter,
		PurgeAfter:   DefaultGCPurgeAfter,
	})
	if err != nil {
		t.Fatal(err)
	}
	if dry.PrunedLeases != 1 || dry.PrunedJobs != 1 || dry.PrunedCoordinators != 1 {
		t.Fatalf("dry stage 1 mismatch: %+v", dry)
	}
	if dry.ArchivedJobs != 1 || dry.ArchivedScopes != 1 {
		t.Fatalf("dry stage 2 mismatch: %+v", dry)
	}
	if dry.PurgedJobs != 1 || dry.PurgedLeases != 1 || dry.PurgedScopes != 1 || dry.PurgedCreated != 1 || dry.PurgedNotices != 1 || dry.PurgedBoard != 1 || dry.PurgedInbox != 1 {
		t.Fatalf("dry stage 3 mismatch: %+v", dry)
	}
	dBefore, err := reg.Read()
	if err != nil {
		t.Fatal(err)
	}
	if dBefore.Jobs["told"] == nil || dBefore.Jobs["tarch"].Closed || dBefore.Leases["ldead"].State != "active" {
		t.Fatalf("dry-run mutated registry: %+v", dBefore)
	}

	// Real run.
	real, err := cp.RunGC(GCOptions{
		ArchiveAfter: DefaultGCArchiveAfter,
		PurgeAfter:   DefaultGCPurgeAfter,
	})
	if err != nil {
		t.Fatal(err)
	}
	if real.PrunedLeases != 1 || real.PrunedJobs != 1 || real.PrunedCoordinators != 1 ||
		real.ArchivedJobs != 1 || real.ArchivedScopes != 1 ||
		real.PurgedJobs != 1 || real.PurgedLeases != 1 || real.PurgedScopes != 1 ||
		real.PurgedCreated != 1 || real.PurgedNotices != 1 ||
		real.PurgedBoard != 1 || real.PurgedInbox != 1 {
		t.Fatalf("real GC counts mismatch: %+v", real)
	}

	dAfter, err := reg.Read()
	if err != nil {
		t.Fatalf("registry integrity check failed after purge: %v", err)
	}
	if dAfter.Leases["ldead"].State != "lost" || dAfter.Jobs["tdead"].Status != "lost" {
		t.Fatalf("expected ldead/tdead lost, got lease=%s job=%s", dAfter.Leases["ldead"].State, dAfter.Jobs["tdead"].Status)
	}
	if dAfter.Coordinators["fake:deadcoord"] != nil || dAfter.Coordinators[liveLead.ID] == nil {
		t.Fatalf("coordinators mismatch: %+v", dAfter.Coordinators)
	}
	if dAfter.Leases["lfresh"].State != "active" {
		t.Fatalf("fresh lease wrongly pruned: %s", dAfter.Leases["lfresh"].State)
	}
	if !dAfter.Jobs["tarch"].Closed || dAfter.Jobs["trecent"].Closed {
		t.Fatalf("archive stage mismatch: tarch=%v trecent=%v", dAfter.Jobs["tarch"].Closed, dAfter.Jobs["trecent"].Closed)
	}
	if !dAfter.Scopes["sarch"].Dropped || dAfter.Scopes["sarch"].DroppedAt == 0 || dAfter.Scopes["salive"].Dropped {
		t.Fatalf("scope archive mismatch: sarch=%+v salive=%+v", dAfter.Scopes["sarch"], dAfter.Scopes["salive"])
	}
	if dAfter.Jobs["told"] != nil || dAfter.Leases["lold"] != nil || dAfter.Scopes["sold"] != nil {
		t.Fatalf("purge stage left old records behind: told=%v lold=%v sold=%v", dAfter.Jobs["told"], dAfter.Leases["lold"], dAfter.Scopes["sold"])
	}
	if dAfter.Created["fake:old"] != nil || dAfter.Created[liveWorker.ID] == nil {
		t.Fatalf("CreatedPane retention mismatch: old=%v worker=%v", dAfter.Created["fake:old"], dAfter.Created[liveWorker.ID])
	}
	if len(dAfter.Notices) != 1 || dAfter.Notices[0].ID != "nnew" {
		t.Fatalf("Notice retention mismatch: %+v", dAfter.Notices)
	}
	if dAfter.Leases["lroot"] == nil || dAfter.Leases["lparent"] == nil || dAfter.Leases["lchild"] == nil {
		t.Fatalf("purge broke parent/root lease chain: root=%v parent=%v child=%v", dAfter.Leases["lroot"], dAfter.Leases["lparent"], dAfter.Leases["lchild"])
	}
	if b.Has("close", liveWorker.ID) || b.Has("close", liveLead.ID) {
		t.Fatalf("GC must never close live panes")
	}

	bd, _ := bs.Read()
	if bd.Items[oldItem.ID] != nil || bd.Items[newDone.ID] == nil {
		t.Fatalf("board purge mismatch: old=%v new=%v", bd.Items[oldItem.ID], bd.Items[newDone.ID])
	}
	id, _ := is.Read()
	if id.Items[oldAsk.ID] != nil || id.Items[pendingAsk.ID] == nil {
		t.Fatalf("inbox purge mismatch: old=%v pending=%v", id.Items[oldAsk.ID], id.Items[pendingAsk.ID])
	}
}

func TestArchiveHelpersNeverCloseLivePanes(t *testing.T) {
	root := filepath.Join(t.TempDir(), "state")
	reg := NewRegistry(root)
	clk := &termtest.Clock{T: 1_700_000_000}
	now := clk.Now()

	live := &term.Pane{ID: "fake:1", Title: "w1", Folder: "/repo", Process: "claude"}
	b := termtest.New([]*term.Pane{live}, nil)

	if err := reg.Update(func(d *Data) error {
		d.Leases["l1"] = &Lease{ID: "l1", Owner: "fake:lead", Pane: live.ID, Job: "t1", State: "active", Started: now - 50}
		d.Jobs["t1"] = &Job{ID: "t1", Lease: "l1", Title: "done task", Status: "done", Started: now - 50}
		d.Leases["l2"] = &Lease{ID: "l2", Owner: "fake:lead", Pane: live.ID, Job: "t2", State: "active", Started: now - 50}
		d.Jobs["t2"] = &Job{ID: "t2", Lease: "l2", Title: "lost task", Status: "lost", Started: now - 50}
		d.Leases["l3"] = &Lease{ID: "l3", Owner: "fake:lead", Pane: live.ID, Job: "t3", State: "active", Started: now - 50}
		d.Jobs["t3"] = &Job{ID: "t3", Lease: "l3", Title: "run task", Status: "running", Started: now - 50}
		d.Leases["ls"] = &Lease{ID: "ls", Owner: "fake:lead", Pane: live.ID, Scope: "s1", State: "active", Started: now - 50}
		d.Scopes["s1"] = &Scope{ID: "s1", Name: "my-lead", Project: "/repo", Lease: "ls", Created: now - 50}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	// Non-terminal task refused without force.
	if _, err := ArchiveTask(reg, clk, "t3", false); err == nil {
		t.Fatalf("expected error archiving running task without force")
	}

	// ArchiveAllSettledTasks archives t1 and t2, leaves t3 open.
	ids, err := ArchiveAllSettledTasks(reg, clk)
	if err != nil {
		t.Fatal(err)
	}
	if len(ids) != 2 || ids[0] != "t1" || ids[1] != "t2" {
		t.Fatalf("unexpected archived IDs: %v", ids)
	}

	// Force-archive running task t3.
	tv, err := ArchiveTask(reg, clk, "t3", true)
	if err != nil {
		t.Fatal(err)
	}
	if !tv.Closed || tv.Status != "failed" {
		t.Fatalf("expected t3 closed+failed, got %+v", tv)
	}

	// Archive active scope s1.
	sv, err := ArchiveScope(reg, clk, "my-lead")
	if err != nil {
		t.Fatal(err)
	}
	if sv.State != "dropped" {
		t.Fatalf("expected dropped scope, got %+v", sv)
	}
	d, _ := reg.Read()
	if !d.Scopes["s1"].Dropped || d.Scopes["s1"].DroppedAt == 0 || d.Scopes["s1"].Lease != "" {
		t.Fatalf("unexpected scope state after archive: %+v", d.Scopes["s1"])
	}
	if b.Has("close", live.ID) {
		t.Fatalf("archive helpers must never close live panes")
	}

	// Verify journal entries recorded for task.archive and scope.archive.
	entries, _, err := (&Journal{Root: root, Clock: clk}).Read(Filter{})
	if err != nil {
		t.Fatal(err)
	}
	var sawTaskArch, sawScopeArch bool
	for _, e := range entries {
		if e.Event == "task.archive" && e.Task == "t3" {
			sawTaskArch = true
		}
		if e.Event == "scope.archive" && e.ID == "s1" {
			sawScopeArch = true
		}
	}
	if !sawTaskArch || !sawScopeArch {
		t.Fatalf("expected task.archive and scope.archive in journal, got %+v", entries)
	}
}

func TestGCDryRunExactParityAndFindJobByID(t *testing.T) {
	root := t.TempDir()
	reg := NewRegistry(root)
	clk := &termtest.Clock{T: 1_700_000_000}
	now := clk.Now()
	day := float64(24 * time.Hour / time.Second)
	live := &term.Pane{ID: "fake:1", Title: "lead", Folder: "/repo", Process: "claude", IsSelf: true}
	b := termtest.New([]*term.Pane{live}, live)

	if err := reg.Update(func(d *Data) error {
		// Dead open job -> Stage 1 marks lost, Stage 2 (--archive-settled) archives it.
		d.Leases["l1"] = &Lease{ID: "l1", Owner: live.ID, Pane: "fake:dead1", Job: "tdead1", State: "active", Started: now - 120}
		d.Jobs["tdead1"] = &Job{ID: "tdead1", Lease: "l1", Title: "dead open", Status: "running", Started: now - 120}
		// Dead active scope lease -> Stage 1 marks lost and unbinds scope.
		d.Leases["lsdead"] = &Lease{ID: "lsdead", Owner: live.ID, Pane: "fake:dead2", Scope: "sdead", State: "active", Started: now - 10*day}
		d.Scopes["sdead"] = &Scope{ID: "sdead", Name: "dead-lead", Project: "/repo", Lease: "lsdead", Created: now - 40*day}
		// 40d-old unbound scope -> Stage 2 drops with preserved DroppedAt, Stage 3 purges.
		d.Scopes["sold_unbound"] = &Scope{ID: "sold_unbound", Name: "old-unbound", Project: "/repo", Created: now - 40*day}
		// Exited lease + closed/open prefix collision test jobs.
		d.Leases["lexit"] = &Lease{ID: "lexit", Owner: live.ID, Pane: live.ID, Job: "tabc111", State: "exited", Started: now - 10*day}
		d.Jobs["tabc111"] = &Job{ID: "tabc111", Lease: "lexit", Title: "exited open", Status: "done", Started: now - 10*day}
		d.Leases["lcls"] = &Lease{ID: "lcls", Owner: live.ID, Pane: live.ID, Job: "tabc222", State: "ended", Started: now - 2*day}
		d.Jobs["tabc222"] = &Job{ID: "tabc222", Lease: "lcls", Title: "closed dup", Status: "done", Closed: true, Started: now - 2*day}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	// Verify findJobByID rejects <3 char prefix and picks the sole open job on collision.
	d, err := reg.Read()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := findJobByID(d, "ta"); err == nil {
		t.Fatalf("expected <3 char prefix to be rejected")
	}
	if got, err := findJobByID(d, "tabc"); err != nil || got.ID != "tabc111" {
		t.Fatalf("expected open tabc111 to win prefix collision, got %+v err=%v", got, err)
	}

	cp := NewControlPlane(root, "", clk)
	cp.Factory = func(string, map[string]string) (term.Backend, error) { return b, nil }
	opts := GCOptions{ArchiveAfter: DefaultGCArchiveAfter, PurgeAfter: DefaultGCPurgeAfter, ArchiveSettled: true}

	dryOpts := opts
	dryOpts.DryRun = true
	dry, err := cp.RunGC(dryOpts)
	if err != nil {
		t.Fatal(err)
	}
	real, err := cp.RunGC(opts)
	if err != nil {
		t.Fatal(err)
	}
	dry.DryRun = false
	if !reflect.DeepEqual(dry, real) {
		t.Fatalf("dry-run vs real GC parity mismatch:\n  dry:  %+v\n  real: %+v", dry, real)
	}
	dAfter, err := reg.Read()
	if err != nil {
		t.Fatal(err)
	}
	if dAfter.Leases["lexit"].State != "ended" {
		t.Fatalf("expected exited lease to become ended, got %s", dAfter.Leases["lexit"].State)
	}
}

type fakeStopBackend struct {
	*termtest.Fake
	name       string
	avail      bool
	listErr    error
	stopped    bool
	stoppedRef map[string]string
	listCalls  int
	stopCalls  int
}

func (f *fakeStopBackend) Name() string {
	if f.name != "" {
		return f.name
	}
	return f.Fake.Name()
}

func (f *fakeStopBackend) Available() bool { return f.avail }

func (f *fakeStopBackend) ListPanes() ([]*term.Pane, error) {
	f.listCalls++
	if f.listErr != nil {
		return nil, f.listErr
	}
	return f.Fake.ListPanes()
}

func (f *fakeStopBackend) ConfirmedStopped() (bool, map[string]string) {
	f.stopCalls++
	if !f.stopped {
		return false, nil
	}
	return true, copyMap(f.stoppedRef)
}

func TestGCStoppedBackendSocketScopeAndZeroWrite(t *testing.T) {
	root := t.TempDir()
	reg := NewRegistry(root)
	clk := &termtest.Clock{T: 1_700_000_000}
	now := clk.Now()

	if err := reg.Update(func(d *Data) error {
		d.Coordinators = map[string]*Coordinator{
			"iterm2:dead-old": {Pane: "iterm2:dead-old", Started: now - 120},
			"iterm2:fresh":    {Pane: "iterm2:fresh", Started: now - 10},
			"hc:dead-sockA": {
				Pane: "hc:dead-sockA", Started: now - 120,
				Ref: map[string]string{"socket_path": "/tmp/a.sock"},
			},
			"hc:live-sockB": {
				Pane: "hc:live-sockB", Started: now - 120,
				Ref: map[string]string{"socket_path": "/tmp/b.sock"},
			},
		}
		d.Leads = map[string]*AutoLead{
			"iterm2:lead-old": {Pane: "iterm2:lead-old", Started: now - 120},
		}
		d.Leases["lold"] = &Lease{
			ID: "lold", Pane: "iterm2:worker-old", Job: "jold", State: "active", Started: now - 120,
		}
		d.Jobs["jold"] = &Job{
			ID: "jold", Lease: "lold", Title: "old", Status: "running", Started: now - 120,
		}
		d.Created = map[string]*CreatedPane{
			"iterm2:created-old": {CreatedAt: now - 120},
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	// 1. Confirmed-stopped iterm2 prunes stale coords, leads, leases, jobs, and created panes past grace period.
	itStop := &fakeStopBackend{
		Fake:       termtest.New(nil, nil),
		name:       "iterm2",
		avail:      false,
		stopped:    true,
		stoppedRef: map[string]string{},
	}
	cp := NewControlPlane(root, "", clk)
	cp.Factory = func(string, map[string]string) (term.Backend, error) { return itStop, nil }
	res, err := cp.RunGC(GCOptions{OnlyReferencedBackends: true})
	if err != nil {
		t.Fatal(err)
	}
	if res.PrunedCoordinators != 1 || res.PrunedLeads != 1 || res.PrunedLeases != 1 || res.PrunedJobs != 1 || res.PurgedCreated != 1 {
		t.Fatalf("unexpected iterm2 stopped GC result: %+v", res)
	}
	if res.Backend != "iterm2(stopped)" {
		t.Fatalf("backend label = %q, want iterm2(stopped)", res.Backend)
	}

	// 2. Subsequent clean pass skips writing registry.json (same modtime).
	regPath := filepath.Join(root, "registry.json")
	stBefore, err := os.Stat(regPath)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(15 * time.Millisecond)
	res2, err := cp.RunGC(GCOptions{OnlyReferencedBackends: true})
	if err != nil {
		t.Fatal(err)
	}
	if res2.Changed() {
		t.Fatalf("expected no changes on second GC pass, got %+v", res2)
	}
	stAfter, err := os.Stat(regPath)
	if err != nil {
		t.Fatal(err)
	}
	if !stAfter.ModTime().Equal(stBefore.ModTime()) {
		t.Fatalf("registry.json rewritten on no-op GC: before=%v after=%v", stBefore.ModTime(), stAfter.ModTime())
	}

	// 3. Socket-scoped stopped hc only prunes matching socket_path.
	hcStop := &fakeStopBackend{
		Fake:       termtest.New(nil, nil),
		name:       "hc",
		avail:      false,
		stopped:    true,
		stoppedRef: map[string]string{"socket_path": "/tmp/a.sock"},
	}
	cp.Factory = func(string, map[string]string) (term.Backend, error) { return hcStop, nil }
	resHC, err := cp.RunGC(GCOptions{OnlyReferencedBackends: true})
	if err != nil {
		t.Fatal(err)
	}
	if resHC.PrunedCoordinators != 1 || !reflect.DeepEqual(resHC.CoordinatorPanes, []string{"hc:dead-sockA"}) {
		t.Fatalf("expected only hc:dead-sockA pruned, got %+v", resHC)
	}

	// 4. Transient ListPanes failure with ConfirmedStopped()==false prunes nothing.
	hcTransient := &fakeStopBackend{
		Fake:    termtest.New(nil, nil),
		name:    "hc",
		avail:   true,
		listErr: errors.New("temporary timeout"),
		stopped: false,
	}
	cp.Factory = func(string, map[string]string) (term.Backend, error) { return hcTransient, nil }
	resTrans, err := cp.RunGC(GCOptions{OnlyReferencedBackends: true})
	if err != nil {
		t.Fatal(err)
	}
	if resTrans.Changed() {
		t.Fatalf("transient error must not prune anything, got %+v", resTrans)
	}

	// 5. Empty ServerRef() from a transient failure must never wildcard socketed records.
	hcEmptyRef := &fakeStopBackend{
		Fake:    termtest.New(nil, nil),
		name:    "hc",
		avail:   true,
		stopped: false,
	}
	hcEmptyRef.Fake.Ref = map[string]string{}
	cp.Factory = func(string, map[string]string) (term.Backend, error) { return hcEmptyRef, nil }
	resEmpty, err := cp.RunGC(GCOptions{OnlyReferencedBackends: true})
	if err != nil {
		t.Fatal(err)
	}
	if resEmpty.Changed() {
		t.Fatalf("empty ServerRef must not wildcard socketed records, got %+v", resEmpty)
	}

	// 6. OnlyReferencedBackends skips unreferenced backend completely.
	tmuxUnref := &fakeStopBackend{
		Fake:    termtest.New(nil, nil),
		name:    "tmux",
		avail:   true,
		stopped: false,
	}
	cp.Factory = func(string, map[string]string) (term.Backend, error) { return tmuxUnref, nil }
	resSkip, err := cp.RunGC(GCOptions{OnlyReferencedBackends: true})
	if err != nil {
		t.Fatal(err)
	}
	if tmuxUnref.listCalls != 0 || tmuxUnref.stopCalls != 0 {
		t.Fatalf("expected unreferenced tmux skipped, got listCalls=%d stopCalls=%d", tmuxUnref.listCalls, tmuxUnref.stopCalls)
	}
	if resSkip.Changed() {
		t.Fatalf("unexpected change: %+v", resSkip)
	}

	d, err := reg.Read()
	if err != nil {
		t.Fatal(err)
	}
	if d.Coordinators["iterm2:fresh"] == nil || d.Coordinators["hc:live-sockB"] == nil {
		t.Fatalf("expected fresh and other-socket coords preserved, got %+v", d.Coordinators)
	}
	if d.Coordinators["iterm2:dead-old"] != nil || d.Coordinators["hc:dead-sockA"] != nil {
		t.Fatalf("expected dead coords pruned, got %+v", d.Coordinators)
	}
}

type fakeLiveListerBackend struct {
	*termtest.Fake
	name    string
	liveErr error
}

func (f *fakeLiveListerBackend) Name() string                      { return f.name }
func (f *fakeLiveListerBackend) Available() bool                   { return true }
func (f *fakeLiveListerBackend) ListPanes() ([]*term.Pane, error)  { return nil, nil }
func (f *fakeLiveListerBackend) ListLive() ([]*term.Pane, error)   { return nil, f.liveErr }

func TestGCUsesListLiveNotListPanes(t *testing.T) {
	root := t.TempDir()
	reg := NewRegistry(root)
	clk := &termtest.Clock{T: 1_700_000_000}
	now := clk.Now()

	if err := reg.Update(func(d *Data) error {
		d.Coordinators = map[string]*Coordinator{
			"hc:t1": {Pane: "hc:t1", Started: now - 120},
		}
		d.Leases["l1"] = &Lease{
			ID: "l1", Pane: "hc:t1", Job: "j1", State: "active", Started: now - 120,
		}
		d.Jobs["j1"] = &Job{
			ID: "j1", Lease: "l1", Title: "active", Status: "running", Started: now - 120,
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	regPath := filepath.Join(root, "registry.json")
	stBefore, err := os.Stat(regPath)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(15 * time.Millisecond)

	b := &fakeLiveListerBackend{
		Fake:    termtest.New(nil, nil),
		name:    "hc",
		liveErr: errors.New("core restarting"),
	}
	cp := NewControlPlane(root, "", clk)
	cp.Factory = func(string, map[string]string) (term.Backend, error) { return b, nil }
	res, err := cp.RunGC(GCOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if res.Changed() {
		t.Fatalf("ControlPlane.RunGC must use ListLive and prune nothing on restart, got %+v", res)
	}
	stAfter, err := os.Stat(regPath)
	if err != nil {
		t.Fatal(err)
	}
	if !stAfter.ModTime().Equal(stBefore.ModTime()) {
		t.Fatalf("registry.json rewritten on unreachable ListLive: before=%v after=%v", stBefore.ModTime(), stAfter.ModTime())
	}

	tasks := &Tasks{Backend: b, Reg: reg, Clock: clk}
	if _, err := tasks.GCWithOpts(GCOptions{}); err == nil || err.Error() != "core restarting" {
		t.Fatalf("Tasks.GCWithOpts err = %v, want core restarting", err)
	}
	d, err := reg.Read()
	if err != nil {
		t.Fatal(err)
	}
	if d.Coordinators["hc:t1"] == nil || d.Leases["l1"].State != "active" || d.Jobs["j1"].Status != "running" {
		t.Fatalf("expected all hc records intact, got coords=%+v lease=%+v job=%+v", d.Coordinators, d.Leases["l1"], d.Jobs["j1"])
	}
}

type fakeUnreachableBackend struct {
	*termtest.Fake
	name    string
	avail   bool
	down    bool
	downRef map[string]string
}

func (f *fakeUnreachableBackend) Name() string    { return f.name }
func (f *fakeUnreachableBackend) Available() bool { return f.avail }
func (f *fakeUnreachableBackend) SocketDown() (bool, map[string]string) {
	if !f.down {
		return false, nil
	}
	return true, copyMap(f.downRef)
}

func TestGCProlongedUnreachableSocketWindowAndRecovery(t *testing.T) {
	root := t.TempDir()
	reg := NewRegistry(root)
	clk := &termtest.Clock{T: 1_700_000_000}
	now := clk.Now()

	sockA := map[string]string{"socket_path": "/tmp/a.sock"}
	sockB := map[string]string{"socket_path": "/tmp/b.sock"}
	if err := reg.Update(func(d *Data) error {
		d.Coordinators = map[string]*Coordinator{
			"hc:a":     {Pane: "hc:a", Ref: sockA, Started: now - 120},
			"hc:fresh": {Pane: "hc:fresh", Ref: sockA, Started: now - 10},
			"hc:b":     {Pane: "hc:b", Ref: sockB, Started: now - 120},
		}
		d.Leads = map[string]*AutoLead{
			"hc:la": {Pane: "hc:la", Ref: sockA, Started: now - 120},
		}
		d.Leases["la"] = &Lease{
			ID: "la", Pane: "hc:wa", Ref: sockA, Job: "ja", State: "active", Started: now - 120,
		}
		d.Jobs["ja"] = &Job{
			ID: "ja", Lease: "la", Title: "job a", Status: "running", Started: now - 120,
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	b := &fakeUnreachableBackend{
		Fake:    termtest.New(nil, nil),
		name:    "hc",
		avail:   false,
		down:    true,
		downRef: sockA,
	}
	cp := NewControlPlane(root, "", clk)
	cp.Factory = func(string, map[string]string) (term.Backend, error) { return b, nil }

	// Tick 1 (t=0): stamps Unreachable on matching socket_path records, prunes 0.
	res1, err := cp.RunGC(GCOptions{OnlyReferencedBackends: true})
	if err != nil {
		t.Fatal(err)
	}
	if res1.Changed() || res1.Backend != "hc(unreachable)" {
		t.Fatalf("tick 1 unexpected result: %+v", res1)
	}
	d, err := reg.Read()
	if err != nil {
		t.Fatal(err)
	}
	if d.Coordinators["hc:a"].Unreachable != now || d.Leads["hc:la"].Unreachable != now || d.Leases["la"].Unreachable != now {
		t.Fatalf("expected Unreachable=%v stamped on sockA records, got co=%v ld=%v l=%v",
			now, d.Coordinators["hc:a"].Unreachable, d.Leads["hc:la"].Unreachable, d.Leases["la"].Unreachable)
	}
	if d.Coordinators["hc:b"].Unreachable != 0 || d.Coordinators["hc:fresh"].Unreachable != 0 {
		t.Fatalf("expected sockB and fresh records unstamped, got b=%v fresh=%v",
			d.Coordinators["hc:b"].Unreachable, d.Coordinators["hc:fresh"].Unreachable)
	}

	// Tick 2 (t=+30s <= unreachableTTL, hc:fresh still within 60s grace): prunes 0 and skips rewriting registry.json.
	regPath := filepath.Join(root, "registry.json")
	stBefore, err := os.Stat(regPath)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(15 * time.Millisecond)
	clk.T += 30
	res2, err := cp.RunGC(GCOptions{OnlyReferencedBackends: true})
	if err != nil {
		t.Fatal(err)
	}
	if res2.Changed() {
		t.Fatalf("tick 2 must not prune within TTL, got %+v", res2)
	}
	stAfter, err := os.Stat(regPath)
	if err != nil {
		t.Fatal(err)
	}
	if !stAfter.ModTime().Equal(stBefore.ModTime()) {
		t.Fatalf("registry.json rewritten during intermediate unreachable tick: before=%v after=%v", stBefore.ModTime(), stAfter.ModTime())
	}

	// Recovery: backend comes back live with panes present -> clears Unreachable=0.
	bLive := termtest.New([]*term.Pane{
		{ID: "hc:a"},
		{ID: "hc:la"},
		{ID: "hc:wa"},
	}, nil)
	bLive.Ref = sockA
	cp.Factory = func(string, map[string]string) (term.Backend, error) {
		return &fakeStopBackend{Fake: bLive, name: "hc", avail: true}, nil
	}
	if _, err := cp.RunGC(GCOptions{OnlyReferencedBackends: true}); err != nil {
		t.Fatal(err)
	}
	d, err = reg.Read()
	if err != nil {
		t.Fatal(err)
	}
	if d.Coordinators["hc:a"].Unreachable != 0 || d.Leads["hc:la"].Unreachable != 0 || d.Leases["la"].Unreachable != 0 {
		t.Fatalf("expected Unreachable cleared on recovery, got co=%v ld=%v l=%v",
			d.Coordinators["hc:a"].Unreachable, d.Leads["hc:la"].Unreachable, d.Leases["la"].Unreachable)
	}

	// Prolonged outage: keep hc:fresh inside grace, stamp again, advance past unreachableTTL, verify prune.
	if err := reg.Update(func(d *Data) error {
		d.Coordinators["hc:fresh"].Started = clk.Now() - 10
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	cp.Factory = func(string, map[string]string) (term.Backend, error) { return b, nil }
	if _, err := cp.RunGC(GCOptions{OnlyReferencedBackends: true}); err != nil {
		t.Fatal(err)
	}
	clk.T += unreachableTTL + 1
	if err := reg.Update(func(d *Data) error {
		d.Coordinators["hc:fresh"].Started = clk.Now() - 10
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	resOut, err := cp.RunGC(GCOptions{OnlyReferencedBackends: true})
	if err != nil {
		t.Fatal(err)
	}
	if resOut.PrunedCoordinators != 1 || resOut.PrunedLeads != 1 || resOut.PrunedLeases != 1 || resOut.PrunedJobs != 1 {
		t.Fatalf("expected sockA records pruned after TTL, got %+v", resOut)
	}
	d, err = reg.Read()
	if err != nil {
		t.Fatal(err)
	}
	if d.Coordinators["hc:a"] != nil || d.Leads["hc:la"] != nil || d.Leases["la"].State != "lost" || d.Jobs["ja"].Status != "lost" {
		t.Fatalf("expected sockA dead/lost, got co=%v ld=%v l=%+v j=%+v", d.Coordinators["hc:a"], d.Leads["hc:la"], d.Leases["la"], d.Jobs["ja"])
	}
	if d.Coordinators["hc:b"] == nil || d.Coordinators["hc:fresh"] == nil {
		t.Fatalf("expected sockB and fresh records preserved, got %+v", d.Coordinators)
	}
}

type blockingProbeBackend struct {
	*termtest.Fake
	name    string
	started chan struct{}
	release chan struct{}
}

func (b *blockingProbeBackend) Name() string    { return b.name }
func (b *blockingProbeBackend) Available() bool { return true }
func (b *blockingProbeBackend) ListPanes() ([]*term.Pane, error) {
	select {
	case b.started <- struct{}{}:
	default:
	}
	<-b.release
	return nil, nil
}

func TestRunGCContextCancelsSlowProbe(t *testing.T) {
	root := t.TempDir()
	clk := &termtest.Clock{T: 1_700_000_000}
	b := &blockingProbeBackend{
		Fake:    termtest.New(nil, nil),
		name:    "iterm2",
		started: make(chan struct{}, 1),
		release: make(chan struct{}),
	}
	defer close(b.release)

	cp := NewControlPlane(root, "", clk)
	cp.Factory = func(string, map[string]string) (term.Backend, error) { return b, nil }

	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		<-b.started
		time.Sleep(30 * time.Millisecond)
		cancel()
	}()
	start := time.Now()
	_, err := cp.RunGCContext(ctx, GCOptions{})
	elapsed := time.Since(start)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	if elapsed > 250*time.Millisecond {
		t.Fatalf("RunGCContext took %v to cancel, want <= 250ms", elapsed)
	}
}
