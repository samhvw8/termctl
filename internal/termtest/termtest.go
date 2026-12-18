// Package termtest holds an in-memory terminal backend and clock for tests.
package termtest

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/samhvw8/termctl/internal/term"
)

type Clock struct{ T float64 }

func (c *Clock) Now() float64    { return c.T }
func (c *Clock) Sleep(s float64) { c.T += s }

type Event struct {
	Kind string // text, key, capture, spawn, close, label
	Pane string
	Text string
	Busy int
}

type Screen struct {
	Input  string
	Queued string // an interrupt puts this back on the input line, as Claude Code and agy do
	Busy   int
	Log    []string
	Dialog *Dialog
	Trust  *Trust
	// ShellPrompt, when set, ends the screen in place of the "> " input line: a plain shell ("sh-3.2$ ").
	ShellPrompt string
	hidden      int // captures left before typed text shows (LateInput)
}

// Trust is Claude Code's folder-trust prompt, drawn in place of the input box at startup (real screen of
// 2026-11-18): "No, exit" selected, "Yes, I trust this folder" below it.
type Trust struct {
	Yes        bool // the selection is on "Yes, I trust this folder"
	YesAboveNo bool // agy puts "Yes" above "No" with ">" and "enter Confirm"
	CodexHooks bool // codex 3-option hooks-trust prompt: 0=Review hooks, 1=Trust all, 2=Continue without trusting
	Selected   int  // 0-based selected option when CodexHooks is true
	Accepted   bool // Enter on Yes: the prompt is gone, the input line shows
	Exited     bool // Enter on No, or Esc
	Lag        int  // this many captures after an arrow key still show the old selection
	shownYes   bool
	shownSel   int
	wait       int
}

// Waiting reports whether the prompt is on screen.
func (t *Trust) Waiting() bool { return t != nil && !t.Accepted && !t.Exited }

func (t *Trust) lines() []string {
	if t.wait > 0 {
		t.wait--
	} else {
		t.shownYes = t.Yes
		t.shownSel = t.Selected
	}
	if t.CodexHooks {
		opts := []string{
			"  1. Review hooks",
			"  2. Trust all and continue",
			"  3. Continue without trusting (hooks won't run)",
		}
		sel := t.shownSel
		if sel < 0 || sel >= len(opts) {
			sel = 0
		}
		opts[sel] = "›" + opts[sel][1:]
		return []string{
			"",
			opts[0],
			opts[1],
			opts[2],
			"",
			"  enter confirm · esc skip",
		}
	}
	if t.YesAboveNo {
		yes, no := "  Yes, I trust this folder", "> No, exit"
		if t.shownYes {
			yes, no = "> Yes, I trust this folder", "  No, exit"
		}
		return []string{
			"Accessing workspace:",
			"",
			"/tmp/project",
			"",
			"Do you trust the contents of this project?",
			"",
			"Antigravity CLI requires permission to read, edit, and execute files here.",
			"",
			yes,
			no,
			"",
			"  ↑/↓ Navigate · enter Confirm",
		}
	}
	no, yes := " ❯ No, exit", "   Yes, I trust this folder"
	if t.shownYes {
		no, yes = "   No, exit", " ❯ Yes, I trust this folder"
	}
	return []string{" Quick safety check: Is this a project you created or one you trust?",
		" Claude Code'll be able to read, edit, and execute files here.", "", " Security guide", "",
		no, yes, "", " Enter to confirm · Esc to cancel"}
}

// Dialog is a Claude Code permission dialog drawn in place of the input box until it is answered.
type Dialog struct {
	Body      string
	Options   []string
	Selected  int  // from 1
	Answer    int  // the choice taken with Enter; -1 after Esc; 0 while it waits
	Stuck     bool // Enter and Esc do nothing, as a harness that froze
	NoArrows  bool // up and down do nothing
	HideFirst int  // this many captures do not show it yet, as a dialog still being drawn
	Lag       int  // this many captures after an arrow key still show the old selection, as Claude Code does
	shown     int
	wait      int
}

// Waiting reports whether the dialog is on screen.
func (d *Dialog) Waiting() bool { return d != nil && d.Answer == 0 }

func (d *Dialog) lines() []string {
	if d.wait > 0 {
		d.wait--
	} else {
		d.shown = d.Selected
	}
	out := []string{strings.Repeat("─", 40), " Bash command"}
	for _, ln := range strings.Split(d.Body, "\n") {
		out = append(out, " "+ln)
	}
	out = append(out, "", " Do you want to proceed?")
	for i, o := range d.Options {
		mark := "  "
		if i+1 == d.shown {
			mark = "❯ "
		}
		out = append(out, fmt.Sprintf(" %s%d. %s", mark, i+1, o))
	}
	return append(out, "", " Esc to cancel · Tab to amend")
}

type Fake struct {
	mu            sync.Mutex // Capture and ProgramStatuses run in parallel in the watcher
	Panes         []*term.Pane
	Me            *term.Pane
	State         map[string]*Screen
	Events        []Event
	Natives       map[string]string
	BusyAfter     int
	KeepClearText bool
	FailList      bool
	FailSpawn     bool
	DropEnters    int // this many Enters are ignored, as a TUI does when text is still pasting
	// LateInput: after typing, this many captures still show an empty input line, and an Enter sent
	// meanwhile is lost, as Claude Code does while it is still starting (2026-11-19, task t93a651).
	LateInput int
	// PasteEnter: an Enter that arrives while typed text is not yet taken in (LateInput) joins the paste
	// as a new line instead of being lost, as Claude Code does when its event loop is busy (2026-11-27).
	PasteEnter    bool
	NewlineEnters int // this many Enters become a new line on the input line, as an Enter taken in with a paste
	Ref           map[string]string
	Spawned       []string
	BackendName   string                        // Name() when set; default "fake"
	Statuses      map[string]term.ProgramStatus // a pane's program status
	StatusCalls   int
	CostlyStatus  bool // the status read costs a process, as on Rex and hc: the watcher reads it once per round
	// History makes the fake a term.SafeHistory: a pane with Rows shows that many lines, and a Capture of
	// more reads the lines above them, as tmux's scrollback.
	History bool
	// Focused is the native ID FocusedPane reports; FocusPane sets it and records a "focus" event.
	Focused string
	// TabLayouts is the layout Arrange last applied to each tab, as CurrentLayout reports it.
	TabLayouts map[string]string
	// TabExpanded records the expanded pane's native ID per tab for lens/focus-left/focus-wrap.
	TabExpanded map[string]string
}

// HistoryIsSafe makes the fake a term.SafeHistory when History is set.
func (f *Fake) HistoryIsSafe(*term.Pane) bool { return f.History }

// StatusIsFree makes the fake a term.FreeStatus unless CostlyStatus is set.
func (f *Fake) StatusIsFree() bool { return !f.CostlyStatus }

// ProgramStatuses makes the fake a term.StatusReader: one call for many panes.
func (f *Fake) ProgramStatuses(panes []*term.Pane) (map[string]term.ProgramStatus, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.StatusCalls++
	out := map[string]term.ProgramStatus{}
	for _, p := range panes {
		if st, ok := f.Statuses[p.ID]; ok {
			out[p.ID] = st
		}
	}
	return out, nil
}

func New(panes []*term.Pane, me *term.Pane) *Fake {
	f := &Fake{Panes: panes, Me: me, State: map[string]*Screen{}, Natives: map[string]string{}, BusyAfter: 3}
	for _, p := range panes {
		f.State[p.ID] = &Screen{Log: []string{"some earlier output"}}
	}
	return f
}

// MakePane builds a pane with the ID fake:<n>.
func MakePane(n int, label, title, folder, process string) *term.Pane {
	if process == "" {
		process = "python3"
	}
	return &term.Pane{ID: fmt.Sprintf("fake:%d", n), Backend: "fake", Native: fmt.Sprint(n), Label: label, Title: title, Folder: folder, Process: process}
}

func (f *Fake) Name() string {
	if f.BackendName != "" {
		return f.BackendName
	}
	return "fake"
}
func (f *Fake) ListPanes() ([]*term.Pane, error) {
	if f.FailList {
		return nil, term.BackendErr("backend down")
	}
	return append([]*term.Pane{}, f.Panes...), nil
}
func (f *Fake) SelfPane() (*term.Pane, error)    { return f.Me, nil }
func (f *Fake) NativeStatus(p *term.Pane) string { return f.Natives[p.ID] }
func (f *Fake) Available() bool                  { return true }
func (f *Fake) ServerRef() map[string]string     { return f.Ref }

func (f *Fake) Spawn(where, cmd, cwd, title string) (*term.Pane, error) {
	if f.FailSpawn {
		return nil, term.BackendErr("spawn failed")
	}
	n := len(f.Panes) + len(f.Spawned) + 100
	p := &term.Pane{ID: fmt.Sprintf("fake:%d", n), Backend: "fake", Native: fmt.Sprint(n), Title: title, Folder: cwd, Process: "fakeagent"}
	f.Panes = append(f.Panes, p)
	f.State[p.ID] = &Screen{Log: []string{"some earlier output"}}
	f.Spawned = append(f.Spawned, p.ID)
	f.Events = append(f.Events, Event{Kind: "spawn", Pane: where, Text: cmd + "|" + cwd})
	return p, nil
}

// SpawnAt records the anchor as "<where>@<anchor id>". A split joins the anchor's tab; a tab gets a new one.
func (f *Fake) SpawnAt(at *term.Pane, where, cmd, cwd, title string) (*term.Pane, error) {
	p, err := f.Spawn(where, cmd, cwd, title)
	if err != nil || at == nil {
		return p, err
	}
	f.Events[len(f.Events)-1].Pane = where + "@" + at.ID
	if where == "split" {
		p.Tab = at.Tab
	} else {
		p.Tab = "tab-" + p.Native
	}
	return p, nil
}

func (f *Fake) SendText(p *term.Pane, text string) error {
	st := f.State[p.ID]
	f.Events = append(f.Events, Event{Kind: "text", Pane: p.ID, Text: text, Busy: st.Busy})
	st.Input += text
	st.hidden = f.LateInput
	return nil
}

func (f *Fake) SendKey(p *term.Pane, key string) error {
	st := f.State[p.ID]
	f.Events = append(f.Events, Event{Kind: "key", Pane: p.ID, Text: key, Busy: st.Busy})
	if tr := st.Trust; tr.Waiting() {
		switch key {
		case "up", "down":
			if tr.CodexHooks {
				if key == "up" && tr.Selected > 0 {
					tr.Selected--
				} else if key == "down" && tr.Selected < 2 {
					tr.Selected++
				}
				tr.Yes = tr.Selected == 1
			} else if tr.YesAboveNo {
				tr.Yes = key == "up"
			} else {
				tr.Yes = key == "down"
			}
			tr.wait = tr.Lag
		case "enter":
			if tr.CodexHooks {
				tr.Accepted, tr.Exited = tr.Selected == 1, tr.Selected == 2
			} else {
				tr.Accepted, tr.Exited = tr.Yes, !tr.Yes
			}
		case "escape":
			tr.Exited = true
		}
		return nil
	}
	if d := st.Dialog; d.Waiting() {
		switch {
		case key == "up" && !d.NoArrows && d.Selected > 1:
			d.Selected, d.wait = d.Selected-1, d.Lag
		case key == "down" && !d.NoArrows && d.Selected < len(d.Options):
			d.Selected, d.wait = d.Selected+1, d.Lag
		case key == "enter" && !d.Stuck:
			d.Answer = d.Selected
		case key == "escape" && !d.Stuck:
			d.Answer = -1
		}
		return nil
	}
	switch key {
	case "enter":
		if f.DropEnters > 0 {
			f.DropEnters--
			return nil
		}
		if f.NewlineEnters > 0 {
			f.NewlineEnters--
			st.Input += "\n"
			return nil
		}
		if st.hidden > 0 { // not taken in yet: the Enter is lost, or joins the paste as a new line
			if f.PasteEnter {
				st.Input += "\n"
			}
			return nil
		}
		line := st.Input
		st.Input = ""
		if line == "/clear" {
			if f.KeepClearText {
				st.Input = line
			} else {
				st.Busy = f.BusyAfter
			}
		}
	case "ctrl-u":
		st.Input = ""
	case "backspace":
		if n := len(st.Input); n > 0 {
			st.Input = st.Input[:n-1]
		}
	case "escape", "ctrl-c":
		if st.Queued != "" {
			st.Input, st.Queued = st.Queued, ""
		}
	}
	return nil
}

func (f *Fake) Capture(p *term.Pane, lines int) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := f.capture(p)
	// A pane with Rows shows its last Rows lines; only a backend with safe history reads further back.
	if n := lines; p.Rows > 0 {
		if !f.History {
			n = min(n, p.Rows)
		}
		if len(out) > n {
			out = out[len(out)-n:]
		}
	}
	return out, nil
}

func (f *Fake) capture(p *term.Pane) []string {
	st := f.State[p.ID]
	f.Events = append(f.Events, Event{Kind: "capture", Pane: p.ID})
	if st.Busy > 0 {
		st.Busy--
		return append(append([]string{}, st.Log...), fmt.Sprintf("working %d", st.Busy))
	}
	screen := append([]string{}, st.Log...)
	input := st.Input
	if st.hidden > 0 {
		st.hidden--
		input = ""
	}
	if tr := st.Trust; tr.Waiting() {
		return append(screen, tr.lines()...)
	}
	if d := st.Dialog; d.Waiting() {
		if d.HideFirst > 0 {
			d.HideFirst--
			return append(screen, "drawing…")
		}
		return append(screen, d.lines()...)
	}
	if p.Process == "omp" { // omp's input line, with what is typed on it
		return append(screen, "╰─ "+input)
	}
	if (st.Trust != nil && st.Trust.YesAboveNo) || p.Process == "agy" {
		rule := strings.Repeat("─", 40)
		in := strings.Split(input, "\n")
		screen = append(screen, rule, "> "+in[0])
		for _, ln := range in[1:] {
			screen = append(screen, "  "+ln)
		}
		return append(screen, rule)
	}
	if p.Process == "fakeagent" || p.Process == "claude" { // spawned panes pass every profile's input-line check
		rule := strings.Repeat("─", 40)
		in := strings.Split(input, "\n")
		screen = append(screen, rule, "❯ "+in[0])
		for _, ln := range in[1:] {
			screen = append(screen, "  "+ln)
		}
		screen = append(screen, rule, "╰─")
	}
	if st.ShellPrompt != "" {
		return append(screen, st.ShellPrompt+input)
	}
	return append(screen, "> "+input)
}

func (f *Fake) Close(p *term.Pane) error {
	f.Events = append(f.Events, Event{Kind: "close", Pane: p.ID})
	kept := f.Panes[:0]
	for _, q := range f.Panes {
		if q.ID != p.ID {
			kept = append(kept, q)
		}
	}
	f.Panes = kept
	return nil
}

func (f *Fake) SetLabel(p *term.Pane, label string) error {
	f.Events = append(f.Events, Event{Kind: "label", Pane: p.ID, Text: label})
	p.Label = label
	return nil
}

// SetTitle implements term.Titler on the fake backend.
func (f *Fake) SetTitle(p *term.Pane, title string) error {
	f.Events = append(f.Events, Event{Kind: "title", Pane: p.ID, Text: title})
	p.Title = title
	if q := f.find(p.ID); q != nil {
		q.Title = title
	}
	return nil
}

// Captures counts the screen reads of a pane.
func (f *Fake) Captures(pane string) int {
	n := 0
	for _, e := range f.Events {
		if e.Kind == "capture" && e.Pane == pane {
			n++
		}
	}
	return n
}

// Typed returns the text and key events sent to a pane, as "text:..." and "key:...".
func (f *Fake) Typed(pane string) []string {
	var out []string
	for _, e := range f.Events {
		if (e.Kind == "text" || e.Kind == "key") && e.Pane == pane {
			out = append(out, e.Kind+":"+e.Text)
		}
	}
	return out
}

// Texts returns only the typed text.
func (f *Fake) Texts(pane string) []string {
	var out []string
	for _, e := range f.Events {
		if e.Kind == "text" && e.Pane == pane {
			out = append(out, e.Text)
		}
	}
	return out
}

func (f *Fake) Has(kind, pane string) bool {
	for _, e := range f.Events {
		if e.Kind == kind && e.Pane == pane {
			return true
		}
	}
	return false
}

func Contains(xs []string, sub string) bool {
	for _, x := range xs {
		if strings.Contains(x, sub) {
			return true
		}
	}
	return false
}

func (f *Fake) find(id string) *term.Pane {
	for _, p := range f.Panes {
		if p.ID == id {
			return p
		}
	}
	return nil
}

// MovePane puts p in anchor's tab, recorded as "move" with the anchor's ID as text.
func (f *Fake) MovePane(p, anchor *term.Pane) error {
	f.Events = append(f.Events, Event{Kind: "move", Pane: p.ID, Text: anchor.ID})
	f.find(p.ID).Tab = anchor.Tab
	return nil
}

// BreakPane gives p a tab of its own, "tab-<native>".
func (f *Fake) BreakPane(p *term.Pane) error {
	f.Events = append(f.Events, Event{Kind: "break", Pane: p.ID})
	f.find(p.ID).Tab = "tab-" + p.Native
	return nil
}

// SwapPanes trades the tabs and list positions of two panes.
func (f *Fake) SwapPanes(a, b *term.Pane) error {
	f.Events = append(f.Events, Event{Kind: "swap", Pane: a.ID, Text: b.ID})
	i, j := -1, -1
	for k, p := range f.Panes {
		switch p.ID {
		case a.ID:
			i = k
		case b.ID:
			j = k
		}
	}
	f.Panes[i].Tab, f.Panes[j].Tab = f.Panes[j].Tab, f.Panes[i].Tab
	f.Panes[i], f.Panes[j] = f.Panes[j], f.Panes[i]
	return nil
}

// Arrange records "arrange" on the tab, with "<layout>|<main ID>" as text, and remembers the layout.
func (f *Fake) Arrange(tab, layout string, main *term.Pane) error {
	if f.TabLayouts == nil {
		f.TabLayouts = map[string]string{}
	}
	if f.TabExpanded == nil {
		f.TabExpanded = map[string]string{}
	}
	f.TabLayouts[tab] = layout
	id := ""
	native := ""
	if main != nil {
		id = main.ID
		native = main.Native
	}
	switch layout {
	case "lens", "focus-left", "focus-wrap":
		f.TabExpanded[tab] = native
	default:
		delete(f.TabExpanded, tab)
	}
	f.Events = append(f.Events, Event{Kind: "arrange", Pane: tab, Text: layout + "|" + id})
	return nil
}

// ArrangeOrdered records "arrange-ordered" with "<layout>|<id1>,<id2>,..." and updates TabLayouts.
func (f *Fake) ArrangeOrdered(tab, layout string, order []*term.Pane) error {
	if f.TabLayouts == nil {
		f.TabLayouts = map[string]string{}
	}
	if f.TabExpanded == nil {
		f.TabExpanded = map[string]string{}
	}
	f.TabLayouts[tab] = layout
	ids := make([]string, len(order))
	for i, p := range order {
		ids[i] = p.ID
	}
	switch layout {
	case "lens", "focus-left", "focus-wrap":
		if len(order) > 0 {
			f.TabExpanded[tab] = order[0].Native
		}
	default:
		delete(f.TabExpanded, tab)
	}
	f.Events = append(f.Events, Event{Kind: "arrange-ordered", Pane: tab, Text: layout + "|" + strings.Join(ids, ",")})
	return nil
}

// Basic hides every optional interface of a backend (Mover, Swapper, Anchored, ...), as a backend
// that implements only term.Backend.
type Basic struct{ term.Backend }

// Stream is a fake term.StatusStreamer, to embed beside a Fake: Push sends a status, End ends the
// stream as a Rex server that goes away. Both return only after the reader has handled what they sent:
// the reader calls Handled after each event (the harness's streamHandled test hook), and Push and End
// wait for that call. Opens counts StreamStatus calls; Fail makes them fail.
type Stream struct {
	mu     sync.Mutex
	Opens  int
	Fail   error
	Covers func(*term.Pane) bool // the panes the stream reports (term.StreamCoverage); nil: all
	ch     chan term.StatusEvent
	once   sync.Once
	ack    chan struct{}
	dmu    sync.Mutex      // guards done apart from mu, which Push holds while it waits
	done   <-chan struct{} // the open stream's ctx.Done
}

// closed is the open stream's done channel (nil before the first open).
func (s *Stream) closed() <-chan struct{} {
	s.dmu.Lock()
	defer s.dmu.Unlock()
	return s.done
}

// StreamCovers makes the fake stream a term.StreamCoverage.
func (s *Stream) StreamCovers(p *term.Pane) bool { return s.Covers == nil || s.Covers(p) }

func (s *Stream) acks() chan struct{} {
	s.once.Do(func() { s.ack = make(chan struct{}) })
	return s.ack
}

// Handled is called by the reader once it has handled an event: Push and End wait for it. After the
// stream ended nobody waits, and it returns.
func (s *Stream) Handled(term.StatusEvent) {
	select {
	case s.acks() <- struct{}{}:
	case <-s.closed():
	}
}

func (s *Stream) StreamStatus(ctx context.Context) (<-chan term.StatusEvent, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.Opens++
	if s.Fail != nil {
		return nil, s.Fail
	}
	ch := make(chan term.StatusEvent)
	s.ch = ch
	s.dmu.Lock()
	s.done = ctx.Done()
	s.dmu.Unlock()
	go func() {
		<-ctx.Done()
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.ch == ch {
			close(ch)
			s.ch = nil
		}
	}()
	return ch, nil
}

// send gives ev to the reader and waits until the reader has handled it. When the stream's context
// ends meanwhile, it gives up and returns: the stream is closing. A reader of an open stream that never
// calls Handled is a test that forgot to wire it: fail loudly rather than hang.
func (s *Stream) send(ev term.StatusEvent) {
	done := s.closed()
	select {
	case s.ch <- ev:
	case <-done:
		return
	}
	select {
	case <-s.acks():
	case <-done:
	case <-time.After(10 * time.Second):
		panic("termtest.Stream: the reader did not call Handled within 10s; wire Stream.Handled into the reader")
	}
}

// Push reports a pane's status on the open stream (a zero status: none). No stream open: nothing.
func (s *Stream) Push(pane string, st term.ProgramStatus) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ch != nil {
		s.send(term.StatusEvent{PaneID: pane, Status: st})
	}
}

// End ends the open stream, with err as its last event when given.
func (s *Stream) End(err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ch == nil {
		return
	}
	if err != nil {
		s.send(term.StatusEvent{Err: err})
	}
	close(s.ch)
	s.ch = nil
}

// Up says a stream is open.
func (s *Stream) Up() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.ch != nil
}

// FocusedPane reports Focused.
func (f *Fake) FocusedPane() (string, error) {
	if f.Focused == "" {
		return "", term.BackendErr("no pane has focus")
	}
	return f.Focused, nil
}

// FocusPane records "focus" and makes p the focused pane.
func (f *Fake) FocusPane(p *term.Pane) error {
	f.Events = append(f.Events, Event{Kind: "focus", Pane: p.ID})
	f.Focused = p.Native
	return nil
}

// CurrentLayout reports the layout Arrange last applied to tab.
func (f *Fake) CurrentLayout(tab string) (string, error) { return f.TabLayouts[tab], nil }

// ExpandState reports the expanded mode and native pane ID for tab.
func (f *Fake) ExpandState(tab string) (string, string, error) {
	mode := f.TabLayouts[tab]
	switch mode {
	case "lens", "focus-left", "focus-wrap":
		return mode, f.TabExpanded[tab], nil
	}
	return "", "", nil
}
