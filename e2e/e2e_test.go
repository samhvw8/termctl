// Package e2e drives the real binaries against real terminals, with the fake harness.
package e2e

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/samhvw8/termctl/internal/term"
)

var (
	binDir       string
	e2eSocketSeq atomic.Int64
	e2eSem       = make(chan struct{}, min(24, max(8, runtime.NumCPU()/2)))
)

func copyBin(from, to string) {
	if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
		panic(err)
	}
	in, err := os.Open(from)
	if err != nil {
		panic(err)
	}
	defer in.Close()
	out, err := os.OpenFile(to, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
	if err != nil {
		panic(err)
	}
	if _, err := io.Copy(out, in); err != nil {
		panic(err)
	}
	if err := out.Close(); err != nil {
		panic(err)
	}
}

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "termctl-e2e")
	if err != nil {
		panic(err)
	}
	binDir = dir
	var wg sync.WaitGroup
	type buildSpec struct {
		out  string
		pkg  string
		tags string
	}
	opsTags := "termctl_fast_e2e"
	if os.Getenv("TERMCTL_E2E_DEFAULT_TIMING") == "1" {
		opsTags = ""
	}
	builds := []buildSpec{
		{filepath.Join(dir, "harness-ops"), "../cmd/harness-ops", opsTags},
		{filepath.Join(dir, "termctl"), "../cmd/termctl", ""},
		{filepath.Join(dir, "fakeharness"), "../internal/termtest/fakeharness", ""},
		{filepath.Join(dir, "termctl-chan-telegram"), "../cmd/termctl-chan-telegram", ""},
		{filepath.Join(dir, "termctl-chan-teams"), "../cmd/termctl-chan-teams", ""},
	}
	errs := make([]error, len(builds))
	outs := make([][]byte, len(builds))
	for i, b := range builds {
		wg.Add(1)
		go func(i int, spec buildSpec) {
			defer wg.Done()
			args := []string{"build"}
			if spec.tags != "" {
				args = append(args, "-tags", spec.tags)
			}
			args = append(args, "-o", spec.out, spec.pkg)
			outs[i], errs[i] = exec.Command("go", args...).CombinedOutput()
		}(i, b)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			panic(string(outs[i]))
		}
	}
	fakeBin := filepath.Join(dir, "fakeharness")
	for _, alias := range []string{"agy/agy", "omp/omp", "claude/claude"} {
		copyBin(fakeBin, filepath.Join(dir, alias))
	}
	// A child process that forgets its own setting must still miss the live registry.
	state, err := os.MkdirTemp("", "termctl-e2e-state")
	if err != nil {
		panic(err)
	}
	os.Setenv("TERMCTL_STATE_DIR", state)
	// and the user's own config (spawn-backend, batch-window) must not affect these tests
	os.Setenv("TERMCTL_CONFIG", filepath.Join(state, "config"))
	os.Setenv("TERMCTL_HARNESS_DIR", filepath.Join(state, "harnesses"))
	os.Unsetenv("TERMCTL_SPAWN_BACKEND")
	for _, kv := range os.Environ() {
		if k, _, ok := strings.Cut(kv, "="); ok && strings.HasPrefix(k, "TERMCTL_HARNESS_") {
			os.Unsetenv(k)
		}
	}
	os.Setenv("TERMCTL_BATCH_WINDOW", "0s")
	code := m.Run()
	os.RemoveAll(state)
	os.RemoveAll(dir)
	os.Exit(code)
}

func (r *rig) tmux(args ...string) string {
	r.t.Helper()
	out, err := exec.Command("tmux", append([]string{"-L", r.socket}, args...)...).CombinedOutput()
	if err != nil {
		r.t.Fatalf("tmux %v: %s", args, out)
	}
	return strings.TrimSpace(string(out))
}

func waitFor(t *testing.T, what string, fn func() bool) {
	t.Helper()
	for i := 0; i < 800; i++ {
		if fn() {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func readLog(path string) []string {
	data, err := os.ReadFile(path)
	if err != nil || len(data) == 0 {
		return nil
	}
	return strings.Split(strings.TrimRight(string(data), "\n"), "\n")
}

type rig struct {
	t                                        *testing.T
	tmp, socket, socketPath, harness, sender string
	log                                      string
	pathFirst                                string   // a folder put before binDir on harness-ops's PATH
	extraEnv                                 []string // per-call env overrides appended to subprocess env
}

func fakeCmd(log string) string { return filepath.Join(binDir, "fakeharness") + " " + log }

// ompCmd runs the fake as omp: a lead with a calibrated input line, the only kind the watcher types
// dialog notices to.
func ompCmd(log string) string { return filepath.Join(binDir, "omp", "omp") + " " + log }

// lead opens a pane running the fake as omp, and returns it and its log.
func (r *rig) lead() (string, string) {
	r.t.Helper()
	log := filepath.Join(r.tmp, "lead.log")
	p := r.tmux("new-window", "-d", "-P", "-F", "#{pane_id}", "-n", "lead", "--", ompCmd(log))
	r.tmux("set-option", "-p", "-t", p, "@termctl_label", "lead")
	waitFor(r.t, "lead prompt", func() bool { return strings.Contains(r.tmux("capture-pane", "-p", "-t", p), "╰─") })
	return p, log
}

func (r *rig) promptShown(pane string) bool {
	for _, f := range strings.Fields(r.tmux("capture-pane", "-p", "-t", pane)) {
		if f == ">" {
			return true
		}
	}
	return false
}

func newRig(t *testing.T) *rig {
	t.Helper()
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux not installed")
	}
	t.Parallel()
	e2eSem <- struct{}{}
	t.Cleanup(func() { <-e2eSem })
	sock := fmt.Sprintf("termctl-test-e2e-%d-%d", os.Getpid(), e2eSocketSeq.Add(1))
	exec.Command("tmux", "-L", sock, "kill-server").Run()
	r := &rig{t: t, tmp: t.TempDir(), socket: sock}
	r.tmux("new-session", "-d", "-s", "base", "-x", "200", "-y", "50")
	t.Cleanup(func() { exec.Command("tmux", "-L", sock, "kill-server").Run() })
	r.log = filepath.Join(r.tmp, "harness.log")
	r.harness = r.tmux("new-window", "-d", "-P", "-F", "#{pane_id}", "-n", "fakeh", "--", fakeCmd(r.log))
	r.sender = r.tmux("new-window", "-d", "-P", "-F", "#{pane_id}", "-n", "sender", "--", "sleep 300")
	r.tmux("set-option", "-p", "-t", r.harness, "@termctl_label", "fakeh")
	r.tmux("set-option", "-p", "-t", r.sender, "@termctl_label", "sender")
	waitFor(t, "fake prompt", func() bool { return r.promptShown(r.harness) })
	r.socketPath = r.tmux("display-message", "-p", "#{socket_path}")
	return r
}

func (r *rig) ops(pane string, args ...string) (int, string, string) {
	r.t.Helper()
	return r.opsBin(filepath.Join(binDir, "harness-ops"), pane, args...)
}

// opsBin is ops through another copy of harness-ops.
func (r *rig) opsBin(bin, pane string, args ...string) (int, string, string) {
	r.t.Helper()
	cmd := exec.Command(bin, append([]string{"--backend", "tmux", "-L", r.socket}, args...)...)
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "ITERM_SESSION_ID=") && !strings.HasPrefix(kv, "REX_") && (!strings.HasPrefix(kv, "TMUX") || strings.HasPrefix(kv, "TMUX_TMPDIR=")) {
			cmd.Env = append(cmd.Env, kv)
		}
	}
	cmd.Env = append(cmd.Env, fmt.Sprintf("TMUX=%s,1,0", r.socketPath), "TMUX_PANE="+pane, "TERMCTL_STATE_DIR="+filepath.Join(r.tmp, "state"),
		"PATH="+strings.TrimPrefix(r.pathFirst+":", ":")+binDir+":"+os.Getenv("PATH"))
	cmd.Env = append(cmd.Env, r.extraEnv...)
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

// The message failure case: /clear then a message must be two separate lines.
func TestClearFirstProducesTwoSeparateLines(t *testing.T) {
	r := newRig(t)
	code, out, stderr := r.ops(r.sender, "msg", "--clear-first", "fakeh", "please", "start", "over")
	if code != 0 {
		t.Fatal(code, out, stderr)
	}
	waitFor(t, "two log lines", func() bool { return len(readLog(r.log)) >= 2 })
	lines := readLog(r.log)
	t.Log(lines)
	if len(lines) != 2 || lines[0] != "/clear" || lines[1] != "please start over — tmux:"+r.sender+" via harness-ops" {
		t.Fatalf("%q", lines)
	}
}

func TestDraftRefusedExit4(t *testing.T) {
	r := newRig(t)
	r.tmux("send-keys", "-l", "-t", r.harness, "typing a draft")
	waitFor(t, "draft", func() bool { return strings.Contains(r.tmux("capture-pane", "-p", "-t", r.harness), "typing a draft") })
	code, _, stderr := r.ops(r.sender, "msg", "fakeh", "hello")
	if code != 4 || !strings.Contains(stderr, "draft") || len(readLog(r.log)) != 0 {
		t.Fatal(code, stderr)
	}
}

func TestSlashWaitReturnsAfterClear(t *testing.T) {
	r := newRig(t)
	code, _, stderr := r.ops(r.sender, "slash", "--wait", "fakeh", "/clear")
	if code != 0 || len(readLog(r.log)) != 1 || !strings.Contains(r.tmux("capture-pane", "-p", "-t", r.harness), "<<CLEARED>>") {
		t.Fatal(code, stderr, readLog(r.log))
	}
}

func TestSelfRefused(t *testing.T) {
	r := newRig(t)
	code, _, stderr := r.ops(r.sender, "msg", "sender", "hi")
	if code != 2 || !strings.Contains(stderr, "own pane") {
		t.Fatal(code, stderr)
	}
}

func TestSpawnSubmitsFirstPromptAndCloses(t *testing.T) {
	r := newRig(t)
	log2 := filepath.Join(r.tmp, "spawned.log")
	code, out, stderr := r.ops(r.sender, "spawn", "generic", "--where", "tab", "--cwd", r.tmp, "--command", fakeCmd(log2), "--label", "worker-2", "--prompt", "first prompt")
	if code != 0 {
		t.Fatal(out, stderr)
	}
	waitFor(t, "first prompt", func() bool { return len(readLog(log2)) > 0 })
	if readLog(log2)[0] != "first prompt" {
		t.Fatal(readLog(log2))
	}
	if code, out, _ := r.ops(r.sender, "which", "worker-2"); code != 0 || !strings.Contains(out, "worker-2") {
		t.Fatal(code, out)
	}
	if code, _, stderr := r.ops(r.sender, "close", "worker-2"); code != 0 {
		t.Fatal(stderr)
	}
}

func newTask(t *testing.T, r *rig, brief string) (string, map[string]any, string) {
	t.Helper()
	log := filepath.Join(r.tmp, "worker.log")
	code, out, stderr := r.ops(r.harness, "task", "new", "generic", "--title", "report", "--brief", brief, "--cwd", r.tmp, "--command", fakeCmd(log), "--timeout", "30")
	if code != 0 {
		t.Fatal(out, stderr)
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	id := lines[len(lines)-1]
	code, out, stderr = r.ops(r.harness, "task", "show", id, "--json")
	if code != 0 {
		t.Fatal(stderr)
	}
	var task map[string]any
	if err := json.Unmarshal([]byte(out), &task); err != nil {
		t.Fatal(err)
	}
	return id, task, log
}

func workerPane(task map[string]any) string { return strings.SplitN(task["pane"].(string), ":", 2)[1] }

func TestTaskNewDoneNotifyClose(t *testing.T) {
	r := newRig(t)
	id, task, workerLog := newTask(t, r, "write the report")
	waitFor(t, "brief", func() bool { return len(readLog(workerLog)) > 0 })
	line := readLog(workerLog)[0]
	t.Log(line)
	if !strings.HasPrefix(line, "task "+id+": write the report") || !strings.HasSuffix(line, " via harness-ops") || !strings.Contains(line, "task done "+id) {
		t.Fatal(line)
	}
	worker := workerPane(task)
	if code, _, stderr := r.ops(r.harness, "task", "close", id); code != 6 {
		t.Fatal(code, stderr)
	}
	if code, out, stderr := r.ops(worker, "task", "done", id, "--status", "ok", "--summary", "report written"); code != 0 || !strings.Contains(out, "ready") {
		t.Fatal(code, out, stderr)
	}
	waitFor(t, "owner notified", func() bool { return len(readLog(r.log)) > 0 })
	note := readLog(r.log)[0]
	t.Log(note)
	if !strings.HasSuffix(note, " via harness-ops") || !strings.Contains(note, "RE: task "+id) || !strings.Contains(note, "report written") {
		t.Fatal(note)
	}
	if !r.paneAlive(worker) {
		t.Fatal("task done closed the worker's pane")
	}
	if _, out, _ := r.ops(r.harness, "task", "ls"); !strings.Contains(out, id) || !strings.Contains(out, "ready") || !strings.Contains(out, "report written") {
		t.Fatal(out)
	}
	if code, _, _ := r.ops(r.harness, "task", "close", id); code != 6 {
		t.Fatal("close before accept must be refused: ", code)
	}
	if code, _, stderr := r.ops(worker, "task", "accept", id); code != 2 {
		t.Fatal("the worker must not accept: ", code, stderr)
	}

	// Round 2 in the same session.
	if code, _, stderr := r.ops(r.harness, "task", "send", id, "please", "fix", "the", "typo"); code != 0 {
		t.Fatal(stderr)
	}
	waitFor(t, "round 2 message", func() bool { return len(readLog(workerLog)) >= 2 })
	if _, out, _ := r.ops(r.harness, "task", "show", id, "--json"); !strings.Contains(out, `"round": 2`) || !strings.Contains(out, `"status": "running"`) {
		t.Fatal(out)
	}
	if code, out, stderr := r.ops(worker, "task", "done", id, "--status", "ok", "--summary", "typo fixed"); code != 0 {
		t.Fatal(out, stderr)
	}
	waitFor(t, "second note", func() bool { return len(readLog(r.log)) > 1 })
	if !strings.Contains(readLog(r.log)[1], "round 2") {
		t.Fatal(readLog(r.log))
	}

	if code, _, stderr := r.ops(r.harness, "task", "accept", id, "--close"); code != 0 {
		t.Fatal(stderr)
	}
	if r.paneAlive(worker) {
		t.Fatal("accept --close left the worker pane")
	}
	if _, out, _ := r.ops(r.harness, "task", "ls"); strings.Contains(out, id) {
		t.Fatal(out)
	}

	// The journal holds the whole task, so a new session can resume it.
	code, out, stderr := r.ops(r.harness, "log", "--task", id)
	if code != 0 {
		t.Fatal(stderr)
	}
	var events []string
	for _, l := range strings.Split(strings.TrimSpace(out), "\n") {
		events = append(events, strings.Fields(l)[2])
	}
	want := "spawn task.new task.done msg msg task.done msg task.accept task.close"
	if strings.Join(events, " ") != want {
		t.Fatalf("log --task %s: events %v, want %s\n%s", id, events, want, out)
	}
	code, out, stderr = r.ops(r.harness, "resume", id)
	if code != 0 {
		t.Fatal(stderr)
	}
	t.Log(out)
	for _, s := range []string{"## Brief", "write the report", "report written", "please fix the typo", "typo fixed", "task.close"} {
		if !strings.Contains(out, s) {
			t.Fatalf("resume lacks %q", s)
		}
	}
}

func (r *rig) paneAlive(pane string) bool {
	r.t.Helper()
	for _, p := range strings.Fields(r.tmux("list-panes", "-a", "-F", "#{pane_id}")) {
		if p == pane {
			return true
		}
	}
	return false
}

// A tab must survive the harness: the shell stays, the error stays on screen, the owner is told.
func TestHarnessExitLeavesPaneAndTellsOwner(t *testing.T) {
	r := newRig(t)
	id, task, _ := newTask(t, r, "x")
	worker := workerPane(task)
	r.tmux("send-keys", "-t", worker, "C-d") // EOF ends the fake harness
	waitFor(t, "status exited", func() bool {
		_, out, _ := r.ops(r.harness, "task", "show", id, "--json")
		return strings.Contains(out, `"status": "exited"`)
	})
	if !r.paneAlive(worker) {
		t.Fatal("the pane died with the harness")
	}
	waitFor(t, "exit message on screen", func() bool {
		return strings.Contains(r.tmux("capture-pane", "-p", "-t", worker), "exited with status")
	})
	waitFor(t, "owner told", func() bool { return len(readLog(r.log)) > 0 })
	note := readLog(r.log)[0]
	t.Log(note)
	if !strings.Contains(note, id) || !strings.Contains(note, "exited") {
		t.Fatal(note)
	}
	if code, _, _ := r.ops(r.harness, "task", "send", id, "hello?"); code != 2 {
		t.Fatal(code)
	}
	if code, _, _ := r.ops(r.harness, "task", "close", id); code != 6 {
		t.Fatal(code)
	}
	if code, _, stderr := r.ops(r.harness, "task", "close", "--force", id); code != 0 || r.paneAlive(worker) {
		t.Fatal(code, stderr)
	}
}

func TestPlainSpawnSurvivesItsHarness(t *testing.T) {
	r := newRig(t)
	log2 := filepath.Join(r.tmp, "s.log")
	code, out, stderr := r.ops(r.sender, "spawn", "generic", "--where", "tab", "--cwd", r.tmp, "--command", fakeCmd(log2), "--label", "keeper")
	if code != 0 {
		t.Fatal(out, stderr)
	}
	pane := strings.SplitN(strings.TrimSpace(out), ":", 2)[1]
	r.tmux("send-keys", "-t", pane, "C-d")
	waitFor(t, "exit message", func() bool { return strings.Contains(r.tmux("capture-pane", "-p", "-t", pane), "exited with status") })
	if !r.paneAlive(pane) {
		t.Fatal("pane died")
	}
}

func TestTaskWaitAnyAndLost(t *testing.T) {
	r := newRig(t)
	id, task, _ := newTask(t, r, "x")
	if code, _, _ := r.ops(r.harness, "task", "wait", "--any", "--timeout", "1"); code != 5 {
		t.Fatal(code)
	}
	r.tmux("kill-pane", "-t", workerPane(task))
	if code, out, stderr := r.ops(r.harness, "task", "wait", id, "--timeout", "20"); code != 0 || !strings.Contains(out, "lost") {
		t.Fatal(code, out, stderr)
	}
}

func TestNotificationWaitsForOwnerDraft(t *testing.T) {
	r := newRig(t)
	id, task, _ := newTask(t, r, "x")
	r.tmux("send-keys", "-l", "-t", r.harness, "owner draft")
	waitFor(t, "draft", func() bool { return strings.Contains(r.tmux("capture-pane", "-p", "-t", r.harness), "owner draft") })
	code, out, stderr := r.ops(workerPane(task), "task", "done", id, "--status", "ok", "--summary", "held back")
	if code != 0 || !strings.Contains(out, "pending") || len(readLog(r.log)) != 0 {
		t.Fatal(code, out, stderr)
	}
	r.tmux("send-keys", "-t", r.harness, "C-u")
	waitFor(t, "draft gone", func() bool { return !strings.Contains(r.tmux("capture-pane", "-p", "-t", r.harness), "owner draft") })
	if code, _, _ := r.ops(r.harness, "task", "ls"); code != 0 { // any harness-ops call delivers
		t.Fatal(code)
	}
	waitFor(t, "late delivery", func() bool { return len(readLog(r.log)) > 0 })
	if !strings.Contains(readLog(r.log)[0], "held back") {
		t.Fatal(readLog(r.log))
	}
}

func TestCloseCommandSafety(t *testing.T) {
	r := newRig(t)
	if code, _, _ := r.ops(r.sender, "close", "sender", "--force"); code != 2 {
		t.Fatal(code)
	}
	extra := r.tmux("new-window", "-d", "-P", "-F", "#{pane_id}", "-n", "extra", "--", "sleep 60")
	r.tmux("set-option", "-p", "-t", extra, "@termctl_label", "extra")
	if code, _, _ := r.ops(r.sender, "close", "extra"); code != 6 {
		t.Fatal(code)
	}
	if code, _, stderr := r.ops(r.sender, "close", "--force", "extra"); code != 0 {
		t.Fatal(stderr)
	}
}

func TestDeferredTaskAndSpawnTransferStaySilent(t *testing.T) {
	r := newRig(t)
	lead, leadLog := r.lead()

	// 1. task new --defer: ack, progress --notify, and task done --status ok must never notify the parent.
	w1Log := filepath.Join(r.tmp, "w1.log")
	code, out, stderr := r.ops(lead, "task", "new", "generic", "--title", "defer-ok", "--brief", "do work", "--cwd", r.tmp, "--command", fakeCmd(w1Log), "--timeout", "30", "--defer")
	if code != 0 {
		t.Fatalf("task new --defer: code=%d out=%q err=%q", code, out, stderr)
	}
	id1 := strings.TrimSpace(out)
	_, show1, _ := r.ops(lead, "task", "show", id1, "--json")
	var t1 map[string]any
	if err := json.Unmarshal([]byte(show1), &t1); err != nil {
		t.Fatal(err)
	}
	w1Pane := workerPane(t1)
	if code, _, stderr := r.ops(w1Pane, "ack", id1, "started"); code != 0 {
		t.Fatalf("ack: %s", stderr)
	}
	if code, pout, perr := r.ops(w1Pane, "task", "progress", id1, "--summary", "step 1", "--notify"); code != 0 || !strings.Contains(pout, "recorded; owner not notified") {
		t.Fatalf("progress: code=%d out=%q err=%q", code, pout, perr)
	}
	if code, _, stderr := r.ops(w1Pane, "task", "done", id1, "--status", "ok", "--summary", "finished"); code != 0 {
		t.Fatalf("done: %s", stderr)
	}

	// 2. task new --defer + task exited: must never notify the parent.
	w2Log := filepath.Join(r.tmp, "w2.log")
	code, out, stderr = r.ops(lead, "task", "new", "generic", "--title", "defer-exit", "--brief", "crash", "--cwd", r.tmp, "--command", fakeCmd(w2Log), "--timeout", "30", "--defer")
	if code != 0 {
		t.Fatalf("task new --defer 2: code=%d out=%q err=%q", code, out, stderr)
	}
	id2 := strings.TrimSpace(out)
	_, show2, _ := r.ops(lead, "task", "show", id2, "--json")
	var t2 map[string]any
	if err := json.Unmarshal([]byte(show2), &t2); err != nil {
		t.Fatal(err)
	}
	if code, _, stderr := r.ops(workerPane(t2), "task", "exited", id2, "--code", "1"); code != 0 {
		t.Fatalf("exited: %s", stderr)
	}

	// 3. spawn --transfer: standalone pane with TransferSuffix, not in ls --mine, refuses report, close needs --force.
	xferLog := filepath.Join(r.tmp, "xfer.log")
	code, out, stderr = r.ops(lead, "spawn", "generic", "--where", "tab", "--cwd", r.tmp, "--command", fakeCmd(xferLog), "--label", "xfer-1", "--prompt", "continue work", "--transfer", "--timeout", "30")
	if code != 0 {
		t.Fatalf("spawn --transfer: code=%d out=%q err=%q", code, out, stderr)
	}
	xferID := strings.TrimSpace(out)
	xferPane := strings.SplitN(xferID, ":", 2)[1]
	waitFor(t, "transfer prompt", func() bool { return len(readLog(xferLog)) > 0 })
	if got := readLog(xferLog)[0]; !strings.HasSuffix(got, "[transfer: standalone session for the user; do not message the sender]") {
		t.Fatalf("transfer prompt: %q", got)
	}
	if code, mineOut, _ := r.ops(lead, "ls", "--mine"); code != 0 || strings.Contains(mineOut, "xfer-1") {
		t.Fatalf("ls --mine included transfer pane: %s", mineOut)
	}
	if code, _, _ := r.ops(xferPane, "report", "hi", "--notify"); code != 2 {
		t.Fatalf("report from transfer pane expected exit 2, got %d", code)
	}
	if code, _, _ := r.ops(lead, "close", "xfer-1"); code != 6 {
		t.Fatalf("close without --force expected exit 6, got %d", code)
	}
	if code, _, stderr := r.ops(lead, "close", "--force", "xfer-1"); code != 0 {
		t.Fatalf("close --force: %s", stderr)
	}

	time.Sleep(500 * time.Millisecond)
	if lines := readLog(leadLog); len(lines) != 0 {
		t.Fatalf("parent pane received unexpected messages: %q", lines)
	}
}

// TestClearFirstOnITerm2 is opt-in (TERMCTL_ITERM_TEST=1): one scratch tab, closed at the end. It sends only to that tab.
func TestClearFirstOnITerm2(t *testing.T) {
	if os.Getenv("TERMCTL_ITERM_TEST") != "1" {
		t.Skip("set TERMCTL_ITERM_TEST=1")
	}
	tmp := t.TempDir()
	log := filepath.Join(tmp, "harness.log")
	b, err := term.Make("iterm2", "", "")
	if err != nil {
		t.Fatal(err)
	}
	p, err := b.Spawn("tab", fakeCmd(log), tmp, "termctl-iterm-test")
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close(p)
	label := "termctl-iterm-test-" + fmt.Sprint(os.Getpid())
	if err := b.SetLabel(p, label); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "fake prompt", func() bool {
		lines, err := b.Capture(p, 40)
		if err != nil {
			t.Fatal(err)
		}
		for _, l := range lines {
			if strings.TrimSpace(l) == ">" {
				return true
			}
		}
		return false
	})
	cmd := exec.Command(filepath.Join(binDir, "harness-ops"), "--backend", "iterm2", "msg", "--clear-first", label, "start", "over")
	cmd.Env = append(os.Environ(), "TERMCTL_STATE_DIR="+filepath.Join(tmp, "state"))
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatal(string(out), err)
	}
	waitFor(t, "two log lines", func() bool { return len(readLog(log)) >= 2 })
	lines := readLog(log)
	t.Log(lines)
	if len(lines) != 2 || lines[0] != "/clear" || !strings.HasPrefix(lines[1], "start over — ") || !strings.HasSuffix(lines[1], " via harness-ops") {
		t.Fatalf("%q", lines)
	}
}

// TestHarnessExitOnITerm2 is opt-in: two scratch tabs, closed at the end. It sends only to those tabs.
func TestHarnessExitOnITerm2(t *testing.T) {
	if os.Getenv("TERMCTL_ITERM_TEST") != "1" {
		t.Skip("set TERMCTL_ITERM_TEST=1")
	}
	tmp := t.TempDir()
	ownerLog, workerLog := filepath.Join(tmp, "owner.log"), filepath.Join(tmp, "worker.log")
	b, err := term.Make("iterm2", "", "")
	if err != nil {
		t.Fatal(err)
	}
	owner, err := b.Spawn("tab", fakeCmd(ownerLog), tmp, "termctl-owner-test")
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close(owner)
	time.Sleep(3 * time.Second)
	run := func(args ...string) (int, string, string) {
		cmd := exec.Command(filepath.Join(binDir, "harness-ops"), append([]string{"--backend", "iterm2"}, args...)...)
		cmd.Env = append(os.Environ(), "TERMCTL_STATE_DIR="+filepath.Join(tmp, "state"), "ITERM_SESSION_ID=w0:"+owner.Native)
		var stdout, stderr strings.Builder
		cmd.Stdout, cmd.Stderr = &stdout, &stderr
		err := cmd.Run()
		code := 0
		if ee, ok := err.(*exec.ExitError); ok {
			code = ee.ExitCode()
		}
		return code, stdout.String(), stderr.String()
	}
	code, out, stderr := run("task", "new", "generic", "--title", "x", "--brief", "b", "--cwd", tmp, "--command", fakeCmd(workerLog), "--timeout", "30")
	if code != 0 {
		t.Fatal(out, stderr)
	}
	id := strings.TrimSpace(out)
	_, shown, _ := run("task", "show", id, "--json")
	var task map[string]any
	json.Unmarshal([]byte(shown), &task)
	native := strings.SplitN(task["pane"].(string), ":", 2)[1]
	worker := &term.Pane{ID: task["pane"].(string), Backend: "iterm2", Native: native}
	defer b.Close(worker)
	waitFor(t, "brief", func() bool { return len(readLog(workerLog)) > 0 })
	if err := b.SendKey(worker, "ctrl-d"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "status exited", func() bool {
		_, shown, _ := run("task", "show", id, "--json")
		return strings.Contains(shown, `"status": "exited"`)
	})
	waitFor(t, "exit message on screen", func() bool {
		lines, err := b.Capture(worker, 40)
		if err != nil {
			t.Fatal("the pane died with the harness: ", err)
		}
		return strings.Contains(strings.Join(lines, "\n"), "exited with status")
	})
	waitFor(t, "owner told", func() bool { return len(readLog(ownerLog)) > 0 })
	t.Log(readLog(ownerLog)[0])
	if !strings.Contains(readLog(ownerLog)[0], "exited") {
		t.Fatal(readLog(ownerLog))
	}
}

func TestTmuxStatusFallbackCLI(t *testing.T) {
	r := newRig(t)
	lead, _ := r.lead()

	code, out, stderr := r.opsBin(filepath.Join(binDir, "termctl"), r.sender, "status", "--json")
	if code != 0 {
		t.Fatalf("termctl status: %d %s", code, stderr)
	}
	var termRows []struct {
		ID        string `json:"id"`
		State     string `json:"state"`
		Supported bool   `json:"supported"`
	}
	if err := json.Unmarshal([]byte(out), &termRows); err != nil || len(termRows) == 0 {
		t.Fatalf("termctl status --json: %v %s", err, out)
	}
	for _, row := range termRows {
		if row.Supported || row.State != "" {
			t.Fatalf("tmux should report supported=false and empty state: %+v", row)
		}
	}

	code, out, stderr = r.ops(r.sender, "status", "--json")
	if code != 0 {
		t.Fatalf("harness-ops status: %d %s", code, stderr)
	}
	var hRows []struct {
		ID     string `json:"id"`
		State  string `json:"state"`
		Source string `json:"source"`
	}
	if err := json.Unmarshal([]byte(out), &hRows); err != nil || len(hRows) == 0 {
		t.Fatalf("harness-ops status --json: %v %s", err, out)
	}
	byID := map[string]struct{ state, source string }{}
	for _, row := range hRows {
		byID[row.ID] = struct{ state, source string }{row.State, row.Source}
	}
	if got := byID["tmux:"+lead]; got.source != "screen" || got.state != "idle" {
		t.Fatalf("lead omp fallback = %+v, want screen/idle", got)
	}
	if got := byID["tmux:"+r.sender]; got.source != "none" || got.state != "" {
		t.Fatalf("sender fallback = %+v, want none/empty", got)
	}
}

func TestExternalTomlHarnessSpawnAndProfileTest(t *testing.T) {
	r := newRig(t)
	customDir := filepath.Join(r.tmp, "harnesses")
	if err := os.MkdirAll(customDir, 0o755); err != nil {
		t.Fatal(err)
	}
	customBin := filepath.Join(r.tmp, "custombot")
	copyBin(filepath.Join(binDir, "fakeharness"), customBin)
	botLog := filepath.Join(r.tmp, "custombot.log")
	tomlBody := fmt.Sprintf(`processes = ["custombot"]
command = %q
calibrated = true
prompt_required = true
stable_seconds = 0.5
interrupt_keys = ["ctrl-c"]

[input]
kind = "generic"
pattern = '^\s*>\s?(.*)$'
`, customBin+" "+botLog)
	if err := os.WriteFile(filepath.Join(customDir, "custombot.toml"), []byte(tomlBody), 0o644); err != nil {
		t.Fatal(err)
	}
	r.extraEnv = []string{"TERMCTL_HARNESS_DIR=" + customDir}

	code, lsOut, stderr := r.ops(r.sender, "profile", "ls", "--json")
	if code != 0 || !strings.Contains(lsOut, `"custombot"`) {
		t.Fatalf("profile ls exit %d: %s / %s", code, lsOut, stderr)
	}

	code, showOut, stderr := r.ops(r.sender, "profile", "show", "custombot", "--json")
	if code != 0 || !strings.Contains(showOut, `"custombot"`) {
		t.Fatalf("profile show exit %d: %s / %s", code, showOut, stderr)
	}

	code, spawned, stderr := r.ops(r.sender, "spawn", "custombot", "--cwd", r.tmp, "--label", "extbot", "--prompt", "hello from external toml", "--timeout", "15")
	if code != 0 {
		t.Fatalf("spawn custombot exit %d: %s / %s", code, spawned, stderr)
	}
	paneID := strings.TrimSpace(spawned)
	defer func() { r.ops(r.sender, "close", "--force", paneID) }()

	waitFor(t, "external harness prompt received", func() bool {
		return len(readLog(botLog)) >= 1
	})
	if !strings.Contains(strings.Join(readLog(botLog), "\n"), "hello from external toml") {
		t.Fatalf("custombot log missing prompt: %v", readLog(botLog))
	}

	code, lsPanes, stderr := r.ops(r.sender, "ls", "--json")
	if code != 0 || !strings.Contains(lsPanes, `"harness": "custombot"`) {
		t.Fatalf("ls should recognize custombot process as custombot harness (exit %d): %s / %s", code, lsPanes, stderr)
	}

	code, testOut, stderr := r.ops(r.sender, "profile", "test", "custombot", "--pane", "extbot", "--json")
	if code != 0 || !strings.Contains(testOut, `"input_found": true`) {
		t.Fatalf("profile test --pane exit %d: %s / %s", code, testOut, stderr)
	}

	code, _, stderr = r.ops(r.sender, "msg", "extbot", "second external message")
	if code != 0 {
		t.Fatalf("msg extbot exit %d: %s", code, stderr)
	}
	waitFor(t, "external harness second message", func() bool {
		return strings.Contains(strings.Join(readLog(botLog), "\n"), "second external message")
	})
}

func TestBatchWindowCollapsesWorkerBurstAndQueueMsg(t *testing.T) {
	r := newRig(t)
	lead, leadLog := r.lead()
	// Give this rig its own config file and clear TERMCTL_BATCH_WINDOW so config governs both
	// commands and detached watchers spawned from here.
	r.extraEnv = []string{
		"TERMCTL_CONFIG=" + filepath.Join(r.tmp, "config"),
		"TERMCTL_BATCH_WINDOW=",
	}
	if code, _, stderr := r.ops(lead, "config", "set", "batch-window", "2s"); code != 0 {
		t.Fatalf("config set batch-window: %d %s", code, stderr)
	}

	startWorker := func(title, harnessName, cmd string) (string, string) {
		t.Helper()
		code, out, stderr := r.ops(lead, "task", "new", harnessName, "--title", title, "--brief", "work "+title, "--cwd", r.tmp, "--command", cmd, "--timeout", "30")
		if code != 0 {
			t.Fatalf("task new %s: %d %s %s", title, code, out, stderr)
		}
		lines := strings.Split(strings.TrimSpace(out), "\n")
		id := lines[len(lines)-1]
		code, showOut, stderr := r.ops(lead, "task", "show", id, "--json")
		if code != 0 {
			t.Fatalf("task show %s: %d %s", id, code, stderr)
		}
		var task map[string]any
		if err := json.Unmarshal([]byte(showOut), &task); err != nil {
			t.Fatal(err)
		}
		return id, workerPane(task)
	}

	w1Log := filepath.Join(r.tmp, "bw1.log")
	w2Log := filepath.Join(r.tmp, "bw2.log")
	w3Log := filepath.Join(r.tmp, "bw3.log")
	id1, p1 := startWorker("bw1", "generic", fakeCmd(w1Log))
	id2, p2 := startWorker("bw2", "generic", fakeCmd(w2Log))
	id3, p3 := startWorker("bw3", "generic", filepath.Join(binDir, "agy", "agy")+" "+w3Log)
	waitFor(t, "w1 brief", func() bool { return len(readLog(w1Log)) > 0 })
	waitFor(t, "w2 brief", func() bool { return len(readLog(w2Log)) > 0 })
	waitFor(t, "w3 brief", func() bool { return len(readLog(w3Log)) > 0 })
	waitFor(t, "w3 reads as agy", func() bool {
		_, out, _ := r.ops(lead, "which", "tmux:"+p3)
		return strings.Contains(out, " agy ")
	})

	// Two workers finish + plain send (opt-out auto-queue) while w3 stays running -> all 3 collapse into 1 batch.
	if code, _, stderr := r.ops(p1, "task", "done", id1, "--status", "ok", "--summary", "part one"); code != 0 {
		t.Fatalf("done 1: %d %s", code, stderr)
	}
	if code, _, stderr := r.ops(p2, "task", "done", id2, "--status", "ok", "--summary", "part two"); code != 0 {
		t.Fatalf("done 2: %d %s", code, stderr)
	}
	if code, out, stderr := r.ops(r.sender, "send", "tmux:"+lead, "extra queued note"); code != 0 || !strings.Contains(out, "queued for") {
		t.Fatalf("auto-queue send: code=%d out=%q stderr=%q", code, out, stderr)
	}

	waitFor(t, "collapsed batch delivered to lead", func() bool {
		return len(readLog(leadLog)) >= 1
	})
	// Give an extra beat to confirm all 3 arrived as ONE message, not 3 separate messages.
	time.Sleep(300 * time.Millisecond)
	lines := readLog(leadLog)
	if len(lines) != 1 || !strings.HasPrefix(lines[0], "BATCH (3 notices):") ||
		!strings.Contains(lines[0], id1) || !strings.Contains(lines[0], id2) ||
		!strings.Contains(lines[0], "extra queued note") ||
		!strings.HasSuffix(lines[0], " — batch via harness-ops") {
		t.Fatalf("expected 1 collapsed batch of 3 notices, got %d lines: %q", len(lines), lines)
	}

	// Both tasks have a per-lease msg entry in the journal.
	for _, id := range []string{id1, id2} {
		code, logOut, stderr := r.ops(lead, "log", "--task", id)
		if code != 0 || !strings.Contains(logOut, " msg ") {
			t.Fatalf("expected msg journal entry for %s: code=%d out=%q err=%s", id, code, logOut, stderr)
		}
	}

	// --no-queue bypasses batching even while batch-window = 2s.
	if code, out, stderr := r.ops(r.sender, "send", "--no-queue", "tmux:"+lead, "urgent direct note"); code != 0 || !strings.Contains(out, "sent to") {
		t.Fatalf("send --no-queue: code=%d out=%q stderr=%q", code, out, stderr)
	}
	waitFor(t, "no-queue note arrives immediately", func() bool {
		for _, ln := range readLog(leadLog) {
			if strings.Contains(ln, "urgent direct note") && !strings.Contains(ln, "BATCH") {
				return true
			}
		}
		return false
	})

	// While an auto-queued notice holds on batch-window, a dialog on w3 bypasses the hold urgently.
	if code, _, stderr := r.ops(r.sender, "send", "tmux:"+lead, "waiting behind dialog"); code != 0 {
		t.Fatalf("auto-queue send 2: %d %s", code, stderr)
	}
	r.tmux("send-keys", "-t", p3, "/dialog", "Enter")
	waitFor(t, "dialog arrives before queued note", func() bool {
		for _, ln := range readLog(leadLog) {
			if strings.Contains(ln, "task "+id3) && strings.Contains(ln, "DIALOG") {
				return true
			}
		}
		return false
	})
	var dlgLine string
	for _, ln := range readLog(leadLog) {
		if strings.Contains(ln, "task "+id3) && strings.Contains(ln, "DIALOG") {
			dlgLine = ln
			break
		}
	}
	fp := dialogFP.FindStringSubmatch(dlgLine)[1]
	if code, _, stderr := r.ops(lead, "answer", id3, "3", "--expect", fp); code != 0 {
		t.Fatalf("answer w3 dialog: %d %s", code, stderr)
	}

	// Live config change without restarting the watcher: batch-window = 0s flushes w3 immediately.
	waitFor(t, "queued note flushed", func() bool {
		return strings.Contains(strings.Join(readLog(leadLog), "\n"), "waiting behind dialog")
	})
	if code, _, stderr := r.ops(lead, "config", "set", "batch-window", "0s"); code != 0 {
		t.Fatalf("config set 0s: %d %s", code, stderr)
	}
	if code, _, stderr := r.ops(p3, "task", "done", id3, "--status", "ok", "--summary", "part three immediate"); code != 0 {
		t.Fatalf("done 3: %d %s", code, stderr)
	}
	waitFor(t, "w3 result delivered", func() bool {
		return strings.Contains(strings.Join(readLog(leadLog), "\n"), "RE: task "+id3)
	})
}

func TestBatchWindowAutoDynamicOnOffAndQuietGap(t *testing.T) {
	r := newRig(t)
	lead, leadLog := r.lead()
	r.extraEnv = []string{
		"TERMCTL_CONFIG=" + filepath.Join(r.tmp, "config"),
		"TERMCTL_BATCH_WINDOW=",
	}

	if code, out, stderr := r.ops(lead, "config"); code != 0 || !strings.Contains(out, "batch-window = auto\t# default;") {
		t.Fatalf("default config should be auto: code=%d out=%q err=%s", code, out, stderr)
	}

	startWorker := func(title string) (string, string, string) {
		t.Helper()
		wlog := filepath.Join(r.tmp, title+".log")
		code, out, stderr := r.ops(lead, "task", "new", "generic", "--title", title, "--brief", "work "+title, "--cwd", r.tmp, "--command", fakeCmd(wlog), "--timeout", "30")
		if code != 0 {
			t.Fatalf("task new %s: %d %s %s", title, code, out, stderr)
		}
		lines := strings.Split(strings.TrimSpace(out), "\n")
		id := lines[len(lines)-1]
		code, showOut, stderr := r.ops(lead, "task", "show", id, "--json")
		if code != 0 {
			t.Fatalf("task show %s: %d %s", id, code, stderr)
		}
		var task map[string]any
		if err := json.Unmarshal([]byte(showOut), &task); err != nil {
			t.Fatal(err)
		}
		waitFor(t, title+" brief", func() bool { return len(readLog(wlog)) > 0 })
		return id, workerPane(task), wlog
	}

	id1, p1, _ := startWorker("aw1")
	id2, p2, _ := startWorker("aw2")
	_, _, _ = startWorker("aw3")
	_, _, _ = startWorker("aw4")

	// Quiet session -> Auto OFF: w1 finishes alone and arrives immediately (no BATCH wrapper).
	if code, _, stderr := r.ops(p1, "task", "done", id1, "--status", "ok", "--summary", "solo first"); code != 0 {
		t.Fatalf("done 1: %d %s", code, stderr)
	}
	waitFor(t, "solo first delivered", func() bool { return len(readLog(leadLog)) >= 1 })
	if lines := readLog(leadLog); len(lines) != 1 || !strings.Contains(lines[0], "RE: task "+id1) || strings.Contains(lines[0], "BATCH") {
		t.Fatalf("expected solo immediate delivery under quiet auto mode, got %q", lines)
	}

	// Immediately after (<30s recent window), Auto ON -> w2 done + plain send collapse into 1 BATCH via quiet-gap.
	if code, _, stderr := r.ops(p2, "task", "done", id2, "--status", "ok", "--summary", "wave second"); code != 0 {
		t.Fatalf("done 2: %d %s", code, stderr)
	}
	if code, out, stderr := r.ops(r.sender, "send", "tmux:"+lead, "wave msg"); code != 0 || !strings.Contains(out, "queued for") {
		t.Fatalf("auto-queue send in wave: code=%d out=%q stderr=%q", code, out, stderr)
	}
	waitFor(t, "wave batch delivered", func() bool { return len(readLog(leadLog)) >= 2 })
	lines := readLog(leadLog)
	if !strings.HasPrefix(lines[1], "BATCH (2 notices):") || !strings.Contains(lines[1], id2) || !strings.Contains(lines[1], "wave msg") {
		t.Fatalf("expected collapsed wave batch, got %q", lines)
	}
}

func TestAgyDirectSendAndRuntimeHarnessConfig(t *testing.T) {
	r := newRig(t)
	cfgPath := filepath.Join(r.tmp, "config")
	r.extraEnv = []string{
		"TERMCTL_CONFIG=" + cfgPath,
		"TERMCTL_BATCH_WINDOW=",
	}

	// Open an agy lead pane with ruled box prompt and start a wakeable watcher via task new.
	agyLog := filepath.Join(r.tmp, "agy-lead.log")
	agyCmd := fmt.Sprintf("FAKE_AGY_BOX=1 exec %s %s", filepath.Join(binDir, "agy", "agy"), agyLog)
	agyPane := r.tmux("new-window", "-d", "-P", "-F", "#{pane_id}", "-n", "agy-lead", "--", "sh", "-c", agyCmd)
	r.tmux("set-option", "-p", "-t", agyPane, "@termctl_label", "agy-lead")
	waitFor(t, "agy prompt", func() bool { return strings.Contains(r.tmux("capture-pane", "-p", "-t", agyPane), "for shortcuts") })
	waitFor(t, "agy identified", func() bool {
		_, out, _ := r.ops(r.sender, "which", "tmux:"+agyPane)
		return strings.Contains(out, " agy ")
	})

	if code, _, stderr := r.ops(agyPane, "config", "set", "batch-window", "2s"); code != 0 {
		t.Fatalf("config set batch-window: %d %s", code, stderr)
	}
	startWorker := func(title string) (string, string) {
		t.Helper()
		wlog := filepath.Join(r.tmp, title+".log")
		code, out, stderr := r.ops(agyPane, "task", "new", "generic", "--title", title, "--brief", "hold", "--cwd", r.tmp, "--command", fakeCmd(wlog), "--timeout", "30")
		if code != 0 {
			t.Fatalf("task new %s from agy: %d %s %s", title, code, out, stderr)
		}
		lines := strings.Split(strings.TrimSpace(out), "\n")
		id := lines[len(lines)-1]
		code, showOut, stderr := r.ops(agyPane, "task", "show", id, "--json")
		if code != 0 {
			t.Fatalf("task show %s: %d %s", id, code, stderr)
		}
		var task map[string]any
		if err := json.Unmarshal([]byte(showOut), &task); err != nil {
			t.Fatal(err)
		}
		waitFor(t, title+" brief", func() bool { return len(readLog(wlog)) > 0 })
		return id, workerPane(task)
	}
	id1, p1 := startWorker("agy-w1")

	// Wait until the watcher lock for agyPane is held (wakeable).
	waitFor(t, "agy watcher running", func() bool {
		matches, _ := filepath.Glob(filepath.Join(r.tmp, "state", "watch", "*.lock"))
		for _, m := range matches {
			data, _ := os.ReadFile(m)
			if strings.Contains(string(data), "wake") {
				return true
			}
		}
		return false
	})

	// 1. Default for agy: msg-queue=off -> plain send arrives directly without queueing!
	if code, out, stderr := r.ops(r.sender, "send", "tmux:"+agyPane, "direct agy ping"); code != 0 || !strings.Contains(out, "sent to") {
		t.Fatalf("default send to watched agy: code=%d out=%q err=%s", code, out, stderr)
	}
	waitFor(t, "direct ping received", func() bool {
		return strings.Contains(strings.Join(readLog(agyLog), "\n"), "direct agy ping")
	})

	// 2. Runtime toggle on: harness.agy.msg-queue = on -> send queues immediately without restarting watcher!
	if code, _, stderr := r.ops(r.sender, "config", "set", "harness.agy.msg-queue", "on"); code != 0 {
		t.Fatalf("set msg-queue on: %d %s", code, stderr)
	}
	if code, out, stderr := r.ops(r.sender, "send", "tmux:"+agyPane, "queued agy ping"); code != 0 || !strings.Contains(out, "queued for") {
		t.Fatalf("send after msg-queue=on: code=%d out=%q err=%s", code, out, stderr)
	}

	// 3. Launch interactive `harness-ops config edit agy` inside a private tmux pane and toggle msg-queue back off!
	stateDir := filepath.Join(r.tmp, "state")
	editCmd := fmt.Sprintf("TERMCTL_CONFIG=%s TERMCTL_STATE_DIR=%s %s config edit agy", cfgPath, stateDir, filepath.Join(binDir, "harness-ops"))
	editPane := r.tmux("new-window", "-d", "-P", "-F", "#{pane_id}", "-n", "cfgedit", "--", "sh", "-c", editCmd)
	waitFor(t, "config edit TUI rendered", func() bool {
		scr := r.tmux("capture-pane", "-p", "-t", editPane)
		return strings.Contains(scr, "msg-queue") && strings.Contains(scr, "deliver-when-busy") && strings.Contains(scr, "harness.agy")
	})
	// Space toggles msg-queue from on -> off, then q exits.
	r.tmux("send-keys", "-t", editPane, "Space")
	waitFor(t, "config updated by TUI", func() bool {
		data, _ := os.ReadFile(cfgPath)
		return strings.Contains(string(data), "harness.agy.msg-queue = off")
	})
	r.tmux("send-keys", "-t", editPane, "q")
	if code, out, stderr := r.ops(r.sender, "config", "get", "harness.agy.msg-queue"); code != 0 || out != "off\n" {
		t.Fatalf("after TUI toggle: code=%d out=%q err=%s", code, out, stderr)
	}

	// 4. Plain send goes straight through again!
	if code, out, stderr := r.ops(r.sender, "send", "tmux:"+agyPane, "direct again ping"); code != 0 || !strings.Contains(out, "sent to") {
		t.Fatalf("send after TUI toggle off: code=%d out=%q err=%s", code, out, stderr)
	}

	// 5. deliver-when-busy: by default agy receives task done even while showing "esc to cancel".
	r.tmux("send-keys", "-t", agyPane, "/busy", "Enter")
	waitFor(t, "agy busy footer", func() bool { return strings.Contains(r.tmux("capture-pane", "-p", "-t", agyPane), "esc to cancel") })
	if code, _, stderr := r.ops(p1, "task", "done", id1, "--status", "ok", "--summary", "done while agy busy"); code != 0 {
		t.Fatalf("done 1: %d %s", code, stderr)
	}
	waitFor(t, "w1 result delivered while agy busy", func() bool {
		return strings.Contains(strings.Join(readLog(agyLog), "\n"), "done while agy busy")
	})

	// Runtime toggle off: harness.agy.deliver-when-busy = off holds w2 while agy is busy, then delivers on /idle.
	id2, p2 := startWorker("agy-w2")
	if code, _, stderr := r.ops(r.sender, "config", "set", "harness.agy.deliver-when-busy", "off"); code != 0 {
		t.Fatalf("set deliver-when-busy off: %d %s", code, stderr)
	}
	if code, _, stderr := r.ops(p2, "task", "done", id2, "--status", "ok", "--summary", "held until agy idle"); code != 0 {
		t.Fatalf("done 2: %d %s", code, stderr)
	}
	time.Sleep(1500 * time.Millisecond)
	if strings.Contains(strings.Join(readLog(agyLog), "\n"), "held until agy idle") {
		t.Fatalf("expected w2 result held while agy busy and deliver-when-busy=off, log=%q", readLog(agyLog))
	}
	r.tmux("send-keys", "-t", agyPane, "/idle", "Enter")
	waitFor(t, "agy idle footer", func() bool { return strings.Contains(r.tmux("capture-pane", "-p", "-t", agyPane), "for shortcuts") })
	waitFor(t, "w2 result delivered after agy idle", func() bool {
		return strings.Contains(strings.Join(readLog(agyLog), "\n"), "held until agy idle")
	})
}
