package term

import "sort"

// Focus: the pane the person looks at. A hotkey runs a command outside any pane, so "self" names
// nothing there; the tab target "active" names the tab in front instead. Focus only picks a tab and
// a main pane to lay out. Nothing is ever typed into a pane found by focus.

// Focuser reads and moves the focus of a backend.
type Focuser interface {
	// FocusedPane returns the native ID of the pane in front: the active pane of the selected tab
	// of the focused window (iTerm2), or of the current client (tmux).
	FocusedPane() (string, error)
	// FocusPane brings p to the front: its tab selected, the pane active.
	FocusPane(p *Pane) error
}

// ActiveTab is the tab target for the tab in front.
const ActiveTab = "active"

// ActivePane returns the pane in front, as listed in panes.
func ActivePane(b Backend, panes []*Pane) (*Pane, error) {
	f, ok := b.(Focuser)
	if !ok {
		return nil, notSupported(b, "find the focused pane")
	}
	native, err := f.FocusedPane()
	if err != nil {
		return nil, err
	}
	for _, p := range panes {
		if p.Native == native {
			return p, nil
		}
	}
	return nil, BackendErr("the focused pane %s is not listed; check ls", native)
}

// Focus brings p to the front.
func Focus(b Backend, p *Pane) error {
	f, ok := b.(Focuser)
	if !ok {
		return notSupported(b, "focus a pane")
	}
	return f.FocusPane(p)
}

// NextPane returns the pane after cur, in a fixed order of the tab (by ID, so a layout change does
// not reorder it), that wants is true for; when none is, the pane right after cur. in holds cur and
// at least one more pane. wants is called in order and stops at the first true.
func NextPane(in []*Pane, cur *Pane, wants func(*Pane) bool) *Pane {
	order := append([]*Pane(nil), in...)
	sort.SliceStable(order, func(i, j int) bool {
		a, b := order[i].ID, order[j].ID
		if len(a) != len(b) {
			return len(a) < len(b) // tmux:%9 before tmux:%10
		}
		return a < b
	})
	at := 0
	for i, p := range order {
		if p.ID == cur.ID {
			at = i
		}
	}
	for k := 1; k < len(order); k++ {
		if p := order[(at+k)%len(order)]; wants != nil && wants(p) {
			return p
		}
	}
	return order[(at+1)%len(order)]
}

// LayoutReader tells which layout a tab has now, "" when it is none of Layouts.
type LayoutReader interface {
	CurrentLayout(tab string) (string, error)
}

// NextLayoutName is the --layout value that steps to the next layout of the cycle.
const NextLayoutName = "next"

// CycleLayouts is the order the next layout steps through. A tab of two panes skips tiled and
// focus-wrap, which would only repeat earlier shapes there.
var CycleLayouts = []string{"main-top", "main-left", "tiled", "focus-left", "focus-wrap"}

// NextLayout returns the layout after cur for a tab of n panes. rows and columns count as main-top
// and main-left, which they equal with two panes; anything else starts the cycle.
func NextLayout(cur string, n int) string {
	cycle := CycleLayouts
	if n <= 2 {
		cycle = []string{"main-top", "main-left", "focus-left"}
	}
	switch cur {
	case "rows":
		cur = "main-top"
	case "columns":
		cur = "main-left"
	}
	for i, l := range cycle {
		if l == cur {
			return cycle[(i+1)%len(cycle)]
		}
	}
	return cycle[0]
}
