package harness

import (
	"errors"
	"testing"

	"github.com/samhvw8/termctl/internal/term"
	"github.com/samhvw8/termctl/internal/termtest"
)

func TestFormalBug_SendBypassesOwnerSlotCap(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	first := r.mustNew(t, nil, NewOpts{Title: "t1"})
	for i := 0; i < defaultMaxTasks-1; i++ {
		r.mustNew(t, nil, NewOpts{Title: "fill"})
	}
	r.done(t, first, "ok", "done round 1")
	r.mustNew(t, nil, NewOpts{Title: "t7"}) // now 6 running, first is ready

	beforeTexts := len(r.b.Texts(first.Pane))
	err := r.tasks.Send(first.ID, "reopen past owner cap", false)
	if !isCode(err, term.CodeGuard) {
		t.Fatalf("expected CodeGuard (exit 6) when Send would exceed owner slot cap, got err=%v status=%s running=%d",
			err, r.get(t, first.ID).Status, countRunningForOwner(r.data(), r.owner.ID, r.tasks.callerRef()))
	}
	if g := r.get(t, first.ID); g.Status != "ready" {
		t.Fatalf("expected task to stay ready when refused, got %s", g.Status)
	}
	if len(r.b.Texts(first.Pane)) != beforeTexts {
		t.Fatalf("expected no message typed when refused, got %v", r.b.Texts(first.Pane))
	}
}

func TestFormalBug_SendBypassesTreeMaxCap(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	lead := r.mustNew(t, nil, NewOpts{Title: "lead", SubDepth: 2, TreeMax: 2})
	w1 := r.mustNew(t, r.as(r.pane(lead)), NewOpts{Title: "w1"})
	r.done(t, w1, "ok", "done round 1")
	r.mustNew(t, r.as(r.pane(lead)), NewOpts{Title: "w2"}) // tree now runs 2/2 (lead + w2)

	beforeTexts := len(r.b.Texts(w1.Pane))
	err := r.as(r.pane(lead)).Send(w1.ID, "reopen past tree_max", false)
	if !isCode(err, term.CodeGuard) {
		d := r.data()
		t.Fatalf("expected CodeGuard (exit 6) when Send would exceed tree_max, got err=%v status=%s inTree=%d",
			err, r.get(t, w1.ID).Status, runningInTree(d, rootOf(d.leaseOf(d.Jobs[lead.ID]))))
	}
	if g := r.get(t, w1.ID); g.Status != "ready" {
		t.Fatalf("expected task to stay ready when refused, got %s", g.Status)
	}
	if len(r.b.Texts(w1.Pane)) != beforeTexts {
		t.Fatalf("expected no message typed when refused, got %v", r.b.Texts(w1.Pane))
	}
}

func TestFormalBug_SendOnSupersededDoneTask(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	t1 := r.mustNew(t, nil, NewOpts{Title: "t1"})
	r.done(t, t1, "ok", "accepted work")
	if _, err := r.tasks.Accept(t1.ID, false); err != nil {
		t.Fatal(err)
	}
	// Reuse the pane for t2 (ends t1's lease, leaves t1.Closed == false and t1.Status == "done").
	t2 := r.mustNew(t, nil, NewOpts{Title: "t2", Reuse: t1.Pane})

	beforeTexts := len(r.b.Texts(t2.Pane))
	err := r.tasks.Send(t1.ID, "stale follow-up for t1", false)
	if !isCode(err, term.CodeUsage) {
		t.Fatalf("expected CodeUsage (exit 2) when sending to superseded task lease, got err=%v t1.Status=%s",
			err, r.get(t, t1.ID).Status)
	}
	if g := r.get(t, t1.ID); g.Status != "done" {
		t.Fatalf("expected superseded t1 to stay done, got %s", g.Status)
	}
	if len(r.b.Texts(t2.Pane)) != beforeTexts {
		t.Fatalf("expected nothing typed into t2's pane, got %v", r.b.Texts(t2.Pane))
	}
}

func TestFormalBug_AdoptReopenBypassesOwnerAndTreeCaps(t *testing.T) {
	t.Parallel()
	t.Run("owner_slot_cap", func(t *testing.T) {
		r := newRig(t)
		ex := r.mustNew(t, nil, NewOpts{Title: "exited-job"})
		r.pane(ex).Process = "zsh"
		if err := r.tasks.Reconcile(); err != nil {
			t.Fatal(err)
		}
		r.pane(ex).Process = "claude"
		for i := 0; i < defaultMaxTasks; i++ {
			r.mustNew(t, nil, NewOpts{Title: "fill"})
		}
		_, err := r.tasks.Adopt(ex.ID, false)
		if !isCode(err, term.CodeGuard) {
			t.Fatalf("expected CodeGuard (exit 6) when Adopt reopen exceeds owner slot cap, got err=%v status=%s running=%d",
				err, r.get(t, ex.ID).Status, countRunningForOwner(r.data(), r.owner.ID, r.tasks.callerRef()))
		}
	})

	t.Run("tree_max_cap", func(t *testing.T) {
		r2 := newRig(t)
		lead := r2.mustNew(t, nil, NewOpts{Title: "lead", SubDepth: 2, TreeMax: 2})
		w1 := r2.mustNew(t, r2.as(r2.pane(lead)), NewOpts{Title: "w1"})
		r2.pane(w1).Process = "zsh"
		if err := r2.tasks.Reconcile(); err != nil {
			t.Fatal(err)
		}
		r2.pane(w1).Process = "claude"
		r2.mustNew(t, r2.as(r2.pane(lead)), NewOpts{Title: "w2"}) // tree at 2/2
		_, err := r2.as(r2.pane(lead)).Adopt(w1.ID, false)
		if !isCode(err, term.CodeGuard) {
			d := r2.data()
			t.Fatalf("expected CodeGuard (exit 6) when Adopt reopen exceeds tree_max, got err=%v status=%s inTree=%d",
				err, r2.get(t, w1.ID).Status, runningInTree(d, rootOf(d.leaseOf(d.Jobs[lead.ID]))))
		}
	})
}

func TestFormalBug_HoldsTaskIgnoresClosedAndServerEpoch(t *testing.T) {
	t.Parallel()
	t.Run("closed_ready", func(t *testing.T) {
		r := newRig(t)
		p := termtest.MakePane(20, "reuse-me", "", "~/w/x", "claude")
		r.b.Panes = append(r.b.Panes, p)
		r.b.State[p.ID] = &termtest.Screen{Log: []string{"idle"}}
		t1 := r.mustNew(t, nil, NewOpts{Title: "t1", Harness: "claude", Reuse: p.ID})
		r.done(t, t1, "ok", "done")
		if _, err := r.tasks.Close(t1.ID, true); err != nil {
			t.Fatal(err)
		}
		if got := r.get(t, t1.ID); !got.Closed || got.Status != "ready" {
			t.Fatalf("precondition failed: expected closed ready task, got %+v", got)
		}
		if _, err := r.new(t, r.tasks, NewOpts{Title: "t2", Harness: "claude", Cwd: "~/w/x", Command: "fake", Timeout: 10, Reuse: p.ID}); err != nil {
			t.Fatalf("expected closed ready task not to block reuse of live pane %s, got %v", p.ID, err)
		}
	})

	t.Run("server_epoch", func(t *testing.T) {
		r2 := newRig(t)
		r2.b.Ref = map[string]string{"core_id": "epoch-1"}
		r2.tasks.SenderRef = map[string]string{"core_id": "epoch-1"}
		old := r2.mustNew(t, nil, NewOpts{Title: "epoch1"})
		// Simulate server restart reusing the same pane ID under epoch-2.
		r2.b.Ref = map[string]string{"core_id": "epoch-2"}
		if _, err := r2.new(t, r2.tasks, NewOpts{Title: "epoch2", Harness: "generic", Cwd: "~/w/x", Command: "fake", Timeout: 10, Reuse: old.Pane}); err != nil {
			t.Fatalf("expected epoch-1 open task not to block epoch-2 pane %s with reused ID, got %v", old.Pane, err)
		}
	})
}

type hookListBackend struct {
	*termtest.Fake
	onList func() error
}

func (h *hookListBackend) ListPanes() ([]*term.Pane, error) {
	if h.onList != nil {
		if err := h.onList(); err != nil {
			return nil, err
		}
	}
	return h.Fake.ListPanes()
}

func TestFormalBug_ReconcileDownLoopSkipsClosedCheck(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	x := r.mustNew(t, nil, NewOpts{Title: "close-race"})
	r.done(t, x, "ok", "ready")

	// Seed Unreachable past unreachableTTL on the live lease.
	if err := r.reg.Update(func(d *Data) error {
		d.leaseOf(d.Jobs[x.ID]).Unreachable = r.clock.Now() - unreachableTTL - 10
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	// Backend closes the ready task (setting Closed=true, keeping Status="ready") after Reconcile's Read().
	closedOnce := false
	hb := &hookListBackend{
		Fake: r.b,
		onList: func() error {
			if !closedOnce {
				closedOnce = true
				if err := r.reg.Update(func(d *Data) error {
					d.Jobs[x.ID].Closed = true
					endLease(d.leaseOf(d.Jobs[x.ID]), r.clock.Now())
					return nil
				}); err != nil {
					return err
				}
			}
			return errors.New("server unreachable")
		},
	}
	r.tasks.Backend = hb
	r.tasks.Factory = func(string, map[string]string) (term.Backend, error) { return hb, nil }
	if err := r.tasks.Reconcile(); err != nil {
		t.Fatal(err)
	}
	if g := r.get(t, x.ID); !g.Closed || g.Status != "ready" {
		t.Fatalf("expected closed ready task never to become lost during Reconcile down loop, got Closed=%v Status=%s", g.Closed, g.Status)
	}
}

func TestFormalBug_ClosePaneIgnoresServerEpochOnCreatedDelete(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.b.Ref = map[string]string{"core_id": "epoch-1"}
	r.tasks.SenderRef = map[string]string{"core_id": "epoch-1"}
	t1 := r.mustNew(t, nil, NewOpts{Title: "ep1-task"})

	// Switch backend to epoch-2 reusing the same pane ID.
	r.b.Ref = map[string]string{"core_id": "epoch-2"}
	if _, err := r.tasks.ClosePane(t1.Pane, true); err != nil {
		t.Fatal(err)
	}
	d := r.data()
	cp := d.Created[t1.Pane]
	if cp == nil || cp.Ref["core_id"] != "epoch-1" {
		t.Fatalf("expected epoch-2 ClosePane not to delete epoch-1 CreatedPane record, got %+v", cp)
	}
}

func countRunningForOwner(d *Data, owner string, ref map[string]string) int {
	n := 0
	for _, j := range d.Jobs {
		if l := d.leaseOf(j); j.Status == "running" && !j.Closed && l.Owner == owner && sameServer(l.OwnerRef, ref) {
			n++
		}
	}
	return n
}
