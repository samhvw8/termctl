package term

import (
	"bufio"
	"context"
	"errors"
	"fmt"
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
	cmd, err := guardedCommand(ctx, "/bin/sleep", "30")
	if err != nil {
		t.Fatal(err)
	}
	cmd.WaitDelay = time.Second
	if err := cmd.Start(); err != nil {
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

	cmd, err = guardedCommand(context.Background(), "/bin/sh", "-c", "echo hi; exit 4")
	if err != nil {
		t.Fatal(err)
	}
	got, err := cmd.Output()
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
	cmd, err := guardedCommand(context.Background(), "/bin/sleep", "30")
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	fmt.Printf("guard %d\n", cmd.Process.Pid)
	time.Sleep(30 * time.Second)
}
