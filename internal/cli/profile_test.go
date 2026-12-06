package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/samhvw8/termctl/internal/harness"
	"github.com/samhvw8/termctl/internal/term"
)

func TestProfileLsShowAndOverlay(t *testing.T) {
	t.Cleanup(harness.ResetProfiles)
	dir := t.TempDir()
	t.Setenv("TERMCTL_HARNESS_DIR", dir)

	e := newEnv(t)
	code, out, stderr := e.run("profile", "ls", "--json")
	if code != 0 {
		t.Fatalf("profile ls exit %d: %s", code, stderr)
	}
	var rows []profileLSRow
	if err := json.Unmarshal([]byte(out), &rows); err != nil {
		t.Fatalf("unmarshal profile ls: %v\n%s", err, out)
	}
	if len(rows) < 21 {
		t.Fatalf("expected >= 21 profiles, got %d", len(rows))
	}
	var foundAgy, foundCursor bool
	for _, r := range rows {
		if r.Name == "agy" {
			foundAgy = true
			if !r.HasTrust || !r.HasDialog || !r.Calibrated || r.Source != "built-in" {
				t.Fatalf("unexpected agy row: %+v", r)
			}
		}
		if r.Name == "cursor-agent" {
			foundCursor = true
		}
	}
	if !foundAgy || !foundCursor {
		t.Fatalf("missing expected profiles: agy=%v cursor-agent=%v", foundAgy, foundCursor)
	}

	// User overlay in TERMCTL_HARNESS_DIR overrides built-in fields and adds new harnesses.
	if err := os.WriteFile(filepath.Join(dir, "claude.toml"), []byte("stable_seconds = 2.75\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "mybot.toml"), []byte("processes = [\"mybot\"]\ncommand = \"mybot --tui\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	code, out, stderr = e.run("profile", "show", "claude", "--json")
	if code != 0 {
		t.Fatalf("profile show claude exit %d: %s", code, stderr)
	}
	var spec harness.ProfileSpec
	if err := json.Unmarshal([]byte(out), &spec); err != nil {
		t.Fatalf("unmarshal profile show: %v", err)
	}
	if spec.StableSeconds != 2.75 || spec.Trust == nil || spec.Dialog == nil {
		t.Fatalf("overlay show unexpected: %+v", spec)
	}

	code, out, stderr = e.run("profile", "show", "mybot")
	if code != 0 || !strings.Contains(out, "mybot --tui") {
		t.Fatalf("profile show mybot exit %d: %s / %s", code, out, stderr)
	}

	if code, _, _ := e.run("profile", "show", "does-not-exist"); code != term.CodeUsage {
		t.Fatalf("unknown profile exit %d, want %d", code, term.CodeUsage)
	}
}

func TestProfileTestFileAndPane(t *testing.T) {
	t.Cleanup(harness.ResetProfiles)
	t.Setenv("TERMCTL_HARNESS_DIR", t.TempDir())
	e := newEnv(t)

	screen := strings.Join([]string{
		"Accessing workspace:",
		"",
		"/tmp/agy-untrusted.w6ezsi",
		"",
		"Do you trust the contents of this project?",
		"",
		"Antigravity CLI requires permission to read, edit, and execute files here.",
		"",
		"> Yes, I trust this folder",
		"  No, exit",
		"",
		"  ↑/↓ Navigate · enter Confirm",
	}, "\n") + "\n"
	file := filepath.Join(t.TempDir(), "agy-trust.txt")
	if err := os.WriteFile(file, []byte(screen), 0o644); err != nil {
		t.Fatal(err)
	}

	code, out, stderr := e.run("profile", "test", "agy", "--file", file, "--json")
	if code != 0 {
		t.Fatalf("profile test --file exit %d: %s", code, stderr)
	}
	var res harness.ProfileTestResult
	if err := json.Unmarshal([]byte(out), &res); err != nil {
		t.Fatalf("unmarshal profile test: %v\n%s", err, out)
	}
	if res.Trust == nil || !res.Trust.YesSelected || res.InputFound {
		t.Fatalf("unexpected agy trust test result: %+v", res)
	}

	e.b.Panes[0].Process = "claude"
	e.b.State["fake:1"].Input = "hello draft"
	code, out, stderr = e.run("profile", "test", "claude", "--pane", "fake:1")
	if code != 0 || !strings.Contains(out, `draft="hello draft"`) {
		t.Fatalf("profile test --pane exit %d: %s / %s", code, out, stderr)
	}

	if code, _, _ := e.run("profile", "test", "claude"); code != term.CodeUsage {
		t.Fatalf("missing --pane/--file exit %d, want %d", code, term.CodeUsage)
	}
}

func TestMalformedExternalProfileRefusesCommandsButAllowsHelp(t *testing.T) {
	t.Cleanup(harness.ResetProfiles)
	dir := t.TempDir()
	t.Setenv("TERMCTL_HARNESS_DIR", dir)
	if err := os.WriteFile(filepath.Join(dir, "broken.toml"), []byte("unknown_field = 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	e := newEnv(t)
	if code, _, _ := e.run("--help"); code != 0 {
		t.Fatalf("--help with broken external profile exited %d, want 0", code)
	}
	if code, _, stderr := e.run("profile", "ls"); code != term.CodeUsage || !strings.Contains(stderr, "unknown key") {
		t.Fatalf("broken profile ls exit %d: %s", code, stderr)
	}
}
