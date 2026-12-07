package harness

import (
	"os"
	"testing"
)

// Skip APFS fsync overhead in unit tests; durability tests explicitly call f.Sync() via stubSync.
func TestMain(m *testing.M) {
	syncFile = func(*os.File) error { return nil }
	os.Exit(m.Run())
}
