package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/samhvw8/termctl/internal/term"
)

func TestHerdrModInstallAndStatus(t *testing.T) {
	t.Setenv("TERMCTL_STATE_DIR", filepath.Join(t.TempDir(), "state"))
	dir := filepath.Join(t.TempDir(), "mods")

	var out, errb bytes.Buffer
	app := &App{Out: &out, Err: &errb}
	if err := app.herdrModCmd([]string{"install", "--dir", dir}, &Options{}); err != nil {
		t.Fatalf("install: %v (err=%s)", err, errb.String())
	}
	for _, rel := range []string{
		"termctl-inbox/main.js",
		"termctl-inbox/sse.js",
		"termctl-inbox/helpers.js",
		"termctl-inbox/arrange.js",
		"termctl-inbox/role_dialog.js",
		"termctl-inbox/move_space.js",
		"termctl-inbox/views_shared.js",
		"termctl-inbox/views_workspaces.js",
		"termctl-inbox/mod.json",
		"termctl-pane/main.js",
		"termctl-pane/mod.json",
	} {
		if _, err := os.Stat(filepath.Join(dir, rel)); err != nil {
			t.Fatalf("expected installed file %s: %v", rel, err)
		}
	}
	// Verify mod.json parses cleanly and declares palette arrange commands.
	modRaw, err := os.ReadFile(filepath.Join(dir, "termctl-inbox", "mod.json"))
	if err != nil {
		t.Fatal(err)
	}
	var modMeta struct {
		Palette []struct {
			Title   string `json:"title"`
			Command string `json:"command"`
		} `json:"palette"`
	}
	if err := json.Unmarshal(modRaw, &modMeta); err != nil {
		t.Fatalf("termctl-inbox/mod.json invalid JSON: %v", err)
	}
	foundCmds := map[string]bool{}
	for _, pe := range modMeta.Palette {
		foundCmds[pe.Command] = true
	}
	for _, wantCmd := range []string{
		"termctl-inbox.arrange-cycle",
		"termctl-inbox.role-picker",
		"termctl-inbox.move-space",
		"termctl-inbox.move-space-next",
		"termctl-inbox.move-space-prev",
		"termctl-inbox.move-space-new",
		"termctl-inbox.role-lead",
		"termctl-inbox.role-sub-coord",
		"termctl-inbox.role-coord",
		"termctl-inbox.role-area-lead",
		"termctl-inbox.attach-folder",
		"termctl-inbox.attach-lead",
		"termctl-inbox.role-off",
		"termctl-inbox.adopt-tab",
		"termctl-inbox.toggle-auto-role",
		"termctl-inbox.jump-parent",
		"termctl-inbox.jump-coord",
		"termctl-inbox.next-pending",
		"termctl-inbox.archive-settled",
		"termctl-inbox.run-gc",
	} {
		if !foundCmds[wantCmd] {
			t.Fatalf("termctl-inbox/mod.json missing %s palette entry: %+v", wantCmd, modMeta.Palette)
		}
	}
	for _, jsRel := range []string{
		"termctl-inbox/arrange.js",
		"termctl-inbox/role_dialog.js",
		"termctl-inbox/move_space.js",
		"termctl-inbox/main.js",
		"termctl-pane/main.js",
	} {
		raw, err := os.ReadFile(filepath.Join(dir, jsRel))
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(raw), "setTimeout") {
			t.Fatalf("%s must not use setTimeout in Herdr GPUI runtime; use cx.sleep", jsRel)
		}
	}

	out.Reset()
	if err := app.herdrModCmd([]string{"status", "--dir", dir}, &Options{}); err != nil {
		t.Fatalf("status: %v", err)
	}
	got := out.String()
	if !strings.Contains(got, "termctl-inbox: installed") || !strings.Contains(got, "termctl-pane: installed") || !strings.Contains(got, "sse server: stopped") {
		t.Fatalf("unexpected status output:\n%s", got)
	}

	var inboxBuf strings.Builder
	for _, f := range []string{"main.js", "sse.js", "helpers.js", "views_shared.js", "views_workspaces.js"} {
		raw, err := os.ReadFile(filepath.Join(dir, "termctl-inbox", f))
		if err != nil {
			t.Fatal(err)
		}
		inboxBuf.Write(raw)
		inboxBuf.WriteByte('\n')
	}
	inboxJS := inboxBuf.String()
	for _, want := range []string{
		"/api/telemetry/summary",
		`openWorkspaceTab("mission")`,
		"close(_cx)",
		"on_size_change",
		"pane.focus",
		"toggle-stage",
		"layout.hide",
		"primaryCoordinator",
		"leadCoordinator",
		"★ LEAD ROUTER",
		"ROUTING TREE",
		"claimByPane",
		"/api/board",
		"board=all",
		"last_claim",
		"Force release",
		"items_stretch",
		"partitionScopeTasks",
		"actionErr",
		"cx.stop_propagation()",
		"tab.select",
		"termctl.workspaceTarget",
		"Factory Board",
		"Ops Deck",
		"Router Cockpit",
		"detectRecommendedLens",
		`openWorkspaceTab("factory")`,
		`openWorkspaceTab("ops")`,
		`openWorkspaceTab("router")`,
		"mc-dt-",
		"treeDrag",
		"treeDropTarget",
		"on_window_mouse_up",
	} {
		if !strings.Contains(inboxJS, want) {
			t.Errorf("termctl-inbox JS missing %q", want)
		}
	}
	if strings.Contains(inboxJS, "e.stop_propagation") {
		t.Errorf("termctl-inbox JS still contains e.stop_propagation no-op; use cx.stop_propagation()")
	}

	paneJS, err := os.ReadFile(filepath.Join(dir, "termctl-pane/main.js"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Mission", "scopeByPane", "→ Coord", "→ Lead", "★ LEAD ROUTER", "toggle-stage", "claimByPane", "Factory Board", "tab.select", "termctl.workspaceTarget"} {
		if !strings.Contains(string(paneJS), want) {
			t.Errorf("termctl-pane/main.js missing %q", want)
		}
	}
	if strings.Contains(string(paneJS), "!isCoordinator && !markRole && Boolean(claimInfo)") {
		t.Errorf("termctl-pane/main.js must not hide CLAIM pill behind !markRole on WORKER panes")
	}
}

func TestHerdrModLayoutGenerateIdempotentGuardForceAndDrift(t *testing.T) {
	t.Setenv("TERMCTL_STATE_DIR", filepath.Join(t.TempDir(), "state"))
	herdrHome := filepath.Join(t.TempDir(), "herdr-app")
	t.Setenv("HERDR_APP_HOME", herdrHome)
	modsDir := filepath.Join(herdrHome, "mods")
	layoutsDir := filepath.Join(herdrHome, "layouts")
	if err := os.MkdirAll(layoutsDir, 0o755); err != nil {
		t.Fatal(err)
	}

	mainJSON := `{
  "id": "root",
  "type": "row",
  "titlebar": "none",
  "traffic_lights": [12, 16],
  "options": {"pane_gaps": {"default": "off"}},
  "children": [
    {"id": "sidebar", "type": "column", "size": {"px": 268}, "children": []},
    {
      "id": "work",
      "type": "column",
      "children": [
        {
          "id": "main-tab",
          "type": "block",
          "content": {
            "tab": "active",
            "pane": {
              "header": {
                "content": {"mod": "sheet-pane"},
                "height": 32,
                "program_background": true
              }
            }
          }
        }
      ]
    }
  ]
}
`
	mainPath := filepath.Join(layoutsDir, "main.json")
	if err := os.WriteFile(mainPath, []byte(mainJSON), 0o644); err != nil {
		t.Fatal(err)
	}

	// Refuse shipped layout names.
	for _, shipped := range []string{"main", "terminals", "win98"} {
		var out, errb bytes.Buffer
		app := &App{Out: &out, Err: &errb}
		err := app.herdrModCmd([]string{"layout", "--name", shipped, "--layouts-dir", layoutsDir}, &Options{})
		var te *term.Error
		if !errors.As(err, &te) || te.Code != term.CodeGuard {
			t.Fatalf("shipped layout %q: expected CodeGuard, got %v", shipped, err)
		}
	}

	// --dry-run prints patched JSON without creating the file.
	var dryOut, dryErr bytes.Buffer
	app := &App{Out: &dryOut, Err: &dryErr}
	if err := app.herdrModCmd([]string{"layout", "--dry-run", "--layouts-dir", layoutsDir}, &Options{}); err != nil {
		t.Fatalf("dry-run: %v", err)
	}
	var dryDoc map[string]any
	if err := json.Unmarshal(dryOut.Bytes(), &dryDoc); err != nil {
		t.Fatalf("dry-run invalid JSON: %v\n%s", err, dryOut.String())
	}
	dstPath := filepath.Join(layoutsDir, "termctl.json")
	if _, err := os.Stat(dstPath); !os.IsNotExist(err) {
		t.Fatalf("dry-run should not write %s", dstPath)
	}

	// install --layout --switch installs mods, generates layout, and invokes switcher.
	oldSwitch := runHerdrSwitch
	var switched []string
	runHerdrSwitch = func(name string) error {
		switched = append(switched, name)
		return nil
	}
	t.Cleanup(func() { runHerdrSwitch = oldSwitch })

	var out, errb bytes.Buffer
	app = &App{Out: &out, Err: &errb}
	if err := app.herdrModCmd([]string{"install", "--layout", "--switch", "--dir", modsDir, "--layouts-dir", layoutsDir}, &Options{}); err != nil {
		t.Fatalf("install --layout --switch: %v (stderr=%s)", err, errb.String())
	}
	if len(switched) != 1 || switched[0] != "termctl" {
		t.Fatalf("expected switcher called with termctl, got %v", switched)
	}

	raw, err := os.ReadFile(dstPath)
	if err != nil {
		t.Fatal(err)
	}
	got := string(raw)
	for _, want := range []string{`"mod": "termctl-pane"`, `"id": "termctl-inbox-panel"`, `"mod": "termctl-inbox"`, `"px": 360`, `"title": "Herdr (termctl)"`, `"titlebar": "none"`, `"pane_gaps"`} {
		if !strings.Contains(got, want) {
			t.Errorf("generated termctl.json missing %s:\n%s", want, got)
		}
	}

	// Second run is idempotent and leaves no backup file.
	out.Reset()
	if err := app.herdrModCmd([]string{"layout", "--layouts-dir", layoutsDir}, &Options{}); err != nil {
		t.Fatalf("second layout run: %v", err)
	}
	if !strings.Contains(out.String(), "already up to date") {
		t.Fatalf("expected idempotent output, got: %s", out.String())
	}

	// Status reports up to date.
	out.Reset()
	if err := app.herdrModCmd([]string{"status", "--dir", modsDir, "--layouts-dir", layoutsDir}, &Options{}); err != nil {
		t.Fatalf("status: %v", err)
	}
	if !strings.Contains(out.String(), "layout termctl: up to date") {
		t.Fatalf("expected up to date status, got:\n%s", out.String())
	}

	// Hand-edit protection: differs and newer than main.json -> custom + guard without --force.
	customBytes := bytes.ReplaceAll(raw, []byte(`"px": 360`), []byte(`"px": 420`))
	if err := os.WriteFile(dstPath, customBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	future := time.Now().Add(10 * time.Second)
	_ = os.Chtimes(dstPath, future, future)

	out.Reset()
	if err := app.herdrModCmd([]string{"status", "--dir", modsDir, "--layouts-dir", layoutsDir}, &Options{}); err != nil {
		t.Fatalf("status custom: %v", err)
	}
	if !strings.Contains(out.String(), "installed (custom") {
		t.Fatalf("expected custom status, got:\n%s", out.String())
	}
	err = app.herdrModCmd([]string{"layout", "--layouts-dir", layoutsDir}, &Options{})
	var te *term.Error
	if !errors.As(err, &te) || te.Code != term.CodeGuard {
		t.Fatalf("expected CodeGuard refusing overwrite without --force, got %v", err)
	}

	// Source drift: main.json newer than termctl.json -> out of date.
	newer := future.Add(10 * time.Second)
	if err := os.Chtimes(mainPath, newer, newer); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := app.herdrModCmd([]string{"status", "--dir", modsDir, "--layouts-dir", layoutsDir}, &Options{}); err != nil {
		t.Fatalf("status drift: %v", err)
	}
	if !strings.Contains(out.String(), "out of date — main.json updated") {
		t.Fatalf("expected out of date status, got:\n%s", out.String())
	}

	// --force creates .bak-* backup and restores expected layout.
	out.Reset()
	if err := app.herdrModCmd([]string{"layout", "--force", "--layouts-dir", layoutsDir}, &Options{}); err != nil {
		t.Fatalf("layout --force: %v", err)
	}
	baks, err := filepath.Glob(dstPath + ".bak-*")
	if err != nil || len(baks) != 1 {
		t.Fatalf("expected 1 backup file, got %v (err=%v)", baks, err)
	}
	if !strings.Contains(out.String(), "backed up existing layout") {
		t.Fatalf("expected backup message, got: %s", out.String())
	}
}

func TestHookConfigPrintBinAndWrite(t *testing.T) {
	t.Setenv("TERMCTL_STATE_DIR", filepath.Join(t.TempDir(), "state"))
	var out, errb bytes.Buffer
	app := &App{Out: &out, Err: &errb}

	// Default stdout matches valid hooks.json with harness-ops.
	if err := app.hookCmd([]string{"config"}); err != nil {
		t.Fatalf("hook config: %v", err)
	}
	var doc map[string]any
	if err := json.Unmarshal(out.Bytes(), &doc); err != nil {
		t.Fatalf("invalid JSON: %v\n%s", err, out.String())
	}
	for _, want := range []string{"SessionStart", "UserPromptSubmit", "PostCompact", "harness-ops hook session-start", "harness-ops hook prompt", "harness-ops hook post-compact"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("hook config missing %q:\n%s", want, out.String())
		}
	}

	// --bin substitutes binary path (and quotes paths with spaces).
	out.Reset()
	if err := app.hookCmd([]string{"config", "--bin", "/opt/my tools/harness-ops"}); err != nil {
		t.Fatalf("hook config --bin: %v", err)
	}
	if !strings.Contains(out.String(), `\"/opt/my tools/harness-ops\" hook prompt`) {
		t.Fatalf("expected quoted binary path substitution, got:\n%s", out.String())
	}

	// --write creates, is idempotent, guards diffs without --force, overwrites with --force.
	dst := filepath.Join(t.TempDir(), "hooks", "hooks.json")
	out.Reset()
	if err := app.hookCmd([]string{"config", "--write", dst}); err != nil {
		t.Fatalf("hook config --write: %v", err)
	}
	if !strings.Contains(out.String(), "wrote hook config") {
		t.Fatalf("unexpected write output: %s", out.String())
	}
	out.Reset()
	if err := app.hookCmd([]string{"config", "--write", dst}); err != nil {
		t.Fatalf("hook config --write idempotent: %v", err)
	}
	if !strings.Contains(out.String(), "already up to date") {
		t.Fatalf("expected already up to date, got: %s", out.String())
	}
	err := app.hookCmd([]string{"config", "--bin", "/custom/harness-ops", "--write", dst})
	var te *term.Error
	if !errors.As(err, &te) || te.Code != term.CodeGuard {
		t.Fatalf("expected CodeGuard on differing hook config without --force, got %v", err)
	}
	out.Reset()
	if err := app.hookCmd([]string{"config", "--bin", "/custom/harness-ops", "--write", dst, "--force"}); err != nil {
		t.Fatalf("hook config --write --force: %v", err)
	}
	got, err := os.ReadFile(dst)
	if err != nil || !strings.Contains(string(got), "/custom/harness-ops hook prompt") {
		t.Fatalf("expected overwritten binary path, got %s (err=%v)", got, err)
	}
}
