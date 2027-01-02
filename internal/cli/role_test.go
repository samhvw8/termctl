package cli

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/samhvw8/termctl/internal/harness"
	"github.com/samhvw8/termctl/internal/term"
	"github.com/samhvw8/termctl/internal/termtest"
)

func TestRoleCLICanonicalizationTypoRefusalAmbiguousAndAttachFlags(t *testing.T) {
	withConfig(t, "")
	e := newEnv(t)
	repo := t.TempDir()
	e.b.Ref = map[string]string{"backend": "fake", "socket": "s1"}
	e.app.Factory = func(string, map[string]string) (term.Backend, error) { return e.b, nil }
	for _, p := range e.b.Panes {
		p.Folder = repo
	}
	sub2 := termtest.MakePane(30, "sub2", "claude", repo, "claude")
	worker := termtest.MakePane(40, "worker", "claude", repo, "claude")
	e.b.Panes = append(e.b.Panes, sub2, worker)

	// Promote using pane title "target" -> canonicalizes to "fake:1".
	code, out, stderr := e.run("role", "lead", "--pane", "target", "--json")
	if code != 0 {
		t.Fatalf("role lead --pane target: code=%d out=%s err=%s", code, out, stderr)
	}
	var leadRes harness.AssignRoleResult
	if err := json.Unmarshal([]byte(out), &leadRes); err != nil {
		t.Fatalf("unmarshal lead: %v (%s)", err, out)
	}
	if leadRes.Pane != "fake:1" {
		t.Fatalf("expected canonical fake:1, got %q", leadRes.Pane)
	}

	// Typo with RequireLive MUST fail and MUST NOT demote live Lead Router.
	code, _, _ = e.run("role", "lead", "--pane", "does-not-exist", "--json")
	if code == 0 {
		t.Fatal("expected non-zero exit for nonexistent --pane on role lead")
	}
	code, out, stderr = e.run("role", "status", "--pane", "fake:1", "--json")
	if code != 0 {
		t.Fatalf("role status fake:1: code=%d err=%s", code, stderr)
	}
	var ctx harness.PaneRoleContext
	if err := json.Unmarshal([]byte(out), &ctx); err != nil || ctx.Role != "lead" {
		t.Fatalf("live lead should be preserved after typo refusal: ctx=%+v err=%v", ctx, err)
	}

	// Add two non-lead sub-coordinators in the same folder -> attach same-folder returns exit 6 JSON ambiguous.
	if code, _, stderr := e.run("role", "sub-coord", "--pane", "fake:2", "--json"); code != 0 {
		t.Fatalf("sub-coord fake:2: %d %s", code, stderr)
	}
	if code, _, stderr := e.run("role", "sub-coord", "--pane", "fake:30", "--json"); code != 0 {
		t.Fatalf("sub-coord fake:30: %d %s", code, stderr)
	}
	code, out, _ = e.run("role", "attach", "fake:40", "--to", "same-folder", "--json")
	if code != term.CodeGuard {
		t.Fatalf("expected exit %d on ambiguous attach, got %d out=%s", term.CodeGuard, code, out)
	}
	var amb map[string]any
	if err := json.Unmarshal([]byte(out), &amb); err != nil || amb["code"] != "ambiguous" {
		t.Fatalf("expected structured ambiguous JSON, got %q (err=%v)", out, err)
	}

	// attach --owner + --to together must be refused.
	code, _, stderr = e.run("attach", "fake:40", "--owner", "fake:2", "--to", "lead")
	if code != term.CodeUsage {
		t.Fatalf("expected usage error when passing both --owner and --to, got %d (%s)", code, stderr)
	}

	// attach --owner forwards --about, --stall, --tree-max, --sub-depth, --mark.
	code, out, stderr = e.run("attach", "fake:40", "--owner", "fake:2", "--name", "api", "--about", "API track", "--stall", "15m", "--sub-depth", "1", "--tree-max", "5", "--mark", "API")
	if code != 0 {
		t.Fatalf("attach --owner with flags: code=%d out=%s err=%s", code, out, stderr)
	}
	if !strings.Contains(out, "api") || !strings.Contains(out, "fake:2") {
		t.Fatalf("unexpected attach output: %s", out)
	}
	d, err := harness.NewRegistry(harness.DefaultRoot()).Read()
	if err != nil {
		t.Fatal(err)
	}
	var foundScope *harness.Scope
	for _, s := range d.Scopes {
		if s.Name == "api" {
			foundScope = s
			break
		}
	}
	if foundScope == nil {
		t.Fatalf("expected scope api in registry, got %+v", d.Scopes)
	}
	if foundScope.About != "API track" || foundScope.StallAfter != 900 || foundScope.Badge != "API" {
		t.Fatalf("flags dropped on attach --owner: %+v", foundScope)
	}
	l := d.Leases[foundScope.Lease]
	if l == nil || l.SubDepth != 1 || l.TreeMax != 5 {
		t.Fatalf("sub-depth/tree-max dropped on attach --owner: %+v", l)
	}
}
