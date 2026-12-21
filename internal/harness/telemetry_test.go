package harness

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/samhvw8/termctl/internal/termtest"
)

func TestTelemetryRecordReadSummarize(t *testing.T) {
	dir := t.TempDir()
	clk := &termtest.Clock{T: 1700000000}
	s := NewTelemetryStore(dir, clk)

	// Record CLI, hook, SSE, and Herdr events.
	for i, d := range []int64{10, 20, 30, 40, 100} {
		s.Record(TelemetryEvent{
			Surface:    "cli",
			Bin:        "harness-ops",
			Event:      "cli.cmd",
			Cmd:        "task.ls",
			Backend:    "tmux",
			ExitCode:   0,
			OK:         true,
			DurationMS: d,
		})
		clk.Sleep(float64(i + 1))
	}
	s.Record(TelemetryEvent{
		Surface:    "cli",
		Bin:        "harness-ops",
		Event:      "cli.cmd",
		Cmd:        "task.send",
		Backend:    "tmux",
		ExitCode:   6,
		OK:         false,
		DurationMS: 55,
		ErrKind:    ExitErrKind(6),
	})
	s.Record(TelemetryEvent{
		Surface:    "hook",
		Bin:        "harness-ops",
		Event:      "hook.run",
		Cmd:        "hook.prompt",
		Harness:    "claude",
		OK:         true,
		DurationMS: 12,
		Detail:     "reminded",
	})
	s.Record(TelemetryEvent{
		Surface:    "hook",
		Bin:        "harness-ops",
		Event:      "hook.run",
		Cmd:        "hook.prompt",
		Harness:    "agy",
		OK:         true,
		DurationMS: 4,
		Detail:     "silent",
	})
	s.Record(TelemetryEvent{
		Surface:    "herdr",
		Event:      "sse.session",
		Cmd:        "GET/api/events",
		OK:         true,
		DurationMS: 4000,
		Detail:     "pushes:7",
	})
	s.Record(TelemetryEvent{
		Surface:    "herdr",
		Event:      "herdr.tab",
		OK:         true,
		DurationMS: 0,
		Detail:     "tab:board",
	})

	sum, err := s.Summarize(1700000000, 10)
	if err != nil {
		t.Fatal(err)
	}
	if sum.Total != 10 || sum.Errors != 1 {
		t.Fatalf("unexpected totals: total=%d errors=%d", sum.Total, sum.Errors)
	}
	if sum.BySurface["cli"] != 6 || sum.BySurface["hook"] != 2 || sum.BySurface["herdr"] != 2 {
		t.Fatalf("unexpected by_surface: %#v", sum.BySurface)
	}
	if sum.ByBackend["tmux"] != 6 || sum.ByErrKind["guard"] != 1 {
		t.Fatalf("unexpected backend/errKind: %#v %#v", sum.ByBackend, sum.ByErrKind)
	}
	if len(sum.TopCommands) == 0 || sum.TopCommands[0].Cmd != "task.ls" || sum.TopCommands[0].P50MS != 30 || sum.TopCommands[0].P95MS != 100 {
		t.Fatalf("unexpected top command: %#v", sum.TopCommands)
	}
	if sum.Hooks.Total != 2 || sum.Hooks.Reminded != 1 || sum.Hooks.Silent != 1 || sum.Hooks.P95MS != 12 {
		t.Fatalf("unexpected hooks: %#v", sum.Hooks)
	}
	if sum.SSE.Sessions != 1 || sum.SSE.TotalPushes != 7 || sum.SSE.AvgDurationMS != 4000 {
		t.Fatalf("unexpected sse: %#v", sum.SSE)
	}
	if sum.Herdr["herdr.tab:tab:board"] != 1 {
		t.Fatalf("unexpected herdr: %#v", sum.Herdr)
	}
	if sum.SizeBytes <= 0 {
		t.Fatalf("expected positive size_bytes, got %d", sum.SizeBytes)
	}

	// TERMCTL_TELEMETRY=0 disables recording without error.
	t.Setenv("TERMCTL_TELEMETRY", "0")
	s.Record(TelemetryEvent{Surface: "cli", Event: "cli.cmd", Cmd: "ignored", OK: true})
	events, err := s.Read(0)
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 10 {
		t.Fatalf("disabled telemetry should not record, got %d events", len(events))
	}

	if err := s.Reset(); err != nil {
		t.Fatal(err)
	}
	events, err = s.Read(0)
	if err != nil || len(events) != 0 {
		t.Fatalf("expected 0 events after reset, got %d err=%v", len(events), err)
	}
}

func TestTelemetryRotation(t *testing.T) {
	dir := t.TempDir()
	clk := &termtest.Clock{T: 1700001000}
	s := &TelemetryStore{Dir: dir, Clock: clk, MaxBytes: 512}

	for i := 0; i < 12; i++ {
		s.Record(TelemetryEvent{
			Surface:    "cli",
			Bin:        "harness-ops",
			Event:      "cli.cmd",
			Cmd:        "task.ls",
			Backend:    "tmux",
			OK:         true,
			DurationMS: int64(i + 1),
		})
	}

	if _, err := os.Stat(filepath.Join(dir, telemetryPrevFile)); err != nil {
		t.Fatalf("expected rotated %s: %v", telemetryPrevFile, err)
	}
	events, err := s.Read(0)
	if err != nil {
		t.Fatal(err)
	}
	if len(events) < 4 {
		t.Fatalf("expected events across rotated + active files, got %d", len(events))
	}
}

func TestTelemetrySanitizationAndTestIsolation(t *testing.T) {
	// Inside `go test` with no TERMCTL_TELEMETRY_DIR and no TERMCTL_STATE_DIR, TelemetryDir returns "" safely.
	t.Setenv("TERMCTL_TELEMETRY_DIR", "")
	t.Setenv("TERMCTL_STATE_DIR", "")
	if got := TelemetryDir(""); got != "" {
		t.Fatalf("expected empty telemetry dir under go test without isolated env, got %q", got)
	}

	dir := t.TempDir()
	s := NewTelemetryStore(dir, &termtest.Clock{T: 1700002000})
	s.Record(TelemetryEvent{
		Surface:    "cli\n",
		Bin:        "harness-ops",
		Event:      "cli.cmd",
		Cmd:        "task.send secret token\n\"quoted\"",
		Detail:     "msg=hello world ghp_abc",
		OK:         true,
		DurationMS: -5,
	})

	raw, err := os.ReadFile(filepath.Join(dir, telemetryFile))
	if err != nil {
		t.Fatal(err)
	}
	line := strings.TrimSpace(string(raw))
	if strings.Contains(line, "\n") || strings.Contains(line, "hello world") || strings.Contains(line, `"quoted"`) {
		t.Fatalf("unsanitized telemetry line: %q", line)
	}
	events, err := s.Read(0)
	if err != nil || len(events) != 1 {
		t.Fatalf("expected 1 event, got %d err=%v", len(events), err)
	}
	if events[0].DurationMS != 0 {
		t.Fatalf("expected negative duration clamped to 0, got %d", events[0].DurationMS)
	}
}
