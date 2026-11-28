package look

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"math"
	"strings"
	"sync"

	"golang.org/x/image/font"
	"golang.org/x/image/font/gofont/gomonobold"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/font/sfnt"
	"golang.org/x/image/math/fixed"

	"github.com/samhvw8/termctl/internal/term"
)

var (
	boldFontOnce sync.Once
	monoBoldFont *sfnt.Font
	boldFontErr  error
)

func monoBold() (*sfnt.Font, error) {
	boldFontOnce.Do(func() { monoBoldFont, boldFontErr = opentype.Parse(gomonobold.TTF) })
	return monoBoldFont, boldFontErr
}

var (
	defaultFG = color.RGBA{R: 20, G: 20, B: 20, A: 255}
	defaultBG = color.RGBA{R: 255, G: 255, B: 255, A: 255}
	markerFG  = color.RGBA{R: 80, G: 80, B: 80, A: 255}

	xtermPalette = buildXtermPalette()
)

// buildXtermPalette builds the standard 256-color xterm palette, with ANSI 2/3/6/11/14 kept
// readable against a white background.
func buildXtermPalette() [256]color.RGBA {
	var p [256]color.RGBA
	base := [16]color.RGBA{
		{0, 0, 0, 255},       // 0: black
		{205, 0, 0, 255},     // 1: red
		{0, 160, 0, 255},     // 2: green
		{180, 130, 0, 255},   // 3: yellow
		{0, 0, 220, 255},     // 4: blue
		{190, 0, 190, 255},   // 5: magenta
		{0, 155, 165, 255},   // 6: cyan
		{229, 229, 229, 255}, // 7: white (light gray)
		{127, 127, 127, 255}, // 8: bright black (dark gray)
		{255, 0, 0, 255},     // 9: bright red
		{0, 205, 0, 255},     // 10: bright green
		{205, 165, 0, 255},   // 11: bright yellow
		{92, 92, 255, 255},   // 12: bright blue
		{255, 0, 255, 255},   // 13: bright magenta
		{0, 195, 205, 255},   // 14: bright cyan
		{255, 255, 255, 255}, // 15: bright white
	}
	copy(p[:16], base[:])

	levels := [6]uint8{0, 95, 135, 175, 215, 255}
	for i := 0; i < 216; i++ {
		r := levels[i/36]
		g := levels[(i/6)%6]
		b := levels[i%6]
		p[16+i] = color.RGBA{R: r, G: g, B: b, A: 255}
	}
	for i := 0; i < 24; i++ {
		v := uint8(8 + i*10)
		p[232+i] = color.RGBA{R: v, G: v, B: v, A: 255}
	}
	return p
}

func resolveColor(c term.Color, fallback color.RGBA) color.RGBA {
	switch c.Kind {
	case term.ColorIndex:
		return xtermPalette[c.Index]
	case term.ColorRGB:
		return color.RGBA{R: c.R, G: c.G, B: c.B, A: 255}
	default:
		return fallback
	}
}

const minContrastRatio = 3.0

var (
	pureBlack = color.RGBA{R: 0, G: 0, B: 0, A: 255}
	pureWhite = color.RGBA{R: 255, G: 255, B: 255, A: 255}
)

func relativeLuminance(c color.RGBA) float64 {
	lin := func(v uint8) float64 {
		s := float64(v) / 255.0
		if s <= 0.04045 {
			return s / 12.92
		}
		return math.Pow((s+0.055)/1.055, 2.4)
	}
	return 0.2126*lin(c.R) + 0.7152*lin(c.G) + 0.0722*lin(c.B)
}

func contrastRatio(a, b color.RGBA) float64 {
	la, lb := relativeLuminance(a), relativeLuminance(b)
	if la < lb {
		la, lb = lb, la
	}
	return (la + 0.05) / (lb + 0.05)
}

func resolveCellColors(c term.Cell) (fg, bg color.RGBA) {
	fg = resolveColor(c.FG, defaultFG)
	bg = resolveColor(c.BG, defaultBG)
	if c.Inverse {
		fg, bg = bg, fg
	}
	if contrastRatio(fg, bg) < minContrastRatio {
		if contrastRatio(pureWhite, bg) >= contrastRatio(pureBlack, bg) {
			fg = pureWhite
		} else {
			fg = pureBlack
		}
	}
	if c.Faint {
		fg = color.RGBA{
			R: uint8((uint16(fg.R) + uint16(bg.R)) / 2),
			G: uint8((uint16(fg.G) + uint16(bg.G)) / 2),
			B: uint8((uint16(fg.B) + uint16(bg.B)) / 2),
			A: 255,
		}
	}
	return fg, bg
}

func trimStyled(lines []term.StyledLine) []term.StyledLine {
	out := make([]term.StyledLine, len(lines))
	for i, ln := range lines {
		end := len(ln)
		for end > 0 {
			last := ln[end-1]
			if (last.Rune == ' ' || last.Rune == '\t' || last.Rune == '\r') && last.BG.Kind == term.ColorDefault && !last.Inverse {
				end--
				continue
			}
			break
		}
		out[i] = ln[:end]
	}
	for len(out) > 0 && len(out[len(out)-1]) == 0 {
		out = out[:len(out)-1]
	}
	return out
}

func styledLineWidth(ln term.StyledLine) int {
	n := 0
	for _, c := range ln {
		n += RuneWidth(c.Rune)
	}
	return n
}

// PlanStyled computes the layout of styled lines using the same size and truncation rules as Plan.
func PlanStyled(lines []term.StyledLine, cellW, cellH int) Layout {
	lines = trimStyled(lines)
	cols := 0
	for _, ln := range lines {
		cols = max(cols, styledLineWidth(ln))
	}
	l := Layout{CellW: cellW, CellH: cellH, Cols: cols, Rows: len(lines)}
	maxCols, maxRows := (MaxSide-2*pad)/cellW, (MaxSide-2*pad)/cellH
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
	return l
}

// RenderStyled draws styled terminal lines in color (dark text on a white background by default)
// in Go Mono at px (at least MinPx), and encodes the image as a PNG.
func RenderStyled(lines []term.StyledLine, px int) ([]byte, Layout, error) {
	if px < MinPx {
		return nil, Layout{}, fmt.Errorf("--px %d is below %d: smaller text comes back unreadable", px, MinPx)
	}
	f, err := mono()
	if err != nil {
		return nil, Layout{}, err
	}
	bf, err := monoBold()
	if err != nil {
		return nil, Layout{}, err
	}
	opts := &opentype.FaceOptions{Size: float64(px), DPI: 72, Hinting: font.HintingFull}
	face, err := opentype.NewFace(f, opts)
	if err != nil {
		return nil, Layout{}, err
	}
	defer face.Close()
	boldFace, err := opentype.NewFace(bf, opts)
	if err != nil {
		return nil, Layout{}, err
	}
	defer boldFace.Close()

	cw, ch, err := Cell(px)
	if err != nil {
		return nil, Layout{}, err
	}
	l := PlanStyled(lines, cw, ch)
	img := image.NewRGBA(image.Rect(0, 0, l.Width, l.Height))
	draw.Draw(img, img.Bounds(), image.NewUniform(defaultBG), image.Point{}, draw.Src)

	shown := trimStyled(lines)
	shown = shown[l.CutRows:]
	if l.Marker != "" {
		marker := make(term.StyledLine, 0, len(l.Marker))
		for _, r := range l.Marker {
			marker = append(marker, term.Cell{Rune: r, FG: term.RGBColor(markerFG.R, markerFG.G, markerFG.B)})
		}
		shown = append([]term.StyledLine{marker}, shown...)
	}

	ascent := face.Metrics().Ascent.Ceil()
	d := &font.Drawer{Dst: img, Face: face}
	for row, ln := range shown {
		y := pad + row*ch
		col, last := 0, 0
		for _, c := range ln {
			w := RuneWidth(c.Rune)
			at := col
			if w == 0 {
				at = last
			}
			if at >= l.Cols {
				break
			}
			x := pad + at*cw
			fg, bg := resolveCellColors(c)
			if w > 0 && bg != defaultBG {
				bgRect := image.Rect(x, y, min(x+w*cw, l.Width-pad), y+ch)
				draw.Draw(img, bgRect, image.NewUniform(bg), image.Point{}, draw.Src)
			}
			if c.Rune != ' ' {
				if g, ok := glyph(c.Rune); ok {
					if c.Bold {
						d.Face = boldFace
					} else {
						d.Face = face
					}
					d.Src = image.NewUniform(fg)
					d.Dot = fixed.P(x, y+ascent)
					d.DrawString(string(g))
				} else if w > 0 {
					boxRGBA(img, x+1, y+2, x+max(w, 1)*cw-2, y+ch-3, fg)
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

func boxRGBA(img *image.RGBA, x0, y0, x1, y1 int, ink color.RGBA) {
	for x := x0; x <= x1; x++ {
		img.SetRGBA(x, y0, ink)
		img.SetRGBA(x, y1, ink)
	}
	for y := y0; y <= y1; y++ {
		img.SetRGBA(x0, y, ink)
		img.SetRGBA(x1, y, ink)
	}
}
