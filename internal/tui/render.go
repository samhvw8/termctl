package tui

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/samhvw8/termctl/internal/harness"
	"github.com/samhvw8/termctl/internal/term"
)

const (
	ansiReset   = "\x1b[0m"
	ansiBold    = "\x1b[1m"
	ansiDim     = "\x1b[2m"
	ansiRev     = "\x1b[7m"
	ansiRed     = "\x1b[31m"
	ansiGreen   = "\x1b[32m"
	ansiYellow  = "\x1b[33m"
	ansiCyan    = "\x1b[36m"
	wideMinCols = 92
)

// Render draws the full TUI frame for the given terminal dimensions.
func Render(m *Model, width, height int) string {
	if width < 28 {
		width = 28
	}
	if height < 12 {
		height = 12
	}

	var b strings.Builder
	// Header line
	b.WriteString(renderHeader(m, width))
	b.WriteString("\r\n")
	b.WriteString(strings.Repeat("─", width))
	b.WriteString("\r\n")

	footerRows := 2
	if m.PromptKind != promptNone {
		footerRows = 3
	}
	bodyHeight := height - 2 - footerRows
	if bodyHeight < 4 {
		bodyHeight = 4
	}

	if width >= wideMinCols {
		leftW := width * 42 / 100
		if leftW < 34 {
			leftW = 34
		}
		rightW := width - leftW - 3
		leftLines := padLines(renderList(m, leftW, bodyHeight), bodyHeight)
		rightLines := padLines(renderDetail(m, rightW, bodyHeight), bodyHeight)
		for i := 0; i < bodyHeight; i++ {
			b.WriteString(padRight(leftLines[i], leftW))
			b.WriteString(" │ ")
			b.WriteString(rightLines[i])
			b.WriteString("\r\n")
		}
	} else {
		listH := bodyHeight / 2
		if listH < 3 {
			listH = 3
		}
		detH := bodyHeight - listH - 1
		if detH < 3 {
			detH = 3
		}
		leftLines := padLines(renderList(m, width, listH), listH)
		rightLines := padLines(renderDetail(m, width, detH), detH)
		for _, line := range leftLines {
			b.WriteString(line)
			b.WriteString("\r\n")
		}
		b.WriteString(strings.Repeat("─", width))
		b.WriteString("\r\n")
		for _, line := range rightLines {
			b.WriteString(line)
			b.WriteString("\r\n")
		}
	}

	b.WriteString(strings.Repeat("─", width))
	b.WriteString("\r\n")
	if m.PromptKind != promptNone {
		label := "Reply: "
		if m.PromptKind == promptSendPane {
			label = "Send to pane: "
		}
		b.WriteString(truncatePlain(ansiCyan+ansiBold+label+ansiReset+sanitizeTUI(m.PromptBuf)+"_", width))
		b.WriteString("\r\n")
	}
	b.WriteString(renderFooter(m, width))
	return b.String()
}

func renderHeader(m *Model, width int) string {
	tabs := []struct {
		t     Tab
		label string
		count int
	}{
		{TabInbox, "Inbox", len(m.Snap.Inbox)},
		{TabBoard, "Board", len(m.Snap.Board)},
		{TabFleet, "Fleet", len(m.Snap.Fleet)},
	}
	var parts []string
	parts = append(parts, ansiBold+"termctl"+ansiReset)
	for _, tab := range tabs {
		lbl := fmt.Sprintf(" %s(%d) ", tab.label, tab.count)
		if tab.t == m.Tab {
			lbl = ansiRev + ansiBold + lbl + ansiReset
		} else {
			lbl = ansiDim + lbl + ansiReset
		}
		parts = append(parts, lbl)
	}
	if m.Project != "" {
		parts = append(parts, ansiDim+sanitizeTUI(filepath.Base(m.Project))+ansiReset)
	}
	return truncatePlain(strings.Join(parts, " "), width)
}

func renderFooter(m *Model, width int) string {
	if m.Status != "" {
		col := ansiGreen
		if m.IsErr {
			col = ansiRed
		}
		return truncatePlain(col+sanitizeTUI(m.Status)+ansiReset, width)
	}
	var hint string
	switch m.Tab {
	case TabInbox:
		hint = "j/k move · 1-9 pick · a approve · x reject/deny · c reply · d dismiss · p screen · Tab tab · q quit"
	case TabBoard:
		hint = "j/k move · R release open · D mark done · p spec · Tab tab · r refresh · q quit"
	case TabFleet:
		hint = "j/k move · Enter/p read screen · s send · i interrupt · Tab tab · r refresh · q quit"
	}
	return truncatePlain(ansiDim+hint+ansiReset, width)
}

func renderList(m *Model, width, height int) []string {
	switch m.Tab {
	case TabInbox:
		if len(m.Snap.Inbox) == 0 {
			return []string{ansiDim + "(inbox empty — all clear)" + ansiReset}
		}
		return sliceWindow(len(m.Snap.Inbox), m.Sel[TabInbox], height, func(i int, sel bool) string {
			it := m.Snap.Inbox[i]
			prefix := "  "
			if sel {
				prefix = ansiCyan + "> " + ansiReset
			}
			badge := riskTag(it.Risk)
			if it.Source == "dialog" {
				badge = ansiRed + "[DLG]" + ansiReset
			}
			line := fmt.Sprintf("%s%s %s", prefix, badge, sanitizeTUI(it.Title))
			return truncatePlain(line, width)
		})
	case TabBoard:
		if len(m.Snap.Board) == 0 {
			return []string{ansiDim + "(no open factory items)" + ansiReset}
		}
		return sliceWindow(len(m.Snap.Board), m.Sel[TabBoard], height, func(i int, sel bool) string {
			it := m.Snap.Board[i]
			prefix := "  "
			if sel {
				prefix = ansiCyan + "> " + ansiReset
			}
			line := fmt.Sprintf("%s[%s] %s (%s)", prefix, sanitizeTUI(it.Status), sanitizeTUI(it.Title), sanitizeTUI(it.ID))
			return truncatePlain(line, width)
		})
	case TabFleet:
		if len(m.Snap.Fleet) == 0 {
			return []string{ansiDim + "(no live panes)" + ansiReset}
		}
		return sliceWindow(len(m.Snap.Fleet), m.Sel[TabFleet], height, func(i int, sel bool) string {
			fp := m.Snap.Fleet[i]
			prefix := "  "
			if sel {
				prefix = ansiCyan + "> " + ansiReset
			}
			name := fp.Label
			if name == "" {
				name = fp.Title
			}
			if name == "" {
				name = fp.Harness
			}
			line := fmt.Sprintf("%s%s %s [%s]", prefix, sanitizeTUI(term.Cut(fp.Address, 14)), sanitizeTUI(name), sanitizeTUI(fp.Status))
			return truncatePlain(line, width)
		})
	}
	return nil
}

func renderDetail(m *Model, width, height int) []string {
	var lines []string
	switch m.Tab {
	case TabInbox:
		it := m.selectedInbox()
		if it == nil {
			return []string{ansiDim + "Select an item to inspect." + ansiReset}
		}
		lines = append(lines, ansiBold+truncatePlain(sanitizeTUI(it.Title), width)+ansiReset)
		meta := fmt.Sprintf("id:%s  source:%s  risk:%s  status:%s", sanitizeTUI(it.ID), sanitizeTUI(it.Source), sanitizeTUI(it.Risk), sanitizeTUI(it.Status))
		if it.Backend != "" || it.Harness != "" {
			meta += fmt.Sprintf("  %s/%s", sanitizeTUI(it.Backend), sanitizeTUI(it.Harness))
		}
		lines = append(lines, ansiDim+truncatePlain(meta, width)+ansiReset)
		if it.Project != "" {
			lines = append(lines, ansiDim+truncatePlain("project: "+sanitizeTUI(it.Project), width)+ansiReset)
		}
		if it.Summary != "" {
			lines = append(lines, "")
			lines = append(lines, wrapText(it.Summary, width)...)
		}
		if it.Source == "dialog" && it.Dialog != nil {
			dlgLine := "Dialog target: " + sanitizeTUI(it.Dialog.Target) + " (fp " + sanitizeTUI(it.Dialog.Fingerprint) + ")"
			lines = append(lines, "", ansiYellow+truncatePlain(dlgLine, width)+ansiReset)
			lines = append(lines, truncatePlain("Press 1-9 to choose, a=choice 1, x=deny (Esc)", width))
		}
		if it.Ask != nil {
			if len(it.Ask.Options) > 0 {
				lines = append(lines, "")
				for _, opt := range it.Ask.Options {
					star := " "
					if opt.Recommended {
						star = "*"
					}
					desc := ""
					if opt.Description != "" {
						desc = " — " + sanitizeTUI(opt.Description)
					}
					lines = append(lines, wrapText(fmt.Sprintf("%s[%s] %s%s", star, sanitizeTUI(opt.Key), sanitizeTUI(opt.Label), desc), width)...)
				}
			}
			if it.Ask.Artifact != "" {
				lines = append(lines, "", ansiCyan+truncatePlain("artifact: "+sanitizeTUI(it.Ask.Artifact), width)+ansiReset)
			}
			if extra := showAskExtra(it, m.ShowPreview); extra != "" {
				lines = append(lines, "")
				for _, wl := range wrapText(extra, width) {
					lines = append(lines, ansiDim+wl+ansiReset)
				}
			}
		}
		if m.ShowPreview && len(m.PreviewText) > 0 {
			lines = append(lines, "", ansiDim+truncatePlain("--- screen ("+sanitizeTUI(m.PreviewHead)+") ---", width)+ansiReset)
			for _, pl := range m.PreviewText {
				lines = append(lines, truncatePlain(sanitizeTUI(pl), width))
			}
		}
	case TabBoard:
		it := m.selectedBoard()
		if it == nil {
			return []string{ansiDim + "Select a board item to inspect." + ansiReset}
		}
		lines = append(lines, ansiBold+truncatePlain(sanitizeTUI(it.Title), width)+ansiReset)
		lines = append(lines, ansiDim+truncatePlain(fmt.Sprintf("id:%s  status:%s  risk:%s  attempts:%d", sanitizeTUI(it.ID), sanitizeTUI(it.Status), sanitizeTUI(it.Risk), it.Attempts), width)+ansiReset)
		oracleW := width - 8
		if oracleW < 4 {
			oracleW = 4
		}
		lines = append(lines, "", "oracle: "+truncatePlain(sanitizeTUI(it.Oracle), oracleW))
		if len(it.Paths) > 0 {
			lines = append(lines, wrapText("paths: "+strings.Join(it.Paths, ", "), width)...)
		}
		if it.Claim != nil {
			lines = append(lines, ansiYellow+truncatePlain(fmt.Sprintf("claimed by %s (task=%s)", sanitizeTUI(it.Claim.Owner), sanitizeTUI(it.Claim.TaskID)), width)+ansiReset)
		}
		if it.Summary != "" {
			lines = append(lines, "")
			lines = append(lines, wrapText("summary: "+it.Summary, width)...)
		}
		if m.ShowPreview && it.Spec != "" {
			lines = append(lines, "")
			for _, wl := range wrapText(it.Spec, width) {
				lines = append(lines, ansiDim+wl+ansiReset)
			}
		}
	case TabFleet:
		fp := m.selectedFleet()
		if fp == nil {
			return []string{ansiDim + "No panes detected." + ansiReset}
		}
		lines = append(lines, ansiBold+truncatePlain(sanitizeTUI(fp.Address)+" ("+sanitizeTUI(fp.Harness)+")", width)+ansiReset)
		lines = append(lines, ansiDim+truncatePlain(fmt.Sprintf("status:%s  folder:%s", sanitizeTUI(fp.Status), sanitizeTUI(fp.Folder)), width)+ansiReset)
		if fp.Title != "" {
			lines = append(lines, truncatePlain("title: "+sanitizeTUI(fp.Title), width))
		}
		if len(m.PreviewText) > 0 {
			lines = append(lines, "", ansiDim+"--- screen ---"+ansiReset)
			for _, pl := range m.PreviewText {
				lines = append(lines, truncatePlain(sanitizeTUI(pl), width))
			}
		} else {
			lines = append(lines, "", ansiDim+"Press Enter or p to capture screen, s to send." + ansiReset)
		}
	}
	if len(lines) > height {
		lines = lines[:height]
	}
	return lines
}

func showAskExtra(it *harness.UnifiedInboxItem, preview bool) string {
	if it.Ask == nil {
		return ""
	}
	if it.Ask.Answer != nil {
		return "answer: " + harness.FormatReplyNotice(it.Ask)
	}
	if preview && it.Ask.Body != "" {
		return it.Ask.Body
	}
	return ""
}

func riskTag(risk string) string {
	switch risk {
	case "high":
		return ansiRed + "[HI]" + ansiReset
	case "medium":
		return ansiYellow + "[MD]" + ansiReset
	default:
		return ansiGreen + "[LO]" + ansiReset
	}
}

func sliceWindow(total, sel, height int, row func(int, bool) string) []string {
	if height <= 0 || total == 0 {
		return nil
	}
	start := 0
	if sel >= height {
		start = sel - height + 1
	}
	end := start + height
	if end > total {
		end = total
	}
	out := make([]string, 0, end-start)
	for i := start; i < end; i++ {
		out = append(out, row(i, i == sel))
	}
	return out
}

func padLines(lines []string, height int) []string {
	out := make([]string, height)
	for i := 0; i < height && i < len(lines); i++ {
		out[i] = lines[i]
	}
	return out
}

func padRight(s string, width int) string {
	vis := visibleLen(s)
	if vis >= width {
		return s
	}
	return s + strings.Repeat(" ", width-vis)
}

func visibleLen(s string) int {
	n := 0
	inEsc := false
	for _, r := range s {
		if r == '\x1b' {
			inEsc = true
			continue
		}
		if inEsc {
			if (r >= 'A' && r <= 'Z') || (r >= 'a' && r <= 'z') {
				inEsc = false
			}
			continue
		}
		n++
	}
	return n
}

func truncatePlain(s string, max int) string {
	if max <= 0 {
		return ""
	}
	var b strings.Builder
	vis := 0
	inEsc := false
	for _, r := range s {
		if r == '\x1b' {
			inEsc = true
			b.WriteRune(r)
			continue
		}
		if inEsc {
			b.WriteRune(r)
			if (r >= 'A' && r <= 'Z') || (r >= 'a' && r <= 'z') {
				inEsc = false
			}
			continue
		}
		if vis >= max {
			b.WriteString(ansiReset)
			break
		}
		b.WriteRune(r)
		vis++
	}
	return b.String()
}

func sanitizeTUI(s string) string {
	return harness.SanitizeTerminalText(s)
}

func wrapText(s string, width int) []string {
	if width <= 4 {
		return []string{truncatePlain(sanitizeTUI(s), width)}
	}
	var out []string
	for _, para := range strings.Split(s, "\n") {
		words := strings.Fields(sanitizeTUI(para))
		if len(words) == 0 {
			out = append(out, "")
			continue
		}
		cur := words[0]
		for _, w := range words[1:] {
			if len([]rune(cur))+1+len([]rune(w)) <= width {
				cur += " " + w
			} else {
				out = append(out, truncatePlain(cur, width))
				cur = w
			}
		}
		out = append(out, truncatePlain(cur, width))
	}
	return out
}
