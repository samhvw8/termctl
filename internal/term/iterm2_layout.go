package term

import (
	"math"

	api "github.com/samhvw8/termctl/internal/iterm2api"
	"google.golang.org/protobuf/proto"
)

// evenTree returns a copy of a tab's split tree with even grid sizes: panes side by side share the
// width in proportion to how many columns each holds, and panes stacked share the height in
// proportion to how many rows each holds. So [a | b/c] gives a and the b/c column half the width
// each, and b and c half the height each. The totals stay as they are, so the window keeps its size.
// It returns nil when a pane has no grid size (a buried session), since nothing can be shared then.
func evenTree(root *api.SplitTreeNode) *api.SplitTreeNode {
	w, h, ok := treeSize(root)
	if !ok {
		return nil
	}
	out := proto.Clone(root).(*api.SplitTreeNode)
	share(out, w, h)
	return out
}

// treeSize is the node's size in cells: side-by-side children add their widths, stacked children
// add their heights.
func treeSize(n *api.SplitTreeNode) (w, h int, ok bool) {
	for i, l := range n.GetLinks() {
		var cw, ch int
		if s := l.GetSession(); s != nil {
			g := s.GetGridSize()
			if g == nil || g.GetWidth() <= 0 || g.GetHeight() <= 0 {
				return 0, 0, false
			}
			cw, ch = int(g.GetWidth()), int(g.GetHeight())
		} else if l.GetNode() != nil {
			if cw, ch, ok = treeSize(l.GetNode()); !ok {
				return 0, 0, false
			}
		}
		switch {
		case n.GetVertical():
			w += cw
			if i == 0 || ch > h {
				h = ch
			}
		default:
			h += ch
			if i == 0 || cw > w {
				w = cw
			}
		}
	}
	return w, h, true
}

// span is how many panes a link holds across (cols) or down (rows).
func span(l *api.SplitTreeNode_SplitTreeLink, cols bool) int {
	n := l.GetNode()
	if n == nil {
		return 1
	}
	total := 0
	for _, c := range n.GetLinks() {
		s := span(c, cols)
		if n.GetVertical() == cols {
			total += s // children laid out along this axis add up
		} else if s > total {
			total = s
		}
	}
	return total
}

// share sets the grid sizes under n so that it fills w x h cells.
func share(n *api.SplitTreeNode, w, h int) {
	links := n.GetLinks()
	cols := n.GetVertical()
	total := h
	if cols {
		total = w
	}
	sum := 0
	for _, l := range links {
		sum += span(l, cols)
	}
	cum := 0
	for _, l := range links {
		start := total * cum / sum
		cum += span(l, cols)
		size := total*cum/sum - start // cumulative rounding: the sizes add up to total exactly
		cw, ch := w, size
		if cols {
			cw, ch = size, h
		}
		setLinkSize(l, cw, ch, share)
	}
}

func setLinkSize(l *api.SplitTreeNode_SplitTreeLink, w, h int, recurse func(*api.SplitTreeNode, int, int)) {
	if s := l.GetSession(); s != nil {
		s.GridSize = &api.Size{Width: proto.Int32(int32(w)), Height: proto.Int32(int32(h))}
	} else if c := l.GetNode(); c != nil {
		recurse(c, w, h)
	}
}

// gridDims picks (cols, rows) for n panes inside a w x h cell region, balancing the 2:1 cell
// aspect ratio, avoiding empty grid slots, and keeping panes readable (>= 50 cols, >= 12 rows).
func gridDims(n, w, h int) (cols, rows int) {
	if n <= 1 {
		return 1, 1
	}
	if w <= 0 || h <= 0 {
		w, h = 240, 60
	}
	bestCols, bestRows := n, 1
	bestScore := math.Inf(1)
	for c := 1; c <= n; c++ {
		r := (n + c - 1) / c
		if (c-1)*r >= n {
			continue
		}
		pw := float64(w) / float64(c)
		ph := float64(h) / float64(r)
		ar := pw / (2.0 * ph)
		score := math.Abs(math.Log(ar / 1.15))
		score += float64(c*r-n) / float64(n) * 0.35
		if pw < 50 {
			score += 1.5 + (50-pw)/50
		}
		if ph < 12 {
			score += 1.5 + (12-ph)/12
		}
		if score < bestScore {
			bestScore = score
			bestCols, bestRows = c, r
		}
	}
	return bestCols, bestRows
}

func minPaneUnit(cols bool, total, otherSpan int) int {
	if otherSpan <= 0 {
		return 0
	}
	u := 6
	if cols {
		u = 16
	}
	if total-otherSpan*u < 2 {
		u = 2
	}
	if total-otherSpan*u < 2 {
		u = 1
	}
	if total-otherSpan*u < 1 {
		return 0
	}
	return u
}

func shareRemainder(links []*api.SplitTreeNode_SplitTreeLink, cols bool, w, h, rem, otherSpan int) {
	if otherSpan <= 0 || len(links) == 0 {
		return
	}
	cum := 0
	for _, l := range links {
		start := rem * cum / otherSpan
		cum += span(l, cols)
		size := rem*cum/otherSpan - start
		cw, ch := w, size
		if cols {
			cw, ch = size, h
		}
		setLinkSize(l, cw, ch, share)
	}
}

// weightedMainTree clones root and gives its first child mainRatio of the root axis while keeping
// the rest readable and preserving exact total w x h.
func weightedMainTree(root *api.SplitTreeNode, mainRatio float64) *api.SplitTreeNode {
	w, h, ok := treeSize(root)
	if !ok {
		return nil
	}
	out := proto.Clone(root).(*api.SplitTreeNode)
	links := out.GetLinks()
	if len(links) < 2 {
		share(out, w, h)
		return out
	}
	cols := out.GetVertical()
	total := h
	if cols {
		total = w
	}
	otherSpan := 0
	for _, l := range links[1:] {
		otherSpan += span(l, cols)
	}
	minUnit := minPaneUnit(cols, total, otherSpan)
	size0 := int(math.Round(float64(total) * mainRatio))
	maxSize0 := total - otherSpan*minUnit
	if size0 > maxSize0 {
		size0 = maxSize0
	}
	if size0 < 2 && total >= 4 {
		size0 = 2
	}
	if size0 < 1 {
		size0 = 1
	}
	cw0, ch0 := w, size0
	if cols {
		cw0, ch0 = size0, h
	}
	setLinkSize(links[0], cw0, ch0, share)
	shareRemainder(links[1:], cols, w, h, total-size0, otherSpan)
	return out
}

// focusWrapTree sizes an L-wrap split tree: top gets ~70% height (hero ~65% width + right rail)
// and bottom gets the remaining ~30% height. Falls back to weightedMainTree for 2 side-by-side panes.
func focusWrapTree(root *api.SplitTreeNode) *api.SplitTreeNode {
	w, h, ok := treeSize(root)
	if !ok {
		return nil
	}
	out := proto.Clone(root).(*api.SplitTreeNode)
	links := out.GetLinks()
	if len(links) == 2 && out.GetVertical() {
		return weightedMainTree(root, 0.62)
	}
	if len(links) != 2 || out.GetVertical() {
		share(out, w, h)
		return out
	}
	bottomSpan := span(links[1], false)
	minBottom := 8 * bottomSpan
	if h-minBottom < 2 {
		minBottom = 2 * bottomSpan
	}
	if h-minBottom < 2 {
		minBottom = bottomSpan
	}
	topH := int(math.Round(float64(h) * 0.70))
	if topH > h-minBottom {
		topH = h - minBottom
	}
	if topH < 2 && h >= 4 {
		topH = 2
	}
	botH := h - topH
	setLinkSize(links[1], w, botH, share)
	if top := links[0].GetNode(); top != nil && top.GetVertical() && len(top.GetLinks()) == 2 {
		tLinks := top.GetLinks()
		rightSpan := span(tLinks[1], true)
		minRight := 20 * rightSpan
		if w-minRight < 2 {
			minRight = 2 * rightSpan
		}
		if w-minRight < 2 {
			minRight = rightSpan
		}
		heroW := int(math.Round(float64(w) * 0.65))
		if heroW > w-minRight {
			heroW = w - minRight
		}
		if heroW < 2 && w >= 4 {
			heroW = 2
		}
		rightW := w - heroW
		setLinkSize(tLinks[0], heroW, topH, share)
		setLinkSize(tLinks[1], rightW, topH, share)
	} else {
		setLinkSize(links[0], w, topH, share)
	}
	return out
}

func linkHasSession(l *api.SplitTreeNode_SplitTreeLink, id string) bool {
	if s := l.GetSession(); s != nil {
		return s.GetUniqueIdentifier() == id
	}
	if c := l.GetNode(); c != nil {
		for _, k := range c.GetLinks() {
			if linkHasSession(k, id) {
				return true
			}
		}
	}
	return false
}

// lensTree keeps root's exact split topology and expands targetID in place (~58% width, ~64%
// height along each ancestor split) while keeping every other pane visible and total w x h exact.
func lensTree(root *api.SplitTreeNode, targetID string) *api.SplitTreeNode {
	w, h, ok := treeSize(root)
	if !ok {
		return nil
	}
	out := proto.Clone(root).(*api.SplitTreeNode)
	shareLens(out, targetID, w, h)
	return out
}

func shareLens(n *api.SplitTreeNode, targetID string, w, h int) {
	links := n.GetLinks()
	if len(links) == 0 {
		return
	}
	targetIdx := -1
	for i, l := range links {
		if linkHasSession(l, targetID) {
			targetIdx = i
			break
		}
	}
	if targetIdx < 0 {
		share(n, w, h)
		return
	}
	if len(links) == 1 {
		setLinkSize(links[0], w, h, func(c *api.SplitTreeNode, cw, ch int) {
			shareLens(c, targetID, cw, ch)
		})
		return
	}
	cols := n.GetVertical()
	total, boost := h, 0.64
	if cols {
		total, boost = w, 0.58
	}
	targetSpan := span(links[targetIdx], cols)
	otherSpan := 0
	for i, l := range links {
		if i != targetIdx {
			otherSpan += span(l, cols)
		}
	}
	evenSize := total * targetSpan / (targetSpan + otherSpan)
	targetSize := int(math.Round(float64(total) * boost))
	if targetSize < evenSize {
		targetSize = evenSize
	}
	minUnit := minPaneUnit(cols, total, otherSpan)
	maxTarget := total - otherSpan*minUnit
	if targetSize > maxTarget {
		targetSize = maxTarget
	}
	if targetSize < evenSize && evenSize <= maxTarget {
		targetSize = evenSize
	}
	if targetSize < 1 {
		targetSize = 1
	}
	rem := total - targetSize
	cum := 0
	for i, l := range links {
		var size int
		if i == targetIdx {
			size = targetSize
		} else {
			start := rem * cum / otherSpan
			cum += span(l, cols)
			size = rem*cum/otherSpan - start
		}
		cw, ch := w, size
		if cols {
			cw, ch = size, h
		}
		if i == targetIdx {
			setLinkSize(l, cw, ch, func(c *api.SplitTreeNode, sw, sh int) {
				shareLens(c, targetID, sw, sh)
			})
		} else {
			setLinkSize(l, cw, ch, share)
		}
	}
}

// lensExpandedSession returns the session ID that currently occupies >= 1.15x its baseline area
// (comparing against baseline if non-nil, else evenTree(root)), or "" when none is expanded.
func lensExpandedSession(root, baseline *api.SplitTreeNode) string {
	if baseline == nil {
		baseline = evenTree(root)
	}
	if baseline == nil {
		return ""
	}
	baseAreas := map[string]int{}
	walkSplit(baseline, func(s *api.SessionSummary) {
		g := s.GetGridSize()
		if g != nil {
			baseAreas[s.GetUniqueIdentifier()] = int(g.GetWidth()) * int(g.GetHeight())
		}
	})
	bestID := ""
	bestRatio := 0.0
	walkSplit(root, func(s *api.SessionSummary) {
		id := s.GetUniqueIdentifier()
		g := s.GetGridSize()
		base := baseAreas[id]
		if g == nil || base <= 0 {
			return
		}
		ratio := float64(int(g.GetWidth())*int(g.GetHeight())) / float64(base)
		if ratio > bestRatio {
			bestRatio = ratio
			bestID = id
		}
	})
	if bestRatio >= 1.15 {
		return bestID
	}
	return ""
}
