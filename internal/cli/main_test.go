package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestMain keeps the user's own termctl config out of the tests: a spawn-backend there would move
// every spawn in these tests to another backend.
func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "termctl-cli-config")
	if err != nil {
		panic(err)
	}
	os.Setenv("TERMCTL_CONFIG", filepath.Join(dir, "config"))
	os.Setenv("TERMCTL_HARNESS_DIR", filepath.Join(dir, "harnesses"))
	os.Unsetenv("TERMCTL_SPAWN_BACKEND")
	for _, kv := range os.Environ() {
		if k, _, ok := strings.Cut(kv, "="); ok && strings.HasPrefix(k, "TERMCTL_HARNESS_") {
			os.Unsetenv(k)
		}
	}
	os.Setenv("TERMCTL_BATCH_WINDOW", "0s")
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}
