package harness

import (
	"os"
	"path/filepath"
	"regexp"
	"sort"

	"github.com/samhvw8/termctl/internal/term"
)

// ScreenKeep is how many screen images the screen folder keeps: each write removes the oldest past it.
const ScreenKeep = 50

// screenName is a file WriteScreenImage writes; pruning removes nothing else.
var screenName = regexp.MustCompile(`^\d+-screen(-[^/]*)?\.png$`)

// ScreenDir is where read --image writes: TERMCTL_SCREEN_DIR, else <TERMCTL_STATE_DIR>/screens when
// that is set (a test or an experiment keeps its screens in its own throwaway folder), else
// $XDG_CACHE_HOME/termctl/screens, else ~/.cache/termctl/screens. Screens are a cache: never the
// live state folder (council review F5). A folder that is not absolute (no home folder, a relative
// variable) is an error: it would put screens in the current folder.
func ScreenDir() (string, error) {
	dir, from := "", ""
	switch {
	case os.Getenv("TERMCTL_SCREEN_DIR") != "":
		dir, from = os.Getenv("TERMCTL_SCREEN_DIR"), "TERMCTL_SCREEN_DIR"
	case os.Getenv("TERMCTL_STATE_DIR") != "":
		dir, from = filepath.Join(os.Getenv("TERMCTL_STATE_DIR"), "screens"), "TERMCTL_STATE_DIR"
	case os.Getenv("XDG_CACHE_HOME") != "":
		dir, from = filepath.Join(os.Getenv("XDG_CACHE_HOME"), "termctl", "screens"), "XDG_CACHE_HOME"
	default:
		home, err := os.UserHomeDir()
		if err != nil {
			return "", term.BackendErr("screen folder: no home folder (%v); set TERMCTL_SCREEN_DIR", err)
		}
		dir, from = filepath.Join(home, ".cache", "termctl", "screens"), "HOME"
	}
	if !filepath.IsAbs(dir) {
		return "", term.BackendErr("screen folder: %s gives %q, which is not absolute; set TERMCTL_SCREEN_DIR", from, dir)
	}
	return dir, nil
}

// WriteScreenImage saves a rendered screen (read --image) as <unix>-screen-<pane>.png in ScreenDir,
// mode 0600 in a 0700 folder (a screen can show secrets), and keeps only the newest ScreenKeep there.
func (o *Ops) WriteScreenImage(p *term.Pane, png []byte) (string, error) {
	dir, err := ScreenDir()
	if err != nil {
		return "", err
	}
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
