package harness

import (
	"strings"
	"testing"

	"github.com/samhvw8/termctl/internal/term"
)

// Nothing is typed into a pane back at its shell: a message is refused, with --force too, and a notice waits
// for the lead's harness.
func TestNothingIsTypedIntoAShell(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	x := r.mustNew(t, nil, NewOpts{Title: "job"})
	r.owner.Process = "zsh"
	n := len(r.b.Texts(r.owner.ID))
	ops := NewOps(r.b, r.other, r.clock, r.reg.Root)
	for _, force := range []bool{false, true} {
		_, err := ops.Msg(r.owner, "touch x", MsgOpts{Force: force})
		wantCode(t, err, term.CodeGuard)
	}
	r.done(t, x, "ok", "built")
	if got := r.b.Texts(r.owner.ID); len(got) != n {
		t.Fatalf("typed into a shell: %q", got)
	}
	r.owner.Process = "omp"
	if _, err := r.tasks.FlushPending(); err != nil {
		t.Fatal(err)
	}
	if got := r.b.Texts(r.owner.ID); len(got) != n+1 || !strings.Contains(got[n], "built") {
		t.Fatalf("the held notice: %q", got)
	}
}
