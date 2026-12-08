package term

import (
	"fmt"
	"testing"
)

// Every layout iTerm2 is given is read back as itself, for 3 to 12 panes, and the cycle steps
// main-top, main-left, tiled, focus-left, focus-wrap.
func TestLayoutTreesAreReadBackAndCycle(t *testing.T) {
	for n := 3; n <= 12; n++ {
		var ids []string
		for i := 0; i < n; i++ {
			ids = append(ids, fmt.Sprintf("s%d", i))
		}
		for _, l := range []string{"main-top", "main-left", "tiled", "focus-left", "focus-wrap", "rows", "columns"} {
			root := makeSplitTreeFromSpec(layoutTreeSized(l, ids, 240, 60), 240, 60)
			switch l {
			case "main-left":
				root = weightedMainTree(root, 0.45)
			case "main-top":
				root = weightedMainTree(root, 0.50)
			case "focus-left":
				root = weightedMainTree(root, 0.62)
			case "focus-wrap":
				root = focusWrapTree(root)
			default:
				root = evenTree(root)
			}
			if got := detectLayoutWithSizes(root); got != l {
				t.Errorf("%d panes: %s read back as %q", n, l, got)
			}
		}
	}
	// two panes: main-top, main-left, focus-left; tiled and focus-wrap are skipped
	now := ""
	var seen []string
	for i := 0; i < 4; i++ {
		next := NextLayout(now, 2)
		seen = append(seen, next)
		root := makeSplitTreeFromSpec(layoutTreeSized(next, []string{"a", "b"}, 240, 60), 240, 60)
		switch next {
		case "main-left", "main-top":
			root = weightedMainTree(root, 0.50)
		case "focus-left":
			root = weightedMainTree(root, 0.62)
		}
		now = detectLayoutWithSizes(root)
	}
	if fmt.Sprint(seen) != "[main-top main-left focus-left main-top]" {
		t.Fatal(seen)
	}
	if got := fmt.Sprint(NextLayout("", 5), NextLayout("main-top", 5), NextLayout("main-left", 5), NextLayout("tiled", 5), NextLayout("focus-left", 5), NextLayout("focus-wrap", 5), NextLayout("even", 5)); got != "main-topmain-lefttiledfocus-leftfocus-wrapmain-topmain-top" {
		t.Fatal(got)
	}
}

// main-top and main-left adapt their grid columns/rows to the tab dimensions.
func TestMainTopGridsManyPanes(t *testing.T) {
	// Narrower window (160x50): 4 panes below main-top split into 2 rows of 2 so each pane stays >= 50 cols.
	tree := layoutTreeSized("main-top", []string{"m", "a", "b", "c", "d"}, 160, 50)
	kids := tree["children"].([]any)
	if len(kids) != 3 || len(kids[1].(map[string]any)["children"].([]any)) != 2 || len(kids[2].(map[string]any)["children"].([]any)) != 2 {
		t.Fatal(tree)
	}
	// Wide window (320x80): 11 panes beside main-left split into 3 columns of 4, 4, 3.
	var ids12 []string
	for i := 0; i < 12; i++ {
		ids12 = append(ids12, fmt.Sprintf("s%d", i))
	}
	tree = layoutTreeSized("main-left", ids12, 320, 80)
	if kids := tree["children"].([]any); len(kids) != 4 {
		t.Fatal(tree)
	}
}
