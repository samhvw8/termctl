// Package look turns a captured screen into cheaper forms for an agent that only needs to see
// what is going on: a grayscale PNG of the text (Render), or the text with long runs squeezed
// (Squeeze). Both start from the lines a backend's Capture returns, so they work on every backend;
// the text stays the only exact source (dialogs, commands).
package look

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"strings"
	"sync"
	"unicode"

	"golang.org/x/image/font"
	"golang.org/x/image/font/gofont/gomono"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/font/sfnt"
	"golang.org/x/image/math/fixed"
	"golang.org/x/text/unicode/norm"
)

const (
	// MinPx is the smallest font size: at 8 px a 300-column screen came back unreadable (2026-11-28).
	MinPx = 10
	// MaxSide is the longest side of an image: the Claude API scales a longer one down, and the text blurs.
	MaxSide = 1568
	// MaxPx is the largest font size: one cell must fit an image of MaxSide (a 2000 px font made Plan
	// cut more rows than it had and panicked, council review F3), and past it a screen is a few words.
	MaxPx = 200
	pad   = 4 // pixels of margin on every side
)

// Layout is the size math of one render: the cells drawn, what was cut, and the image size.
type Layout struct {
	Cols, Rows       int    // cells drawn, the marker line included in Rows
	CutCols, CutRows int    // columns cut on the right, lines cut from the top
	Marker           string // the first line drawn when something was cut, else ""
	CellW, CellH     int    // one cell in pixels
	Width, Height    int    // the image in pixels
}

// Plan is the layout of lines in cells of cellW x cellH pixels. Trailing spaces and blank trailing
// lines are dropped first. When the long side would pass MaxSide, the left columns and the bottom
// lines are kept (a terminal does not wrap; the newest output is at the bottom), and a marker line on
// top says how many were cut. A cell too large for one row and one column of MaxSide is an error.
func Plan(lines []string, cellW, cellH int) (Layout, error) {
	lines = trim(lines)
	cols := 0
	for _, ln := range lines {
		cols = max(cols, Width(ln))
	}
	return plan(cols, len(lines), cellW, cellH)
}

// MaxRows is how many lines fit in one image at cells cellH pixels high, the marker line included:
// capturing more is work that Plan cuts away.
func MaxRows(cellH int) int {
	if cellH < 1 {
		return 0
	}
	return (MaxSide - 2*pad) / cellH
}

// plan is the size math shared by Plan and PlanStyled, for content of cols x rows cells.
func plan(cols, rows, cellW, cellH int) (Layout, error) {
	l := Layout{CellW: cellW, CellH: cellH, Cols: cols, Rows: rows}
	if cellW < 1 || cellH < 1 {
		return Layout{}, fmt.Errorf("a cell of %d x %d px is empty", cellW, cellH)
	}
	maxCols, maxRows := (MaxSide-2*pad)/cellW, MaxRows(cellH)
	if maxCols < 1 || maxRows < 1 {
		return Layout{}, fmt.Errorf("a cell of %d x %d px does not fit an image of %d px", cellW, cellH, MaxSide)
	}
	if l.Cols > maxCols {
		l.CutCols, l.Cols = l.Cols-maxCols, maxCols
	}
	if l.CutCols > 0 && l.Rows+1 > maxRows || l.Rows > maxRows {
		l.CutRows = l.Rows - (maxRows - 1)
		l.Rows = maxRows - 1
	}
	if l.CutCols > 0 || l.CutRows > 0 {
		var parts []string
		if l.CutCols > 0 {
			parts = append(parts, fmt.Sprintf("%d columns cut on the right", l.CutCols))
		}
		if l.CutRows > 0 {
			parts = append(parts, fmt.Sprintf("%d lines cut above", l.CutRows))
		}
		l.Marker = "[" + strings.Join(parts, ", ") + "]"
		l.Rows++
		l.Cols = min(max(l.Cols, Width(l.Marker)), maxCols)
	}
	l.Width, l.Height = l.Cols*cellW+2*pad, l.Rows*cellH+2*pad
	return l, nil
}

func trim(lines []string) []string {
	out := make([]string, len(lines))
	for i, ln := range lines {
		out[i] = strings.TrimRight(ln, " \t\r")
	}
	for len(out) > 0 && out[len(out)-1] == "" {
		out = out[:len(out)-1]
	}
	return out
}

// RuneWidth is the cells a rune takes on a terminal: 0 for a combining mark, 2 for a wide (East
// Asian or emoji) one, else 1. A small table, not the full Unicode width rules.
func RuneWidth(r rune) int {
	switch {
	case r == 0x200d || unicode.In(r, unicode.Mn, unicode.Me, unicode.Cf) || (r >= 0xfe00 && r <= 0xfe0f):
		return 0
	case r >= 0x1100 && r <= 0x115f, r >= 0x2e80 && r <= 0xa4cf && r != 0x303f, r >= 0xac00 && r <= 0xd7a3,
		r >= 0xf900 && r <= 0xfaff, r >= 0xfe30 && r <= 0xfe4f, r >= 0xff00 && r <= 0xff60, r >= 0xffe0 && r <= 0xffe6,
		r >= 0x1f300 && r <= 0x1f64f, r >= 0x1f900 && r <= 0x1f9ff, r >= 0x20000 && r <= 0x3fffd:
		return 2
	}
	return 1
}

// Width is the cells a line takes.
func Width(s string) int {
	n := 0
	for _, r := range s {
		n += RuneWidth(r)
	}
	return n
}

var (
	fontOnce sync.Once
	monoFont *sfnt.Font
	fontErr  error
)

func mono() (*sfnt.Font, error) {
	fontOnce.Do(func() { monoFont, fontErr = opentype.Parse(gomono.TTF) })
	return monoFont, fontErr
}

// Cell is the cell size of the embedded Go Mono font at px: the advance of a glyph, and the line height.
func Cell(px int) (w, h int, err error) {
	f, err := mono()
	if err != nil {
		return 0, 0, err
	}
	face, err := opentype.NewFace(f, &opentype.FaceOptions{Size: float64(px), DPI: 72, Hinting: font.HintingFull})
	if err != nil {
		return 0, 0, err
	}
	defer face.Close()
	adv, _ := face.GlyphAdvance('M')
	return adv.Ceil(), face.Metrics().Height.Ceil(), nil
}

// near are drawn in place of TUI symbols Go Mono lacks: the closest glyph it has.
var near = map[rune]rune{'╭': '┌', '╮': '┐', '╰': '└', '╯': '┘', '▏': '│', '▕': '│', '✓': '√', '✔': '√', '✗': 'x', '✘': 'x',
	'❯': '>', '›': '>', '❮': '<', '‹': '<', '⏺': '●', '⎿': '└', '✻': '*', '✶': '*', '✢': '*', '✳': '*', '✽': '*', '⏵': '►', '⏴': '◄'}

// glyph is what is drawn for r: r, a near symbol, or for a letter Go Mono lacks (most Vietnamese
// letters with a horn, a hook or a dot below) the same letter with the most of its marks the font has
// ("ộ" as "ô"). ok is false when none is drawn: the cell gets a hollow box.
func glyph(r rune) (rune, bool) {
	if Has(r) {
		return r, true
	}
	if n, ok := near[r]; ok && Has(n) {
		return n, true
	}
	parts := []rune(norm.NFD.String(string(r)))
	if len(parts) < 2 || len(parts) > 4 {
		return 0, false
	}
	base, marks := parts[0], parts[1:]
	best, kept := rune(0), -1
	for set := 0; set < 1<<len(marks); set++ { // every subset of the marks; the one with most marks wins
		s, n := []rune{base}, 0
		for i, m := range marks {
			if set&(1<<i) != 0 {
				s, n = append(s, m), n+1
			}
		}
		c := []rune(norm.NFC.String(string(s)))
		if len(c) == 1 && n > kept && Has(c[0]) {
			best, kept = c[0], n
		}
	}
	return best, kept >= 0
}

// Has says whether the embedded font draws r itself.
func Has(r rune) bool {
	f, err := mono()
	if err != nil {
		return false
	}
	var buf sfnt.Buffer
	i, err := f.GlyphIndex(&buf, r)
	return err == nil && i != 0
}

// Render draws lines, black on white, in the embedded Go Mono at px (at least MinPx), and encodes
// the image as a grayscale PNG. A rune the font lacks is drawn as its nearest glyph (see glyph), else as
// a hollow box; Render never fails on text.
func Render(lines []string, px int) ([]byte, Layout, error) {
	if err := checkPx(px); err != nil {
		return nil, Layout{}, err
	}
	f, err := mono()
	if err != nil {
		return nil, Layout{}, err
	}
	face, err := opentype.NewFace(f, &opentype.FaceOptions{Size: float64(px), DPI: 72, Hinting: font.HintingFull})
	if err != nil {
		return nil, Layout{}, err
	}
	defer face.Close()
	cw, ch, err := Cell(px)
	if err != nil {
		return nil, Layout{}, err
	}
	l, err := Plan(lines, cw, ch)
	if err != nil {
		return nil, Layout{}, err
	}
	img := image.NewGray(image.Rect(0, 0, l.Width, l.Height))
	draw.Draw(img, img.Bounds(), image.White, image.Point{}, draw.Src)
	shown := trim(lines)
	shown = shown[l.CutRows:]
	if l.Marker != "" {
		shown = append([]string{l.Marker}, shown...)
	}
	ascent := face.Metrics().Ascent.Ceil()
	d := &font.Drawer{Dst: img, Src: image.Black, Face: face}
	for row, ln := range shown {
		y := pad + row*ch
		col, last := 0, 0
		for _, r := range ln {
			w := RuneWidth(r)
			at := col
			if w == 0 {
				at = last // a combining mark sits on the cell before it
			}
			if at >= l.Cols {
				break
			}
			x := pad + at*cw
			if r != ' ' {
				if g, ok := glyph(r); ok {
					d.Dot = fixed.P(x, y+ascent)
					d.DrawString(string(g))
				} else if w > 0 {
					box(img, x+1, y+2, x+max(w, 1)*cw-2, y+ch-3)
				}
			}
			if w > 0 {
				last, col = col, col+w
			}
		}
	}
	var out bytes.Buffer
	if err := (&png.Encoder{CompressionLevel: png.BestCompression}).Encode(&out, img); err != nil {
		return nil, Layout{}, err
	}
	return out.Bytes(), l, nil
}

// checkPx is the font size rule of Render and RenderStyled: MinPx to MaxPx.
func checkPx(px int) error {
	if px < MinPx {
		return fmt.Errorf("--px %d is below %d: smaller text comes back unreadable", px, MinPx)
	}
	if px > MaxPx {
		return fmt.Errorf("--px %d is above %d: a screen would not fit one image", px, MaxPx)
	}
	return nil
}

// box draws a hollow rectangle: the placeholder for a glyph the font lacks.
func box(img *image.Gray, x0, y0, x1, y1 int) {
	ink := color.Gray{Y: 0x60}
	for x := x0; x <= x1; x++ {
		img.SetGray(x, y0, ink)
		img.SetGray(x, y1, ink)
	}
	for y := y0; y <= y1; y++ {
		img.SetGray(x0, y, ink)
		img.SetGray(x1, y, ink)
	}
}

// Squeeze collapses each run of 4 or more of the same non-space rune into "c×N" (a rule line of 80
// "─" becomes "─×80"). It is lossy, for a look only: never parse a squeezed screen.
func Squeeze(lines []string) []string {
	out := make([]string, len(lines))
	for i, ln := range lines {
		var s strings.Builder
		rs := []rune(ln)
		for j := 0; j < len(rs); {
			k := j
			for k < len(rs) && rs[k] == rs[j] {
				k++
			}
			if n := k - j; n >= 4 && !unicode.IsSpace(rs[j]) {
				fmt.Fprintf(&s, "%c×%d", rs[j], n)
			} else {
				s.WriteString(string(rs[j:k]))
			}
			j = k
		}
		out[i] = s.String()
	}
	return out
}
