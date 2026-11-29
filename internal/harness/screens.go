package harness

import (
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"testing"

	"github.com/samhvw8/termctl/internal/term"
)

// ScreenKeep is how many screen images the screen folder keeps: each write removes the oldest past it.
const ScreenKeep = 50

// screenName is a file WriteScreenImage writes; pruning removes nothing else.
var screenName = regexp.MustCompile(`^\d+-screen(-[^/]*)?\.png$`)

// ScreenDir is where read --image writes: TERMCTL_SCREEN_DIR, else <TERMCTL_STATE_DIR>/screens when
// that is set (a test or an experiment keeps its screens in its own throwaway folder), else
// $XDG_CACHE_HOME/termctl/screens, else ~/.cache/termctl/screens. Screens are a cache: never the
// live state folder (council review F5). A test binary never gets the user's cache.
func ScreenDir() string {
	if d := os.Getenv("TERMCTL_SCREEN_DIR"); d != "" {
		return d
	}
	if d := os.Getenv("TERMCTL_STATE_DIR"); d != "" {
		return filepath.Join(d, "screens")
	}
	if testing.Testing() {
		panic("tests must set TERMCTL_SCREEN_DIR or TERMCTL_STATE_DIR: the default screen folder is the user's cache")
	}
	if d := os.Getenv("XDG_CACHE_HOME"); d != "" {
		return filepath.Join(d, "termctl", "screens")
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".cache", "termctl", "screens")
}

// WriteScreenImage saves a rendered screen (read --image) as <unix>-screen-<pane>.png in ScreenDir,
// mode 0600 in a 0700 folder (a screen can show secrets), and keeps only the newest ScreenKeep there.
func (o *Ops) WriteScreenImage(p *term.Pane, png []byte) (string, error) {
	dir := ScreenDir()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", term.BackendErr("screen folder: %v", err)
	}
	path, err := o.Journal.writeNew(dir, o.Journal.now(), "screen", term.Cut(p.Address(), 8), ".png", png, 0o600)
	if err != nil {
		return "", err
	}
	pruneScreens(dir, ScreenKeep)
	return path, nil
}

// pruneScreens removes the oldest screen images in dir past keep, by modification time, then name.
// A file it cannot remove is left for the next write: pruning never fails a read.
func pruneScreens(dir string, keep int) {
	ents, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	type shot struct {
		name string
		mod  int64
	}
	var shots []shot
	for _, e := range ents {
		if !e.Type().IsRegular() || !screenName.MatchString(e.Name()) {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		shots = append(shots, shot{e.Name(), info.ModTime().UnixNano()})
	}
	if len(shots) <= keep {
		return
	}
	sort.Slice(shots, func(i, j int) bool {
		if shots[i].mod != shots[j].mod {
			return shots[i].mod < shots[j].mod
		}
		return shots[i].name < shots[j].name
	})
	for _, s := range shots[:len(shots)-keep] {
		os.Remove(filepath.Join(dir, s.name))
	}
}
