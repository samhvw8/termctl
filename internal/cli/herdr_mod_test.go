package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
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
		"termctl-inbox/mod.json",
		"termctl-pane/main.js",
		"termctl-pane/mod.json",
	} {
		if _, err := os.Stat(filepath.Join(dir, rel)); err != nil {
			t.Fatalf("expected installed file %s: %v", rel, err)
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

	inboxJS, err := os.ReadFile(filepath.Join(dir, "termctl-inbox/main.js"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"/api/telemetry/summary", `mode: "mission"`, "close(_cx)", "on_size_change", "pane.focus", "toggle-stage", "layout.hide", "primaryCoordinator", "leadCoordinator", "★ LEAD ROUTER", "ROUTING TREE"} {
		if !strings.Contains(string(inboxJS), want) {
			t.Errorf("termctl-inbox/main.js missing %q", want)
		}
	}

	paneJS, err := os.ReadFile(filepath.Join(dir, "termctl-pane/main.js"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Mission", "scopeByPane", "→ Coord", "→ Lead", "★ LEAD ROUTER", "toggle-stage"} {
		if !strings.Contains(string(paneJS), want) {
			t.Errorf("termctl-pane/main.js missing %q", want)
		}
	}
}
