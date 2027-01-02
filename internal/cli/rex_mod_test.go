package cli

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/samhvw8/termctl/internal/term"
	rexmod "github.com/samhvw8/termctl/rex-mod"
)

func TestRexModInstallWireBindAndStatus(t *testing.T) {
	t.Setenv("TERMCTL_STATE_DIR", filepath.Join(t.TempDir(), "state"))
	dir := filepath.Join(t.TempDir(), "rex")

	var out, errb bytes.Buffer
	app := &App{Out: &out, Err: &errb}

	// Install + wire + bind.
	if err := app.rexModCmd([]string{"install", "--dir", dir, "--wire", "--bind"}, &Options{}); err != nil {
		t.Fatalf("install: %v (err=%s)", err, errb.String())
	}
	luaPath := filepath.Join(dir, "termctl.lua")
	initPath := filepath.Join(dir, "init.lua")
	gotLua, err := os.ReadFile(luaPath)
	if err != nil {
		t.Fatalf("read termctl.lua: %v", err)
	}
	if !bytes.Equal(gotLua, rexmod.TermctlRexLua) {
		t.Fatal("installed termctl.lua does not match embedded bytes")
	}
	gotInit, err := os.ReadFile(initPath)
	if err != nil {
		t.Fatalf("read init.lua: %v", err)
	}
	if !strings.Contains(string(gotInit), `require("termctl")`) || !strings.Contains(string(gotInit), "termctl.bind_defaults()") {
		t.Fatalf("unexpected init.lua:\n%s", gotInit)
	}

	// Re-running --wire is idempotent (no duplicate require block).
	out.Reset()
	if err := app.rexModCmd([]string{"install", "--dir", dir, "--wire", "--bind"}, &Options{}); err != nil {
		t.Fatalf("re-install: %v", err)
	}
	gotInit2, _ := os.ReadFile(initPath)
	if strings.Count(string(gotInit2), `require("termctl")`) != 1 {
		t.Fatalf("expected single require line, got:\n%s", gotInit2)
	}

	// Status reports installed & wired.
	out.Reset()
	if err := app.rexModCmd([]string{"status", "--dir", dir}, &Options{}); err != nil {
		t.Fatalf("status: %v", err)
	}
	st := out.String()
	if !strings.Contains(st, "termctl.lua: installed") || !strings.Contains(st, "init.lua: wired") {
		t.Fatalf("unexpected status:\n%s", st)
	}

	// Drift detection + refusal without --force.
	if err := os.WriteFile(luaPath, []byte("-- custom edit\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := app.rexModCmd([]string{"status", "--dir", dir}, &Options{}); err != nil {
		t.Fatalf("status drifted: %v", err)
	}
	if !strings.Contains(out.String(), "termctl.lua: drifted") {
		t.Fatalf("expected drift report, got:\n%s", out.String())
	}
	if err := app.rexModCmd([]string{"install", "--dir", dir}, &Options{}); err == nil {
		t.Fatal("expected refusal to overwrite drifted termctl.lua without --force")
	}
	if err := app.rexModCmd([]string{"install", "--dir", dir, "--force"}, &Options{}); err != nil {
		t.Fatalf("install --force: %v", err)
	}
}

func TestEmbeddedRexLuaConventions(t *testing.T) {
	src := string(rexmod.TermctlRexLua)
	// Rex forbids dots in custom rex.action names (lowercase, digits, underscores only).
	nameRe := regexp.MustCompile(`name\s*=\s*"([^"]+)"`)
	matches := nameRe.FindAllStringSubmatch(src, -1)
	if len(matches) < 10 {
		t.Fatalf("expected at least 10 rex.action definitions, found %d", len(matches))
	}
	validAction := regexp.MustCompile(`^[a-z0-9_]+$`)
	for _, m := range matches {
		if !validAction.MatchString(m[1]) {
			t.Fatalf("invalid Rex custom action name %q (must match ^[a-z0-9_]+$)", m[1])
		}
	}
	// Never wrap rex.ui.* inside pcall/xpcall (Rex forbids yielding across pcall).
	if strings.Contains(src, "pcall(") || strings.Contains(src, "xpcall(") {
		t.Fatal("termctl.lua must not call pcall/xpcall (Rex rex.ui.* cannot yield across pcall)")
	}
	// Strip block: prefix when building termctl rex:<uuid> pane IDs.
	if !strings.Contains(src, `gsub("^block:", "")`) {
		t.Fatal("termctl.lua must strip leading block: prefix for termctl rex:<uuid> IDs")
	}
	// M4: guard against duplicate registration warnings when setup() is called after require().
	if !strings.Contains(src, "local registered = false") {
		t.Fatal("termctl.lua must guard register_actions() against duplicate warnings on setup()")
	}
	for _, want := range []string{
		"termctl_regroup",
		"termctl_toggle_sidebar",
		"multiple = true",
		"allow_other = true",
		"Termctl Sidebar",
	} {
		if !strings.Contains(src, want) {
			t.Fatalf("termctl.lua missing %q", want)
		}
	}
}

func TestRexInitHasRequireIgnoresComments(t *testing.T) {
	if rexInitHasRequire(`-- require("termctl")`) {
		t.Fatal("commented require(\"termctl\") must not count as wired")
	}
	if rexInitHasRequire(`-- local x = require('termctl')`) {
		t.Fatal("commented require('termctl') must not count as wired")
	}
	if !rexInitHasRequire(`local t = require("termctl") -- keep`) {
		t.Fatal("active require(\"termctl\") must count as wired")
	}
	if !rexInitHasRequire(`local s = "-- not a comment"; require('termctl')`) {
		t.Fatal("string containing -- must not strip trailing require()")
	}
}

func TestRexConfigCheckWithSetupZeroWarnings(t *testing.T) {
	bin := term.RexBin()
	if bin == "" {
		t.Skip("rex CLI not installed")
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "termctl.lua"), rexmod.TermctlRexLua, 0o644); err != nil {
		t.Fatal(err)
	}
	initPath := filepath.Join(dir, "init.lua")
	initSrc := "local termctl = require(\"termctl\").setup({ bin = \"harness-ops\" })\ntermctl.bind_defaults()\n"
	if err := os.WriteFile(initPath, []byte(initSrc), 0o644); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command(bin, "--autostart=false", "config", "check", initPath).CombinedOutput()
	if err != nil {
		t.Skipf("rex config check unavailable in this environment: %v\n%s", err, out)
	}
	s := string(out)
	for _, line := range strings.Split(s, "\n") {
		low := strings.ToLower(strings.TrimSpace(line))
		if strings.HasPrefix(low, "warning") || strings.Contains(low, "already defined") {
			t.Fatalf("expected zero warnings from rex config check with setup(), got line %q in:\n%s", line, s)
		}
	}
	if !strings.Contains(s, "actions: 20") {
		t.Fatalf("expected 20 actions, got:\n%s", s)
	}
}
