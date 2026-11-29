package harness

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/samhvw8/termctl/internal/termtest"
)

// Screen images go to a cache folder, 0600 in a 0700 folder, and only the newest ScreenKeep stay
// (council review F5: they went to the live state folder, 0644, never pruned).
func TestScreenImagesAreAPrivatePrunedCache(t *testing.T) {
	state, screens := t.TempDir(), filepath.Join(t.TempDir(), "screens")
	t.Setenv("TERMCTL_STATE_DIR", state)
	t.Setenv("TERMCTL_SCREEN_DIR", screens)
	if err := os.MkdirAll(screens, 0o700); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-time.Hour)
	for i := 0; i < ScreenKeep+5; i++ {
		p := filepath.Join(screens, fmt.Sprintf("%d-screen-old_%d.png", 1000+i, i))
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		os.Chtimes(p, old.Add(time.Duration(i)*time.Second), old.Add(time.Duration(i)*time.Second))
	}
	other := filepath.Join(screens, "notes.txt") // not a screen: never pruned
	os.WriteFile(other, []byte("keep"), 0o600)
	pane := termtest.MakePane(1, "", "target", "/w/t", "claude")
	ops := NewOps(termtest.New(nil, nil), nil, nil, state)
	path, err := ops.WriteScreenImage(pane, []byte("\x89PNG"))
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Dir(path) != screens {
		t.Fatalf("written to %s, want %s", path, screens)
	}
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("mode: %v %v", info.Mode(), err)
	}
	ents, _ := os.ReadDir(screens)
	if len(ents) != ScreenKeep+1 { // the newest ScreenKeep screens, and notes.txt
		t.Fatalf("%d files left, want %d", len(ents), ScreenKeep+1)
	}
	for i := 0; i < 6; i++ { // the 6 oldest went: 55 old + 1 new - 50
		if _, err := os.Stat(filepath.Join(screens, fmt.Sprintf("%d-screen-old_%d.png", 1000+i, i))); !os.IsNotExist(err) {
			t.Fatalf("old screen %d kept", i)
		}
	}
	if _, err := os.Stat(other); err != nil {
		t.Fatal("pruning removed a file that is not a screen")
	}
	if _, err := os.Stat(filepath.Join(state, "projects")); !os.IsNotExist(err) {
		t.Fatal("a screen went to the state folder")
	}
	// a fresh folder is created 0700
	t.Setenv("TERMCTL_SCREEN_DIR", filepath.Join(t.TempDir(), "a", "b"))
	if p, err := ops.WriteScreenImage(pane, []byte("x")); err != nil {
		t.Fatal(err)
	} else if info, _ := os.Stat(filepath.Dir(p)); info.Mode().Perm() != 0o700 {
		t.Fatalf("folder mode %v", info.Mode())
	}
	// without TERMCTL_SCREEN_DIR, a throwaway state folder keeps its own screens
	t.Setenv("TERMCTL_SCREEN_DIR", "")
	if d := ScreenDir(); d != filepath.Join(state, "screens") {
		t.Fatalf("ScreenDir %s", d)
	}
}
