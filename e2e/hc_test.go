package e2e

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/samhvw8/termctl/internal/term"
)

// hcRig is a private herdr-core: its own HC_SESSION and XDG paths, so it can never see or
// disturb the user's core. The runtime directory is short because a Unix socket path is limited.
type hcRig struct {
	t          *testing.T
	tmp        string
	env        []string
	socket     string
	owner      string // address of the terminal that plays the calling agent
	ownerLog   string
	ownerPane  string
	serverEnvs []string
}

func hcEnvBase(tmp, runtime, session string) []string {
	var env []string
	for _, kv := range os.Environ() {
		name, _, _ := strings.Cut(kv, "=")
		if strings.HasPrefix(name, "ITERM") || strings.HasPrefix(name, "TMUX") || strings.HasPrefix(name, "REX_") ||
			strings.HasPrefix(name, "HC_") || name == "TERM_SESSION_ID" || strings.HasPrefix(name, "XDG_") || name == "CLAUDE_CODE_CHILD_SESSION" {
			continue
		}
		env = append(env, kv)
	}
	return append(env, "HC_SESSION="+session, "XDG_RUNTIME_DIR="+filepath.Join(runtime, "run"), "XDG_STATE_HOME="+filepath.Join(runtime, "state"),
		"XDG_CONFIG_HOME="+filepath.Join(runtime, "config"), "TERMCTL_STATE_DIR="+filepath.Join(tmp, "state"), "PATH="+binDir+":"+os.Getenv("PATH"))
}

func newHcRig(t *testing.T) *hcRig {
	t.Helper()
	if os.Getenv("TERMCTL_HC_TEST") != "1" {
		t.Skip("set TERMCTL_HC_TEST=1")
	}
	if _, err := exec.LookPath("hc"); err != nil {
		t.Skip("hc not installed")
	}
	return startHcRig(t)
}

// startHcRig sets up a private core's environment; the core starts on first use and stops when the test ends.
func startHcRig(t *testing.T) *hcRig {
	t.Helper()
	tmp := t.TempDir()
	runtime, err := os.MkdirTemp(shortTmp(), "hc")
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{"run", "state", "config"} {
		if err := os.MkdirAll(filepath.Join(runtime, d), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	session := fmt.Sprintf("termctl-test-e2e-%d", os.Getpid())
	r := &hcRig{t: t, tmp: tmp, env: hcEnvBase(tmp, runtime, session), socket: filepath.Join(runtime, "run", "herdr-core", session+".sock")}
	t.Cleanup(func() {
		cmd := exec.Command("hc", "server", "stop", "--json")
		cmd.Env = r.env
		out, err := cmd.CombinedOutput()
		t.Logf("hc server stop: %s err=%v", strings.TrimSpace(string(out)), err)
		if _, err := os.Stat(r.socket); err == nil {
			t.Errorf("the private core's socket is still there: %s", r.socket)
		}
		os.RemoveAll(runtime)
	})
	return r
}

func (r *hcRig) hc(args ...string) (string, error) {
	r.t.Helper()
	cmd := exec.Command("hc", args...)
	cmd.Env = r.env
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func (r *hcRig) mustHc(args ...string) string {
	r.t.Helper()
	out, err := r.hc(args...)
	if err != nil {
		r.t.Fatalf("hc %v: %s", args, out)
	}
	return out
}

// startCore starts the private core with a parent agent's environment, the way a real auto-start would inherit it.
func (r *hcRig) startCore() {
	r.t.Helper()
	cmd := exec.Command("hc", "server", "start", "--json")
	cmd.Env = append(append([]string{}, r.env...), "CLAUDE_CODE_CHILD_SESSION=1", "ITERM_SESSION_ID=w0:not-this-one", "TMUX=/tmp/not-this-one,1,0")
	if out, err := cmd.CombinedOutput(); err != nil {
		r.t.Fatalf("hc server start: %s", out)
	}
}

func (r *hcRig) ops(sender string, args ...string) (int, string, string) {
	r.t.Helper()
	cmd := exec.Command(filepath.Join(binDir, "harness-ops"), args...)
	cmd.Env = r.env
	if sender != "" {
		cmd.Env = append(append([]string{}, cmd.Env...), "HC_TERMINAL_ID="+sender, "HC_TERMINAL_SOCKET="+r.socket)
	}
	var stdout, stderr strings.Builder
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	code := 0
	if ee, ok := err.(*exec.ExitError); ok {
		code = ee.ExitCode()
	} else if err != nil {
		r.t.Fatal(err)
	}
	return code, stdout.String(), stderr.String()
}

func (r *hcRig) termctl(args ...string) (int, string, string) {
	r.t.Helper()
	cmd := exec.Command(filepath.Join(binDir, "termctl"), args...)
	cmd.Env = r.env
	var stdout, stderr strings.Builder
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	code := 0
	if ee, ok := err.(*exec.ExitError); ok {
		code = ee.ExitCode()
	} else if err != nil {
		r.t.Fatal(err)
	}
	return code, stdout.String(), stderr.String()
}

type hcRow struct {
	ID, Harness, Label, Status, Tab string
	Self                            bool
}

func (r *hcRig) ls(sender string) []hcRow {
	r.t.Helper()
	code, out, stderr := r.ops(sender, "ls", "--json")
	if code != 0 {
		r.t.Fatal(code, stderr)
	}
	var rows []hcRow
	if err := json.Unmarshal([]byte(out), &rows); err != nil {
		r.t.Fatal(err, out)
	}
	return rows
}

func (r *hcRig) row(sender, id string) *hcRow {
	r.t.Helper()
	for _, x := range r.ls(sender) {
		if x.ID == id {
			return &x
		}
	}
	return nil
}

func (r *hcRig) screen(addr string) string {
	r.t.Helper()
	return r.mustHc("read", addr, "--lines", "0")
}

func (r *hcRig) waitScreen(addr, want string) {
	r.t.Helper()
	waitFor(r.t, "screen shows "+want, func() bool { return strings.Contains(r.screen(addr), want) })
}

// startFake runs the fake harness in a terminal named name. Pass parent to make it that terminal's child.
func (r *hcRig) startFake(name, log, parent string) string {
	r.t.Helper()
	args := []string{"run", "--bg", "--json", "--name", name, "--no-notify", "--outlive-parent", "--cwd", r.tmp}
	if parent == "" {
		args = append(args, "--no-parent")
	}
	args = append(args, "--", "/bin/sh", "-c", "FAKE_OSC7501=1 FAKE_TRAP_INT=1 "+fakeCmd(log))
	cmd := exec.Command("hc", args...)
	cmd.Env = r.env
	if parent != "" {
		cmd.Env = append(append([]string{}, r.env...), "HC_TERMINAL_ID="+parent)
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		r.t.Fatalf("hc run %s: %s", name, out)
	}
	var d struct {
		Address string `json:"address"`
	}
	if err := json.Unmarshal(out, &d); err != nil || d.Address == "" {
		r.t.Fatalf("hc run %s: %v %s", name, err, out)
	}
	r.waitScreen(d.Address, "fake harness ready")
	return d.Address
}

// A read-only call must not create a core: it would inherit the caller's agent environment.
func TestHcReadOnlyCallsStartNoCore(t *testing.T) {
	r := newHcRig(t)
	code, out, stderr := r.ops("", "--backend", "hc", "ls", "--json")
	if code != 0 || strings.TrimSpace(out) != "[]" {
		t.Fatal(code, out, stderr)
	}
	if _, err := os.Stat(r.socket); err == nil {
		t.Fatal("harness-ops ls started a core")
	}
	if code, _, stderr := r.ops("", "--backend", "hc", "which", "hc:t1"); code == 0 {
		t.Fatal("which on an empty core must fail: ", stderr)
	}
	if _, err := os.Stat(r.socket); err == nil {
		t.Fatal("harness-ops which started a core")
	}
}

func TestHcFullSession(t *testing.T) {
	r := newHcRig(t)
	r.startCore()
	r.ownerLog = filepath.Join(r.tmp, "owner.log")
	r.owner = r.startFake("owner", r.ownerLog, "")
	r.ownerPane = "hc:" + r.owner
	waitFor(t, "owner reported", func() bool {
		s := r.row(r.owner, r.ownerPane)
		return s != nil && s.Status == "idle" && s.Self
	})

	// Self is refused.
	if code, _, stderr := r.ops(r.owner, "msg", r.ownerPane, "hi"); code != 2 || !strings.Contains(stderr, "own pane") {
		t.Fatal(code, stderr)
	}

	// Spawn a worker through harness-ops; the core inherited a parent agent's environment.
	workerLog := filepath.Join(r.tmp, "worker.log")
	envFile := filepath.Join(r.tmp, "worker.env")
	command := "env | sort > " + envFile + "; FAKE_OSC7501=1 FAKE_TRAP_INT=1 FAKE_CLEAR_DELAY=2 " + fakeCmd(workerLog)
	code, out, stderr := r.ops(r.owner, "spawn", "generic", "--where", "split", "--cwd", r.tmp, "--label", "w1", "--command", command, "--timeout", "60")
	if code != 0 {
		t.Fatal(code, out, stderr)
	}
	pane := strings.TrimSpace(out)
	if !strings.HasPrefix(pane, "hc:") {
		t.Fatal(pane)
	}
	addr := strings.TrimPrefix(pane, "hc:")
	t.Logf("worker %s", pane)

	// ls shows it, with hc's own status word and the foreground program.
	waitFor(t, "worker row", func() bool {
		s := r.row(r.owner, pane)
		return s != nil && s.Status == "idle" && s.Label == "w1" && s.Harness == "fakeharness"
	})
	t.Logf("ls row: %+v", r.row(r.owner, pane))

	// The agent markers a core inherited must not reach a spawned program.
	envData, err := os.ReadFile(envFile)
	if err != nil {
		t.Fatal(err)
	}
	for _, leak := range []string{"CLAUDE_CODE_CHILD_SESSION=", "ITERM_SESSION_ID=", "TMUX="} {
		if strings.Contains(string(envData), leak) {
			t.Fatalf("spawned program inherited %s", leak)
		}
	}
	if !strings.Contains(string(envData), "HC_TERMINAL_ID="+addr) {
		t.Fatal("no HC_TERMINAL_ID in the worker: ", string(envData))
	}

	// read through harness-ops.
	if code, out, stderr := r.ops(r.owner, "read", pane); code != 0 || !strings.Contains(out, "fake harness ready") {
		t.Fatal(code, out, stderr)
	}

	// msg: delivered inside hc's tag, with the message line whole.
	if code, out, stderr := r.ops(r.owner, "msg", pane, "hello", "world"); code != 0 {
		t.Fatal(code, out, stderr)
	}
	waitFor(t, "message", func() bool { return len(readLog(workerLog)) > 0 })
	line := readLog(workerLog)[0]
	t.Logf("received: %s", line)
	if !strings.Contains(line, ">hello world — "+r.ownerPane+" via harness-ops</hc>") {
		t.Fatal(line)
	}

	// termctl send-text cannot be honoured on hc: it must fail loudly, not submit.
	before := len(readLog(workerLog))
	if code, _, stderr := r.termctl("--backend", "hc", "send-text", pane, "typed"); code != 1 || !strings.Contains(stderr, "always submits") {
		t.Fatal(code, stderr)
	}
	if len(readLog(workerLog)) != before {
		t.Fatal("send-text reached the program")
	}

	// wait-idle while a slow /clear runs: hc reports working, so wait-idle must not return early.
	if code, _, stderr := r.ops(r.owner, "slash", pane, "/clear"); code != 0 {
		t.Fatal(code, stderr)
	}
	r.waitScreen(addr, "clearing...")
	code, out, stderr = r.ops(r.owner, "wait-idle", "--timeout", "30", pane)
	if code != 0 || !strings.HasPrefix(out, "idle:") {
		t.Fatal(code, out, stderr)
	}
	if !strings.Contains(r.screen(addr), "<<CLEARED>>") {
		t.Fatal("wait-idle returned while the clear ran: ", r.screen(addr))
	}

	// interrupt: generic keys are ctrl-c; the fake logs SIGINT and survives.
	code, out, stderr = r.ops(r.owner, "interrupt", pane)
	if code != 0 {
		t.Fatal(code, out, stderr)
	}
	waitFor(t, "SIGINT", func() bool { return strings.Contains(strings.Join(readLog(workerLog), "\n"), "<<SIGINT>>") })
	t.Logf("interrupt: %s", strings.TrimSpace(out))
	r.mustHc("keys", addr, "ctrl+u")

	// A blocked program: wait-idle times out, close and msg are refused loudly.
	if code, _, stderr := r.ops(r.owner, "slash", pane, "/block"); code != 0 {
		t.Fatal(code, stderr)
	}
	waitFor(t, "blocked", func() bool { s := r.row(r.owner, pane); return s != nil && s.Status == "blocked" })
	if code, _, stderr := r.ops(r.owner, "msg", pane, "not", "now"); code != 6 || !strings.Contains(stderr, "waiting for a person") {
		t.Fatal(code, stderr)
	}
	if code, _, _ := r.ops(r.owner, "wait-idle", "--timeout", "1", pane); code != 5 {
		t.Fatalf("wait-idle on a blocked program: exit %d", code)
	}
	if code, _, stderr := r.ops(r.owner, "close", pane); code != 6 || !strings.Contains(stderr, "busy") {
		t.Fatal(code, stderr)
	}
	before = len(readLog(workerLog))
	r.mustHc("send", "--force", addr, "/done")
	waitFor(t, "unblocked", func() bool { return len(readLog(workerLog)) > before })
	waitFor(t, "done word", func() bool { s := r.row(r.owner, pane); return s != nil && s.Status == "done" })

	// close: kill then rm, nothing left behind, even in --all.
	if code, out, stderr := r.ops(r.owner, "close", pane); code != 0 {
		t.Fatal(code, out, stderr)
	}
	var all struct {
		Terminals []struct{ Address string } `json:"terminals"`
	}
	if err := json.Unmarshal([]byte(r.mustHc("ls", "--all", "--json")), &all); err != nil {
		t.Fatal(err)
	}
	for _, x := range all.Terminals {
		if x.Address == addr {
			t.Fatal("close left a finished terminal: ", x)
		}
	}
}

// A worker must keep running when the agent that spawned it ends.
func TestHcWorkerOutlivesItsSpawner(t *testing.T) {
	r := newHcRig(t)
	r.startCore()
	owner := r.startFake("owner", filepath.Join(r.tmp, "owner.log"), "")
	code, out, stderr := r.ops(owner, "spawn", "generic", "--cwd", r.tmp, "--command", fakeCmd(filepath.Join(r.tmp, "w.log")), "--timeout", "60")
	if code != 0 {
		t.Fatal(code, out, stderr)
	}
	addr := strings.TrimPrefix(strings.TrimSpace(out), "hc:")
	r.mustHc("kill", owner, "--json")
	var d struct {
		State  string            `json:"state"`
		Parent *string           `json:"parent"`
		Labels map[string]string `json:"labels"`
	}
	if err := json.Unmarshal([]byte(r.mustHc("get", addr, "--json")), &d); err != nil {
		t.Fatal(err)
	}
	t.Logf("after the spawner ended: state=%s parent=%v labels=%v", d.State, d.Parent, d.Labels)
	if d.State != "live" || d.Parent != nil {
		t.Fatalf("%+v", d)
	}
	if d.Labels["herdr.space"] == "" { // without it the Herdr app hides the agent
		t.Fatalf("no herdr.space label: %+v", d)
	}
}

// A message to a Herdr agent shows hc's tag, with the message line inside it.
func TestHcMsgShowsHerdrTag(t *testing.T) {
	r := newHcRig(t)
	r.startCore()
	ownerLog, kidLog := filepath.Join(r.tmp, "owner.log"), filepath.Join(r.tmp, "kid.log")
	owner := r.startFake("owner", ownerLog, "")
	waitFor(t, "owner reports", func() bool {
		return strings.Contains(r.mustHc("get", owner, "--json"), `"reported":true`)
	})
	kid := r.startFake("kid", kidLog, owner)
	waitFor(t, "kid reports", func() bool {
		return strings.Contains(r.mustHc("get", kid, "--json"), `"reported":true`)
	})

	code, out, stderr := r.ops(owner, "msg", "hc:"+kid, "are", "you", "there")
	if code != 0 {
		t.Fatal(code, out, stderr)
	}
	waitFor(t, "kid message", func() bool { return len(readLog(kidLog)) >= 1 })
	line := readLog(kidLog)[0]
	t.Logf("received: %s", line)
	if !strings.HasPrefix(line, `<hc from="hc/`+owner+`">`) || !strings.HasSuffix(line, " via harness-ops</hc>") || !strings.Contains(line, "are you there — ") {
		t.Fatal(line)
	}
}

// TestHcStatusStream: on a private core, an OSC 7501 blocked report reaches StreamStatus within 2 s, a
// clear follows, and stopping the core ends the stream with a reason.
func TestHcStatusStream(t *testing.T) {
	r := newHcRig(t)
	for _, kv := range r.env {
		if k, v, _ := strings.Cut(kv, "="); k == "HC_SESSION" || strings.HasPrefix(k, "XDG_") {
			t.Setenv(k, v)
		}
	}
	for _, k := range []string{"HC_SOCKET", "HC_TERMINAL_ID", "HC_TERMINAL_SOCKET"} {
		t.Setenv(k, "")
		os.Unsetenv(k)
	}
	r.startCore()
	go1, go2 := filepath.Join(r.tmp, "go1"), filepath.Join(r.tmp, "go2")
	script := "until [ -e " + go1 + " ]; do sleep 0.02; done; printf '\\033]7501;state=blocked:kind=permission:msg=UnVuIHg/\\007'; " +
		"until [ -e " + go2 + " ]; do sleep 0.02; done; printf '\\033]7501;state=clear\\007'; sleep 600"
	var run struct {
		Address string `json:"address"`
	}
	json.Unmarshal([]byte(r.mustHc("run", "--bg", "--json", "--name", "probe", "--", "/bin/sh", "-c", script)), &run)
	if run.Address == "" {
		t.Fatal("no terminal")
	}
	pane := "hc:" + run.Address

	b := term.NewHc(r.socket)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	events, err := b.StreamStatus(ctx)
	if err != nil {
		t.Fatal(err)
	}
	next := func(what string, until time.Time, match func(term.StatusEvent) bool) term.StatusEvent {
		t.Helper()
		for {
			select {
			case ev, ok := <-events:
				if !ok {
					t.Fatalf("%s: the stream closed", what)
				}
				if match(ev) {
					return ev
				}
			case <-time.After(time.Until(until)):
				t.Fatalf("%s: not on the stream in time", what)
			}
		}
	}
	opened := time.Now()
	snap := next("the snapshot", opened.Add(2*time.Second), func(ev term.StatusEvent) bool { return ev.PaneID == pane })
	if snap.Status != (term.ProgramStatus{}) || snap.Err != nil {
		t.Fatalf("snapshot %+v", snap)
	}
	snapAt := time.Since(opened)

	start := time.Now()
	os.WriteFile(go1, nil, 0o600)
	ev := next("blocked", start.Add(2*time.Second), func(ev term.StatusEvent) bool { return ev.PaneID == pane && ev.Status.State != "" })
	streamed := time.Since(start)
	if ev.Status != (term.ProgramStatus{State: "blocked", Kind: "permission", Msg: "Run x?"}) {
		t.Fatalf("status %+v", ev.Status)
	}
	readStart := time.Now()
	st, err := b.ProgramStatuses([]*term.Pane{{ID: pane, Native: run.Address}})
	read := time.Since(readStart)
	if err != nil || st[pane] != ev.Status {
		t.Fatalf("a read disagrees with the stream: %+v %v", st, err)
	}

	start = time.Now()
	os.WriteFile(go2, nil, 0o600)
	next("clear", start.Add(2*time.Second), func(ev term.StatusEvent) bool { return ev.PaneID == pane && ev.Status.State == "" })
	cleared := time.Since(start)

	r.mustHc("server", "stop", "--json")
	end := next("the end", time.Now().Add(5*time.Second), func(ev term.StatusEvent) bool { return ev.Err != nil })
	t.Logf("snapshot after open %v; blocked on the stream in %v, cleared in %v; one ProgramStatuses read %v; end: %v", snapAt, streamed, cleared, read, end.Err)
	if _, ok := <-events; ok {
		t.Fatal("the stream stayed open after its end")
	}
	if _, err := b.StreamStatus(context.Background()); err == nil {
		t.Fatal("StreamStatus opened with the core stopped")
	}
}

// TestHcSubscribeSendsHeartbeats: a plain-mode events.subscribe on the core's socket (as StreamStatus
// does) gets a heartbeat notification about every 15 s, so the stream's 60 s quiet limit never ends a
// healthy, quiet stream. Measured 2026-11-29 on hc 0.1.22: heartbeats at 15.0, 30.0 and 45.0 s.
func TestHcSubscribeSendsHeartbeats(t *testing.T) {
	r := newHcRig(t)
	r.startCore()
	c, err := net.DialTimeout("unix", r.socket, 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if _, err := c.Write([]byte(`{"jsonrpc":"2.0","id":1,"method":"events.subscribe","params":{}}` + "\n")); err != nil {
		t.Fatal(err)
	}
	opened := time.Now()
	c.SetReadDeadline(opened.Add(25 * time.Second))
	sc := bufio.NewScanner(c)
	sc.Buffer(nil, 32<<20)
	for sc.Scan() {
		var m struct {
			Method string `json:"method"`
		}
		if json.Unmarshal(sc.Bytes(), &m) == nil && m.Method == "heartbeat" {
			t.Logf("first heartbeat after %v", time.Since(opened).Round(100*time.Millisecond))
			return
		}
	}
	t.Fatalf("no heartbeat within 25 s on a plain subscription (%v): the 60 s quiet limit in hc_events.go would end quiet streams", sc.Err())
}

// TestHcSpawnPlacement checks that --where auto/split joins the caller's tab (herdr.space and herdr.tab),
// --where tab opens a new tab in the caller's space, and --where window opens a new space and tab.
func TestHcSpawnPlacement(t *testing.T) {
	r := newHcRig(t)
	r.startCore()
	ownerOut := r.mustHc("run", "--bg", "--json", "--name", "owner", "--no-notify", "--no-parent", "--outlive-parent",
		"--cwd", r.tmp, "--label", "herdr.space=spJob", "--label", "herdr.tab=tbLead",
		"--", "/bin/sh", "-c", "FAKE_OSC7501=1 FAKE_TRAP_INT=1 "+fakeCmd(filepath.Join(r.tmp, "owner.log")))
	var ownerRun struct {
		Address string `json:"address"`
	}
	if err := json.Unmarshal([]byte(ownerOut), &ownerRun); err != nil || ownerRun.Address == "" {
		t.Fatalf("owner run: %v %s", err, ownerOut)
	}
	r.waitScreen(ownerRun.Address, "fake harness ready")

	labelsOf := func(addr string) map[string]string {
		t.Helper()
		var d struct {
			Labels map[string]string `json:"labels"`
		}
		if err := json.Unmarshal([]byte(r.mustHc("get", addr, "--json")), &d); err != nil {
			t.Fatal(err)
		}
		return d.Labels
	}

	// Default --where auto from owner joins spJob / tbLead.
	code, out, stderr := r.ops(ownerRun.Address, "--backend", "hc", "spawn", "generic", "--cwd", r.tmp, "--command", fakeCmd(filepath.Join(r.tmp, "w1.log")), "--timeout", "30")
	if code != 0 {
		t.Fatalf("spawn auto: %d %s %s", code, out, stderr)
	}
	w1 := strings.TrimPrefix(strings.Fields(strings.TrimSpace(out))[0], "hc:")
	if l := labelsOf(w1); l["herdr.space"] != "spJob" || l["herdr.tab"] != "tbLead" {
		t.Fatalf("spawn auto labels=%+v, want spJob/tbLead", l)
	}
	if row := r.row(ownerRun.Address, "hc:"+w1); row == nil || row.Tab != "tbLead" {
		t.Fatalf("ls row=%+v, want Tab=tbLead", row)
	}

	// task new (default --where auto) also lands in spJob / tbLead.
	code, out, stderr = r.ops(ownerRun.Address, "--backend", "hc", "task", "new", "generic", "--title", "placed", "--brief", "stay", "--cwd", r.tmp, "--command", fakeCmd(filepath.Join(r.tmp, "w2.log")), "--timeout", "30")
	if code != 0 {
		t.Fatalf("task new: %d %s %s", code, out, stderr)
	}
	id := strings.TrimSpace(out[strings.LastIndex(strings.TrimSpace(out), "\n")+1:])
	code, shown, stderr := r.ops(ownerRun.Address, "--backend", "hc", "task", "show", id, "--json")
	if code != 0 {
		t.Fatalf("task show: %d %s %s", code, shown, stderr)
	}
	var task struct {
		Pane string `json:"pane"`
	}
	if err := json.Unmarshal([]byte(shown), &task); err != nil || !strings.HasPrefix(task.Pane, "hc:") {
		t.Fatalf("task show: %v %s", err, shown)
	}
	if l := labelsOf(strings.TrimPrefix(task.Pane, "hc:")); l["herdr.space"] != "spJob" || l["herdr.tab"] != "tbLead" {
		t.Fatalf("task new labels=%+v, want spJob/tbLead", l)
	}
	_, _, _ = r.ops(ownerRun.Address, "--backend", "hc", "task", "close", "--force", id)

	// --where tab stays in spJob with a new tab ID.
	code, out, stderr = r.ops(ownerRun.Address, "--backend", "hc", "spawn", "generic", "--where", "tab", "--cwd", r.tmp, "--command", fakeCmd(filepath.Join(r.tmp, "w3.log")), "--timeout", "30")
	if code != 0 {
		t.Fatalf("spawn tab: %d %s %s", code, out, stderr)
	}
	w3 := strings.TrimPrefix(strings.Fields(strings.TrimSpace(out))[0], "hc:")
	if l := labelsOf(w3); l["herdr.space"] != "spJob" || l["herdr.tab"] == "" || l["herdr.tab"] == "tbLead" {
		t.Fatalf("spawn tab labels=%+v, want spJob and a new herdr.tab", l)
	}

	// --where window opens a fresh space and tab.
	code, out, stderr = r.ops(ownerRun.Address, "--backend", "hc", "spawn", "generic", "--where", "window", "--cwd", r.tmp, "--command", fakeCmd(filepath.Join(r.tmp, "w4.log")), "--timeout", "30")
	if code != 0 {
		t.Fatalf("spawn window: %d %s %s", code, out, stderr)
	}
	w4 := strings.TrimPrefix(strings.Fields(strings.TrimSpace(out))[0], "hc:")
	if l := labelsOf(w4); l["herdr.space"] == "" || l["herdr.space"] == "spJob" || l["herdr.tab"] == "" || l["herdr.tab"] == "tbLead" {
		t.Fatalf("spawn window labels=%+v, want fresh space and tab", l)
	}
}

// TestHcDecorateMark checks that task new, mark --clear, and mark self write and clear structured
// termctl_* labels on Herdr terminals.
func TestHcDecorateMark(t *testing.T) {
	r := newHcRig(t)
	r.startCore()
	owner := r.startFake("owner", filepath.Join(r.tmp, "owner.log"), "")

	labelsOf := func(addr string) map[string]string {
		t.Helper()
		var d struct {
			Labels map[string]string `json:"labels"`
		}
		if err := json.Unmarshal([]byte(r.mustHc("get", addr, "--json")), &d); err != nil {
			t.Fatal(err)
		}
		return d.Labels
	}

	code, out, stderr := r.ops(owner, "--backend", "hc", "task", "new", "generic",
		"--title", "auth fix", "--brief", "check it", "--mark", "QA",
		"--cwd", r.tmp, "--command", fakeCmd(filepath.Join(r.tmp, "w.log")), "--timeout", "30")
	if code != 0 {
		t.Fatalf("task new: %d %s %s", code, out, stderr)
	}
	id := strings.TrimSpace(out[strings.LastIndex(strings.TrimSpace(out), "\n")+1:])
	code, shown, stderr := r.ops(owner, "--backend", "hc", "task", "show", id, "--json")
	if code != 0 {
		t.Fatalf("task show: %d %s %s", code, shown, stderr)
	}
	var task struct {
		Pane string `json:"pane"`
	}
	if err := json.Unmarshal([]byte(shown), &task); err != nil || !strings.HasPrefix(task.Pane, "hc:") {
		t.Fatalf("task show: %v %s", err, shown)
	}
	worker := strings.TrimPrefix(task.Pane, "hc:")
	if l := labelsOf(worker); l["termctl_job"] != "QA" || l["termctl_role"] != "" || l["termctl_task"] != id || l["termctl_title"] != "auth fix" {
		t.Fatalf("initial labels=%+v", l)
	}

	if code, out, stderr := r.ops(owner, "--backend", "hc", "mark", id, "UAT"); code != 0 {
		t.Fatalf("mark UAT: %d %s %s", code, out, stderr)
	}
	if l := labelsOf(worker); l["termctl_job"] != "UAT" || l["termctl_task"] != id || l["termctl_title"] != "auth fix" {
		t.Fatalf("updated labels=%+v", l)
	}

	if code, out, stderr := r.ops(owner, "--backend", "hc", "mark", id, "--clear"); code != 0 {
		t.Fatalf("mark --clear: %d %s %s", code, out, stderr)
	}
	if l := labelsOf(worker); l["termctl_job"] != "" || l["termctl_role"] != "WORKER" || l["termctl_task"] != id || l["termctl_title"] != "auth fix" {
		t.Fatalf("cleared labels=%+v", l)
	}

	if code, out, stderr := r.ops(owner, "--backend", "hc", "mark", "self", "SUPERAGENT"); code != 0 {
		t.Fatalf("mark self: %d %s %s", code, out, stderr)
	}
	if l := labelsOf(owner); l["termctl_job"] != "SUPERAGENT" {
		t.Fatalf("mark self labels=%+v", l)
	}
	if code, out, stderr := r.ops(owner, "--backend", "hc", "mark", "self", "--clear"); code != 0 {
		t.Fatalf("mark self --clear: %d %s %s", code, out, stderr)
	}
	if l := labelsOf(owner); l["termctl_job"] != "" {
		t.Fatalf("mark self clear labels=%+v", l)
	}
	_, _, _ = r.ops(owner, "--backend", "hc", "task", "close", "--force", id)
}

func TestHcStatusCLI(t *testing.T) {
	r := newHcRig(t)
	r.startCore()
	owner := r.mustHc("run", "--bg", "--json", "--name", "owner", "--", "sleep", "600")
	var own struct {
		Address string `json:"address"`
	}
	if err := json.Unmarshal([]byte(owner), &own); err != nil || own.Address == "" {
		t.Fatalf("owner run: %v %s", err, owner)
	}
	script := "printf '\\033]7501;state=working:kind=tool:msg=UnVuIHg/\\007'; sleep 600"
	var worker struct {
		Address string `json:"address"`
	}
	if err := json.Unmarshal([]byte(r.mustHc("run", "--bg", "--json", "--name", "worker", "--", "/bin/sh", "-c", script)), &worker); err != nil || worker.Address == "" {
		t.Fatalf("worker run: %v", err)
	}
	pane := "hc:" + worker.Address

	termctlRun := func(args ...string) (int, string, string) {
		t.Helper()
		cmd := exec.Command(filepath.Join(binDir, "termctl"), append([]string{"--backend", "hc"}, args...)...)
		cmd.Env = append(append([]string{}, r.env...), "HC_TERMINAL_ID="+own.Address, "HC_TERMINAL_SOCKET="+r.socket)
		var stdout, stderr strings.Builder
		cmd.Stdout, cmd.Stderr = &stdout, &stderr
		err := cmd.Run()
		code := 0
		if ee, ok := err.(*exec.ExitError); ok {
			code = ee.ExitCode()
		} else if err != nil {
			t.Fatal(err)
		}
		return code, stdout.String(), stderr.String()
	}

	var st struct {
		State     string `json:"state"`
		Kind      string `json:"kind"`
		Msg       string `json:"msg"`
		Supported bool   `json:"supported"`
	}
	waitFor(t, "hc OSC 7501 working", func() bool {
		code, out, _ := termctlRun("status", pane, "--json")
		if code != 0 {
			return false
		}
		return json.Unmarshal([]byte(out), &st) == nil && st.State == "working"
	})
	if st.Msg != "Run x?" || !st.Supported {
		t.Fatalf("termctl status: %+v", st)
	}

	code, out, stderr := termctlRun("ls", "--json")
	if code != 0 {
		t.Fatalf("termctl ls: %d %s", code, stderr)
	}
	var rows []struct {
		ID     string `json:"id"`
		Status string `json:"status"`
	}
	if err := json.Unmarshal([]byte(out), &rows); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, row := range rows {
		if row.ID == pane {
			found = true
			if row.Status != "working" {
				t.Fatalf("hc ls status = %q, want %q", row.Status, "working")
			}
		}
	}
	if !found {
		t.Fatalf("pane %s missing in termctl ls", pane)
	}
}
