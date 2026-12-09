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
