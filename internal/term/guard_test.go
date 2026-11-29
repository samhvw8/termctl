package term

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// childOf is the pid of a process whose parent is ppid and whose name is name, waiting for it to appear.
func childOf(t *testing.T, ppid int, name string) int {
	t.Helper()
	for i := 0; i < 50; i++ {
		out, _ := exec.Command("ps", "-axo", "pid=,ppid=,comm=").Output()
		for _, c := range parseKids(string(out))[ppid] {
			if c.name == name {
				return c.pid
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("no %s below pid %d", name, ppid)
	return 0
}

// goneWithin waits until pid no longer exists.
func goneWithin(t *testing.T, pid int, d time.Duration, what string) {
	t.Helper()
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		if err := syscall.Kill(pid, 0); errors.Is(err, syscall.ESRCH) {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	syscall.Kill(pid, syscall.SIGKILL)
	t.Fatalf("%s: pid %d still runs after %v", what, pid, d)
}

// A program run by guardedCommand dies when the process that started it is killed with SIGKILL
// (council review O2: a killed watcher left its "rex events" running).
func TestGuardedProgramDiesWithItsParent(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	parent := exec.Command(self, "-test.run=^TestHelperGuardParent$")
	parent.Env = append(os.Environ(), "TERMCTL_HELPER_GUARD=1")
	out, err := parent.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := parent.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { parent.Process.Kill(); parent.Wait() })
	line, err := bufio.NewReader(out).ReadString('\n')
	if err != nil {
		t.Fatalf("helper: %v", err)
	}
	sh, err := strconv.Atoi(strings.TrimSpace(strings.TrimPrefix(line, "guard ")))
	if err != nil {
		t.Fatalf("helper said %q", line)
	}
	prog := childOf(t, sh, "sleep")
	parent.Process.Signal(syscall.SIGKILL)
	parent.Wait()
	goneWithin(t, prog, 5*time.Second, "the program after its parent was killed")
	goneWithin(t, sh, 5*time.Second, "the guard shell after its parent was killed")
}

// Ending the context kills the program and ends the command at once; a program that ends on its own
// gives its exit status.
func TestGuardedCommandEndsWithItsContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	g, err := guardedCommand(ctx, "/bin/sleep", "30")
	if err != nil {
		t.Fatal(err)
	}
	cmd := g.cmd
	cmd.WaitDelay = time.Second
	if _, err := g.start(); err != nil {
		t.Fatal(err)
	}
	prog := childOf(t, cmd.Process.Pid, "sleep")
	start := time.Now()
	cancel()
	cmd.Wait()
	if d := time.Since(start); d > 3*time.Second {
		t.Fatalf("Wait took %v", d)
	}
	goneWithin(t, prog, 5*time.Second, "the program after its context ended")

	g, err = guardedCommand(context.Background(), "/bin/sh", "-c", "echo hi; exit 4")
	if err != nil {
		t.Fatal(err)
	}
	out, err := g.start()
	if err != nil {
		t.Fatal(err)
	}
	got, _ := io.ReadAll(out)
	err = g.cmd.Wait()
	var ee *exec.ExitError
	if string(got) != "hi\n" || !errors.As(err, &ee) || ee.ExitCode() != 4 {
		t.Fatalf("output %q, err %v", got, err)
	}
}

// TestHelperGuardParent is not a test: TestGuardedProgramDiesWithItsParent runs this binary in it as
// the parent it kills.
func TestHelperGuardParent(t *testing.T) {
	if os.Getenv("TERMCTL_HELPER_GUARD") != "1" {
		t.Skip("helper process only")
	}
	g, err := guardedCommand(context.Background(), "/bin/sleep", "30")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := g.start(); err != nil {
		t.Fatal(err)
	}
	fmt.Printf("guard %d\n", g.cmd.Process.Pid)
	time.Sleep(30 * time.Second)
}

// A start that fails closes the guard's stdin pipe (round 2 of the review). A failed Start: os/exec
// closes the pipes itself, and start closes them again. A failed StdoutPipe: os/exec closes nothing,
// and the stdin pipe stayed open before start closed it.
func TestGuardedStartFailureClosesItsPipes(t *testing.T) {
	g, err := guardedCommand(context.Background(), "/bin/sleep", "1")
	if err != nil {
		t.Fatal(err)
	}
	g.cmd.Stdout = io.Discard // StdoutPipe fails: "Stdout already set"
	if _, err := g.start(); err == nil {
		t.Fatal("start did not fail")
	}
	if _, err := g.stdin.Write([]byte("x")); !errors.Is(err, os.ErrClosed) {
		t.Fatalf("a failed StdoutPipe left the stdin pipe open: write gave %v", err)
	}

	g, err = guardedCommand(context.Background(), "/bin/sleep", "1")
	if err != nil {
		t.Fatal(err)
	}
	g.cmd.Path = "/nonexistent/sh" // Start fails
	if _, err := g.start(); err == nil {
		t.Fatal("start did not fail")
	}
	if _, err := g.stdin.Write([]byte("x")); !errors.Is(err, os.ErrClosed) {
		t.Fatalf("a failed Start left the stdin pipe open: write gave %v", err)
	}
}
