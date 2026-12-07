package harness

import (
	"testing"

	"github.com/samhvw8/termctl/internal/term"
	"github.com/samhvw8/termctl/internal/termtest"
)

// claudePane adds a pane running claude.
func claudePane(r *rig, n int) *term.Pane {
	p := termtest.MakePane(n, "", "", "/w/p", "claude")
	r.b.Panes = append(r.b.Panes, p)
	r.b.State[p.ID] = &termtest.Screen{Log: []string{"ok"}}
	return p
}

func stop(t *testing.T, r *rig, p *term.Pane) {
	t.Helper()
	p.Process = "zsh"
	if err := r.tasks.Reconcile(); err != nil {
		t.Fatal(err)
	}
}

// A rebind without limits keeps the scope's; given ones win; a dropped scope starts anew.
func TestRebindKeepsTheLimits(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	p, q := claudePane(r, 4), claudePane(r, 90)
	if _, _, err := r.tasks.Attach(AttachOpts{Target: p.ID, Name: "area", SubDepth: 2, HasSubDepth: true, TreeMax: 5, HasTreeMax: true}); err != nil {
		t.Fatal(err)
	}
	stop(t, r, p)
	sv, _, err := r.tasks.Attach(AttachOpts{Target: q.ID, Name: "area"})
	if err != nil || sv.SubDepth != 2 || sv.TreeMax != 5 {
		t.Fatalf("%+v %v", sv, err)
	}
	stop(t, r, q)
	p.Process = "claude"
	sv, _, err = r.tasks.Attach(AttachOpts{Target: p.ID, Name: "area", SubDepth: 1, HasSubDepth: true})
	if err != nil || sv.SubDepth != 1 || sv.TreeMax != 5 {
		t.Fatalf("%+v %v", sv, err)
	}
	if _, err := r.tasks.Detach(DetachOpts{Target: "area"}); err != nil {
		t.Fatal(err)
	}
	sv, _, err = r.tasks.Attach(AttachOpts{Target: p.ID, Name: "area"})
	if err != nil || sv.SubDepth != 0 || sv.TreeMax != defaultTreeMax {
		t.Fatalf("%+v %v", sv, err)
	}
}
