package tui

import (
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/samhvw8/termctl/internal/term"
)

// ConfigItem represents one editable setting inside a ConfigScope.
type ConfigItem struct {
	FullKey     string
	ShortKey    string
	Value       string
	Default     string
	Source      string
	ValuesHint  string
	About       string
	Options     []string
	AllowCustom bool
	EnvVar      string
	EnvOverride string
}

// ConfigScope groups related settings (global or one harness profile).
type ConfigScope struct {
	Name       string
	Title      string
	Customized bool
	Items      []ConfigItem
}

// ConfigProvider loads, validates, writes, and resets settings for the interactive config editor.
type ConfigProvider interface {
	Path() string
	Load() ([]ConfigScope, error)
	Set(fullKey, value string) (envWarn string, err error)
	Unset(fullKey string) error
}

type configFocus int

const (
	focusScopes configFocus = iota
	focusSettings
)

type configPrompt int

const (
	cfgPromptNone configPrompt = iota
	cfgPromptEdit
	cfgPromptFilter
)

// ConfigModel holds the pure state machine for the interactive config editor.
type ConfigModel struct {
	provider ConfigProvider
	path     string

	AllScopes []ConfigScope
	Scopes    []ConfigScope

	Focus     configFocus
	ScopeIdx  int
	ItemIdx   int
	Filter    string
	Prompt    configPrompt
	PromptBuf string

	Status    string
	StatusErr bool
	Quit      bool
}

// NewConfigModel loads scopes from p and positions the cursor on initialScope (when non-empty).
func NewConfigModel(p ConfigProvider, initialScope string) (*ConfigModel, error) {
	m := &ConfigModel{
		provider: p,
		path:     p.Path(),
		Focus:    focusScopes,
	}
	if err := m.reload(initialScope, ""); err != nil {
		return nil, err
	}
	if initialScope != "" {
		for i, s := range m.Scopes {
			if s.Name == initialScope {
				m.ScopeIdx = i
				m.Focus = focusSettings
				break
			}
		}
	}
	return m, nil
}

func (m *ConfigModel) reload(keepScope, keepKey string) error {
	scopes, err := m.provider.Load()
	if err != nil {
		return err
	}
	m.AllScopes = scopes
	m.applyFilter(keepScope, keepKey)
	return nil
}

func (m *ConfigModel) applyFilter(keepScope, keepKey string) {
	q := strings.ToLower(strings.TrimSpace(m.Filter))
	m.Scopes = nil
	for _, s := range m.AllScopes {
		if q == "" || strings.Contains(strings.ToLower(s.Name), q) || strings.Contains(strings.ToLower(s.Title), q) {
			m.Scopes = append(m.Scopes, s)
		}
	}
	if len(m.Scopes) == 0 {
		m.ScopeIdx = 0
		m.ItemIdx = 0
		return
	}
	if keepScope != "" {
		for i, s := range m.Scopes {
			if s.Name == keepScope {
				m.ScopeIdx = i
				break
			}
		}
	}
	if m.ScopeIdx >= len(m.Scopes) {
		m.ScopeIdx = len(m.Scopes) - 1
	}
	if m.ScopeIdx < 0 {
		m.ScopeIdx = 0
	}
	items := m.Scopes[m.ScopeIdx].Items
	if keepKey != "" {
		for i, it := range items {
			if it.FullKey == keepKey {
				m.ItemIdx = i
				break
			}
		}
	}
	if m.ItemIdx >= len(items) {
		m.ItemIdx = max(0, len(items)-1)
	}
	if m.ItemIdx < 0 {
		m.ItemIdx = 0
	}
}

func (m *ConfigModel) currentScope() *ConfigScope {
	if m.ScopeIdx < 0 || m.ScopeIdx >= len(m.Scopes) {
		return nil
	}
	return &m.Scopes[m.ScopeIdx]
}

func (m *ConfigModel) currentItem() *ConfigItem {
	s := m.currentScope()
	if s == nil || m.ItemIdx < 0 || m.ItemIdx >= len(s.Items) {
		return nil
	}
	return &s.Items[m.ItemIdx]
}

// HandleKey updates the model state for one decoded keystroke.
func (m *ConfigModel) HandleKey(k KeyEvent) {
	if k.Kind == KeyCtrlC {
		m.Quit = true
		return
	}
	if m.Prompt != cfgPromptNone {
		m.handlePromptKey(k)
		return
	}
	switch k.Kind {
	case KeyEsc:
		m.Quit = true
	case KeyTab:
		if m.Focus == focusScopes {
			m.Focus = focusSettings
		} else {
			m.Focus = focusScopes
		}
	case KeyUp:
		m.move(-1)
	case KeyDown:
		m.move(1)
	case KeyLeft:
		if m.Focus == focusSettings {
			m.cycleCurrent(-1)
		}
	case KeyRight:
		if m.Focus == focusScopes {
			m.Focus = focusSettings
		} else {
			m.cycleCurrent(1)
		}
	case KeyEnter:
		if m.Focus == focusScopes {
			if m.currentScope() != nil {
				m.Focus = focusSettings
			}
			return
		}
		it := m.currentItem()
		if it == nil {
			return
		}
		if it.AllowCustom {
			m.Prompt = cfgPromptEdit
			m.PromptBuf = it.Value
			m.setStatus("Editing "+it.FullKey+" ("+it.ValuesHint+")", false)
		} else {
			m.cycleCurrent(1)
		}
	case KeyBackspace:
		if m.Focus == focusSettings {
			m.unsetCurrent()
		}
	case KeyRune:
		switch k.Rune {
		case 'q':
			m.Quit = true
		case 'j':
			m.move(1)
		case 'k':
			m.move(-1)
		case 'h':
			if m.Focus == focusSettings {
				m.Focus = focusScopes
			}
		case 'l':
			if m.Focus == focusScopes && m.currentScope() != nil {
				m.Focus = focusSettings
			}
		case ' ':
			if m.Focus == focusSettings {
				m.cycleCurrent(1)
			} else if m.currentScope() != nil {
				m.Focus = focusSettings
			}
		case 'u':
			if m.Focus == focusSettings {
				m.unsetCurrent()
			}
		case 'e':
			if m.Focus == focusSettings {
				if it := m.currentItem(); it != nil && it.AllowCustom {
					m.Prompt = cfgPromptEdit
					m.PromptBuf = it.Value
					m.setStatus("Editing "+it.FullKey+" ("+it.ValuesHint+")", false)
				} else if it != nil {
					m.cycleCurrent(1)
				}
			}
		case '/':
			m.Prompt = cfgPromptFilter
			m.PromptBuf = m.Filter
			m.setStatus("Filter scopes (Enter jump, Esc clear)", false)
		}
	}
}

func (m *ConfigModel) handlePromptKey(k KeyEvent) {
	switch k.Kind {
	case KeyEsc:
		if m.Prompt == cfgPromptFilter {
			m.Filter = ""
			m.applyFilter("", "")
			m.setStatus("Filter cleared", false)
		} else {
			m.setStatus("Edit cancelled", false)
		}
		m.Prompt = cfgPromptNone
		m.PromptBuf = ""
	case KeyEnter:
		buf := m.PromptBuf
		kind := m.Prompt
		m.Prompt = cfgPromptNone
		m.PromptBuf = ""
		if kind == cfgPromptFilter {
			m.Filter = strings.TrimSpace(buf)
			m.applyFilter("", "")
			if m.Filter == "" {
				m.setStatus("Filter cleared", false)
			} else if len(m.Scopes) == 0 {
				m.setStatus("No scope matches "+m.Filter, true)
			} else {
				m.Focus = focusSettings
				m.setStatus(fmt.Sprintf("Filtered to %d scope(s)", len(m.Scopes)), false)
			}
			return
		}
		m.saveCurrent(strings.TrimSpace(buf))
	case KeyBackspace:
		r := []rune(m.PromptBuf)
		if len(r) > 0 {
			m.PromptBuf = string(r[:len(r)-1])
		}
	case KeyRune:
		m.PromptBuf += string(k.Rune)
	}
}

func (m *ConfigModel) move(delta int) {
	if m.Focus == focusScopes {
		if len(m.Scopes) == 0 {
			return
		}
		n := m.ScopeIdx + delta
		if n < 0 {
			n = 0
		}
		if n >= len(m.Scopes) {
			n = len(m.Scopes) - 1
		}
		if n != m.ScopeIdx {
			m.ScopeIdx = n
			m.ItemIdx = 0
		}
		return
	}
	s := m.currentScope()
	if s == nil || len(s.Items) == 0 {
		return
	}
	n := m.ItemIdx + delta
	if n < 0 {
		n = 0
	}
	if n >= len(s.Items) {
		n = len(s.Items) - 1
	}
	m.ItemIdx = n
}

func (m *ConfigModel) cycleCurrent(delta int) {
	it := m.currentItem()
	if it == nil {
		return
	}
	if len(it.Options) == 0 {
		m.Prompt = cfgPromptEdit
		m.PromptBuf = it.Value
		m.setStatus("Editing "+it.FullKey+" ("+it.ValuesHint+")", false)
		return
	}
	idx := -1
	for i, opt := range it.Options {
		if strings.EqualFold(opt, it.Value) {
			idx = i
			break
		}
	}
	var next string
	if idx < 0 {
		if delta >= 0 {
			next = it.Options[0]
		} else {
			next = it.Options[len(it.Options)-1]
		}
	} else {
		n := (idx + delta + len(it.Options)) % len(it.Options)
		next = it.Options[n]
	}
	m.saveCurrent(next)
}

func (m *ConfigModel) saveCurrent(value string) {
	s := m.currentScope()
	it := m.currentItem()
	if s == nil || it == nil {
		return
	}
	scopeName, fullKey := s.Name, it.FullKey
	envWarn, err := m.provider.Set(fullKey, value)
	if err != nil {
		m.setStatus(err.Error(), true)
		return
	}
	if rerr := m.reload(scopeName, fullKey); rerr != nil {
		m.setStatus(rerr.Error(), true)
		return
	}
	after := m.currentItem()
	shown := value
	if after != nil {
		shown = after.Value
	}
	msg := fmt.Sprintf("Saved %s = %s", fullKey, shown)
	if envWarn != "" {
		msg += " (" + envWarn + ")"
	}
	m.setStatus(msg, false)
}

func (m *ConfigModel) unsetCurrent() {
	s := m.currentScope()
	it := m.currentItem()
	if s == nil || it == nil {
		return
	}
	scopeName, fullKey := s.Name, it.FullKey
	if err := m.provider.Unset(fullKey); err != nil {
		m.setStatus(err.Error(), true)
		return
	}
	if rerr := m.reload(scopeName, fullKey); rerr != nil {
		m.setStatus(rerr.Error(), true)
		return
	}
	after := m.currentItem()
	defText := ""
	if after != nil {
		defText = after.Value
		if after.Source != "" {
			defText += " (" + after.Source + ")"
		}
	}
	if defText != "" {
		m.setStatus(fmt.Sprintf("Reset %s -> %s", fullKey, defText), false)
	} else {
		m.setStatus("Unset "+fullKey, false)
	}
}

func (m *ConfigModel) setStatus(msg string, isErr bool) {
	m.Status = msg
	m.StatusErr = isErr
}

// RenderConfig renders the interactive config editor for the given terminal size.
func RenderConfig(m *ConfigModel, width, height int) string {
	if width < 32 {
		width = 32
	}
	if height < 12 {
		height = 12
	}

	var b strings.Builder
	title := ansiBold + ansiCyan + "termctl config edit" + ansiReset + "  " + ansiDim + sanitizeTUI(m.path) + ansiReset
	if m.Filter != "" {
		title += "  " + ansiYellow + "filter:" + sanitizeTUI(m.Filter) + ansiReset
	}
	b.WriteString(truncatePlain(title, width))
	b.WriteString("\r\n")
	b.WriteString(strings.Repeat("─", width))
	b.WriteString("\r\n")

	footerRows := 2
	if m.Prompt != cfgPromptNone {
		footerRows = 3
	}
	bodyH := height - 2 - footerRows
	if bodyH < 5 {
		bodyH = 5
	}

	if width >= 72 {
		leftW := 22
		if width >= 100 {
			leftW = 24
		}
		rightW := width - leftW - 3
		leftLines := padLines(renderConfigScopes(m, leftW, bodyH), bodyH)
		rightLines := padLines(renderConfigRight(m, rightW, bodyH), bodyH)
		for i := 0; i < bodyH; i++ {
			b.WriteString(padRight(leftLines[i], leftW))
			b.WriteString(" │ ")
			b.WriteString(rightLines[i])
			b.WriteString("\r\n")
		}
	} else {
		scopeH := bodyH / 3
		if scopeH < 3 {
			scopeH = 3
		}
		rightH := bodyH - scopeH - 1
		if rightH < 3 {
			rightH = 3
		}
		for _, ln := range padLines(renderConfigScopes(m, width, scopeH), scopeH) {
			b.WriteString(ln)
			b.WriteString("\r\n")
		}
		b.WriteString(strings.Repeat("─", width))
		b.WriteString("\r\n")
		for _, ln := range padLines(renderConfigRight(m, width, rightH), rightH) {
			b.WriteString(ln)
			b.WriteString("\r\n")
		}
	}

	b.WriteString(strings.Repeat("─", width))
	b.WriteString("\r\n")
	if m.Prompt != cfgPromptNone {
		label := "Value: "
		if m.Prompt == cfgPromptFilter {
			label = "Filter: "
		}
		b.WriteString(truncatePlain(ansiCyan+ansiBold+label+ansiReset+sanitizeTUI(m.PromptBuf)+"_", width))
		b.WriteString("\r\n")
	}
	status := m.Status
	if status == "" {
		status = m.path
	}
	statusColor := ansiGreen
	if m.StatusErr {
		statusColor = ansiRed
	}
	b.WriteString(truncatePlain(statusColor+sanitizeTUI(status)+ansiReset, width))
	b.WriteString("\r\n")
	help := "↑/↓ j/k move  Tab pane  ←/→ Space cycle  Enter edit  u unset  / filter  q quit"
	b.WriteString(truncatePlain(ansiDim+help+ansiReset, width))
	return b.String()
}

func renderConfigScopes(m *ConfigModel, width, height int) []string {
	hdr := "SCOPES"
	if m.Focus == focusScopes {
		hdr = ansiBold + ansiCyan + "▸ SCOPES" + ansiReset
	} else {
		hdr = ansiDim + "SCOPES" + ansiReset
	}
	lines := []string{truncatePlain(hdr, width)}
	avail := height - 1
	if avail < 1 {
		return lines
	}
	if len(m.Scopes) == 0 {
		return append(lines, truncatePlain(ansiDim+"(no match)"+ansiReset, width))
	}
	start := 0
	if m.ScopeIdx >= avail {
		start = m.ScopeIdx - avail + 1
	}
	end := min(len(m.Scopes), start+avail)
	for i := start; i < end; i++ {
		s := m.Scopes[i]
		mark := " "
		if s.Customized {
			mark = "*"
		}
		label := fmt.Sprintf(" %s %s", mark, s.Name)
		line := truncatePlain(label, width)
		if i == m.ScopeIdx {
			if m.Focus == focusScopes {
				line = ansiRev + ansiBold + padRight(line, width) + ansiReset
			} else {
				line = ansiBold + ansiCyan + line + ansiReset
			}
		} else if s.Customized {
			line = ansiYellow + line + ansiReset
		}
		lines = append(lines, line)
	}
	return lines
}

func renderConfigRight(m *ConfigModel, width, height int) []string {
	s := m.currentScope()
	if s == nil {
		return []string{ansiDim + "(no scope selected)" + ansiReset}
	}
	hdrText := "SETTINGS · " + s.Title
	hdr := ansiDim + hdrText + ansiReset
	if m.Focus == focusSettings {
		hdr = ansiBold + ansiCyan + "▸ " + hdrText + ansiReset
	}
	lines := []string{truncatePlain(hdr, width)}

	keyW := 18
	if width < 48 {
		keyW = 14
	}
	listMax := max(1, min(len(s.Items), height-5))
	start := 0
	if m.ItemIdx >= listMax {
		start = m.ItemIdx - listMax + 1
	}
	end := min(len(s.Items), start+listMax)
	for i := start; i < end; i++ {
		it := s.Items[i]
		val := it.Value
		if val == "" {
			val = "(unset)"
		}
		src := ""
		if it.Source != "" {
			src = "  " + it.Source
		}
		row := fmt.Sprintf(" %-*s = %s%s", keyW, it.ShortKey, val, src)
		line := truncatePlain(sanitizeTUI(row), width)
		if i == m.ItemIdx {
			if m.Focus == focusSettings {
				line = ansiRev + ansiBold + padRight(line, width) + ansiReset
			} else {
				line = ansiBold + line + ansiReset
			}
		}
		lines = append(lines, line)
	}

	if it := m.currentItem(); it != nil && len(lines) < height-1 {
		lines = append(lines, strings.Repeat("─", width))
		add := func(s string) {
			if len(lines) < height {
				lines = append(lines, s)
			}
		}
		add(truncatePlain(ansiBold+sanitizeTUI(it.FullKey)+ansiReset, width))
		add(truncatePlain("values: "+ansiCyan+sanitizeTUI(it.ValuesHint)+ansiReset, width))
		def := it.Default
		if def == "" {
			def = "(unset)"
		}
		add(truncatePlain("default: "+sanitizeTUI(def)+"   source: "+sanitizeTUI(it.Source), width))
		if it.EnvVar != "" {
			envLine := "env: " + it.EnvVar
			if it.EnvOverride != "" {
				envLine += " = " + it.EnvOverride + " (overrides file)"
			}
			add(truncatePlain(envLine, width))
		}
		for _, w := range wrapText(it.About, width) {
			add(ansiDim + w + ansiReset)
		}
	}
	return lines
}

// RunConfig enters raw mode and runs the interactive config editor until the user exits.
func RunConfig(p ConfigProvider, initialScope string) error {
	fd := int(os.Stdin.Fd())
	orig, err := enableRawMode(fd)
	if err != nil {
		return term.UsageErr("config edit needs an interactive terminal (tty); use config get|set|unset or config harness <name>")
	}
	defer restoreTermios(fd, orig)

	m, err := NewConfigModel(p, initialScope)
	if err != nil {
		return err
	}

	out := os.Stdout
	fmt.Fprint(out, "\x1b[?1049h\x1b[?25l")
	defer fmt.Fprint(out, "\x1b[?25h\x1b[?1049l")

	sigCh := make(chan os.Signal, 4)
	signal.Notify(sigCh, syscall.SIGWINCH, syscall.SIGINT, syscall.SIGTERM)
	defer signal.Stop(sigCh)

	keyCh := make(chan KeyEvent, 64)
	errCh := make(chan error, 1)
	go readInputLoop(os.Stdin, keyCh, errCh)

	redraw := func() {
		w, h := windowSize(fd)
		frame := RenderConfig(m, w, h)
		fmt.Fprint(out, "\x1b[H\x1b[2J", frame)
	}
	redraw()

	for !m.Quit {
		select {
		case sig := <-sigCh:
			if sig == syscall.SIGINT || sig == syscall.SIGTERM {
				return nil
			}
			redraw()
		case k := <-keyCh:
			m.HandleKey(k)
			if m.Quit {
				return nil
			}
			redraw()
		case err := <-errCh:
			if err == io.EOF {
				return nil
			}
			return err
		}
	}
	return nil
}
