package term

import (
	"encoding/json"
	"testing"
)

func specJSON(t *testing.T, v any) string {
	t.Helper()
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestLayoutTreeShapes(t *testing.T) {
	ids := []string{"m", "b", "c", "d", "e"}
	cases := map[string]string{
		"columns":    `{"children":[{"session_id":"m"},{"session_id":"b"},{"session_id":"c"},{"session_id":"d"},{"session_id":"e"}],"vertical":true}`,
		"rows":       `{"children":[{"session_id":"m"},{"session_id":"b"},{"session_id":"c"},{"session_id":"d"},{"session_id":"e"}],"vertical":false}`,
		"main-left":  `{"children":[{"session_id":"m"},{"children":[{"session_id":"b"},{"session_id":"c"}],"vertical":false},{"children":[{"session_id":"d"},{"session_id":"e"}],"vertical":false}],"vertical":true}`,
		"main-top":   `{"children":[{"session_id":"m"},{"children":[{"session_id":"b"},{"session_id":"c"},{"session_id":"d"},{"session_id":"e"}],"vertical":true}],"vertical":false}`,
		"focus-left": `{"children":[{"session_id":"m"},{"children":[{"session_id":"b"},{"session_id":"c"},{"session_id":"d"},{"session_id":"e"}],"vertical":false}],"vertical":true}`,
		"focus-wrap": `{"children":[{"children":[{"session_id":"m"},{"session_id":"b"}],"vertical":true},{"children":[{"session_id":"c"},{"session_id":"d"},{"session_id":"e"}],"vertical":true}],"vertical":false}`,
		"tiled":      `{"children":[{"children":[{"session_id":"m"},{"session_id":"b"},{"session_id":"c"}],"vertical":true},{"children":[{"session_id":"d"},{"session_id":"e"}],"vertical":true}],"vertical":false}`,
	}
	for layout, want := range cases {
		if got := specJSON(t, layoutTree(layout, ids)); got != want {
			t.Errorf("%s:\n got %s\nwant %s", layout, got, want)
		}
	}
}

// apply_layout refuses a splitter with one child and same-orientation nesting; no layout or size may produce either.
func TestLayoutTreeHasNoLoneOrNestedSplitters(t *testing.T) {
	var check func(string, map[string]any, *bool)
	check = func(ctx string, n map[string]any, parentVert *bool) {
		if _, isLeaf := n["session_id"]; isLeaf {
			return
		}
		v, ok := n["vertical"].(bool)
		if !ok {
			t.Fatalf("%s: missing vertical on %v", ctx, n)
		}
		if parentVert != nil && *parentVert == v {
			t.Fatalf("%s: nested same-orientation splitter (%v)", ctx, n)
		}
		kids, _ := n["children"].([]any)
		if len(kids) < 2 {
			t.Fatalf("%s: lone splitter (%v)", ctx, n)
		}
		for _, k := range kids {
			check(ctx, k.(map[string]any), &v)
		}
	}
	for _, dim := range [][2]int{{0, 0}, {320, 80}, {180, 50}, {100, 36}} {
		for n := 2; n <= 12; n++ {
			var ids []string
			for i := 0; i < n; i++ {
				ids = append(ids, string(rune('a'+i)))
			}
			for _, l := range []string{"columns", "rows", "tiled", "main-left", "main-top", "focus-left", "focus-wrap"} {
				check(l, layoutTreeSized(l, ids, dim[0], dim[1]), nil)
			}
		}
	}
}

func TestDetectLayoutWithSizesAndExpandState(t *testing.T) {
	ids := []string{"s0", "s1", "s2", "s3", "s4", "s5"}
	tiled := evenTree(makeSplitTreeFromSpec(layoutTreeSized("tiled", ids, 240, 60), 240, 60))
	if got := detectLayoutWithSizes(tiled); got != "tiled" {
		t.Fatalf("tiled: got %q", got)
	}
	if got := lensExpandedSession(tiled, nil); got != "" {
		t.Fatalf("tiled lensExpandedSession = %q", got)
	}
	lens := lensTree(tiled, "s3")
	if got := detectLayoutWithSizes(lens); got != "tiled" {
		t.Fatalf("lens over tiled: detectLayoutWithSizes = %q, want tiled", got)
	}
	if got := lensExpandedSession(lens, nil); got != "s3" {
		t.Fatalf("lens over tiled: lensExpandedSession = %q, want s3", got)
	}
	ml := weightedMainTree(makeSplitTreeFromSpec(layoutTreeSized("main-left", ids, 240, 60), 240, 60), 0.45)
	if got := detectLayoutWithSizes(ml); got != "main-left" {
		t.Fatalf("main-left: got %q", got)
	}
	if got := lensExpandedSession(ml, weightedMainTree(ml, 0.45)); got != "" {
		t.Fatalf("main-left baseline: lensExpandedSession = %q, want empty", got)
	}
	fl := weightedMainTree(makeSplitTreeFromSpec(layoutTreeSized("focus-left", ids, 240, 60), 240, 60), 0.62)
	if got := detectLayoutWithSizes(fl); got != "focus-left" {
		t.Fatalf("focus-left: got %q", got)
	}
	fw := focusWrapTree(makeSplitTreeFromSpec(layoutTreeSized("focus-wrap", ids, 240, 60), 240, 60))
	if got := detectLayoutWithSizes(fw); got != "focus-wrap" {
		t.Fatalf("focus-wrap: got %q", got)
	}
}

func TestLayoutSpecFlattensWhatApplyLayoutRefuses(t *testing.T) {
	// [a | [b | c]] has a side-by-side splitter inside another; a root with one link is that link.
	root := node(true, leaf("a", 10, 10), sub(node(true, leaf("b", 10, 10), leaf("c", 10, 10))))
	if got := specJSON(t, layoutSpec(root)); got != `{"children":[{"session_id":"a"},{"session_id":"b"},{"session_id":"c"}],"vertical":true}` {
		t.Fatal(got)
	}
	if got := specJSON(t, layoutSpec(node(false, leaf("solo", 10, 10)))); got != `{"session_id":"solo"}` {
		t.Fatal(got)
	}
	mixed := node(true, leaf("a", 10, 10), sub(node(false, leaf("b", 10, 5), leaf("c", 10, 5))))
	if got := specJSON(t, layoutSpec(mixed)); got != `{"children":[{"session_id":"a"},{"children":[{"session_id":"b"},{"session_id":"c"}],"vertical":false}],"vertical":true}` {
		t.Fatal(got)
	}
}

// A swap exchanges the two sessions and leaves every size with its place.
func TestSwapSessionsKeepsSizesByPlace(t *testing.T) {
	root := node(true, leaf("a", 120, 40), sub(node(false, leaf("b", 40, 15), leaf("c", 40, 25))))
	got := swapSessions(root, "a", "c")
	if s := sizes(got); s != "c=120x40 b=40x15 a=40x25" {
		t.Fatal(s)
	}
	if s := sizes(root); s != "a=120x40 b=40x15 c=40x25" {
		t.Fatal("the original tree changed:", s)
	}
}
