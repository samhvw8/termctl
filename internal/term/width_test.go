package term

import "testing"

// Wide emoji take two cells: with width 1 every cell after them shifted on tmux and Rex
// (council review F8). The rule is shared with the iTerm2 cell styles.
func TestRuneWidth(t *testing.T) {
	cases := []struct {
		r rune
		w int
	}{
		{'a', 1}, {'─', 1}, {'●', 1}, {'❯', 1}, {'⏺', 1}, {'✓', 1}, {'❤', 1}, {0x303f, 1},
		{'日', 2}, {'한', 2}, {0x1100, 2}, {'Ａ', 2},
		{'✅', 2}, {'❌', 2}, {'⭐', 2}, {'🚀', 2}, {'✨', 2}, {'⚡', 2}, {'⏳', 2}, {'👍', 2}, {'🫠', 2},
		{0x301, 0}, {0x200d, 0}, {0xfe0f, 0},
		// council review O9: skin tones and medial or final jamo join the rune before them; a lone
		// regional indicator has emoji presentation
		{0x1f3fb, 0}, {0x1f3fd, 0}, {0x1f3ff, 0}, {0x1160, 0}, {0x1161, 0}, {0x11ab, 0}, {0x11ff, 0}, {0xd7b0, 0}, {0xd7fb, 0},
		{0x1f1fb, 2}, {0x115f, 2},
	}
	for _, c := range cases {
		if got := RuneWidth(c.r); got != c.w {
			t.Errorf("%c %U: width %d, want %d", c.r, c.r, got, c.w)
		}
	}
}

// Sequences take what terminals draw (council review O9): a skin-tone emoji 2, a flag 2, two flags 4,
// a syllable written as jamo 2, and the measure restarts with each Widths.
func TestStringWidth(t *testing.T) {
	jamo := string([]rune{0x1112, 0x1161, 0x11ab}) // 한 as leading, medial and final jamo
	accent := string([]rune{'e', 0x301})
	heart := string([]rune{0x2764, 0xfe0f})                             // ❤️: VS16 asks for emoji presentation
	family := string([]rune{0x1f468, 0x200d, 0x1f469, 0x200d, 0x1f467}) // 👨‍👩‍👧
	rainbow := string([]rune{0x1f3f3, 0xfe0f, 0x200d, 0x1f308})         // 🏳️‍🌈
	star := string([]rune{0x2b50, 0xfe0f})                              // ⭐️: already wide
	cases := []struct {
		s string
		w int
	}{
		{"👍🏽", 2}, {"👍🏽x", 3}, {"🇻🇳", 2}, {"🇻🇳🇺🇸", 4}, {"🇻", 2}, {"🇻🇳🇺", 4}, {"a🇻🇳b", 4},
		{jamo, 2}, {"한", 2}, {accent, 1}, {"❤", 1}, {heart, 2}, {star, 2},
		// round 2 of the review: a rune after a zero-width joiner joins the emoji before it
		{family, 2}, {family + "x", 3}, {rainbow, 2}, {"a" + rainbow + "b", 4},
	}
	for _, c := range cases {
		if got := StringWidth(c.s); got != c.w {
			t.Errorf("%q: width %d, want %d", c.s, got, c.w)
		}
	}
}
