package look

import (
	"bytes"
	"image"
	"image/png"
	"strings"
	"testing"

	"github.com/samhvw8/termctl/internal/term"
)

func lines(n, cols int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = strings.Repeat("x", cols) + "   "
	}
	return out
}

func TestCellAt10PxIs6By12(t *testing.T) {
	w, h, err := Cell(10)
	if err != nil || w != 6 || h != 12 {
		t.Fatalf("Cell(10) = %d x %d, %v", w, h, err)
	}
}

func TestPlanSizeMath(t *testing.T) {
	cases := []struct {
		name                   string
		in                     []string
		cols, rows, cutC, cutR int
		width, height          int
		marker                 string
	}{
		{"Claude TUI 145 x 50", lines(50, 145), 145, 50, 0, 0, 145*6 + 8, 50*12 + 8, ""},
		{"trailing spaces and blank lines are dropped", append(lines(3, 10), "   ", ""), 10, 3, 0, 0, 68, 44, ""},
		{"300 columns keep the left 260", lines(50, 300), 260, 51, 40, 0, 1568, 51*12 + 8, "[40 columns cut on the right]"},
		{"200 rows keep the bottom 129", lines(200, 20), 20, 130, 0, 71, 20*6 + 8, 1568, "[71 lines cut above]"},
		{"both", lines(200, 300), 260, 130, 40, 71, 1568, 1568, "[40 columns cut on the right, 71 lines cut above]"},
	}
	for _, c := range cases {
		l, err := Plan(c.in, 6, 12)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if l.Cols != c.cols || l.Rows != c.rows || l.CutCols != c.cutC || l.CutRows != c.cutR || l.Width != c.width || l.Height != c.height || l.Marker != c.marker {
			t.Errorf("%s: got %+v", c.name, l)
		}
		if l.Width > MaxSide || l.Height > MaxSide {
			t.Errorf("%s: %d x %d is over %d", c.name, l.Width, l.Height, MaxSide)
		}
	}
	if l, _ := Plan([]string{"日本"}, 6, 12); l.Cols != 4 {
		t.Errorf("wide runes take two cells: %+v", l)
	}
}

// ink counts the dark pixels in a rectangle.
func ink(img image.Image, r image.Rectangle) int {
	n := 0
	for y := r.Min.Y; y < r.Max.Y; y++ {
		for x := r.Min.X; x < r.Max.X; x++ {
			if g, _, _, _ := img.At(x, y).RGBA(); g < 0x8000 {
				n++
			}
		}
	}
	return n
}

func TestRenderDrawsTextWhereItIs(t *testing.T) {
	data, l, err := Render([]string{"A  日 ─", "", "   end"}, 10)
	if err != nil {
		t.Fatal(err)
	}
	img, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	if _, gray := img.(*image.Gray); !gray || img.Bounds().Dx() != l.Width || img.Bounds().Dy() != l.Height {
		t.Fatalf("image %T %v, layout %+v", img, img.Bounds(), l)
	}
	cell := func(col, row, w int) image.Rectangle {
		return image.Rect(pad+col*6, pad+row*12, pad+(col+w)*6, pad+(row+1)*12)
	}
	checks := []struct {
		name string
		r    image.Rectangle
		dark bool
	}{
		{"A", cell(0, 0, 1), true},
		{"the spaces after it", cell(1, 0, 2), false},
		{"日 (no glyph) as a box over two cells", cell(3, 0, 2), true},
		{"─", cell(6, 0, 1), true},
		{"the blank line", cell(0, 1, 7), false},
		{"the indent of end", cell(0, 2, 3), false},
		{"end", cell(3, 2, 3), true},
	}
	for _, c := range checks {
		if got := ink(img, c.r) > 0; got != c.dark {
			t.Errorf("%s: ink %d", c.name, ink(img, c.r))
		}
	}
	if _, _, err := Render([]string{"x"}, 9); err == nil {
		t.Fatal("9 px rendered")
	}
}

func TestGlyphFallbacks(t *testing.T) {
	for in, want := range map[rune]rune{'a': 'a', '╭': '┌', '❯': '>', 'ộ': 'ô', 'ơ': 'o', 'ấ': 'â', 'ạ': 'a', 'Ư': 'U', 'ế': 'ê'} {
		if got, ok := glyph(in); !ok || got != want {
			t.Errorf("glyph(%c) = %c %v, want %c", in, got, ok, want)
		}
	}
	if _, ok := glyph('日'); ok {
		t.Error("日 has no glyph in Go Mono: it must draw as a box")
	}
}

func TestSqueeze(t *testing.T) {
	got := Squeeze([]string{"╭" + strings.Repeat("─", 80) + "╮", "aaa bbbb    c", "same"})
	want := []string{"╭─×80╮", "aaa b×4    c", "same"}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("line %d: %q, want %q", i, got[i], want[i])
		}
	}
}

func TestRenderStyledColorsAndAttributes(t *testing.T) {
	styled := term.ParseANSI("\x1b[31mR\x1b[0m \x1b[7mI\x1b[0m \x1b[2mF\x1b[0m \x1b[1mB\x1b[0m")
	data, l, err := RenderStyled(styled, 10)
	if err != nil {
		t.Fatal(err)
	}
	img, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	if img.Bounds().Dx() != l.Width || img.Bounds().Dy() != l.Height {
		t.Fatalf("bounds %v != layout %+v", img.Bounds(), l)
	}
	cell := func(col int) image.Rectangle {
		return image.Rect(pad+col*6, pad, pad+(col+1)*6, pad+12)
	}
	// Cell 0 ('R' in red): must have red pixels (R significantly above G and B).
	redPixels := 0
	for y := cell(0).Min.Y; y < cell(0).Max.Y; y++ {
		for x := cell(0).Min.X; x < cell(0).Max.X; x++ {
			r, g, b, _ := img.At(x, y).RGBA()
			if r > g+0x3000 && r > b+0x3000 {
				redPixels++
			}
		}
	}
	if redPixels == 0 {
		t.Fatal("red cell has no red pixels")
	}
	// Cell 2 ('I' inverse): background is dark, so most pixels in the cell are dark.
	if invDark := ink(img, cell(2)); invDark < 30 {
		t.Errorf("inverse cell has too few dark pixels: %d", invDark)
	}
	// Cell 4 ('F' faint): its darkest pixel must be lighter than normal black text (cell 6 'B').
	minLuma := func(rect image.Rectangle) uint32 {
		best := uint32(0xffff)
		for y := rect.Min.Y; y < rect.Max.Y; y++ {
			for x := rect.Min.X; x < rect.Max.X; x++ {
				r, g, b, _ := img.At(x, y).RGBA()
				luma := (r + g + b) / 3
				if luma < best {
					best = luma
				}
			}
		}
		return best
	}
	if minLuma(cell(4)) <= minLuma(cell(6)) {
		t.Errorf("faint cell darkest luma %d not lighter than bold cell %d", minLuma(cell(4)), minLuma(cell(6)))
	}
}

func TestRenderStyledContrastFallbackOnDarkBG(t *testing.T) {
	// Default fg on a dark navy explicit bg (RGB 15, 23, 42) has WCAG contrast ~1.03 (< 3:1),
	// so the glyph must fall back to white (light pixels).
	styled := term.ParseANSI("\x1b[48;2;15;23;42mA\x1b[0m \x1b[38;2;240;240;240mB\x1b[0m")
	data, _, err := RenderStyled(styled, 10)
	if err != nil {
		t.Fatal(err)
	}
	img, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	cell := func(col int) image.Rectangle {
		return image.Rect(pad+col*6, pad, pad+(col+1)*6, pad+12)
	}
	// Cell 0 ('A' on dark navy): must have light pixels for the glyph.
	lightPixels := 0
	for y := cell(0).Min.Y; y < cell(0).Max.Y; y++ {
		for x := cell(0).Min.X; x < cell(0).Max.X; x++ {
			r, g, b, _ := img.At(x, y).RGBA()
			if (r+g+b)/3 > 0xb000 {
				lightPixels++
			}
		}
	}
	if lightPixels == 0 {
		t.Fatal("default fg on dark explicit bg rendered no light pixels")
	}
	// Cell 2 ('B' near-white fg on default white bg): must fall back to black (dark pixels).
	if dark := ink(img, cell(2)); dark == 0 {
		t.Fatal("low-contrast light fg on white bg rendered no dark pixels")
	}
}

// A font so large that not one row fits is an error, never a panic: --px 2000 cut more rows than the
// screen had and panicked with slice bounds out of range (council review F3).
func TestHugeCellsAreAnErrorNotAPanic(t *testing.T) {
	if _, err := Plan(lines(5, 10), 1200, 2300); err == nil {
		t.Fatal("Plan: a 2300 px row does not fit")
	}
	if _, err := PlanStyled([]term.StyledLine{{{Rune: 'a'}}}, 1200, 2300); err == nil {
		t.Fatal("PlanStyled: a 2300 px row does not fit")
	}
	for _, px := range []int{MaxPx + 1, 2000} {
		if _, _, err := Render(lines(5, 10), px); err == nil {
			t.Fatalf("Render at %d px: no error", px)
		}
		if _, _, err := RenderStyled([]term.StyledLine{{{Rune: 'a'}}}, px); err == nil {
			t.Fatalf("RenderStyled at %d px: no error", px)
		}
	}
	if _, _, err := Render(lines(5, 10), MaxPx); err != nil {
		t.Fatalf("Render at MaxPx: %v", err)
	}
}

// A cell after a wide emoji sits two cells on (council review F8).
func TestEmojiTakeTwoCells(t *testing.T) {
	for _, s := range []string{"✅ ok", "❌ no", "🚀 go", "⏳ ..", "✨ hi"} {
		if w := Width(s); w != 5 {
			t.Errorf("%q: width %d, want 5", s, w)
		}
	}
}

// term.ColorDefaultSwapped is the other role's default color (council review O5): as foreground the
// default background, as background the default foreground. Both swapped draw as an inverse, and an
// explicit background stays.
func TestDefaultSwappedColors(t *testing.T) {
	sw := term.Color{Kind: term.ColorDefaultSwapped}
	if fg, bg := resolveCellColors(term.Cell{Rune: 'x', FG: sw, BG: sw}); fg != defaultBG || bg != defaultFG {
		t.Fatalf("both swapped: fg %v bg %v", fg, bg)
	}
	blue := term.IndexColor(4)
	if fg, bg := resolveCellColors(term.Cell{Rune: 'x', FG: sw, BG: blue}); fg != defaultBG || bg != xtermPalette[4] {
		t.Fatalf("fg swapped on blue: fg %v bg %v", fg, bg)
	}
	if _, bg := resolveCellColors(term.Cell{Rune: 'x', BG: sw}); bg != defaultFG {
		t.Fatalf("bg swapped: bg %v", bg)
	}
}

// The renderer measures runs as terminals draw them (council review O9): a skin-tone emoji, a flag
// and a ZWJ sequence take 2 cells, in plain and styled lines.
func TestSkinToneAndFlagTakeTwoCells(t *testing.T) {
	family := string([]rune{0x1f468, 0x200d, 0x1f469, 0x200d, 0x1f467})
	rainbow := string([]rune{0x1f3f3, 0xfe0f, 0x200d, 0x1f308})
	for _, s := range []string{"👍🏽 ok", "🇻🇳 vn", family + " ok", rainbow + " ok"} {
		if w := Width(s); w != 5 {
			t.Errorf("%q: width %d, want 5", s, w)
		}
		var ln term.StyledLine
		for _, r := range s {
			ln = append(ln, term.Cell{Rune: r})
		}
		if w := styledLineWidth(ln); w != 5 {
			t.Errorf("%q styled: width %d, want 5", s, w)
		}
	}
}
