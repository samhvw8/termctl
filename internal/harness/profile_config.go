package harness

import (
	"embed"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/BurntSushi/toml"

	"github.com/samhvw8/termctl/internal/term"
)

//go:embed profiles/*.toml
var embeddedProfiles embed.FS

var (
	profileNameRe    = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)
	maxStableSeconds float64 // test build hook (timing_fast.go); 0 leaves production values untouched
)

// ProfileSpec is the declarative TOML schema for a harness profile.
type ProfileSpec struct {
	Name              string      `toml:"-" json:"name"`
	Source            string      `toml:"-" json:"source"`
	Processes         []string    `toml:"processes" json:"processes,omitempty"`
	Command           string      `toml:"command" json:"command,omitempty"`
	Slash             bool        `toml:"slash" json:"slash"`
	Calibrated        bool        `toml:"calibrated" json:"calibrated"`
	PromptRequired    bool        `toml:"prompt_required" json:"prompt_required"`
	StableSeconds     float64     `toml:"stable_seconds" json:"stable_seconds"`
	BusyPatterns      []string    `toml:"busy_patterns" json:"busy_patterns,omitempty"`
	IdlePatterns      []string    `toml:"idle_patterns" json:"idle_patterns,omitempty"`
	ChildBusyPatterns []string    `toml:"child_busy_patterns" json:"child_busy_patterns,omitempty"`
	InterruptKeys     []string    `toml:"interrupt_keys" json:"interrupt_keys,omitempty"`
	InterruptVerified bool        `toml:"interrupt_verified" json:"interrupt_verified"`
	ReadOnlyFlags     string      `toml:"read_only_flags" json:"read_only_flags,omitempty"`
	SessionEnv        string      `toml:"session_env" json:"session_env,omitempty"`
	ResumeFlag        string      `toml:"resume_flag" json:"resume_flag,omitempty"`
	MsgQueue          *bool       `toml:"msg_queue" json:"msg_queue,omitempty"`
	DeliverWhenBusy   *bool       `toml:"deliver_when_busy" json:"deliver_when_busy,omitempty"`
	BatchWindow       string      `toml:"batch_window" json:"batch_window,omitempty"`
	Input             *InputSpec  `toml:"input" json:"input,omitempty"`
	Trust             *TrustSpec  `toml:"trust" json:"trust,omitempty"`
	Dialog            *DialogSpec `toml:"dialog" json:"dialog,omitempty"`
}

// InputSpec configures how a harness's input box or prompt line is detected.
type InputSpec struct {
	Kind         string `toml:"kind" json:"kind"`
	Mark         string `toml:"mark" json:"mark,omitempty"`
	Widest       bool   `toml:"widest" json:"widest,omitempty"`
	EndsBlank    bool   `toml:"ends_blank" json:"ends_blank,omitempty"`
	Pattern      string `toml:"pattern" json:"pattern,omitempty"`
	Placeholder  string `toml:"placeholder" json:"placeholder,omitempty"`
	ExcludeBody  string `toml:"exclude_body" json:"exclude_body,omitempty"`
	DropBottom   int    `toml:"drop_bottom" json:"drop_bottom,omitempty"`
	BottomPrefix string `toml:"bottom_prefix" json:"bottom_prefix,omitempty"`
	LeftMark     string `toml:"left_mark" json:"left_mark,omitempty"`
	DropLastLine bool   `toml:"drop_last_line" json:"drop_last_line,omitempty"`
}

// TrustSpec configures how a startup folder-trust prompt is parsed.
type TrustSpec struct {
	YesLine    string   `toml:"yes_line" json:"yes_line"`
	NoLine     string   `toml:"no_line" json:"no_line"`
	OtherLines []string `toml:"other_lines" json:"other_lines,omitempty"`
	Order      string   `toml:"order" json:"order,omitempty"`
	Marker     string   `toml:"marker" json:"marker"`
	Footer     string   `toml:"footer" json:"footer"`
}

// DialogSpec configures how an interactive permission dialog is parsed.
type DialogSpec struct {
	Footer     string `toml:"footer" json:"footer"`
	Skip       string `toml:"skip" json:"skip,omitempty"`
	Question   string `toml:"question" json:"question,omitempty"`
	Asks       string `toml:"asks" json:"asks,omitempty"`
	Hidden     string `toml:"hidden" json:"hidden,omitempty"`
	Wrapped    bool   `toml:"wrapped" json:"wrapped,omitempty"`
	Indented   bool   `toml:"indented" json:"indented,omitempty"`
	Scrollback bool   `toml:"scrollback" json:"scrollback,omitempty"`
}

// ProfileTestResult summarizes running a profile's parsers against a captured screen.
type ProfileTestResult struct {
	Harness        string       `json:"harness"`
	Source         string       `json:"source"`
	Calibrated     bool         `json:"calibrated"`
	PromptRequired bool         `json:"prompt_required"`
	InputFound     bool         `json:"input_found"`
	Draft          *string      `json:"draft"`
	Busy           bool         `json:"busy"`
	BusyFooter     bool         `json:"busy_footer"`
	BusyAbove      bool         `json:"busy_above"`
	IdleFooter     bool         `json:"idle_footer"`
	MatchedBusy    []string     `json:"matched_busy,omitempty"`
	MatchedIdle    []string     `json:"matched_idle,omitempty"`
	Dialog         *Dialog      `json:"dialog,omitempty"`
	Trust          *TrustScreen `json:"trust,omitempty"`
}

func defaultProfileSpec(name string) *ProfileSpec {
	return &ProfileSpec{
		Name:          name,
		Processes:     []string{name},
		Command:       name,
		Slash:         true,
		StableSeconds: 1.5,
		InterruptKeys: []string{"escape"},
		Input:         &InputSpec{Kind: "generic"},
	}
}

func (s *ProfileSpec) clone() *ProfileSpec {
	if s == nil {
		return nil
	}
	c := *s
	if s.Processes != nil {
		c.Processes = append([]string{}, s.Processes...)
	}
	if s.BusyPatterns != nil {
		c.BusyPatterns = append([]string{}, s.BusyPatterns...)
	}
	if s.IdlePatterns != nil {
		c.IdlePatterns = append([]string{}, s.IdlePatterns...)
	}
	if s.ChildBusyPatterns != nil {
		c.ChildBusyPatterns = append([]string{}, s.ChildBusyPatterns...)
	}
	if s.InterruptKeys != nil {
		c.InterruptKeys = append([]string{}, s.InterruptKeys...)
	}
	if s.MsgQueue != nil {
		v := *s.MsgQueue
		c.MsgQueue = &v
	}
	if s.DeliverWhenBusy != nil {
		v := *s.DeliverWhenBusy
		c.DeliverWhenBusy = &v
	}
	if s.Input != nil {
		in := *s.Input
		c.Input = &in
	}
	if s.Trust != nil {
		tr := *s.Trust
		if s.Trust.OtherLines != nil {
			tr.OtherLines = append([]string{}, s.Trust.OtherLines...)
		}
		c.Trust = &tr
	}
	if s.Dialog != nil {
		dl := *s.Dialog
		c.Dialog = &dl
	}
	return &c
}

// DefaultHarnessDir returns the external harness profile directory from
// TERMCTL_HARNESS_DIR, XDG_CONFIG_HOME/termctl/harnesses, or ~/.config/termctl/harnesses.
func DefaultHarnessDir() string {
	if v := strings.TrimSpace(os.Getenv("TERMCTL_HARNESS_DIR")); v != "" {
		return ExpandHome(v)
	}
	if xdg := strings.TrimSpace(os.Getenv("XDG_CONFIG_HOME")); xdg != "" {
		return filepath.Join(ExpandHome(xdg), "termctl", "harnesses")
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ""
	}
	return filepath.Join(home, ".config", "termctl", "harnesses")
}

// KnownProfileNames returns the sorted list of loaded harness profile names.
func KnownProfileNames() []string {
	names := make([]string, 0, len(Profiles))
	for name := range Profiles {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// ResetProfiles restores Profiles and term.MainProcesses to the embedded built-in profiles.
func ResetProfiles() {
	if err := loadEmbeddedProfiles(); err != nil {
		panic(err)
	}
}

// ReloadProfiles resets to built-in profiles and then loads overlays from dir.
func ReloadProfiles(dir string) error {
	if err := loadEmbeddedProfiles(); err != nil {
		return err
	}
	return LoadExternalProfiles(dir)
}

func loadEmbeddedProfiles() error {
	entries, err := embeddedProfiles.ReadDir("profiles")
	if err != nil {
		return err
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
	loaded := make(map[string]*Profile, len(entries))
	var procs []string
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".toml") {
			continue
		}
		name := strings.TrimSuffix(entry.Name(), ".toml")
		data, err := embeddedProfiles.ReadFile("profiles/" + entry.Name())
		if err != nil {
			return err
		}
		spec, err := mergeProfileSpec(name, "built-in", data, nil)
		if err != nil {
			return err
		}
		prof, err := compileProfileSpec(spec)
		if err != nil {
			return err
		}
		loaded[name] = prof
		procs = append(procs, prof.Processes...)
	}
	Profiles = loaded
	term.ResetMainProcesses(procs)
	return nil
}

// LoadExternalProfiles reads *.toml files from dir and merges or registers them into Profiles.
// A missing directory is ignored.
func LoadExternalProfiles(dir string) error {
	if dir == "" {
		return nil
	}
	entries, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return term.BackendErr("reading harness profiles in %s: %v", dir, err)
	}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".toml") {
			continue
		}
		path := filepath.Join(dir, entry.Name())
		if info, err := os.Stat(path); err == nil && info.IsDir() {
			continue
		}
		name := strings.TrimSuffix(entry.Name(), ".toml")
		data, err := os.ReadFile(path)
		if err != nil {
			return term.BackendErr("reading %s: %v", path, err)
		}
		var base *ProfileSpec
		if existing, ok := Profiles[name]; ok && existing != nil {
			base = existing.Spec
		}
		spec, err := mergeProfileSpec(name, path, data, base)
		if err != nil {
			return err
		}
		prof, err := compileProfileSpec(spec)
		if err != nil {
			return err
		}
		Profiles[name] = prof
		term.RegisterMainProcesses(prof.Processes...)
	}
	return nil
}

func mergeProfileSpec(name, source string, data []byte, base *ProfileSpec) (*ProfileSpec, error) {
	if !profileNameRe.MatchString(name) {
		return nil, term.UsageErr("%s: invalid harness name %q (allowed: letters, digits, ., _, -)", source, name)
	}
	var raw ProfileSpec
	md, err := toml.Decode(string(data), &raw)
	if err != nil {
		return nil, term.UsageErr("%s: %v", source, err)
	}
	if undec := md.Undecoded(); len(undec) > 0 {
		return nil, term.UsageErr("%s: unknown key %q", source, undec[0].String())
	}
	spec := defaultProfileSpec(name)
	if base != nil {
		spec = base.clone()
	}
	spec.Name = name
	spec.Source = source

	if md.IsDefined("processes") {
		spec.Processes = append([]string{}, raw.Processes...)
	}
	if md.IsDefined("command") {
		spec.Command = raw.Command
	}
	if md.IsDefined("slash") {
		spec.Slash = raw.Slash
	}
	if md.IsDefined("calibrated") {
		spec.Calibrated = raw.Calibrated
	}
	if md.IsDefined("prompt_required") {
		spec.PromptRequired = raw.PromptRequired
	}
	if md.IsDefined("stable_seconds") {
		spec.StableSeconds = raw.StableSeconds
	}
	if md.IsDefined("busy_patterns") {
		spec.BusyPatterns = append([]string{}, raw.BusyPatterns...)
	}
	if md.IsDefined("idle_patterns") {
		spec.IdlePatterns = append([]string{}, raw.IdlePatterns...)
	}
	if md.IsDefined("child_busy_patterns") {
		spec.ChildBusyPatterns = append([]string{}, raw.ChildBusyPatterns...)
	}
	if md.IsDefined("interrupt_keys") {
		spec.InterruptKeys = append([]string{}, raw.InterruptKeys...)
	}
	if md.IsDefined("interrupt_verified") {
		spec.InterruptVerified = raw.InterruptVerified
	}
	if md.IsDefined("read_only_flags") {
		spec.ReadOnlyFlags = raw.ReadOnlyFlags
	}
	if md.IsDefined("session_env") {
		spec.SessionEnv = raw.SessionEnv
	}
	if md.IsDefined("resume_flag") {
		spec.ResumeFlag = raw.ResumeFlag
	}
	if md.IsDefined("msg_queue") && raw.MsgQueue != nil {
		v := *raw.MsgQueue
		spec.MsgQueue = &v
	}
	if md.IsDefined("deliver_when_busy") && raw.DeliverWhenBusy != nil {
		v := *raw.DeliverWhenBusy
		spec.DeliverWhenBusy = &v
	}
	if md.IsDefined("batch_window") {
		spec.BatchWindow = raw.BatchWindow
	}
	if md.IsDefined("input") && raw.Input != nil {
		mergeInputSpec(&spec.Input, raw.Input, md)
	}
	if md.IsDefined("trust") && raw.Trust != nil {
		mergeTrustSpec(&spec.Trust, raw.Trust, md)
	}
	if md.IsDefined("dialog") && raw.Dialog != nil {
		mergeDialogSpec(&spec.Dialog, raw.Dialog, md)
	}
	return spec, nil
}

func mergeInputSpec(dst **InputSpec, raw *InputSpec, md toml.MetaData) {
	if *dst == nil || (md.IsDefined("input", "kind") && raw.Kind != (*dst).Kind) {
		*dst = &InputSpec{}
	}
	in := *dst
	if md.IsDefined("input", "kind") {
		in.Kind = raw.Kind
	}
	if md.IsDefined("input", "mark") {
		in.Mark = raw.Mark
	}
	if md.IsDefined("input", "widest") {
		in.Widest = raw.Widest
	}
	if md.IsDefined("input", "ends_blank") {
		in.EndsBlank = raw.EndsBlank
	}
	if md.IsDefined("input", "pattern") {
		in.Pattern = raw.Pattern
	}
	if md.IsDefined("input", "placeholder") {
		in.Placeholder = raw.Placeholder
	}
	if md.IsDefined("input", "exclude_body") {
		in.ExcludeBody = raw.ExcludeBody
	}
	if md.IsDefined("input", "drop_bottom") {
		in.DropBottom = raw.DropBottom
	}
	if md.IsDefined("input", "bottom_prefix") {
		in.BottomPrefix = raw.BottomPrefix
	}
	if md.IsDefined("input", "left_mark") {
		in.LeftMark = raw.LeftMark
	}
	if md.IsDefined("input", "drop_last_line") {
		in.DropLastLine = raw.DropLastLine
	}
}

func mergeTrustSpec(dst **TrustSpec, raw *TrustSpec, md toml.MetaData) {
	if *dst == nil {
		*dst = &TrustSpec{Order: "no_above_yes"}
	}
	tr := *dst
	if md.IsDefined("trust", "yes_line") {
		tr.YesLine = raw.YesLine
	}
	if md.IsDefined("trust", "no_line") {
		tr.NoLine = raw.NoLine
	}
	if md.IsDefined("trust", "other_lines") {
		tr.OtherLines = append([]string{}, raw.OtherLines...)
	}
	if md.IsDefined("trust", "order") {
		tr.Order = raw.Order
	}
	if md.IsDefined("trust", "marker") {
		tr.Marker = raw.Marker
	}
	if md.IsDefined("trust", "footer") {
		tr.Footer = raw.Footer
	}
}

func mergeDialogSpec(dst **DialogSpec, raw *DialogSpec, md toml.MetaData) {
	if *dst == nil {
		*dst = &DialogSpec{}
	}
	dl := *dst
	if md.IsDefined("dialog", "footer") {
		dl.Footer = raw.Footer
	}
	if md.IsDefined("dialog", "skip") {
		dl.Skip = raw.Skip
	}
	if md.IsDefined("dialog", "question") {
		dl.Question = raw.Question
	}
	if md.IsDefined("dialog", "asks") {
		dl.Asks = raw.Asks
	}
	if md.IsDefined("dialog", "hidden") {
		dl.Hidden = raw.Hidden
	}
	if md.IsDefined("dialog", "wrapped") {
		dl.Wrapped = raw.Wrapped
	}
	if md.IsDefined("dialog", "indented") {
		dl.Indented = raw.Indented
	}
	if md.IsDefined("dialog", "scrollback") {
		dl.Scrollback = raw.Scrollback
	}
}

func compileRegex(source, field, pattern string, required bool) (*regexp.Regexp, error) {
	if pattern == "" {
		if required {
			return nil, term.UsageErr("%s: %s is required", source, field)
		}
		return nil, nil
	}
	re, err := regexp.Compile(pattern)
	if err != nil {
		return nil, term.UsageErr("%s: %s: %v", source, field, err)
	}
	return re, nil
}

func compileProfileSpec(spec *ProfileSpec) (*Profile, error) {
	if spec.StableSeconds < 0 {
		return nil, term.UsageErr("%s: stable_seconds must be >= 0", spec.Source)
	}
	stable := spec.StableSeconds
	if maxStableSeconds > 0 && stable > maxStableSeconds {
		stable = maxStableSeconds
	}
	prof := &Profile{
		Name:              spec.Name,
		Source:            spec.Source,
		Spec:              spec.clone(),
		Processes:         append([]string{}, spec.Processes...),
		Command:           spec.Command,
		Slash:             spec.Slash,
		Calibrated:        spec.Calibrated,
		PromptRequired:    spec.PromptRequired,
		StableSeconds:     stable,
		InterruptKeys:     append([]string{}, spec.InterruptKeys...),
		InterruptVerified: spec.InterruptVerified,
		ReadOnlyFlags:     spec.ReadOnlyFlags,
		SessionEnv:        spec.SessionEnv,
		ResumeFlag:        spec.ResumeFlag,
		MsgQueue:          true,
		StableView:        same,
	}
	if spec.MsgQueue != nil {
		prof.MsgQueue = *spec.MsgQueue
	}
	if spec.DeliverWhenBusy != nil {
		prof.DeliverWhenBusy = *spec.DeliverWhenBusy
	}
	if bwStr := strings.TrimSpace(spec.BatchWindow); bwStr != "" && !strings.EqualFold(bwStr, "inherit") {
		bw, err := ParseBatchWindow(bwStr)
		if err != nil {
			msg := err.Error()
			if te, ok := err.(*term.Error); ok {
				msg = te.Msg
			}
			return nil, term.UsageErr("%s: %s", spec.Source, msg)
		}
		prof.BatchWindow = &bw
	}
	for i, p := range spec.BusyPatterns {
		re, err := compileRegex(spec.Source, fmt.Sprintf("busy_patterns[%d]", i), p, true)
		if err != nil {
			return nil, err
		}
		prof.BusyPatterns = append(prof.BusyPatterns, re)
	}
	for i, p := range spec.IdlePatterns {
		re, err := compileRegex(spec.Source, fmt.Sprintf("idle_patterns[%d]", i), p, true)
		if err != nil {
			return nil, err
		}
		prof.IdlePatterns = append(prof.IdlePatterns, re)
	}
	for i, p := range spec.ChildBusyPatterns {
		re, err := compileRegex(spec.Source, fmt.Sprintf("child_busy_patterns[%d]", i), p, true)
		if err != nil {
			return nil, err
		}
		prof.ChildBusyPatterns = append(prof.ChildBusyPatterns, re)
	}
	if err := compileInputSection(spec.Source, spec.Input, prof); err != nil {
		return nil, err
	}
	if spec.Trust != nil {
		yesRe, err := compileRegex(spec.Source, "trust.yes_line", spec.Trust.YesLine, true)
		if err != nil {
			return nil, err
		}
		noRe, err := compileRegex(spec.Source, "trust.no_line", spec.Trust.NoLine, true)
		if err != nil {
			return nil, err
		}
		if spec.Trust.Marker == "" {
			return nil, term.UsageErr("%s: trust.marker is required", spec.Source)
		}
		if spec.Trust.Footer == "" {
			return nil, term.UsageErr("%s: trust.footer is required", spec.Source)
		}
		order := spec.Trust.Order
		if order != "" && order != "no_above_yes" && order != "yes_above_no" {
			return nil, term.UsageErr("%s: trust.order %q must be \"no_above_yes\" or \"yes_above_no\"", spec.Source, order)
		}
		var otherRes []*regexp.Regexp
		for i, pat := range spec.Trust.OtherLines {
			re, err := compileRegex(spec.Source, fmt.Sprintf("trust.other_lines[%d]", i), pat, true)
			if err != nil {
				return nil, err
			}
			otherRes = append(otherRes, re)
		}
		ts := trustSpec{
			yesLine:    yesRe,
			noLine:     noRe,
			otherLines: otherRes,
			order:      order,
			marker:     spec.Trust.Marker,
			footer:     spec.Trust.Footer,
		}
		prof.ReadTrust = func(lines []string) *TrustScreen { return readTrustScreen(lines, ts) }
	}
	if spec.Dialog != nil {
		footerRe, err := compileRegex(spec.Source, "dialog.footer", spec.Dialog.Footer, true)
		if err != nil {
			return nil, err
		}
		skipRe, err := compileRegex(spec.Source, "dialog.skip", spec.Dialog.Skip, false)
		if err != nil {
			return nil, err
		}
		questionRe, err := compileRegex(spec.Source, "dialog.question", spec.Dialog.Question, false)
		if err != nil {
			return nil, err
		}
		asksRe, err := compileRegex(spec.Source, "dialog.asks", spec.Dialog.Asks, false)
		if err != nil {
			return nil, err
		}
		hiddenRe, err := compileRegex(spec.Source, "dialog.hidden", spec.Dialog.Hidden, false)
		if err != nil {
			return nil, err
		}
		ds := dialogSpec{
			footer:   footerRe,
			skip:     skipRe,
			question: questionRe,
			asks:     asksRe,
			hidden:   hiddenRe,
			wrapped:  spec.Dialog.Wrapped,
			indented: spec.Dialog.Indented,
		}
		prof.ReadDialog = unlessInput(func(lines []string) *Dialog { return readDialog(lines, ds, false) }, prof.ReadInput)
		if spec.Dialog.Scrollback {
			prof.ReadScrollbackDialog = func(lines []string) *Dialog { return readDialog(lines, ds, true) }
		}
	}
	return prof, nil
}

func compileInputSection(source string, inp *InputSpec, prof *Profile) error {
	if inp == nil || inp.Kind == "" || inp.Kind == "generic" {
		var patRe, placeholderRe *regexp.Regexp
		var err error
		if inp != nil {
			if patRe, err = compileRegex(source, "input.pattern", inp.Pattern, false); err != nil {
				return err
			}
			if placeholderRe, err = compileRegex(source, "input.placeholder", inp.Placeholder, false); err != nil {
				return err
			}
		}
		if patRe == nil {
			patRe = genericPrompt
		}
		prof.ReadInput = func(lines []string) *string {
			return promptLineInput(lines, patRe, placeholderRe)
		}
		return nil
	}

	placeholderRe, err := compileRegex(source, "input.placeholder", inp.Placeholder, false)
	if err != nil {
		return err
	}
	switch inp.Kind {
	case "ruled_box":
		if inp.Mark == "" {
			return term.UsageErr("%s: input.mark is required for input.kind \"ruled_box\"", source)
		}
		excludeRe, err := compileRegex(source, "input.exclude_body", inp.ExcludeBody, false)
		if err != nil {
			return err
		}
		mark, widest := inp.Mark, inp.Widest
		prof.ReadInput = func(lines []string) *string {
			top, bot, ok := ruledBox(lines, mark, widest, excludeRe)
			if !ok {
				return nil
			}
			text := boxText(lines, top, bot, mark)
			if placeholderRe != nil && placeholderRe.MatchString(text) {
				return str("")
			}
			return &text
		}
		prof.StableView = func(lines []string) []string {
			if top, _, ok := ruledBox(lines, mark, widest, excludeRe); ok {
				return lines[:top]
			}
			return lines
		}
		prof.InputTop = func(lines []string) (int, bool) {
			top, _, ok := ruledBox(lines, mark, widest, excludeRe)
			return top, ok
		}
		prof.InputBottom = func(lines []string) (int, bool) {
			_, bot, ok := ruledBox(lines, mark, widest, excludeRe)
			return bot, ok
		}
		if inp.EndsBlank {
			prof.InputEndsBlank = func(lines []string) bool {
				return ruledBoxEndsBlank(lines, mark, widest, excludeRe)
			}
		}
	case "prompt_line":
		patRe, err := compileRegex(source, "input.pattern", inp.Pattern, true)
		if err != nil {
			return err
		}
		dropBottom := inp.DropBottom
		prof.ReadInput = func(lines []string) *string {
			for i := len(lines) - 1; i >= 0; i-- {
				if m := patRe.FindStringSubmatch(lines[i]); m != nil {
					text := strings.TrimSpace(submatchText(m))
					if placeholderRe != nil && placeholderRe.MatchString(text) {
						return str("")
					}
					return &text
				}
			}
			return nil
		}
		if dropBottom > 0 {
			prof.StableView = func(lines []string) []string {
				if len(lines) <= dropBottom {
					return nil
				}
				return lines[:len(lines)-dropBottom]
			}
		}
	case "bordered_box":
		if inp.BottomPrefix == "" || inp.LeftMark == "" {
			return term.UsageErr("%s: input.bottom_prefix and input.left_mark are required for input.kind \"bordered_box\"", source)
		}
		bottomPrefix, leftMark, dropLastLine := inp.BottomPrefix, inp.LeftMark, inp.DropLastLine
		prof.ReadInput = func(lines []string) *string {
			end := -1
			for i := len(lines) - 1; i >= 0; i-- {
				if strings.HasPrefix(strings.TrimSpace(lines[i]), bottomPrefix) {
					end = i
					break
				}
			}
			if end < 0 {
				return nil
			}
			start := end
			for start > 0 && strings.HasPrefix(strings.TrimSpace(lines[start-1]), leftMark) {
				start--
			}
			var text []string
			for _, ln := range lines[start:end] {
				if t := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(ln), leftMark)); t != "" {
					text = append(text, t)
				}
			}
			if len(text) == 0 {
				return nil
			}
			if dropLastLine {
				text = text[:len(text)-1]
			}
			body := strings.Join(text, "\n")
			if placeholderRe != nil && placeholderRe.MatchString(body) {
				return str("")
			}
			return &body
		}
	default:
		return term.UsageErr("%s: unknown input.kind %q (expected ruled_box, prompt_line, bordered_box, or generic)", source, inp.Kind)
	}
	return nil
}

func submatchText(m []string) string {
	if len(m) > 1 {
		return m[1]
	}
	return m[0]
}

func (p *Profile) matchedBusyPatterns(lines []string) []string {
	var scopes [][]string
	if p.InputTop != nil {
		if top, ok := p.InputTop(lines); ok {
			scopes = [][]string{lines[top:], lines[max(0, top-busyAbove):top]}
		}
	}
	if len(scopes) == 0 {
		tail := lines
		if len(tail) > 12 {
			tail = tail[len(tail)-12:]
		}
		scopes = [][]string{tail}
	}
	var matched []string
	seen := map[string]bool{}
	for _, sc := range scopes {
		text := strings.Join(sc, "\n")
		for _, re := range p.BusyPatterns {
			pat := re.String()
			if !seen[pat] && re.MatchString(text) {
				seen[pat] = true
				matched = append(matched, pat)
			}
		}
	}
	return matched
}

func (p *Profile) matchedIdlePatterns(lines []string) []string {
	if len(p.IdlePatterns) == 0 || p.InputBottom == nil {
		return nil
	}
	bot, ok := p.InputBottom(lines)
	if !ok || bot+1 >= len(lines) {
		return nil
	}
	text := strings.Join(lines[bot+1:], "\n")
	var matched []string
	seen := map[string]bool{}
	for _, re := range p.IdlePatterns {
		pat := re.String()
		if !seen[pat] && re.MatchString(text) {
			seen[pat] = true
			matched = append(matched, pat)
		}
	}
	return matched
}

// TestProfile runs all parsers configured on prof against lines and returns a diagnostic report.
func TestProfile(prof *Profile, lines []string) ProfileTestResult {
	res := ProfileTestResult{
		Harness:        prof.Name,
		Source:         prof.Source,
		Calibrated:     prof.Calibrated,
		PromptRequired: prof.PromptRequired,
	}
	if prof.ReadInput != nil {
		if d := prof.ReadInput(lines); d != nil {
			res.InputFound = true
			res.Draft = d
		}
	}
	footer, above := prof.busyParts(lines)
	footerIdle := !footer && prof.IsFooterIdle(lines)
	res.BusyFooter = footer
	res.BusyAbove = above
	res.IdleFooter = footerIdle
	res.Busy = footer || (!footerIdle && above)
	if res.Busy {
		res.MatchedBusy = prof.matchedBusyPatterns(lines)
	}
	if footerIdle {
		res.MatchedIdle = prof.matchedIdlePatterns(lines)
	}
	if prof.ReadDialog != nil {
		res.Dialog = prof.ReadDialog(lines)
	}
	if res.Dialog == nil && prof.ReadScrollbackDialog != nil {
		res.Dialog = prof.ReadScrollbackDialog(lines)
	}
	if prof.ReadTrust != nil {
		res.Trust = prof.ReadTrust(lines)
	}
	return res
}
