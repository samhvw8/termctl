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

func makeRoleTestCP(t *testing.T, panes []*term.Pane) (*ControlPlane, *termtest.Fake) {
	t.Helper()
	root := filepath.Join(t.TempDir(), "state")
	var self *term.Pane
	if len(panes) > 0 {
		self = panes[0]
	}
	b := termtest.New(panes, self)
	b.Ref = map[string]string{"backend": "fake", "socket": "s1"}
	cp := NewControlPlane(root, "", &termtest.Clock{T: 5000})
	cp.Factory = func(string, map[string]string) (term.Backend, error) { return b, nil }
	return cp, b
}

func TestAssignRoleHierarchyAndRefPreservation(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "config")
	t.Setenv("TERMCTL_CONFIG", cfgPath)
	t.Setenv("TERMCTL_AUTO_ROLE", "")

	repo := t.TempDir()
	pLead := termtest.MakePane(1, "router", "claude", repo, "claude")
	pSub := termtest.MakePane(2, "sub", "claude", repo, "claude")
	pSolo := termtest.MakePane(3, "solo", "claude", repo, "claude")
	pArea := termtest.MakePane(4, "area", "claude", repo, "claude")
	cp, _ := makeRoleTestCP(t, []*term.Pane{pLead, pSub, pSolo, pArea})

	// Promote pLead as global Lead Meta-Coordinator.
	resLead, err := cp.AssignRole(AssignRoleOpts{Pane: pLead.ID, Role: "lead"})
	if err != nil {
		t.Fatalf("assign lead: %v", err)
	}
	if resLead.Role != "lead" || !resLead.Coordinator.Lead || resLead.Coordinator.Parent != "" {
		t.Fatalf("unexpected lead result: %+v", resLead)
	}
	if len(resLead.Coordinator.Ref) == 0 {
		t.Fatalf("expected live ServerRef to be preserved on coordinator, got %+v", resLead.Coordinator.Ref)
	}

	// Promote pSub as sub-coord without explicit parent -> auto-links to pLead.
	resSub, err := cp.AssignRole(AssignRoleOpts{Pane: pSub.ID, Role: "sub-coord"})
	if err != nil {
		t.Fatalf("assign sub-coord: %v", err)
	}
	if resSub.Role != "sub-coord" || resSub.Coordinator.Parent != pLead.ID || resSub.Coordinator.Lead {
		t.Fatalf("expected sub-coord under %s, got %+v", pLead.ID, resSub)
	}

	// Promote pSolo as standalone coordinator -> no parent, does not take lead slot.
	resSolo, err := cp.AssignRole(AssignRoleOpts{Pane: pSolo.ID, Role: "coord"})
	if err != nil {
		t.Fatalf("assign coord: %v", err)
	}
	if resSolo.Role != "coord" || resSolo.Coordinator.Lead || resSolo.Coordinator.Parent != "" {
		t.Fatalf("unexpected standalone coord result: %+v", resSolo)
	}

	// Promote pArea as area-lead -> ambiguous because pSub and pSolo are both non-lead coords in same folder.
	_, err = cp.AssignRole(AssignRoleOpts{Pane: pArea.ID, Role: "area-lead"})
	var amb *AmbiguousTargetError
	if !errors.As(err, &amb) || len(amb.Candidates) != 2 {
		t.Fatalf("expected AmbiguousTargetError with 2 candidates, got %v", err)
	}

	// Turn off pSolo, then area-lead should pick pSub unambiguously.
	if _, err := cp.AssignRole(AssignRoleOpts{Pane: pSolo.ID, Role: "off"}); err != nil {
		t.Fatalf("role off pSolo: %v", err)
	}
	resArea, err := cp.AssignRole(AssignRoleOpts{Pane: pArea.ID, Role: "area-lead"})
	if err != nil {
		t.Fatalf("assign area-lead: %v", err)
	}
	if resArea.Owner != pSub.ID || resArea.Scope == nil {
		t.Fatalf("expected area-lead under %s, got %+v", pSub.ID, resArea)
	}

	// ResolvePaneContext reports role, parent, and folder coordinators.
	pctx, err := cp.ResolvePaneContext(pArea.ID)
	if err != nil {
		t.Fatalf("ResolvePaneContext: %v", err)
	}
	if pctx.Role != "area-lead" || pctx.Parent != pSub.ID || pctx.LeadPane != pLead.ID {
		t.Fatalf("unexpected context: %+v", pctx)
	}

	// Turning off pArea detaches its scope cleanly without closing pane.
	resOff, err := cp.AssignRole(AssignRoleOpts{Pane: pArea.ID, Role: "off"})
	if err != nil {
		t.Fatalf("role off pArea: %v", err)
	}
	if !resOff.WasActive || resOff.Detached == "" {
		t.Fatalf("expected scope detach on role off, got %+v", resOff)
	}
}

func TestAttachPaneGitWorktreeAndAdoptBatch(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	cfgPath := filepath.Join(t.TempDir(), "config")
	t.Setenv("TERMCTL_CONFIG", cfgPath)
	t.Setenv("TERMCTL_AUTO_ROLE", "")

	base := t.TempDir()
	mainRepo := filepath.Join(base, "repo")
	worktreeDir := filepath.Join(base, "wt-feature")
	if err := os.MkdirAll(mainRepo, 0o755); err != nil {
		t.Fatal(err)
	}
	runGit := func(dir string, args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Test", "GIT_AUTHOR_EMAIL=test@example.com",
			"GIT_COMMITTER_NAME=Test", "GIT_COMMITTER_EMAIL=test@example.com",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, out)
		}
	}
	runGit(mainRepo, "init", "-b", "main")
	if err := os.WriteFile(filepath.Join(mainRepo, "README.md"), []byte("hi\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(mainRepo, "add", "README.md")
	runGit(mainRepo, "commit", "-m", "init")
	runGit(mainRepo, "worktree", "add", "-b", "feat", worktreeDir)

	if got, want := GitRootOf(worktreeDir), NormalizeSpaceDir(mainRepo); got != want {
		t.Fatalf("GitRootOf(worktree) = %q, want %q", got, want)
	}

	pSub := termtest.MakePane(1, "sub", "claude", mainRepo, "claude")
	pWt := termtest.MakePane(2, "wt", "claude", worktreeDir, "claude")
	pShell := termtest.MakePane(3, "sh", "zsh", worktreeDir, "zsh")
	pAgent2 := termtest.MakePane(4, "w2", "codex", worktreeDir, "codex")
	cp, _ := makeRoleTestCP(t, []*term.Pane{pSub, pWt, pShell, pAgent2})

	if _, err := cp.AssignRole(AssignRoleOpts{Pane: pSub.ID, Role: "coord"}); err != nil {
		t.Fatal(err)
	}

	// Self-attach must be refused.
	if _, err := cp.AttachPane(AttachPaneOpts{Pane: pSub.ID, Owner: pSub.ID}); err == nil {
		t.Fatal("expected self-attach refusal")
	}

	// Worktree pane matches main repo coordinator automatically via git common dir.
	att, err := cp.AttachPane(AttachPaneOpts{Pane: pWt.ID, To: "same-folder"})
	if err != nil {
		t.Fatalf("attach same-folder from worktree: %v", err)
	}
	if att.Owner != pSub.ID {
		t.Fatalf("expected owner %s, got %s", pSub.ID, att.Owner)
	}

	// AdoptPanes skips self, already-owned, and non-agent shell, adopting pAgent2.
	batch, err := cp.AdoptPanes(pSub.ID, []string{pSub.ID, pWt.ID, pShell.ID, pAgent2.ID}, false)
	if err != nil {
		t.Fatalf("AdoptPanes: %v", err)
	}
	if len(batch.Adopted) != 1 {
		t.Fatalf("expected 1 adopted pane, got %+v", batch)
	}
	if len(batch.Skipped) != 3 {
		t.Fatalf("expected 3 skipped panes, got %+v", batch.Skipped)
	}
}

func TestSetSpaceAutoRoleToggleAndInherit(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "config")
	ws := filepath.Join(t.TempDir(), "ws=special")
	if err := os.MkdirAll(ws, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TERMCTL_CONFIG", cfgPath)
	t.Setenv("TERMCTL_AUTO_ROLE", "")

	res, err := SetSpaceAutoRole(cfgPath, ws, "toggle", os.Getenv)
	if err != nil {
		t.Fatalf("toggle 1: %v", err)
	}
	if res.Enabled || res.Value != "off" {
		t.Fatalf("expected off after first toggle, got %+v", res)
	}
	raw, _ := os.ReadFile(cfgPath)
	if !strings.Contains(string(raw), "[space.") {
		t.Fatalf("expected [space.\"...\"] section for path with '=', got:\n%s", raw)
	}
	res, err = SetSpaceAutoRole(cfgPath, ws, "toggle", os.Getenv)
	if err != nil {
		t.Fatalf("toggle 2: %v", err)
	}
	if !res.Enabled || res.Value != "on" {
		t.Fatalf("expected on after second toggle, got %+v", res)
	}
	res, err = SetSpaceAutoRole(cfgPath, ws, "inherit", os.Getenv)
	if err != nil {
		t.Fatalf("inherit: %v", err)
	}
	if res.Source != "default" || !res.Enabled {
		t.Fatalf("expected default after inherit, got %+v", res)
	}

	// M3: reject newline / NUL injection in space directory.
	if _, err := SetSpaceAutoRole(cfgPath, ws+"\n[broken]\n/tmp/x", "off", os.Getenv); err == nil {
		t.Fatal("expected newline in space directory to be refused")
	}
	if _, err := SetSpaceAutoRole(cfgPath, ws+"\x00bad", "off", os.Getenv); err == nil {
		t.Fatal("expected NUL in space directory to be refused")
	}

	// M3: report Overridden when .termctl.toml shadows config file.
	if _, err := WriteLocalAutoRoleTOML(ws, "off", false); err != nil {
		t.Fatalf("write local toml: %v", err)
	}
	res, err = SetSpaceAutoRole(cfgPath, ws, "on", os.Getenv)
	if err != nil {
		t.Fatalf("set on shadowed by toml: %v", err)
	}
	if !res.Overridden || res.WrittenValue != "on" || res.Value != "off" {
		t.Fatalf("expected Overridden=true (written=on, effective=off), got %+v", res)
	}
}

func TestSelfAttachCrossBackendAndDualRoleTransitions(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "config")
	t.Setenv("TERMCTL_CONFIG", cfgPath)
	t.Setenv("TERMCTL_AUTO_ROLE", "")

	repo := t.TempDir()
	// C1: target pane itself is marked IsSelf (simulating running `role area-lead` inside the pane).
	pLead := termtest.MakePane(1, "lead", "claude", repo, "claude")
	pWorker := termtest.MakePane(2, "worker", "claude", repo, "claude")
	b := termtest.New([]*term.Pane{pLead, pWorker}, pWorker)
	b.Ref = map[string]string{"backend": "fake", "socket": "s1"}
	root := filepath.Join(t.TempDir(), "state")
	cp := NewControlPlane(root, "", &termtest.Clock{T: 5000})
	cp.Factory = func(string, map[string]string) (term.Backend, error) { return b, nil }

	if _, err := cp.AssignRole(AssignRoleOpts{Pane: pLead.ID, Role: "lead"}); err != nil {
		t.Fatalf("lead: %v", err)
	}
	// Must succeed even though pWorker.IsSelf == true!
	attArea, err := cp.AssignRole(AssignRoleOpts{Pane: pWorker.ID, Role: "area-lead"})
	if err != nil {
		t.Fatalf("AssignRole area-lead on self pane failed: %v", err)
	}
	if attArea.Owner != pLead.ID || attArea.Role != "area-lead" {
		t.Fatalf("unexpected area-lead result: %+v", attArea)
	}

	// H1: in-place demotion area-lead (1) -> worker (0) and back worker (0) -> area-lead (1) under same owner.
	if _, err := cp.AttachPane(AttachPaneOpts{Pane: pWorker.ID, Owner: pLead.ID, SubDepth: 0, HasSubDepth: true}); err != nil {
		t.Fatalf("demote to worker: %v", err)
	}
	if ctx, err := cp.ResolvePaneContext(pWorker.ID); err != nil || ctx.Role != "worker" || ctx.SubDepth != 0 {
		t.Fatalf("expected worker (sub_depth 0), got ctx=%+v err=%v", ctx, err)
	}
	if _, err := cp.AttachPane(AttachPaneOpts{Pane: pWorker.ID, Owner: pLead.ID, SubDepth: 1, HasSubDepth: true}); err != nil {
		t.Fatalf("promote to area-lead: %v", err)
	}
	if ctx, err := cp.ResolvePaneContext(pWorker.ID); err != nil || ctx.Role != "area-lead" || ctx.SubDepth != 1 {
		t.Fatalf("expected area-lead (sub_depth 1), got ctx=%+v err=%v", ctx, err)
	}

	// H1: promoting active area-lead to standalone coord detaches its scope lease (no dual role).
	if _, err := cp.AssignRole(AssignRoleOpts{Pane: pWorker.ID, Role: "coord"}); err != nil {
		t.Fatalf("promote area-lead -> coord: %v", err)
	}
	if ctx, err := cp.ResolvePaneContext(pWorker.ID); err != nil || ctx.Role != "coord" {
		t.Fatalf("expected coord without active lease, got ctx=%+v err=%v", ctx, err)
	}
	d, _ := cp.Registry().Read()
	if l := activeLeaseOnPane(d, pWorker.ID, b.Ref); l != nil {
		t.Fatalf("expected lease detached after promoting to coord, got %+v", l)
	}

	// H1: attaching manual coord clears its Coordinator record (no dual role).
	if _, err := cp.AttachPane(AttachPaneOpts{Pane: pWorker.ID, Owner: pLead.ID, SubDepth: 1, HasSubDepth: true}); err != nil {
		t.Fatalf("attach manual coord -> area-lead: %v", err)
	}
	d, _ = cp.Registry().Read()
	if d.Coordinators[pWorker.ID] != nil {
		t.Fatalf("expected manual Coordinator record removed after attaching as area-lead")
	}
	if ctx, err := cp.ResolvePaneContext(pWorker.ID); err != nil || ctx.Role != "area-lead" {
		t.Fatalf("expected area-lead after attach, got ctx=%+v err=%v", ctx, err)
	}

	// C2: cross-backend AttachPane & AdoptPanes (hc owner -> rex unmanaged workers).
	hcLead := &term.Pane{ID: "hc:t1", Backend: "hc", Native: "t1", Title: "router", Process: "claude", Folder: repo}
	rexW1 := &term.Pane{ID: "rex:w1", Backend: "rex", Native: "w1", Title: "rex1", Process: "claude", Folder: repo}
	rexW2 := &term.Pane{ID: "rex:w2", Backend: "rex", Native: "w2", Title: "rex2", Process: "codex", Folder: repo}
	bHc := termtest.New([]*term.Pane{hcLead}, hcLead)
	bHc.Ref = map[string]string{"backend": "hc", "core_id": "core-1"}
	bRex := termtest.New([]*term.Pane{rexW1, rexW2}, nil)
	bRex.Ref = map[string]string{"backend": "rex", "server": "rex-1"}
	cpCross := NewControlPlane(filepath.Join(t.TempDir(), "state-cross"), "", &termtest.Clock{T: 5000})
	cpCross.Factory = func(paneID string, ref map[string]string) (term.Backend, error) {
		if strings.HasPrefix(paneID, "rex:") || ref["backend"] == "rex" {
			return bRex, nil
		}
		return bHc, nil
	}
	if _, err := cpCross.AssignRole(AssignRoleOpts{Pane: hcLead.ID, Role: "lead"}); err != nil {
		t.Fatalf("cross lead: %v", err)
	}
	attCross, err := cpCross.AttachPane(AttachPaneOpts{Pane: rexW1.ID, To: "lead"})
	if err != nil {
		t.Fatalf("cross-backend AttachPane failed: %v", err)
	}
	if attCross.Owner != hcLead.ID || attCross.Pane != rexW1.ID {
		t.Fatalf("unexpected cross-backend attach: %+v", attCross)
	}
	batchCross, err := cpCross.AdoptPanes(hcLead.ID, []string{rexW1.ID, rexW2.ID}, false)
	if err != nil {
		t.Fatalf("cross-backend AdoptPanes failed: %v", err)
	}
	if len(batchCross.Adopted) != 1 || len(batchCross.Skipped) != 1 {
		t.Fatalf("expected 1 adopted + 1 skipped, got %+v", batchCross)
	}
}

func TestGitRootOfBareRepoWorktree(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	base := t.TempDir()
	bareDir := filepath.Join(base, "hub.git")
	wt1 := filepath.Join(base, "wt1")
	wt2 := filepath.Join(base, "wt2")
	runGit := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Test", "GIT_AUTHOR_EMAIL=test@example.com",
			"GIT_COMMITTER_NAME=Test", "GIT_COMMITTER_EMAIL=test@example.com",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, out)
		}
	}
	seed := filepath.Join(base, "seed")
	runGit("init", "-b", "main", seed)
	if err := os.WriteFile(filepath.Join(seed, "a.txt"), []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit("-C", seed, "add", "a.txt")
	runGit("-C", seed, "commit", "-m", "init")
	runGit("clone", "--bare", seed, bareDir)
	runGit("-C", bareDir, "worktree", "add", wt1, "main")
	runGit("-C", bareDir, "worktree", "add", "-b", "feat", wt2, "main")

	want := NormalizeSpaceDir(bareDir)
	if got1, got2 := GitRootOf(wt1), GitRootOf(wt2); got1 != want || got2 != want {
		t.Fatalf("bare worktree roots: wt1=%q wt2=%q, want %q", got1, got2, want)
	}
}
