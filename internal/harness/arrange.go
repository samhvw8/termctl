package harness

import (
	"sort"

	"github.com/samhvw8/termctl/internal/term"
)

// Moving and arranging panes for harness-ops. The mechanism is Layer 1 (term.Move, term.Swap,
// term.Arrange); this adds the caller's guards. A busy harness may be moved: its program keeps
// running. A moved pane keeps its ID, which term checks after every change, so its label, its task
// and its registry record stay valid: the registry stores pane IDs, never tabs.

// pickToMove resolves a pane the caller may move: exactly one match, and never the caller's own.
func (t *Tasks) pickToMove(panes []*term.Pane, target string) (*term.Pane, error) {
	p, err := term.Resolve(panes, target)
	if err != nil {
		return nil, err
	}
	if p.IsSelf || t.isSelf(p.ID) {
		return nil, term.TargetErr("refusing to move your own pane")
	}
	return p, nil
}

// selfTab turns "self" into the sender's tab, when the sender is a pane of this backend.
func (t *Tasks) selfTab(tab string) string {
	if (tab == "self" || tab == "") && t.Sender != nil && t.Sender.Backend == t.Backend.Name() {
		return "tab-of:" + t.Sender.ID
	}
	return tab
}

// MovePane moves the pane target resolves to into the tab named by to: a tab target or "new".
func (t *Tasks) MovePane(target, to string) (*term.Moved, error) {
	to = t.selfTab(to)
	panes, err := t.Backend.ListPanes()
	if err != nil {
		return nil, err
	}
	p, err := t.pickToMove(panes, target)
	if err != nil {
		return nil, err
	}
	return term.Move(t.Backend, panes, p, to)
}

// SwapPanes trades the places of two panes.
func (t *Tasks) SwapPanes(a, b string) ([]*term.Pane, error) {
	panes, err := t.Backend.ListPanes()
	if err != nil {
		return nil, err
	}
	x, err := t.pickToMove(panes, a)
	if err != nil {
		return nil, err
	}
	y, err := t.pickToMove(panes, b)
	if err != nil {
		return nil, err
	}
	return term.Swap(t.Backend, x, y)
}

// ArrangeTab lays out a tab again. It moves no pane out of its tab, so the caller's own tab is fine.
func (t *Tasks) ArrangeTab(tab, layout, main string) (*term.Arranged, error) {
	panes, err := t.Backend.ListPanes()
	if err != nil {
		return nil, err
	}
	return term.Arrange(t.Backend, panes, t.selfTab(tab), layout, main)
}

// ExpandTab expands the focused or named pane in a tab, or restores it.
func (t *Tasks) ExpandTab(tab, mode, main string) (*term.Arranged, error) {
	panes, err := t.Backend.ListPanes()
	if err != nil {
		return nil, err
	}
	return term.Expand(t.Backend, panes, t.selfTab(tab), mode, main)
}

// ArrangeTabPrioritized lays out a tab with panes ordered by rank (lower first, tie-broken by ID).
// For layouts with a main pane, main stays in slot 0 and the remaining panes follow by rank.
func (t *Tasks) ArrangeTabPrioritized(tab, layout, main string, rank func(*term.Pane) int) (*term.Arranged, error) {
	panes, err := t.Backend.ListPanes()
	if err != nil {
		return nil, err
	}
	tabTarget := t.selfTab(tab)
	if tabTarget == "" {
		tabTarget = "self"
	}
	var focused *term.Pane
	if tabTarget == term.ActiveTab {
		f, err := term.ActivePane(t.Backend, panes)
		if err != nil {
			return nil, err
		}
		focused, tabTarget = f, "tab-of:"+f.ID
	}
	resolvedTab, _, err := term.ResolveTab(panes, tabTarget)
	if err != nil {
		return nil, err
	}
	in := term.TabPanes(panes, resolvedTab)
	if layout == term.NextLayoutName {
		lr, ok := t.Backend.(term.LayoutReader)
		if !ok {
			return nil, term.BackendErr("not supported on %s: cannot read a tab's layout; nothing was changed", t.Backend.Name())
		}
		cur, err := lr.CurrentLayout(resolvedTab)
		if err != nil {
			return nil, err
		}
		layout = term.NextLayout(cur, len(in))
	}
	if err := term.CheckLayout(layout); err != nil {
		return nil, err
	}
	hasMain := layout == "main-left" || layout == "main-top" || layout == "lens" || layout == "focus-left" || layout == "focus-wrap"
	var mainPane *term.Pane
	switch {
	case main != "":
		if !hasMain {
			return nil, term.UsageErr("--main needs a main-left, main-top, lens, focus-left, or focus-wrap layout")
		}
		if mainPane, err = term.Resolve(panes, main); err != nil {
			return nil, err
		}
		if mainPane.Tab != resolvedTab {
			return nil, term.UsageErr("%s is not in tab %s", mainPane.Address(), resolvedTab)
		}
	case hasMain && focused != nil:
		mainPane = focused
	case hasMain:
		for _, p := range in {
			if p.IsSelf {
				mainPane = p
			}
		}
	}
	var rest []*term.Pane
	for _, p := range in {
		if mainPane != nil && p.ID == mainPane.ID {
			continue
		}
		rest = append(rest, p)
	}
	sort.SliceStable(rest, func(i, j int) bool {
		ri, rj := 0, 0
		if rank != nil {
			ri, rj = rank(rest[i]), rank(rest[j])
		}
		if ri != rj {
			return ri < rj
		}
		ai, aj := rest[i].ID, rest[j].ID
		if len(ai) != len(aj) {
			return len(ai) < len(aj)
		}
		return ai < aj
	})
	var order []*term.Pane
	if mainPane != nil {
		order = append(order, mainPane)
	}
	order = append(order, rest...)
	return term.ArrangeOrdered(t.Backend, panes, resolvedTab, layout, order)
}

// TaskOn names the open task a pane holds, or "".
func (t *Tasks) TaskOn(paneID string) string {
	d, err := t.Reg.Read()
	if err != nil {
		return ""
	}
	for _, j := range d.Jobs {
		if d.leaseOf(j).Pane == paneID && !settled(j.Status) && !j.Closed {
			return j.ID
		}
	}
	return ""
}

// Taken says what Take did: the pane it made main and focused, and the layout it applied.
type Taken struct {
	Arranged *term.Arranged
	Pane     *term.Pane // nil when the tab has one pane
	Waiting  bool       // the pane waits on a person; false: no pane did, so the next one was taken
}

// Take works on the tab in front: it picks the next pane after the focused one that waits on a
// person (waiting), else simply the next pane, lays the tab out with it as main, and focuses it.
// Pressed again, it moves on through the tab, so it also steps through the panes one by one.
func (t *Tasks) Take(layout string, waiting func(*term.Pane) bool) (*Taken, error) {
	panes, err := t.Backend.ListPanes()
	if err != nil {
		return nil, err
	}
	cur, err := term.ActivePane(t.Backend, panes)
	if err != nil {
		return nil, err
	}
	in := term.TabPanes(panes, cur.Tab)
	if len(in) < 2 {
		return &Taken{Arranged: &term.Arranged{Tab: cur.Tab, Panes: len(in)}}, nil
	}
	found := false
	next := term.NextPane(in, cur, func(p *term.Pane) bool {
		found = waiting != nil && waiting(p)
		return found
	})
	r, err := term.Arrange(t.Backend, panes, "tab-of:"+next.ID, layout, next.ID)
	if err != nil {
		return nil, err
	}
	if err := term.Focus(t.Backend, next); err != nil {
		return nil, err
	}
	return &Taken{Arranged: r, Pane: next, Waiting: found}, nil
}
