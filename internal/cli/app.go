package cli

import (
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"

	"github.com/samhvw8/termctl/internal/harness"
	"github.com/samhvw8/termctl/internal/term"
)

// Options select the terminal backend.
type Options struct{ Backend, Socket string }

// App is the command line with its seams for tests.
type App struct {
	Out, Err    io.Writer
	Clock       harness.Clock
	OpenBackend func(o *Options, target string) (term.Backend, error)
	OpenSender  func(o *Options, b term.Backend) (*term.Pane, error)
	// Factory reopens the backend of a recorded pane; nil uses the real backends (tests set it).
	Factory func(paneID string, ref map[string]string) (term.Backend, error)
	// StartWatcher starts a detached dialog watcher writing to log; nil starts none (tests).
	StartWatcher   func(o *Options, log string) error
	lastHookFormat string
	lastHookDetail string
}

// NewApp wires the real terminal.
func NewApp() *App {
	return &App{Out: os.Stdout, Err: os.Stderr, OpenBackend: defaultBackend, OpenSender: defaultSender, StartWatcher: startWatcher}
}

var itermUUID = regexp.MustCompile(`^[0-9A-Fa-f]{8}-[0-9A-Fa-f]{4}-[0-9A-Fa-f]{4}-[0-9A-Fa-f]{4}-[0-9A-Fa-f]{12}$`)

// itermShort is the iTerm2 ID a message tag shows: the first 8 hex digits of the session UUID.
var itermShort = regexp.MustCompile(`^[0-9A-Fa-f]{8}$`)

func backendName(o *Options, target string) (string, error) {
	if o.Backend != "" {
		return o.Backend, nil
	}
	if name, _, ok := strings.Cut(target, ":"); ok && term.IsBackend(name) {
		return name, nil
	}
	if itermUUID.MatchString(target) { // iTerm2 session IDs stand alone: a reply from another terminal still routes
		return "iterm2", nil
	}
	name := term.DetectEnv()
	if name == "" {
		return "", term.UsageErr("no terminal backend detected; pass --backend")
	}
	return name, nil
}

func defaultBackend(o *Options, target string) (term.Backend, error) {
	return pickBackend(o, target, func(name string) (term.Backend, error) { return term.Make(name, o.Socket, "") })
}

// pickBackend opens the backend a command works on. A bare target (no "name:" prefix, no iTerm2 UUID, no
// --backend) is looked up on the terminal you run in, and also on the spawn backend when that is set and
// differs: the workers a lead opened there by label must stay reachable by that label. Both lists go
// through one Resolve, so a target that matches on both is refused like any target that is not unique.
func pickBackend(o *Options, target string, open func(string) (term.Backend, error)) (term.Backend, error) {
	b, err := pickBare(o, target, open)
	if err != nil || o.Backend != "" || b.Name() == "iterm2" || !itermShort.MatchString(strings.TrimSpace(target)) {
		return b, err
	}
	// A message tag names an iTerm2 sender by 8 hex digits. A reply from another terminal must still
	// reach it: when that ID matches no pane here, look it up on iTerm2.
	if panes, lerr := b.ListPanes(); lerr == nil {
		if _, rerr := term.Resolve(panes, target); rerr == nil || !strings.HasPrefix(rerr.Error(), "no pane matches") {
			return b, nil
		}
	}
	it, ierr := open("iterm2")
	if ierr != nil || !it.Available() {
		return b, nil
	}
	if panes, lerr := it.ListPanes(); lerr == nil {
		if _, rerr := term.Resolve(panes, target); rerr == nil {
			return it, nil
		}
	}
	return b, nil
}

func pickBare(o *Options, target string, open func(string) (term.Backend, error)) (term.Backend, error) {
	name, err := backendName(o, target)
	if err != nil {
		return nil, err
	}
	home, err := open(name)
	if err != nil || o.Backend != "" || strings.TrimSpace(target) == "" || name != term.DetectEnv() {
		return home, err // flag, prefix or UUID chose it; or no target to look up
	}
	spawn, _, err := configValue("spawn-backend")
	if err != nil {
		return nil, err
	}
	if spawn == "" || spawn == name {
		return home, nil
	}
	other, err := open(spawn)
	if err != nil || !other.Available() {
		return home, nil // a spawn backend that is not running holds no pane to find
	}
	mine, err := home.ListPanes()
	if err != nil {
		return nil, err
	}
	theirs, err := other.ListPanes()
	if err != nil {
		return home, nil
	}
	hit, err := term.Resolve(append(append([]*term.Pane{}, mine...), theirs...), target)
	if err != nil {
		if strings.HasPrefix(err.Error(), "no pane matches") {
			return home, nil // the usual error, from the usual backend
		}
		return nil, err
	}
	for _, p := range theirs {
		if p == hit {
			return other, nil
		}
	}
	return home, nil
}

// defaultSender is the caller's pane: on the selected backend when it is ours, else on the env's backend.
func defaultSender(o *Options, b term.Backend) (*term.Pane, error) {
	name := term.DetectEnv()
	if name == "" {
		return nil, nil
	}
	if name == b.Name() {
		return b.SelfPane()
	}
	socket := ""
	if name == "tmux" {
		socket = o.Socket
	}
	other, err := term.Make(name, socket, "")
	if err != nil {
		return nil, err
	}
	return other.SelfPane()
}

func (a *App) fail(prog string, err error) int {
	var e *term.Error
	if errors.As(err, &e) {
		fmt.Fprintf(a.Err, "%s: %s\n", prog, e.Msg)
		return e.Code
	}
	fmt.Fprintf(a.Err, "%s: %v\n", prog, err)
	return 1
}

func idWidth(panes []*term.Pane) int {
	w := 9
	for _, p := range panes {
		if n := len([]rune(p.Short())) + 1; n > w {
			w = n
		}
	}
	return w
}

// tabOr is the tab column of a pane table: the tab ID, or "-" where the backend reports none.
func tabOr(p *term.Pane) string {
	if p.Tab == "" {
		return "-"
	}
	return term.Cut(p.Tab, 6)
}
