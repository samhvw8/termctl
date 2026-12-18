package harness

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/samhvw8/termctl/internal/term"
	"github.com/samhvw8/termctl/internal/termtest"
)

type rig struct {
	owner, other *term.Pane
	b            *termtest.Fake
	clock        *termtest.Clock
	reg          *Registry
	tasks        *Tasks
	dir          string
}

func newRig(t *testing.T) *rig {
	owner := termtest.MakePane(9, "owner", "", "~/w/o", "omp") // a calibrated lead: dialog notices are typed to it
	other := termtest.MakePane(1, "", "other", "~/w/x", "")
	b := termtest.New([]*term.Pane{other, owner}, owner)
	dir := t.TempDir()
	r := &rig{owner: owner, other: other, b: b, clock: &termtest.Clock{T: 1000}, reg: NewRegistry(filepath.Join(dir, "state")), dir: dir}
	r.tasks = r.as(owner)
	return r
}

func (r *rig) as(p *term.Pane) *Tasks {
	return &Tasks{Reg: r.reg, Backend: r.b, Sender: p, Clock: r.clock, Factory: func(string, map[string]string) (term.Backend, error) { return r.b, nil }}
}

func (r *rig) new(t *testing.T, ts *Tasks, o NewOpts) (*Task, error) {
	t.Helper()
	if o.Title == "" {
		o.Title = "job"
	}
	if o.Brief == "" && o.BriefFile == "" {
		o.Brief = "do the thing"
	}
	if o.Cwd == "" {
		o.Cwd = "/w"
	}
	if o.Command == "" {
		o.Command = "fake-cmd"
	}
	if o.Harness == "" {
		o.Harness = "generic"
	}
	if o.Timeout == 0 {
		o.Timeout = 60
	}
	if ts == nil {
		ts = r.tasks
	}
	return ts.New(o)
}

func (r *rig) mustNew(t *testing.T, ts *Tasks, o NewOpts) *Task {
	t.Helper()
	x, err := r.new(t, ts, o)
	if err != nil {
		t.Fatal(err)
	}
	return x
}

func (r *rig) pane(x *Task) *term.Pane {
	for _, p := range r.b.Panes {
		if p.ID == x.Pane {
			return p
		}
	}
	return nil
}

func (r *rig) get(t *testing.T, id string) *Task {
	t.Helper()
	x, err := r.tasks.Get(id)
	if err != nil {
		t.Fatal(err)
	}
	return x
}

func (r *rig) done(t *testing.T, x *Task, status, summary string) *Task {
	t.Helper()
	d, err := r.as(r.pane(x)).Done(x.ID, status, summary, "")
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func (r *rig) data() *Data {
	d, err := r.reg.Read()
	if err != nil {
		panic(err)
	}
	return d
}

func TestNewSpawnsAndSubmitsBriefWithFooter(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	x := r.mustNew(t, nil, NewOpts{Title: "write docs"})
	if x.Status != "running" || x.Owner != r.owner.ID || x.Depth != 1 {
		t.Fatalf("%+v", x)
	}
	if r.b.Events[0].Kind != "spawn" || !strings.HasPrefix(r.b.Events[0].Text, "fake-cmd; s=$?;") {
		t.Fatal(r.b.Events[0])
	}
	line := r.b.Texts(x.Pane)[0]
	if !strings.HasPrefix(line, "task "+x.ID+": do the thing") || !strings.HasSuffix(line, " — "+SenderTag(r.owner.Address())) ||
		!strings.Contains(line, "harness-ops task done "+x.ID+" --status ok|failed|blocked") || strings.Contains(line, "\n") {
		t.Fatal(line)
	}
	if r.pane(x).Label != x.ID || r.data().Created[x.Pane] == nil {
		t.Fatal("label or pane record missing")
	}
	if b, _ := os.ReadFile(x.Brief); !strings.Contains(string(b), "do the thing") {
		t.Fatal(string(b))
	}
}

func TestLongBriefGoesThroughItsFile(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	x := r.mustNew(t, nil, NewOpts{Brief: "line one\nline two"})
	line := r.b.Texts(x.Pane)[0]
	if !strings.Contains(line, x.Brief) || strings.Contains(line, "line two") || !strings.Contains(line, "task done") {
		t.Fatal(line)
	}
	b, _ := os.ReadFile(x.Brief)
	if !strings.Contains(string(b), "line two") || !strings.Contains(string(b), "task done") {
		t.Fatal(string(b))
	}
}

func TestNewUsage(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	_, err := r.tasks.New(NewOpts{Harness: "generic", Title: "x", Cwd: "/w", Command: "c"})
	wantCode(t, err, 2)
	_, err = r.tasks.New(NewOpts{Harness: "generic", Title: "x", Cwd: "/w", Command: "c", Brief: "a", BriefFile: "b"})
	wantCode(t, err, 2)
	_, err = r.new(t, r.as(nil), NewOpts{})
	wantCode(t, err, 2)
}

func TestMaxRunningTasksPerOwner(t *testing.T) {
	r := newRig(t)
	for i := 0; i < 6; i++ {
		r.mustNew(t, nil, NewOpts{})
	}
	before := len(r.b.Spawned)
	_, err := r.new(t, nil, NewOpts{})
	wantCode(t, err, 6)
	if len(r.b.Spawned) != before || !strings.Contains(err.Error(), "6") {
		t.Fatal(err)
	}
	r.mustNew(t, nil, NewOpts{MaxTasks: 7})
	t.Setenv("TERMCTL_MAX_TASKS", "8")
	r.mustNew(t, nil, NewOpts{})
}

func TestFinishedTasksFreeTheirSlot(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	var first *Task
	for i := 0; i < 6; i++ {
		x := r.mustNew(t, nil, NewOpts{})
		if i == 0 {
			first = x
		}
	}
	r.done(t, first, "ok", "fine")
	r.mustNew(t, nil, NewOpts{})
}

// TERMCTL_MAX_DEPTH (default 4) is a hard ceiling on total depth: a --sub-depth that would pass it is refused.
func TestDepthLimit(t *testing.T) {
	r := newRig(t)
	t1 := r.mustNew(t, nil, NewOpts{SubDepth: 3})
	t2 := r.mustNew(t, r.as(r.pane(t1)), NewOpts{SubDepth: 2})
	t3 := r.mustNew(t, r.as(r.pane(t2)), NewOpts{SubDepth: 1})
	t4 := r.mustNew(t, r.as(r.pane(t3)), NewOpts{})
	if t1.Depth != 1 || t2.Depth != 2 || t3.Depth != 3 || t4.Depth != 4 {
		t.Fatal(t1.Depth, t2.Depth, t3.Depth, t4.Depth)
	}
	_, err := r.new(t, nil, NewOpts{SubDepth: 4}) // depth 1 + 4 levels below = 5
	wantCode(t, err, 6)
	if !strings.Contains(err.Error(), "limit 4") {
		t.Fatal(err)
	}
	t.Setenv("TERMCTL_MAX_DEPTH", "2")
	_, err = r.new(t, nil, NewOpts{SubDepth: 2})
	wantCode(t, err, 6)
	_, err = r.new(t, r.as(r.pane(t2)), NewOpts{}) // depth 3 under a ceiling of 2
	wantCode(t, err, 6)
	if !strings.Contains(err.Error(), "depth") {
		t.Fatal(err)
	}
}

func TestFailedSpawnReleasesTheSlot(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.b.FailSpawn = true
	_, err := r.new(t, nil, NewOpts{})
	wantCode(t, err, 1)
	r.b.FailSpawn = false
	all, _ := r.tasks.Ls(false)
	if len(all) != 1 || all[0].Status != "failed" || !strings.Contains(all[0].Summary, "spawn") {
		t.Fatalf("%+v", all)
	}
}

func TestHarnessNotReadyMarksFailedAndKeepsPaneClosable(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.tasks.spawnHook = func(p *term.Pane) { r.b.State[p.ID].Busy = 1 << 30 } // its prompt never appears
	_, err := r.new(t, nil, NewOpts{Timeout: 5})
	wantCode(t, err, 5)
	all, _ := r.tasks.Ls(false)
	if all[0].Status != "failed" || r.data().Created[all[0].Pane] == nil {
		t.Fatalf("%+v", all[0])
	}
}

// A harness that waits on a prompt at startup (Claude Code's or agy's "trust this folder") never gets idle by
// itself: task new fails within seconds, not after its 120 s timeout, keeps the pane, and names the way on.
// The prompt is the user's decision, so nothing answers it. Real screen: the journal of 2026-11-18.
func TestStartupPromptFailsFastAndThePaneCanBeReused(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	var pane *term.Pane
	r.tasks.spawnHook = func(p *term.Pane) {
		pane = p
		r.b.State[p.ID].Busy = 1 << 30 // no input line while it asks
		r.b.Natives[p.ID] = "waiting: trust this folder"
	}
	start := r.clock.T
	_, err := r.new(t, nil, NewOpts{}) // the default 120 s timeout
	wantCode(t, err, 5)
	if !strings.Contains(err.Error(), "trust this folder") || !strings.Contains(err.Error(), "--reuse") {
		t.Fatal(err)
	}
	if took := r.clock.T - start; took > 10 {
		t.Fatalf("took %gs", took)
	}
	all, _ := r.tasks.Ls(false)
	if all[0].Status != "failed" || r.data().Created[pane.ID] == nil {
		t.Fatalf("%+v", all[0])
	}
	r.b.State[pane.ID].Busy = 0 // the user answered: the harness is at its input line
	delete(r.b.Natives, pane.ID)
	x, err := r.new(t, nil, NewOpts{Reuse: pane.ID})
	if err != nil || x.Pane != pane.ID || x.Status != "running" {
		t.Fatalf("%+v %v", x, err)
	}
}

// iTerm2 reported agy "waiting" (Sign in required) for over 2 s while its input line was already on screen,
// and task new failed with exit 5 (2026-11-19). A native "waiting" counts as a startup prompt only when the
// profile finds no input line; the harness at its input line is idle.
func TestNativeWaitingBesideAnInputLineIsNoStartupPrompt(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.tasks.spawnHook = func(p *term.Pane) { r.b.Natives[p.ID] = "waiting: Sign in required" } // its input line is drawn
	x, err := r.new(t, nil, NewOpts{Harness: "claude"})
	if err != nil || x.Status != "running" {
		t.Fatalf("%+v %v", x, err)
	}
	if got := startupPrompt("waiting: Sign in required", []string{strings.Repeat("─", 40), "❯ ", strings.Repeat("─", 40)}, Profiles["claude"]); got != "" {
		t.Fatalf("a visible input line read as a startup prompt: %q", got)
	}
}

// tmux and Rex report no status: the prompt on the screen is enough.
func TestStartupTrustPromptOnTheScreenAlone(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.tasks.spawnHook = func(p *term.Pane) {
		r.b.State[p.ID].Log = []string{" Security guide", "", " ❯ No, exit", "   Yes, I trust this folder", "", " Enter to confirm · Esc to cancel"}
	}
	start := r.clock.T
	_, err := r.new(t, nil, NewOpts{})
	wantCode(t, err, 5)
	if !strings.Contains(err.Error(), "trust this folder") || r.clock.T-start > 10 {
		t.Fatalf("%gs: %v", r.clock.T-start, err)
	}
}

// A harness with no calibrated input reader may draw an input line the generic reader does not know. The
// terminal's own idle report, held for the profile's stable time, stands in for it; a calibrated profile
// still needs its input line.
func TestUncalibratedHarnessIsReadyOnASustainedNativeIdle(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.tasks.spawnHook = func(p *term.Pane) {
		r.b.State[p.ID].Busy = 1 << 30 // a screen with no input line the generic reader knows
		r.b.Natives[p.ID] = "idle"
	}
	start := r.clock.T
	if _, err := r.new(t, nil, NewOpts{}); err != nil || r.clock.T-start > 10 {
		t.Fatalf("%gs: %v", r.clock.T-start, err)
	}
	r2 := newRig(t)
	r2.tasks.spawnHook = func(p *term.Pane) {
		r2.b.State[p.ID].Busy = 1 << 30
		r2.b.Natives[p.ID] = "idle"
	}
	_, err := r2.new(t, nil, NewOpts{Harness: "claude", Timeout: 5})
	wantCode(t, err, 5)
}

func TestDoneSetsStatus(t *testing.T) {
	t.Parallel()
	for reported, stored := range map[string]string{"ok": "ready", "failed": "failed", "blocked": "blocked"} {
		r := newRig(t)
		x := r.mustNew(t, nil, NewOpts{})
		d := r.done(t, x, reported, "result text")
		if d.Status != stored || d.Summary != "result text" || d.Ended == 0 {
			t.Fatalf("%+v", d)
		}
		if r.b.Has("close", x.Pane) {
			t.Fatal("task done must leave the session open")
		}
	}
}

func TestDoneTwiceIsRefused(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	x := r.mustNew(t, nil, NewOpts{})
	w := r.as(r.pane(x))
	if _, err := w.Done(x.ID, "ok", "a", ""); err != nil {
		t.Fatal(err)
	}
	_, err := w.Done(x.ID, "ok", "b", "")
	wantCode(t, err, 2)
	if r.get(t, x.ID).Summary != "a" {
		t.Fatal()
	}
}

func TestBlockedCanFinish(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	x := r.mustNew(t, nil, NewOpts{})
	w := r.as(r.pane(x))
	w.Done(x.ID, "blocked", "need input", "")
	if d, err := w.Done(x.ID, "ok", "did it", ""); err != nil || d.Status != "ready" {
		t.Fatal(d, err)
	}
}

func TestDoneUsage(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	x := r.mustNew(t, nil, NewOpts{})
	w := r.as(r.pane(x))
	_, err := w.Done(x.ID, "ok", "", "")
	wantCode(t, err, 2)
	_, err = w.Done(x.ID, "maybe", "x", "")
	wantCode(t, err, 2)
	f := filepath.Join(t.TempDir(), "s.txt")
	os.WriteFile(f, []byte("from file\n"), 0o644)
	if d, err := w.Done(x.ID, "ok", "", f); err != nil || d.Summary != "from file" {
		t.Fatal(d, err)
	}
}

func TestUnrelatedPaneCannotReport(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	x := r.mustNew(t, nil, NewOpts{})
	_, err := r.as(r.other).Done(x.ID, "ok", "not mine", "")
	wantCode(t, err, 2)
	if r.get(t, x.ID).Status != "running" {
		t.Fatal()
	}
}

func TestIDPrefixAndUnknown(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	x := r.mustNew(t, nil, NewOpts{})
	if r.get(t, x.ID[:4]).ID != x.ID {
		t.Fatal()
	}
	_, err := r.tasks.Get("zzzzzz")
	wantCode(t, err, 2)
}

func TestSend(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	x := r.mustNew(t, nil, NewOpts{})
	if err := r.tasks.Send(x.ID, "one more thing", false); err != nil {
		t.Fatal(err)
	}
	if !termtest.Contains(r.b.Texts(x.Pane), "one more thing") {
		t.Fatal(r.b.Texts(x.Pane))
	}
	r.b.State[x.Pane].Input = "half"
	wantCode(t, r.tasks.Send(x.ID, "x", false), 4)
}

func TestSendReopensAFinishedTask(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	x := r.mustNew(t, nil, NewOpts{})
	r.done(t, x, "blocked", "stuck")
	if err := r.tasks.Send(x.ID, "here is the answer", false); err != nil {
		t.Fatal(err)
	}
	if g := r.get(t, x.ID); g.Status != "running" || g.Ended != 0 || g.Round != 2 {
		t.Fatalf("%+v", g)
	}
}

func TestSendToLostTaskRefused(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	x := r.mustNew(t, nil, NewOpts{})
	r.b.Close(r.pane(x))
	wantCode(t, r.tasks.Send(x.ID, "hello?", false), 2)
}

func TestGonePaneBecomesLost(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	x := r.mustNew(t, nil, NewOpts{})
	r.b.Close(r.pane(x))
	if r.get(t, x.ID).Status != "lost" || r.data().TaskView(x.ID).Status != "lost" {
		t.Fatal()
	}
}

func TestBackendFailureIsNotLost(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	x := r.mustNew(t, nil, NewOpts{})
	r.b.FailList = true
	if r.get(t, x.ID).Status != "running" {
		t.Fatal()
	}
}

func TestRestartedServerMeansLost(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	x := r.mustNew(t, nil, NewOpts{})
	r.reg.Update(func(d *Data) error { taskLease(d, x.ID).Ref = map[string]string{"pid": "111"}; return nil })
	r.b.Ref = map[string]string{"pid": "222"}
	if r.get(t, x.ID).Status != "lost" {
		t.Fatal()
	}
}

func TestAcceptedTaskIsNotReconciled(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	x := r.mustNew(t, nil, NewOpts{})
	r.done(t, x, "ok", "x")
	r.tasks.Accept(x.ID, false)
	r.b.Close(r.pane(x))
	if r.get(t, x.ID).Status != "done" {
		t.Fatal()
	}
}

func TestReadyTaskWithGonePaneIsLost(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	x := r.mustNew(t, nil, NewOpts{})
	r.done(t, x, "ok", "x")
	r.b.Close(r.pane(x))
	if g := r.get(t, x.ID); g.Status != "lost" || g.Summary != "x" {
		t.Fatalf("%+v", g)
	}
}

func TestStaleReservationBecomesLost(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.reg.Update(func(d *Data) error {
		seedTask(d, &Task{ID: "tabc", Status: "running", Owner: r.owner.ID, Started: r.clock.T})
		return nil
	})
	if r.get(t, "tabc").Status != "running" {
		t.Fatal()
	}
	r.clock.T += 601
	if r.get(t, "tabc").Status != "lost" {
		t.Fatal()
	}
}

func TestDoneNotifiesOwner(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	x := r.mustNew(t, nil, NewOpts{})
	r.done(t, x, "ok", "all good")
	texts := r.b.Texts(r.owner.ID)
	if len(texts) != 1 || !strings.HasSuffix(texts[0], " — "+x.Pane+" via harness-ops") || !strings.Contains(texts[0], "RE: task "+x.ID) || !strings.Contains(texts[0], "all good") {
		t.Fatal(texts)
	}
	if r.get(t, x.ID).Notify != "delivered" || len(r.data().Notices) != 0 {
		t.Fatal()
	}
}

func TestDraftOnOwnerKeepsNotificationPending(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	x := r.mustNew(t, nil, NewOpts{})
	r.b.State[r.owner.ID].Input = "owner typing"
	start := r.clock.T
	d := r.done(t, x, "ok", "finished")
	if len(r.b.Texts(r.owner.ID)) != 0 || r.b.State[r.owner.ID].Input != "owner typing" {
		t.Fatal("joined the draft")
	}
	if d.Notify != "pending" || d.Status != "ready" || len(r.data().Notices) != 1 {
		t.Fatalf("%+v", d)
	}
	if e := r.clock.T - start; e <= 0 || e > 15 {
		t.Fatal(e)
	}
	all, _ := r.tasks.Ls(false)
	if all[0].Summary != "finished" {
		t.Fatal()
	}
}

func TestPendingDeliveredOnceTheDraftIsGone(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	x := r.mustNew(t, nil, NewOpts{})
	st := r.b.State[r.owner.ID]
	st.Input = "owner typing"
	r.done(t, x, "ok", "finished")
	st.Input = ""
	if n, _ := r.tasks.FlushPending(); n != 1 {
		t.Fatal(n)
	}
	if n, _ := r.tasks.FlushPending(); n != 0 {
		t.Fatal(n)
	}
	if len(r.b.Texts(r.owner.ID)) != 1 || r.get(t, x.ID).Notify != "delivered" {
		t.Fatal(r.b.Texts(r.owner.ID))
	}
}

func TestClaimedNotificationIsNotDeliveredTwice(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	x := r.mustNew(t, nil, NewOpts{})
	st := r.b.State[r.owner.ID]
	st.Input = "owner typing"
	r.done(t, x, "ok", "finished")
	st.Input = ""
	r.reg.Update(func(d *Data) error { d.Notices[0].Claimed = r.clock.T; return nil })
	if n, _ := r.tasks.FlushPending(); n != 0 || len(r.b.Texts(r.owner.ID)) != 0 {
		t.Fatal(n)
	}
	r.clock.T += claimTTL + 1 // the claimer crashed
	if n, _ := r.tasks.FlushPending(); n != 1 {
		t.Fatal(n)
	}
}

// slowSend is a send that takes as long as hc send may (term.SendTimeout), during which another
// process flushes the same notices.
type slowSend struct {
	*termtest.Fake
	clock  *termtest.Clock
	during func()
}

func (s *slowSend) SendText(p *term.Pane, text string) error {
	s.clock.T += term.SendTimeout.Seconds()
	if f := s.during; f != nil {
		s.during = nil
		f()
	}
	return s.Fake.SendText(p, text)
}

// A claim outlives the slowest delivery, so a second flusher never takes over a notice still being delivered.
func TestSlowDeliveryIsNotDeliveredTwice(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	x := r.mustNew(t, nil, NewOpts{})
	st := r.b.State[r.owner.ID]
	st.Input = "owner typing"
	r.done(t, x, "ok", "finished")
	st.Input = ""
	slow := &slowSend{Fake: r.b, clock: r.clock}
	first, second := r.as(r.owner), r.as(r.other)
	for _, ts := range []*Tasks{first, second} {
		ts.Backend = slow
		ts.Factory = func(string, map[string]string) (term.Backend, error) { return slow, nil }
	}
	slow.during = func() {
		if n, _ := second.FlushPending(); n != 0 {
			t.Errorf("the second flusher delivered %d notice(s) still being delivered", n)
		}
	}
	if n, _ := first.FlushPending(); n != 1 {
		t.Fatal(n)
	}
	if texts := r.b.Texts(r.owner.ID); len(texts) != 1 {
		t.Fatalf("delivered %d times: %q", len(texts), texts)
	}
}

// claimTTL must exceed the longest a delivery can take while every backend call stays inside its deadline.
func TestClaimOutlastsTheLongestDelivery(t *testing.T) {
	t.Parallel()
	if bound := deliveryBound(); claimTTL <= bound {
		t.Fatalf("claimTTL %gs is not above the longest delivery, %gs", claimTTL, bound)
	}
}

func TestNotificationToGoneOwner(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	x := r.mustNew(t, nil, NewOpts{})
	w := r.as(r.pane(x))
	r.b.Close(r.owner)
	d, _ := w.Done(x.ID, "ok", "x", "")
	if d.Notify != "owner-gone" || d.Status != "ready" || len(r.data().Notices) != 0 {
		t.Fatalf("%+v", d)
	}
}

func TestPendingExpires(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	x := r.mustNew(t, nil, NewOpts{})
	r.b.State[r.owner.ID].Input = "owner typing"
	r.done(t, x, "ok", "x")
	r.clock.T += PendingTTL + 1
	r.tasks.FlushPending()
	if len(r.data().Notices) != 0 || r.get(t, x.ID).Notify != "expired" {
		t.Fatal()
	}
}

func TestLongSummaryUsesTheFileRule(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	x := r.mustNew(t, nil, NewOpts{})
	r.done(t, x, "ok", strings.Repeat("z", 900))
	msg := r.b.Texts(r.owner.ID)[0]
	if !strings.Contains(msg, "read the file") || strings.Contains(msg, strings.Repeat("z", 900)) {
		t.Fatal(msg)
	}
}

func TestLs(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	mine := r.mustNew(t, nil, NewOpts{})
	theirs := r.mustNew(t, r.as(r.other), NewOpts{})
	got, _ := r.tasks.Ls(false)
	if len(got) != 1 || got[0].ID != mine.ID {
		t.Fatalf("%+v", got)
	}
	all, _ := r.tasks.Ls(true)
	if len(all) != 2 {
		t.Fatal(theirs.ID, len(all))
	}
	r.done(t, mine, "ok", "x")
	r.tasks.Accept(mine.ID, true)
	got, _ = r.tasks.Ls(false)
	if len(got) != 0 {
		t.Fatal(got)
	}
}

func TestWait(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	x := r.mustNew(t, nil, NewOpts{})
	w := r.as(r.pane(x))
	r.tasks.sleepHook = func(n int) {
		if n == 3 {
			w.Done(x.ID, "ok", "x", "")
		}
	}
	if g, err := r.tasks.Wait(x.ID, false, 60); err != nil || g.Task.Status != "ready" {
		t.Fatal(g, err)
	}
}

func TestWaitTimesOut(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	x := r.mustNew(t, nil, NewOpts{})
	_, err := r.tasks.Wait(x.ID, false, 10)
	wantCode(t, err, 5)
}

func TestWaitAnyReturnsEachResultOnce(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	a := r.mustNew(t, nil, NewOpts{})
	b := r.mustNew(t, nil, NewOpts{})
	r.done(t, a, "ok", "1")
	r.clock.T++
	r.done(t, b, "failed", "2")
	if g, _ := r.tasks.Wait("", true, 1); g.Task.ID != a.ID {
		t.Fatal(g.Task.ID)
	}
	if g, _ := r.tasks.Wait("", true, 1); g.Task.ID != b.ID {
		t.Fatal(g.Task.ID)
	}
	_, err := r.tasks.Wait("", true, 1)
	wantCode(t, err, 2)
}

func TestWaitAnyTimesOutWhileRunning(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.mustNew(t, nil, NewOpts{})
	_, err := r.tasks.Wait("", true, 5)
	wantCode(t, err, 5)
}

func TestWaitReturnsOnLost(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	x := r.mustNew(t, nil, NewOpts{})
	r.b.Close(r.pane(x))
	if g, _ := r.tasks.Wait(x.ID, false, 10); g.Task.Status != "lost" {
		t.Fatal(g.Task.Status)
	}
}

func TestTaskCloseRules(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	x := r.mustNew(t, nil, NewOpts{})
	_, err := r.tasks.Close(x.ID, false)
	wantCode(t, err, 6)
	if r.b.Has("close", x.Pane) {
		t.Fatal("closed a running task")
	}
	if _, err := r.tasks.Close(x.ID, true); err != nil {
		t.Fatal(err)
	}
	g := r.get(t, x.ID)
	if !r.b.Has("close", x.Pane) || g.Status != "failed" || !g.Closed || !strings.Contains(g.Summary, "closed") {
		t.Fatalf("%+v", g)
	}
}

func TestTaskCloseBeforeAcceptIsRefused(t *testing.T) {
	t.Parallel()
	for _, status := range []string{"ok", "failed", "blocked"} {
		r := newRig(t)
		x := r.mustNew(t, nil, NewOpts{})
		r.done(t, x, status, "x")
		_, err := r.tasks.Close(x.ID, false)
		wantCode(t, err, 6)
		if r.b.Has("close", x.Pane) {
			t.Fatal("closed before accept")
		}
		if _, err := r.tasks.Close(x.ID, true); err != nil || !r.b.Has("close", x.Pane) {
			t.Fatal(err)
		}
		if g := r.get(t, x.ID); !g.Closed || g.Status == "done" {
			t.Fatalf("--force must not accept: %+v", g)
		}
	}
}

func TestCloseAfterAcceptIgnoresBusy(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	x := r.mustNew(t, nil, NewOpts{})
	r.done(t, x, "ok", "x")
	if _, err := r.tasks.Accept(x.ID, false); err != nil {
		t.Fatal(err)
	}
	r.b.Natives[x.Pane] = "working: finishing its turn"
	if _, err := r.tasks.Close(x.ID, false); err != nil {
		t.Fatal(err)
	}
	if !r.b.Has("close", x.Pane) || r.data().Created[x.Pane] != nil {
		t.Fatal()
	}
}

func TestTaskCloseWithPaneAlreadyGone(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	x := r.mustNew(t, nil, NewOpts{})
	r.done(t, x, "ok", "x")
	r.b.Close(r.pane(x))
	if _, kept, err := r.tasks.CloseWithNote(x.ID, false); err != nil || kept != "" { // lost: nothing left to accept
		t.Fatalf("kept=%q err=%v", kept, err)
	}
	if !r.get(t, x.ID).Closed {
		t.Fatal()
	}
}

func TestTaskCloseAfterClosePaneHasNoLeftOpenNote(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	x := r.mustNew(t, nil, NewOpts{})
	r.done(t, x, "ok", "x")
	if _, err := r.tasks.ClosePane(x.Pane, true); err != nil {
		t.Fatal(err)
	}
	if err := r.reg.Update(func(d *Data) error {
		d.Jobs[x.ID].Closed = false // reproduce prior task remaining unclosed after force-close pane
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	_, kept, err := r.tasks.CloseWithNote(x.ID, true)
	if err != nil || kept != "" {
		t.Fatalf("expected empty kept note when pane already closed, got kept=%q err=%v", kept, err)
	}
	entries, _, err := r.tasks.journal().Read(Filter{Task: x.ID})
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.Event == "task.close" && strings.Contains(e.Text, "pane left open") {
			t.Fatalf("unexpected pane-left-open note in journal: %+v", e)
		}
	}
}

func TestTaskCloseNeverClosesSelf(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	x := r.mustNew(t, nil, NewOpts{})
	w := r.pane(x)
	r.done(t, x, "ok", "x")
	_, err := r.as(w).Close(x.ID, true)
	wantCode(t, err, 2)
	if r.b.Has("close", x.Pane) {
		t.Fatal()
	}
}

func TestReuseClearsThenSubmits(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	x := r.mustNew(t, nil, NewOpts{Reuse: "other"})
	typedText := r.b.Texts(r.other.ID)
	if x.Pane != r.other.ID || typedText[0] != "/clear" || !strings.Contains(typedText[1], x.ID) || !strings.Contains(typedText[1], "do the thing") {
		t.Fatal(typedText)
	}
	if len(r.b.Spawned) != 0 {
		t.Fatal("spawned")
	}
}

func TestReuseRefusals(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.b.Natives[r.other.ID] = "working: something"
	_, err := r.new(t, nil, NewOpts{Reuse: "other", Timeout: 5})
	wantCode(t, err, 6)
	all, _ := r.tasks.Ls(false)
	if len(r.b.Texts(r.other.ID)) != 0 || len(all) != 0 {
		t.Fatal(all)
	}
	delete(r.b.Natives, r.other.ID)

	r.b.State[r.other.ID].Input = "someone typing"
	_, err = r.new(t, nil, NewOpts{Reuse: "other"})
	wantCode(t, err, 4)
	r.b.State[r.other.ID].Input = ""

	_, err = r.tasks.New(NewOpts{Harness: "claude", Title: "x", Brief: "y", Cwd: "/w", Reuse: "other"})
	wantCode(t, err, 2)

	_, err = r.new(t, nil, NewOpts{Reuse: "owner"})
	wantCode(t, err, 2)

	x := r.mustNew(t, nil, NewOpts{})
	_, err = r.new(t, nil, NewOpts{Reuse: x.ID})
	wantCode(t, err, 6)
}

func TestClosingAReusedTaskLeavesThePane(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	x := r.mustNew(t, nil, NewOpts{Reuse: "other"})
	r.as(r.other).Done(x.ID, "ok", "x", "")
	if _, err := r.tasks.Close(x.ID, true); err != nil {
		t.Fatal(err)
	}
	if r.b.Has("close", r.other.ID) || !r.get(t, x.ID).Closed {
		t.Fatal()
	}
}

func spawned(t *testing.T, r *rig) *term.Pane {
	p, err := r.tasks.Spawn("generic", "tab", "/w", SpawnOpts{Command: "c", Label: "made", Timeout: 60})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestCloseOwnedIdlePane(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	p := spawned(t, r)
	if r.data().Created[p.ID] == nil {
		t.Fatal("not recorded")
	}
	if _, err := r.tasks.ClosePane("made", false); err != nil {
		t.Fatal(err)
	}
	if !r.b.Has("close", p.ID) || r.data().Created[p.ID] != nil {
		t.Fatal()
	}
}

func TestCloseRefusesUnownedPane(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	_, err := r.tasks.ClosePane("other", false)
	wantCode(t, err, 6)
	if r.b.Has("close", r.other.ID) {
		t.Fatal()
	}
	if _, err := r.tasks.ClosePane("other", true); err != nil || !r.b.Has("close", r.other.ID) {
		t.Fatal(err)
	}
}

func TestCloseRefusesBusyPane(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	p := spawned(t, r)
	r.b.Natives[p.ID] = "working: long job"
	_, err := r.tasks.ClosePane("made", false)
	wantCode(t, err, 6)
	if !strings.Contains(err.Error(), "busy") {
		t.Fatal(err)
	}
	if _, err := r.tasks.ClosePane("made", true); err != nil || !r.b.Has("close", p.ID) {
		t.Fatal(err)
	}
}

func TestCloseRefusesSelfEvenWithForce(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	_, err := r.tasks.ClosePane("owner", true)
	wantCode(t, err, 2)
	if r.b.Has("close", r.owner.ID) {
		t.Fatal()
	}
}

func TestCloseRefusesPaneOfRunningTask(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	x := r.mustNew(t, nil, NewOpts{})
	_, err := r.tasks.ClosePane(x.ID, false)
	wantCode(t, err, 6)
	if !strings.Contains(err.Error(), "task") {
		t.Fatal(err)
	}
}

func TestCloseStaleRecordIsNotOwned(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	p := spawned(t, r)
	r.reg.Update(func(d *Data) error { d.Created[p.ID].Ref = map[string]string{"pid": "111"}; return nil })
	r.b.Ref = map[string]string{"pid": "222"}
	_, err := r.tasks.ClosePane("made", false)
	wantCode(t, err, 6)
}

func TestRegistryFieldNamesAreStable(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.mustNew(t, nil, NewOpts{})
	raw, _ := os.ReadFile(r.reg.Path)
	for _, f := range []string{`"id"`, `"title"`, `"harness"`, `"pane"`, `"owner"`, `"cwd"`, `"brief"`, `"status"`, `"started"`, `"ended"`, `"summary"`, `"depth"`, `"notify"`, `"closed"`, `"owned"`} {
		if !strings.Contains(string(raw), f) {
			t.Error(f)
		}
	}
}

// --- lead-owned lifecycle ------------------------------------------------

func TestAcceptFinishesAReadyTask(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	x := r.mustNew(t, nil, NewOpts{})
	r.done(t, x, "ok", "x")
	g, err := r.tasks.Accept(x.ID, false)
	if err != nil || g.Status != "done" || g.Closed || r.b.Has("close", x.Pane) {
		t.Fatalf("%+v %v", g, err)
	}
}

func TestAcceptClose(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	x := r.mustNew(t, nil, NewOpts{})
	r.done(t, x, "ok", "x")
	g, err := r.tasks.Accept(x.ID, true)
	if err != nil || g.Status != "done" || !g.Closed || !r.b.Has("close", x.Pane) {
		t.Fatalf("%+v %v", g, err)
	}
}

func TestOnlyTheOwnerAccepts(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	x := r.mustNew(t, nil, NewOpts{})
	r.done(t, x, "ok", "x")
	for _, who := range []*term.Pane{r.pane(x), r.other, nil} {
		_, err := r.as(who).Accept(x.ID, false)
		wantCode(t, err, 2)
	}
	if r.get(t, x.ID).Status != "ready" {
		t.Fatal()
	}
}

func TestAcceptNeedsAReadyTask(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	x := r.mustNew(t, nil, NewOpts{})
	_, err := r.tasks.Accept(x.ID, false) // still running
	wantCode(t, err, 2)
	r.done(t, x, "failed", "broke")
	_, err = r.tasks.Accept(x.ID, false)
	wantCode(t, err, 2)
	if r.get(t, x.ID).Status != "failed" {
		t.Fatal("accept must not turn a failure into done")
	}
}

func TestTaskDoneNeverMeansDoneEvenFromTheOwner(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	x := r.mustNew(t, nil, NewOpts{})
	d, err := r.tasks.Done(x.ID, "ok", "owner reports", "")
	if err != nil || d.Status != "ready" {
		t.Fatalf("%+v %v", d, err)
	}
}

func TestFollowUpRounds(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	x := r.mustNew(t, nil, NewOpts{})
	if x.Round != 1 {
		t.Fatal(x.Round)
	}
	w := r.as(r.pane(x))
	w.Done(x.ID, "ok", "first", "")
	if err := r.tasks.Send(x.ID, "reviewer found a bug", false); err != nil {
		t.Fatal(err)
	}
	g := r.get(t, x.ID)
	if g.Status != "running" || g.Round != 2 {
		t.Fatalf("%+v", g)
	}
	if err := r.tasks.Send(x.ID, "and another note", false); err != nil { // still running: same round
		t.Fatal(err)
	}
	if r.get(t, x.ID).Round != 2 {
		t.Fatal("a message during a round must not open a new one")
	}
	if d, err := w.Done(x.ID, "ok", "second", ""); err != nil || d.Status != "ready" || d.Round != 2 || d.Summary != "second" {
		t.Fatalf("%+v %v", d, err)
	}
	notes := r.b.Texts(r.owner.ID)
	if len(notes) != 2 || !strings.Contains(notes[1], "round 2") {
		t.Fatal(notes)
	}
}

func TestFooterExplainsReady(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	x := r.mustNew(t, nil, NewOpts{})
	if !strings.Contains(r.b.Texts(x.Pane)[0], "`task done` tells the lead you are ready; keep this session open.") {
		t.Fatal(r.b.Texts(x.Pane)[0])
	}
}

func TestClosePaneRefusesUnacceptedTask(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	x := r.mustNew(t, nil, NewOpts{})
	r.done(t, x, "ok", "x")
	_, err := r.tasks.ClosePane(x.ID, false)
	wantCode(t, err, 6)
}

func TestReadyTasksFreeARunningSlotButStillHoldThePane(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	x := r.mustNew(t, nil, NewOpts{})
	r.done(t, x, "ok", "x")
	_, err := r.new(t, nil, NewOpts{Reuse: x.ID})
	wantCode(t, err, 6)
}

// --- harness exit --------------------------------------------------------

func TestSpawnKeepsAShellAfterTheHarness(t *testing.T) {
	t.Parallel()
	got := SurvivingCommand("claude --model haiku", "")
	if !strings.HasPrefix(got, "claude --model haiku; s=$?;") || !strings.HasSuffix(got, `exec "${SHELL:-/bin/sh}" -l`) {
		t.Fatal(got)
	}
	hooked := SurvivingCommand("omp", "/x/harness-ops task exited t1")
	if !strings.Contains(hooked, `/x/harness-ops task exited t1 --code "$s"`) {
		t.Fatal(hooked)
	}
}

func TestTaskSpawnCommandLeavesAShell(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	x := r.mustNew(t, nil, NewOpts{})
	if !strings.Contains(r.b.Events[0].Text, "exec") || !strings.Contains(r.b.Events[0].Text, "task exited "+x.ID) {
		t.Fatal(r.b.Events[0].Text)
	}
}

func TestPlainSpawnAlsoLeavesAShell(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	spawned(t, r)
	if !strings.Contains(r.b.Events[0].Text, "exec") {
		t.Fatal(r.b.Events[0].Text)
	}
}

func TestExitedHarnessIsDetectedAndOwnerTold(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	x := r.mustNew(t, nil, NewOpts{})
	r.pane(x).Process = "zsh" // the harness is gone, the shell is what remains
	g := r.get(t, x.ID)
	if g.Status != "exited" || r.b.Has("close", x.Pane) {
		t.Fatalf("%+v", g)
	}
	if _, err := r.tasks.FlushPending(); err != nil {
		t.Fatal(err)
	}
	notes := r.b.Texts(r.owner.ID)
	if len(notes) != 1 || !strings.Contains(notes[0], "exited") || !strings.Contains(notes[0], x.ID) {
		t.Fatal(notes)
	}
	if r.get(t, x.ID).Status != "exited" {
		t.Fatal("exited must not change on a second read")
	}
}

func TestExitedKeepsAReadyWorkersSummary(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	x := r.mustNew(t, nil, NewOpts{})
	p := r.pane(x)
	r.done(t, x, "ok", "the report")
	p.Process = "bash"
	if g := r.get(t, x.ID); g.Status != "exited" || g.Summary != "the report" {
		t.Fatalf("%+v", g)
	}
}

func TestFailedStaysFailedWhenTheHarnessExits(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	x := r.mustNew(t, nil, NewOpts{})
	p := r.pane(x)
	r.done(t, x, "failed", "broke")
	p.Process = "zsh"
	if g := r.get(t, x.ID); g.Status != "failed" {
		t.Fatalf("%+v", g)
	}
}

func TestShellBeforeLaunchIsNotExited(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	x := r.mustNew(t, nil, NewOpts{})
	r.reg.Update(func(d *Data) error { taskLease(d, x.ID).Launched = false; return nil })
	r.pane(x).Process = "zsh" // the login shell, before the harness has started
	if r.get(t, x.ID).Status != "running" {
		t.Fatal()
	}
}

func TestExitHook(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	x := r.mustNew(t, nil, NewOpts{})
	w := r.as(r.pane(x))
	g, err := w.Exited(x.ID, 3)
	if err != nil || g.Status != "exited" || g.ExitCode == nil || *g.ExitCode != 3 || !strings.Contains(g.Summary, "3") {
		t.Fatalf("%+v %v", g, err)
	}
	if !strings.Contains(r.b.Texts(r.owner.ID)[0], "exited") {
		t.Fatal(r.b.Texts(r.owner.ID))
	}
	// A second report, and reconcile, change nothing and tell nobody twice.
	if g2, err := w.Exited(x.ID, 9); err != nil || *g2.ExitCode != 3 {
		t.Fatalf("%+v %v", g2, err)
	}
	if len(r.b.Texts(r.owner.ID)) != 1 {
		t.Fatal(r.b.Texts(r.owner.ID))
	}
}

func TestExitHookFromAnotherPaneIsRefused(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	x := r.mustNew(t, nil, NewOpts{})
	_, err := r.as(r.other).Exited(x.ID, 1)
	wantCode(t, err, 2)
}

func TestExitedAfterAcceptChangesNothing(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	x := r.mustNew(t, nil, NewOpts{})
	w := r.as(r.pane(x))
	r.done(t, x, "ok", "x")
	r.tasks.Accept(x.ID, false)
	if g, err := w.Exited(x.ID, 0); err != nil || g.Status != "done" {
		t.Fatalf("%+v %v", g, err)
	}
}

func TestExitedIgnoresGonePaneAndMarksLost(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	x := r.mustNew(t, nil, NewOpts{})
	kept := r.b.Panes[:0]
	for _, p := range r.b.Panes {
		if p.ID != x.Pane {
			kept = append(kept, p)
		}
	}
	r.b.Panes = kept
	hookTasks := &Tasks{Reg: r.reg, Backend: r.b, Clock: r.clock, Factory: r.tasks.Factory}
	got, err := hookTasks.Exited(x.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "lost" {
		t.Fatalf("expected status lost for already-gone pane, got %+v", got)
	}
}

func TestSendToExitedTaskIsRefused(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	x := r.mustNew(t, nil, NewOpts{})
	r.pane(x).Process = "zsh"
	wantCode(t, r.tasks.Send(x.ID, "hello?", false), 2)
	if len(r.b.Texts(x.Pane)) != 1 { // only the brief: nothing typed into the bare shell
		t.Fatal(r.b.Texts(x.Pane))
	}
}

func TestCloseExitedTaskNeedsForce(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	x := r.mustNew(t, nil, NewOpts{})
	r.pane(x).Process = "zsh"
	r.get(t, x.ID)
	_, err := r.tasks.Close(x.ID, false)
	wantCode(t, err, 6)
	if _, err := r.tasks.Close(x.ID, true); err != nil || !r.b.Has("close", x.Pane) {
		t.Fatal(err)
	}
}

// --- blind review -------------------------------------------------------

func readyTask(t *testing.T, r *rig) *Task {
	x := r.mustNew(t, nil, NewOpts{Brief: "add the widget"})
	r.done(t, x, "ok", "SECRET-WORKER-SUMMARY")
	return r.get(t, x.ID)
}

func TestBlindReviewGetsNoWorkerSummary(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	x := readyTask(t, r)
	rv, err := r.tasks.Review(ReviewOpts{ID: x.ID, Blind: true, Harness: "claude", Model: "haiku", Timeout: 60})
	if err != nil {
		t.Fatal(err)
	}
	if rv.ReviewOf != x.ID || !rv.Blind || rv.ID == x.ID || rv.Pane == x.Pane {
		t.Fatalf("%+v", rv)
	}
	line := r.b.Texts(rv.Pane)[0]
	brief, _ := os.ReadFile(rv.Brief)
	for _, text := range []string{line, string(brief)} {
		if strings.Contains(text, "SECRET-WORKER-SUMMARY") {
			t.Fatal("the reviewer saw the worker's summary: ", text)
		}
	}
	if !strings.Contains(string(brief), "add the widget") {
		t.Fatal("the reviewer needs the requirements: ", string(brief))
	}
	if strings.Contains(string(brief), "task done "+x.ID) {
		t.Fatal("the reviewer must not get the worker's report line: ", string(brief))
	}
}

func TestBlindReviewCommandUsesModelAndReadOnlyMode(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	x := readyTask(t, r)
	r.tasks.Review(ReviewOpts{ID: x.ID, Blind: true, Harness: "claude", Model: "haiku", Timeout: 60})
	var cmd string
	for _, e := range r.b.Events {
		if e.Kind == "spawn" {
			cmd = e.Text
		}
	}
	if !strings.Contains(cmd, "claude --model=haiku") || !strings.Contains(cmd, "--permission-mode dontAsk") || !strings.Contains(cmd, "Bash(harness-ops task done *)") || !strings.Contains(cmd, "--setting-sources project") || !strings.Contains(cmd, "--disallowedTools Edit Write") {
		t.Fatal(cmd)
	}
}

func TestBlindReviewWarnsWithoutReadOnlyMode(t *testing.T) {
	r := newRig(t)
	x := readyTask(t, r)
	var warned string
	old := Warn
	Warn = func(m string) { warned += m }
	defer func() { Warn = old }()
	if _, err := r.tasks.Review(ReviewOpts{ID: x.ID, Blind: true, Harness: "omp", Model: "m", Timeout: 60}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(warned, "read-only") {
		t.Fatal(warned)
	}
}

func TestBlindReviewBriefFile(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	x := readyTask(t, r)
	f := filepath.Join(t.TempDir(), "b.md")
	os.WriteFile(f, []byte("Review only cmd/main.go."), 0o644)
	rv, err := r.tasks.Review(ReviewOpts{ID: x.ID, Blind: true, Harness: "claude", BriefFile: f, Timeout: 60})
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(rv.Brief); !strings.Contains(string(b), "Review only cmd/main.go.") {
		t.Fatal(string(b))
	}
}

func TestReviewUsage(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	x := readyTask(t, r)
	_, err := r.tasks.Review(ReviewOpts{ID: x.ID, Harness: "claude"})
	wantCode(t, err, 2) // non-blind review is task send
	_, err = r.tasks.Review(ReviewOpts{ID: x.ID, Blind: true})
	wantCode(t, err, 2) // needs a harness
	y := r.mustNew(t, nil, NewOpts{})
	_, err = r.tasks.Review(ReviewOpts{ID: y.ID, Blind: true, Harness: "claude"})
	wantCode(t, err, 2) // the worker has not finished
}

func TestReviewerCannotReadTheReviewedTask(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	x := readyTask(t, r)
	rv, _ := r.tasks.Review(ReviewOpts{ID: x.ID, Blind: true, Harness: "claude", Timeout: 60})
	reviewer := r.as(r.pane(rv))
	_, err := reviewer.Show(x.ID)
	wantCode(t, err, 2)
	all, _ := reviewer.Ls(true)
	for _, y := range all {
		if y.ID == x.ID {
			t.Fatal("reviewed task visible to its blind reviewer")
		}
	}
	if g, err := r.tasks.Show(x.ID); err != nil || g.ID != x.ID {
		t.Fatal(g, err)
	}
}

func TestReviewerReportsLikeATask(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	x := readyTask(t, r)
	before := len(r.b.Texts(r.owner.ID))
	rv, _ := r.tasks.Review(ReviewOpts{ID: x.ID, Blind: true, Harness: "claude", Timeout: 60})
	d, err := r.as(r.pane(rv)).Done(rv.ID, "ok", "verdict: pass", "")
	if err != nil || d.Status != "ready" {
		t.Fatalf("%+v %v", d, err)
	}
	notes := r.b.Texts(r.owner.ID)
	if len(notes) != before+1 || !strings.Contains(notes[before], "verdict: pass") {
		t.Fatal(notes)
	}
}

// --- migration ----------------------------------------------------------

const oldRegistry = `{
 "version": 1,
 "tasks": {
  "tcfcdbf": {"id": "tcfcdbf", "title": "job", "harness": "omp", "pane": "fake:50", "ref": {}, "owner": "fake:9", "owner_ref": {},
   "cwd": "/w", "brief": "/b", "status": "running", "started": 1000, "ended": 0, "summary": "", "depth": 1, "notify": "none",
   "closed": false, "owned": true, "seen": false},
  "told": {"id": "told", "title": "old", "harness": "omp", "pane": "", "ref": {}, "owner": "fake:9", "owner_ref": {},
   "cwd": "/w", "brief": "/b", "status": "done", "started": 900, "ended": 950, "summary": "s", "depth": 1, "notify": "delivered",
   "closed": false, "owned": true, "seen": true}
 },
 "panes": {}, "pending": []
}`

func TestOldRegistryMigratesOnRead(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	os.MkdirAll(r.reg.Root, 0o755)
	os.WriteFile(r.reg.Path, []byte(oldRegistry), 0o644)
	worker := termtest.MakePane(50, "tcfcdbf", "", "/w", "omp")
	r.b.Panes = append(r.b.Panes, worker)
	r.b.State[worker.ID] = &termtest.Screen{Log: []string{"x"}}
	d := r.data()
	if d.TaskView("tcfcdbf").Round != 1 || !taskLease(d, "tcfcdbf").Launched || d.Version != registryVersion {
		t.Fatalf("%+v", d.TaskView("tcfcdbf"))
	}
	if r.get(t, "tcfcdbf").Status != "running" {
		t.Fatal("an old running task must stay running")
	}
	// A worker from the old format can report, and an already-finished old task stays closable.
	g, err := r.as(worker).Done("tcfcdbf", "ok", "finished", "")
	if err != nil || g.Status != "ready" {
		t.Fatalf("%+v %v", g, err)
	}
	if _, err := r.tasks.Close("told", false); err != nil {
		t.Fatal(err)
	}
}

func gitDir(t *testing.T, dir string) string {
	t.Helper()
	for _, args := range [][]string{{"init", "-q", dir}, {"-C", dir, "-c", "user.name=t", "-c", "user.email=t@t", "commit", "-q", "--allow-empty", "-m", "i"}} {
		if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %s", args, out)
		}
	}
	return dir
}

// Any folder joins the caller's tab: a worker in another repository splits it too, and the tab of
// someone else's agent in that repository is never joined.
func TestAutoPlacementSplitsTheCallersTab(t *testing.T) {
	r := newRig(t)
	home := t.TempDir()
	repo := gitDir(t, filepath.Join(t.TempDir(), "repo"))
	r.owner.Folder, r.owner.Tab, r.owner.IsSelf = home, "t1", true
	r.other.Folder, r.other.Tab = repo, "t9" // someone else's agent in the repo: never joined
	for i := 0; i < 3; i++ {
		if _, err := r.tasks.Spawn("generic", "auto", repo, SpawnOpts{Command: "fake-cmd", Timeout: 60}); err != nil {
			t.Fatal(err)
		}
	}
	var got []string
	for _, e := range r.b.Events {
		if e.Kind == "spawn" {
			got = append(got, e.Pane)
		}
	}
	w1 := r.b.Spawned[0]
	want := []string{"split@" + r.owner.ID, "split@" + w1, "split@" + r.b.Spawned[1]}
	if strings.Join(got, " ") != strings.Join(want, " ") {
		t.Fatalf("placements %v, want %v", got, want)
	}
}

// Teammates address a task by its ID, so a reused pane gets the task ID as its label too,
// and its pane title updates to the new role. A backend without Titler is skipped silently.
func TestReuseLabelsThePaneWithTheTaskID(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.other.Title = "advisor"
	x := r.mustNew(t, nil, NewOpts{Reuse: r.other.ID, Title: "port", SubDepth: 1})
	if r.other.Label != x.ID {
		t.Fatalf("label %q, want %q", r.other.Label, x.ID)
	}
	if want := "LEAD · " + x.ID + " · port"; r.other.Title != want || !r.b.Has("title", r.other.ID) {
		t.Fatalf("title %q, want %q (events %+v)", r.other.Title, want, r.b.Events)
	}

	r2 := newRig(t)
	r2.tasks.Backend = termtest.Basic{Backend: r2.b}
	r2.other.Title = "advisor"
	y := r2.mustNew(t, nil, NewOpts{Reuse: r2.other.ID, Title: "port"})
	if r2.other.Label != y.ID || r2.other.Title != "advisor" {
		t.Fatalf("Basic reuse: label=%q title=%q", r2.other.Label, r2.other.Title)
	}
}

// downFake is a backend whose server stops answering, as hc's core during a restart: ListPanes says
// nothing, ListLive fails.
type downFake struct {
	*termtest.Fake
	down bool
}

func (f *downFake) ListPanes() ([]*term.Pane, error) {
	if f.down {
		return nil, nil
	}
	return f.Fake.ListPanes()
}

func (f *downFake) ListLive() ([]*term.Pane, error) {
	if f.down {
		return nil, term.BackendErr("the server is not running")
	}
	return f.Fake.ListPanes()
}

// A server that does not answer is unknown, not gone: its tasks are never marked lost (review F10).
func TestReconcileKeepsTasksWhileTheServerDoesNotAnswer(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	x := r.mustNew(t, nil, NewOpts{})
	f := &downFake{Fake: r.b, down: true}
	ts := r.as(r.owner)
	ts.Backend = f
	ts.Factory = func(string, map[string]string) (term.Backend, error) { return f, nil }
	if err := ts.Reconcile(); err != nil {
		t.Fatal(err)
	}
	if g := mustGet(t, r, x.ID); g.Status != "running" {
		t.Fatalf("a task of an unreachable server became %s", g.Status)
	}
}

// Only the task's owner records that its server does not answer. Every process reconciles every task, so
// one that cannot reach the server (another context) set unreachable on, and after unreachableTTL lost, a
// live task it does not own, and two processes flipped the field (round-5 review D4). Any other process,
// the same pane ID on another server too, leaves the task unchanged and warns once.
func TestOnlyTheOwnerRecordsAnUnreachableServer(t *testing.T) {
	r := newRig(t)
	x := r.mustNew(t, nil, NewOpts{})
	f := &downFake{Fake: r.b, down: true}
	as := func(p *term.Pane) *Tasks {
		ts := r.as(p)
		ts.Backend = f
		ts.Factory = func(string, map[string]string) (term.Backend, error) { return f, nil }
		return ts
	}
	var warned []string
	old := Warn
	Warn = func(m string) { warned = append(warned, m) }
	defer func() { Warn = old }()
	unchanged := func(ts *Tasks, who string) {
		t.Helper()
		for i := 0; i < 3; i++ {
			r.clock.T += unreachableTTL
			if err := ts.Reconcile(); err != nil {
				t.Fatal(err)
			}
		}
		if g := r.data().TaskView(x.ID); g.Status != "running" || g.Unreachable != 0 {
			t.Fatalf("%s changed the task: %s, unreachable since %v", who, g.Status, g.Unreachable)
		}
	}
	unchanged(as(r.other), "another pane")
	if len(warned) != 1 || !strings.Contains(warned[0], "cannot check task "+x.ID) {
		t.Fatalf("warned %q", warned)
	}
	r.reg.Update(func(d *Data) error { taskLease(d, x.ID).OwnerRef = map[string]string{"pid": "222"}; return nil })
	unchanged(as(r.owner), "the same pane ID on another server")
	r.reg.Update(func(d *Data) error { taskLease(d, x.ID).OwnerRef = nil; return nil })

	owner := as(r.owner)
	if err := owner.Reconcile(); err != nil || r.data().TaskView(x.ID).Unreachable == 0 {
		t.Fatal("the owner did not record it", err)
	}
	f.down = false // another process reaches the server: the owner's record is the owner's to clear
	if err := as(r.other).Reconcile(); err != nil || r.data().TaskView(x.ID).Unreachable == 0 {
		t.Fatal("another pane cleared the owner's record", err)
	}
	if err := owner.Reconcile(); err != nil || r.data().TaskView(x.ID).Unreachable != 0 {
		t.Fatal("the owner did not clear it", err)
	}
}

// A server that stays unreachable for good is gone: after unreachableTTL its task is lost. Until then
// it stays running, a server that answers again resets the clock, and "cannot check" is warned once per
// change, not on every reconcile (round-3 review N1).
func TestReconcileLosesATaskWhoseServerStaysUnreachable(t *testing.T) {
	r := newRig(t)
	x := r.mustNew(t, nil, NewOpts{})
	f := &downFake{Fake: r.b, down: true}
	ts := r.as(r.owner)
	ts.Backend = f
	ts.Factory = func(string, map[string]string) (term.Backend, error) { return f, nil }
	var warned []string
	old := Warn
	Warn = func(m string) { warned = append(warned, m) }
	defer func() { Warn = old }()
	reconcile := func(after float64) string {
		t.Helper()
		r.clock.T += after
		if err := ts.Reconcile(); err != nil {
			t.Fatal(err)
		}
		return r.data().TaskView(x.ID).Status // not Get: it reconciles through the rig's answering backend
	}
	for i := 0; i < 5; i++ {
		if s := reconcile(60); s != "running" {
			t.Fatalf("lost after %d minutes unreachable", i)
		}
	}
	f.down = false
	if s := reconcile(60); s != "running" || r.data().TaskView(x.ID).Unreachable != 0 {
		t.Fatalf("a server that answers again: %s, unreachable since %v", s, r.data().TaskView(x.ID).Unreachable)
	}
	f.down = true
	if s := reconcile(1); s != "running" {
		t.Fatal(s)
	}
	if s := reconcile(unreachableTTL - 1); s != "running" {
		t.Fatalf("the clock did not restart when the server answered again: %s", s)
	}
	if s := reconcile(2); s != "lost" {
		t.Fatalf("still %s after the server stayed unreachable past %gs", s, unreachableTTL)
	}
	if g := r.data().TaskView(x.ID); !strings.Contains(g.Summary, "server") {
		t.Fatalf("summary %q does not say the server stopped answering", g.Summary)
	}
	checks := 0
	for _, m := range warned {
		if strings.Contains(m, "cannot check task "+x.ID) {
			checks++
		}
	}
	if checks != 2 { // once per time the server went away
		t.Fatalf("warned %d times, want 2: %q", checks, warned)
	}
}

func TestReconcileDoesNotLoseClosedReadyTask(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	x := r.mustNew(t, nil, NewOpts{})
	r.done(t, x, "ok", "ready result")
	if _, err := r.tasks.ClosePane(x.Pane, true); err != nil {
		t.Fatal(err)
	}
	if err := r.tasks.Reconcile(); err != nil {
		t.Fatal(err)
	}
	g := r.data().TaskView(x.ID)
	if !g.Closed || g.Status != "ready" {
		t.Fatalf("expected closed ready task preserved across Reconcile, got %+v", g)
	}
}

// find tells "several tasks" from "no task" by a sentinel, not by its message, and both stay exit 2
// (review F25).
func TestFindTellsSeveralFromNone(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	tasks := emptyData()
	seedTask(tasks, &Task{ID: "tabc111"})
	seedTask(tasks, &Task{ID: "tabc222"})
	_, _, several := r.tasks.find(tasks, "tabc")
	_, _, none := r.tasks.find(tasks, "tzzz")
	if !errors.Is(several, errSeveral) || errors.Is(none, errSeveral) || !isCode(several, term.CodeUsage) || !isCode(none, term.CodeUsage) {
		t.Fatalf("several=%v none=%v", several, none)
	}
}

// Two notices to one owner in the same second went to one inbox file, and the second overwrote the first:
// worker A's dialog was gone (agy review A6). The journal's files are created exclusively.
func TestLongTextFilesNeverCollide(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	o := r.tasks.ops(r.b, nil)
	f1, err1 := o.writeFile("msg", "worker A dialog", r.owner)
	f2, err2 := o.writeFile("msg", "worker B dialog", r.owner)
	if err1 != nil || err2 != nil || f1 == f2 {
		t.Fatal(f1, f2, err1, err2)
	}
	for f, want := range map[string]string{f1: "worker A dialog", f2: "worker B dialog"} {
		b, err := os.ReadFile(f)
		st, _ := os.Stat(f)
		if err != nil || !strings.HasSuffix(string(b), "\n\n"+want+"\n") || st.Mode().Perm() != 0o644 || !strings.HasSuffix(f, ".md") {
			t.Fatal(f, string(b), err, st.Mode())
		}
	}
}

// A claim records its deliverer's pid (the state directory is local, so pids are of this host). A claim
// whose deliverer is dead is taken at once; one whose deliverer lives is kept up to claimTTL. Before, a
// deliverer that crashed held its notice for 10 minutes (round-6 review R3).
func TestClaimOfADeadDelivererIsTakenAtOnce(t *testing.T) {
	r := newRig(t)
	x := r.mustNew(t, nil, NewOpts{})
	st := r.b.State[r.owner.ID]
	st.Input = "owner typing"
	r.done(t, x, "ok", "finished")
	st.Input = ""
	dead := exec.Command("true")
	if err := dead.Run(); err != nil {
		t.Fatal(err)
	}
	live := exec.Command("sleep", "60")
	if err := live.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { live.Process.Kill(); live.Wait() })
	claim := func(pid int) {
		r.reg.Update(func(d *Data) error {
			d.Notices[0].Claimed, d.Notices[0].ClaimPid = r.clock.Now(), pid
			return nil
		})
	}
	claim(live.Process.Pid)
	r.clock.T += 60
	if n, _ := r.tasks.FlushPending(); n != 0 || len(r.b.Texts(r.owner.ID)) != 0 {
		t.Fatal("took the claim of a live deliverer")
	}
	claim(dead.Process.Pid)
	slow := &slowSend{Fake: r.b, clock: r.clock}
	r.tasks.Backend = slow
	r.tasks.Factory = func(string, map[string]string) (term.Backend, error) { return slow, nil }
	slow.during = func() {
		if p := r.data().Notices; len(p) != 1 || p[0].ClaimPid != os.Getpid() {
			t.Errorf("a claim must record its deliverer's pid: %+v", p)
		}
	}
	if n, _ := r.tasks.FlushPending(); n != 1 || len(r.b.Texts(r.owner.ID)) != 1 {
		t.Fatalf("the claim of a dead deliverer was not taken: %d", n)
	}
}

// task new on a cold start: the brief prompt showed late and its Enter was lost, yet task new reported
// success (2026-11-19, task t93a651). It must press Enter again once the prompt shows.
func TestNewSubmitsTheBriefWhenTheFirstEnterIsLost(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.b.LateInput = 1
	x := r.mustNew(t, nil, NewOpts{})
	if in := r.b.State[x.Pane].Input; in != "" {
		t.Fatalf("the brief prompt stayed on the input line: %q", in)
	}
}

// A notice typed into a busy owner that kept it on its input line was retried and arrived again
// once the line cleared (2026-11-19: three copies). Typed but not confirmed is not sent again.
func TestUnconfirmedNoticeIsNotTypedTwice(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	x := r.mustNew(t, nil, NewOpts{})
	st := r.b.State[r.owner.ID]
	st.Input = "owner typing"
	r.done(t, x, "ok", "finished")
	st.Input = ""
	r.b.DropEnters = 100 // the text stays on the input line, as a queued message on a busy harness
	r.tasks.FlushPending()
	st.Input = "" // the harness takes the queued message at the end of its turn
	r.b.DropEnters = 0
	r.tasks.FlushPending()
	if texts := r.b.Texts(r.owner.ID); len(texts) != 1 {
		t.Fatalf("typed %d times: %q", len(texts), texts)
	}
	if x := r.get(t, x.ID); x.Notify != "delivered" {
		t.Fatal(x.Notify)
	}
	entries, _, err := (&Journal{Root: r.reg.Root}).Read(Filter{})
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, e := range entries {
		if e.Event == "msg" && e.Status == "unconfirmed" {
			found = true
		}
	}
	if !found {
		t.Fatal("the unconfirmed notice is missing from the journal")
	}
}

// task send whose text stays on the input line (exit 5) may still arrive: the round opens anyway,
// so the worker's task done for it is not refused as already reported.
func TestTaskSendOpensTheRoundWhenUnconfirmed(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	x := r.mustNew(t, nil, NewOpts{})
	r.done(t, x, "ok", "finished")
	r.b.DropEnters = 100
	err := r.tasks.Send(x.ID, "one more thing", false)
	var te *term.Error
	if !errors.As(err, &te) || te.Code != term.CodeTimeout {
		t.Fatal(err)
	}
	if y := r.get(t, x.ID); y.Status != "running" || y.Round != 2 {
		t.Fatalf("status %s round %d", y.Status, y.Round)
	}
}

// A notice is typed only into an idle owner: while the owner works it waits, then goes once.
func TestNoticeWaitsUntilTheOwnerIsIdle(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	x := r.mustNew(t, nil, NewOpts{})
	r.b.Natives[r.owner.ID] = "working"
	r.done(t, x, "ok", "finished")
	for i := 0; i < 3; i++ {
		r.tasks.FlushPending()
	}
	if texts := r.b.Texts(r.owner.ID); len(texts) != 0 {
		t.Fatalf("typed into a busy owner: %q", texts)
	}
	r.b.Natives[r.owner.ID] = "idle"
	r.tasks.FlushPending()
	r.tasks.FlushPending()
	if texts := r.b.Texts(r.owner.ID); len(texts) != 1 {
		t.Fatalf("typed %d times once idle: %q", len(texts), texts)
	}
}

// An owner that only looks busy (a busy pattern left in its last output, a status stuck on working)
// still hears, once, after idleWait.
func TestNoticeGoesAnywayAfterIdleWait(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	x := r.mustNew(t, nil, NewOpts{})
	r.b.Natives[r.owner.ID] = "working"
	r.done(t, x, "ok", "finished")
	r.tasks.FlushPending()
	if len(r.b.Texts(r.owner.ID)) != 0 {
		t.Fatal("typed into a busy owner before idleWait")
	}
	r.clock.T += idleWait + 1
	r.tasks.FlushPending()
	r.tasks.FlushPending()
	if texts := r.b.Texts(r.owner.ID); len(texts) != 1 {
		t.Fatalf("typed %d times after idleWait: %q", len(texts), texts)
	}
}

// A result the owner took with task wait while busy is not typed into it later.
func TestNoticeOfAResultTakenWithWaitIsDropped(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	x := r.mustNew(t, nil, NewOpts{})
	r.b.Natives[r.owner.ID] = "working"
	r.done(t, x, "ok", "finished")
	if _, err := r.tasks.Wait(x.ID, false, 4); err != nil {
		t.Fatal(err)
	}
	r.b.Natives[r.owner.ID] = "idle"
	r.tasks.FlushPending()
	if texts := r.b.Texts(r.owner.ID); len(texts) != 0 {
		t.Fatalf("typed a result the owner already took: %q", texts)
	}
	if n := len(r.data().Notices); n != 0 {
		t.Fatalf("%d notices left", n)
	}
}

// A notice past PendingTTL that a live process is typing right now is not expired: expiring it would
// clear its mark and announce it again.
func TestAPendingNoticeBeingTypedDoesNotExpire(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	x := r.mustNew(t, nil, NewOpts{})
	r.b.Natives[r.owner.ID] = "working"
	r.done(t, x, "ok", "finished")
	r.clock.T += PendingTTL + 1
	r.reg.Update(func(d *Data) error {
		d.Notices[0].Claimed, d.Notices[0].ClaimPid = r.clock.T, os.Getpid()
		return nil
	})
	r.tasks.FlushPending()
	if n := len(r.data().Notices); n != 1 || r.get(t, x.ID).Notify == "expired" {
		t.Fatalf("a claimed notice expired: pending=%d notify=%s", n, r.get(t, x.ID).Notify)
	}
}
