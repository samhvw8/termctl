package term

import (
	"unicode"

	"golang.org/x/text/width"
)

// RuneWidth is the cells a rune takes on a terminal, alone: 0 for a combining mark, a zero-width
// joiner, a variation selector, an emoji skin-tone modifier (it joins the emoji before it) and a
// Hangul medial or final jamo (it joins the syllable's leading jamo); 2 for an East Asian Wide or
// Fullwidth rune (golang.org/x/text/width, the Unicode East Asian Width table) and a regional
// indicator (emoji presentation); else 1. Since Unicode 9 every emoji with emoji presentation is
// Wide there (✅ ❌ ⭐ ⚡ ⏳ ✨ 🚀), so no emoji table is kept beside it; a text-presentation symbol (❤
// ✓ ⏺) and an Ambiguous one (─ ●) take 1, as terminals draw them outside CJK locales. A run of runes
// is measured with Widths, which also pairs regional indicators into flags. The one width rule of
// termctl: look and the iTerm2 cell styles both use it.
func RuneWidth(r rune) int {
	switch {
	case r == 0x200d || unicode.In(r, unicode.Mn, unicode.Me, unicode.Cf) || (r >= 0xfe00 && r <= 0xfe0f):
		return 0
	case r >= 0x1f3fb && r <= 0x1f3ff: // skin-tone modifiers: 👍🏽 is one 2-cell emoji
		return 0
	case (r >= 0x1160 && r <= 0x11ff) || (r >= 0xd7b0 && r <= 0xd7ff): // Hangul medial and final jamo
		return 0
	case isRegionalIndicator(r):
		return 2
	}
	switch width.LookupRune(r).Kind() {
	case width.EastAsianWide, width.EastAsianFullwidth:
		return 2
	}
	return 1
}

func isRegionalIndicator(r rune) bool { return r >= 0x1f1e6 && r <= 0x1f1ff }

// Widths measures runes in order, as a terminal lays them out: RuneWidth, with three rules for
// emoji sequences:
//   - two regional indicators in a row are one flag (🇻🇳) of 2 cells: the second takes 0;
//   - a rune right after a zero-width joiner joins the emoji before it and takes 0, so a ZWJ
//     sequence (👨‍👩‍👧, 🏳️‍🌈) takes the width of its first emoji;
//   - VS16 (U+FE0F) asks for emoji presentation: after a 1-cell rune it adds 1, so ❤️ (U+2764
//     U+FE0F) and 🏳️ take 2; after a wide one it adds nothing.
//
// A text-presentation symbol without VS16 stays 1: ❤ (U+2764 alone) is 1 cell, as terminals draw it,
// and only the VS16 that follows it makes it 2 (Ghostty, kitty, WezTerm and recent iTerm2 widen on
// VS16; a terminal that does not draws ❤️ one cell narrower than this says). The zero value is
// ready; use one per line.
type Widths struct {
	openFlag bool // the last rune was a regional indicator that opened a flag
	afterZWJ bool // the last rune was a zero-width joiner
	clusterW int  // the cells of the emoji or character the runes so far belong to
}

// Next is the cells r takes after the runes given before it.
func (w *Widths) Next(r rune) int {
	if w.afterZWJ {
		w.afterZWJ = r == 0x200d
		w.openFlag = false
		return 0 // joined to the emoji before the joiner
	}
	switch {
	case r == 0x200d:
		w.afterZWJ = true
		return 0
	case r == 0xfe0f:
		if w.clusterW == 1 {
			w.clusterW = 2
			return 1
		}
		return 0
	case isRegionalIndicator(r):
		if w.openFlag {
			w.openFlag = false
			return 0
		}
		w.openFlag, w.clusterW = true, 2
		return 2
	}
	w.openFlag = false
	n := RuneWidth(r)
	if n > 0 {
		w.clusterW = n
	}
	return n
}

// StringWidth is the cells s takes on one line (Widths).
func StringWidth(s string) int {
	var w Widths
	n := 0
	for _, r := range s {
		n += w.Next(r)
	}
	return n
}
