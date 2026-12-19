package harness

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/samhvw8/termctl/internal/term"
	"github.com/samhvw8/termctl/internal/termtest"
)

type tlaCreated struct {
	Epoch    int    `json:"epoch"`
	ForLease string `json:"forLease"`
}

type tlaTask struct {
	Exists     bool   `json:"exists"`
	Status     string `json:"status"`
	Closed     bool   `json:"closed"`
	Round      int    `json:"round"`
	Owner      string `json:"owner"`
	OwnerEpoch int    `json:"ownerEpoch"`
	Pane       string `json:"pane"`
	PaneEpoch  int    `json:"paneEpoch"`
	LeaseState string `json:"leaseState"`
	Reused     bool   `json:"reused"`
	Parent     string `json:"parent"`
	Root       string `json:"root"`
	Depth      int    `json:"depth"`
	SubDepth   int    `json:"subDepth"`
	TreeMax    int    `json:"treeMax"`
}

type tlaScope struct {
	State      string `json:"state"`
	Owner      string `json:"owner"`
	OwnerEpoch int    `json:"ownerEpoch"`
	Pane       string `json:"pane"`
	PaneEpoch  int    `json:"paneEpoch"`
	Parent     string `json:"parent"`
	Root       string `json:"root"`
	Depth      int    `json:"depth"`
	SubDepth   int    `json:"subDepth"`
	TreeMax    int    `json:"treeMax"`
}

type tlaObservation struct {
	Action string         `json:"action,omitempty"`
	State  map[string]any `json:"state"`
}

type taskTraceRecorder struct {
	t           *testing.T
	r           *rig
	epoch       int
	maxRound    int
	epochOfCore map[string]int
	taskMap     map[string]string // real Job ID -> "t1"/"t2"
	leaseMap    map[string]string // real Lease ID -> "t1"/"t2"/"s1"
	scopeMap    map[string]string // real Scope ID -> "s1"
	ownerMap    map[string]string // real owner pane ID -> "o1"/"o2"
	paneMap     map[string]string // real worker pane ID -> "p1"
	workerPane  *term.Pane
	obs         []tlaObservation
}

func newTaskTraceRecorder(t *testing.T, r *rig, o1, o2, p1 *term.Pane) *taskTraceRecorder {
	t.Helper()
	return &taskTraceRecorder{
		t:           t,
		r:           r,
		epoch:       1,
		maxRound:    2,
		epochOfCore: map[string]int{"epoch-1": 1, "epoch-2": 2},
		taskMap:     map[string]string{},
		leaseMap:    map[string]string{},
		scopeMap:    map[string]string{},
		ownerMap:    map[string]string{o1.ID: "o1", o2.ID: "o2"},
		paneMap:     map[string]string{p1.ID: "p1"},
		workerPane:  p1,
	}
}

func emptyTLATask() tlaTask {
	return tlaTask{
		Status:     "none",
		Owner:      "none",
		Pane:       "none",
		LeaseState: "none",
		Parent:     "none",
		Root:       "none",
	}
}

func emptyTLAScope(state string) tlaScope {
	return tlaScope{
		State:  state,
		Owner:  "none",
		Pane:   "none",
		Parent: "none",
		Root:   "none",
	}
}

func (rec *taskTraceRecorder) clampRound(round int) int {
	if round > rec.maxRound {
		return rec.maxRound
	}
	return round
}

func (rec *taskTraceRecorder) snap(action string) {
	rec.t.Helper()
	d := rec.r.data()

	live := false
	harness := "alive"
	for _, p := range rec.r.b.Panes {
		if p.ID == rec.workerPane.ID {
			live = true
			if isShell(p.Process) {
				harness = "shell"
			}
			break
		}
	}

	created := map[string]tlaCreated{"p1": {Epoch: 0, ForLease: "none"}}
	if cp := d.Created[rec.workerPane.ID]; cp != nil {
		fl := "none"
		if m, ok := rec.leaseMap[cp.ForLease]; ok {
			fl = m
		}
		created["p1"] = tlaCreated{
			Epoch:    rec.epochOfCore[cp.Ref["core_id"]],
			ForLease: fl,
		}
	}

	tasks := map[string]tlaTask{
		"t1": emptyTLATask(),
		"t2": emptyTLATask(),
	}
	for realID, tlaID := range rec.taskMap {
		j := d.Jobs[realID]
		if j == nil {
			continue
		}
		l := d.leaseOf(j)
		if j.Closed {
			// Mirror TLA+ ClosedTask canonicalization while keeping real Status/Closed/Round/LeaseState/pane linkage.
			cp := d.Created[rec.workerPane.ID]
			keepPane := cp != nil && cp.ForLease == l.ID && sameServer(cp.Ref, l.Ref)
			pName, pEp := "none", 0
			if keepPane {
				pName, pEp = rec.paneMap[l.Pane], rec.epochOfCore[l.Ref["core_id"]]
			}
			tasks[tlaID] = tlaTask{
				Exists:     true,
				Status:     j.Status,
				Closed:     j.Closed,
				Round:      rec.clampRound(j.Round),
				Owner:      "none",
				OwnerEpoch: 0,
				Pane:       pName,
				PaneEpoch:  pEp,
				LeaseState: l.State,
				Reused:     false,
				Parent:     "none",
				Root:       "none",
				Depth:      1,
				SubDepth:   0,
				TreeMax:    1,
			}
			continue
		}
		owner := "none"
		if m, ok := rec.ownerMap[l.Owner]; ok {
			owner = m
		}
		pane := "none"
		if m, ok := rec.paneMap[l.Pane]; ok {
			pane = m
		}
		parent := "none"
		if m, ok := rec.leaseMap[l.Parent]; ok {
			parent = m
		}
		root := "none"
		if m, ok := rec.leaseMap[rootOf(l)]; ok {
			root = m
		}
		tasks[tlaID] = tlaTask{
			Exists:     true,
			Status:     j.Status,
			Closed:     j.Closed,
			Round:      rec.clampRound(j.Round),
			Owner:      owner,
			OwnerEpoch: rec.epochOfCore[l.OwnerRef["core_id"]],
			Pane:       pane,
			PaneEpoch:  rec.epochOfCore[l.Ref["core_id"]],
			LeaseState: l.State,
			Reused:     !j.Owned,
			Parent:     parent,
			Root:       root,
			Depth:      l.Depth,
			SubDepth:   l.SubDepth,
			TreeMax:    l.TreeMax,
		}
	}

	scopes := map[string]tlaScope{"s1": emptyTLAScope("none")}
	for realID, tlaID := range rec.scopeMap {
		s := d.Scopes[realID]
		if s == nil {
			continue
		}
		if s.Lease == "" {
			st := "ended"
			var best *Lease
			for _, l := range d.Leases {
				if l.Scope == realID && (best == nil || l.Ended >= best.Ended) {
					best = l
				}
			}
			if best != nil && (best.State == "exited" || best.State == "lost" || best.State == "ended") {
				st = best.State
			}
			scopes[tlaID] = emptyTLAScope(st)
			continue
		}
		l := d.Leases[s.Lease]
		owner := rec.ownerMap[l.Owner]
		pane := rec.paneMap[l.Pane]
		parent := "none"
		if m, ok := rec.leaseMap[l.Parent]; ok {
			parent = m
		}
		root := tlaID
		if m, ok := rec.leaseMap[rootOf(l)]; ok {
			root = m
		}
		scopes[tlaID] = tlaScope{
			State:      l.State,
			Owner:      owner,
			OwnerEpoch: rec.epochOfCore[l.OwnerRef["core_id"]],
			Pane:       pane,
			PaneEpoch:  rec.epochOfCore[l.Ref["core_id"]],
			Parent:     parent,
			Root:       root,
			Depth:      l.Depth,
			SubDepth:   l.SubDepth,
			TreeMax:    l.TreeMax,
		}
	}

	rec.obs = append(rec.obs, tlaObservation{
		Action: action,
		State: map[string]any{
			"serverEpoch": rec.epoch,
			"paneLive":    map[string]bool{"p1": live},
			"paneHarness": map[string]string{"p1": harness},
			"created":     created,
			"tasks":       tasks,
			"scopes":      scopes,
		},
	})
}

func (rec *taskTraceRecorder) check(name string) {
	rec.t.Helper()
	bin, err := exec.LookPath("everystate")
	if err != nil {
		if os.Getenv("TERMCTL_FORMAL_STRICT") == "1" {
			rec.t.Fatalf("everystate not found in PATH with TERMCTL_FORMAL_STRICT=1: %v", err)
		}
		rec.t.Skipf("everystate not installed: %v", err)
	}
	dir := rec.t.TempDir()
	tracePath := filepath.Join(dir, name+".jsonl")
	f, err := os.Create(tracePath)
	if err != nil {
		rec.t.Fatal(err)
	}
	enc := json.NewEncoder(f)
	for _, ob := range rec.obs {
		if err := enc.Encode(ob); err != nil {
			f.Close()
			rec.t.Fatal(err)
		}
	}
	if err := f.Close(); err != nil {
		rec.t.Fatal(err)
	}
	specPath := filepath.Join("..", "..", "formal", "tla", "TaskTreeLifecycle.tla")
	cfgPath := filepath.Join("..", "..", "formal", "tla", "TaskTreeLifecycle.cfg")
	cmd := exec.Command(bin, "conform", "-config", cfgPath, "-trace", tracePath, specPath)
	out, err := cmd.CombinedOutput()
	if err != nil {
		rec.t.Fatalf("everystate conform failed for %s: %v\noutput:\n%s", name, err, string(out))
	}
}

func newConformanceRig(t *testing.T) (*rig, *term.Pane, *term.Pane, *term.Pane) {
	t.Helper()
	t.Setenv("TERMCTL_MAX_DEPTH", "2")
	t.Setenv("TERMCTL_MAX_TASKS", "1")
	r := newRig(t)
	r.b.Ref = map[string]string{"core_id": "epoch-1"}
	r.tasks.SenderRef = map[string]string{"core_id": "epoch-1"}
	o1 := r.owner
	o2 := termtest.MakePane(2, "o2", "", "~/w/b", "omp")
	p1 := termtest.MakePane(10, "worker-p1", "", "~/w/x", "claude")
	r.b.Panes = append(r.b.Panes, o2, p1)
	r.b.State[o2.ID] = &termtest.Screen{Log: []string{"idle"}}
	r.b.State[p1.ID] = &termtest.Screen{Log: []string{"idle"}}
	return r, o1, o2, p1
}

func asOwnerRef(r *rig, o *term.Pane, core string) *Tasks {
	at := r.as(o)
	at.SenderRef = map[string]string{"core_id": core}
	return at
}

func TestFormalTaskConformance_LifecycleAdoptAndScopes(t *testing.T) {
	r, o1, o2, p1 := newConformanceRig(t)
	rec := newTaskTraceRecorder(t, r, o1, o2, p1)
	rec.snap("")

	asO1 := asOwnerRef(r, o1, "epoch-1")
	asO2 := asOwnerRef(r, o2, "epoch-1")

	// 1. TaskNew (t1 reused on p1 with Owned=false so pane stays mapped to p1)
	t1, err := r.new(t, asO1, NewOpts{Title: "t1", Harness: "claude", Cwd: "~/w/x", Command: "fake", Timeout: 10, Reuse: p1.ID, SubDepth: 1, TreeMax: 2})
	if err != nil {
		t.Fatal(err)
	}
	rec.taskMap[t1.ID] = "t1"
	rec.leaseMap[r.data().Jobs[t1.ID].Lease] = "t1"
	rec.snap("TaskNew")

	// 2. TaskDone -> ready
	r.done(t, t1, "ok", "round 1 done")
	rec.snap("TaskDone")

	// 3. TaskSend -> running (round advances 1 -> 2)
	if err := asO1.Send(t1.ID, "round 2", false); err != nil {
		t.Fatal(err)
	}
	rec.snap("TaskSend")

	// 4. WorkerExit -> pane shell
	r.pane(t1).Process = "zsh"
	rec.snap("WorkerExit")

	// 5. Reconcile -> exited
	if err := asO1.Reconcile(); err != nil {
		t.Fatal(err)
	}
	rec.snap("Reconcile")

	// 6. TaskAdopt (reopen exited task by o2 with force=true)
	r.pane(t1).Process = "claude"
	if _, err := asO2.Adopt(t1.ID, true); err != nil {
		t.Fatal(err)
	}
	rec.snap("TaskAdopt")

	// 7. TaskDone -> ready
	r.done(t, t1, "ok", "round 2 done")
	rec.snap("TaskDone")

	// 8. TaskAccept -> done
	if _, err := asO2.Accept(t1.ID, false); err != nil {
		t.Fatal(err)
	}
	rec.snap("TaskAccept")

	// 9. ScopeAttach by o1 (ends settled t1 lease, binds s1 on p1)
	sv1, _, err := asO1.Attach(AttachOpts{Target: p1.ID, Name: "svc", SubDepth: 1, HasSubDepth: true, TreeMax: 2, HasTreeMax: true})
	if err != nil {
		t.Fatal(err)
	}
	rec.scopeMap[sv1.ID] = "s1"
	rec.leaseMap[sv1.Lease] = "s1"
	rec.snap("ScopeAttach")

	// 10. ScopeAttach --force takeover by o2
	if _, _, err := asO2.Attach(AttachOpts{Target: p1.ID, Name: "svc", SubDepth: 0, HasSubDepth: true, TreeMax: 2, HasTreeMax: true, Force: true}); err != nil {
		t.Fatal(err)
	}
	rec.snap("ScopeAttach")

	// 11. ScopeDetach by o2
	if _, err := asO2.Detach(DetachOpts{Target: sv1.ID}); err != nil {
		t.Fatal(err)
	}
	rec.snap("ScopeDetach")

	// 12. TaskClose t1 (leaves reused pane open)
	if _, err := asO2.Close(t1.ID, false); err != nil {
		t.Fatal(err)
	}
	rec.snap("TaskClose")

	rec.check("lifecycle_adopt_scopes")
}

func TestFormalTaskConformance_FreshSpawnAndClose(t *testing.T) {
	t.Setenv("TERMCTL_MAX_DEPTH", "2")
	t.Setenv("TERMCTL_MAX_TASKS", "1")
	r := newRig(t)
	r.b.Ref = map[string]string{"core_id": "epoch-1"}
	r.tasks.SenderRef = map[string]string{"core_id": "epoch-1"}
	o1 := r.owner
	o2 := termtest.MakePane(2, "o2", "", "~/w/b", "omp")
	r.b.Panes = append(r.b.Panes, o2)
	r.b.State[o2.ID] = &termtest.Screen{Log: []string{"idle"}}

	asO1 := asOwnerRef(r, o1, "epoch-1")
	t1 := r.mustNew(t, asO1, NewOpts{Title: "fresh", SubDepth: 1, TreeMax: 2})
	p1 := r.pane(t1)
	if p1 == nil {
		t.Fatal("expected fresh spawned pane")
	}

	// Build recorder pointing p1 at the freshly created pane (initial state before t1 is recorded as an unlogged step).
	rec := newTaskTraceRecorder(t, r, o1, o2, p1)
	rec.taskMap[t1.ID] = "t1"
	rec.leaseMap[r.data().Jobs[t1.ID].Lease] = "t1"
	rec.snap("TaskNew")

	d := r.data()
	if cp := d.Created[p1.ID]; cp == nil || cp.ForLease != r.data().Jobs[t1.ID].Lease {
		t.Fatalf("expected CreatedPane record for fresh task lease, got %+v", cp)
	}

	// Worker reports ready, owner accepts, then closes (deleting CreatedPane and closing p1).
	r.done(t, t1, "ok", "finished")
	rec.snap("TaskDone")

	if _, err := asO1.Accept(t1.ID, false); err != nil {
		t.Fatal(err)
	}
	rec.snap("TaskAccept")

	if _, err := asO1.Close(t1.ID, false); err != nil {
		t.Fatal(err)
	}
	rec.snap("TaskClose")

	if d := r.data(); d.Created[p1.ID] != nil {
		t.Fatalf("expected CreatedPane deleted on fresh task close, got %+v", d.Created[p1.ID])
	}
	rec.check("fresh_spawn_and_close")
}

func TestFormalTaskConformance_ServerRestartEpochIsolation(t *testing.T) {
	r, o1, o2, p1 := newConformanceRig(t)
	rec := newTaskTraceRecorder(t, r, o1, o2, p1)
	rec.snap("")

	asO1 := asOwnerRef(r, o1, "epoch-1")

	// 1. TaskNew (t1 on epoch-1, pane p1)
	t1, err := r.new(t, asO1, NewOpts{Title: "ep1", Harness: "claude", Cwd: "~/w/x", Command: "fake", Timeout: 10, Reuse: p1.ID, SubDepth: 1, TreeMax: 2})
	if err != nil {
		t.Fatal(err)
	}
	rec.taskMap[t1.ID] = "t1"
	rec.leaseMap[r.data().Jobs[t1.ID].Lease] = "t1"
	rec.snap("TaskNew")

	// 2. ServerRestart -> epoch-2 reusing pane ID p1
	r.b.Ref = map[string]string{"core_id": "epoch-2"}
	rec.epoch = 2
	rec.snap("ServerRestart")

	// Direct pre-Reconcile check: holdsTask MUST ignore epoch-1 task when queried under epoch-2.
	if holdsTask(r.data(), p1.ID, map[string]string{"core_id": "epoch-2"}) {
		t.Fatalf("holdsTask blocked epoch-2 pane %s due to epoch-1 open task before Reconcile", p1.ID)
	}
	if !holdsTask(r.data(), p1.ID, map[string]string{"core_id": "epoch-1"}) {
		t.Fatalf("holdsTask failed to detect live epoch-1 open task on pane %s", p1.ID)
	}

	// 3. Reconcile -> t1 marked lost due to epoch mismatch
	asO1Ep2 := asOwnerRef(r, o1, "epoch-2")
	if err := asO1Ep2.Reconcile(); err != nil {
		t.Fatal(err)
	}
	rec.snap("Reconcile")

	// 4. TaskNew (t2 on epoch-2 reusing same pane ID p1)
	t2, err := r.new(t, asO1Ep2, NewOpts{Title: "ep2", Harness: "claude", Cwd: "~/w/x", Command: "fake", Timeout: 10, Reuse: p1.ID, SubDepth: 0, TreeMax: 2})
	if err != nil {
		t.Fatal(err)
	}
	rec.taskMap[t2.ID] = "t2"
	rec.leaseMap[r.data().Jobs[t2.ID].Lease] = "t2"
	rec.snap("TaskNew")

	rec.check("server_restart_epoch_isolation")
}
