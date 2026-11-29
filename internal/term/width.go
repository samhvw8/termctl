package term

import (
	"unicode"

	"golang.org/x/text/width"
)

// RuneWidth is the cells a rune takes on a terminal: 0 for a combining mark, a zero-width joiner or a
// variation selector, 2 for an East Asian Wide or Fullwidth rune (golang.org/x/text/width, the Unicode
// East Asian Width table), else 1. Since Unicode 9 every emoji with emoji presentation is Wide there
// (✅ ❌ ⭐ ⚡ ⏳ ✨ 🚀), so no emoji table is kept beside it; a text-presentation symbol (❤ ✓ ⏺) and an
// Ambiguous one (─ ●) take 1, as terminals draw them outside CJK locales. The one width rule of
// termctl: look and the iTerm2 cell styles both use it.
func RuneWidth(r rune) int {
	switch {
	case r == 0x200d || unicode.In(r, unicode.Mn, unicode.Me, unicode.Cf) || (r >= 0xfe00 && r <= 0xfe0f):
		return 0
	}
	switch width.LookupRune(r).Kind() {
	case width.EastAsianWide, width.EastAsianFullwidth:
		return 2
	}
	return 1
}
