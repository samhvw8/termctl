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
	}
	for _, c := range cases {
		if got := RuneWidth(c.r); got != c.w {
			t.Errorf("%c %U: width %d, want %d", c.r, c.r, got, c.w)
		}
	}
}
