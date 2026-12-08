package term

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math"
	"os"

	api "github.com/samhvw8/termctl/internal/iterm2api"
	"google.golang.org/protobuf/proto"
)

// Moving and arranging iTerm2 sessions goes through iTerm2's built-in functions, the ones its Python
// API calls (App.async_move_session, Session.async_move_to_new_tab, App.async_apply_layout):
//
//   - iterm2.move_session (API 1.11) moves a live session to split another session, in any tab;
//   - iterm2.move_session_to_new_tab (API 1.13) moves one out into a new tab;
//   - iterm2.apply_layout (API 1.14) replaces the split tree of tabs with one that names the same
//     sessions, which swaps and re-lays out panes.
//
// All three move the session object itself, so its process, scrollback and variables (the label)
// stay. iTerm2 3.7.6 speaks API 1.21. SetTabLayoutRequest cannot do any of this: it changes sizes
// only and refuses a tree of another shape.

const itermMoveHint = "moving sessions needs iTerm2 3.7 or later"

// invokeApp calls a built-in function in the app context and returns its JSON result.
func (b *ITerm2Backend) invokeApp(name, invocation string) (string, error) {
	return b.invokeAppHint(name, invocation, itermMoveHint)
}

// invokeAppHint is invokeApp with the hint its error names.
func (b *ITerm2Backend) invokeAppHint(name, invocation, hint string) (string, error) {
	resp, err := b.call(&api.ClientOriginatedMessage{InvokeFunctionRequest: &api.InvokeFunctionRequest{
		Invocation: proto.String(invocation), App: &api.InvokeFunctionRequest_App{}, Timeout: proto.Float64(-1),
	}})
	if err != nil {
		return "", err
	}
	r := resp.GetInvokeFunctionResponse()
	if e := r.GetError(); e != nil {
		return "", BackendErr("iTerm2 %s: %s: %s (%s)", name, e.GetStatus(), e.GetErrorReason(), hint)
	}
	return r.GetSuccess().GetJsonResult(), nil
}

type itermTab struct {
	id, window string
	index      int // position in its window
	root       *api.SplitTreeNode
	hidden     []string
}

func (b *ITerm2Backend) tabs() ([]itermTab, error) {
	resp, err := b.call(&api.ClientOriginatedMessage{ListSessionsRequest: &api.ListSessionsRequest{}})
	if err != nil {
		return nil, err
	}
	return tabsOf(resp.GetListSessionsResponse()), nil
}

func tabsOf(r *api.ListSessionsResponse) []itermTab {
	var out []itermTab
	for _, w := range r.GetWindows() {
		for i, t := range w.GetTabs() {
			tab := itermTab{id: t.GetTabId(), window: w.GetWindowId(), index: i, root: t.GetRoot()}
			for _, s := range t.GetMinimizedSessions() {
				tab.hidden = append(tab.hidden, s.GetUniqueIdentifier())
			}
			out = append(out, tab)
		}
	}
	return out
}

// maximizedErr refuses to move, swap or lay out panes in a tab while one of its panes is maximized
// (View > Maximize Active Pane): iTerm2's split tree then holds only the maximized pane, so a layout
// built from it would drop the hidden ones. Nothing has changed when it refuses.
func maximizedErr(t *itermTab) *Error {
	if t != nil && len(t.hidden) > 0 {
		return TargetErr("tab %s has a maximized pane, with %d more hidden behind it; restore it first (View > Maximize Active Pane, Shift-Cmd-Return)", t.id, len(t.hidden))
	}
	return nil
}

// sessionIDs lists the sessions of a split tree in iTerm2's order: left to right, top to bottom.
func sessionIDs(root *api.SplitTreeNode) []string {
	var ids []string
	walkSplit(root, func(s *api.SessionSummary) { ids = append(ids, s.GetUniqueIdentifier()) })
	return ids
}

func tabOf(tabs []itermTab, session string) *itermTab {
	for i := range tabs {
		for _, id := range append(sessionIDs(tabs[i].root), tabs[i].hidden...) {
			if id == session {
				return &tabs[i]
			}
		}
	}
	return nil
}

func tabByID(tabs []itermTab, tab string) *itermTab {
	for i := range tabs {
		if tabs[i].id == tab {
			return &tabs[i]
		}
	}
	return nil
}

// MovePane splits anchor with p, then evens out anchor's tab. iTerm2 reports success even when it
// did nothing (a locked layout or session, no room to split), so the result is checked.
func (b *ITerm2Backend) MovePane(p, anchor *Pane) error {
	tabs, err := b.tabs()
	if err != nil {
		return err
	}
	for _, s := range []string{p.Native, anchor.Native} {
		if err := maximizedErr(tabOf(tabs, s)); err != nil {
			return err
		}
	}
	inv := fmt.Sprintf("iterm2.move_session(session: %s, destination: %s, vertical: %t, before: false)",
		jsonValue(p.Native), jsonValue(anchor.Native), SideBySide(anchor.Width, anchor.Height))
	if _, err := b.invokeApp("move_session", inv); err != nil {
		return err
	}
	if tabs, err = b.tabs(); err != nil {
		return err
	}
	now, dest := tabOf(tabs, p.Native), tabOf(tabs, anchor.Native)
	if now == nil {
		return BackendErr("iTerm2 lists no session %s after the move; check ls", p.Native)
	}
	if dest == nil || now.id != dest.id {
		return BackendErr("iTerm2 did not move %s: its window's layout or the session may be locked, or %s has no room to split", p.Native, anchor.Native)
	}
	if err := b.evenTab(dest.id); err != nil { // cosmetic: the pane moved, so warn and go on
		fmt.Fprintf(os.Stderr, "warning: even out the tab: %v\n", err)
	}
	return nil
}

// BreakPane moves p into a new tab right after its tab, in the same window.
func (b *ITerm2Backend) BreakPane(p *Pane) error {
	tabs, err := b.tabs()
	if err != nil {
		return err
	}
	from := tabOf(tabs, p.Native)
	if from == nil {
		return TargetErr("iTerm2 has no session %s in a tab", p.Native)
	}
	if err := maximizedErr(from); err != nil {
		return err
	}
	inv := fmt.Sprintf("iterm2.move_session_to_new_tab(session: %s, window_id: %s, tab_index: %d)",
		jsonValue(p.Native), jsonValue(from.window), from.index+1)
	if _, err := b.invokeApp("move_session_to_new_tab", inv); err != nil {
		return err
	}
	if tabs, err = b.tabs(); err != nil {
		return err
	}
	now := tabOf(tabs, p.Native)
	if now == nil || now.id == from.id || len(sessionIDs(now.root)) != 1 {
		return BackendErr("iTerm2 did not move %s to a new tab", p.Native)
	}
	return nil
}

// SwapPanes rebuilds the tab or tabs holding x and y with the two exchanged, then gives every
// place back its old size, so only the two sessions trade places.
func (b *ITerm2Backend) SwapPanes(x, y *Pane) error {
	tabs, err := b.tabs()
	if err != nil {
		return err
	}
	tx, ty := tabOf(tabs, x.Native), tabOf(tabs, y.Native)
	if tx == nil || ty == nil {
		return TargetErr("iTerm2 has no session %s or %s in a tab", x.Native, y.Native)
	}
	for _, t := range []*itermTab{tx, ty} {
		if err := maximizedErr(t); err != nil {
			return err
		}
	}
	type planned struct {
		tab  string
		root *api.SplitTreeNode
	}
	plan := []planned{{tx.id, swapSessions(tx.root, x.Native, y.Native)}}
	if ty.id != tx.id {
		plan = append(plan, planned{ty.id, swapSessions(ty.root, x.Native, y.Native)})
	}
	var specTabs []any
	for _, p := range plan {
		specTabs = append(specTabs, map[string]any{"tab_id": p.tab, "root": layoutSpec(p.root)})
	}
	if err := b.applyLayout(map[string]any{"tabs": specTabs}); err != nil {
		return err
	}
	if tabs, err = b.tabs(); err != nil {
		return err
	}
	for _, p := range plan {
		t := tabByID(tabs, p.tab)
		if t == nil || fmt.Sprint(sessionIDs(t.root)) != fmt.Sprint(sessionIDs(p.root)) {
			return BackendErr("iTerm2 did not swap %s and %s", x.Native, y.Native)
		}
		if err := b.setLayout(p.tab, p.root); err != nil { // cosmetic: the swap happened
			fmt.Fprintf(os.Stderr, "warning: keep the pane sizes: %v\n", err)
		}
	}
	return nil
}

// Arrange lays out a tab again. even keeps the split tree and evens the sizes, as after a spawn;
// lens expands main in place without changing the split tree; the other layouts build a new tree
// from the tab's sessions, main first, then apply layout-specific sizes.
func (b *ITerm2Backend) Arrange(tab, layout string, main *Pane) error {
	if err := CheckLayout(layout); err != nil {
		return err
	}
	if layout == "even" {
		return b.evenTab(tab)
	}
	tabs, err := b.tabs()
	if err != nil {
		return err
	}
	t := tabByID(tabs, tab)
	if t == nil {
		return TargetErr("iTerm2 has no tab %s", tab)
	}
	if err := maximizedErr(t); err != nil {
		return err
	}
	ids := sessionIDs(t.root)
	if main != nil {
		ordered := []string{main.Native}
		for _, id := range ids {
			if id != main.Native {
				ordered = append(ordered, id)
			}
		}
		ids = ordered
	}
	return b.arrangeWithIDs(tab, layout, ids, t)
}

// ArrangeOrdered lays out a tab in the caller-given pane order.
func (b *ITerm2Backend) ArrangeOrdered(tab, layout string, order []*Pane) error {
	if err := CheckLayout(layout); err != nil {
		return err
	}
	if layout == "even" {
		return b.evenTab(tab)
	}
	tabs, err := b.tabs()
	if err != nil {
		return err
	}
	t := tabByID(tabs, tab)
	if t == nil {
		return TargetErr("iTerm2 has no tab %s", tab)
	}
	if err := maximizedErr(t); err != nil {
		return err
	}
	present := map[string]bool{}
	existing := sessionIDs(t.root)
	for _, id := range existing {
		present[id] = true
	}
	seen := map[string]bool{}
	var ids []string
	for _, p := range order {
		if present[p.Native] && !seen[p.Native] {
			seen[p.Native] = true
			ids = append(ids, p.Native)
		}
	}
	for _, id := range existing {
		if !seen[id] {
			ids = append(ids, id)
		}
	}
	return b.arrangeWithIDs(tab, layout, ids, t)
}

func (b *ITerm2Backend) arrangeWithIDs(tab, layout string, ids []string, t *itermTab) error {
	if len(ids) == 0 {
		return nil
	}
	if layout == "lens" {
		root := lensTree(t.root, ids[0])
		if root == nil {
			return nil
		}
		return b.setLayout(tab, root)
	}
	w, h, _ := treeSize(t.root)
	if err := b.applyLayout(map[string]any{"tabs": []any{map[string]any{"tab_id": tab, "root": layoutTreeSized(layout, ids, w, h)}}}); err != nil {
		return err
	}
	tabs, err := b.tabs()
	if err != nil {
		return BackendErr("laid out tab %s as %s, but could not read back sizes: %v", tab, layout, err)
	}
	updated := tabByID(tabs, tab)
	if updated == nil {
		return BackendErr("laid out tab %s as %s, but tab vanished", tab, layout)
	}
	if err := maximizedErr(updated); err != nil {
		return err
	}
	var sized *api.SplitTreeNode
	switch layout {
	case "main-left":
		ratio := 0.45
		if len(ids) == 2 {
			ratio = 0.50
		}
		sized = weightedMainTree(updated.root, ratio)
	case "main-top":
		sized = weightedMainTree(updated.root, 0.50)
	case "focus-left":
		sized = weightedMainTree(updated.root, 0.62)
	case "focus-wrap":
		sized = focusWrapTree(updated.root)
	default:
		sized = evenTree(updated.root)
	}
	if sized == nil {
		return nil
	}
	if err := b.setLayout(tab, sized); err != nil {
		return BackendErr("laid out tab %s as %s, but could not size the panes: %v", tab, layout, err)
	}
	return nil
}

func (b *ITerm2Backend) applyLayout(spec map[string]any) error {
	data, err := json.Marshal(spec)
	if err != nil {
		return BackendErr("iTerm2 apply_layout: %v", err)
	}
	// Base64, as the Python API sends it: iTerm2's expression parser does not decode \" in a string.
	inv := fmt.Sprintf("iterm2.apply_layout(spec_json_b64: %s)", jsonValue(base64.StdEncoding.EncodeToString(data)))
	_, err = b.invokeApp("apply_layout", inv)
	return err
}

func (b *ITerm2Backend) setLayout(tab string, root *api.SplitTreeNode) error {
	r, err := b.call(&api.ClientOriginatedMessage{SetTabLayoutRequest: &api.SetTabLayoutRequest{Root: root, TabId: proto.String(tab)}})
	if err != nil {
		return err
	}
	if st := r.GetSetTabLayoutResponse().GetStatus(); st != api.SetTabLayoutResponse_OK {
		return BackendErr("iTerm2 tab layout: %s", st)
	}
	return nil
}

// swapSessions returns a copy of a split tree with sessions x and y exchanged. Sizes stay with
// the places, so a later SetTabLayoutRequest with this tree keeps every pane's size.
func swapSessions(root *api.SplitTreeNode, x, y string) *api.SplitTreeNode {
	out := proto.Clone(root).(*api.SplitTreeNode)
	walkSplit(out, func(s *api.SessionSummary) {
		switch s.GetUniqueIdentifier() {
		case x:
			s.UniqueIdentifier = proto.String(y)
		case y:
			s.UniqueIdentifier = proto.String(x)
		}
	})
	return out
}

// layoutSpec turns a split tree into apply_layout's form. apply_layout refuses a splitter inside one
// of the same orientation and a splitter with one child, so those are flattened.
func layoutSpec(n *api.SplitTreeNode) map[string]any {
	var kids []any
	for _, l := range n.GetLinks() {
		if s := l.GetSession(); s != nil {
			kids = append(kids, specLeaf(s.GetUniqueIdentifier()))
		} else if c := l.GetNode(); c != nil {
			k := layoutSpec(c)
			if v, ok := k["vertical"].(bool); ok && v == n.GetVertical() {
				kids = append(kids, k["children"].([]any)...)
				continue
			}
			kids = append(kids, k)
		}
	}
	return splitter(n.GetVertical(), kids)
}

func specLeaf(id string) map[string]any { return map[string]any{"session_id": id} }

// splitter is a node of apply_layout's tree; vertical puts the children side by side. One child
// stands alone.
func splitter(vertical bool, kids []any) map[string]any {
	if len(kids) == 1 {
		return kids[0].(map[string]any)
	}
	return map[string]any{"vertical": vertical, "children": kids}
}

func leaves(ids []string) []any {
	out := make([]any, len(ids))
	for i, id := range ids {
		out[i] = specLeaf(id)
	}
	return out
}

// layoutTree builds the apply_layout tree of a layout using a default 240x60 aspect hint.
func layoutTree(layout string, ids []string) map[string]any {
	return layoutTreeSized(layout, ids, 0, 0)
}

func distributeGroups(rest []string, groups int, leafVertical bool) []any {
	if groups < 1 {
		groups = 1
	}
	if groups > len(rest) {
		groups = len(rest)
	}
	var strips []any
	for g, at := 0, 0; g < groups; g++ {
		n := (len(rest) - at + (groups - g) - 1) / (groups - g)
		strips = append(strips, splitter(leafVertical, leaves(rest[at:at+n])))
		at += n
	}
	return strips
}

// layoutTreeSized builds the apply_layout tree of a layout for a w x h tab, ids[0] being the main pane.
func layoutTreeSized(layout string, ids []string, w, h int) map[string]any {
	if len(ids) == 0 {
		return map[string]any{}
	}
	if len(ids) == 1 {
		return specLeaf(ids[0])
	}
	effW, effH := w, h
	if effW <= 0 || effH <= 0 {
		effW, effH = 240, 60
	}
	switch layout {
	case "columns":
		return splitter(true, leaves(ids))
	case "rows":
		return splitter(false, leaves(ids))
	case "main-left", "focus-left":
		rest := ids[1:]
		if len(rest) == 1 {
			return splitter(true, leaves(ids))
		}
		ratio := 0.45
		if layout == "focus-left" {
			ratio = 0.62
		}
		sideW := int(math.Round(float64(effW) * (1 - ratio)))
		groups, _ := gridDims(len(rest), sideW, effH)
		if maxG := len(rest) / 2; groups > maxG {
			groups = maxG
		}
		strips := distributeGroups(rest, groups, false)
		return splitter(true, append([]any{specLeaf(ids[0])}, strips...))
	case "main-top":
		rest := ids[1:]
		if len(rest) == 1 {
			return splitter(false, leaves(ids))
		}
		_, groups := gridDims(len(rest), effW, effH/2)
		if maxG := len(rest) / 2; groups > maxG {
			groups = maxG
		}
		strips := distributeGroups(rest, groups, true)
		return splitter(false, append([]any{specLeaf(ids[0])}, strips...))
	case "focus-wrap":
		if len(ids) == 2 {
			return splitter(true, leaves(ids))
		}
		rest := ids[1:]
		rightCount := len(rest) * 45 / 100
		if rightCount < 1 {
			rightCount = 1
		}
		if rightCount >= len(rest) {
			rightCount = len(rest) - 1
		}
		rightNode := splitter(false, leaves(rest[:rightCount]))
		topNode := splitter(true, []any{specLeaf(ids[0]), rightNode})
		bottomNode := splitter(true, leaves(rest[rightCount:]))
		return splitter(false, []any{topNode, bottomNode})
	}
	_, rows := gridDims(len(ids), effW, effH)
	if len(ids) >= 3 && rows < 2 {
		rows = 2
	}
	rowNodes := distributeGroups(ids, rows, true)
	return splitter(false, rowNodes)
}

// CurrentLayout reads which layout a tab has from its split tree: main-top, main-left, tiled,
// focus-left, focus-wrap, rows or columns, or "" for a shape none of them makes.
func (b *ITerm2Backend) CurrentLayout(tab string) (string, error) {
	tabs, err := b.tabs()
	if err != nil {
		return "", err
	}
	t := tabByID(tabs, tab)
	if t == nil {
		return "", TargetErr("iTerm2 has no tab %s", tab)
	}
	return detectLayoutWithSizes(t.root), nil
}

// ExpandState reports whether tab is currently in an expanded mode ("lens", "focus-left", or
// "focus-wrap") and which native session ID is expanded.
func (b *ITerm2Backend) ExpandState(tab string) (string, string, error) {
	tabs, err := b.tabs()
	if err != nil {
		return "", "", err
	}
	t := tabByID(tabs, tab)
	if t == nil {
		return "", "", TargetErr("iTerm2 has no tab %s", tab)
	}
	cur := detectLayoutWithSizes(t.root)
	switch cur {
	case "focus-left", "focus-wrap":
		ids := sessionIDs(t.root)
		if len(ids) > 0 {
			return cur, ids[0], nil
		}
		return cur, "", nil
	}
	var baseline *api.SplitTreeNode
	switch cur {
	case "main-left":
		ratio := 0.45
		if len(sessionIDs(t.root)) == 2 {
			ratio = 0.50
		}
		baseline = weightedMainTree(t.root, ratio)
	case "main-top":
		baseline = weightedMainTree(t.root, 0.50)
	}
	if id := lensExpandedSession(t.root, baseline); id != "" {
		return "lens", id, nil
	}
	return "", "", nil
}

func flattenTreeLinks(n *api.SplitTreeNode) (vertical bool, links []*api.SplitTreeNode_SplitTreeLink) {
	if n == nil {
		return false, nil
	}
	for len(n.GetLinks()) == 1 && n.GetLinks()[0].GetNode() != nil {
		n = n.GetLinks()[0].GetNode()
	}
	vertical = n.GetVertical()
	for _, l := range n.GetLinks() {
		if c := l.GetNode(); c != nil {
			cv, clinks := flattenTreeLinks(c)
			if cv == vertical {
				links = append(links, clinks...)
				continue
			}
		}
		links = append(links, l)
	}
	return vertical, links
}

func linkSize(l *api.SplitTreeNode_SplitTreeLink) (w, h int, ok bool) {
	if s := l.GetSession(); s != nil {
		g := s.GetGridSize()
		if g == nil || g.GetWidth() <= 0 || g.GetHeight() <= 0 {
			return 0, 0, false
		}
		return int(g.GetWidth()), int(g.GetHeight()), true
	}
	if c := l.GetNode(); c != nil {
		return treeSize(c)
	}
	return 0, 0, false
}

// detectLayoutWithSizes reads a tab's layout from its split tree and pane sizes, distinguishing
// focus-left from main-left/columns and focus-wrap from tiled/main-top.
func detectLayoutWithSizes(root *api.SplitTreeNode) string {
	if root == nil {
		return ""
	}
	vertical, kids := flattenTreeLinks(root)
	if len(kids) < 2 {
		return ""
	}
	totalW, totalH, sized := treeSize(root)
	isLeaf := func(l *api.SplitTreeNode_SplitTreeLink) bool { return l.GetSession() != nil }

	// Check focus-wrap: !vertical root of 2 kids where kids[0] is vertical [hero | rightRail].
	if !vertical && len(kids) == 2 && kids[0].GetNode() != nil {
		tv, tkids := flattenTreeLinks(kids[0].GetNode())
		if tv && len(tkids) == 2 && isLeaf(tkids[0]) {
			if sized {
				_, topH, okTop := linkSize(kids[0])
				heroW, _, okHero := linkSize(tkids[0])
				if okTop && okHero && totalW > 0 && totalH > 0 {
					topFrac := float64(topH) / float64(totalH)
					heroFrac := float64(heroW) / float64(totalW)
					if (topFrac >= 0.67 && heroFrac >= 0.62) || (!isLeaf(tkids[1]) && topFrac >= 0.60 && heroFrac >= 0.56) {
						return "focus-wrap"
					}
				}
			} else if !isLeaf(tkids[1]) {
				return "focus-wrap"
			}
		}
	}

	allLeaves, restNodes := true, true
	for i, k := range kids {
		if !isLeaf(k) {
			allLeaves = false
		} else if i > 0 {
			restNodes = false
		}
	}
	switch {
	case allLeaves && vertical:
		if len(kids) == 2 && sized && totalW > 0 {
			if w0, _, ok0 := linkSize(kids[0]); ok0 && float64(w0)/float64(totalW) >= 0.60 {
				return "focus-left"
			}
		}
		return "columns"
	case allLeaves:
		return "rows"
	case isLeaf(kids[0]) && restNodes && vertical:
		if sized && totalW > 0 {
			if w0, _, ok0 := linkSize(kids[0]); ok0 && float64(w0)/float64(totalW) >= 0.60 {
				return "focus-left"
			}
		}
		return "main-left"
	case isLeaf(kids[0]) && restNodes:
		return "main-top"
	case !vertical && !isLeaf(kids[0]):
		return "tiled"
	}
	return ""
}

// detectLayout names the layout of an apply_layout tree, as layoutTree builds them.
func detectLayout(n map[string]any) string {
	kids, _ := n["children"].([]any)
	if len(kids) < 2 {
		return ""
	}
	vertical, _ := n["vertical"].(bool)
	isLeaf := func(k any) bool { _, ok := k.(map[string]any)["session_id"]; return ok }
	if !vertical && len(kids) == 2 {
		if top, ok := kids[0].(map[string]any); ok {
			if tv, _ := top["vertical"].(bool); tv {
				if tkids, _ := top["children"].([]any); len(tkids) == 2 && isLeaf(tkids[0]) && !isLeaf(tkids[1]) {
					return "focus-wrap"
				}
			}
		}
	}
	allLeaves, restNodes := true, true
	for i, k := range kids {
		if !isLeaf(k) {
			allLeaves = false
		} else if i > 0 {
			restNodes = false
		}
	}
	switch {
	case allLeaves && vertical:
		return "columns"
	case allLeaves:
		return "rows"
	case isLeaf(kids[0]) && restNodes && vertical:
		return "main-left"
	case isLeaf(kids[0]) && restNodes:
		return "main-top"
	case !vertical && !isLeaf(kids[0]):
		return "tiled"
	}
	return ""
}
