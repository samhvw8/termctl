package term

import (
	"context"
	"reflect"
	"testing"

	"google.golang.org/protobuf/proto"

	api "github.com/samhvw8/termctl/internal/iterm2api"
)

// A read that fits the pane asks iTerm2 for the screen; a read of more lines than the pane has rows asks
// for the last lines of the buffer (trailing_lines), which reach into the scrollback. iTerm2 refuses a
// LineRange with both set (INVALID_LINE_RANGE), so exactly one is. A pane of unknown height (hidden behind
// a maximized pane) is read from the screen only. Both are the same passive read (HistoryIsSafe).
func TestITerm2CaptureReadsTheScrollbackPastTheScreen(t *testing.T) {
	var asked []*api.LineRange
	conn := &fakeConn{handle: func(r *api.ClientOriginatedMessage) *api.ServerOriginatedMessage {
		asked = append(asked, r.GetGetBufferRequest().GetLineRange())
		var lines []*api.LineContents
		for _, s := range []string{"history 1", "history 2", "screen 1", "screen 2", "", "\x00\x00"} {
			lines = append(lines, &api.LineContents{Text: proto.String(s)})
		}
		return &api.ServerOriginatedMessage{GetBufferResponse: &api.GetBufferResponse{Contents: lines}}
	}}
	b := &ITerm2Backend{connect: func(context.Context) (itermConn, error) { return conn, nil }}
	p := &Pane{ID: "iterm2:S", Backend: "iterm2", Native: "S", Rows: 4}
	got, err := b.Capture(p, 4)
	if err != nil || !asked[0].GetScreenContentsOnly() || asked[0].TrailingLines != nil {
		t.Fatalf("a read that fits: %v %v", asked[0], err)
	}
	if !reflect.DeepEqual(got, []string{"history 1", "history 2", "screen 1", "screen 2"}) {
		t.Fatalf("%q", got)
	}
	got, err = b.Capture(p, 3)
	if err != nil || !asked[1].GetScreenContentsOnly() || !reflect.DeepEqual(got, []string{"history 2", "screen 1", "screen 2"}) {
		t.Fatalf("fewer lines than the screen: %v %q %v", asked[1], got, err)
	}
	if _, err := b.Capture(p, 2000); err != nil || asked[2].GetTrailingLines() != 2000 || asked[2].ScreenContentsOnly != nil {
		t.Fatalf("a history read: %v %v", asked[2], err)
	}
	if _, err := b.Capture(p, 5_000_000); err != nil || asked[3].GetTrailingLines() != maxTrailingLines {
		t.Fatalf("a history read is capped: %v %v", asked[3], err)
	}
	if _, err := b.Capture(&Pane{ID: "iterm2:H", Native: "H"}, 2000); err != nil || !asked[4].GetScreenContentsOnly() {
		t.Fatalf("a pane of unknown height: %v %v", asked[4], err)
	}
	if !b.HistoryIsSafe(p) {
		t.Fatal("iTerm2 reads its own copy of the scrollback: the history is safe")
	}
}

// ListPanes gives each pane its height in rows, so a screen read asks for no more than the screen.
func TestITerm2PanesKnowTheirRows(t *testing.T) {
	conn := &fakeConn{handle: func(r *api.ClientOriginatedMessage) *api.ServerOriginatedMessage {
		if r.ListSessionsRequest != nil {
			return &api.ServerOriginatedMessage{ListSessionsResponse: maximizedResponse()}
		}
		if v := r.GetVariableRequest(); v != nil {
			values := make([]string, len(v.GetGet()))
			for i := range values {
				values[i] = `"no-such-tty"`
			}
			return &api.ServerOriginatedMessage{VariableResponse: &api.VariableResponse{Values: values}}
		}
		return &api.ServerOriginatedMessage{}
	}}
	b := &ITerm2Backend{connect: func(context.Context) (itermConn, error) { return conn, nil }}
	panes, err := b.ListPanes()
	if err != nil {
		t.Fatal(err)
	}
	rows := map[string]int{}
	for _, p := range panes {
		rows[p.Native] = p.Rows
	}
	if want := map[string]int{"max": 50, "p1": 50, "p2": 50, "h1": 0, "h2": 0}; !reflect.DeepEqual(rows, want) {
		t.Fatalf("rows %v, want %v", rows, want)
	}
}

func TestITerm2CaptureStyledMapsCellStyle(t *testing.T) {
	var sawIncludeStyles bool
	conn := &fakeConn{handle: func(r *api.ClientOriginatedMessage) *api.ServerOriginatedMessage {
		req := r.GetGetBufferRequest()
		sawIncludeStyles = req.GetIncludeStyles()
		line1 := &api.LineContents{
			Text: proto.String("RED RGB INV"),
			Style: []*api.CellStyle{
				{FgColor: &api.CellStyle_FgStandard{FgStandard: 1}, Bold: proto.Bool(true), Repeats: proto.Uint32(3)},
				{FgColor: &api.CellStyle_FgAlternate{FgAlternate: api.AlternateColor_DEFAULT}, Repeats: proto.Uint32(1)},
				{
					FgColor: &api.CellStyle_FgRgb{FgRgb: &api.RGBColor{Red: proto.Uint32(10), Green: proto.Uint32(200), Blue: proto.Uint32(30)}},
					BgColor: &api.CellStyle_BgStandard{BgStandard: 4},
					Faint:   proto.Bool(true),
					Repeats: proto.Uint32(3),
				},
				{Repeats: proto.Uint32(1)},
				{Inverse: proto.Bool(true), Repeats: proto.Uint32(3)},
			},
		}
		// Line with code_points_per_cell: wide rune + trailing 0-cp cell, then uninitialized 0-cp cell, then 'Z'.
		line2 := &api.LineContents{
			Text: proto.String("日Z"),
			CodePointsPerCell: []*api.CodePointsPerCell{
				{NumCodePoints: proto.Int32(1), Repeats: proto.Int32(1)},
				{NumCodePoints: proto.Int32(0), Repeats: proto.Int32(2)},
				{NumCodePoints: proto.Int32(1), Repeats: proto.Int32(1)},
			},
			Style: []*api.CellStyle{
				{FgColor: &api.CellStyle_FgStandard{FgStandard: 2}, Repeats: proto.Uint32(2)},
				{BgColor: &api.CellStyle_BgRgb{BgRgb: &api.RGBColor{Red: proto.Uint32(255), Green: proto.Uint32(0), Blue: proto.Uint32(0)}}, Repeats: proto.Uint32(1)},
				{FgColor: &api.CellStyle_FgAlternate{FgAlternate: api.AlternateColor_REVERSED_DEFAULT}, Repeats: proto.Uint32(1)},
			},
		}
		return &api.ServerOriginatedMessage{GetBufferResponse: &api.GetBufferResponse{Contents: []*api.LineContents{line1, line2, {Text: proto.String("   ")}}}}
	}}
	b := &ITerm2Backend{connect: func(context.Context) (itermConn, error) { return conn, nil }}
	p := &Pane{ID: "iterm2:S", Backend: "iterm2", Native: "S", Rows: 10}
	got, err := b.CaptureStyled(p, 10)
	if err != nil {
		t.Fatal(err)
	}
	if !sawIncludeStyles {
		t.Fatal("CaptureStyled did not set include_styles=true")
	}
	if len(got) != 2 {
		t.Fatalf("got %d lines, want 2: %+v", len(got), got)
	}
	if got[0].Plain() != "RED RGB INV" {
		t.Fatalf("line 0 plain = %q", got[0].Plain())
	}
	if got[0][0].FG != IndexColor(1) || !got[0][0].Bold {
		t.Errorf("RED cell: %+v", got[0][0])
	}
	if got[0][4].FG != RGBColor(10, 200, 30) || got[0][4].BG != IndexColor(4) || !got[0][4].Faint {
		t.Errorf("RGB cell: %+v", got[0][4])
	}
	if !got[0][8].Inverse {
		t.Errorf("INV cell: %+v", got[0][8])
	}
	// Line 2: '日' (fg index 2), uninitialized space (bg RGB red), 'Z' (fg reversed default: the default background color).
	if len(got[1]) != 3 || got[1][0].Rune != '日' || got[1][0].FG != IndexColor(2) {
		t.Errorf("line 1 cell 0: %+v", got[1])
	}
	if got[1][1].Rune != ' ' || got[1][1].BG != RGBColor(255, 0, 0) {
		t.Errorf("line 1 cell 1: %+v", got[1][1])
	}
	if got[1][2].Rune != 'Z' || got[1][2].Inverse || got[1][2].FG.Kind != ColorDefaultSwapped {
		t.Errorf("line 1 cell 2: %+v", got[1][2])
	}
}

// A malformed reply with huge repeats is clamped to the line width, not expanded without bound
// (council review F12: 4e9 repeats allocated 4e9 cells).
func TestITerm2StyledLineClampsRepeats(t *testing.T) {
	huge := uint32(4_000_000_000)
	lc := &api.LineContents{
		Text:  proto.String("ab"),
		Style: []*api.CellStyle{{Bold: proto.Bool(true), Repeats: proto.Uint32(huge)}},
		CodePointsPerCell: []*api.CodePointsPerCell{
			{NumCodePoints: proto.Int32(1), Repeats: proto.Int32(2)},
			{NumCodePoints: proto.Int32(0), Repeats: proto.Int32(2_000_000_000)},
		},
	}
	if got := iterm2StyledLine(lc, 80); len(got) != 80 || !got[0].Bold || got[0].Rune != 'a' || got[79].Rune != ' ' {
		t.Fatalf("width 80: %d cells", len(got))
	}
	if got := iterm2StyledLine(lc, 0); len(got) != iterm2MaxCells {
		t.Fatalf("unknown width: %d cells, want %d", len(got), iterm2MaxCells)
	}
	long := &api.LineContents{Text: proto.String("abcdef"), Style: []*api.CellStyle{{Repeats: proto.Uint32(huge)}}}
	if got := iterm2StyledLine(long, 3); got.Plain() != "abcdef" {
		t.Fatalf("text longer than the width is kept: %q", got.Plain())
	}
}

// iTerm2's alternate colors are what they say (council review O5): fg REVERSED_DEFAULT is the default
// background color and keeps an explicit background, bg REVERSED_DEFAULT is the default foreground
// color, and DEFAULT is the default in either role. None of them is an inverse.
func TestITerm2AlternateColors(t *testing.T) {
	alt := func(fg, bg *api.AlternateColor, bgIndex uint32) *api.CellStyle {
		s := &api.CellStyle{Repeats: proto.Uint32(1)}
		if fg != nil {
			s.FgColor = &api.CellStyle_FgAlternate{FgAlternate: *fg}
		}
		if bg != nil {
			s.BgColor = &api.CellStyle_BgAlternate{BgAlternate: *bg}
		} else if bgIndex > 0 {
			s.BgColor = &api.CellStyle_BgStandard{BgStandard: bgIndex}
		}
		return s
	}
	rev, def := api.AlternateColor_REVERSED_DEFAULT, api.AlternateColor_DEFAULT
	swapped := Color{Kind: ColorDefaultSwapped}
	lc := &api.LineContents{Text: proto.String("abcd"), Style: []*api.CellStyle{
		alt(&rev, nil, 4),  // a: fg = default background, bg index 4 kept
		alt(nil, &rev, 0),  // b: bg = default foreground
		alt(&rev, &rev, 0), // c: both swapped
		alt(&def, &def, 0), // d: both default
	}}
	got := iterm2StyledLine(lc, 4)
	want := []Cell{
		{Rune: 'a', FG: swapped, BG: IndexColor(4)},
		{Rune: 'b', BG: swapped},
		{Rune: 'c', FG: swapped, BG: swapped},
		{Rune: 'd'},
	}
	if len(got) != len(want) {
		t.Fatalf("got %+v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("cell %d: got %+v, want %+v", i, got[i], want[i])
		}
	}
}

// A flag in an iTerm2 line is one 2-cell cell holding two regional indicators and a trailing half: it
// maps to 2 cells, not 3 (council review O9). A skin-tone emoji, a ZWJ family and ❤️ likewise.
func TestITerm2FlagAndSkinToneTakeTwoCells(t *testing.T) {
	cpc := func(n, reps int32) *api.CodePointsPerCell {
		return &api.CodePointsPerCell{NumCodePoints: proto.Int32(n), Repeats: proto.Int32(reps)}
	}
	family := string([]rune{0x1f468, 0x200d, 0x1f469, 0x200d, 0x1f467}) // 👨‍👩‍👧, one 2-cell cell
	heart := string([]rune{0x2764, 0xfe0f})                             // ❤️, one 2-cell cell
	lc := &api.LineContents{Text: proto.String("🇻🇳👍🏽" + family + heart + "a"),
		CodePointsPerCell: []*api.CodePointsPerCell{cpc(2, 1), cpc(0, 1), cpc(2, 1), cpc(0, 1), cpc(5, 1), cpc(0, 1), cpc(2, 1), cpc(0, 1), cpc(1, 1)}}
	got := iterm2StyledLine(lc, 9)
	var wd Widths
	n := 0
	for _, c := range got {
		n += wd.Next(c.Rune)
	}
	if n != 9 || got[len(got)-1].Rune != 'a' {
		t.Fatalf("%d cells, want 9: %+v", n, got)
	}
}
