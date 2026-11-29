package term

import (
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

func TestAgentsBelowFindsAWrappedAgent(t *testing.T) {
	// A copy of this test binary named claude, run in sleep mode (TestHelperSleep): macOS kills a copy of
	// a system binary such as /bin/sleep, while the Go linker signs this one.
	dir := t.TempDir()
	agent := filepath.Join(dir, "claude")
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(self)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(agent, data, 0o755); err != nil {
		t.Fatal(err)
	}
	// the wrapper stays the parent, as ccp run does
	wrapper := exec.Command("/bin/sh", "-c", "'"+agent+"' -test.run='^TestHelperSleep$' & wait")
	wrapper.Env = append(os.Environ(), "TERMCTL_HELPER_SLEEP=1")
	wrapper.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := wrapper.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { syscall.Kill(-wrapper.Process.Pid, syscall.SIGKILL); wrapper.Wait() })
	var got map[int]string
	for i := 0; i < 50; i++ { // the child may take a moment to appear
		if got = agentsBelow([]int{wrapper.Process.Pid}); got[wrapper.Process.Pid] != "" {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if got[wrapper.Process.Pid] != "claude" {
		t.Fatalf("got %v", got)
	}
	lone := exec.Command("/bin/sleep", "5") // no agent below it
	if err := lone.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { lone.Process.Kill(); lone.Wait() })
	if none := agentsBelow([]int{lone.Process.Pid}); none[lone.Process.Pid] != "" {
		t.Fatalf("a lone sleep has no agent below it: %v", none)
	}
}

// TestHelperSleep is not a test: TestAgentsBelowFindsAWrappedAgent runs a copy of this binary in it.
func TestHelperSleep(t *testing.T) {
	if os.Getenv("TERMCTL_HELPER_SLEEP") != "1" {
		t.Skip("helper process only")
	}
	time.Sleep(30 * time.Second)
}
