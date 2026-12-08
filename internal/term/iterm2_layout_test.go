package term

import (
	"fmt"
	"strings"
	"testing"

	api "github.com/samhvw8/termctl/internal/iterm2api"
	"google.golang.org/protobuf/proto"
)

func leaf(id string, w, h int) *api.SplitTreeNode_SplitTreeLink {
	return &api.SplitTreeNode_SplitTreeLink{Session: &api.SessionSummary{
		UniqueIdentifier: proto.String(id),
		GridSize:         &api.Size{Width: proto.Int32(int32(w)), Height: proto.Int32(int32(h))},
	}}
}

func node(sideBySide bool, links ...*api.SplitTreeNode_SplitTreeLink) *api.SplitTreeNode {
	return &api.SplitTreeNode{Vertical: proto.Bool(sideBySide), Links: links}
}

func sub(n *api.SplitTreeNode) *api.SplitTreeNode_SplitTreeLink {
	return &api.SplitTreeNode_SplitTreeLink{Node: n}
}

// sizes lists every pane as id=WxH in tree order.
func sizes(n *api.SplitTreeNode) string {
	var out []string
	var walk func(*api.SplitTreeNode)
	walk = func(n *api.SplitTreeNode) {
		for _, l := range n.GetLinks() {
			if s := l.GetSession(); s != nil {
				out = append(out, fmt.Sprintf("%s=%dx%d", s.GetUniqueIdentifier(), s.GetGridSize().GetWidth(), s.GetGridSize().GetHeight()))
			} else {
				walk(l.GetNode())
			}
		}
	}
	walk(n)
	return strings.Join(out, " ")
}

func TestEvenTree(t *testing.T) {
	cases := []struct {
		name string
		root *api.SplitTreeNode
		want string
	}{
		{"two side by side", node(true, leaf("a", 150, 40), leaf("b", 100, 40)), "a=125x40 b=125x40"},
		{"rounding still adds up", node(true, leaf("a", 100, 40), leaf("b", 50, 40), leaf("c", 50, 40)), "a=66x40 b=67x40 c=67x40"},
		{"a pane and a column of two: half the width each",
			node(true, leaf("a", 200, 79), sub(node(false, leaf("b", 50, 20), leaf("c", 50, 59)))),
			"a=125x79 b=125x39 c=125x40"},
		{"columns of two and three rows",
			node(true, sub(node(false, leaf("a", 60, 30), leaf("b", 60, 50))), sub(node(false, leaf("c", 190, 10), leaf("d", 190, 10), leaf("e", 190, 60)))),
			"a=125x40 b=125x40 c=125x26 d=125x27 e=125x27"},
		{"a column of three beside one: shares by columns, not by pane count",
			node(true, leaf("a", 50, 60), sub(node(false, leaf("b", 150, 20), leaf("c", 150, 20), leaf("d", 150, 20)))),
			"a=100x60 b=100x20 c=100x20 d=100x20"},
	}
	for _, c := range cases {
		before := proto.Clone(c.root).(*api.SplitTreeNode)
		got := evenTree(c.root)
		if s := sizes(got); s != c.want {
			t.Errorf("%s: got %s, want %s", c.name, s, c.want)
		}
		w0, h0, _ := treeSize(before)
		w1, h1, _ := treeSize(got)
		if w0 != w1 || h0 != h1 {
			t.Errorf("%s: total %dx%d became %dx%d: the window would resize", c.name, w0, h0, w1, h1)
		}
		if !proto.Equal(c.root, before) {
			t.Errorf("%s: evenTree changed its input", c.name)
		}
		if got.GetVertical() != before.GetVertical() {
			t.Errorf("%s: the divider direction changed", c.name)
		}
	}
}

func TestEvenTreeSkipsABuriedSession(t *testing.T) {
	root := node(true, leaf("a", 100, 40), &api.SplitTreeNode_SplitTreeLink{Session: &api.SessionSummary{UniqueIdentifier: proto.String("b")}})
	if got := evenTree(root); got != nil {
		t.Fatalf("evenTree = %s, want nil for a pane with no grid size", sizes(got))
	}
}

func makeSplitTreeFromSpec(n map[string]any, totalW, totalH int) *api.SplitTreeNode {
	var conv func(map[string]any) *api.SplitTreeNode_SplitTreeLink
	conv = func(m map[string]any) *api.SplitTreeNode_SplitTreeLink {
		if id, ok := m["session_id"].(string); ok {
			return leaf(id, 10, 10)
		}
		v, _ := m["vertical"].(bool)
		var links []*api.SplitTreeNode_SplitTreeLink
		for _, k := range m["children"].([]any) {
			links = append(links, conv(k.(map[string]any)))
		}
		return sub(node(v, links...))
	}
	link := conv(n)
	var root *api.SplitTreeNode
	if link.GetNode() != nil {
		root = link.GetNode()
	} else {
		root = node(true, link)
	}
	share(root, totalW, totalH)
	return root
}

func assertTreeInvariant(t *testing.T, name string, before, got *api.SplitTreeNode) {
	t.Helper()
	if got == nil {
		t.Fatalf("%s: got nil tree", name)
	}
	w0, h0, ok0 := treeSize(before)
	w1, h1, ok1 := treeSize(got)
	if !ok0 || !ok1 || w0 != w1 || h0 != h1 {
		t.Fatalf("%s: total %dx%d became %dx%d", name, w0, h0, w1, h1)
	}
	walkSplit(got, func(s *api.SessionSummary) {
		g := s.GetGridSize()
		if g == nil || g.GetWidth() < 2 || g.GetHeight() < 2 {
			t.Fatalf("%s: pane %s collapsed to %dx%d", name, s.GetUniqueIdentifier(), g.GetWidth(), g.GetHeight())
		}
	})
}

func paneArea(root *api.SplitTreeNode, id string) (w, h, area int) {
	walkSplit(root, func(s *api.SessionSummary) {
		if s.GetUniqueIdentifier() == id {
			w = int(s.GetGridSize().GetWidth())
			h = int(s.GetGridSize().GetHeight())
			area = w * h
		}
	})
	return w, h, area
}

func TestGridDimsAspectAndReadability(t *testing.T) {
	for _, win := range []struct {
		name string
		w, h int
	}{
		{"wide-320x80", 320, 80},
		{"laptop-180x50", 180, 50},
	} {
		for n := 2; n <= 12; n++ {
			c, r := gridDims(n, win.w, win.h)
			if c*r < n || (c-1)*r >= n {
				t.Fatalf("%s n=%d: invalid grid %dx%d", win.name, n, c, r)
			}
			pw, ph := win.w/c, win.h/r
			if pw < 40 || ph < 10 {
				t.Errorf("%s n=%d (%dx%d): cramped pane %dx%d", win.name, n, c, r, pw, ph)
			}
		}
	}
	// Laptop 180x50 with 12 panes avoids 4x3 (45 cols < 50) and picks 3x4 (60x12).
	if c, r := gridDims(12, 180, 50); c != 3 || r != 4 {
		t.Fatalf("180x50 12 panes: got %dx%d, want 3x4", c, r)
	}
	// Wide 320x80 with 12 panes picks 4x3 (80x26).
	if c, r := gridDims(12, 320, 80); c != 4 || r != 3 {
		t.Fatalf("320x80 12 panes: got %dx%d, want 4x3", c, r)
	}
}

func TestWeightedMainAndFocusWrapAndLensTrees(t *testing.T) {
	for n := 2; n <= 12; n++ {
		var ids []string
		for i := 0; i < n; i++ {
			ids = append(ids, fmt.Sprintf("s%d", i))
		}
		for _, layout := range []string{"main-left", "main-top", "focus-left", "focus-wrap", "tiled"} {
			raw := makeSplitTreeFromSpec(layoutTreeSized(layout, ids, 320, 80), 320, 80)
			var sized *api.SplitTreeNode
			switch layout {
			case "main-left":
				ratio := 0.45
				if n == 2 {
					ratio = 0.50
				}
				sized = weightedMainTree(raw, ratio)
			case "main-top":
				sized = weightedMainTree(raw, 0.50)
			case "focus-left":
				sized = weightedMainTree(raw, 0.62)
			case "focus-wrap":
				sized = focusWrapTree(raw)
			default:
				sized = evenTree(raw)
			}
			assertTreeInvariant(t, fmt.Sprintf("%s-%d", layout, n), raw, sized)
			if layout == "focus-left" {
				w0, _, _ := paneArea(sized, "s0")
				if w0 < 190 {
					t.Fatalf("focus-left %d: main width %d < 190", n, w0)
				}
			}
			if layout == "focus-wrap" && n >= 3 {
				w0, h0, _ := paneArea(sized, "s0")
				if w0 < 200 || h0 < 52 {
					t.Fatalf("focus-wrap %d: hero %dx%d too small", n, w0, h0)
				}
			}
		}

		// Lens expands any target pane in a tiled grid in place without changing topology.
		tiled := evenTree(makeSplitTreeFromSpec(layoutTreeSized("tiled", ids, 320, 80), 320, 80))
		target := ids[n/2]
		_, _, beforeArea := paneArea(tiled, target)
		lens := lensTree(tiled, target)
		assertTreeInvariant(t, fmt.Sprintf("lens-%d", n), tiled, lens)
		_, _, afterArea := paneArea(lens, target)
		if afterArea <= beforeArea {
			t.Fatalf("lens %d on %s: area %d -> %d did not grow", n, target, beforeArea, afterArea)
		}
		if got := lensExpandedSession(lens, nil); got != target {
			t.Fatalf("lens %d: lensExpandedSession = %q, want %q", n, got, target)
		}
		if got := lensExpandedSession(tiled, nil); got != "" {
			t.Fatalf("tiled %d: lensExpandedSession = %q, want empty", n, got)
		}
	}

	// Log 12-pane 320x80 comparison numbers for verification.
	var ids12 []string
	for i := 0; i < 12; i++ {
		ids12 = append(ids12, fmt.Sprintf("s%d", i))
	}
	tiled12 := evenTree(makeSplitTreeFromSpec(layoutTreeSized("tiled", ids12, 320, 80), 320, 80))
	ml12 := weightedMainTree(makeSplitTreeFromSpec(layoutTreeSized("main-left", ids12, 320, 80), 320, 80), 0.45)
	lens12 := lensTree(tiled12, "s5")
	fl12 := weightedMainTree(makeSplitTreeFromSpec(layoutTreeSized("focus-left", ids12, 320, 80), 320, 80), 0.62)
	fw12 := focusWrapTree(makeSplitTreeFromSpec(layoutTreeSized("focus-wrap", ids12, 320, 80), 320, 80))
	wT, hT, _ := paneArea(tiled12, "s5")
	wML0, hML0, _ := paneArea(ml12, "s0")
	wML1, hML1, _ := paneArea(ml12, "s1")
	wL, hL, _ := paneArea(lens12, "s5")
	wL0, hL0, _ := paneArea(lens12, "s0")
	wFL, hFL, _ := paneArea(fl12, "s0")
	wFL1, hFL1, _ := paneArea(fl12, "s1")
	wFW, hFW, _ := paneArea(fw12, "s0")
	wFWR, hFWR, _ := paneArea(fw12, "s1")
	wFWB, hFWB, _ := paneArea(fw12, "s11")
	t.Logf("12-pane 320x80: tiled=%dx%d | main-left main=%dx%d worker=%dx%d | lens focus=%dx%d bg=%dx%d | focus-left focus=%dx%d worker=%dx%d | focus-wrap hero=%dx%d right=%dx%d bot=%dx%d",
		wT, hT, wML0, hML0, wML1, hML1, wL, hL, wL0, hL0, wFL, hFL, wFL1, hFL1, wFW, hFW, wFWR, hFWR, wFWB, hFWB)
}
