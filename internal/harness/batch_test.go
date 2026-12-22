package harness

import (
	"os"
	"os/signal"
	"strings"
	"syscall"
	"testing"

	"github.com/samhvw8/termctl/internal/termtest"
)

// holdWakeableWatcher mimics a live `harness-ops watch` process holding owner's watcher lock with
// SIGUSR1 wake support, absorbing SIGUSR1 safely within the test.
func holdWakeableWatcher(t *testing.T, ts *Tasks, ownerID string) <-chan os.Signal {
	t.Helper()
	sigCh := make(chan os.Signal, 16)
	signal.Notify(sigCh, syscall.SIGUSR1)
	t.Cleanup(func() { signal.Stop(sigCh) })

	lock, err := ts.lockWatcher(ownerID)
	if err != nil {
		t.Fatal(err)
	}
	writeWatchLock(lock, true)
	t.Cleanup(func() { lock.Close() })
	return sigCh
}

func TestParseBatchWindow(t *testing.T) {
	t.Parallel()
	cases := []struct {
		in      string
		want    float64
		wantErr bool
	}{
		{"auto", BatchWindowAuto, false},
		{"AUTO", BatchWindowAuto, false},
		{"0", 0, false},
		{"0s", 0, false},
		{"off", 0, false},
		{"OFF", 0, false},
		{"3s", 3, false},
		{"2.5s", 2.5, false},
		{"500ms", 0.5, false},
		{"5", 5, false},
		{"60s", 60, false},
		{"", 0, true},
		{"-1", 0, true},
		{"-1s", 0, true},
		{"61s", 0, true},
		{"NaN", 0, true},
		{"Inf", 0, true},
		{"abc", 0, true},
	}
	for _, tc := range cases {
		got, err := ParseBatchWindow(tc.in)
		if (err != nil) != tc.wantErr {
			t.Errorf("ParseBatchWindow(%q): err=%v, wantErr=%v", tc.in, err, tc.wantErr)
			continue
		}
		if !tc.wantErr && got != tc.want {
			t.Errorf("ParseBatchWindow(%q) = %v, want %v", tc.in, got, tc.want)
		}
	}
}

func TestBatchCollapsesMultiWorkerBurst(t *testing.T) {
	r := newRig(t)
	r.tasks.BatchWindow = 3.0
	sigCh := holdWakeableWatcher(t, r.tasks, r.owner.ID)
	doneW := func(x *Task, status, summary string) {
		ts := r.as(r.pane(x))
		ts.BatchWindow = r.tasks.BatchWindow
		if _, err := ts.Done(x.ID, status, summary, ""); err != nil {
			t.Fatal(err)
		}
	}

	t1 := r.mustNew(t, nil, NewOpts{Title: "w1"})
	t2 := r.mustNew(t, nil, NewOpts{Title: "w2"})
	t3 := r.mustNew(t, nil, NewOpts{Title: "w3"})

	doneW(t1, "ok", "first done")
	r.clock.T += 1.0
	doneW(t2, "ok", "second done")

	// Done() must have signaled the running watcher without blocking.
	select {
	case <-sigCh:
	default:
		t.Fatal("expected Done() to wake the running watcher via SIGUSR1")
	}

	// t3 is still running, so FlushOwner must hold [t1, t2] until t1.Created + 3.0.
	if n, err := r.tasks.FlushOwner(r.owner.ID, nil); err != nil || n != 0 {
		t.Fatalf("before deadline: n=%d err=%v", n, err)
	}
	if len(r.b.Texts(r.owner.ID)) != 0 {
		t.Fatalf("unexpected early delivery: %v", r.b.Texts(r.owner.ID))
	}

	// Deadline expires (created + 3.0). Both collapse into one BATCH line.
	r.clock.T += 2.5
	if n, err := r.tasks.FlushOwner(r.owner.ID, nil); err != nil || n != 2 {
		t.Fatalf("at deadline: n=%d err=%v", n, err)
	}
	texts := r.b.Texts(r.owner.ID)
	if len(texts) != 1 || !strings.HasPrefix(texts[0], "BATCH (2 notices):") ||
		!strings.Contains(texts[0], t1.ID) || !strings.Contains(texts[0], t2.ID) ||
		!strings.HasSuffix(texts[0], " — batch via harness-ops") {
		t.Fatalf("unexpected batch message: %v", texts)
	}

	// Both tasks get per-lease msg entries in the journal.
	j := r.tasks.journal()
	for _, id := range []string{t1.ID, t2.ID} {
		entries, _, err := j.Read(Filter{Task: id})
		if err != nil {
			t.Fatal(err)
		}
		found := false
		for _, e := range entries {
			if e.Event == "msg" && e.To == r.owner.Address() {
				found = true
			}
		}
		if !found {
			t.Fatalf("missing per-lease msg journal entry for %s: %+v", id, entries)
		}
	}

	// Third worker finishes alone: Nagle sees 0 running peers, flushes at once.
	doneW(t3, "ok", "third done")
	if n, err := r.tasks.FlushOwner(r.owner.ID, nil); err != nil || n != 1 {
		t.Fatalf("last worker: n=%d err=%v", n, err)
	}
	texts = r.b.Texts(r.owner.ID)
	if len(texts) != 2 || !strings.Contains(texts[1], "RE: task "+t3.ID) || strings.Contains(texts[1], "BATCH") {
		t.Fatalf("expected single solo delivery for last worker, got: %v", texts)
	}
}

func TestBatchFlushesImmediatelyWhenAllWorkersFinish(t *testing.T) {
	r := newRig(t)
	r.tasks.BatchWindow = 5.0
	holdWakeableWatcher(t, r.tasks, r.owner.ID)
	doneW := func(x *Task, status, summary string) {
		ts := r.as(r.pane(x))
		ts.BatchWindow = r.tasks.BatchWindow
		if _, err := ts.Done(x.ID, status, summary, ""); err != nil {
			t.Fatal(err)
		}
	}

	t1 := r.mustNew(t, nil, NewOpts{Title: "w1"})
	t2 := r.mustNew(t, nil, NewOpts{Title: "w2"})
	t3 := r.mustNew(t, nil, NewOpts{Title: "w3"})

	doneW(t1, "ok", "one")
	r.clock.T += 0.2
	doneW(t2, "ok", "two")
	r.clock.T += 0.2
	doneW(t3, "ok", "three")

	// 0.4s elapsed (< 5.0s), but 0 running peers remain -> Nagle flushes all 3 immediately as 1 batch.
	if n, err := r.tasks.FlushOwner(r.owner.ID, nil); err != nil || n != 3 {
		t.Fatalf("all done Nagle flush: n=%d err=%v", n, err)
	}
	texts := r.b.Texts(r.owner.ID)
	if len(texts) != 1 || !strings.HasPrefix(texts[0], "BATCH (3 notices):") {
		t.Fatalf("got %v", texts)
	}
}

func TestBatchDialogBypassesHoldAndNormalInFlightClaim(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.tasks.BatchWindow = 5.0

	wNormal := r.mustNew(t, nil, NewOpts{Title: "normal"})
	wDlg, _ := dialogTask(t, r)
	_ = r.mustNew(t, nil, NewOpts{Title: "peer"}) // keeps Nagle holding wNormal's result
	r.tasks.enqueueResultDirect(t, wNormal, "ok", "finished while dialog queued", r.clock.Now())

	// Simulate an active in-flight claim on the normal notice (within claimTTL, alive pid).
	if err := r.reg.Update(func(d *Data) error {
		for _, n := range d.Notices {
			if n.Kind == "result" {
				n.Claimed, n.ClaimPid = r.clock.Now(), os.Getpid()
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	// Watch round 1 detects wDlg's dialog and delivers it immediately without waiting for BatchWindow
	// or the in-flight normal claim.
	if err := r.tasks.Watch(WatchOpts{Rounds: 1}); err != nil {
		t.Fatal(err)
	}
	texts := r.b.Texts(r.owner.ID)
	if len(texts) != 1 || !strings.Contains(texts[0], "task "+wDlg.ID) || !strings.Contains(texts[0], "DIALOG") {
		t.Fatalf("dialog must bypass normal hold & claim: got %v", texts)
	}
}

func (t *Tasks) enqueueResultDirect(tb *testing.T, x *Task, status, summary string, created float64) {
	tb.Helper()
	if err := t.Reg.Update(func(d *Data) error {
		j, l, err := t.find(d, x.ID)
		if err != nil {
			return err
		}
		j.Status, j.Ended, j.Summary, j.Notify = statusOf[status], created, summary, "pending"
		tag, err := t.doneTag(j, l, t.Backend)
		if err != nil {
			return err
		}
		d.enqueueNotice(&Notice{
			Lease: l.ID, Owner: l.Owner, OwnerRef: l.OwnerRef, Tag: tag, Kind: "result",
			Text: "RE: task " + j.ID + " (" + j.Title + ") " + j.Status + ": " + summary, Created: created,
		})
		return nil
	}); err != nil {
		tb.Fatal(err)
	}
}

func TestBatchNeverStrandsWithoutWatcher(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.tasks.BatchWindow = 5.0

	t1 := r.mustNew(t, nil, NewOpts{Title: "w1"})
	_ = r.mustNew(t, nil, NewOpts{Title: "w2"})
	worker := r.as(r.pane(t1))
	worker.BatchWindow = 5.0
	if _, err := worker.Done(t1.ID, "ok", "done without watcher", ""); err != nil {
		t.Fatal(err)
	}

	texts := r.b.Texts(r.owner.ID)
	if len(texts) != 1 || !strings.Contains(texts[0], "RE: task "+t1.ID) {
		t.Fatalf("unwatched owner stranded notice: %v", texts)
	}
}

func TestBatchBusyMergesLateArrivals(t *testing.T) {
	r := newRig(t)
	r.tasks.BatchWindow = 2.0
	holdWakeableWatcher(t, r.tasks, r.owner.ID)

	t1 := r.mustNew(t, nil, NewOpts{Title: "w1"})
	t2 := r.mustNew(t, nil, NewOpts{Title: "w2"})
	t3 := r.mustNew(t, nil, NewOpts{Title: "w3"})

	r.b.State[r.owner.ID].Busy = 1 << 30
	w1 := r.as(r.pane(t1))
	w1.BatchWindow = r.tasks.BatchWindow
	if _, err := w1.Done(t1.ID, "ok", "early", ""); err != nil {
		t.Fatal(err)
	}
	createdAt := r.clock.Now()
	r.clock.T += 2.5

	// Due now, but owner is busy -> ErrBusy releases claim keeping Created intact.
	if n, err := r.tasks.FlushOwner(r.owner.ID, nil); err != nil || n != 0 {
		t.Fatalf("while busy: n=%d err=%v", n, err)
	}
	if got := r.data().Notices[0].Created; got != createdAt {
		t.Fatalf("Created changed on retry: got %v want %v", got, createdAt)
	}

	// Late worker finishes while owner is busy; once owner turns idle, both merge into 1 batch.
	r.clock.T += 0.5
	w2 := r.as(r.pane(t2))
	w2.BatchWindow = r.tasks.BatchWindow
	if _, err := w2.Done(t2.ID, "ok", "late", ""); err != nil {
		t.Fatal(err)
	}
	r.b.State[r.owner.ID].Busy = 0
	if n, err := r.tasks.FlushOwner(r.owner.ID, nil); err != nil || n != 2 {
		t.Fatalf("after idle: n=%d err=%v, t3=%v", n, err, r.get(t, t3.ID).Status)
	}
	texts := r.b.Texts(r.owner.ID)
	if len(texts) != 1 || !strings.HasPrefix(texts[0], "BATCH (2 notices):") {
		t.Fatalf("expected merged batch on idle, got %v", texts)
	}
}

func TestBatchOwnerScopedParallelism(t *testing.T) {
	r := newRig(t)
	ownerB := termtest.MakePane(10, "ownerB", "", "~/w/b", "omp")
	r.b.Panes = append(r.b.Panes, ownerB)
	r.b.State[ownerB.ID] = &termtest.Screen{}
	r.tasks.BatchWindow = 0
	holdWakeableWatcher(t, r.tasks, r.owner.ID)
	holdWakeableWatcher(t, r.tasks, ownerB.ID)

	tA := r.mustNew(t, nil, NewOpts{Title: "A"})
	tsB := r.as(ownerB)
	tB := r.mustNew(t, tsB, NewOpts{Title: "B"})

	r.tasks.enqueueResultDirect(t, tA, "ok", "from A", r.clock.Now())
	tsB.enqueueResultDirect(t, tB, "ok", "from B", r.clock.Now())

	// FlushOwner(ownerA) must deliver A and leave B's notice untouched.
	if n, err := r.tasks.FlushOwner(r.owner.ID, nil); err != nil || n != 1 {
		t.Fatalf("FlushOwner A: n=%d err=%v", n, err)
	}
	if len(r.b.Texts(r.owner.ID)) != 1 || len(r.b.Texts(ownerB.ID)) != 0 {
		t.Fatalf("ownerA=%v ownerB=%v", r.b.Texts(r.owner.ID), r.b.Texts(ownerB.ID))
	}
	if d := r.data(); len(d.Notices) != 1 || d.Notices[0].Owner != ownerB.ID {
		t.Fatalf("remaining notices: %+v", d.Notices)
	}
}

func TestQueueMsgClaimCheckAndBackwardCompat(t *testing.T) {
	r := newRig(t)
	r.tasks.BatchWindow = 3.0
	holdWakeableWatcher(t, r.tasks, r.owner.ID)

	sender := r.other
	ops := r.tasks.ops(r.b, sender)
	tag, err := ops.Tag()
	if err != nil {
		t.Fatal(err)
	}

	// Multiline body triggers claim-check file AND populates non-empty Text for older binaries.
	body := "line one\nline two\nline three"
	delivered, err := r.tasks.QueueMsg(ops, r.owner, nil, body, tag, MsgKey(address(sender), r.owner.ID, body), false)
	if err != nil || delivered {
		t.Fatalf("QueueMsg while watched: delivered=%v err=%v", delivered, err)
	}
	d := r.data()
	if len(d.Notices) != 1 || d.Notices[0].File == "" || !strings.HasPrefix(d.Notices[0].Text, "Long message; read the file "+d.Notices[0].File) {
		t.Fatalf("unexpected claim-check notice: %+v", d.Notices)
	}
	fileContent, err := os.ReadFile(d.Notices[0].File)
	if err != nil || !strings.Contains(string(fileContent), "line two") {
		t.Fatalf("claim-check file unreadable or missing content: %v %q", err, fileContent)
	}

	// Also finish a task; after BatchWindow expires from msg Created, both collapse into 1 batch.
	t1 := r.mustNew(t, nil, NewOpts{Title: "w1"})
	w1 := r.as(r.pane(t1))
	w1.BatchWindow = r.tasks.BatchWindow
	if _, err := w1.Done(t1.ID, "ok", "task done", ""); err != nil {
		t.Fatal(err)
	}
	r.clock.T += 3.5
	if n, err := r.tasks.FlushOwner(r.owner.ID, nil); err != nil || n != 2 {
		t.Fatalf("flush queued msg + result: n=%d err=%v", n, err)
	}
	texts := r.b.Texts(r.owner.ID)
	if len(texts) != 1 || !strings.HasPrefix(texts[0], "BATCH (2 notices):") || !strings.Contains(texts[0], "MSG (fake:1):") {
		t.Fatalf("unexpected combined batch: %v", texts)
	}
}

func TestWatcherClampsSleepToBatchDeadlineAndDoesNotSpinOnRetry(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.tasks.BatchWindow = 2.0
	t1 := r.mustNew(t, nil, NewOpts{Title: "w1"})
	_ = r.mustNew(t, nil, NewOpts{Title: "w2"})
	r.tasks.enqueueResultDirect(t, t1, "ok", "early", 1000.0)

	// Future deadline (1002 > 1000.5): Watch clamps 5s Interval down to 1.5s and delivers in Round 2.
	r.clock.T = 1000.5
	dueAt, ok := r.tasks.nextBatchDue(r.data(), r.owner.ID, nil)
	if !ok || dueAt != 1002.0 {
		t.Fatalf("future nextBatchDue = (%v, %v), want (1002, true)", dueAt, ok)
	}
	start := r.clock.T
	if err := r.tasks.Watch(WatchOpts{Interval: 5.0, StatusEvery: -1, Rounds: 2}); err != nil {
		t.Fatal(err)
	}
	if elapsed := r.clock.T - start; elapsed < 1.4 || elapsed > 3.5 {
		t.Fatalf("expected clamped sleep (~1.5s) + round 2 delivery (<3.5s, well under 5s interval), got %v", elapsed)
	}
	if len(r.b.Texts(r.owner.ID)) != 1 {
		t.Fatalf("expected delivery in round 2 after clamped sleep, got %v", r.b.Texts(r.owner.ID))
	}

	// Past deadline after retry (owner busy): Watch must sleep full Interval (3s), NOT minGap (0.1s).
	t3 := r.mustNew(t, nil, NewOpts{Title: "w3"})
	r.clock.T = 1010.0
	r.tasks.enqueueResultDirect(t, t3, "ok", "held", 1010.0)
	r.clock.T = 1013.0
	r.b.State[r.owner.ID].Busy = 1 << 30
	start = r.clock.T
	if err := r.tasks.Watch(WatchOpts{Interval: 3.0, StatusEvery: -1, Rounds: 2}); err != nil {
		t.Fatal(err)
	}
	if elapsed := r.clock.T - start; elapsed < 2.9 {
		t.Fatalf("watcher spun on retry after past batch dueAt: elapsed=%v, want ~3.0s", elapsed)
	}
}

func TestAutoBatchParamsTiers(t *testing.T) {
	t.Parallel()
	cases := []struct {
		recent, queued     int
		wantGap, wantMax float64
	}{
		{0, 1, 0, 0},
		{0, 2, 0.5, 2.5},
		{0, 4, 1.0, 4.0},
		{1, 1, 0.5, 2.5},
		{2, 1, 0.5, 2.5},
		{3, 1, 1.0, 4.0},
		{5, 1, 1.0, 4.0},
		{6, 1, 1.5, 6.0},
		{20, 1, 1.5, 6.0},
	}
	for _, tc := range cases {
		gap, maxW := autoBatchParams(tc.recent, tc.queued)
		if gap != tc.wantGap || maxW != tc.wantMax {
			t.Errorf("autoBatchParams(%d, %d) = (%v, %v), want (%v, %v)", tc.recent, tc.queued, gap, maxW, tc.wantGap, tc.wantMax)
		}
	}
}

func TestBatchAutoOffWhenQuietAndOnWithQuietGap(t *testing.T) {
	r := newRig(t)
	r.tasks.BatchWindow = BatchWindowAuto
	holdWakeableWatcher(t, r.tasks, r.owner.ID)
	doneAuto := func(x *Task, status, summary string) {
		ts := r.as(r.pane(x))
		ts.BatchWindow = BatchWindowAuto
		if _, err := ts.Done(x.ID, status, summary, ""); err != nil {
			t.Fatal(err)
		}
	}

	w1 := r.mustNew(t, nil, NewOpts{Title: "w1"})
	w2 := r.mustNew(t, nil, NewOpts{Title: "w2"})
	w3 := r.mustNew(t, nil, NewOpts{Title: "w3"})
	_ = r.mustNew(t, nil, NewOpts{Title: "w4"})

	// Quiet session (0 recent deliveries in last 30s) + 1 finished worker while peers run -> Auto OFF -> flushes at once.
	doneAuto(w1, "ok", "quiet solo")
	if n, err := r.tasks.FlushOwner(r.owner.ID, nil); err != nil || n != 1 {
		t.Fatalf("quiet solo auto flush: n=%d err=%v", n, err)
	}
	if texts := r.b.Texts(r.owner.ID); len(texts) != 1 || !strings.Contains(texts[0], "RE: task "+w1.ID) {
		t.Fatalf("expected immediate solo delivery, got %v", texts)
	}

	// Recent=1 (<30s): Auto ON (light tier: 500ms quietGap, 2.5s maxWait).
	// w2 finishes at T, w3 finishes at T+0.3s -> extends quietGap from T+0.5s to T+0.8s.
	doneAuto(w2, "ok", "wave a")
	if n, err := r.tasks.FlushOwner(r.owner.ID, nil); err != nil || n != 0 {
		t.Fatalf("at 0ms: expected hold, got n=%d err=%v", n, err)
	}
	r.clock.T += 0.3
	doneAuto(w3, "ok", "wave b")
	if n, err := r.tasks.FlushOwner(r.owner.ID, nil); err != nil || n != 0 {
		t.Fatalf("at 300ms: expected hold, got n=%d err=%v", n, err)
	}
	// After 300ms+550ms with no new arrivals, quietGap expires -> early flush before 2.5s maxWait!
	r.clock.T += 0.55
	if n, err := r.tasks.FlushOwner(r.owner.ID, nil); err != nil || n != 2 {
		t.Fatalf("after quietGap: expected batch of 2, got n=%d err=%v", n, err)
	}
	texts := r.b.Texts(r.owner.ID)
	if len(texts) != 2 || !strings.HasPrefix(texts[1], "BATCH (2 notices):") {
		t.Fatalf("expected batched wave, got %v", texts)
	}

	// Idle >30s resets recent rate -> Auto OFF again.
	r.clock.T += autoRateWindow + 5.0
	w5 := r.mustNew(t, nil, NewOpts{Title: "w5"})
	doneAuto(w5, "ok", "quiet again")
	if n, err := r.tasks.FlushOwner(r.owner.ID, nil); err != nil || n != 1 {
		t.Fatalf("after 30s idle should auto-off: n=%d err=%v", n, err)
	}
}

func TestBatchAutoHardCapPreventsStarvation(t *testing.T) {
	r := newRig(t)
	r.tasks.BatchWindow = BatchWindowAuto
	holdWakeableWatcher(t, r.tasks, r.owner.ID)

	var peers []*Task
	for i := 0; i < 9; i++ {
		peers = append(peers, r.mustNew(t, nil, NewOpts{Title: "s", MaxTasks: 10}))
	}
	// Seed 1 recent delivery after task setup so mustNew's clock ticks don't age out autoRateWindow.
	r.tasks.recordDelivered(r.owner.ID, nil, 1, r.clock.Now())
	t0 := r.clock.Now()
	// Deliveries spaced 0.4s apart keep lastCreated+0.5s pushed forward until firstCreated+2.5s hard cap hits.
	for i := 0; i < 7; i++ {
		r.tasks.enqueueResultDirect(t, peers[i], "ok", "step", r.clock.Now())
		if i < 6 {
			if n, err := r.tasks.FlushOwner(r.owner.ID, nil); err != nil || n != 0 {
				t.Fatalf("step %d (elapsed=%.2f): expected hold, got n=%d err=%v", i, r.clock.Now()-t0, n, err)
			}
			r.clock.T += 0.4
		}
	}
	// At t0 + 2.4s still under 2.5s cap; step 0.2s past hard cap (t0 + 2.6s) while quietGap wouldn't expire until +2.9s.
	r.clock.T += 0.2
	if n, err := r.tasks.FlushOwner(r.owner.ID, nil); err != nil || n != 7 {
		t.Fatalf("at hard cap (elapsed=%.2f): expected flush of 7, got n=%d err=%v", r.clock.Now()-t0, n, err)
	}
}

func TestQueueMsgJournalsImmediatelyAndPreventsDuplicate(t *testing.T) {
	r := newRig(t)
	r.tasks.BatchWindow = 0 // even with BatchWindow 0, QueueMsg with wakeable watcher queues first
	holdWakeableWatcher(t, r.tasks, r.owner.ID)

	sender := r.other
	ops := NewOps(r.b, sender, r.clock, r.tasks.Reg.Root)
	ops.Scope = "s123456"
	tag, err := ops.Tag()
	if err != nil {
		t.Fatal(err)
	}
	longBody := strings.Repeat("line\n", 5) + "end"
	key := MsgKey(sender.Address(), r.owner.ID, longBody)

	delivered, err := r.tasks.QueueMsg(ops, r.owner, nil, longBody, tag, key, false)
	if err != nil || delivered {
		t.Fatalf("QueueMsg: delivered=%v err=%v", delivered, err)
	}

	// Immediately visible in journal before FlushOwner delivers it.
	entries, _, err := ops.Journal.Read(Filter{})
	if err != nil {
		t.Fatal(err)
	}
	var queuedEntry *Entry
	for i := range entries {
		if entries[i].Event == "msg.queued" {
			queuedEntry = &entries[i]
		}
	}
	if queuedEntry == nil {
		t.Fatalf("expected immediate msg.queued journal entry, got %+v", entries)
	}
	if queuedEntry.Status != "queued" || queuedEntry.Key != key || queuedEntry.Scope != "s123456" || queuedEntry.File == "" {
		t.Fatalf("unexpected msg.queued entry: %+v", *queuedEntry)
	}

	// Duplicate send while still queued is caught by FindKey.
	if _, err := r.tasks.QueueMsg(ops, r.owner, nil, longBody, tag, key, false); !isCode(err, 6) {
		t.Fatalf("expected CodeGuard on duplicate queued msg, got %v", err)
	}

	// Now flush and verify both msg.queued and delivered msg exist in chronological order.
	r.clock.T += 1.0
	if n, err := r.tasks.FlushOwner(r.owner.ID, nil); err != nil || n != 1 {
		t.Fatalf("FlushOwner: n=%d err=%v", n, err)
	}
	entries, _, err = ops.Journal.Read(Filter{})
	if err != nil {
		t.Fatal(err)
	}
	idxQueued, idxMsg := -1, -1
	for i, e := range entries {
		if e.Event == "msg.queued" {
			idxQueued = i
		}
		if e.Event == "msg" && e.To == r.owner.Address() {
			idxMsg = i
		}
	}
	if idxQueued < 0 || idxMsg < 0 || idxQueued >= idxMsg {
		t.Fatalf("expected msg.queued before msg, got idxQueued=%d idxMsg=%d entries=%+v", idxQueued, idxMsg, entries)
	}
}

func TestDeliverWhenBusyFuncAndBatchWindowForFunc(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.owner.Process = "claude"
	r.b.Natives[r.owner.ID] = "working: thinking"
	r.tasks.BatchWindow = 5.0
	holdWakeableWatcher(t, r.tasks, r.owner.ID)

	allowBusy := false
	perHarnessWindow := map[string]float64{}
	r.tasks.DeliverWhenBusyFunc = func(name string) bool { return allowBusy }
	r.tasks.BatchWindowForFunc = func(name string) float64 {
		if w, ok := perHarnessWindow[name]; ok {
			return w
		}
		return r.tasks.batchWindow()
	}
	r.tasks.BatchEnabledFunc = func() bool {
		if r.tasks.batchWindow() != 0 {
			return true
		}
		for _, w := range perHarnessWindow {
			if w != 0 {
				return true
			}
		}
		return false
	}

	// Peer keeps Task-aware Nagle active.
	w1 := r.mustNew(t, nil, NewOpts{Title: "w1"})
	_ = r.mustNew(t, nil, NewOpts{Title: "peer"})
	r.tasks.enqueueResultDirect(t, w1, "ok", "first", r.clock.Now())

	// Global 5s holds notice for claude.
	if n, err := r.tasks.FlushOwner(r.owner.ID, nil); err != nil || n != 0 {
		t.Fatalf("expected hold under global 5s window: n=%d err=%v", n, err)
	}

	// Per-harness 0s overrides global 5s; still held because claude is busy and allowBusy=false.
	perHarnessWindow["claude"] = 0
	if n, err := r.tasks.FlushOwner(r.owner.ID, nil); err != nil || n != 0 {
		t.Fatalf("expected hold while busy and deliver-when-busy=false: n=%d err=%v", n, err)
	}

	// Flip deliver-when-busy=true -> delivers while working!
	allowBusy = true
	if n, err := r.tasks.FlushOwner(r.owner.ID, nil); err != nil || n != 1 {
		t.Fatalf("expected delivery while working with deliver-when-busy=true: n=%d err=%v", n, err)
	}

	// With deliver-when-busy=true, user draft MUST still refuse delivery.
	r.b.State[r.owner.ID].Input = "unsent draft"
	w2 := r.mustNew(t, nil, NewOpts{Title: "w2"})
	r.tasks.enqueueResultDirect(t, w2, "ok", "blocked by draft", r.clock.Now())
	if n, err := r.tasks.FlushOwner(r.owner.ID, nil); err != nil || n != 0 {
		t.Fatalf("draft must still block delivery even with deliver-when-busy=true: n=%d err=%v", n, err)
	}
	r.b.State[r.owner.ID].Input = ""

	// Native "blocked" MUST still refuse delivery even with deliver-when-busy=true.
	r.b.Natives[r.owner.ID] = "blocked: Allow command?"
	if n, err := r.tasks.FlushOwner(r.owner.ID, nil); err != nil || n != 0 {
		t.Fatalf("native blocked must still block delivery even with deliver-when-busy=true: n=%d err=%v", n, err)
	}

	// Global 0s + per-harness 3s enables batching only for that harness.
	r.b.Natives[r.owner.ID] = "idle"
	r.tasks.BatchWindow = 0
	perHarnessWindow["claude"] = 3.0
	if !r.tasks.batchEnabled() {
		t.Fatal("expected batchEnabled() true when per-harness window is 3s")
	}
	if n, err := r.tasks.FlushOwner(r.owner.ID, nil); err != nil || n != 0 {
		t.Fatalf("expected hold under per-harness 3s window: n=%d err=%v", n, err)
	}
	r.clock.T += 3.1
	if n, err := r.tasks.FlushOwner(r.owner.ID, nil); err != nil || n != 1 {
		t.Fatalf("expected delivery after per-harness 3s window: n=%d err=%v", n, err)
	}
}
