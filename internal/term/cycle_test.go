package term

import (
	"fmt"
	"testing"
)

// Every layout iTerm2 is given is read back as itself, for 3 to 9 panes (main-* with more than 3
// panes beside main is a grid), and the cycle steps main-top, main-left, tiled.
func TestLayoutTreesAreReadBackAndCycle(t *testing.T) {
	for n := 3; n <= 9; n++ {
		var ids []string
		for i := 0; i < n; i++ {
			ids = append(ids, fmt.Sprintf("s%d", i))
		}
		for _, l := range []string{"main-top", "main-left", "tiled", "rows", "columns"} {
			if got := detectLayout(layoutTree(l, ids)); got != l {
				t.Errorf("%d panes: %s read back as %q: %v", n, l, got, layoutTree(l, ids))
			}
		}
	}
	// two panes: main-top is rows and main-left is columns; tiled is skipped
	now := "" // what the tab reads as before each press
	var seen []string
	for i := 0; i < 4; i++ {
		next := NextLayout(now, 2)
		seen = append(seen, next)
		now = detectLayout(layoutTree(next, []string{"a", "b"}))
	}
	if fmt.Sprint(seen) != "[main-top main-left main-top main-left]" {
		t.Fatal(seen)
	}
	if got := fmt.Sprint(NextLayout("", 5), NextLayout("main-top", 5), NextLayout("main-left", 5), NextLayout("tiled", 5), NextLayout("even", 5)); got != "main-topmain-lefttiledmain-topmain-top" {
		t.Fatal(got)
	}
}

// main-top with 4 panes below main puts them in two rows of two, not one strip of four.
func TestMainTopGridsManyPanes(t *testing.T) {
	tree := layoutTree("main-top", []string{"m", "a", "b", "c", "d"})
	kids := tree["children"].([]any)
	if len(kids) != 3 || len(kids[1].(map[string]any)["children"].([]any)) != 2 || len(kids[2].(map[string]any)["children"].([]any)) != 2 {
		t.Fatal(tree)
	}
	tree = layoutTree("main-left", []string{"m", "a", "b", "c", "d", "e", "f", "g"})
	if kids := tree["children"].([]any); len(kids) != 4 { // main + 3 columns of 3, 2, 2
		t.Fatal(tree)
	}
}
