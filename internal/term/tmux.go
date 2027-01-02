package term

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

const (
	tmuxSep      = "|@@|"
	tmuxLabelOpt = "@termctl_label"
)

var tmuxFields = []string{"pane_id", "pane_tty", "pane_title", tmuxLabelOpt, "pane_current_path", "pane_current_command", "window_id", "pane_width", "pane_height", "socket_path"}

var tmuxKeys = map[string]string{
	"enter": "Enter", "escape": "Escape", "tab": "Tab", "shift-tab": "BTab", "backspace": "BSpace",
	"delete": "DC", "space": "Space", "up": "Up", "down": "Down", "left": "Left", "right": "Right",
	"home": "Home", "end": "End", "pageup": "PPage", "pagedown": "NPage",
}

// tmuxKeyName is the tmux send-keys name of a key: C-x, M-x and F1..F12 beside the table. tmux encodes
// it for the pane's terminal (Home is ESC [1~ under TERM=screen or tmux).
func tmuxKeyName(key string) (string, error) {
	k, err := NormalizeKey(key)
	if err != nil {
		return "", err
	}
	if name, ok := tmuxKeys[k]; ok {
		return name, nil
	}
	switch {
	case ctrlKey.MatchString(k):
		return "C-" + k[len("ctrl-"):], nil
	case altKey.MatchString(k):
		return "M-" + k[len("alt-"):], nil
	case fnKey.MatchString(k):
		return "F" + k[1:], nil
	}
	return "", cannotSendKey("tmux", k)
}

// TmuxBackend drives tmux through its CLI. SocketPath, when set, wins over Socket.
type TmuxBackend struct {
	Socket, SocketPath string
	SelfOverride       *Pane // tests: a pane to split without running inside tmux
}

var _ StopDetector = (*TmuxBackend)(nil)

func (b *TmuxBackend) Name() string { return "tmux" }

func (b *TmuxBackend) argv(args ...string) []string {
	if b.SocketPath != "" {
		return append([]string{"-S", b.SocketPath}, args...)
	}
	if b.Socket != "" {
		return append([]string{"-L", b.Socket}, args...)
	}
	return args
}

func (b *TmuxBackend) run(args ...string) (string, error) {
	cmd, finish := cliCommand("tmux", b.argv(args...)...)
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err = finish(err); err != nil {
		if errors.Is(err, exec.ErrNotFound) {
			return "", BackendErr("tmux is not installed")
		}
		if errors.Is(err, errNoAnswer) {
			return "", BackendErr("tmux %s: %v", args[0], err)
		}
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = "failed"
		}
		return "", BackendErr("tmux %s: %s", args[0], msg)
	}
	return string(out), nil
}

func (b *TmuxBackend) Available() bool {
	if _, err := exec.LookPath("tmux"); err != nil {
		return false
	}
	_, err := b.run("list-sessions")
	return err == nil
}

func (b *TmuxBackend) resolvedSocketPath() string {
	if b.SocketPath != "" {
		return b.SocketPath
	}
	if b.Socket == "" {
		if envTmux := os.Getenv("TMUX"); envTmux != "" {
			if sock := strings.SplitN(envTmux, ",", 2)[0]; sock != "" {
				dir := filepath.Dir(sock)
				if resolved, err := filepath.EvalSymlinks(dir); err == nil {
					return filepath.Join(resolved, filepath.Base(sock))
				}
				return sock
			}
		}
	}
	tmp := os.Getenv("TMUX_TMPDIR")
	if tmp == "" {
		tmp = "/tmp"
	}
	if resolved, err := filepath.EvalSymlinks(tmp); err == nil {
		tmp = resolved
	}
	name := b.Socket
	if name == "" {
		name = "default"
	}
	return filepath.Join(tmp, fmt.Sprintf("tmux-%d", os.Getuid()), name)
}

func (b *TmuxBackend) ConfirmedStopped() (bool, map[string]string) {
	if _, err := exec.LookPath("tmux"); err != nil {
		return false, nil
	}
	_, err := b.run("list-sessions")
	if err == nil {
		return false, nil
	}
	msg := err.Error()
	if strings.Contains(msg, "no server running") || strings.Contains(msg, "No such file or directory") {
		if sock := b.resolvedSocketPath(); sock != "" {
			return true, map[string]string{"socket_path": sock}
		}
	}
	return false, nil
}

func (b *TmuxBackend) ServerRef() map[string]string {
	out, err := b.run("display-message", "-p", "#{socket_path}"+tmuxSep+"#{pid}")
	if err != nil {
		return map[string]string{}
	}
	parts := strings.Split(strings.TrimSpace(out), tmuxSep)
	if len(parts) != 2 {
		return map[string]string{}
	}
	return map[string]string{"socket_path": parts[0], "pid": parts[1]}
}

func (b *TmuxBackend) ListPanes() ([]*Pane, error) {
	parts := make([]string, len(tmuxFields))
	for i, f := range tmuxFields {
		parts[i] = "#{" + f + "}"
	}
	out, err := b.run("list-panes", "-a", "-F", strings.Join(parts, tmuxSep))
	if err != nil {
		if strings.Contains(err.Error(), "no server running") || strings.Contains(err.Error(), "error connecting") {
			return nil, nil // a server that is not running has no panes
		}
		return nil, err
	}
	var rows [][]string
	var ttys []string
	for _, line := range strings.Split(strings.TrimRight(out, "\n"), "\n") {
		if line == "" {
			continue
		}
		f := strings.Split(line, tmuxSep)
		if len(f) != len(tmuxFields) {
			return nil, BackendErr("tmux list-panes: cannot parse line: %q", line)
		}
		rows = append(rows, f)
		ttys = append(ttys, strings.TrimPrefix(f[1], "/dev/"))
	}
	procs, err := processesByTTYFor(ttys)
	if err != nil {
		return nil, err
	}
	envPane, envTmux := os.Getenv("TMUX_PANE"), os.Getenv("TMUX")
	envSock := strings.Split(envTmux, ",")[0]
	var panes []*Pane
	for _, f := range rows {
		tty := strings.TrimPrefix(f[1], "/dev/")
		name := mainProcess(procs[tty]).name
		if name == "" {
			name = f[5]
		}
		w, _ := strconv.Atoi(f[7])
		h, _ := strconv.Atoi(f[8])
		isSelf := envPane != "" && envSock != "" && f[9] == envSock && f[0] == envPane
		panes = append(panes, &Pane{
			ID: "tmux:" + f[0], Backend: "tmux", Native: f[0], TTY: tty, Title: CleanTitle(f[2]),
			Label: f[3], Process: name, Folder: Tilde(f[4]), IsSelf: isSelf, Tab: f[6], Width: w, Height: h,
		})
	}
	return panes, nil
}

func (b *TmuxBackend) SelfPane() (*Pane, error) {
	if b.SelfOverride != nil {
		return b.SelfOverride, nil
	}
	panes, err := b.ListPanes()
	if err != nil {
		return nil, err
	}
	for _, p := range panes {
		if p.IsSelf {
			return p, nil
		}
	}
	return nil, nil
}

var tmuxSessionName = regexp.MustCompile(`[^A-Za-z0-9_-]`)

func (b *TmuxBackend) Spawn(where, cmd, cwd, title string) (*Pane, error) {
	if err := CheckWhere(where); err != nil {
		return nil, err
	}
	where, anchor := PlaceFor(b, where, nil)
	return b.SpawnAt(anchor, where, cmd, cwd, title)
}

// SpawnAt splits anchor, or opens a window right after anchor's window. A nil anchor means the caller's pane.
func (b *TmuxBackend) SpawnAt(at *Pane, where, cmd, cwd, title string) (*Pane, error) {
	if err := CheckWhere(where); err != nil {
		return nil, err
	}
	if where == "auto" {
		where, at = PlaceFor(b, where, nil)
	}
	if at == nil && where != "window" {
		me, err := b.SelfPane()
		if err != nil {
			return nil, err
		}
		at = me
	}
	opts := []string{"-P", "-F", "#{pane_id}"}
	if cwd != "" {
		opts = append(opts, "-c", cwd)
	}
	var argv []string
	switch where {
	case "tab":
		argv = append([]string{"new-window", "-d"}, opts...)
		if at != nil && at.Tab != "" {
			argv = append(argv, "-a", "-t", at.Tab) // right after the anchor's window
		}
		if title != "" {
			argv = append(argv, "-n", title)
		}
	case "split":
		if at == nil {
			return nil, UsageErr("split needs a pane to split: run inside tmux on this server")
		}
		dir := "-v" // below
		if SideBySide(at.Width, at.Height) {
			dir = "-h"
		}
		argv = append([]string{"split-window", "-d", dir, "-t", at.Native}, opts...)
	default:
		base := title
		if base == "" {
			base = "termctl"
		}
		name := fmt.Sprintf("%s-%d", tmuxSessionName.ReplaceAllString(base, "-"), os.Getpid())
		argv = append([]string{"new-session", "-d", "-s", name}, opts...)
	}
	if cmd != "" {
		argv = append(argv, "--", cmd)
	}
	out, err := b.run(argv...)
	if err != nil {
		return nil, err
	}
	native := strings.TrimSpace(out)
	if where == "split" {
		b.tile(native)
	}
	if title != "" {
		if err := b.SetTitle(&Pane{Native: native}, title); err != nil {
			return nil, err
		}
	}
	panes, err := b.ListPanes()
	if err != nil {
		return nil, err
	}
	for _, p := range panes {
		if p.Native == native {
			return p, nil
		}
	}
	return &Pane{ID: "tmux:" + native, Backend: "tmux", Native: native, Title: title}, nil
}

func (b *TmuxBackend) SendText(p *Pane, text string) error {
	if err := CheckText(text); err != nil {
		return err
	}
	// tmux reads a trailing ';' of any argument as a command separator.
	if strings.HasSuffix(text, ";") {
		text = text[:len(text)-1] + `\;`
	}
	_, err := b.run("send-keys", "-l", "-t", p.Native, "--", text)
	return err
}

func (b *TmuxBackend) CheckKey(key string) error {
	_, err := tmuxKeyName(key)
	return err
}

func (b *TmuxBackend) SendKey(p *Pane, key string) error {
	name, err := tmuxKeyName(key)
	if err != nil {
		return err
	}
	_, err = b.run("send-keys", "-t", p.Native, name)
	return err
}

func (b *TmuxBackend) Capture(p *Pane, lines int) ([]string, error) {
	out, err := b.run("capture-pane", "-p", "-t", p.Native, "-S", fmt.Sprintf("-%d", lines))
	if err != nil {
		return nil, err
	}
	return TrimScreen(strings.Split(out, "\n"), lines), nil
}

// CaptureStyled captures the pane with ANSI SGR escapes (-e) and parses them into styled cells.
func (b *TmuxBackend) CaptureStyled(p *Pane, lines int) ([]StyledLine, error) {
	out, err := b.run("capture-pane", "-p", "-e", "-t", p.Native, "-S", fmt.Sprintf("-%d", lines))
	if err != nil {
		return nil, err
	}
	return TrimStyledScreen(ParseANSI(out), lines), nil
}

// HistoryIsSafe: capture-pane -S reads the pane's history buffer; the program sees nothing.
func (b *TmuxBackend) HistoryIsSafe(*Pane) bool { return true }

func (b *TmuxBackend) Close(p *Pane) error {
	_, err := b.run("kill-pane", "-t", p.Native)
	return err
}

func (b *TmuxBackend) SetLabel(p *Pane, label string) error {
	_, err := b.run("set-option", "-p", "-t", p.Native, tmuxLabelOpt, label)
	return err
}

// SetTitle sets the pane's tmux title (shown when pane-border-status is enabled).
func (b *TmuxBackend) SetTitle(p *Pane, title string) error {
	_, err := b.run("select-pane", "-t", p.Native, "-T", title)
	return err
}

func (b *TmuxBackend) NativeStatus(*Pane) string { return "" }

// tile evens out the window holding target as a grid. Cosmetic: the panes exist, so a failure warns.
func (b *TmuxBackend) tile(target string) {
	if _, err := b.run("select-layout", "-t", target, "tiled"); err != nil {
		fmt.Fprintf(os.Stderr, "warning: even out the window: %v\n", err)
	}
}

// MovePane joins p to anchor's window, beside or below anchor, then tiles that window as a spawn
// does. join-pane moves the pane itself: its %id, process and history stay. A window left empty
// closes; its pane lives on in the new one.
func (b *TmuxBackend) MovePane(p, anchor *Pane) error {
	dir := "-v" // below
	if SideBySide(anchor.Width, anchor.Height) {
		dir = "-h"
	}
	if _, err := b.run("join-pane", "-d", dir, "-s", p.Native, "-t", anchor.Native); err != nil {
		return err
	}
	b.tile(anchor.Native)
	return nil
}

// BreakPane moves p into a new window right after the one it leaves (break-pane -a).
func (b *TmuxBackend) BreakPane(p *Pane) error {
	argv := []string{"break-pane", "-d", "-s", p.Native}
	if p.Tab != "" {
		argv = append(argv, "-a", "-t", p.Tab)
	}
	_, err := b.run(argv...)
	return err
}

// SwapPanes trades the places of two panes; -d keeps each window's active pane.
func (b *TmuxBackend) SwapPanes(x, y *Pane) error {
	_, err := b.run("swap-pane", "-d", "-s", x.Native, "-t", y.Native)
	return err
}

var tmuxLayouts = map[string]string{
	"even": "tiled", "tiled": "tiled", "rows": "even-vertical", "columns": "even-horizontal",
	"main-left": "main-vertical", "main-top": "main-horizontal",
	"focus-left": "main-vertical", "focus-wrap": "main-horizontal",
}

// Arrange applies one of tmux's own layouts to a window (or resizes the target pane in place for
// lens). tmux has no layout that keeps the split tree and evens the sizes, so even tiles, as a
// spawn does. A main-*/focus-* layout puts main first and sets main-pane-width or -height.
func (b *TmuxBackend) Arrange(tab, layout string, main *Pane) error {
	if err := CheckLayout(layout); err != nil {
		return err
	}
	out, err := b.run("list-panes", "-t", tab, "-F", "#{pane_id}")
	if err != nil {
		return err
	}
	panes := strings.Fields(out)
	if len(panes) == 0 {
		return TargetErr("tmux has no panes in %s", tab)
	}
	if layout == "lens" {
		target := panes[0]
		if main != nil {
			target = main.Native
		}
		if _, err := b.run("resize-pane", "-t", target, "-x", "58%", "-y", "64%"); err != nil {
			return err
		}
		if _, err := b.run("set-option", "-w", "-t", tab, "@termctl_layout", layout); err != nil {
			return err
		}
		_, err := b.run("set-option", "-w", "-t", tab, "@termctl_expanded_pane", target)
		return err
	}
	name, ok := tmuxLayouts[layout]
	if !ok {
		return CheckLayout(layout)
	}
	switch layout {
	case "main-left":
		pct := "45%"
		if len(panes) == 2 {
			pct = "50%"
		}
		if _, err := b.run("set-option", "-w", "-t", tab, "main-pane-width", pct); err != nil {
			return err
		}
	case "main-top":
		if _, err := b.run("set-option", "-w", "-t", tab, "main-pane-height", "50%"); err != nil {
			return err
		}
	case "focus-left":
		if _, err := b.run("set-option", "-w", "-t", tab, "main-pane-width", "62%"); err != nil {
			return err
		}
	case "focus-wrap":
		if _, err := b.run("set-option", "-w", "-t", tab, "main-pane-height", "70%"); err != nil {
			return err
		}
	}
	first := panes[0]
	if main != nil && first != main.Native {
		if _, err := b.run("swap-pane", "-d", "-s", main.Native, "-t", first); err != nil {
			return err
		}
		first = main.Native
	}
	if _, err := b.run("select-layout", "-t", tab, name); err != nil {
		return err
	}
	// tmux keeps no name for a layout once panes are resized, so remember the one applied.
	if _, err := b.run("set-option", "-w", "-t", tab, "@termctl_layout", layout); err != nil {
		return err
	}
	if layout == "focus-left" || layout == "focus-wrap" {
		_, err := b.run("set-option", "-w", "-t", tab, "@termctl_expanded_pane", first)
		return err
	}
	_, _ = b.run("set-option", "-w", "-u", "-t", tab, "@termctl_expanded_pane")
	return nil
}

// ArrangeOrdered reorders the window's panes to match order, then lays out the window.
func (b *TmuxBackend) ArrangeOrdered(tab, layout string, order []*Pane) error {
	if err := CheckLayout(layout); err != nil {
		return err
	}
	var main *Pane
	if len(order) > 0 {
		main = order[0]
	}
	if layout != "lens" && len(order) > 1 {
		for i, want := range order {
			out, err := b.run("list-panes", "-t", tab, "-F", "#{pane_id}")
			if err != nil {
				return err
			}
			cur := strings.Fields(out)
			if i >= len(cur) {
				break
			}
			if cur[i] != want.Native {
				if _, err := b.run("swap-pane", "-d", "-s", want.Native, "-t", cur[i]); err != nil {
					return err
				}
			}
		}
	}
	return b.Arrange(tab, layout, main)
}

// CurrentLayout is the layout arrange last applied to the window, or "".
func (b *TmuxBackend) CurrentLayout(tab string) (string, error) {
	out, err := b.run("show-options", "-w", "-q", "-v", "-t", tab, "@termctl_layout")
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(out), nil
}

// ExpandState reads @termctl_layout and @termctl_expanded_pane when the window is expanded.
func (b *TmuxBackend) ExpandState(tab string) (string, string, error) {
	mode, err := b.CurrentLayout(tab)
	if err != nil {
		return "", "", err
	}
	switch mode {
	case "lens", "focus-left", "focus-wrap":
		out, err := b.run("show-options", "-w", "-q", "-v", "-t", tab, "@termctl_expanded_pane")
		if err != nil {
			return "", "", err
		}
		return mode, strings.TrimSpace(out), nil
	}
	return "", "", nil
}

// FocusedPane is the current pane of the current client, as tmux picks it for a command with no
// target: the client that ran a key binding, else the most recently used one.
func (b *TmuxBackend) FocusedPane() (string, error) {
	out, err := b.run("display-message", "-p", "#{pane_id}")
	if err != nil {
		return "", err
	}
	id := strings.TrimSpace(out)
	if id == "" {
		return "", BackendErr("tmux reported no current pane")
	}
	return id, nil
}

// FocusPane selects p's window and makes p its active pane.
func (b *TmuxBackend) FocusPane(p *Pane) error {
	if _, err := b.run("select-window", "-t", p.Native); err != nil {
		return err
	}
	_, err := b.run("select-pane", "-t", p.Native)
	return err
}
