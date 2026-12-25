package cli

import (
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/samhvw8/termctl/internal/harness"
	"github.com/samhvw8/termctl/internal/web"
)

func TestServeVersionMatches(t *testing.T) {
	t.Parallel()
	cases := []struct {
		running string
		cli     string
		want    bool
	}{
		{"v0.27.0", "dev", true},
		{"v0.27.0", "", true},
		{"v0.28.2", "v0.28.2", true},
		{"v0.27.0", "v0.28.2", false},
		{"dev", "v0.28.2", false},
		{"", "v0.28.2", false},
	}
	for _, tc := range cases {
		if got := serveVersionMatches(tc.running, tc.cli); got != tc.want {
			t.Errorf("serveVersionMatches(%q, %q) = %v, want %v", tc.running, tc.cli, got, tc.want)
		}
	}
}

func TestStopServeProcessTerminatesAndCleansServeInfo(t *testing.T) {
	root := filepath.Join(t.TempDir(), "state")
	t.Setenv("TERMCTL_STATE_DIR", root)

	cmd := exec.Command("sleep", "60")
	if err := cmd.Start(); err != nil {
		t.Fatalf("start dummy process: %v", err)
	}
	pid := cmd.Process.Pid
	done := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(done)
	}()
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		<-done
	})

	info := web.ServeInfo{
		PID:     pid,
		Addr:    "127.0.0.1:17509",
		URL:     "http://127.0.0.1:17509",
		Token:   "tok-preserve",
		Version: "v0.27.0",
	}
	if err := web.WriteServeInfo(root, info); err != nil {
		t.Fatal(err)
	}

	wasRunning := stopServeProcess(root, &info)
	<-done
	if !wasRunning {
		t.Fatal("expected stopServeProcess to report wasRunning=true")
	}
	if harness.ProcessAlive(pid) {
		t.Fatalf("expected pid %d to be stopped", pid)
	}
	if _, err := web.ReadServeInfo(root); err == nil {
		t.Fatal("expected serve.json to be removed after stopServeProcess")
	}
}
