package harness

import (
	"os"
	"path/filepath"
	"testing"
)

// Skip APFS fsync overhead in unit tests; durability tests explicitly call f.Sync() via stubSync.
// Isolate unit tests from the user's live ~/.config/termctl/config when TERMCTL_CONFIG is unset.
func TestMain(m *testing.M) {
	syncFile = func(*os.File) error { return nil }
	var cleanup string
	if os.Getenv("TERMCTL_CONFIG") == "" {
		if dir, err := os.MkdirTemp("", "termctl-harness-test-*"); err == nil {
			cleanup = dir
			_ = os.Setenv("TERMCTL_CONFIG", filepath.Join(dir, "config"))
		}
	}
	code := m.Run()
	if cleanup != "" {
		_ = os.RemoveAll(cleanup)
	}
	os.Exit(code)
}
