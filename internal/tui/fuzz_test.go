package tui

import (
	"strings"
	"testing"

	"github.com/samhvw8/termctl/internal/harness"
)

func FuzzParseKeys(f *testing.F) {
	f.Add([]byte("j"))
	f.Add([]byte("\x1b[A\x1b[B\x1b[Z"))
	f.Add([]byte("\x1b"))
	f.Add([]byte("\x1b["))
	f.Add([]byte("\x7f\r\n\t\x03"))
	f.Add([]byte{0xff, 0xfe, 0x1b, '[', '1', ';', '5', 'D'})

	f.Fuzz(func(t *testing.T, buf []byte) {
		events := ParseKeys(buf)
		if len(buf) > 0 && len(events) == 0 {
			// Ensure we only inspect well-formedness; ParseKeys should never panic.
			_ = events
		}
	})
}

func FuzzRenderAndHandleKey(f *testing.F) {
	f.Add(50, 24, 0, "Title\x1b[31mRED\x1b[0m", "Summary\x1b]52;c;YQ==\x07\nLine2", "oracle\x07", "body\nmore", "j")
	f.Add(120, 36, 1, "Board \r\n\t Spec", "Line1\nLine2", "go test ./...", "Spec\x1b[2Jclear", "\x1b[B")
	f.Add(10, 5, 2, "\x1b[33mpane\x1b[0m", "x", "", "", "p")

	f.Fuzz(func(t *testing.T, w, h, tabInt int, title, summary, oracle, body, keysRaw string) {
		p := seededProvider()
		p.snap.Inbox = append(p.snap.Inbox, harness.UnifiedInboxItem{
			ID:      "ask-fuzz-1",
			Source:  "ask",
			Risk:    "high",
			Status:  "pending",
			Title:   title,
			Summary: summary,
			Project: "/tmp/" + title,
			Ask: &harness.AskItem{
				ID:       "ask-fuzz-1",
				Title:    title,
				Summary:  summary,
				Body:     body,
				Artifact: "/tmp/" + title + ".md",
				Options: []harness.AskOption{
					{Key: "1", Label: title, Description: summary, Recommended: true},
				},
			},
		})
		p.snap.Board = append(p.snap.Board, &harness.BoardItem{
			ID:      "bd-fuzz-1",
			Title:   title,
			Status:  "open",
			Risk:    "high",
			Oracle:  oracle,
			Spec:    body,
			Summary: summary,
			Paths:   []string{oracle},
		})
		p.snap.Fleet = append(p.snap.Fleet, FleetPane{
			Address: "1",
			Harness: "claude",
			Status:  "idle",
			Title:   title,
			Label:   summary,
			Folder:  "/tmp/" + title,
		})

		m := NewModel(p, Tab(absMod(tabInt, 3)), "/tmp/"+title)
		m.ShowPreview = true
		m.PreviewHead = title
		m.PreviewText = []string{title, body}

		for _, ev := range ParseKeys([]byte(keysRaw)) {
			if len(keysRaw) > 0 && (ev.Rune == 'q' || ev.Rune == 'a' || ev.Rune == 'x' || ev.Rune == 'd') {
				continue
			}
			m.HandleKey(ev)
		}

		out := Render(m, w, h)
		if strings.Contains(out, "\x1b]") || strings.Contains(out, "\x07") || strings.Contains(out, "\x1b[2J") {
			t.Fatalf("rendered frame leaked untrusted OSC/BEL/clear sequence: %q", out)
		}
	})
}

func absMod(v, mod int) int {
	if v < 0 {
		v = -v
	}
	return v % mod
}

func TestRenderSanitizesUntrustedANSIAndControlBytes(t *testing.T) {
	t.Parallel()
	p := &fakeProvider{
		snap: Snapshot{
			Inbox: []harness.UnifiedInboxItem{{
				ID:      "ask-xss",
				Source:  "ask",
				Risk:    "high",
				Status:  "pending",
				Title:   "Click\x1b]52;c;ZWNobyBwd25lZA==\x07Me\x1b[31m!",
				Summary: "line1\x1b[2Jline2\rline3",
				Ask: &harness.AskItem{
					ID:   "ask-xss",
					Body: "Body\nwith\x07bell\nand\x1b[1Aup",
				},
			}},
			Board: []*harness.BoardItem{{
				ID:     "bd-1",
				Title:  "Spec\x1b[31mRed",
				Status: "open",
				Oracle: "go test\r\n",
				Spec:   "spec1\n\x1b]0;title\x07spec2",
			}},
		},
	}
	for _, tab := range []Tab{TabInbox, TabBoard} {
		m := NewModel(p, tab, "")
		m.ShowPreview = true
		for _, dims := range [][2]int{{28, 12}, {50, 24}, {120, 36}} {
			out := Render(m, dims[0], dims[1])
			if strings.Contains(out, "\x1b]") || strings.Contains(out, "\x07") || strings.Contains(out, "\x1b[2J") || strings.Contains(out, "\x1b[1A") {
				t.Fatalf("tab=%v dims=%v leaked escape sequence: %q", tab, dims, out)
			}
		}
	}
}
