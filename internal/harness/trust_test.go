package harness

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/samhvw8/termctl/internal/term"
	"github.com/samhvw8/termctl/internal/termtest"
)

func TestTrustRootsParseAndRefuseBroadPatterns(t *testing.T) {
	t.Parallel()
	roots, err := ParseTrustRoots("f", "# worktrees only\n\n~/workspace/work/*/.claude/worktrees\n/srv/repos/a\n", "/home/u")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(roots.Roots, ",") != "/home/u/workspace/work/*/.claude/worktrees,/srv/repos/a" {
		t.Fatalf("%q", roots.Roots)
	}
	for _, bad := range []string{"relative/dir", "~", "~/", "/", "/home/*", "/home", "/*", "[x"} {
		if _, err := ParseTrustRoots("f", bad, "/home/u"); !isCode(err, term.CodeUsage) {
			t.Errorf("%q was accepted: %v", bad, err)
		}
	}
}

func TestTrustRootsAllowOnlyFoldersUnderARoot(t *testing.T) {
	t.Parallel()
	roots, _ := ParseTrustRoots("f", "~/w/*/.claude/worktrees", "/home/u")
	for dir, want := range map[string]bool{
		"/home/u/w/app/.claude/worktrees":             true,
		"/home/u/w/app/.claude/worktrees/tt1700":      true,
		"/home/u/w/app/.claude/worktrees/tt1700/sub/": true,
		"/home/u/w/app":                     false,
		"/home/u/w/app/.claude":             false,
		"/home/u/w/a/b/.claude/worktrees/x": false, // * is one folder name
		"/home/u/w/app/.claude/worktreesX":  false,
		"relative/.claude/worktrees":        false,
		"":                                  false,
	} {
		if got := roots.Allows(dir) != ""; got != want {
			t.Errorf("Allows(%q) = %v, want %v", dir, got, want)
		}
	}
	var none *TrustRoots
	if none.Allows("/home/u/w/app/.claude/worktrees") != "" {
		t.Fatal("no roots allowed a folder")
	}
}

// A folder reached through a symlink counts where it really is (macOS: /tmp is /private/tmp).
func TestTrustRootsResolveSymlinks(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	real := filepath.Join(base, "real", "wt")
	if err := os.MkdirAll(real, 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(base, "link")
	if err := os.Symlink(filepath.Join(base, "real"), link); err != nil {
		t.Fatal(err)
	}
	resolved, _ := filepath.EvalSymlinks(filepath.Join(base, "real"))
	roots, err := ParseTrustRoots("f", resolved, "/home/u")
	if err != nil {
		t.Fatal(err)
	}
	if roots.Allows(filepath.Join(link, "wt")) == "" {
		t.Fatal("a symlinked path into a root was refused")
	}
}

func TestReadClaudeTrust(t *testing.T) {
	t.Parallel()
	real := []string{ // Claude Code on tmux, 2026-11-18 (TestStartupPromptReadsTheRealTrustScreen)
		" Quick safety check: Is this a project you created or one you trust? (Like your",
		" own code, a well-known open source project, or work from your team). If not,",
		" take a moment to review what's in this folder first.",
		" Claude Code'll be able to read, edit, and execute files here.",
		" Security guide",
		" ❯ No, exit",
		"   Yes, I trust this folder",
		" Enter to confirm · Esc to cancel",
	}
	s := readClaudeTrust(real)
	if s == nil || s.YesSelected || s.Yes != s.No+1 {
		t.Fatalf("%+v", s)
	}
	yes := append([]string{}, real...)
	yes[5], yes[6] = "   No, exit", " ❯ Yes, I trust this folder"
	if s := readClaudeTrust(yes); s == nil || !s.YesSelected {
		t.Fatalf("%+v", s)
	}
	for name, lines := range map[string][]string{
		"no footer":      real[:7],
		"two marks":      append(append([]string{}, real[:5]...), " ❯ No, exit", " ❯ Yes, I trust this folder", real[7]),
		"mark elsewhere": append(append([]string{"❯ quoted"}, real[:5]...), "   No, exit", "   Yes, I trust this folder", real[7]),
		"swapped":        append(append([]string{}, real[:5]...), "   Yes, I trust this folder", " ❯ No, exit", real[7]),
		"input line":     {"❯ ", "? for shortcuts"},
		"quoted twice":   append(append([]string{}, real...), real[5:]...),
	} {
		if s := readClaudeTrust(lines); s != nil {
			t.Errorf("%s: read as a trust screen: %+v", name, s)
		}
	}
}

func trustRig(t *testing.T, roots string) (*rig, *TrustRoots) {
	t.Helper()
	r := newRig(t)
	tr, err := ParseTrustRoots("trust-roots", roots, "/home/u")
	if err != nil {
		t.Fatal(err)
	}
	return r, tr
}

func keysOn(r *rig, pane string) []string {
	var out []string
	for _, k := range r.b.Typed(pane) {
		if strings.HasPrefix(k, "key:") {
			out = append(out, strings.TrimPrefix(k, "key:"))
		}
	}
	return out
}

// --accept-trust under a root: task new moves to "Yes, I trust this folder", checks it on screen, presses
// Enter, waits for the harness, and gives it the task. The journal records the folder and the root.
func TestAcceptTrustUnderARootStartsTheTask(t *testing.T) {
	t.Parallel()
	r, roots := trustRig(t, "/w")
	var pane *term.Pane
	r.tasks.spawnHook = func(p *term.Pane) {
		pane = p
		r.b.State[p.ID].Trust = &termtest.Trust{Lag: 2}
	}
	x, err := r.new(t, nil, NewOpts{Harness: "claude", Trust: roots})
	if err != nil || x.Status != "running" {
		t.Fatalf("%+v %v", x, err)
	}
	if !r.b.State[pane.ID].Trust.Accepted {
		t.Fatal("the trust prompt was not accepted")
	}
	keys := strings.Join(keysOn(r, pane.ID), " ")
	if !strings.HasPrefix(keys, "down enter") || strings.ContainsAny(keys, "0123456789") {
		t.Fatalf("keys %q", keys)
	}
	entries, _, _ := (&Journal{Root: r.reg.Root}).Read(Filter{})
	found := false
	for _, e := range entries {
		if e.Event == "trust" {
			found = e.Error == "" && strings.Contains(e.Text, "/w (root /w)")
		}
	}
	if !found {
		t.Fatalf("no trust entry: %+v", entries)
	}
}

// Outside every root, or with no reader for the harness, the prompt stays for the user and no key is pressed.
func TestAcceptTrustRefusesOutsideTheRoots(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		roots, harness, folder string
		code                   int
	}{
		"cwd outside":         {"/other", "claude", "", term.CodeGuard},
		"pane folder differs": {"/w", "claude", "/elsewhere", term.CodeGuard},
		"no reader (omp)":     {"/w", "omp", "", term.CodeTimeout},
	} {
		t.Run(name, func(t *testing.T) {
			r, roots := trustRig(t, c.roots)
			var pane *term.Pane
			r.tasks.spawnHook = func(p *term.Pane) {
				pane = p
				r.b.State[p.ID].Trust = &termtest.Trust{}
				if c.folder != "" {
					p.Folder = c.folder
				}
			}
			_, err := r.new(t, nil, NewOpts{Harness: c.harness, Trust: roots})
			wantCode(t, err, c.code)
			if k := keysOn(r, pane.ID); len(k) != 0 || !r.b.State[pane.ID].Trust.Waiting() {
				t.Fatalf("pressed %q", k)
			}
			if r.data().Created[pane.ID] == nil {
				t.Fatal("the pane was not kept for the user")
			}
		})
	}
}

// Without --accept-trust nothing changes: the prompt fails the start fast and stays for the user.
func TestNoTrustRootsLeaveThePromptToTheUser(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	var pane *term.Pane
	r.tasks.spawnHook = func(p *term.Pane) { pane = p; r.b.State[p.ID].Trust = &termtest.Trust{} }
	_, err := r.new(t, nil, NewOpts{Harness: "claude"})
	wantCode(t, err, term.CodeTimeout)
	if !strings.Contains(err.Error(), "trust this folder") || len(keysOn(r, pane.ID)) != 0 {
		t.Fatal(err, keysOn(r, pane.ID))
	}
	// TrustHint finds a trust prompt by this error's code and text: the start's real error must still
	// get the hint (council review F10 guards the string coupling).
	roots, perr := ParseTrustRoots("f", "~/workspace\n", "/u")
	if perr != nil {
		t.Fatal(perr)
	}
	if hinted := TrustHint(err, "claude", "/u/workspace/apps/a", roots, "f"); !strings.Contains(hinted.Error(), "--accept-trust") {
		t.Fatalf("the start's own trust error got no hint: %v", hinted)
	}
}

// A relative folder is never under a root here: the command line makes --cwd absolute at the source
// (cwdOr), so the trust check and the backend see one path (council review F10, round 3).
func TestTrustRootsRefuseARelativeFolder(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	os.MkdirAll(filepath.Join(base, "work", "apps", "a"), 0o755)
	roots, err := ParseTrustRoots("f", base+"/work\n", "/nonexistent-home")
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(base)
	if got := roots.Allows("work/apps/a"); got != "" {
		t.Fatalf("a relative folder: %q", got)
	}
	if got := roots.Allows(base + "/work/apps/a"); got != base+"/work" {
		t.Fatalf("the absolute folder: %q", got)
	}
}

func TestTrustHintNamesTheNextStep(t *testing.T) {
	t.Parallel()
	roots, err := ParseTrustRoots("/u/.config/termctl/trust-roots", "~/workspace\n", "/u")
	if err != nil {
		t.Fatal(err)
	}
	stuck := term.Errf(term.CodeTimeout, "X waits on a prompt at startup (trust this folder) and cannot get idle by itself.")
	under := TrustHint(stuck, "claude", "/u/workspace/apps/a", roots, roots.File)
	if !strings.Contains(under.Error(), "under your trust root") || !strings.Contains(under.Error(), "--accept-trust") || errCode(under) != term.CodeTimeout {
		t.Fatalf("under a root (claude): %v", under)
	}
	underAgy := TrustHint(stuck, "agy", "/u/workspace/apps/a", roots, roots.File)
	if !strings.Contains(underAgy.Error(), "under your trust root") || !strings.Contains(underAgy.Error(), "--accept-trust") || errCode(underAgy) != term.CodeTimeout {
		t.Fatalf("under a root (agy): %v", underAgy)
	}
	outside := TrustHint(stuck, "claude", "/u/.dotfiles", roots, roots.File)
	if !strings.Contains(outside.Error(), "outside the trust roots") || strings.Contains(outside.Error(), "start it again") {
		t.Fatalf("outside the roots: %v", outside)
	}
	for name, c := range map[string]struct {
		err     error
		harness string
		roots   *TrustRoots
	}{
		"another error":         {term.Errf(term.CodeTimeout, "still not idle after 120s"), "claude", roots},
		"another code":          {term.Errf(term.CodeGuard, "trust roots refused"), "claude", roots},
		"no trust reader (omp)": {stuck, "omp", roots},
		"no roots file":         {stuck, "claude", nil},
	} {
		if got := TrustHint(c.err, c.harness, "/u/workspace/apps/a", c.roots, "f"); got != c.err {
			t.Errorf("%s: changed the error: %v", name, got)
		}
	}
}

func TestAgyAcceptTrustYesSelectedAndMoved(t *testing.T) {
	t.Run("yes already selected", func(t *testing.T) {
		r, roots := trustRig(t, "/w")
		var pane *term.Pane
		r.tasks.spawnHook = func(p *term.Pane) {
			pane = p
			r.b.State[p.ID].Trust = &termtest.Trust{YesAboveNo: true, Yes: true}
		}
		x, err := r.new(t, nil, NewOpts{Harness: "agy", Trust: roots})
		if err != nil || x.Status != "running" {
			t.Fatalf("%+v %v", x, err)
		}
		if !r.b.State[pane.ID].Trust.Accepted {
			t.Fatal("the agy trust prompt was not accepted")
		}
		if got := strings.Join(keysOn(r, pane.ID), " "); !strings.HasPrefix(got, "enter") || strings.Contains(got, "up") || strings.Contains(got, "down") {
			t.Fatalf("expected only enter when Yes already selected, got keys %q", got)
		}
	})

	t.Run("moved to no then up to yes", func(t *testing.T) {
		r, roots := trustRig(t, "/w")
		var pane *term.Pane
		r.tasks.spawnHook = func(p *term.Pane) {
			pane = p
			r.b.State[p.ID].Trust = &termtest.Trust{YesAboveNo: true, Yes: false, Lag: 2}
		}
		x, err := r.new(t, nil, NewOpts{Harness: "agy", Trust: roots})
		if err != nil || x.Status != "running" {
			t.Fatalf("%+v %v", x, err)
		}
		if !r.b.State[pane.ID].Trust.Accepted {
			t.Fatal("the agy trust prompt was not accepted")
		}
		if got := strings.Join(keysOn(r, pane.ID), " "); !strings.HasPrefix(got, "up enter") {
			t.Fatalf("expected up enter for agy when No selected, got keys %q", got)
		}
	})

	t.Run("outside root refused", func(t *testing.T) {
		r, roots := trustRig(t, "/other")
		var pane *term.Pane
		r.tasks.spawnHook = func(p *term.Pane) {
			pane = p
			r.b.State[p.ID].Trust = &termtest.Trust{YesAboveNo: true, Yes: true}
		}
		_, err := r.new(t, nil, NewOpts{Harness: "agy", Trust: roots})
		wantCode(t, err, term.CodeGuard)
		if k := keysOn(r, pane.ID); len(k) != 0 || !r.b.State[pane.ID].Trust.Waiting() {
			t.Fatalf("pressed %q or exited unexpectedly", k)
		}
	})
}

type codexTrustBackend struct {
	*termtest.Fake
}

func (c *codexTrustBackend) NativeStatus(p *term.Pane) string {
	if st := c.Fake.State[p.ID]; st != nil && st.Trust.Waiting() {
		return "waiting: Waiting for approval"
	}
	return c.Fake.NativeStatus(p)
}

func TestCodexAcceptTrustMovesFromAdjacentOptions(t *testing.T) {
	t.Run("starts on review hooks (1 -> down -> 2 -> enter)", func(t *testing.T) {
		r, roots := trustRig(t, "/w")
		cb := &codexTrustBackend{Fake: r.b}
		r.tasks.Backend = cb
		r.tasks.Factory = func(string, map[string]string) (term.Backend, error) { return cb, nil }
		var pane *term.Pane
		r.tasks.spawnHook = func(p *term.Pane) {
			pane = p
			r.b.State[p.ID].Trust = &termtest.Trust{CodexHooks: true, Selected: 0, Lag: 2}
		}
		x, err := r.new(t, nil, NewOpts{Harness: "codex", Trust: roots})
		if err != nil || x.Status != "running" {
			t.Fatalf("%+v %v", x, err)
		}
		if !r.b.State[pane.ID].Trust.Accepted {
			t.Fatal("the codex hooks trust prompt was not accepted")
		}
		keys := strings.Join(keysOn(r, pane.ID), " ")
		if !strings.HasPrefix(keys, "down enter") || strings.ContainsAny(keys, "0123456789") {
			t.Fatalf("expected down enter without digits, got %q", keys)
		}
		entries, _, _ := (&Journal{Root: r.reg.Root}).Read(Filter{})
		found := false
		for _, e := range entries {
			if e.Event == "trust" && e.Error == "" && strings.Contains(e.Text, "/w (root /w)") {
				found = true
			}
		}
		if !found {
			t.Fatalf("no trust entry recorded: %+v", entries)
		}
	})

	t.Run("starts on no (3 -> up -> 2 -> enter)", func(t *testing.T) {
		r, roots := trustRig(t, "/w")
		cb := &codexTrustBackend{Fake: r.b}
		r.tasks.Backend = cb
		r.tasks.Factory = func(string, map[string]string) (term.Backend, error) { return cb, nil }
		var pane *term.Pane
		r.tasks.spawnHook = func(p *term.Pane) {
			pane = p
			r.b.State[p.ID].Trust = &termtest.Trust{CodexHooks: true, Selected: 2, Lag: 1}
		}
		x, err := r.new(t, nil, NewOpts{Harness: "codex", Trust: roots})
		if err != nil || x.Status != "running" {
			t.Fatalf("%+v %v", x, err)
		}
		if got := strings.Join(keysOn(r, pane.ID), " "); !strings.HasPrefix(got, "up enter") {
			t.Fatalf("expected up enter from option 3, got %q", got)
		}
	})

	t.Run("outside root refused", func(t *testing.T) {
		r, roots := trustRig(t, "/other")
		cb := &codexTrustBackend{Fake: r.b}
		r.tasks.Backend = cb
		r.tasks.Factory = func(string, map[string]string) (term.Backend, error) { return cb, nil }
		var pane *term.Pane
		r.tasks.spawnHook = func(p *term.Pane) {
			pane = p
			r.b.State[p.ID].Trust = &termtest.Trust{CodexHooks: true, Selected: 0}
		}
		_, err := r.new(t, nil, NewOpts{Harness: "codex", Trust: roots})
		wantCode(t, err, term.CodeGuard)
		if k := keysOn(r, pane.ID); len(k) != 0 || !r.b.State[pane.ID].Trust.Waiting() {
			t.Fatalf("pressed %q or exited unexpectedly", k)
		}
	})
}
