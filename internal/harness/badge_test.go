package harness

import (
	"strings"
	"testing"
)

func leaseBadge(t *testing.T, r *rig, id string) string {
	t.Helper()
	d, err := r.reg.Read()
	if err != nil {
		t.Fatal(err)
	}
	return d.leaseOf(d.Jobs[id]).Badge
}

// The owner names its task's job; the pane shows the badge where the role word was, and a leaf stays a
// leaf: its title says nothing about leading.
func TestOwnerBadgesItsTask(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	x := r.mustNew(t, nil, NewOpts{Title: "port"})
	res, err := r.tasks.Badge(x.ID, "  QA\tcheck ", false)
	if err != nil {
		t.Fatal(err)
	}
	if want := "QA check · " + x.ID + " · port"; res.Title != want || r.pane(x).Title != want {
		t.Fatalf("title %q, pane %q, want %q", res.Title, r.pane(x).Title, want)
	}
	if b := leaseBadge(t, r, x.ID); b != "QA check" {
		t.Fatalf("stored badge %q", b)
	}
	if _, err := r.tasks.Badge(x.ID, "", true); err != nil {
		t.Fatal(err)
	}
	if want := "WORKER · " + x.ID + " · port"; r.pane(x).Title != want {
		t.Fatalf("after --clear: %q, want %q", r.pane(x).Title, want)
	}
}

// A role word on a supervised pane is refused: the registry adds the real one.
func TestBadgeRefusesRoleWords(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	x := r.mustNew(t, nil, NewOpts{})
	for _, bad := range []string{"LEAD", "qa lead", "Reviewer", "SUPERAGENT x", "COORDINATOR", "META-COORDINATOR", "meta coordinator", "worker", strings.Repeat("x", badgeMax+1), " · "} {
		_, err := r.tasks.Badge(x.ID, bad, false)
		wantCode(t, err, 2)
	}
	if _, err := r.tasks.Badge(x.ID, "LEADER-board", false); err != nil { // a word that only starts with a role word is fine
		t.Fatal(err)
	}
}

// A lead's badge keeps its real role after it, and loses it when the lead loses its depth.
func TestBadgeOnALeadShowsTheRole(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	lead := r.mustNew(t, nil, NewOpts{Title: "c2", SubDepth: 1, Badge: "UAT"})
	if want := "UAT LEAD · " + lead.ID + " · c2"; r.pane(lead).Title != want {
		t.Fatalf("title %q, want %q", r.pane(lead).Title, want)
	}
	_, err := r.new(t, nil, NewOpts{Badge: "LEAD"})
	wantCode(t, err, 2)
}

// Who may badge: the pane itself and the leads above it; never its lead, a sibling or a stranger.
func TestWhoMayBadge(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	lead := r.mustNew(t, nil, NewOpts{SubDepth: 2})
	mid := r.mustNew(t, r.as(r.pane(lead)), NewOpts{SubDepth: 1})
	leaf := r.mustNew(t, r.as(r.pane(mid)), NewOpts{})
	sib := r.mustNew(t, r.as(r.pane(mid)), NewOpts{})
	for _, ok := range []struct {
		by *Tasks
		x  *Task
	}{{r.as(r.pane(leaf)), leaf}, {r.as(r.pane(mid)), leaf}, {r.as(r.pane(lead)), leaf}, {r.tasks, leaf}} {
		if _, err := ok.by.Badge(ok.x.ID, "QA", false); err != nil {
			t.Fatalf("%s on %s: %v", ok.by.Sender.ID, ok.x.ID, err)
		}
	}
	_, err := r.as(r.pane(leaf)).Badge(mid.ID, "BOSS", false) // a worker never names its lead
	wantCode(t, err, 2)
	_, err = r.as(r.pane(sib)).Badge(leaf.ID, "X", false)
	wantCode(t, err, 2)
	_, err = r.as(r.other).Badge(leaf.ID, "X", false)
	wantCode(t, err, 2)
}

// A spawned pane is badged by its label, as other commands address it.
func TestBadgeASpawnedPaneByLabel(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	p, err := r.tasks.Spawn("claude", "auto", "/w", SpawnOpts{Label: "pair-x", Badge: "PAIR"})
	if err != nil {
		t.Fatal(err)
	}
	if p.Title != "PAIR" {
		t.Fatalf("spawn title %q", p.Title)
	}
	if _, err := r.tasks.Badge("pair-x", "REVIEW BUDDY", false); err != nil {
		t.Fatal(err)
	}
	if got := r.b.Events[len(r.b.Events)-1]; got.Kind != "title" || got.Text != "REVIEW BUDDY" {
		t.Fatalf("last event %+v", got)
	}
}

// A pane no lease holds may badge itself with any word: nobody caps it.
func TestBadgeSelfOnAPaneNoLeaseHolds(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	res, err := r.tasks.Badge("self", "SUPERAGENT", false)
	if err != nil {
		t.Fatal(err)
	}
	if res.Title != "SUPERAGENT" || r.owner.Title != "SUPERAGENT" {
		t.Fatalf("%+v, owner title %q", res, r.owner.Title)
	}
	res, err = r.tasks.Badge("self", "META-COORDINATOR", false)
	if err != nil {
		t.Fatal(err)
	}
	if res.Title != "META-COORDINATOR" || r.owner.Title != "META-COORDINATOR" {
		t.Fatalf("%+v, owner title %q", res, r.owner.Title)
	}
}

// attach --badge names the scope's pane, and a rebind by name shows it again.
func TestAttachBadgeSurvivesARebind(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	if _, _, err := r.tasks.Attach(AttachOpts{Target: r.other.ID, Name: "backend", Badge: "API"}); err != nil {
		t.Fatal(err)
	}
	if r.other.Title != "API · backend" {
		t.Fatalf("title %q", r.other.Title)
	}
	if _, err := r.tasks.Detach(DetachOpts{Target: "backend"}); err != nil {
		t.Fatal(err)
	}
	r.other.Title = "zsh"
	if _, _, err := r.tasks.Attach(AttachOpts{Target: r.other.ID, Name: "backend"}); err != nil {
		t.Fatal(err)
	}
	if r.other.Title != "API · backend" {
		t.Fatalf("after the rebind: %q", r.other.Title)
	}
}
