package harness

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/samhvw8/termctl/internal/term"
)

// Parsers are checked against screens read from live panes.
var rule = strings.Repeat("─", 80)

var claudeIdle = []string{"✻ Churned for 50s · done 7:22 PM", "", rule, "❯", rule,
	"  ◆ Opus 5.5 · Med | ◎ STE Lite | # someone", "  ⏵⏵ bypass permissions on (shift+tab to cycle) · ← 1 agent"}

var ompIdle = []string{" ※ recap: something", "      󰏘 A title", " 󰵗   Gemini   ~/w/app   main  󰙺 6.12 ──9%──󰁨──", "╰─"}

func draftOf(t *testing.T, name string, lines []string) *string {
	t.Helper()
	return Profiles[name].ReadInput(lines)
}

func eq(t *testing.T, got *string, want string) {
	t.Helper()
	if got == nil || *got != want {
		t.Fatalf("got %v, want %q", deref(got), want)
	}
}

func deref(s *string) any {
	if s == nil {
		return nil
	}
	return *s
}

func TestEveryMainProcessHasAProfile(t *testing.T) {
	t.Parallel()
	for _, n := range term.MainProcesses {
		if _, ok := Profiles[n]; !ok {
			t.Error(n)
		}
	}
	for _, n := range []string{"claude", "omp", "opencode", "codex", "gemini"} {
		if p := Profiles[n]; p == nil || !p.Slash {
			t.Error(n)
		}
	}
}

func TestForProcessFallsBackToGeneric(t *testing.T) {
	t.Parallel()
	if ForProcess("zsh").Name != "generic" || ForProcess("claude").Name != "claude" {
		t.Fatal()
	}
}

func TestClaudeInput(t *testing.T) {
	t.Parallel()
	eq(t, draftOf(t, "claude", claudeIdle), "")
	eq(t, draftOf(t, "claude", []string{"output", rule, "❯ half typed thought", rule, "  status"}), "half typed thought")
	eq(t, draftOf(t, "claude", []string{rule, "❯ first line", "  second line", rule}), "first line\nsecond line")
	eq(t, draftOf(t, "claude", []string{"❯ an earlier message", "⏺ a reply", rule, "❯", rule}), "")
	eq(t, draftOf(t, "claude", []string{rule, `❯ Try "fix typecheck errors"`, rule}), "")
	if draftOf(t, "claude", []string{"just output", "more"}) != nil {
		t.Fatal("input not visible")
	}
}

// After an API error, the empty Claude Code box shows a hint to resend. Read from a live pane
// (2026-12-03, task tb3eb06): harness-ops read it as a draft and refused every message with exit 4.
func TestClaudeInputAfterAnAPIError(t *testing.T) {
	t.Parallel()
	screen := []string{
		"⬤  Claude",
		"╭───────────────────────────────────────────────────────────────────╮",
		"│ API Error: Connection lost mid-response. The response above may   │",
		"│ be incomplete.                                                    │",
		"╰───────────────────────────────────────────────────────────────────╯",
		"",
		"✻ Waiting for 1 background agent to finish",
		"                                                      176131 tokens",
		"─────────────────────────────────────────────────────────────────────",
		"❯ Resend your message to try again",
		"─────────────────────────────────────────────────────────────────────",
		"  ◆ Opus 5.5 · Med | ◎ STE Lite | # Task tb3eb06 brief from termctl",
		"  ⏵⏵ auto mode on · 2 background tasks · ↓ to manage",
	}
	eq(t, draftOf(t, "claude", screen), "")
}

// A named Claude Code session prints its name in the top rule of the input box.
var claudeNamedIdle = []string{
	"          - speaks as                              1 new message (click) ↓",
	"                                                                                                              533030 tokens",
	strings.Repeat("─", 114) + " voxtract ─",
	"❯ ",
	strings.Repeat("─", 125),
	"  ◆ Opus 5.5 · High | ◎ STE Lite | # voxtract                                                          ◷ 12h26m | v 2.1.323",
	"  ▣ voxtract | ▤ samhvw8/voxtract | ⎇ main ● ↑23 | ± +15884 -395",
	"  ◔ ▰▰▰▰▰▰▱▱▱▱▱▱ 53% · 533k/1M · 467k left | ∿ ▁▂▅▇█ +8.5k | ⇲ 434k to compact · ~19 turns | ≈ 59:56 · 99% hit",
	"                                                                                                    $ $150 | ∑ $14.10 today",
	"  ◷ ▀▀▀▀▀▀▀▀▀▀▀▀ 7d 76% · resets in 1d14h at Sun 21:00 ⇣1%",
	"  ⏵⏵ auto mode on (shift+tab to cycle) · ← 1 agent",
}

func TestClaudeInputInANamedSession(t *testing.T) {
	t.Parallel()
	eq(t, draftOf(t, "claude", claudeNamedIdle), "")
	typed := append([]string{}, claudeNamedIdle...)
	typed[3] = "❯ half typed"
	eq(t, draftOf(t, "claude", typed), "half typed")
	if got := Profiles["claude"].StableView(claudeNamedIdle); len(got) != 2 {
		t.Fatalf("stable view kept %d lines, want the 2 above the box", len(got))
	}
}

func TestClaudeBusyFromRealTurns(t *testing.T) {
	t.Parallel()
	p := Profiles["claude"]
	for _, line := range []string{"✽ Gesticulating… (6s · ↓ 243 tokens · thought for 3s)",
		"· Forming… (running Stop hook · 12s · ↓ 329 tokens)", "· Pouncing… (6s · ↓ 82 tokens · thinking)", "✶ Thinking… (12s · esc to interrupt)"} {
		if !p.IsBusy([]string{line, rule, "❯", rule, "  status"}) {
			t.Error(line)
		}
	}
	if p.IsBusy(claudeIdle) {
		t.Error("idle read as busy")
	}
}

func TestClaudeStabilityIgnoresStatusLines(t *testing.T) {
	t.Parallel()
	p := Profiles["claude"]
	b := append(append([]string{}, claudeIdle[:len(claudeIdle)-2]...), "  ◆ changed clock", "  ◷ changed")
	if !reflect.DeepEqual(p.StableView(claudeIdle), p.StableView(b)) {
		t.Fatal()
	}
}

func TestOmp(t *testing.T) {
	t.Parallel()
	p := Profiles["omp"]
	eq(t, p.ReadInput(ompIdle), "")
	draft := append(append([]string{}, ompIdle[:3]...), "╰─ a draft here")
	eq(t, p.ReadInput(draft), "a draft here")
	// Captured from omp 18.16.0: a shortcut hint that an empty input line shows for a moment.
	hint := append(append([]string{}, ompIdle[:3]...), "╰─ \U000f0636 \U000f0312 to change thinking effort")
	eq(t, p.ReadInput(hint), "")
	if !p.IsBusy([]string{"  󱊷 Read stats.go", " ⠧ 3m  󰪣 Gemini ─󰁨18%─1M─", "╰─"}) || !p.IsBusy([]string{"  󱊷 Working…", "╰─"}) || p.IsBusy(ompIdle) {
		t.Fatal("busy")
	}
}

func TestGenericPrompt(t *testing.T) {
	t.Parallel()
	p := Profiles["generic"]
	eq(t, p.ReadInput([]string{"out", "> "}), "")
	eq(t, p.ReadInput([]string{"out", "> typed"}), "typed")
	if p.ReadInput([]string{"out", "no prompt here"}) != nil {
		t.Fatal()
	}
}

func TestOpencode(t *testing.T) {
	t.Parallel()
	p := Profiles["opencode"]
	empty := []string{"┃", `┃  Ask anything… "What is the tech stack of this project?"`, "┃", "┃  Build · GPT · medium", "╹▀▀▀▀▀▀▀▀", "…/app  shift+tab agents"}
	eq(t, p.ReadInput(empty), "")
	eq(t, p.ReadInput([]string{"┃", "┃  calibration draft text", "┃", "┃  Build · GPT · medium", "╹▀▀▀▀▀▀▀▀"}), "calibration draft text")
	if p.ReadInput([]string{"nothing here"}) != nil {
		t.Fatal()
	}
}

func TestCalibrationMarks(t *testing.T) {
	t.Parallel()
	if !Profiles["claude"].Calibrated || !Profiles["omp"].Calibrated || Profiles["generic"].Calibrated {
		t.Fatal()
	}
	if !Profiles["claude"].InterruptVerified || !Profiles["omp"].InterruptVerified || Profiles["opencode"].InterruptVerified {
		t.Fatal()
	}
}

// agy screens, read from a live Antigravity CLI 1.5.9 pane 140 columns wide. Past messages sit under a
// 60-column rule; the input box rules span the pane, and a task panel can add a third rule below.
var (
	agyRule  = strings.Repeat("─", 140)
	agyShort = strings.Repeat("─", 60)
	agyPanel = []string{"  ● [15:09:35] sleep 120 running", agyRule}
)

func agyScreen(box []string, status string, panel bool) []string {
	s := []string{agyShort, "> Read BRIEF.md in this folder and do everything it asks.", "",
		"○ Thought for 2m 53s (The presence of an outdated brief...)", "● Explored 1 file (BRIEF.md)", "",
		agyShort, "> [agent-ops from voxtract (claude) id=4668AAA8 folder=~/w/voxtract] The brief is", "  at this absolute path.", ""}
	s = append(s, box...)
	if panel {
		s = append(s, agyPanel...)
	}
	return append(s, status)
}

func agyBox(body ...string) []string {
	return append(append([]string{agyRule}, body...), agyRule)
}

func TestAgyInput(t *testing.T) {
	t.Parallel()
	idle := "? for shortcuts                                                                 auto · Gemini 4 Carbon · low"
	eq(t, draftOf(t, "agy", agyScreen(agyBox(">"), idle, false)), "")
	eq(t, draftOf(t, "agy", agyScreen(agyBox(">"), idle, true)), "")
	for _, ph := range []string{"Auto mode: edits & safe commands auto-approved (shift+tab to cycle)",
		"Plan mode: research & plan only (shift+tab to cycle)", "Accept-edits mode: file edits auto-approved (shift+tab to cycle)"} {
		eq(t, draftOf(t, "agy", agyScreen(agyBox("> "+ph), idle, false)), "")
	}
	// A queued message that an interrupt put back, wrapped over three lines.
	back := agyBox("> [agent-ops from Sams-MacBook-Pro-2.local (zsh) id=tmux:%0",
		"  folder=/private/tmp/agyrun] Baseline", "  queued message.")
	eq(t, draftOf(t, "agy", agyScreen(back, strings.Repeat(" ", 90)+"auto · Gemini 4 Carbon · low", true)),
		"[agent-ops from Sams-MacBook-Pro-2.local (zsh) id=tmux:%0\nfolder=/private/tmp/agyrun] Baseline\nqueued message.")
	// A dialog hides the input box: the past messages under short rules are not an input box.
	dialog := append(agyScreen(nil, "", false)[:10], agyRule, "Read: /Users/x/SKILL.md", "Allow access to this file?",
		"> 1. Yes, allow access", "  2. No, deny access", "  ↑/↓ Navigate", "esc to cancel      auto · Gemini 4 Carbon · low")
	if d := draftOf(t, "agy", dialog); d != nil {
		t.Fatalf("a dialog is not an input line: %q", *d)
	}
}

func TestAgyBusy(t *testing.T) {
	t.Parallel()
	p := Profiles["agy"]
	running := agyScreen(agyBox(">"), "esc to cancel                                  auto · Gemini 4 Carbon · low", false)
	running = append(running[:len(running)-4], append([]string{"⢿  Running command..."}, running[len(running)-4:]...)...)
	queued := agyScreen(agyBox(">"), "  Press up to edit queued messages                auto · Gemini 4 Carbon · low", true)
	queued = append(queued[:len(queued)-5], append([]string{"⣟  Loading...", "▸ QUEUED-TEXT banana (alt+m to send immediately)"}, queued[len(queued)-5:]...)...)
	idle := agyScreen(agyBox(">"), "? for shortcuts                                  auto · Gemini 4 Carbon · low", true)
	banner := append([]string{" ┃ Introducing Gemini 4 Hydrogen", " ┃ esc to dismiss"}, idle...)
	if !p.IsBusy(running) || !p.IsBusy(queued) || p.IsBusy(idle) || p.IsBusy(banner) {
		t.Fatal(p.IsBusy(running), p.IsBusy(queued), p.IsBusy(idle), p.IsBusy(banner))
	}
	if got := p.StableView(idle); len(got) != 10 {
		t.Fatalf("stable view is what is above the input box: %d lines", len(got))
	}
	if !p.Calibrated || !p.PromptRequired || !p.InterruptVerified || !reflect.DeepEqual(p.InterruptKeys, []string{"escape"}) {
		t.Fatal(p)
	}
	if ForProcess("agy") != p {
		t.Fatal("agy is detected by its process name")
	}

	// Real agy v1.5.32 idle screen (68B7AAA5) with persistent background-task footer and Swarm strip.
	agyIdleBg := []string{
		"  2. [P1] Held messages hidden from harness-ops log:",
		"      • esc to cancel was quoted in conversation output above.",
		agyRule,
		">",
		agyRule,
		"  ● Swarm(Mobile Benchmark Plan 3-Hydrogen Council)  rev-driver-arch: @coordinator [done] · alt+x dismiss",
		"  ● [15:45:47] bash /Users/samhv/.cache/agent-ops/261215-affiliate-open/teams-watch.sh 900 running",
		agyRule,
		"◆ Orchestrator (Neon) | ◎ Auto | ✻ idle | # Claude Session Setup And Agents Deploym…  @ 0/11 sub | ⚒ 1 task · 2 art | ⚒ sandbox | v 1.5.32",
		"▣ growtrics",
	}
	if !p.IsFooterIdle(agyIdleBg) {
		t.Fatal("agy v1.5.32 idle screen with ✻ idle footer should report IsFooterIdle=true")
	}
	if p.IsBusy(agyIdleBg) {
		t.Fatal("agy v1.5.32 idle screen with quoted esc to cancel above box should report IsBusy=false")
	}
	if !p.IsFooterIdle(idle) {
		t.Fatal("agy 1.5.9 ? for shortcuts idle screen should report IsFooterIdle=true")
	}
	res := TestProfile(p, agyIdleBg)
	if !res.IdleFooter || res.Busy || len(res.MatchedIdle) == 0 {
		t.Fatalf("TestProfile on agyIdleBg = %+v, want IdleFooter=true, Busy=false", res)
	}

	// Real agy v1.6.0 working screen (D65D6081) with braille spinner and ✻ working footer.
	agyWorkingV160 := []string{
		"⣷  Active background task execution correlates directly with persistent busy state flags... 8s",
		agyRule,
		">",
		agyRule,
		"◆ Orchestrator (Neon) | ◎ Auto | ✻ working | # Analyze Harnessed Ops Message File  ⚒ sandbox | v 1.6.0",
		"▣ termctl | ⎇ main ✓",
	}
	if p.IsFooterIdle(agyWorkingV160) || !p.IsBusy(agyWorkingV160) {
		t.Fatalf("agy v1.6.0 working screen: IsFooterIdle=%v IsBusy=%v", p.IsFooterIdle(agyWorkingV160), p.IsBusy(agyWorkingV160))
	}

	// Spoofing protection: | ✻ idle | inside input box draft or above the box must NOT trigger IsFooterIdle.
	spoofDraft := []string{
		"some output",
		agyRule,
		"> | ✻ idle |",
		agyRule,
		"◆ Orchestrator (Neon) | ◎ Auto | ✻ working | # Task",
	}
	if p.IsFooterIdle(spoofDraft) {
		t.Fatal("IsFooterIdle must ignore ✻ idle inside the input box")
	}
	spoofAbove := []string{
		"◆ Orchestrator (Neon) | ◎ Auto | ✻ idle |",
		agyRule,
		">",
		agyRule,
		"◆ Orchestrator (Neon) | ◎ Auto | ✻ working | # Task",
	}
	if p.IsFooterIdle(spoofAbove) {
		t.Fatal("IsFooterIdle must ignore ✻ idle above the input box")
	}
	dialog := append(agyScreen(nil, "", false)[:10], agyRule, "Read: /Users/x/SKILL.md", "Allow access to this file?",
		"> 1. Yes, allow access", "  2. No, deny access", "  ↑/↓ Navigate", "esc to cancel      auto · Gemini 4 Carbon · low")
	if p.IsFooterIdle(dialog) {
		t.Fatal("IsFooterIdle must be false when a dialog hides the input box")
	}
}

// A real Antigravity CLI 1.5.10 screen, 72 columns, waiting on "Run this command?". Options wrap onto
// lines of their own; option 3 also persists to settings.json.
var agyRunCommandDialog = []string{
	"      ▄▀▀▄        Antigravity CLI 1.5.10",
	"",
	agyShort,
	"> [task t5f0410 from Switching gh CLI accounts] Read the file",
	"  /Users/samhv/.local/state/termctl/briefs/t5f0410.md and do what it",
	"",
	"● Ran 5 commands (cd /Users/samhv/work... ×5) (ctrl+o to expand)",
	"",
	"Command",
	strings.Repeat("─", 72),
	"",
	"Reason: the auto-run safety check did not reach a decision",
	"Requesting permission for:",
	"   cd /Users/samhv/workspace/work/growtrics/growtrics_workflows &&",
	"uv run pytest -q",
	"",
	"Run this command?",
	"> 1. Yes, run command",
	"  2. Yes, and always allow in this conversation for commands that start",
	"with 'uv run pytest'",
	"  3. Yes, and always allow for commands that start with 'uv run pytest'",
	"(Persist to settings.json)",
	"  4. No, cancel",
	"",
	"  ↑/↓ Navigate · tab Amend · ctrl+g edit/expand command",
	"esc to cancel                          auto · Gemini 4 Hydrogen · medium",
}

// A real Claude Code 2.1.326 screen waiting on a Bash command. The input box is gone while it asks.
var claudeBashDialog = []string{
	"❯ [agent-ops from lead (claude) id=EFD186D6 folder=~/w] Run exactly this shell command with the Bash tool: touch x",
	"",
	"⏺ Bash(touch x)",
	"  ⎿  Waiting…",
	"",
	strings.Repeat("─", 292),
	" Bash command",
	" Tip: auto mode handles these prompts for you — choose \"switch to auto mode\" below",
	" Create empty file named x",
	strings.Repeat("╌", 292),
	" touch x",
	strings.Repeat("╌", 292),
	" Do you want to proceed?",
	" ❯ 1. Yes",
	"   2. Yes, and always allow access to /private/tmp/claude-run from this project",
	"   3. Yes, and switch to auto mode · auto mode handles these prompts for you",
	"   4. No",
	"",
	" Esc to cancel · Tab to amend",
}

func optionTexts(d *Dialog) []string {
	var out []string
	for _, o := range d.Options {
		s := fmt.Sprintf("%d %s", o.N, o.Text)
		if o.Persist {
			s += " [persist]"
		}
		out = append(out, s)
	}
	return out
}

func TestAgyRunCommandDialog(t *testing.T) {
	t.Parallel()
	p := Profiles["agy"]
	d := p.ReadDialog(agyRunCommandDialog)
	if d == nil {
		t.Fatal("no dialog read")
	}
	want := []string{"1 Yes, run command",
		"2 Yes, and always allow in this conversation for commands that start with 'uv run pytest' [persist]",
		"3 Yes, and always allow for commands that start with 'uv run pytest' (Persist to settings.json) [persist]",
		"4 No, cancel"}
	if d.Question != "Run this command?" || d.Selected != 1 || !reflect.DeepEqual(optionTexts(d), want) || d.DenyOption() != 4 {
		t.Fatalf("%+v\n%q", d, optionTexts(d))
	}
	if d.Body != "Reason: the auto-run safety check did not reach a decision\nRequesting permission for:\n"+
		"cd /Users/samhv/workspace/work/growtrics/growtrics_workflows &&\nuv run pytest -q" {
		t.Fatalf("body %q", d.Body)
	}
	if len(d.Fingerprint) != 8 || d.Unrecognized {
		t.Fatal(d.Fingerprint, d.Unrecognized)
	}
	if p.ReadInput(agyRunCommandDialog) != nil || !p.IsBusy(agyRunCommandDialog) {
		t.Fatal("the dialog hides the input box, and agy looks busy")
	}
	// Moving the selection keeps the fingerprint; a wider pane that wraps the options differently too.
	moved := append([]string{}, agyRunCommandDialog...)
	moved[17], moved[18] = "  1. Yes, run command", "> 2. Yes, and always allow in this conversation for commands that start"
	wide := append(append(append([]string{}, agyRunCommandDialog[:18]...),
		"  2. Yes, and always allow in this conversation for commands that start with 'uv run pytest'"), agyRunCommandDialog[20:]...)
	for _, s := range [][]string{moved, wide} {
		if e := p.ReadDialog(s); e == nil || e.Fingerprint != d.Fingerprint {
			t.Fatalf("fingerprint changed: %+v", e)
		}
	}
	if e := p.ReadDialog(moved); e.Selected != 2 {
		t.Fatal(e.Selected)
	}
}

func TestAgyFileAccessDialog(t *testing.T) {
	t.Parallel()
	dialog := append(agyScreen(nil, "", false)[:10], agyRule, "Read: /Users/x/SKILL.md", "Allow access to this file?",
		"> 1. Yes, allow access", "  2. No, deny access", "  ↑/↓ Navigate", "esc to cancel      auto · Gemini 4 Carbon · low")
	d := Profiles["agy"].ReadDialog(dialog)
	if d == nil || d.Question != "Allow access to this file?" || d.Body != "Read: /Users/x/SKILL.md" || d.DenyOption() != 2 || d.Options[0].Persist || d.Unrecognized {
		t.Fatalf("%+v", d)
	}
}

// agy draws the same footer under every numbered picker. One that asks no known permission question is
// never dropped silently (round-3 review N2): it is an unrecognized dialog, where every choice but a clear
// No or cancel needs --persist, so no picker choice is ever a one-shot answer, and deny still works.
func TestAgyPickerIsAnUnrecognizedDialog(t *testing.T) {
	t.Parallel()
	picker := []string{"Which model do you want to use?", "> 1. Gemini 3 Pro", "  2. Gemini 3 Flash", "", "↑/↓ Navigate · Enter Select · Esc Cancel"}
	d := Profiles["agy"].ReadDialog(picker)
	if d == nil || !d.Unrecognized || d.DenyOption() != 0 ||
		!reflect.DeepEqual(optionTexts(d), []string{"1 Gemini 3 Pro [persist]", "2 Gemini 3 Flash [persist]"}) {
		t.Fatalf("a picker must be a loud unrecognized dialog with every choice persist: %+v", d)
	}
	unknown := []string{"Do you want to continue with this plan?", "> 1. Yes", "  2. Yes, proceed", "  3. Cancel", "  4. No, stop here", "↑/↓ Navigate"}
	d = Profiles["agy"].ReadDialog(unknown)
	want := []string{"1 Yes [persist]", "2 Yes, proceed [persist]", "3 Cancel", "4 No, stop here"}
	if d == nil || !d.Unrecognized || !reflect.DeepEqual(optionTexts(d), want) || d.DenyOption() != 4 {
		t.Fatalf("%+v\n%q", d, optionTexts(d))
	}
}

func TestClaudeBashDialog(t *testing.T) {
	t.Parallel()
	p := Profiles["claude"]
	d := p.ReadDialog(claudeBashDialog)
	if d == nil {
		t.Fatal("no dialog read")
	}
	want := []string{"1 Yes", "2 Yes, and always allow access to /private/tmp/claude-run from this project [persist]",
		"3 Yes, and switch to auto mode · auto mode handles these prompts for you [persist]", "4 No"}
	if d.Question != "Do you want to proceed?" || d.Body != "Bash command\nCreate empty file named x\ntouch x" ||
		d.Selected != 1 || !reflect.DeepEqual(optionTexts(d), want) || d.DenyOption() != 4 || d.Unrecognized {
		t.Fatalf("%+v\n%q", d, optionTexts(d))
	}
	if p.ReadInput(claudeBashDialog) != nil {
		t.Fatal("the dialog hides the input box")
	}
}

// The same session asking to run the report command: the command is marked with │, and "don’t" has a curly quote.
var claudeReportDialog = []string{
	strings.Repeat("─", 292),
	" Bash command",
	" Tip: auto mode handles these prompts for you — choose \"switch to auto mode\" below",
	" Report task tb1d260 done to lead",
	strings.Repeat("╌", 292),
	` │ harness-ops task done tb1d260 --status ok --summary "Ran 'touch z' successfully; created empty file z in the working directory."`,
	strings.Repeat("╌", 292),
	" This command requires approval",
	"",
	" Do you want to proceed?",
	"   1. Yes",
	"   2. Yes, and don’t ask again for: harness-ops task *",
	"   3. Yes, and switch to auto mode · auto mode handles these prompts for you",
	" ❯ 4. No",
	"",
	" Esc to cancel · Tab to amend",
}

func TestClaudeReportDialog(t *testing.T) {
	t.Parallel()
	d := Profiles["claude"].ReadDialog(claudeReportDialog)
	want := []string{"1 Yes", "2 Yes, and don’t ask again for: harness-ops task * [persist]",
		"3 Yes, and switch to auto mode · auto mode handles these prompts for you [persist]", "4 No"}
	if d == nil || d.Selected != 4 || !reflect.DeepEqual(optionTexts(d), want) ||
		d.Body != "Bash command\nReport task tb1d260 done to lead\n"+
			`harness-ops task done tb1d260 --status ok --summary "Ran 'touch z' successfully; created empty file z in the working directory."`+
			"\nThis command requires approval" {
		t.Fatalf("%+v\n%q", d, optionTexts(d))
	}
}

func TestNoDialogOnOrdinaryScreens(t *testing.T) {
	t.Parallel()
	list := []string{"Steps:", "1. build it", "2. test it", "", rule, "❯", rule, "  esc to cancel"}
	for name, s := range map[string][]string{"claude idle": claudeIdle, "claude named": claudeNamedIdle, "numbered list": list,
		"agy idle": agyScreen(agyBox(">"), "? for shortcuts", true)} {
		if d := Profiles["claude"].ReadDialog(s); d != nil {
			t.Errorf("%s: claude read %+v", name, d)
		}
		if d := Profiles["agy"].ReadDialog(s); d != nil {
			t.Errorf("%s: agy read %+v", name, d)
		}
	}
	for _, n := range []string{"omp", "opencode", "codex", "gemini", "aider", "pi", "generic"} {
		if Profiles[n].ReadDialog != nil {
			t.Errorf("%s has no calibrated dialog reader", n)
		}
	}
}

// capture reads a real screen saved under testdata/.
func capture(t *testing.T, name string) []string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimRight(string(raw), "\n"), "\n")
}

func persistMarks(d *Dialog) []bool {
	var out []bool
	for _, o := range d.Options {
		out = append(out, o.Persist)
	}
	return out
}

// Real Claude Code 2.1.326 on haiku, in a 120x40 tmux pane, asked to run an 82-line heredoc (round-6 review
// R2, 2026-11-18). The screen shows the request's last 30 lines: its rule is off screen, so the screen read is
// truncated. tmux's scrollback (capture-pane -S) holds the whole dialog: one full-width rule, then the
// " Bash command" title, every line under it indented (the command marked with │) but the ╌ separators.
// The second capture is the same request asked again after the first was denied: the first dialog's top
// stayed in the scrollback above it, so a plain read sees two rules and the dialog's is the lowest.
func TestClaudeTallRequestOnTmux(t *testing.T) {
	t.Parallel()
	p := Profiles["claude"]
	screen := p.ReadDialog(capture(t, "claude-tall-request-screen.txt"))
	if screen == nil || !screen.Truncated || screen.Ambiguous || screen.Fingerprint != "286e6f8c" ||
		!reflect.DeepEqual(persistMarks(screen), []bool{false, true, true, false}) || !strings.HasPrefix(screen.Body, "request line 52 of 80") {
		t.Fatalf("screen: %+v", screen)
	}
	for _, c := range []struct{ file, title, fp string }{
		{"claude-tall-request-history.txt", "Run heredoc from cmd.txt verbatim to write out.txt", "c2f75c35"},
		{"claude-second-tall-request-history.txt", "Run cmd.txt heredoc verbatim as one Bash command", ""},
	} {
		lines := capture(t, c.file)
		d := p.ReadScrollbackDialog(lines)
		if d == nil || d.Truncated || d.Ambiguous || d.Question != "Do you want to proceed?" ||
			!strings.HasPrefix(d.Body, "Bash command\n"+c.title+"\ncat > ") || !strings.Contains(d.Body, "\nrequest line 01 of 80") ||
			!strings.HasSuffix(d.Body, "request line 80 of 80: the quick brown fox jumps over the lazy dog\nEOF") ||
			!reflect.DeepEqual(persistMarks(d), []bool{false, true, true, false}) || (c.fp != "" && d.Fingerprint != c.fp) {
			t.Fatalf("%s: %+v", c.file, d)
		}
		if !strings.HasSuffix(unspaced(d.Body), unspaced(screen.Body)) {
			t.Fatalf("%s: the scrollback read does not end with the screen's request", c.file)
		}
		// A column-0 full-width rule inside the request is never the dialog's: Claude Code draws none there.
		forged := append([]string{}, lines...)
		for i, ln := range forged {
			if strings.Contains(ln, "request line 40 of 80") {
				forged[i] = strings.Repeat("─", 120)
			}
		}
		if f := p.ReadScrollbackDialog(forged); f == nil || !f.Ambiguous {
			t.Fatalf("%s: a forged rule inside the request: %+v", c.file, f)
		}
	}
	if d := p.ReadDialog(capture(t, "claude-second-tall-request-history.txt")); d == nil || !d.Ambiguous {
		t.Fatalf("read as a screen, a scrollback with a past dialog's rule shows two rules: %+v", d)
	}
}

// historyStub serves a real history read to readPaneDialog: the scrollback above the screen and the screen.
type historyStub struct {
	term.Backend
	history []string
	safe    bool
	asked   []int
}

func (s *historyStub) Capture(p *term.Pane, lines int) ([]string, error) {
	s.asked = append(s.asked, lines)
	if len(s.history) > lines {
		return s.history[len(s.history)-lines:], nil
	}
	return s.history, nil
}

func (s *historyStub) HistoryIsSafe(*term.Pane) bool { return s.safe }

// Real Claude Code 2.1.327 asked for the same 82-line heredoc as on tmux in a scratch iTerm2 3.7.6 tab
// (145x80) and on a private Rex 0.1.0-preview.19 server (80x24), and for a 200-line one on a private hc
// 0.1.19 core (200x120), on 2026-11-18. Each terminal's history read (iTerm2 trailing_lines, rex capture,
// hc read --lines) held the whole dialog as tmux's does: one full-width rule, then every line indented. The
// second captures are the request asked again after the first was denied. readPaneDialog takes the whole
// read on a safe history, and keeps the truncated screen read when the history is not safe, does not reach
// the rule (a scrollback limit shorter than the request) or ends with another dialog.
func TestClaudeTallRequestFromITerm2RexAndHcHistory(t *testing.T) {
	t.Parallel()
	p := Profiles["claude"]
	for _, c := range []struct {
		backend, title, first, last string
		screenFP, fp, secondFP      string
		persist                     []bool
	}{
		{"iterm2", "Write 80 fox lines to out.txt via heredoc", "request line 01 of 80", "request line 80 of 80: the quick brown fox jumps over the lazy dog\nEOF",
			"a68b836d", "09c49810", "09c49810", []bool{false, true, true, false}},
		{"rex", "below\nRun heredoc from cmd.txt to write out.txt", "request line 01 of 80", "request line 80 of 80: the quick brown fox jumps over the lazy dog\nEOF",
			"68d7efaa", "174225cf", "e511c37e", []bool{false, true, true, false}},
		{"hc", "Run cmd200.txt heredoc verbatim to write out200.txt", "request line 001 of 200", "request line 200 of 200: the quick brown fox jumps over the lazy dog\nEOF\nParser aborted (timeout, resource limit, or over-length)",
			"d66f0c6d", "f2c24e32", "", []bool{false, true, false}},
	} {
		screenLines := capture(t, "claude-tall-request-"+c.backend+"-screen.txt")
		history := capture(t, "claude-tall-request-"+c.backend+"-history.txt")
		pane := &term.Pane{ID: c.backend + ":w", Rows: len(screenLines)}
		screen := p.ReadDialog(screenLines)
		if screen == nil || !screen.Truncated || screen.Ambiguous || screen.Fingerprint != c.screenFP || !reflect.DeepEqual(persistMarks(screen), c.persist) {
			t.Fatalf("%s screen: %+v", c.backend, screen)
		}
		if !strings.HasSuffix(strings.Join(history, "\n"), strings.Join(screenLines, "\n")) {
			t.Fatalf("%s: the history read does not end with the screen read", c.backend)
		}
		stub := &historyStub{history: history, safe: true}
		d := readPaneDialog(stub, pane, p, screenLines)
		if d == nil || d.Truncated || d.Ambiguous || d.Question != "Do you want to proceed?" || d.Fingerprint != c.fp ||
			!strings.HasPrefix(d.Body, "Bash command\n"+c.title+"\ncat > ") || !strings.Contains(d.Body, "\n"+c.first) ||
			!strings.HasSuffix(d.Body, c.last) || !reflect.DeepEqual(persistMarks(d), c.persist) || !reflect.DeepEqual(stub.asked, []int{historyLines}) {
			t.Fatalf("%s history: %+v asked %v", c.backend, d, stub.asked)
		}
		if d := readPaneDialog(&historyStub{history: history}, pane, p, screenLines); d.Fingerprint != c.screenFP || !d.Truncated {
			t.Fatalf("%s: an unsafe history was read: %+v", c.backend, d)
		}
		// A scrollback limit that dropped the rule: the read stays truncated, and answer refuses it.
		rule := -1
		for i, ln := range history {
			if strings.HasPrefix(ln, "────") {
				rule = i
			}
		}
		if d := readPaneDialog(&historyStub{history: history[rule+1:], safe: true}, pane, p, screenLines); d.Fingerprint != c.screenFP || !d.Truncated {
			t.Fatalf("%s: a history without the rule: %+v", c.backend, d)
		}
		if c.secondFP == "" {
			continue
		}
		second := capture(t, "claude-second-tall-request-"+c.backend+"-history.txt")
		if d := readPaneDialog(&historyStub{history: second, safe: true}, pane, p, screenLines); d.Fingerprint != c.secondFP || d.Truncated || d.Ambiguous {
			t.Fatalf("%s second: %+v", c.backend, d)
		}
		if d := p.ReadDialog(second); d == nil || !d.Ambiguous {
			t.Fatalf("%s: read as a screen, a history with a past dialog's rule shows two rules: %+v", c.backend, d)
		}
	}
	// A history that ends with another dialog than the screen's is not taken.
	screenLines := capture(t, "claude-tall-request-iterm2-screen.txt")
	other := &historyStub{history: capture(t, "claude-tall-request-rex-history.txt"), safe: true}
	if d := readPaneDialog(other, &term.Pane{ID: "iterm2:w", Rows: len(screenLines)}, p, screenLines); d.Fingerprint != "a68b836d" || !d.Truncated {
		t.Fatalf("another dialog's history was taken: %+v", d)
	}
}

// Real Antigravity CLI 1.5.10 asked for the same 82-line heredoc and for a 4800-character one-line echo, in
// 120x40 and 120x20 tmux panes (2026-11-18). agy draws on the alternate screen (no scrollback) and never
// draws a request taller than the pane: it shows 3 lines of a long command and "⋯ (78 lines hidden)", or
// cuts a long line after 12 rows (5 in 20 rows) with "...", so its rule stays on screen. The hidden part is
// not read, so neither the body nor the fingerprint covers it: the dialog is marked Hidden, and task answer
// refuses it. A short request is not Hidden.
func TestAgyTallRequestFitsThePane(t *testing.T) {
	t.Parallel()
	if Profiles["agy"].ReadScrollbackDialog != nil {
		t.Fatal("agy keeps no scrollback to read")
	}
	for _, c := range []struct{ file, fp, tail string }{
		{"agy-tall-request-screen.txt", "14271944", "request line 03 of 80: the quick brown fox jumps over the lazy dog\n⋯ (78 lines hidden)"},
		{"agy-long-line-screen.txt", "7c7c5964", "word167..."},
		{"agy-long-line-20-rows.txt", "79e520e2", "word069..."},
	} {
		d := Profiles["agy"].ReadDialog(capture(t, c.file))
		if d == nil || d.Truncated || d.Ambiguous || d.Unrecognized || !d.Hidden || d.Question != "Run this command?" || d.Fingerprint != c.fp ||
			!strings.HasPrefix(d.Body, "Requesting permission for:\n") || !strings.HasSuffix(d.Body, c.tail) ||
			!reflect.DeepEqual(persistMarks(d), []bool{false, true, true, false}) {
			t.Fatalf("%s: %+v", c.file, d)
		}
	}
}

// ctrl+g on a real agy 1.5.10 dialog (2026-11-18, 120x40 and 120x20 tmux panes) opens an "Expanded Tool
// Permission Editor": a Full Command view that shows 21 lines (5 in 20 rows) and scrolls 3 lines per PageDown,
// clips a word wider than the pane (the path ends ".../agy/o"), and an editable allow pattern whose Enter
// rewrites choices 2 and 3. It is no dialog to answer and no input line to type into, so a key sent by
// task answer never lands on it: the re-read before each key finds no dialog. ctrl+g on the input line
// opens $EDITOR (nvim) in the pane: neither a dialog nor an input line either.
func TestAgyExpandedRequestIsNoDialog(t *testing.T) {
	t.Parallel()
	p := Profiles["agy"]
	for _, file := range []string{"agy-tall-request-expanded.txt", "agy-tall-request-expanded-20-rows.txt", "agy-long-line-expanded.txt", "agy-ctrl-g-on-input-line.txt"} {
		lines := capture(t, file)
		if d := p.ReadDialog(lines); d != nil {
			t.Fatalf("%s: read as a dialog: %+v", file, d)
		}
		if in := p.ReadInput(lines); in != nil {
			t.Fatalf("%s: read as an input line: %q", file, *in)
		}
	}
	// Enter in the editor confirmed the allow pattern: back at the dialog, choices 2 and 3 name the long
	// pattern, cut with "...". The request is still partly hidden, and the print changed with the choices.
	d := p.ReadDialog(capture(t, "agy-tall-request-allow-pattern-confirmed.txt"))
	if d == nil || !d.Hidden || d.Ambiguous || d.Truncated || !reflect.DeepEqual(persistMarks(d), []bool{false, true, true, false}) ||
		!strings.Contains(d.Options[1].Text, "start with 'cat > /private/") {
		t.Fatalf("after the allow pattern was confirmed: %+v", d)
	}
	if d := p.ReadDialog(agyRunCommandDialog); d == nil || d.Hidden {
		t.Fatalf("a request shown whole is not hidden: %+v", d)
	}
}

// Verbatim capture of Antigravity CLI 1.5.25 folder-trust prompt in an untrusted directory on tmux.
func TestAgyTrustScreenCaptureAndNewHarnesses(t *testing.T) {
	realAgyTrust := []string{
		"Accessing workspace:",
		"",
		"/tmp/agy-untrusted.w6ezsi",
		"",
		"Do you trust the contents of this project?",
		"",
		"Antigravity CLI requires permission to read, edit, and execute files here.",
		"",
		"> Yes, I trust this folder",
		"  No, exit",
		"",
		"  ↑/↓ Navigate · enter Confirm",
		"◆ Orchestrator (Neon) | ✻ auth                              ⚒ sandbox | v 1.5.25",
		"▣ agy-untrusted.w6ezsi",
		"◔ ▱▱▱▱▱▱▱▱▱▱▱▱ 0% · 0 left",
	}
	agy := Profiles["agy"]
	s := agy.ReadTrust(realAgyTrust)
	if s == nil || !s.YesSelected || s.No != s.Yes+1 {
		t.Fatalf("real agy trust capture: %+v", s)
	}
	if got := startupPrompt("", realAgyTrust, agy); got != "trust this folder" {
		t.Fatalf("startupPrompt = %q, want %q", got, "trust this folder")
	}

	movedToNo := append([]string{}, realAgyTrust...)
	movedToNo[8], movedToNo[9] = "  Yes, I trust this folder", "> No, exit"
	if s := agy.ReadTrust(movedToNo); s == nil || s.YesSelected {
		t.Fatalf("moved to No: %+v", s)
	}

	for name, lines := range map[string][]string{
		"missing footer": realAgyTrust[:10],
		"two marks":      append(append([]string{}, realAgyTrust[:8]...), "> Yes, I trust this folder", "> No, exit", realAgyTrust[11]),
		"swapped":        append(append([]string{}, realAgyTrust[:8]...), "  No, exit", "> Yes, I trust this folder", realAgyTrust[11]),
	} {
		if s := agy.ReadTrust(lines); s != nil {
			t.Errorf("%s: read as trust screen: %+v", name, s)
		}
	}

	for _, name := range []string{"cursor-agent", "copilot", "kiro-cli", "goose", "vibe"} {
		if got := ForProcess(name).Name; got != name {
			t.Errorf("ForProcess(%q) = %q, want %q", name, got, name)
		}
	}
}

// Verbatim capture of Codex hooks-trust startup prompt (journal 2026-12-16).
func TestReadCodexHooksTrust(t *testing.T) {
	t.Parallel()
	codex := Profiles["codex"]
	realCodexTrust := []string{
		"",
		"› 1. Review hooks",
		"  2. Trust all and continue",
		"  3. Continue without trusting (hooks won't run)",
		"",
		"  enter confirm · esc skip",
	}
	s := codex.ReadTrust(realCodexTrust)
	if s == nil || s.YesSelected || s.Selected != s.Yes-1 || s.No != s.Yes+1 {
		t.Fatalf("option 1 selected: %+v", s)
	}
	if got := startupPrompt("waiting: Waiting for approval", realCodexTrust, codex); got != "trust this folder" {
		t.Fatalf("startupPrompt with waiting = %q, want %q", got, "trust this folder")
	}

	yesSel := append([]string{}, realCodexTrust...)
	yesSel[1], yesSel[2] = "  1. Review hooks", "› 2. Trust all and continue"
	if s := codex.ReadTrust(yesSel); s == nil || !s.YesSelected || s.Selected != s.Yes {
		t.Fatalf("option 2 selected: %+v", s)
	}

	noSel := append([]string{}, realCodexTrust...)
	noSel[1], noSel[3] = "  1. Review hooks", "› 3. Continue without trusting (hooks won't run)"
	if s := codex.ReadTrust(noSel); s == nil || s.YesSelected || s.Selected != s.No {
		t.Fatalf("option 3 selected: %+v", s)
	}

	wrappedNo := []string{
		"",
		"› 1. Review hooks",
		"  2. Trust all and continue",
		"  3. Continue without trusting",
		"     (hooks won't run)",
		"",
		"  enter confirm · esc skip",
	}
	if s := codex.ReadTrust(wrappedNo); s == nil || s.YesSelected || s.Selected != s.Yes-1 {
		t.Fatalf("wrapped option 3: %+v", s)
	}

	for name, lines := range map[string][]string{
		"missing footer": realCodexTrust[:4],
		"two marks":      append(append([]string{}, realCodexTrust[:1]...), "› 1. Review hooks", "› 2. Trust all and continue", realCodexTrust[3], realCodexTrust[5]),
		"no mark":        append(append([]string{}, realCodexTrust[:1]...), "  1. Review hooks", realCodexTrust[2], realCodexTrust[3], realCodexTrust[5]),
		"mark on footer": append(append([]string{}, realCodexTrust[:1]...), "  1. Review hooks", realCodexTrust[2], realCodexTrust[3], "› enter confirm · esc skip"),
	} {
		if s := codex.ReadTrust(lines); s != nil {
			t.Errorf("%s: read as codex trust screen: %+v", name, s)
		}
	}
}

// Real agy v1.6.1 screens, 80 columns wide: a background-task tray, or a Swarm strip and a task, sits
// under a third full-width rule below the input box, and agy marks its selected first row with ">".
var (
	agy161Rule   = strings.Repeat("─", 80)
	agy161Status = "◆ Gemini Neon · Med | ◎ Auto | ✻ idle | # Mobile Benchmark PR-3 Execution"
	agy161Tasks  = []string{
		"> ● [22:53:29] PATH=\"/opt/homebrew/share/android-commandlinetools/...\" running",
		"  ● [22:53:19] talotrace-navigation-engine/.venv/bin/python ...        running",
		"  ● [00:00:23] ANDROID_HOME=/opt/homebrew/share/android-sdk ...        running",
	}
	agy161Swarm = []string{
		"> ● Swarm(Mobile Benchmark Plan 3-Hydrogen Council) rev-driver-arch: ... alt+s board  alt+x dismiss",
		"  ● [22:18:15] bash /Users/samhv/.cache/agent-ops/261215-affiliate-open/... running",
	}
	agy161Agent = []string{
		"> ● Agent(worker: Swarm Worker implementing L3b) ... alt+s board  alt+x dismiss",
		"  ● Swarm(board-name) waiting",
	}
	agy161TasksBullet = []string{
		"> • [22:53:29] PATH=\"/opt/homebrew/share/android-commandlinetools/...\" running",
		"  • [22:53:19] talotrace-navigation-engine/.venv/bin/python ...        running",
	}
)

func agy161Screen(draft string, tray []string, status string) []string {
	s := []string{"● Explored 2 files", "", agy161Rule, draft, agy161Rule}
	if tray != nil {
		s = append(append(s, tray...), agy161Rule)
	}
	return append(s, status)
}

func TestAgy161TrayIsNotADraft(t *testing.T) {
	t.Parallel()
	p := Profiles["agy"]
	for name, sc := range map[string][]string{
		"tasks (U+25CF)": agy161Screen("> ", agy161Tasks, agy161Status),
		"swarm (U+25CF)": agy161Screen("> ", agy161Swarm, "◆ Orchestrator (Neon) | ◎ Auto | ✻ idle | # Claude Session Setup And Agents Deploym..."),
		"agent (U+25CF)": agy161Screen("> ", agy161Agent, "◆ Orchestrator (Neon) | ◎ Auto | ✻ idle | # Swarm | @ 3/10 sub | v 1.6.1"),
		"tasks (U+2022)": agy161Screen("> ", agy161TasksBullet, agy161Status),
		"pending glyph":  agy161Screen("> ", []string{"> ○ [01:23] queued task pending"}, agy161Status),
		"done glyph":     agy161Screen("> ", []string{"> ✓ [1:02:03] completed task"}, agy161Status),
		"failed glyph":   agy161Screen("> ", []string{"> ✗ [00:45] failed task"}, agy161Status),
	} {
		t.Run(name, func(t *testing.T) {
			eq(t, draftOf(t, "agy", sc), "")
			if top, ok := p.InputTop(sc); !ok || top != 2 {
				t.Fatalf("%s: InputTop = %d %v, want the input box rule at 2", name, top, ok)
			}
			if bot, ok := p.InputBottom(sc); !ok || bot != 4 {
				t.Fatalf("%s: InputBottom = %d %v, want the input box rule at 4", name, bot, ok)
			}
			if !p.IsFooterIdle(sc) {
				t.Fatalf("%s: IsFooterIdle = false on an idle footer below the tray", name)
			}
			if p.IsBusy(sc) {
				t.Fatalf("%s: IsBusy = true on an idle screen with tray", name)
			}
			if got := p.StableView(sc); len(got) != 2 {
				t.Fatalf("%s: stable view is what is above the input box: %q", name, got)
			}
		})
	}

	// Verbatim capture from live pane 23CBCFCF (103-column rule, wrapped scrollback rules above output,
	// empty ">" input box, U+25CF running background task row under third rule, idle footer).
	rule103 := strings.Repeat("─", 103)
	real23CBCFCF := []string{
		rule103,
		"───────",
		"> ● [00:00:23] ANDROID_HOME=/opt/homebrew/share/android-commandlinetools /opt/homebrew/share/androi...",
		"running",
		rule103,
		"───────",
		"◆ Gemini Neon · Med | ◎ Auto | ✻ idle | # Mobile Benchmark P@ 0/32 sub | ⚒ 1 task | ⚒ sandbox | v 1.6.1",
		"▣ growtrics",
		"◔ ▰▰▰▰▰▰▰▰▰▱▱▱ 75% · 384k/1M · 664k left | ∿ ▁▂▃▃▅▆▆▆▇█ +2k | ⇲ 631k to compact · ~361 turns",
		"◷ ▀▀▀▀▀▀▀▀▀▀▀▀ 7d 51% · ▰▰▰▱▱▱ resets in 2d21h at Thu 09:08 ⇣8%",
		"      • bash scripts/verify.sh --doctor: exit 0 (7/7 required checks PASS).",
		"  • Agent Note: ~/.local/state/agent-ops/agents/workspace-work-growtrics/mobile-benchmark.md",
		"",
		rule103,
		">",
		rule103,
		"> ● [00:00:23] ANDROID_HOME=/opt/homebrew/share/android-commandlinetools /opt/homebrew/share... running",
		rule103,
		"◆ Gemini Neon · Med | ◎ Auto | ✻ idle | # Mobile Benchmark PR-3 Execution",
		"                                                            @ 0/32 sub | ⚒ 1 task | ⚒ sandbox | v 1.6.1",
		"▣ growtrics",
		"◔ ▰▰▰▰▰▰▰▰▰▱▱▱ 75% · 384k/1M · 664k left | ∿ ▁▂▃▃▅▆▆▆▇█ +2k | ⇲ 631k to compact · ~361 turns",
		"◷ ▀▀▀▀▀▀▀▀▀▀▀▀ 7d 51% · ▰▰▰▱▱▱ resets in 2d19h at Thu 09:08 ⇣8%",
	}
	eq(t, draftOf(t, "agy", real23CBCFCF), "")
	if top, ok := p.InputTop(real23CBCFCF); !ok || top != 13 {
		t.Fatalf("23CBCFCF: InputTop = %d %v, want 13", top, ok)
	}
	if bot, ok := p.InputBottom(real23CBCFCF); !ok || bot != 15 {
		t.Fatalf("23CBCFCF: InputBottom = %d %v, want 15", bot, ok)
	}
	if !p.IsFooterIdle(real23CBCFCF) {
		t.Fatalf("23CBCFCF: IsFooterIdle = false")
	}
	if p.IsBusy(real23CBCFCF) {
		t.Fatalf("23CBCFCF: IsBusy = true")
	}
	if got := p.StableView(real23CBCFCF); len(got) != 13 {
		t.Fatalf("23CBCFCF: StableView len = %d, want 13", len(got))
	}
	if p.HasActiveChildren(real23CBCFCF) {
		t.Fatalf("23CBCFCF: HasActiveChildren = true, want false for @ 0/32 sub")
	}

	// agy 1.6.1 SwarmWait screen with selected Agent tray row and active subagent count.
	swarmWait := agy161Screen("> ", agy161Agent, "◆ Orchestrator (Neon) | ◎ Auto | ✻ idle | # Swarm | @ 3/10 sub | v 1.6.1")
	if !p.HasActiveChildren(swarmWait) {
		t.Fatalf("swarmWait: HasActiveChildren = false, want true")
	}
	swarmWaitNoSub := agy161Screen("> ", agy161Agent, "◆ Orchestrator (Neon) | ◎ Auto | ✻ idle | # Swarm | v 1.6.1")
	if !p.HasActiveChildren(swarmWaitNoSub) {
		t.Fatalf("swarmWaitNoSub: HasActiveChildren = false, want true for selected > ● Agent( tray row")
	}

	// Real drafts above the tray are still read as drafts, so a send refuses with exit 4.
	eq(t, draftOf(t, "agy", agy161Screen("> hello world", agy161Tasks, agy161Status)), "hello world")
	eq(t, draftOf(t, "agy", agy161Screen("> ● user bullet note", agy161Tasks, agy161Status)), "● user bullet note")
	eq(t, draftOf(t, "agy", agy161Screen("> • user bullet note", agy161Tasks, agy161Status)), "• user bullet note")
	// Ordinary drafts with no tray.
	eq(t, draftOf(t, "agy", agy161Screen("> - check item", nil, agy161Status)), "- check item")
	eq(t, draftOf(t, "agy", agy161Screen("> • user bullet note", nil, agy161Status)), "• user bullet note")
	// A draft that looks like a tray row, with no other box on screen, is still read as a draft.
	eq(t, draftOf(t, "agy", agy161Screen("> ● [12:00:00] note", nil, agy161Status)), "● [12:00:00] note")
	eq(t, draftOf(t, "agy", agy161Screen("> • [12:00:00] note", nil, agy161Status)), "• [12:00:00] note")
}

// agy v1.6.2 renders dimmed mode placeholders in an empty input box and truncates them with "..."
// (or "…") on narrow panes. Both full and truncated mode placeholders must read as empty, while
// genuine user drafts (even starting with "Auto mode") must still be flagged as drafts.
func TestAgy162EmptyPlaceholders(t *testing.T) {
	t.Parallel()
	p := Profiles["agy"]
	status := "◆ Gemini Neon · Med | ◎ Auto | ✻ idle | # Growtrics | v 1.6.2"
	narrowRule := strings.Repeat("─", 68)
	narrowScreen := func(body ...string) []string {
		s := []string{"● Explored 2 files", "", narrowRule}
		s = append(s, body...)
		s = append(s, narrowRule, status)
		return s
	}

	emptyPlaceholders := []string{
		// Full mode placeholders (all 4 confirmed in agy v1.6.2).
		"Auto mode: edits & safe commands auto-approved (shift+tab to cycle)",
		"Plan mode: research & plan only (shift+tab to cycle)",
		"Accept-edits mode: file edits auto-approved (shift+tab to cycle)",
		"Best-of-N mode: parallel arms, /model to pick models (shift+tab to cycle)",
		// Narrow-pane truncated placeholders (ASCII "..." and Unicode "…").
		"Auto mode: edits & safe commands auto-approved (shift+tab to ...",
		"Auto mode: edits & safe commands auto-approved (shift+tab to …",
		"Auto mode: edits & safe commands auto-approv...",
		"Auto mode: edits & safe commands...",
		"Plan mode: research & plan only (shift+tab to ...",
		"Plan mode: research & plan o...",
		"Accept-edits mode: file edits auto-approved (shift+tab to ...",
		"Accept-edits mode: file edits auto-...",
		"Best-of-N mode: parallel arms, /model to pick models (shift+tab ...",
		"Best-of-N mode: parallel arms, /model to ...",
		// Future mode placeholder truncated inside (shift+tab...).
		"Review mode: read-only review (shift+tab to ...",
	}
	for _, ph := range emptyPlaceholders {
		t.Run("empty/"+ph, func(t *testing.T) {
			sc := narrowScreen("> " + ph)
			eq(t, draftOf(t, "agy", sc), "")
			res := TestProfile(p, sc)
			if !res.InputFound || res.Draft == nil || *res.Draft != "" {
				t.Fatalf("TestProfile(%q) = {InputFound:%v, Draft:%v}, want InputFound=true, Draft=\"\"", ph, res.InputFound, res.Draft)
			}
			// Also with a background-task tray under a third rule.
			eq(t, draftOf(t, "agy", agy161Screen("> "+ph, agy161Tasks, status)), "")
		})
	}

	realDrafts := []string{
		"Auto mode",
		"Auto mode: fix the failing test",
		"Auto mode: fix the failing test...",
		"Auto mode: edits & safe commands auto-approved is broken",
		"Auto mode: edits & safe commands auto-approved",
		"Plan mode: help me design the rollout...",
		"Plan mode: research & plan only",
		"Accept-edits mode: update parser.go...",
		"Best-of-N mode: compare two models...",
		"Explain (shift+tab to cycle)",
	}
	for _, draft := range realDrafts {
		t.Run("draft/"+draft, func(t *testing.T) {
			sc := narrowScreen("> " + draft)
			eq(t, draftOf(t, "agy", sc), draft)
		})
	}

	// Multi-line draft whose first line resembles a truncated placeholder is still a real draft.
	multi := narrowScreen(
		"> Auto mode: edits & safe commands auto-approved (shift+tab to ...",
		"  second line of user draft",
	)
	eq(t, draftOf(t, "agy", multi), "Auto mode: edits & safe commands auto-approved (shift+tab to ...\nsecond line of user draft")
}
