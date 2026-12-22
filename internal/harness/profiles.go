// Package harness is Layer 2: how to talk to coding-agent TUIs on top of the terminal layer.
package harness

import (
	"regexp"
	"strings"
)

var (
	ruleRe        = regexp.MustCompile(`^─{10,}(?: .+ ─+)?$`) // a named session ends the top rule with "── name ─"
	genericPrompt = regexp.MustCompile(`^\s*[>❯›] ?(.*)$`)
)

func str(s string) *string { return &s }

// ruledBox finds the last pair of rules whose body starts with mark. widest keeps only the widest
// rules on screen: agy draws past messages under shorter rules that also start with its mark.
// excludeBody, when set, skips a pair whose first body line (without mark) matches it: agy 1.6.1 draws
// its background-task tray under a third full-width rule, and selects its first row with the mark.
// When no other pair is found, the skipped pair is still returned, so a draft that looks like a tray
// row is never read as an empty box.
func ruledBox(lines []string, mark string, widest bool, excludeBody *regexp.Regexp) (int, int, bool) {
	var rules []int
	width := 0
	for i, ln := range lines {
		t := strings.TrimSpace(ln)
		if !ruleRe.MatchString(t) {
			continue
		}
		n := len([]rune(t))
		if widest && n > width {
			width, rules = n, nil
		}
		if !widest || n == width {
			rules = append(rules, i)
		}
	}
	skipTop, skipBottom, skipped := 0, 0, false
	for k := len(rules) - 1; k > 0; k-- {
		top, bottom := rules[k-1], rules[k]
		first := strings.TrimLeft(lines[top+1], " \t")
		if bottom <= top+1 || !strings.HasPrefix(first, mark) {
			continue
		}
		if excludeBody != nil && excludeBody.MatchString(strings.TrimSpace(strings.TrimPrefix(first, mark))) {
			if !skipped {
				skipTop, skipBottom, skipped = top, bottom, true
			}
			continue
		}
		return top, bottom, true
	}
	return skipTop, skipBottom, skipped
}

// boxText joins the body of an input box, without its mark, one screen line per line.
func boxText(lines []string, top, bottom int, mark string) string {
	body := lines[top+1 : bottom]
	parts := []string{strings.TrimSpace(strings.TrimPrefix(strings.TrimLeft(body[0], " \t"), mark))}
	for _, ln := range body[1:] {
		parts = append(parts, strings.TrimSpace(ln))
	}
	return strings.TrimSpace(strings.Join(parts, "\n"))
}

func ruledBoxEndsBlank(lines []string, mark string, widest bool, excludeBody *regexp.Regexp) bool {
	top, bottom, ok := ruledBox(lines, mark, widest, excludeBody)
	if !ok || bottom-top < 3 {
		return false
	}
	return strings.TrimSpace(lines[bottom-1]) == "" && boxText(lines, top, bottom, mark) != ""
}

// claudeInputEndsBlank: the box holds text, and its last line is empty (the cursor on a new line).
func claudeInputEndsBlank(lines []string) bool {
	return ruledBoxEndsBlank(lines, "❯", false, nil)
}

func genericInput(lines []string) *string {
	return promptLineInput(lines, genericPrompt, nil)
}

func promptLineInput(lines []string, pat, placeholder *regexp.Regexp) *string {
	last := ""
	for i := len(lines) - 1; i >= 0; i-- {
		if strings.TrimSpace(lines[i]) != "" {
			last = lines[i]
			break
		}
	}
	if m := pat.FindStringSubmatch(last); m != nil {
		raw := m[0]
		if len(m) > 1 {
			raw = m[1]
		}
		text := strings.TrimSpace(raw)
		if placeholder != nil && placeholder.MatchString(text) {
			return str("")
		}
		return &text
	}
	return nil
}

func same(lines []string) []string { return lines }

// Profile says how to recognise a harness and read its screen.
//
// Calibrated means the input-line parser was checked against real screens. A calibrated
// harness whose input line cannot be read is refused; an uncalibrated one warns and proceeds.
type Profile struct {
	Name           string
	Source         string
	Spec           *ProfileSpec
	Processes      []string
	Command        string
	Slash          bool
	Calibrated     bool
	PromptRequired bool // idle only when the input line is visible
	StableSeconds  float64
	ReadInput      func([]string) *string // the draft, "" for empty, nil when not on screen
	StableView     func([]string) []string
	// InputTop finds the first line of the input box (its top rule); false when it is not on screen. Nil for
	// a harness whose box was not calibrated: its busy patterns are then looked for in the last 12 lines.
	InputTop func([]string) (int, bool)
	// InputBottom finds the last line of the input box (its bottom rule); false when it is not on screen.
	InputBottom       func([]string) (int, bool)
	BusyPatterns      []*regexp.Regexp
	IdlePatterns      []*regexp.Regexp
	ChildBusyPatterns []*regexp.Regexp
	InterruptKeys     []string
	InterruptVerified bool                   // the keys were seen to stop a real turn
	ReadOnlyFlags     string                 // verified flags for a mode that cannot change files; "" when none is verified
	ReadDialog        func([]string) *Dialog // a permission dialog on screen, nil when none; nil for a harness not calibrated
	// ReadScrollbackDialog reads a dialog from the screen and the scrollback above it, for a request taller
	// than the pane; nil for a harness that keeps no dialog there (agy draws on the alternate screen).
	ReadScrollbackDialog func([]string) *Dialog
	// ReadTrust reads the folder-trust prompt a harness shows at its first start in a folder; nil for a
	// harness whose prompt was never captured, so --accept-trust leaves it to the user.
	ReadTrust func([]string) *TrustScreen
	// InputEndsBlank reports an input box whose last line is empty below text: an Enter became a new line.
	InputEndsBlank func([]string) bool
	// SessionEnv is the variable that holds the harness's session ID in the commands it runs, and ResumeFlag
	// continues a session by that ID. Set only for a harness where the ID was seen to survive a resume.
	SessionEnv, ResumeFlag string
	// MsgQueue controls whether msg/send auto-queues into a watched pane's batch by default (true when unset).
	MsgQueue bool
	// DeliverWhenBusy controls whether queued notices deliver while the harness is working (false when unset).
	DeliverWhenBusy bool
	// BatchWindow overrides the global batch-window for owners running this harness (nil inherits global).
	BatchWindow *float64
}

// busyAbove is how many lines above the input box are searched for a busy line. Claude Code draws its
// task box between the two: on a real screen (2026-12-04) the busy line sat 13 to 16 lines from the bottom.
const busyAbove = 12

// busyParts says where a busy pattern shows. footer: from the input box down, lines the harness draws
// itself, so output in the conversation cannot put one there. above: in the busyAbove lines over the box,
// where a quoted busy line or the last line of a turn that died can sit, so the watcher believes it only
// while the screen changes (Tasks.viewFresh). A profile whose box is not found (none known, or a dialog
// hides it) has only a footer: the last 12 lines.
func (p *Profile) busyParts(lines []string) (footer, above bool) {
	if p.InputTop != nil {
		if top, ok := p.InputTop(lines); ok {
			return p.matchBusy(lines[top:]), p.matchBusy(lines[max(0, top-busyAbove):top])
		}
	}
	tail := lines
	if len(tail) > 12 {
		tail = tail[len(tail)-12:]
	}
	return p.matchBusy(tail), false
}

// IsFooterIdle reports whether the harness's footer chrome strictly below the input box shows an idle
// indicator and no busy pattern in the footer chrome. Returns false if the profile has no idle patterns,
// cannot locate the input box bottom rule, or cannot read the input line.
func (p *Profile) IsFooterIdle(lines []string) bool {
	if len(p.IdlePatterns) == 0 || p.InputBottom == nil || p.ReadInput == nil {
		return false
	}
	bot, ok := p.InputBottom(lines)
	if !ok || bot+1 >= len(lines) {
		return false
	}
	if p.ReadInput(lines) == nil {
		return false
	}
	chrome := lines[bot+1:]
	if p.matchBusy(chrome) {
		return false
	}
	text := strings.Join(chrome, "\n")
	for _, re := range p.IdlePatterns {
		if re.MatchString(text) {
			return true
		}
	}
	return false
}

// HasActiveChildren reports whether the harness's footer chrome strictly below the input box shows
// active child agents or subagents. Returns false if no child busy patterns are configured, the input
// box bottom rule cannot be located, or the input line cannot be read.
func (p *Profile) HasActiveChildren(lines []string) bool {
	if len(p.ChildBusyPatterns) == 0 || p.InputBottom == nil || p.ReadInput == nil {
		return false
	}
	bot, ok := p.InputBottom(lines)
	if !ok || bot+1 >= len(lines) {
		return false
	}
	if p.ReadInput(lines) == nil {
		return false
	}
	text := strings.Join(lines[bot+1:], "\n")
	for _, re := range p.ChildBusyPatterns {
		if re.MatchString(text) {
			return true
		}
	}
	return false
}

// IsBusy looks for a busy pattern near the input box: in the box and below it, and in the busyAbove lines over it.
func (p *Profile) IsBusy(lines []string) bool {
	footer, above := p.busyParts(lines)
	if footer {
		return true
	}
	if p.IsFooterIdle(lines) {
		return false
	}
	return above
}

func (p *Profile) matchBusy(lines []string) bool {
	text := strings.Join(lines, "\n")
	for _, re := range p.BusyPatterns {
		if re.MatchString(text) {
			return true
		}
	}
	return false
}

// unlessInput reads no dialog while the input line shows: a harness hides its input box while it asks,
// so dialog-shaped text above a visible box is output (a fixture, a quoted screen), and Enter there would
// go into the input line.
func unlessInput(read func([]string) *Dialog, input func([]string) *string) func([]string) *Dialog {
	return func(lines []string) *Dialog {
		if input != nil && input(lines) != nil {
			return nil
		}
		return read(lines)
	}
}

// Profiles by name, populated from embedded TOML profiles and optional user overlays.
// "generic" covers any other program.
var Profiles = map[string]*Profile{}

func init() {
	if err := loadEmbeddedProfiles(); err != nil {
		panic(err)
	}
}

// ForProcess picks the profile of a pane's main program.
func ForProcess(process string) *Profile {
	for _, k := range KnownProfileNames() {
		p := Profiles[k]
		for _, name := range p.Processes {
			if name == process {
				return p
			}
		}
	}
	return Profiles["generic"]
}
