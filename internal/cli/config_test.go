package cli

import (
	"os"
	"path/filepath"
	"strings"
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
