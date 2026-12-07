package harness

import (
	"fmt"
	"math/rand"
	"strings"
	"testing"
)

const (
	sidA = "053aced6-7b32-4c5d-ab0d-8fcf850e1cae"
	sidB = "11111111-7b32-4c5d-ab0d-8fcf850e1cae"
)

func mustSee(t *testing.T, ts *Tasks, sid string) {
	t.Helper()
	if err := ts.SeeSession(sid); err != nil {
		t.Fatal(err)
	}
}

// The same session back in its pane takes its scope's lease up again; another session gets nothing.
func TestSameSessionReturnsToItsScopeAndAStrangerDoesNot(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	p := claudePane(r, 4)
	sv, _, err := r.tasks.Attach(AttachOpts{Target: p.ID, Name: "area", SubDepth: 1, HasSubDepth: true, TreeMax: 5, HasTreeMax: true})
	if err != nil {
		t.Fatal(err)
	}
	mustSee(t, r.as(p), sidA)
	child := r.mustNew(t, r.as(p), NewOpts{Title: "sub"})
	stop(t, r, p)
	if g, _ := r.tasks.ScopeShow("area"); g.State != "exited" {
		t.Fatalf("%+v", g)
	}
	if c := r.data().ResumeCommand(sv.ID); c != "claude --resume "+sidA {
		t.Fatalf("resume command %q", c)
	}
	p.Process = "claude"
	for _, sid := range []string{sidB, "", "x; rm -rf /"} {
		mustSee(t, r.as(p), sid)
		if g, _ := r.tasks.ScopeShow("area"); g.State != "exited" {
			t.Fatalf("session %q inherited the role: %+v", sid, g)
		}
	}
	mustSee(t, r.as(p), sidA)
	g, _ := r.tasks.ScopeShow("area")
	if g.State != "live" || g.Lease != sv.Lease || g.SubDepth != 1 || g.TreeMax != 5 || g.Owner != r.owner.ID {
		t.Fatalf("not as it was: %+v", g)
	}
	d := r.data()
	if d.leaseOf(d.Jobs[child.ID]).Parent != sv.Lease {
		t.Fatal("the sub-task left its lead")
	}
	if c := d.ResumeCommand(sv.ID); c != "" {
		t.Fatalf("a live scope offers %q", c)
	}
	told := false
	for _, n := range d.Notices {
		if n.Kind == "exited" {
			t.Fatalf("a stale exit notice is left: %+v", n)
		}
		told = told || (n.Kind == "progress" && strings.Contains(n.Text, "keeps its role"))
	}
	if !told && !strings.Contains(strings.Join(r.b.Texts(r.owner.ID), "\n"), "keeps its role") {
		t.Fatal("the lead is not told")
	}
}

// A task's worker returns to running, unless its lead closed the task meanwhile.
func TestSameSessionReturnsToItsTask(t *testing.T) {
	t.Parallel()
	for _, closed := range []bool{false, true} {
		r := newRig(t)
		x := r.mustNew(t, nil, NewOpts{Harness: "claude", Title: "job"})
		p := r.pane(x)
		p.Process = "claude"
		mustSee(t, r.as(p), sidA)
		stop(t, r, p)
		if g := r.get(t, x.ID); g.Status != "exited" {
			t.Fatal(g.Status)
		}
		if closed {
			if err := r.reg.Update(func(d *Data) error { d.Jobs[x.ID].Closed = true; return nil }); err != nil {
				t.Fatal(err)
			}
		}
		p.Process = "claude"
		mustSee(t, r.as(p), sidA)
		if g := r.get(t, x.ID); (g.Status == "running") == closed {
			t.Fatalf("closed=%t: %s", closed, g.Status)
		}
	}
}

// Over random stops, starts, checks, sessions and rebinds, an exited lease becomes active only by its own
// session, and a scope never has two active leases or wider limits than it was given.
func TestReturnInvariants(t *testing.T) {
	t.Parallel()
	const shards = 6
	const perShard = 150 / shards
	for shard := 0; shard < shards; shard++ {
		start := int64(shard * perShard)
		end := start + perShard
		t.Run(fmt.Sprintf("seeds_%d_%d", start, end-1), func(t *testing.T) {
			t.Parallel()
			for seed := start; seed < end; seed++ {
				rnd := rand.New(rand.NewSource(seed))
				r := newRig(t)
				p := claudePane(r, 4)
				if _, _, err := r.tasks.Attach(AttachOpts{Target: p.ID, Name: "area", SubDepth: 1, HasSubDepth: true, TreeMax: 5, HasTreeMax: true}); err != nil {
					t.Fatal(err)
				}
				trace := ""
				for step := 0; step < 25; step++ {
					before := r.data()
					op, sid := rnd.Intn(5), []string{sidA, sidB}[rnd.Intn(2)]
					trace += fmt.Sprintf(" %d%s", op, sid[:1])
					r.clock.T++
					switch op {
					case 0:
						p.Process = "zsh"
					case 1:
						p.Process = "claude"
					case 2:
						if err := r.tasks.Reconcile(); err != nil {
							t.Fatal(err)
						}
					case 3:
						mustSee(t, r.as(p), sid)
					case 4:
						if p.Process == "claude" {
							if _, _, err := r.tasks.Attach(AttachOpts{Target: p.ID, Name: "area"}); err != nil {
								t.Fatal(seed, trace, err)
							}
						}
					}
					active := 0
					for id, l := range r.data().Leases {
						if l.State != "active" {
							continue
						}
						active++
						if l.SubDepth != 1 || l.TreeMax != 5 {
							t.Fatalf("seed %d:%s: limits %d/%d", seed, trace, l.SubDepth, l.TreeMax)
						}
						if b := before.Leases[id]; b != nil && b.State == "exited" && (op != 3 || b.Session != sid || p.Process != "claude") {
							t.Fatalf("seed %d:%s: lease of session %q active again by %q", seed, trace, b.Session, sid)
						}
					}
					if active > 1 {
						t.Fatalf("seed %d:%s: %d active leases", seed, trace, active)
					}
				}
			}
		})
	}
}
