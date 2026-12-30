package harness

import (
	"bufio"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"testing"
	"time"
)

const (
	// DefaultTelemetryMaxBytes caps the active telemetry log before rotating to .1.
	DefaultTelemetryMaxBytes int64 = 5 * 1024 * 1024
	telemetryFile                  = "telemetry.jsonl"
	telemetryPrevFile              = "telemetry.jsonl.1"
	telemetryLockFile              = "telemetry.lock"
)

// TelemetryEvent captures anonymous local operational metrics without prompts, message text, or secrets.
type TelemetryEvent struct {
	T          int64  `json:"t"`
	Time       string `json:"time"`
	Surface    string `json:"surface"` // cli|hook|http|sse|herdr|web|tui
	Bin        string `json:"bin,omitempty"`
	Event      string `json:"event"`
	Cmd        string `json:"cmd,omitempty"`
	Backend    string `json:"backend,omitempty"`
	Harness    string `json:"harness,omitempty"`
	ExitCode   int    `json:"exit_code,omitempty"`
	HTTPStatus int    `json:"http_status,omitempty"`
	OK         bool   `json:"ok"`
	DurationMS int64  `json:"duration_ms"`
	ErrKind    string `json:"err_kind,omitempty"`
	Detail     string `json:"detail,omitempty"`
}

// CommandMetric aggregates count, error count, and latency percentiles for one command/route.
type CommandMetric struct {
	Cmd     string `json:"cmd"`
	Surface string `json:"surface"`
	Count   int    `json:"count"`
	Errors  int    `json:"errors"`
	P50MS   int64  `json:"p50_ms"`
	P95MS   int64  `json:"p95_ms"`
}

// HookTelemetry summarizes reminder hook executions.
type HookTelemetry struct {
	Total    int   `json:"total"`
	Reminded int   `json:"reminded"`
	Silent   int   `json:"silent"`
	P95MS    int64 `json:"p95_ms"`
}

// SSETelemetry summarizes /api/events stream sessions.
type SSETelemetry struct {
	Sessions      int   `json:"sessions"`
	TotalPushes   int   `json:"total_pushes"`
	AvgDurationMS int64 `json:"avg_duration_ms"`
}

// TelemetrySummary is the rolled-up report printed by `harness-ops telemetry`.
type TelemetrySummary struct {
	Path        string          `json:"path"`
	SinceUnix   int64           `json:"since_unix"`
	Total       int             `json:"total"`
	Errors      int             `json:"errors"`
	ErrorRate   float64         `json:"error_rate"`
	SizeBytes   int64           `json:"size_bytes"`
	BySurface         map[string]int  `json:"by_surface"`
	ByBackend         map[string]int  `json:"by_backend"`
	ByHarness         map[string]int  `json:"by_harness,omitempty"`
	ByErrKind         map[string]int  `json:"by_err_kind"`
	LeadBusyNoWorkers int             `json:"lead_busy_no_workers,omitempty"`
	TopCommands       []CommandMetric `json:"top_commands"`
	Hooks       HookTelemetry   `json:"hooks"`
	SSE         SSETelemetry    `json:"sse"`
	Herdr       map[string]int  `json:"herdr"`
}

// TelemetryDisabled reports whether local telemetry collection is turned off via TERMCTL_TELEMETRY.
func TelemetryDisabled() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("TERMCTL_TELEMETRY"))) {
	case "0", "false", "off", "no":
		return true
	default:
		return false
	}
}

// TelemetryDir resolves where telemetry.jsonl lives.
// Live runs write to ~/.cache/termctl (outside ~/.local/state/termctl) so Herdr's watchFolder
// fallback never enters an FSEvents spin loop.
func TelemetryDir(stateRoot string) string {
	if d := strings.TrimSpace(os.Getenv("TERMCTL_TELEMETRY_DIR")); d != "" {
		return d
	}
	if stateRoot != "" && IsIsolatedStateDir(stateRoot) {
		return stateRoot
	}
	if d := strings.TrimSpace(os.Getenv("TERMCTL_STATE_DIR")); d != "" && IsIsolatedStateDir(d) {
		return d
	}
	if testing.Testing() {
		return ""
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ""
	}
	return filepath.Join(home, ".cache", "termctl")
}

// SanitizeTelemetryToken keeps only [A-Za-z0-9._:/-] and caps length so raw text,
// prompts, newlines, quotes, or credentials can never enter telemetry.jsonl.
func SanitizeTelemetryToken(s string, maxLen int) string {
	if s == "" || maxLen <= 0 {
		return ""
	}
	var b strings.Builder
	b.Grow(min(len(s), maxLen))
	for i := 0; i < len(s) && b.Len() < maxLen; i++ {
		c := s[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') ||
			c == '.' || c == '_' || c == ':' || c == '/' || c == '-' {
			b.WriteByte(c)
		}
	}
	return b.String()
}

// ExitErrKind maps termctl/harness-ops exit codes to stable error-kind labels.
func ExitErrKind(code int) string {
	switch code {
	case 0:
		return ""
	case 1:
		return "backend"
	case 2:
		return "usage"
	case 4:
		return "draft"
	case 5:
		return "timeout"
	case 6:
		return "guard"
	case 7:
		return "dialog"
	default:
		return "error"
	}
}

// TelemetryStore appends, rotates, reads, resets, and summarizes local telemetry.jsonl files.
type TelemetryStore struct {
	Dir      string
	Clock    Clock
	MaxBytes int64
}

// NewTelemetryStore builds a store for the given state root ("" uses DefaultRoot/live rules).
func NewTelemetryStore(stateRoot string, clk Clock) *TelemetryStore {
	return &TelemetryStore{
		Dir:      TelemetryDir(stateRoot),
		Clock:    clk,
		MaxBytes: DefaultTelemetryMaxBytes,
	}
}

func (s *TelemetryStore) now() time.Time {
	if s == nil || s.Clock == nil {
		return time.Now()
	}
	return time.Unix(int64(s.Clock.Now()), 0)
}

func (s *TelemetryStore) maxBytes() int64 {
	if s == nil || s.MaxBytes <= 0 {
		return DefaultTelemetryMaxBytes
	}
	return s.MaxBytes
}

// Path returns the active telemetry.jsonl path, or "" when disabled/unconfigured.
func (s *TelemetryStore) Path() string {
	if s == nil || TelemetryDisabled() || s.Dir == "" {
		return ""
	}
	return filepath.Join(s.Dir, telemetryFile)
}

func (s *TelemetryStore) withLock(fn func() error) error {
	if err := os.MkdirAll(s.Dir, 0o755); err != nil {
		return err
	}
	lf, err := os.OpenFile(filepath.Join(s.Dir, telemetryLockFile), os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer lf.Close()
	if err := syscall.Flock(int(lf.Fd()), syscall.LOCK_EX); err != nil {
		return err
	}
	defer syscall.Flock(int(lf.Fd()), syscall.LOCK_UN)
	return fn()
}

// Record appends one sanitized event under an exclusive flock. Best-effort: never fails callers.
func (s *TelemetryStore) Record(ev TelemetryEvent) {
	if s == nil || TelemetryDisabled() || s.Dir == "" {
		return
	}
	if ev.T == 0 {
		ev.T = s.now().Unix()
	}
	ev.Time = time.Unix(ev.T, 0).Format(time.RFC3339)
	ev.Surface = SanitizeTelemetryToken(ev.Surface, 16)
	ev.Bin = SanitizeTelemetryToken(ev.Bin, 24)
	ev.Event = SanitizeTelemetryToken(ev.Event, 40)
	ev.Cmd = SanitizeTelemetryToken(ev.Cmd, 64)
	ev.Backend = SanitizeTelemetryToken(ev.Backend, 24)
	ev.Harness = SanitizeTelemetryToken(ev.Harness, 24)
	ev.ErrKind = SanitizeTelemetryToken(ev.ErrKind, 24)
	ev.Detail = SanitizeTelemetryToken(ev.Detail, 48)
	if ev.DurationMS < 0 {
		ev.DurationMS = 0
	}
	if ev.Event == "" || ev.Surface == "" {
		return
	}
	line, err := json.Marshal(ev)
	if err != nil {
		return
	}
	line = append(line, '\n')

	_ = s.withLock(func() error {
		path := filepath.Join(s.Dir, telemetryFile)
		if st, err := os.Stat(path); err == nil && st.Size() >= s.maxBytes() {
			_ = os.Rename(path, filepath.Join(s.Dir, telemetryPrevFile))
		}
		f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			return err
		}
		_, werr := f.Write(line)
		if cerr := f.Close(); werr == nil {
			werr = cerr
		}
		return werr
	})
}

// Read returns events from telemetry.jsonl.1 and telemetry.jsonl with T >= sinceUnix.
func (s *TelemetryStore) Read(sinceUnix int64) ([]TelemetryEvent, error) {
	if s == nil || s.Dir == "" {
		return nil, nil
	}
	var out []TelemetryEvent
	for _, name := range []string{telemetryPrevFile, telemetryFile} {
		path := filepath.Join(s.Dir, name)
		f, err := os.Open(path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		sc := bufio.NewScanner(f)
		sc.Buffer(make([]byte, 16*1024), 256*1024)
		for sc.Scan() {
			raw := sc.Bytes()
			if len(raw) == 0 {
				continue
			}
			var ev TelemetryEvent
			if err := json.Unmarshal(raw, &ev); err != nil {
				continue
			}
			if ev.T >= sinceUnix {
				out = append(out, ev)
			}
		}
		_ = f.Close()
	}
	return out, nil
}

// Reset removes telemetry.jsonl and telemetry.jsonl.1 under lock.
func (s *TelemetryStore) Reset() error {
	if s == nil || s.Dir == "" {
		return nil
	}
	return s.withLock(func() error {
		for _, name := range []string{telemetryFile, telemetryPrevFile} {
			if err := os.Remove(filepath.Join(s.Dir, name)); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
		}
		return nil
	})
}

// Summarize aggregates telemetry events with T >= sinceUnix.
func (s *TelemetryStore) Summarize(sinceUnix int64, topN int) (*TelemetrySummary, error) {
	if topN <= 0 {
		topN = 20
	}
	sum := &TelemetrySummary{
		SinceUnix:   sinceUnix,
		BySurface:   map[string]int{},
		ByBackend:   map[string]int{},
		ByHarness:   map[string]int{},
		ByErrKind:   map[string]int{},
		TopCommands: []CommandMetric{},
		Herdr:       map[string]int{},
	}
	if s == nil || s.Dir == "" {
		return sum, nil
	}
	sum.Path = filepath.Join(s.Dir, telemetryFile)
	for _, name := range []string{telemetryPrevFile, telemetryFile} {
		if st, err := os.Stat(filepath.Join(s.Dir, name)); err == nil {
			sum.SizeBytes += st.Size()
		}
	}

	events, err := s.Read(sinceUnix)
	if err != nil {
		return nil, err
	}

	type cmdKey struct{ surface, cmd string }
	type cmdAcc struct {
		count  int
		errors int
		durs   []int64
	}
	cmds := map[cmdKey]*cmdAcc{}
	var hookDurs []int64
	var sseDurSum int64

	for _, ev := range events {
		sum.Total++
		if !ev.OK {
			sum.Errors++
		}
		sum.BySurface[ev.Surface]++
		if ev.Backend != "" {
			sum.ByBackend[ev.Backend]++
		}
		if ev.Harness != "" {
			sum.ByHarness[ev.Harness]++
		}
		if ev.ErrKind != "" {
			sum.ByErrKind[ev.ErrKind]++
		}
		if ev.Event == "lead.busy_no_workers" {
			sum.LeadBusyNoWorkers++
		}
		if ev.Cmd != "" {
			k := cmdKey{surface: ev.Surface, cmd: ev.Cmd}
			acc := cmds[k]
			if acc == nil {
				acc = &cmdAcc{}
				cmds[k] = acc
			}
			acc.count++
			if !ev.OK {
				acc.errors++
			}
			acc.durs = append(acc.durs, ev.DurationMS)
		}
		if ev.Surface == "hook" {
			sum.Hooks.Total++
			switch ev.Detail {
			case "reminded":
				sum.Hooks.Reminded++
			case "silent":
				sum.Hooks.Silent++
			}
			hookDurs = append(hookDurs, ev.DurationMS)
		}
		if ev.Event == "sse.session" {
			sum.SSE.Sessions++
			sseDurSum += ev.DurationMS
			if n, ok := parseDetailInt(ev.Detail, "pushes:"); ok {
				sum.SSE.TotalPushes += n
			}
		}
		if ev.Surface == "herdr" && strings.HasPrefix(ev.Event, "herdr.") {
			key := ev.Event
			if ev.Detail != "" {
				key += ":" + ev.Detail
			}
			sum.Herdr[key]++
		}
	}

	if sum.Total > 0 {
		sum.ErrorRate = float64(sum.Errors) / float64(sum.Total)
	}
	sum.Hooks.P95MS = percentile(hookDurs, 95)
	if sum.SSE.Sessions > 0 {
		sum.SSE.AvgDurationMS = sseDurSum / int64(sum.SSE.Sessions)
	}

	for k, acc := range cmds {
		sum.TopCommands = append(sum.TopCommands, CommandMetric{
			Cmd:     k.cmd,
			Surface: k.surface,
			Count:   acc.count,
			Errors:  acc.errors,
			P50MS:   percentile(acc.durs, 50),
			P95MS:   percentile(acc.durs, 95),
		})
	}
	sort.Slice(sum.TopCommands, func(i, j int) bool {
		if sum.TopCommands[i].Count != sum.TopCommands[j].Count {
			return sum.TopCommands[i].Count > sum.TopCommands[j].Count
		}
		if sum.TopCommands[i].Surface != sum.TopCommands[j].Surface {
			return sum.TopCommands[i].Surface < sum.TopCommands[j].Surface
		}
		return sum.TopCommands[i].Cmd < sum.TopCommands[j].Cmd
	})
	if len(sum.TopCommands) > topN {
		sum.TopCommands = sum.TopCommands[:topN]
	}
	return sum, nil
}

func percentile(vals []int64, p int) int64 {
	if len(vals) == 0 {
		return 0
	}
	cp := make([]int64, len(vals))
	copy(cp, vals)
	sort.Slice(cp, func(i, j int) bool { return cp[i] < cp[j] })
	if p <= 0 {
		return cp[0]
	}
	if p >= 100 {
		return cp[len(cp)-1]
	}
	idx := (len(cp)*p + 99) / 100 - 1
	if idx < 0 {
		idx = 0
	}
	if idx >= len(cp) {
		idx = len(cp) - 1
	}
	return cp[idx]
}

func parseDetailInt(detail, prefix string) (int, bool) {
	if !strings.HasPrefix(detail, prefix) {
		return 0, false
	}
	raw := strings.TrimPrefix(detail, prefix)
	if raw == "" {
		return 0, false
	}
	n := 0
	for i := 0; i < len(raw); i++ {
		if raw[i] < '0' || raw[i] > '9' {
			return 0, false
		}
		n = n*10 + int(raw[i]-'0')
	}
	return n, true
}
