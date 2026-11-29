package term

import (
	"reflect"
	"testing"
)

func TestParseANSISGR(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want []StyledLine
	}{
		{
			name: "16 colors standard and bright fg/bg",
			in:   "\x1b[31mR\x1b[42mG\x1b[91mB\x1b[104mC\x1b[39;49mD",
			want: []StyledLine{{
				{Rune: 'R', FG: IndexColor(1)},
				{Rune: 'G', FG: IndexColor(1), BG: IndexColor(2)},
				{Rune: 'B', FG: IndexColor(9), BG: IndexColor(2)},
				{Rune: 'C', FG: IndexColor(9), BG: IndexColor(12)},
				{Rune: 'D'},
			}},
		},
		{
			name: "256 colors semicolon and colon",
			in:   "\x1b[38;5;196mA\x1b[48;5;21mB\x1b[38:5:46mC\x1b[0mD",
			want: []StyledLine{{
				{Rune: 'A', FG: IndexColor(196)},
				{Rune: 'B', FG: IndexColor(196), BG: IndexColor(21)},
				{Rune: 'C', FG: IndexColor(46), BG: IndexColor(21)},
				{Rune: 'D'},
			}},
		},
		{
			name: "truecolor RGB semicolon and colon",
			in:   "\x1b[38;2;10;20;30mA\x1b[48;2;200;100;50mB\x1b[38:2::1:2:3mC\x1b[mD",
			want: []StyledLine{{
				{Rune: 'A', FG: RGBColor(10, 20, 30)},
				{Rune: 'B', FG: RGBColor(10, 20, 30), BG: RGBColor(200, 100, 50)},
				{Rune: 'C', FG: RGBColor(1, 2, 3), BG: RGBColor(200, 100, 50)},
				{Rune: 'D'},
			}},
		},
		{
			name: "bold faint inverse and resets 22 27 0",
			in:   "\x1b[1mA\x1b[2mB\x1b[7mC\x1b[22mD\x1b[27mE",
			want: []StyledLine{{
				{Rune: 'A', Bold: true},
				{Rune: 'B', Bold: true, Faint: true},
				{Rune: 'C', Bold: true, Faint: true, Inverse: true},
				{Rune: 'D', Inverse: true},
				{Rune: 'E'},
			}},
		},
		{
			name: "Rex format vt output",
			in:   "\x1b[0m\x1b[38;5;1mRED\x1b[0m plain \x1b[0m\x1b[1m\x1b[38;5;2mBG\x1b[0m \x1b[0m\x1b[7mI\x1b[0m",
			want: []StyledLine{{
				{Rune: 'R', FG: IndexColor(1)},
				{Rune: 'E', FG: IndexColor(1)},
				{Rune: 'D', FG: IndexColor(1)},
				{Rune: ' '}, {Rune: 'p'}, {Rune: 'l'}, {Rune: 'a'}, {Rune: 'i'}, {Rune: 'n'}, {Rune: ' '},
				{Rune: 'B', FG: IndexColor(2), Bold: true},
				{Rune: 'G', FG: IndexColor(2), Bold: true},
				{Rune: ' '},
				{Rune: 'I', Inverse: true},
			}},
		},
		{
			name: "style carries across newlines and skips non-SGR escapes",
			in:   "\x1b[31mA\x1b[2K\nB\x1b]0;title\x07C\x1b(BD",
			want: []StyledLine{
				{{Rune: 'A', FG: IndexColor(1)}},
				{
					{Rune: 'B', FG: IndexColor(1)},
					{Rune: 'C', FG: IndexColor(1)},
					{Rune: 'D', FG: IndexColor(1)},
				},
			},
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := ParseANSI(c.in)
			if !reflect.DeepEqual(got, c.want) {
				t.Fatalf("got  %+v\nwant %+v", got, c.want)
			}
		})
	}
}

func TestParseANSIMalformedNeverPanics(t *testing.T) {
	inputs := []string{
		"",
		"\x1b",
		"\x1b[",
		"\x1b[38",
		"\x1b[38;5",
		"\x1b[38;5;999mX",
		"\x1b[38;2;1;2mX",
		"\x1b[38;2;a;b;cmX",
		"\x1b[38:2:1mX",
		"\x1b[48:5:badmX",
		"\x1b[???;foo;bar;mX",
		"\x1b]0;unterminated osc",
		"\x1bPunterminated dcs",
		"\x1b(",
		"\x00\x1b[31m\x00",
	}
	for _, in := range inputs {
		lines := ParseANSI(in)
		_ = TrimStyledScreen(lines, 10)
	}
}

func TestTrimStyledScreenMatchesTrimScreen(t *testing.T) {
	raw := []StyledLine{
		ParseANSI("line 1   ")[0],
		ParseANSI("\x1b[31mline 2\x1b[0m\t\r")[0],
		ParseANSI("line 3\x00\x00")[0],
		ParseANSI("   ")[0],
		nil,
	}
	got := TrimStyledScreen(raw, 2)
	if len(got) != 2 || got[0].Plain() != "line 2" || got[1].Plain() != "line 3" {
		t.Fatalf("got %+v", got)
	}
	if got[0][0].FG != IndexColor(1) {
		t.Fatalf("lost color on line 2: %+v", got[0][0])
	}
	// Trailing space with non-default background is preserved.
	bgLine := TrimStyledScreen(ParseANSI("A\x1b[41m \x1b[0m  "), 5)
	if len(bgLine) != 1 || len(bgLine[0]) != 2 || bgLine[0][1].BG != IndexColor(1) {
		t.Fatalf("colored trailing space dropped: %+v", bgLine)
	}
}

// SGR 58 (underline color) takes arguments as 38 does; they are not codes. A private CSI ending in m is
// not SGR (council review F9).
func TestParseANSIUnderlineColorAndPrivateCSI(t *testing.T) {
	cases := []struct {
		name, in string
		want     StyledLine
	}{
		{"58;5;1 is not bold", "\x1b[58;5;1mA", StyledLine{{Rune: 'A'}}},
		{"58;2;0;0;0 is not faint and reset", "\x1b[31m\x1b[58;2;0;0;0mA", StyledLine{{Rune: 'A', FG: IndexColor(1)}}},
		{"58 then a real code", "\x1b[58;5;9;1mA", StyledLine{{Rune: 'A', Bold: true}}},
		{"58 colon form", "\x1b[58:2::1:2:3;7mA", StyledLine{{Rune: 'A', Inverse: true}}},
		{"59 changes nothing", "\x1b[1;59mA", StyledLine{{Rune: 'A', Bold: true}}},
		{"private > is not SGR", "\x1b[1m\x1b[>4;2mA", StyledLine{{Rune: 'A', Bold: true}}},
		{"private ? is not SGR", "\x1b[1m\x1b[?0mA", StyledLine{{Rune: 'A', Bold: true}}},
		{"private < and = are not SGR", "\x1b[<2m\x1b[=7mA", StyledLine{{Rune: 'A'}}},
		{"an intermediate byte is not SGR", "\x1b[1m\x1b[0 mA", StyledLine{{Rune: 'A', Bold: true}}},
	}
	for _, c := range cases {
		got := ParseANSI(c.in)
		if len(got) != 1 || !reflect.DeepEqual(got[0], c.want) {
			t.Errorf("%s: %+v, want %+v", c.name, got, c.want)
		}
	}
}
