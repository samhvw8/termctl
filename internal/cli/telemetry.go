package cli

import (
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/samhvw8/termctl/internal/harness"
	"github.com/samhvw8/termctl/internal/term"
)

var harnessSubcommands = map[string]bool{
	"task":             true,
	"scope":            true,
	"board":            true,
	"inbox":            true,
	"channel":          true,
	"profile":          true,
	"config":           true,
	"state":            true,
	"serve":            true,
	"herdr-mod":        true,
	"coordinator":      true,
	"meta-coordinator": true,
	"hook":             true,
	"telemetry":        true,
}

var termctlSubcommands = map[string]bool{
	"config": true,
}

// cliTelemetryInfo extracts only the canonical verb and backend flag — never positional targets,
// message bodies, or secret values.
func cliTelemetryInfo(bin string, argv []string) (cmd string, backend string, skip bool) {
	var pos []string
	for i := 0; i < len(argv); i++ {
		tok := argv[i]
		if tok == "--" {
			break
		}
		if tok == "-h" || tok == "--help" || tok == "--version" {
			return "", "", true
		}
		if tok == "--backend" || tok == "-b" {
			if i+1 < len(argv) {
				backend = argv[i+1]
				i++
			}
			continue
		}
		if strings.HasPrefix(tok, "--backend=") {
			backend = strings.TrimPrefix(tok, "--backend=")
			continue
		}
		if tok == "-L" || tok == "--socket" {
			if i+1 < len(argv) {
				i++
			}
			continue
		}
		if strings.HasPrefix(tok, "--socket=") {
			continue
		}
		if strings.HasPrefix(tok, "-") {
			// Skip flag values only if known? Avoid guessing; just don't record flag tokens as verbs.
			continue
		}
		pos = append(pos, tok)
		if len(pos) >= 2 {
			break
		}
	}
	if len(pos) == 0 {
		return "", "", true
	}
	first := pos[0]
	if first == "help" || first == "telemetry" || first == "watch" || first == "state" {
		return "", "", true
	}
	if first == "serve" {
		if len(pos) >= 2 && (pos[1] == "ensure" || pos[1] == "status" || pos[1] == "stop") {
			return "serve." + pos[1], backend, false
		}
		return "", "", true
	}
	subs := harnessSubcommands
	if bin == "termctl" {
		subs = termctlSubcommands
	}
	if subs[first] && len(pos) >= 2 {
		return first + "." + pos[1], backend, false
	}
	return first, backend, false
}

func (a *App) recordCLITelemetry(bin string, argv []string, code int, dur time.Duration, surface, harnessName, detail string) {
	cmd, backend, skip := cliTelemetryInfo(bin, argv)
	if skip {
		return
	}
	ev := "cli.cmd"
	if surface == "hook" {
		ev = "hook.run"
	}
	harness.NewTelemetryStore("", a.Clock).Record(harness.TelemetryEvent{
		Surface:    surface,
		Bin:        bin,
		Event:      ev,
		Cmd:        cmd,
		Backend:    backend,
		Harness:    harnessName,
		ExitCode:   code,
		OK:         code == 0,
		DurationMS: dur.Milliseconds(),
		ErrKind:    harness.ExitErrKind(code),
		Detail:     detail,
	})
}

const telemetryUsage = `usage: harness-ops telemetry [--days N] [--limit N] [--json] [--reset]

Summarize local operational telemetry stored in ~/.cache/termctl/telemetry.jsonl (or
$TERMCTL_STATE_DIR/telemetry.jsonl for isolated runs). Contains no prompts, message text, or secrets.
Set TERMCTL_TELEMETRY=0 to disable recording.
`

func (a *App) telemetryCmd(rest []string, _ *Options) error {
	p, err := parseArgs(rest, []string{"--json", "--reset"}, []string{"--days", "--limit"}, 0)
	if err != nil {
		return err
	}
	store := harness.NewTelemetryStore("", a.Clock)
	if p.bools["--reset"] {
		if err := store.Reset(); err != nil {
			return term.BackendErr("telemetry reset: %v", err)
		}
		if p.bools["--json"] {
			return json.NewEncoder(a.Out).Encode(map[string]any{"reset": true, "path": store.Path()})
		}
		fmt.Fprintf(a.Out, "telemetry reset: %s\n", store.Path())
		return nil
	}
	days := 7
	if raw := p.vals["--days"]; raw != "" {
		n, perr := strconv.Atoi(raw)
		if perr != nil || n < 0 {
			return term.UsageErr("invalid --days %q (want integer >= 0)", raw)
		}
		days = n
	}
	limit := 20
	if raw := p.vals["--limit"]; raw != "" {
		n, perr := strconv.Atoi(raw)
		if perr != nil || n <= 0 {
			return term.UsageErr("invalid --limit %q (want integer > 0)", raw)
		}
		limit = n
	}
	var sinceUnix int64
	if days > 0 {
		now := time.Now().Unix()
		if a.Clock != nil {
			now = int64(a.Clock.Now())
		}
		sinceUnix = now - int64(days)*86400
	}
	sum, err := store.Summarize(sinceUnix, limit)
	if err != nil {
		return term.BackendErr("telemetry read: %v", err)
	}
	if p.bools["--json"] {
		enc := json.NewEncoder(a.Out)
		enc.SetIndent("", "  ")
		return enc.Encode(sum)
	}
	a.printTelemetrySummary(sum, days)
	return nil
}

func (a *App) printTelemetrySummary(sum *harness.TelemetrySummary, days int) {
	path := sum.Path
	if path == "" {
		path = "(disabled or unset)"
	}
	window := "all"
	if days > 0 {
		window = fmt.Sprintf("last %dd", days)
	}
	fmt.Fprintf(a.Out, "Telemetry: %s (%d bytes, %s)\n", path, sum.SizeBytes, window)
	fmt.Fprintf(a.Out, "Total: %d  Errors: %d (%.1f%%)\n", sum.Total, sum.Errors, sum.ErrorRate*100)
	if harness.TelemetryDisabled() {
		fmt.Fprintln(a.Out, "Recording: disabled (TERMCTL_TELEMETRY=0)")
	}
	printMapLine := func(label string, m map[string]int) {
		if len(m) == 0 {
			return
		}
		keys := make([]string, 0, len(m))
		for k := range m {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		parts := make([]string, 0, len(keys))
		for _, k := range keys {
			parts = append(parts, fmt.Sprintf("%s=%d", k, m[k]))
		}
		fmt.Fprintf(a.Out, "%s: %s\n", label, strings.Join(parts, " "))
	}
	printMapLine("Surfaces", sum.BySurface)
	printMapLine("Backends", sum.ByBackend)
	printMapLine("Harnesses", sum.ByHarness)
	printMapLine("ErrKinds", sum.ByErrKind)
	if sum.LeadBusyNoWorkers > 0 {
		fmt.Fprintf(a.Out, "LeadBusyNoWorkers: %d\n", sum.LeadBusyNoWorkers)
	}
	if sum.Hooks.Total > 0 {
		fmt.Fprintf(a.Out, "Hooks: total=%d reminded=%d silent=%d p95=%dms\n", sum.Hooks.Total, sum.Hooks.Reminded, sum.Hooks.Silent, sum.Hooks.P95MS)
	}
	if sum.SSE.Sessions > 0 {
		fmt.Fprintf(a.Out, "SSE: sessions=%d pushes=%d avg=%dms\n", sum.SSE.Sessions, sum.SSE.TotalPushes, sum.SSE.AvgDurationMS)
	}
	printMapLine("Herdr", sum.Herdr)
	if len(sum.TopCommands) > 0 {
		fmt.Fprintf(a.Out, "\n%-8s %-28s %6s %5s %7s %7s\n", "SURFACE", "CMD", "COUNT", "ERR", "P50ms", "P95ms")
		for _, c := range sum.TopCommands {
			fmt.Fprintf(a.Out, "%-8s %-28s %6d %5d %7d %7d\n", c.Surface, c.Cmd, c.Count, c.Errors, c.P50MS, c.P95MS)
		}
	}
}
