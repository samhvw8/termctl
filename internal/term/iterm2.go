package term

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"

	api "github.com/samhvw8/termctl/internal/iterm2api"
	"google.golang.org/protobuf/proto"
)

const (
	itermApp         = "/Applications/iTerm.app"
	labelVar         = "user.agent"
	apiTimeout       = CallTimeout // a stalled API call must fail, not hang every caller
	itermDialTimeout = 500 * time.Millisecond
	// itermTitleComponentSessionName is the "Title Components" bitmask (KEY_TITLE_COMPONENTS) for
	// showing the session name only: iTermTitleComponentsSessionName = 1 << 0 in iTerm2's
	// sources/Settings/Profiles/ITAddressBookMgr.h (and TitleComponents.SESSION_NAME = 1 << 0 in
	// api/library/python/iterm2/iterm2/profile.py; documented in docs/names-and-titles.md).
	itermTitleComponentSessionName = 1
)

// itermKeys are the bytes a key sends: iTerm2's API writes them to the session as typed input, so they are
// what xterm sends in normal cursor mode (F1-F4 as SS3, the rest as CSI ~).
var itermKeys = map[string]string{
	"enter": "\r", "escape": "\x1b", "tab": "\t", "shift-tab": "\x1b[Z", "backspace": "\x7f", "space": " ",
	"up": "\x1b[A", "down": "\x1b[B", "right": "\x1b[C", "left": "\x1b[D",
	"home": "\x1b[H", "end": "\x1b[F", "pageup": "\x1b[5~", "pagedown": "\x1b[6~", "delete": "\x1b[3~",
	"f1": "\x1bOP", "f2": "\x1bOQ", "f3": "\x1bOR", "f4": "\x1bOS",
	"f5": "\x1b[15~", "f6": "\x1b[17~", "f7": "\x1b[18~", "f8": "\x1b[19~",
	"f9": "\x1b[20~", "f10": "\x1b[21~", "f11": "\x1b[23~", "f12": "\x1b[24~",
}

// iterm2Command starts cmd in a login, interactive shell. A session that ends within seconds makes
// iTerm2 raise a modal dialog, and that dialog stalls the whole API, so a failed command stays open briefly.
func iterm2Command(shell, cmd string) string {
	script := cmd + `; s=$?; [ $s -eq 0 ] || { echo "termctl: command exited with status $s"; sleep 8; }`
	return ShellQuote(shell) + " -lic " + ShellQuote(script)
}

func iterm2KeyBytes(key string) (string, error) {
	k, err := NormalizeKey(key)
	if err != nil {
		return "", err
	}
	if b, ok := itermKeys[k]; ok {
		return b, nil
	}
	switch {
	case ctrlKey.MatchString(k):
		return string(rune(k[len(k)-1] - 'a' + 1)), nil
	case altKey.MatchString(k): // alt sends ESC before the key, as iTerm2's "Option as Esc+"
		return "\x1b" + k[len(k)-1:], nil
	}
	return "", cannotSendKey("iterm2", k)
}

func (b *ITerm2Backend) CheckKey(key string) error {
	_, err := iterm2KeyBytes(key)
	return err
}

// itermConn is the open API connection; tests stand in for it.
type itermConn interface {
	Call(ctx context.Context, req *api.ClientOriginatedMessage) (*api.ServerOriginatedMessage, error)
	Close() error
}

// ITerm2Backend keeps one websocket open and opens a new one after a call broke it.
type ITerm2Backend struct {
	mu          sync.Mutex
	client      itermConn
	connect     func(ctx context.Context) (itermConn, error) // tests; nil connects to iTerm2
	probe       func() bool                                  // tests; stands in for socketListening
	procRunning func() (running bool, known bool)            // tests; stands in for iterm2ProcessRunning
}

var (
	_ Decorator    = (*ITerm2Backend)(nil)
	_ StopDetector = (*ITerm2Backend)(nil)
)

var (
	itermOnce sync.Once
	itermInst *ITerm2Backend
)

func theITerm2() *ITerm2Backend {
	itermOnce.Do(func() { itermInst = &ITerm2Backend{} })
	return itermInst
}

func (b *ITerm2Backend) Name() string { return "iterm2" }

func selfNative() string {
	s := os.Getenv("ITERM_SESSION_ID")
	if i := strings.Index(s, ":"); i >= 0 {
		return s[i+1:]
	}
	return s
}

func (b *ITerm2Backend) socketListening() bool {
	if b.probe != nil {
		return b.probe()
	}
	path, err := api.SocketPath()
	if err != nil {
		return false
	}
	c, err := net.DialTimeout("unix", path, itermDialTimeout)
	if err != nil {
		return false
	}
	_ = c.Close()
	return true
}

func iterm2ProcessRunning() (running bool, known bool) {
	if runtime.GOOS != "darwin" {
		return false, false
	}
	if os.Getenv("IT2_APP_PATH") != "" {
		return false, false
	}
	if s := os.Getenv("IT2_SUITE"); s != "" && s != "iTerm2" {
		return false, false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	var stdout, stderr bytes.Buffer
	cmd := exec.CommandContext(ctx, "pgrep", "-x", "iTerm2")
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	if err == nil {
		return true, true
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) && ee.ExitCode() == 1 && len(bytes.TrimSpace(stdout.Bytes())) == 0 && len(bytes.TrimSpace(stderr.Bytes())) == 0 {
		return false, true
	}
	return false, false
}

func (b *ITerm2Backend) Available() bool {
	if b.probe != nil {
		return b.probe()
	}
	if b.connect != nil {
		return true
	}
	if _, err := os.Stat(itermApp); err != nil {
		return false
	}
	return b.socketListening()
}

func (b *ITerm2Backend) ConfirmedStopped() (bool, map[string]string) {
	if b.connect != nil {
		return false, nil
	}
	if b.socketListening() {
		return false, nil
	}
	procFn := b.procRunning
	if procFn == nil {
		procFn = iterm2ProcessRunning
	}
	if running, known := procFn(); known && !running {
		return true, map[string]string{}
	}
	return false, nil
}

func (b *ITerm2Backend) ServerRef() map[string]string { return map[string]string{} }

// call runs one API request. Connecting happens on first use. Any error other than one iTerm2 answered
// with has closed the websocket (a timeout too), so the client is dropped and the next call connects
// again: a long-lived watcher would otherwise fail every call after one broken read.
func (b *ITerm2Backend) call(req *api.ClientOriginatedMessage) (*api.ServerOriginatedMessage, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), apiTimeout)
	defer cancel()
	if b.client == nil {
		connect := b.connect
		if connect == nil {
			connect = func(ctx context.Context) (itermConn, error) { return api.Connect(ctx, filepath.Base(os.Args[0])) }
		}
		c, err := connect(ctx)
		if err != nil {
			return nil, BackendErr("cannot reach the iTerm2 API: %v. %s", err, iterm2ConnectHint(err))
		}
		b.client = c
	}
	resp, err := b.client.Call(ctx, req)
	if err != nil {
		var answered *api.ServerError
		if !errors.As(err, &answered) {
			b.client.Close()
			b.client = nil
		}
		if errors.Is(err, context.DeadlineExceeded) {
			return nil, BackendErr("iTerm2 API call timed out after %v", apiTimeout)
		}
		return nil, BackendErr("iTerm2 API error: %v", err)
	}
	return resp, nil
}

func iterm2ConnectHint(err error) string {
	if errors.Is(err, context.DeadlineExceeded) {
		return "iTerm2 did not answer in time (check whether a modal dialog is open in iTerm2)."
	}
	msg := err.Error()
	if strings.Contains(msg, "(-1743)") || strings.Contains(msg, "Not authorized to send Apple events") {
		return "macOS Automation permission for iTerm2 was denied, or a sandbox blocked AppleEvents. Allow Automation in System Settings > Privacy & Security > Automation, or run outside the sandbox."
	}
	if strings.Contains(msg, "(-600)") {
		return "iTerm2 is not running, or a macOS sandbox blocked AppleEvents (run outside the sandbox if iTerm2 is open)."
	}
	if strings.Contains(msg, "osascript:") {
		for _, code := range []string{"(-2740)", "(-1728)", "(-10810)", "(-10814)", "(-10827)"} {
			if strings.Contains(msg, code) {
				return "osascript could not reach iTerm2's scripting dictionary (usually a macOS sandbox blocking LaunchServices/AppleEvents); run outside the sandbox."
			}
		}
	}
	lower := strings.ToLower(msg)
	if errors.Is(err, os.ErrPermission) || errors.Is(err, syscall.EPERM) || errors.Is(err, syscall.EACCES) ||
		strings.Contains(lower, "operation not permitted") || strings.Contains(lower, "permission denied") {
		return "Access to iTerm2's API socket or osascript was denied (usually a macOS sandbox); run outside the sandbox."
	}
	return "Is the Python API enabled (Settings > General > Magic > Enable Python API)?"
}

type itermSession struct {
	id, window, tab, selectedTab string
	tabIndex                     int // the tab's position in its window
	cols, rows                   int // grid size in cells; 0 when iTerm2 does not report it
	hidden                       bool
}

func walkSplit(n *api.SplitTreeNode, fn func(*api.SessionSummary)) {
	for _, l := range n.GetLinks() {
		if l.GetSession() != nil {
			fn(l.GetSession())
		} else if l.GetNode() != nil {
			walkSplit(l.GetNode(), fn)
		}
	}
}

func (b *ITerm2Backend) sessions() ([]itermSession, error) {
	resp, err := b.call(&api.ClientOriginatedMessage{ListSessionsRequest: &api.ListSessionsRequest{}})
	if err != nil {
		return nil, err
	}
	return sessionsOf(resp.GetListSessionsResponse()), nil
}

func sessionsOf(r *api.ListSessionsResponse) []itermSession {
	var out []itermSession
	for _, w := range r.GetWindows() {
		for ti, t := range w.GetTabs() {
			walkSplit(t.GetRoot(), func(ss *api.SessionSummary) {
				g := ss.GetGridSize()
				out = append(out, itermSession{id: ss.GetUniqueIdentifier(), window: w.GetWindowId(), tab: t.GetTabId(),
					selectedTab: w.GetSelectedTabId(), tabIndex: ti, cols: int(g.GetWidth()), rows: int(g.GetHeight())})
			})
			// While a pane is maximized, the split tree holds only that pane. The tab's other
			// sessions still run, and iTerm2 lists them here, with no grid size.
			for _, ss := range t.GetMinimizedSessions() {
				out = append(out, itermSession{id: ss.GetUniqueIdentifier(), window: w.GetWindowId(), tab: t.GetTabId(),
					selectedTab: w.GetSelectedTabId(), tabIndex: ti, hidden: true})
			}
		}
	}
	return out
}

func jsonString(raw string) string {
	var v *string
	if json.Unmarshal([]byte(raw), &v) != nil || v == nil {
		return ""
	}
	return *v
}

func (b *ITerm2Backend) variables(session string, names ...string) ([]string, error) {
	resp, err := b.call(&api.ClientOriginatedMessage{VariableRequest: &api.VariableRequest{SessionId: proto.String(session), Get: names}})
	if err != nil {
		return nil, err
	}
	r := resp.GetVariableResponse()
	if r.GetStatus() != api.VariableResponse_OK {
		return nil, BackendErr("iTerm2 variable: %s", r.GetStatus())
	}
	values := r.GetValues()
	if len(values) != len(names) {
		return nil, BackendErr("iTerm2 variable: %d values for %d names", len(values), len(names))
	}
	out := make([]string, len(values))
	for i, v := range values {
		out[i] = jsonString(v)
	}
	return out, nil
}

func (b *ITerm2Backend) ListPanes() ([]*Pane, error) {
	sess, err := b.sessions()
	if err != nil {
		return nil, err
	}
	type row struct {
		id, tab, tty, title, label string
		cols, rows                 int
		hidden                     bool
	}
	rows := make([]row, 0, len(sess))
	for _, s := range sess {
		v, err := b.variables(s.id, "tty", "autoName", labelVar)
		if err != nil {
			return nil, err
		}
		rows = append(rows, row{s.id, s.tab, strings.TrimPrefix(v[0], "/dev/"), CleanTitle(v[1]), v[2], s.cols, s.rows, s.hidden})
	}
	ttys := make([]string, 0, len(rows))
	for _, r := range rows {
		ttys = append(ttys, r.tty)
	}
	procs, err := processesByTTYFor(ttys)
	if err != nil {
		return nil, err
	}
	picks := map[string]proc{}
	var pids []int
	for _, r := range rows {
		p := mainProcess(procs[r.tty])
		picks[r.id] = p
		if p.pid != 0 {
			pids = append(pids, p.pid)
		}
	}
	cwds := cwdOf(pids)
	me := selfNative()
	panes := make([]*Pane, 0, len(rows))
	for _, r := range rows {
		p := picks[r.id]
		name := p.name
		if name == "" {
			name = "-"
		}
		panes = append(panes, &Pane{
			ID: "iterm2:" + r.id, Backend: "iterm2", Native: r.id, TTY: r.tty, Title: r.title, Label: r.label,
			Process: name, Folder: Tilde(cwds[p.pid]), IsSelf: r.id == me, Tab: r.tab, Width: r.cols, Height: r.rows, Hidden: r.hidden,
			Rows: r.rows, // a hidden pane has no grid size: 0, and Capture reads its screen only
		})
	}
	return panes, nil
}

func (b *ITerm2Backend) SelfPane() (*Pane, error) {
	if selfNative() == "" {
		return nil, nil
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

func jsonValue(v any) string {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.Encode(v)
	return strings.TrimSpace(buf.String())
}

// itermBadgeText keeps only role and ID for the large corner badge; the full title stays in Name.
func itermBadgeText(title string) string {
	if parts := strings.SplitN(title, " · ", 3); len(parts) == 3 {
		return parts[0] + " · " + parts[1]
	}
	return title
}

func itermTitleProperties(title string) []*api.ProfileProperty {
	return []*api.ProfileProperty{
		{Key: proto.String("Name"), JsonValue: proto.String(jsonValue(title))},
		{Key: proto.String("Badge Text"), JsonValue: proto.String(jsonValue(itermBadgeText(title)))},
		{Key: proto.String("Title Components"), JsonValue: proto.String(jsonValue(itermTitleComponentSessionName))},
	}
}

func itermColor(r, g, b, a float64) map[string]any {
	return map[string]any{
		"Red Component":   r / 255.0,
		"Green Component": g / 255.0,
		"Blue Component":  b / 255.0,
		"Alpha Component": a,
		"Color Space":     "sRGB",
	}
}

func itermRoleColors(d PaneDecor) (badgeColor, tabColor map[string]any, useTabColor bool) {
	switch d.Role {
	case "LEAD", "LEAD+", "LEAD OF LEADS":
		return itermColor(94, 168, 255, 0.42), itermColor(94, 168, 255, 1.0), true
	case "REVIEWER":
		return itermColor(192, 132, 252, 0.42), itermColor(192, 132, 252, 1.0), true
	case "DEFER", "WORKER":
		return itermColor(168, 182, 200, 0.38), itermColor(0, 0, 0, 1.0), false
	}
	if d.Job != "" {
		return itermColor(45, 212, 191, 0.40), itermColor(45, 212, 191, 1.0), true
	}
	return itermColor(168, 182, 200, 0.36), itermColor(0, 0, 0, 1.0), false
}

func itermDecorProperties(d PaneDecor, fallbackFolder string) (string, []*api.ProfileProperty) {
	folder := d.Folder
	if folder == "" {
		folder = fallbackFolder
	}
	loc := ShortFolder(folder)

	var name, subtitle, badgeText string
	if d.Text != "" {
		name, badgeText = d.Text, d.Text
	} else {
		head := joinNonEmpty(" ", d.Job, d.Role)
		switch {
		case head != "":
			name = joinNonEmpty(" · ", head, loc)
			subtitle = joinNonEmpty(" · ", d.ID, d.Title)
		case d.ID != "":
			name = joinNonEmpty(" · ", d.ID, loc)
			subtitle = d.Title
		case d.Title != "":
			name = joinNonEmpty(" · ", d.Title, loc)
		}
		badgeText = joinNonEmpty(" · ", head, d.ID)
	}
	badgeColor, tabColor, useTabColor := itermRoleColors(d)
	props := []*api.ProfileProperty{
		{Key: proto.String("Name"), JsonValue: proto.String(jsonValue(name))},
		{Key: proto.String("Subtitle"), JsonValue: proto.String(jsonValue(subtitle))},
		{Key: proto.String("Badge Text"), JsonValue: proto.String(jsonValue(badgeText))},
		{Key: proto.String("Title Components"), JsonValue: proto.String(jsonValue(itermTitleComponentSessionName))},
		{Key: proto.String("Badge Color"), JsonValue: proto.String(jsonValue(badgeColor))},
		{Key: proto.String("Badge Color (Light)"), JsonValue: proto.String(jsonValue(badgeColor))},
		{Key: proto.String("Badge Color (Dark)"), JsonValue: proto.String(jsonValue(badgeColor))},
		{Key: proto.String("Tab Color"), JsonValue: proto.String(jsonValue(tabColor))},
		{Key: proto.String("Tab Color (Light)"), JsonValue: proto.String(jsonValue(tabColor))},
		{Key: proto.String("Tab Color (Dark)"), JsonValue: proto.String(jsonValue(tabColor))},
		{Key: proto.String("Use Tab Color"), JsonValue: proto.String(jsonValue(useTabColor))},
		{Key: proto.String("Use Tab Color (Light)"), JsonValue: proto.String(jsonValue(useTabColor))},
		{Key: proto.String("Use Tab Color (Dark)"), JsonValue: proto.String(jsonValue(useTabColor))},
	}
	return name, props
}

func (b *ITerm2Backend) Spawn(where, cmd, cwd, title string) (*Pane, error) {
	if err := CheckWhere(where); err != nil {
		return nil, err
	}
	where, anchor := PlaceFor(b, where, nil)
	return b.SpawnAt(anchor, where, cmd, cwd, title)
}

// SpawnAt splits anchor, or opens a tab right after anchor's tab. A nil anchor means the caller's pane.
func (b *ITerm2Backend) SpawnAt(at *Pane, where, cmd, cwd, title string) (*Pane, error) {
	if err := CheckWhere(where); err != nil {
		return nil, err
	}
	if where == "auto" {
		where, at = PlaceFor(b, where, nil)
	}
	var props []*api.ProfileProperty
	set := func(k, v string) {
		props = append(props, &api.ProfileProperty{Key: proto.String(k), JsonValue: proto.String(jsonValue(v))})
	}
	if cmd != "" {
		shell := os.Getenv("SHELL")
		if shell == "" {
			shell = "/bin/zsh"
		}
		set("Custom Command", "Yes")
		set("Command", iterm2Command(shell, cmd))
	}
	if cwd != "" {
		set("Custom Directory", "Yes")
		set("Working Directory", cwd)
	}
	if title != "" {
		// The session name shows in the pane's title bar (with Title Components = Session Name only) and
		// in notifications; the badge is large text in the pane's corner.
		props = append(props, itermTitleProperties(title)...)
	}
	want := selfNative()
	if at != nil {
		want = at.Native
	}
	var anchor *itermSession
	if want != "" {
		sess, err := b.sessions()
		if err != nil {
			return nil, err
		}
		for i := range sess {
			if sess[i].id == want {
				anchor = &sess[i]
			}
		}
	}
	var sid string
	switch {
	case where == "window":
		r, err := b.createTab(nil, nil, props)
		if err != nil {
			return nil, err
		}
		sid = r
	case anchor == nil:
		return nil, UsageErr("--where %s needs a pane to anchor on: run inside an iTerm2 pane", where)
	case where == "split":
		dir := api.SplitPaneRequest_HORIZONTAL // a horizontal divider: the new pane goes below
		if SideBySide(anchor.cols, anchor.rows) {
			dir = api.SplitPaneRequest_VERTICAL
		}
		resp, err := b.call(&api.ClientOriginatedMessage{SplitPaneRequest: &api.SplitPaneRequest{
			Session: proto.String(anchor.id), SplitDirection: dir.Enum(), Before: proto.Bool(false), CustomProfileProperties: props,
		}})
		if err != nil {
			return nil, err
		}
		r := resp.GetSplitPaneResponse()
		if r.GetStatus() != api.SplitPaneResponse_OK || len(r.GetSessionId()) == 0 {
			return nil, BackendErr("iTerm2 split: %s", r.GetStatus())
		}
		sid = r.GetSessionId()[0]
		if err := b.evenTab(anchor.tab); err != nil { // cosmetic: the pane exists, so warn and go on
			fmt.Fprintf(os.Stderr, "warning: even out the tab: %v\n", err)
		}
	default:
		next := uint32(anchor.tabIndex + 1) // beside the anchor's tab, not at the end of the window
		r, err := b.createTab(&anchor.window, &next, props)
		if err != nil {
			return nil, err
		}
		sid = r
	}
	if title != "" {
		if err := b.setName(sid, title); err != nil {
			return nil, err
		}
	}
	return &Pane{ID: "iterm2:" + sid, Backend: "iterm2", Native: sid, Title: title, Folder: Tilde(cwd)}, nil
}

func (b *ITerm2Backend) createTab(window *string, index *uint32, props []*api.ProfileProperty) (string, error) {
	// select_tab false keeps the user's focus where it was. A new window is always ordered front.
	req := &api.CreateTabRequest{WindowId: window, TabIndex: index, SelectTab: proto.Bool(false), CustomProfileProperties: props}
	resp, err := b.call(&api.ClientOriginatedMessage{CreateTabRequest: req})
	if err != nil {
		return "", err
	}
	r := resp.GetCreateTabResponse()
	if r.GetStatus() != api.CreateTabResponse_OK {
		return "", BackendErr("iTerm2 create tab: %s", r.GetStatus())
	}
	return r.GetSessionId(), nil
}

func (b *ITerm2Backend) setName(session, name string) error {
	invocation := fmt.Sprintf("iterm2.set_name(name: %s)", jsonValue(name))
	resp, err := b.call(&api.ClientOriginatedMessage{InvokeFunctionRequest: &api.InvokeFunctionRequest{
		Invocation: proto.String(invocation), Method: &api.InvokeFunctionRequest_Method{Receiver: proto.String(session)}, Timeout: proto.Float64(-1),
	}})
	if err != nil {
		return err
	}
	if e := resp.GetInvokeFunctionResponse().GetError(); e != nil {
		return BackendErr("iTerm2 set_name: %s: %s", e.GetStatus(), e.GetErrorReason())
	}
	return nil
}

func (b *ITerm2Backend) sendRaw(p *Pane, data string) error {
	resp, err := b.call(&api.ClientOriginatedMessage{SendTextRequest: &api.SendTextRequest{
		Session: proto.String(p.Native), Text: proto.String(data), SuppressBroadcast: proto.Bool(false),
	}})
	if err != nil {
		return err
	}
	if s := resp.GetSendTextResponse().GetStatus(); s != api.SendTextResponse_OK {
		return BackendErr("iTerm2 send to %s: %s", p.Native, s)
	}
	return nil
}

func (b *ITerm2Backend) SendText(p *Pane, text string) error {
	if err := CheckText(text); err != nil {
		return err
	}
	return b.sendRaw(p, text)
}

func (b *ITerm2Backend) SendKey(p *Pane, key string) error {
	data, err := iterm2KeyBytes(key)
	if err != nil {
		return err
	}
	return b.sendRaw(p, data)
}

// maxTrailingLines caps a history read; iTerm2 caps it at 1,000,000 itself.
const maxTrailingLines = 100000

// Capture reads the screen, or, asked for more lines than the screen has (Pane.Rows, from the listing), the
// last lines of the buffer: the scrollback above the screen, then the screen (trailing_lines). Both are
// the same GetBufferRequest, which iTerm2 answers from its own copy of the screen and scrollback: the
// program sees nothing and the view does not scroll (PTYSession handleGetBufferRequest). How far back
// the scrollback goes is the profile's Scrollback Lines.
func (b *ITerm2Backend) Capture(p *Pane, lines int) ([]string, error) {
	r, err := b.getBuffer(p, lines, false)
	if err != nil {
		return nil, err
	}
	out := make([]string, len(r.GetContents()))
	for i, c := range r.GetContents() {
		out[i] = c.GetText()
	}
	return TrimScreen(out, lines), nil
}

// CaptureStyled reads the screen (or scrollback) with iTerm2 CellStyle metadata and maps each line
// into styled cells.
func (b *ITerm2Backend) CaptureStyled(p *Pane, lines int) ([]StyledLine, error) {
	r, err := b.getBuffer(p, lines, true)
	if err != nil {
		return nil, err
	}
	out := make([]StyledLine, len(r.GetContents()))
	for i, c := range r.GetContents() {
		out[i] = iterm2StyledLine(c, p.Width)
	}
	return TrimStyledScreen(out, lines), nil
}

func (b *ITerm2Backend) getBuffer(p *Pane, lines int, includeStyles bool) (*api.GetBufferResponse, error) {
	rng := &api.LineRange{ScreenContentsOnly: proto.Bool(true)}
	if p.Rows > 0 && lines > p.Rows {
		rng = &api.LineRange{TrailingLines: proto.Int32(int32(min(lines, maxTrailingLines)))}
	}
	resp, err := b.call(&api.ClientOriginatedMessage{GetBufferRequest: &api.GetBufferRequest{
		Session: proto.String(p.Native), LineRange: rng, IncludeStyles: proto.Bool(includeStyles),
	}})
	if err != nil {
		return nil, err
	}
	r := resp.GetGetBufferResponse()
	if r.GetStatus() != api.GetBufferResponse_OK {
		return nil, BackendErr("iTerm2 read of %s: %s", p.Native, r.GetStatus())
	}
	return r, nil
}

// iterm2MaxCells bounds a line's cells when the pane's width is not known.
const iterm2MaxCells = 4096

// iterm2StyledLine maps one line of a GetBufferResponse to cells. width is the pane's width in cells
// (0: unknown): the repeats of CellStyle and code_points_per_cell are clamped to it (or to the text
// when that is longer), so a malformed reply cannot make it allocate without bound (council review F12).
func iterm2StyledLine(lc *api.LineContents, width int) StyledLine {
	runes := []rune(lc.GetText())
	limit := width
	if limit <= 0 {
		limit = iterm2MaxCells
	}
	limit = max(limit, len(runes))
	// Expand run-length encoded CellStyle into one style per cell.
	var styles []*api.CellStyle
	for _, s := range lc.GetStyle() {
		reps := min(max(int(s.GetRepeats()), 1), limit-len(styles))
		for range reps {
			styles = append(styles, s)
		}
	}
	styleAt := func(cellIdx int) *api.CellStyle {
		if cellIdx >= 0 && cellIdx < len(styles) {
			return styles[cellIdx]
		}
		return nil
	}
	makeCell := func(r rune, s *api.CellStyle) Cell {
		if r == 0 {
			r = ' '
		}
		c := Cell{Rune: r}
		if s == nil {
			return c
		}
		c.Bold = s.GetBold()
		c.Faint = s.GetFaint()
		c.Inverse = s.GetInverse()
		switch fg := s.FgColor.(type) {
		case *api.CellStyle_FgStandard:
			if fg.FgStandard <= 255 {
				c.FG = IndexColor(uint8(fg.FgStandard))
			}
		case *api.CellStyle_FgRgb:
			if fg.FgRgb != nil {
				c.FG = RGBColor(uint8(fg.FgRgb.GetRed()), uint8(fg.FgRgb.GetGreen()), uint8(fg.FgRgb.GetBlue()))
			}
		case *api.CellStyle_FgAlternate: // DEFAULT is the default foreground: the zero Color
			if fg.FgAlternate == api.AlternateColor_REVERSED_DEFAULT {
				c.FG = Color{Kind: ColorDefaultSwapped} // the default background color, not an inverse
			}
		}
		switch bg := s.BgColor.(type) {
		case *api.CellStyle_BgStandard:
			if bg.BgStandard <= 255 {
				c.BG = IndexColor(uint8(bg.BgStandard))
			}
		case *api.CellStyle_BgRgb:
			if bg.BgRgb != nil {
				c.BG = RGBColor(uint8(bg.BgRgb.GetRed()), uint8(bg.BgRgb.GetGreen()), uint8(bg.BgRgb.GetBlue()))
			}
		case *api.CellStyle_BgAlternate: // DEFAULT is the default background: the zero Color
			if bg.BgAlternate == api.AlternateColor_REVERSED_DEFAULT {
				c.BG = Color{Kind: ColorDefaultSwapped} // the default foreground color
			}
		}
		return c
	}

	cpcs := lc.GetCodePointsPerCell()
	if len(cpcs) == 0 {
		out := make(StyledLine, len(runes))
		for i, r := range runes {
			out[i] = makeCell(r, styleAt(i))
		}
		return out
	}

	var out StyledLine
	ri, ci := 0, 0
	prevWide := false
	var wd Widths // a flag's second regional indicator, or a skin tone, adds no cell
	for _, cpc := range cpcs {
		reps := min(max(int(cpc.GetRepeats()), 1), limit-ci)
		ncp := int(cpc.GetNumCodePoints())
		for range reps {
			s := styleAt(ci)
			ci++
			if ncp == 0 {
				if prevWide {
					// Trailing half of a double-width rune: already accounted for by the wide rune.
					prevWide = false
					continue
				}
				out = append(out, makeCell(' ', s))
				continue
			}
			prevWide = false
			cellW := 0 // the cells the runes of this one cell take: 2 for a wide one, whose trailing half follows
			for k := 0; k < ncp && ri < len(runes); k++ {
				r := runes[ri]
				ri++
				cellW += wd.Next(r)
				out = append(out, makeCell(r, s))
			}
			prevWide = cellW >= 2
		}
	}
	for ; ri < len(runes); ri++ {
		out = append(out, makeCell(runes[ri], styleAt(ci)))
		ci++
	}
	return out
}

// HistoryIsSafe: a history read is the same GetBufferRequest as a screen read (see Capture).
func (b *ITerm2Backend) HistoryIsSafe(*Pane) bool { return true }

func (b *ITerm2Backend) Close(p *Pane) error {
	resp, err := b.call(&api.ClientOriginatedMessage{CloseRequest: &api.CloseRequest{
		Sessions: &api.CloseRequest_CloseSessions{SessionIds: []string{p.Native}}, Force: proto.Bool(true),
	}})
	if err != nil {
		return err
	}
	for _, s := range resp.GetCloseResponse().GetStatuses() {
		if s != api.CloseResponse_OK {
			return BackendErr("iTerm2 close of %s: %s", p.Native, s)
		}
	}
	return nil
}

func (b *ITerm2Backend) SetLabel(p *Pane, label string) error {
	resp, err := b.call(&api.ClientOriginatedMessage{VariableRequest: &api.VariableRequest{
		SessionId: proto.String(p.Native), Set: []*api.VariableRequest_Set{{Name: proto.String(labelVar), Value: proto.String(jsonValue(label))}},
	}})
	if err != nil {
		return err
	}
	if s := resp.GetVariableResponse().GetStatus(); s != api.VariableResponse_OK {
		return BackendErr("iTerm2 set label on %s: %s", p.Native, s)
	}
	return nil
}

func (b *ITerm2Backend) applyProfileProperties(session string, props []*api.ProfileProperty, name string) error {
	assignments := make([]*api.SetProfilePropertyRequest_Assignment, len(props))
	for i, prop := range props {
		assignments[i] = &api.SetProfilePropertyRequest_Assignment{Key: prop.Key, JsonValue: prop.JsonValue}
	}
	resp, err := b.call(&api.ClientOriginatedMessage{SetProfilePropertyRequest: &api.SetProfilePropertyRequest{
		Session:     proto.String(session),
		Assignments: assignments,
	}})
	if err != nil {
		return err
	}
	if s := resp.GetSetProfilePropertyResponse().GetStatus(); s != api.SetProfilePropertyResponse_OK {
		return BackendErr("iTerm2 set title on %s: %s", session, s)
	}
	return b.setName(session, name)
}

// SetTitle renames a running session's Name, Badge Text and Title Components (Session Name only)
// without modifying the underlying profile, and updates its session name so the title bar shows it.
func (b *ITerm2Backend) SetTitle(p *Pane, title string) error {
	return b.applyProfileProperties(p.Native, itermTitleProperties(title), title)
}

// Decorate renders PaneDecor natively on an iTerm2 session: Name (job + role + short folder),
// Subtitle (ID + title), role-tinted Badge Text/Color, and role-tinted Tab Color for leads,
// reviewers, and custom marks.
func (b *ITerm2Backend) Decorate(p *Pane, d PaneDecor) error {
	name, props := itermDecorProperties(d, p.Folder)
	return b.applyProfileProperties(p.Native, props, name)
}

// itermStatus is what iTerm2's built-in get_session_status answers: what the session's program set with
// OSC 7501 (or set_session_status). Unset fields are null.
type itermStatus struct {
	Status *string `json:"status"`
	Detail *string `json:"detail"`
}

// sessionStatus calls iterm2.get_session_status over the open websocket. It is what
// "it2 session get-status" prints, without starting a Python process per call.
func (b *ITerm2Backend) sessionStatus(native string) (itermStatus, error) {
	var s itermStatus
	out, err := b.invokeAppHint("get_session_status", fmt.Sprintf("iterm2.get_session_status(session_id: %s)", jsonValue(native)),
		"program status needs iTerm2 3.7.6 or later")
	if err != nil {
		return s, err
	}
	if err := json.Unmarshal([]byte(out), &s); err != nil {
		return s, BackendErr("iTerm2 get_session_status: bad JSON: %v", err)
	}
	return s, nil
}

// NativeStatus is iTerm2's own status of the session ("status" or "status: detail"), as Claude Code,
// agy and omp set it with OSC 7501. "" when unset or unavailable.
func (b *ITerm2Backend) NativeStatus(p *Pane) string {
	s, err := b.sessionStatus(p.Native)
	if err != nil || s.Status == nil || *s.Status == "" {
		return ""
	}
	if s.Detail != nil && *s.Detail != "" {
		return *s.Status + ": " + *s.Detail
	}
	return *s.Status
}

// itermProgramStatus maps iTerm2's status to the common form. iTerm2 shows an OSC 7501 "blocked" as
// "waiting", with the program's msg as the detail; it keeps no kind.
func itermProgramStatus(s itermStatus) (ProgramStatus, bool) {
	if s.Status == nil || *s.Status == "" {
		return ProgramStatus{}, false
	}
	st := ProgramStatus{State: strings.ToLower(*s.Status)}
	if st.State == "waiting" {
		st.State = "blocked"
	}
	if s.Detail != nil {
		st.Msg = *s.Detail
	}
	return st, true
}

// ProgramStatuses reads each session's status over the websocket: one function call per pane, no subprocess.
// StatusIsFree: the status is a call on the websocket the backend already holds.
func (b *ITerm2Backend) StatusIsFree() bool { return true }

// A pane whose read failed because its session ended since the list is left out; the first other failure
// (an iTerm2 older than 3.7.6, a broken connection) is returned with what was read.
func (b *ITerm2Backend) ProgramStatuses(panes []*Pane) (map[string]ProgramStatus, error) {
	out := map[string]ProgramStatus{}
	var failed []*Pane
	var errs []error
	for _, p := range panes {
		s, err := b.sessionStatus(p.Native)
		if err != nil {
			failed, errs = append(failed, p), append(errs, err)
			continue
		}
		if st, ok := itermProgramStatus(s); ok {
			out[p.ID] = st
		}
	}
	if len(failed) == 0 {
		return out, nil
	}
	live, err := b.sessions()
	if err != nil {
		return out, err
	}
	alive := map[string]bool{}
	for _, s := range live {
		alive[s.id] = true
	}
	for i, p := range failed {
		if alive[p.Native] {
			return out, errs[i]
		}
	}
	return out, nil
}

// evenTab resizes the panes of a tab to even shares (see evenTree), keeping the window's size.
func (b *ITerm2Backend) evenTab(tab string) error {
	resp, err := b.call(&api.ClientOriginatedMessage{ListSessionsRequest: &api.ListSessionsRequest{}})
	if err != nil {
		return err
	}
	t := tabByID(tabsOf(resp.GetListSessionsResponse()), tab)
	if t == nil {
		return BackendErr("iTerm2 tab layout: tab %s not found", tab)
	}
	if err := maximizedErr(t); err != nil {
		return err
	}
	root := evenTree(t.root)
	if root == nil {
		return nil
	}
	return b.setLayout(tab, root)
}
