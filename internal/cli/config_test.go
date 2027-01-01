package cli

import (
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/samhvw8/termctl/internal/term"
)

// withConfig points the config at a file with body ("" leaves no file) and returns its path.
func withConfig(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config")
	if body != "" {
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("TERMCTL_CONFIG", path)
	return path
}

// backendsAsked records the backend name each OpenBackend call got.
func backendsAsked(e *env) *[]string {
	var asked []string
	open := e.app.OpenBackend
	e.app.OpenBackend = func(o *Options, target string) (term.Backend, error) {
		asked = append(asked, o.Backend)
		return open(o, target)
	}
	return &asked
}

func TestSpawnBackendSettingPicksTheBackendForNewPanes(t *testing.T) {
	withConfig(t, "# where new agents open\nspawn-backend = rex\n")
	e := newEnv(t)
	asked := backendsAsked(e)
	var watcher []string
	e.app.StartWatcher = func(o *Options, _ string) error { watcher = append(watcher, o.Backend); return nil }

	if code, _, stderr := e.run("spawn", "generic", "--where", "tab", "--cwd", "/w/x", "--command", "c", "--prompt", "go", "--timeout", "5"); code != 0 {
		t.Fatal(code, stderr)
	}
	if (*asked)[0] != "rex" || len(watcher) != 1 || watcher[0] != "rex" {
		t.Fatalf("spawn opened %v, watcher %v; want rex for both", *asked, watcher)
	}
	*asked = nil
	if code, _, stderr := e.run("msg", "target", "hi"); code != 0 || (*asked)[0] != "" {
		t.Fatalf("msg must route by its target, not the spawn backend: %d %v %s", code, *asked, stderr)
	}
	*asked = nil
	if code, _, stderr := e.run("--backend", "tmux", "spawn", "generic", "--where", "tab", "--cwd", "/w/x", "--command", "c", "--timeout", "5"); code != 0 || (*asked)[0] != "tmux" {
		t.Fatalf("--backend must win over the file: %d %v %s", code, *asked, stderr)
	}
	t.Setenv("TERMCTL_SPAWN_BACKEND", "hc")
	*asked = nil
	if code, _, stderr := e.run("spawn", "generic", "--where", "tab", "--cwd", "/w/x", "--command", "c", "--timeout", "5"); code != 0 || (*asked)[0] != "hc" {
		t.Fatalf("the env must win over the file: %d %v %s", code, *asked, stderr)
	}
}

func TestSpawnBackendSettingAppliesToTaskNewButNotReuse(t *testing.T) {
	withConfig(t, "spawn-backend = rex\n")
	e := newEnv(t)
	asked := backendsAsked(e)
	if code, _, stderr := e.run("task", "new", "generic", "--title", "t", "--brief", "b", "--where", "tab", "--cwd", "/w/x", "--command", "c", "--timeout", "5"); code != 0 || (*asked)[0] != "rex" {
		t.Fatalf("task new: %d %v %s", code, *asked, stderr)
	}
	*asked = nil
	e.run("task", "new", "generic", "--title", "t2", "--brief", "b", "--reuse", "target", "--timeout", "5")
	if len(*asked) == 0 || (*asked)[0] != "" {
		t.Fatalf("task new --reuse routes by the pane it reuses: %v", *asked)
	}
}

func TestBadConfigIsRefusedWithItsLine(t *testing.T) {
	for body, want := range map[string]string{
		"spawn-backend = kitty\n": "line 1: spawn-backend: unknown backend 'kitty'",
		"\nspawn-bakend = hc\n":   "line 2: unknown config key 'spawn-bakend'",
		"spawn-backend hc\n":      "line 1: want key = value",
	} {
		withConfig(t, body)
		e := newEnv(t)
		code, _, stderr := e.run("spawn", "generic", "--where", "tab", "--cwd", "/w/x", "--command", "c")
		if code != 2 || !strings.Contains(stderr, want) || len(e.b.Spawned) != 0 {
			t.Errorf("%q: exit %d %q, want exit 2 with %q and no pane", body, code, stderr, want)
		}
	}
}

func TestConfigSetGetUnsetKeepsOtherLines(t *testing.T) {
	path := withConfig(t, "# mine\nspawn-backend = tmux\n")
	e := newEnv(t)
	if code, out, stderr := e.run("config", "set", "spawn-backend", "hc"); code != 0 || !strings.Contains(out, "spawn-backend = hc") {
		t.Fatal(code, out, stderr)
	}
	if data, _ := os.ReadFile(path); string(data) != "# mine\nspawn-backend = hc\n" {
		t.Fatalf("file: %q", data)
	}
	if code, out, _ := e.run("config", "get", "spawn-backend"); code != 0 || out != "hc\n" {
		t.Fatal(code, out)
	}
	if code, out, _ := e.run("config"); code != 0 || !strings.Contains(out, "spawn-backend = hc\t# "+path) {
		t.Fatalf("config list: %d %q", code, out)
	}
	if code, _, stderr := e.run("config", "set", "spawn-backend", "kitty"); code != 2 || !strings.Contains(stderr, "unknown backend") {
		t.Fatal(code, stderr)
	}
	if code, _, _ := e.run("config", "unset", "spawn-backend"); code != 0 {
		t.Fatal(code)
	}
	if data, _ := os.ReadFile(path); string(data) != "# mine\n" {
		t.Fatalf("after unset: %q", data)
	}
	t.Setenv("TMUX", "/tmp/x,1,0")
	t.Setenv("HC_TERMINAL_ID", "")
	t.Setenv("REX_SESSION", "")
	if code, out, _ := e.run("config"); code != 0 || !strings.Contains(out, "spawn-backend = tmux\t# default: the terminal you run in") {
		t.Fatalf("config list after unset: %q", out)
	}
	// termctl has the same command and reads the same file
	if code := e.app.Termctl([]string{"config", "set", "spawn-backend", "rex"}); code != 0 {
		t.Fatal(code, e.err.String())
	}
	if data, _ := os.ReadFile(path); string(data) != "# mine\nspawn-backend = rex\n" {
		t.Fatalf("termctl config set: %q", data)
	}
}

func TestConfigSetMakesTheFolder(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a", "b", "config")
	t.Setenv("TERMCTL_CONFIG", path)
	e := newEnv(t)
	if code, _, stderr := e.run("config", "set", "spawn-backend", "hc"); code != 0 {
		t.Fatal(code, stderr)
	}
	if data, _ := os.ReadFile(path); string(data) != "spawn-backend = hc\n" {
		t.Fatalf("%q", data)
	}
}

func TestLsMineAlsoListsTheSpawnBackend(t *testing.T) {
	withConfig(t, "spawn-backend = hc\n")
	e := newEnv(t)
	asked := backendsAsked(e)
	if code, _, stderr := e.run("ls", "--mine"); code != 0 {
		t.Fatal(code, stderr)
	}
	if strings.Join(*asked, ",") != ",hc" {
		t.Fatalf("ls --mine opened %v, want the env backend then hc", *asked)
	}
	*asked = nil
	e.run("ls")
	if strings.Join(*asked, ",") != "" {
		t.Fatalf("plain ls stays on your terminal: %v", *asked)
	}
}

func TestBatchWindowConfigSetGetUnsetAndValidation(t *testing.T) {
	path := withConfig(t, "")
	t.Setenv("TERMCTL_BATCH_WINDOW", "")
	e := newEnv(t)

	if code, out, stderr := e.run("config"); code != 0 || !strings.Contains(out, "batch-window = auto\t# default;") {
		t.Fatalf("default config list: %d out=%q err=%q", code, out, stderr)
	}
	if code, out, stderr := e.run("config", "set", "batch-window", "auto"); code != 0 || !strings.Contains(out, "batch-window = auto") {
		t.Fatalf("set batch-window auto: %d out=%q err=%q", code, out, stderr)
	}
	t.Setenv("TERMCTL_BATCH_WINDOW", "auto")
	if code, out, _ := e.run("config", "get", "batch-window"); code != 0 || out != "auto\n" {
		t.Fatalf("env auto override: %d out=%q", code, out)
	}
	t.Setenv("TERMCTL_BATCH_WINDOW", "")
	if code, out, stderr := e.run("config", "set", "batch-window", "5s"); code != 0 || !strings.Contains(out, "batch-window = 5s") {
		t.Fatalf("set batch-window: %d out=%q err=%q", code, out, stderr)
	}
	if code, out, stderr := e.run("config", "get", "batch-window"); code != 0 || out != "5s\n" {
		t.Fatalf("get batch-window: %d out=%q err=%q", code, out, stderr)
	}
	t.Setenv("TERMCTL_BATCH_WINDOW", "2s")
	if code, out, _ := e.run("config", "get", "batch-window"); code != 0 || out != "2s\n" {
		t.Fatalf("env override: %d out=%q", code, out)
	}
	t.Setenv("TERMCTL_BATCH_WINDOW", "")
	if code, _, stderr := e.run("config", "unset", "batch-window"); code != 0 {
		t.Fatalf("unset: %d err=%q", code, stderr)
	}
	if data, _ := os.ReadFile(path); string(data) != "" {
		t.Fatalf("after unset: %q", data)
	}
	for _, bad := range []string{"-1", "-1s", "90s", "nope"} {
		if code, _, _ := e.run("config", "set", "batch-window", bad); code != 2 {
			t.Fatalf("expected exit 2 for %q, got %d", bad, code)
		}
	}
}

func TestMsgQueueFlagsAndDirectFlush(t *testing.T) {
	t.Setenv("TERMCTL_BATCH_WINDOW", "3s")
	e := newEnv(t)
	e.app.Factory = func(string, map[string]string) (term.Backend, error) { return e.b, nil }

	for _, bad := range [][]string{
		{"msg", "--queue", "--no-queue", "target", "hi"},
		{"msg", "--queue", "--clear-first", "target", "hi"},
		{"msg", "--queue", "--force", "target", "hi"},
		{"msg", "--queue", "--defer", "target", "hi"},
	} {
		if code, _, stderr := e.run(bad...); code != 2 || !strings.Contains(stderr, "--queue") {
			t.Fatalf("%v: exit %d err=%q", bad, code, stderr)
		}
	}

	// Without a running watcher for target, plain send and send --queue flush immediately so nothing is stranded.
	if code, out, stderr := e.run("send", "target", "unwatched", "direct"); code != 0 || !strings.Contains(out, "sent to") {
		t.Fatalf("unwatched send: %d out=%q err=%q", code, out, stderr)
	}
	if code, out, stderr := e.run("send", "--queue", "target", "hello", "batch"); code != 0 || !strings.Contains(out, "sent to") {
		t.Fatalf("send --queue: %d out=%q err=%q", code, out, stderr)
	}
	got := e.b.Texts(e.b.Panes[0].ID)
	if len(got) != 2 || !strings.Contains(got[0], "unwatched direct") || !strings.Contains(got[1], "hello batch") {
		t.Fatalf("target texts: %v", got)
	}

	// With a wakeable watcher on target and batch-window > 0, send auto-queues (opt-out) while --no-queue bypasses it.
	sigCh := make(chan os.Signal, 8)
	signal.Notify(sigCh, syscall.SIGUSR1)
	defer signal.Stop(sigCh)
	lockDir := filepath.Join(os.Getenv("TERMCTL_STATE_DIR"), "watch")
	if err := os.MkdirAll(lockDir, 0o755); err != nil {
		t.Fatal(err)
	}
	lockFile, err := os.OpenFile(filepath.Join(lockDir, "fake_1.lock"), os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	if err := syscall.Flock(int(lockFile.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		lockFile.Close()
		t.Fatal(err)
	}
	_, _ = fmt.Fprintf(lockFile, "%d wake\n", os.Getpid())
	defer lockFile.Close()

	if code, out, stderr := e.run("send", "target", "auto", "queued"); code != 0 || !strings.Contains(out, "queued for") {
		t.Fatalf("auto-queue send: %d out=%q err=%q", code, out, stderr)
	}
	t.Setenv("TERMCTL_BATCH_WINDOW", "auto")
	if code, out, stderr := e.run("send", "target", "adaptive", "queued"); code != 0 || !strings.Contains(out, "queued for") {
		t.Fatalf("adaptive auto-queue send: %d out=%q err=%q", code, out, stderr)
	}
	t.Setenv("TERMCTL_BATCH_WINDOW", "3s")
	if len(e.b.Texts(e.b.Panes[0].ID)) != 2 {
		t.Fatalf("auto-queued message should not type immediately: %v", e.b.Texts(e.b.Panes[0].ID))
	}
	if code, out, stderr := e.run("send", "--no-queue", "target", "bypass", "queue"); code != 0 || !strings.Contains(out, "sent to") {
		t.Fatalf("send --no-queue: %d out=%q err=%q", code, out, stderr)
	}
	got = e.b.Texts(e.b.Panes[0].ID)
	if len(got) != 3 || !strings.Contains(got[2], "bypass queue") {
		t.Fatalf("--no-queue should type immediately: %v", got)
	}
}

func TestPerHarnessConfigCLIAndAgyDefaults(t *testing.T) {
	path := withConfig(t, "")
	t.Setenv("TERMCTL_BATCH_WINDOW", "")
	e := newEnv(t)

	// config --help prints usage and exits 0.
	if code, out, stderr := e.run("config", "--help"); code != 0 || !strings.Contains(out, "config edit") {
		t.Fatalf("config --help: %d out=%q err=%q", code, out, stderr)
	}

	// Default config output shows global keys with [values: ...] AND agy's non-generic defaults.
	code, out, stderr := e.run("config")
	if code != 0 {
		t.Fatalf("config: %d %s", code, stderr)
	}
	for _, want := range []string{
		"[values: auto | off | 0s..60s]",
		"harness.agy.msg-queue = off",
		"harness.agy.deliver-when-busy = on",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("config missing %q:\n%s", want, out)
		}
	}

	// config --all includes other harnesses too.
	if code, out, stderr := e.run("config", "--all"); code != 0 || !strings.Contains(out, "harness.claude.msg-queue = on") {
		t.Fatalf("config --all: %d err=%s out=%s", code, stderr, out)
	}
	// config --json parses and includes harness_keys.
	if code, out, stderr := e.run("config", "--json"); code != 0 || !strings.Contains(out, `"harness_keys"`) || !strings.Contains(out, `"agy"`) {
		t.Fatalf("config --json: %d err=%s out=%s", code, stderr, out)
	}
	// config keys lists global + per-harness templates + harnesses.
	if code, out, stderr := e.run("config", "keys"); code != 0 || !strings.Contains(out, "harness.<name>.msg-queue") || !strings.Contains(out, "TERMCTL_HARNESS_<NAME>_DELIVER_WHEN_BUSY") {
		t.Fatalf("config keys: %d err=%s out=%s", code, stderr, out)
	}
	if code, out, stderr := e.run("config", "keys", "--json"); code != 0 || !strings.Contains(out, `"harnesses"`) {
		t.Fatalf("config keys --json: %d err=%s out=%s", code, stderr, out)
	}

	// config harness table & single-harness view.
	if code, out, stderr := e.run("config", "harness"); code != 0 || !strings.Contains(out, "HARNESS") || !strings.Contains(out, "off (profile)") {
		t.Fatalf("config harness: %d err=%s out=%s", code, stderr, out)
	}
	if code, out, stderr := e.run("config", "harness", "agy"); code != 0 || !strings.Contains(out, "harness.agy.deliver-when-busy = on") {
		t.Fatalf("config harness agy: %d err=%s out=%s", code, stderr, out)
	}
	if code, out, stderr := e.run("config", "harness", "agy", "get", "msg-queue"); code != 0 || out != "off\n" {
		t.Fatalf("config harness agy get msg-queue: %d out=%q err=%s", code, out, stderr)
	}

	// set via harness subcommand normalizes true/false -> on/off.
	if code, out, stderr := e.run("config", "harness", "agy", "set", "msg-queue", "true"); code != 0 || !strings.Contains(out, "harness.agy.msg-queue = on") {
		t.Fatalf("set true normalize: %d out=%q err=%s", code, out, stderr)
	}
	if data, _ := os.ReadFile(path); !strings.Contains(string(data), "harness.agy.msg-queue = on\n") {
		t.Fatalf("file contents: %q", string(data))
	}
	if code, out, _ := e.run("config", "get", "harness.agy.msg-queue"); code != 0 || out != "on\n" {
		t.Fatalf("get after set: %d out=%q", code, out)
	}

	// Env override wins and warns on set.
	t.Setenv("TERMCTL_HARNESS_AGY_MSG_QUEUE", "false")
	if code, out, _ := e.run("config", "get", "harness.agy.msg-queue"); code != 0 || out != "off\n" {
		t.Fatalf("env override: %d out=%q", code, out)
	}
	if code, _, stderr := e.run("config", "set", "harness.agy.msg-queue", "on"); code != 0 || !strings.Contains(stderr, "TERMCTL_HARNESS_AGY_MSG_QUEUE") {
		t.Fatalf("expected env override warning: %d err=%q", code, stderr)
	}
	t.Setenv("TERMCTL_HARNESS_AGY_MSG_QUEUE", "")

	// unset reverts to profile default.
	if code, _, stderr := e.run("config", "harness", "agy", "unset", "msg-queue"); code != 0 {
		t.Fatalf("unset: %d err=%s", code, stderr)
	}
	if code, out, _ := e.run("config", "get", "harness.agy.msg-queue"); code != 0 || out != "off\n" {
		t.Fatalf("after unset should revert to profile default off: %d out=%q", code, out)
	}

	// Invalid harness / key / value return exit 2.
	for _, bad := range [][]string{
		{"config", "set", "harness.nosuch.msg-queue", "on"},
		{"config", "set", "harness.agy.nosuch", "on"},
		{"config", "set", "harness.agy.msg-queue", "maybe"},
		{"config", "set", "harness.agy.batch-window", "999s"},
		{"config", "edit", "nosuch"},
	} {
		if code, _, _ := e.run(bad...); code != 2 {
			t.Errorf("%v: got exit %d, want 2", bad, code)
		}
	}

	// Malformed config line names the line number.
	withConfig(t, "harness.agy.msg-queue = maybe\n")
	if code, _, stderr := e.run("config", "get", "harness.agy.msg-queue"); code != 2 || !strings.Contains(stderr, "line 1") {
		t.Fatalf("malformed file: %d %q", code, stderr)
	}

	// config edit in non-TTY test environment exits 2 with a helpful hint.
	withConfig(t, "")
	if code, _, stderr := e.run("config", "edit", "agy"); code != 2 || !strings.Contains(stderr, "tty") {
		t.Fatalf("non-tty config edit: %d %q", code, stderr)
	}
}

func TestAgyMsgSkipsAutoQueueAndRuntimeToggle(t *testing.T) {
	withConfig(t, "")
	t.Setenv("TERMCTL_BATCH_WINDOW", "3s")
	t.Setenv("TERMCTL_HARNESS_AGY_MSG_QUEUE", "")
	e := newEnv(t)
	e.app.Factory = func(string, map[string]string) (term.Backend, error) { return e.b, nil }
	e.b.Panes[0].Process = "agy"

	// Hold a wakeable watcher for target.
	lockDir := filepath.Join(os.Getenv("TERMCTL_STATE_DIR"), "watch")
	if err := os.MkdirAll(lockDir, 0o755); err != nil {
		t.Fatal(err)
	}
	lockFile, err := os.OpenFile(filepath.Join(lockDir, "fake_1.lock"), os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	if err := syscall.Flock(int(lockFile.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		lockFile.Close()
		t.Fatal(err)
	}
	_, _ = fmt.Fprintf(lockFile, "%d wake\n", os.Getpid())
	defer lockFile.Close()

	// By default for agy, plain send bypasses queue and types immediately.
	if code, out, stderr := e.run("send", "target", "direct", "to", "agy"); code != 0 || !strings.Contains(out, "sent to") {
		t.Fatalf("agy default send: %d out=%q err=%q", code, out, stderr)
	}
	if got := e.b.Texts(e.b.Panes[0].ID); len(got) != 1 || !strings.Contains(got[0], "direct to agy") {
		t.Fatalf("expected immediate send to agy, got %v", got)
	}

	// Explicit --queue still queues even for agy.
	if code, out, stderr := e.run("send", "--queue", "target", "explicit", "queue"); code != 0 || !strings.Contains(out, "queued for") {
		t.Fatalf("agy explicit --queue: %d out=%q err=%q", code, out, stderr)
	}

	// Runtime toggle enables auto-queue for agy without restart.
	if code, _, stderr := e.run("config", "set", "harness.agy.msg-queue", "on"); code != 0 {
		t.Fatalf("enable agy msg-queue: %d %s", code, stderr)
	}
	if code, out, stderr := e.run("send", "target", "queued", "after", "toggle"); code != 0 || !strings.Contains(out, "queued for") {
		t.Fatalf("agy send after msg-queue=on: %d out=%q err=%q", code, out, stderr)
	}

	// Runtime toggle disables auto-queue for claude too.
	e.b.Panes[0].Process = "claude"
	if code, _, stderr := e.run("config", "set", "harness.claude.msg-queue", "off"); code != 0 {
		t.Fatalf("disable claude msg-queue: %d %s", code, stderr)
	}
	if code, out, stderr := e.run("send", "target", "direct", "to", "claude"); code != 0 || !strings.Contains(out, "sent to") {
		t.Fatalf("claude send after msg-queue=off: %d out=%q err=%q", code, out, stderr)
	}
}

func TestAutoRoleAndSpaceConfigCLI(t *testing.T) {
	path := withConfig(t, "")
	t.Setenv("TERMCTL_AUTO_ROLE", "")
	e := newEnv(t)

	ws := t.TempDir()
	// Global set / get / unset.
	if code, out, stderr := e.run("config", "set", "auto-role", "off"); code != 0 || !strings.Contains(out, "auto-role = off") {
		t.Fatalf("set auto-role off: %d out=%q err=%q", code, out, stderr)
	}
	if code, out, _ := e.run("config", "get", "auto-role"); code != 0 || out != "off\n" {
		t.Fatalf("get auto-role: %d out=%q", code, out)
	}
	if code, _, stderr := e.run("config", "unset", "auto-role"); code != 0 {
		t.Fatalf("unset auto-role: %d err=%s", code, stderr)
	}
	if code, out, _ := e.run("config", "space", ws, "get", "auto-role"); code != 0 || out != "on\n" {
		t.Fatalf("default space auto-role: %d out=%q", code, out)
	}

	// Space set / get / unset in global config.
	if code, out, stderr := e.run("config", "space", ws, "set", "auto-role", "off"); code != 0 || !strings.Contains(out, "auto-role = off") {
		t.Fatalf("space set off: %d out=%q err=%q", code, out, stderr)
	}
	if code, out, _ := e.run("config", "space", ws, "get", "auto-role"); code != 0 || out != "off\n" {
		t.Fatalf("space get off: %d out=%q", code, out)
	}
	if code, out, _ := e.run("config"); code != 0 || !strings.Contains(out, "per-space overrides") {
		t.Fatalf("config list should display space overrides: %d out=%q", code, out)
	}
	if code, _, stderr := e.run("config", "space", ws, "unset", "auto-role"); code != 0 {
		t.Fatalf("space unset: %d err=%s", code, stderr)
	}
	if code, out, _ := e.run("config", "space", ws, "get", "auto-role"); code != 0 || out != "on\n" {
		t.Fatalf("space get after unset: %d out=%q", code, out)
	}

	// Local .termctl.toml set / get / unset.
	if code, out, stderr := e.run("config", "space", ws, "set", "auto-role", "off", "--local"); code != 0 || !strings.Contains(out, "auto_role = false") {
		t.Fatalf("space set --local: %d out=%q err=%q", code, out, stderr)
	}
	if code, out, _ := e.run("config", "space", ws, "get", "auto-role"); code != 0 || out != "off\n" {
		t.Fatalf("space get local off: %d out=%q", code, out)
	}
	if code, _, stderr := e.run("config", "space", ws, "unset", "auto-role", "--local"); code != 0 {
		t.Fatalf("space unset --local: %d err=%s", code, stderr)
	}
	if code, out, _ := e.run("config", "space", ws, "get", "auto-role"); code != 0 || out != "on\n" {
		t.Fatalf("space get after local unset: %d out=%q", code, out)
	}

	// TOML section header syntax [space."<dir>"] parses cleanly.
	if err := os.WriteFile(path, []byte("[space.\""+ws+"\"]\nauto-role = off\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if code, out, stderr := e.run("config", "space", ws, "get", "auto-role"); code != 0 || out != "off\n" {
		t.Fatalf("TOML section space get: %d out=%q err=%q", code, out, stderr)
	}
	if code, out, stderr := e.run("config", "set", "auto-role", "on"); code != 0 {
		t.Fatalf("config set with section header: %d out=%q err=%q", code, out, stderr)
	}
	if code, out, _ := e.run("config", "get", "auto-role"); code != 0 || out != "on\n" {
		t.Fatalf("global auto-role should stay top-level after writeConfig: %d out=%q", code, out)
	}
}

func TestConfigSpaceTOMLRoundTripAndEdgeCases(t *testing.T) {
	path := withConfig(t, "")
	t.Setenv("TERMCTL_AUTO_ROLE", "")
	e := newEnv(t)

	ws := t.TempDir()
	// [space."<dir>"] set / unset round-trip and empty section cleanup.
	if err := os.WriteFile(path, []byte("[space.\""+ws+"\"]\nauto-role = off\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if code, out, stderr := e.run("config", "space", ws, "set", "auto-role", "on"); code != 0 {
		t.Fatalf("set on inside section: %d out=%q err=%q", code, out, stderr)
	}
	if data, _ := os.ReadFile(path); strings.Count(string(data), "auto-role") != 1 {
		t.Fatalf("expected single updated entry, got:\n%s", data)
	}
	if code, out, stderr := e.run("config", "space", ws, "unset", "auto-role"); code != 0 {
		t.Fatalf("unset inside section: %d out=%q err=%q", code, out, stderr)
	}
	if data, _ := os.ReadFile(path); strings.TrimSpace(string(data)) != "" {
		t.Fatalf("expected empty [space] section removed, got %q", string(data))
	}
	if code, out, _ := e.run("config", "space", ws, "get", "auto-role"); code != 0 || out != "on\n" {
		t.Fatalf("expected default on after unset: %d out=%q", code, out)
	}

	// set inherit unsets instead of writing a dead line.
	if code, _, stderr := e.run("config", "space", ws, "set", "auto-role", "off"); code != 0 {
		t.Fatalf("set off: %d err=%s", code, stderr)
	}
	if code, _, stderr := e.run("config", "space", ws, "set", "auto-role", "inherit"); code != 0 {
		t.Fatalf("set inherit: %d err=%s", code, stderr)
	}
	if data, _ := os.ReadFile(path); strings.Contains(string(data), "inherit") {
		t.Fatalf("inherit should unset key, got:\n%s", data)
	}

	// config get auto_role and config get space.<dir>.auto-role match effective value.
	if code, out, stderr := e.run("config", "get", "auto_role"); code != 0 || out != "on\n" {
		t.Fatalf("config get auto_role: %d out=%q err=%s", code, out, stderr)
	}
	if code, _, stderr := e.run("config", "space", ws, "set", "auto-role", "off"); code != 0 {
		t.Fatal(code, stderr)
	}
	if code, out, stderr := e.run("config", "get", "space."+ws+".auto-role"); code != 0 || out != "off\n" {
		t.Fatalf("config get space key: %d out=%q err=%s", code, out, stderr)
	}

	// Directory with '=' round-trips cleanly via [space."..."].
	eqDir := filepath.Join(ws, "a=b")
	if code, _, stderr := e.run("config", "space", eqDir, "set", "auto-role", "on"); code != 0 {
		t.Fatalf("set eqDir: %d err=%s", code, stderr)
	}
	if code, out, stderr := e.run("config", "space", eqDir, "get", "auto-role"); code != 0 || out != "on\n" {
		t.Fatalf("get eqDir: %d out=%q err=%s", code, out, stderr)
	}

	// config keys --json includes "space".
	if code, out, stderr := e.run("config", "keys", "--json"); code != 0 || !strings.Contains(out, `"space"`) {
		t.Fatalf("config keys --json missing space: %d out=%q err=%s", code, out, stderr)
	}
	// --json is rejected on set/unset.
	if code, _, _ := e.run("config", "space", ws, "set", "auto-role", "on", "--json"); code != 2 {
		t.Fatalf("expected exit 2 for set --json, got %d", code)
	}
	if code, _, _ := e.run("config", "space", ws, "unset", "auto-role", "--json"); code != 2 {
		t.Fatalf("expected exit 2 for unset --json, got %d", code)
	}
}
