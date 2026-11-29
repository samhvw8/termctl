package term

import (
	"strconv"
	"strings"
	"unicode/utf8"
)

// ColorKind says how a Cell's foreground or background color is represented.
type ColorKind uint8

const (
	ColorDefault ColorKind = iota
	ColorIndex             // xterm 256-color palette index (0..255)
	ColorRGB               // 24-bit truecolor RGB
	// ColorDefaultSwapped is the other role's default color: as FG the default background, as BG the
	// default foreground (iTerm2's REVERSED_DEFAULT alternate color).
	ColorDefaultSwapped
)

// Color is a terminal cell's foreground or background color.
type Color struct {
	Kind    ColorKind
	Index   uint8
	R, G, B uint8
}

func IndexColor(i uint8) Color     { return Color{Kind: ColorIndex, Index: i} }
func RGBColor(r, g, b uint8) Color { return Color{Kind: ColorRGB, R: r, G: g, B: b} }

// Cell is one rune on a terminal line together with its visual attributes.
type Cell struct {
	Rune    rune
	FG, BG  Color
	Bold    bool
	Faint   bool
	Inverse bool
}

// StyledLine is one captured line of styled cells.
type StyledLine []Cell

// Plain returns the unstyled text of the line.
func (l StyledLine) Plain() string {
	var b strings.Builder
	b.Grow(len(l))
	for _, c := range l {
		b.WriteRune(c.Rune)
	}
	return b.String()
}

// StyledCapturer is an optional backend interface for capturing a pane's screen with cell colors
// and text attributes. Backends that do not implement it (hc, Ghostty) render in grayscale.
type StyledCapturer interface {
	CaptureStyled(p *Pane, lines int) ([]StyledLine, error)
}

// TrimStyledScreen applies the same trimming and line selection as TrimScreen: replaces NUL with
// space, drops trailing whitespace cells with no visible background, drops trailing blank lines,
// and keeps the last n lines.
func TrimStyledScreen(lines []StyledLine, n int) []StyledLine {
	out := make([]StyledLine, len(lines))
	for i, ln := range lines {
		cells := make(StyledLine, len(ln))
		for j, c := range ln {
			if c.Rune == 0 {
				c.Rune = ' '
			}
			cells[j] = c
		}
		for len(cells) > 0 {
			last := cells[len(cells)-1]
			if (last.Rune == ' ' || last.Rune == '\t' || last.Rune == '\r') && last.BG.Kind == ColorDefault && !last.Inverse {
				cells = cells[:len(cells)-1]
				continue
			}
			break
		}
		out[i] = cells
	}
	for len(out) > 0 && len(out[len(out)-1]) == 0 {
		out = out[:len(out)-1]
	}
	if n >= 0 && len(out) > n {
		out = out[len(out)-n:]
	}
	return out
}

type sgrState struct {
	fg, bg  Color
	bold    bool
	faint   bool
	inverse bool
}

// ParseANSI parses terminal output containing ANSI SGR escape sequences into StyledLines.
// Supports 16-color, 256-color, and 24-bit truecolor SGR codes, plus bold/faint/inverse and
// standard resets (0, 1, 2, 7, 22, 27, 39, 49). Non-SGR and malformed sequences are skipped
// cleanly without panicking.
func ParseANSI(s string) []StyledLine {
	var lines []StyledLine
	var cur StyledLine
	var st sgrState

	for i := 0; i < len(s); {
		b := s[i]
		if b == '\n' {
			lines = append(lines, cur)
			cur = nil
			i++
			continue
		}
		if b == 0x1b {
			i = consumeEscape(s, i, &st)
			continue
		}
		r, size := utf8.DecodeRuneInString(s[i:])
		if r == 0 {
			r = ' '
		}
		cur = append(cur, Cell{
			Rune:    r,
			FG:      st.fg,
			BG:      st.bg,
			Bold:    st.bold,
			Faint:   st.faint,
			Inverse: st.inverse,
		})
		i += size
	}
	lines = append(lines, cur)
	return lines
}

// consumeEscape advances past an escape sequence starting at s[i] == 0x1b.
func consumeEscape(s string, i int, st *sgrState) int {
	i++ // skip ESC
	if i >= len(s) {
		return i
	}
	switch s[i] {
	case '[': // CSI
		i++
		start := i
		for i < len(s) && (s[i] >= 0x20 && s[i] <= 0x3f) {
			i++
		}
		if i >= len(s) {
			return i
		}
		final := s[i]
		params := s[start:i]
		i++
		if final == 'm' && isSGR(params) {
			applySGR(params, st)
		}
		return i
	case ']': // OSC: terminated by BEL or ST (ESC \)
		i++
		for i < len(s) {
			if s[i] == 0x07 {
				return i + 1
			}
			if s[i] == 0x1b && i+1 < len(s) && s[i+1] == '\\' {
				return i + 2
			}
			i++
		}
		return i
	case 'P', 'X', '^', '_': // DCS, SOS, PM, APC: terminated by ST
		i++
		for i < len(s) {
			if s[i] == 0x1b && i+1 < len(s) && s[i+1] == '\\' {
				return i + 2
			}
			i++
		}
		return i
	case '(', ')', '*', '+': // charset designation: 1 extra byte
		i++
		if i < len(s) {
			i++
		}
		return i
	default:
		return i + 1
	}
}

// isSGR: a CSI ending in m is SGR only without a private prefix (< = > ?) and without intermediate
// bytes. ESC[>4;2m (xterm modifyOtherKeys) is not a style: read as SGR it set faint (council review F9).
func isSGR(params string) bool {
	if params != "" && strings.ContainsRune("<=>?", rune(params[0])) {
		return false
	}
	for i := 0; i < len(params); i++ {
		if params[i] < 0x30 {
			return false
		}
	}
	return true
}

func applySGR(params string, st *sgrState) {
	if params == "" {
		*st = sgrState{}
		return
	}
	toks := strings.Split(params, ";")
	for i := 0; i < len(toks); i++ {
		tok := toks[i]
		if strings.ContainsRune(tok, ':') {
			applyColonColor(tok, st)
			continue
		}
		code := 0
		if tok != "" {
			v, err := strconv.Atoi(tok)
			if err != nil {
				continue
			}
			code = v
		}
		switch {
		case code == 0:
			*st = sgrState{}
		case code == 1:
			st.bold = true
		case code == 2:
			st.faint = true
		case code == 7:
			st.inverse = true
		case code == 22:
			st.bold = false
			st.faint = false
		case code == 27:
			st.inverse = false
		case code >= 30 && code <= 37:
			st.fg = IndexColor(uint8(code - 30))
		case code == 38:
			i = applyExtendedColor(toks, i, &st.fg)
		case code == 39:
			st.fg = Color{}
		case code >= 40 && code <= 47:
			st.bg = IndexColor(uint8(code - 40))
		case code == 48:
			i = applyExtendedColor(toks, i, &st.bg)
		case code == 49:
			st.bg = Color{}
		case code == 58: // underline color, not drawn: its arguments are consumed, not read as codes
			var ul Color
			i = applyExtendedColor(toks, i, &ul)
		case code == 59: // default underline color: nothing to undo
		case code >= 90 && code <= 97:
			st.fg = IndexColor(uint8(code - 90 + 8))
		case code >= 100 && code <= 107:
			st.bg = IndexColor(uint8(code - 100 + 8))
		}
	}
}

func parseByte(s string) (uint8, bool) {
	v, err := strconv.Atoi(s)
	if err != nil || v < 0 || v > 255 {
		return 0, false
	}
	return uint8(v), true
}

// applyExtendedColor parses 38;5;n / 38;2;r;g;b (and 48;...) starting at toks[i].
// Returns the updated index i.
func applyExtendedColor(toks []string, i int, dst *Color) int {
	if i+1 >= len(toks) {
		return i
	}
	switch toks[i+1] {
	case "5":
		if i+2 >= len(toks) {
			return i + 1
		}
		if idx, ok := parseByte(toks[i+2]); ok {
			*dst = IndexColor(idx)
		}
		return i + 2
	case "2":
		if i+4 >= len(toks) {
			return len(toks) - 1
		}
		r, okR := parseByte(toks[i+2])
		g, okG := parseByte(toks[i+3])
		b, okB := parseByte(toks[i+4])
		if okR && okG && okB {
			*dst = RGBColor(r, g, b)
		}
		return i + 4
	}
	return i
}

// applyColonColor parses ISO-8613-3 colon-separated extended colors (38:5:n, 38:2:r:g:b, 38:2::r:g:b).
func applyColonColor(tok string, st *sgrState) {
	parts := strings.Split(tok, ":")
	if len(parts) < 3 {
		return
	}
	var dst *Color
	switch parts[0] {
	case "38":
		dst = &st.fg
	case "48":
		dst = &st.bg
	default:
		return
	}
	switch parts[1] {
	case "5":
		if idx, ok := parseByte(parts[2]); ok {
			*dst = IndexColor(idx)
		}
	case "2":
		off := 2
		if len(parts) >= 6 { // 38:2:<colorspace>:r:g:b
			off = 3
		}
		if len(parts) < off+3 {
			return
		}
		r, okR := parseByte(parts[off])
		g, okG := parseByte(parts[off+1])
		b, okB := parseByte(parts[off+2])
		if okR && okG && okB {
			*dst = RGBColor(r, g, b)
		}
	}
}
