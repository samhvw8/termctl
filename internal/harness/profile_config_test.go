package harness

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/samhvw8/termctl/internal/term"
)

func TestEmbeddedProfilesAndMainProcessesLoaded(t *testing.T) {
	want := []string{
		"claude", "agy", "omp", "opencode", "codex", "gemini", "aider", "pi", "generic",
		"cursor-agent", "copilot", "kiro-cli", "droid", "amp", "goose", "crush", "kilo", "cline", "qwen", "kimi", "vibe",
	}
	if len(Profiles) != len(want) {
		t.Fatalf("Profiles count = %d, want %d (%v)", len(Profiles), len(want), KnownProfileNames())
	}
	for _, name := range want {
		p, ok := Profiles[name]
		if !ok || p == nil {
			t.Fatalf("missing embedded profile %q", name)
		}
		if p.Source != "built-in" {
			t.Errorf("%s Source = %q, want built-in", name, p.Source)
		}
		if name != "generic" && !term.IsMainProcess(name) {
			t.Errorf("%s not registered in MainProcesses", name)
		}
	}
	if p := Profiles["agy"]; p.ReadTrust == nil || p.ReadDialog == nil || !p.Calibrated {
		t.Fatalf("agy profile missing capabilities: ReadTrust=%v ReadDialog=%v Calibrated=%v",
			p.ReadTrust != nil, p.ReadDialog != nil, p.Calibrated)
	}
}

func TestLoadExternalProfilesOverlayAndCustom(t *testing.T) {
	t.Cleanup(ResetProfiles)
	dir := t.TempDir()

	// Partial overlay on built-in claude: keep input/trust/dialog parsers while changing stable_seconds and read_only_flags.
	override := `stable_seconds = 3.25
read_only_flags = "--permission-mode dontAsk"
`
	if err := os.WriteFile(filepath.Join(dir, "claude.toml"), []byte(override), 0o644); err != nil {
		t.Fatal(err)
	}

	// Brand-new custom harness with a prompt_line parser and custom busy pattern.
	custom := `processes = ["myagent", "myagent-cli"]
command = "myagent --tui"
slash = true
calibrated = true
prompt_required = true
stable_seconds = 2.0
interrupt_keys = ["ctrl-c"]
busy_patterns = ['Thinking\.\.\.']

[input]
kind = "prompt_line"
pattern = '^\s*my>\s?(.*)$'
placeholder = '^Type a prompt\.\.\.$'
drop_bottom = 1
`
	if err := os.WriteFile(filepath.Join(dir, "myagent.toml"), []byte(custom), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := ReloadProfiles(dir); err != nil {
		t.Fatal(err)
	}

	cl := Profiles["claude"]
	if cl.StableSeconds != 3.25 || cl.ReadOnlyFlags != "--permission-mode dontAsk" {
		t.Fatalf("override failed: stable=%g flags=%q", cl.StableSeconds, cl.ReadOnlyFlags)
	}
	if cl.ReadInput == nil || cl.ReadTrust == nil || cl.ReadDialog == nil {
		t.Fatalf("override dropped built-in parsers on claude")
	}
	if !strings.HasSuffix(cl.Source, "claude.toml") {
		t.Errorf("claude Source = %q", cl.Source)
	}

	my := Profiles["myagent"]
	if my == nil || my.Command != "myagent --tui" || !my.Calibrated || !my.PromptRequired {
		t.Fatalf("custom profile not loaded: %+v", my)
	}
	if !term.IsMainProcess("myagent") || !term.IsMainProcess("myagent-cli") {
		t.Fatalf("custom processes not registered: %v", term.ListMainProcesses())
	}
	if ForProcess("myagent-cli").Name != "myagent" {
		t.Fatalf("ForProcess(myagent-cli) = %s", ForProcess("myagent-cli").Name)
	}
	if got := my.ReadInput([]string{"hello", "my> Type a prompt...", "status"}); got == nil || *got != "" {
		t.Fatalf("placeholder got %v", deref(got))
	}
	if got := my.ReadInput([]string{"hello", "my> draft text", "status"}); got == nil || *got != "draft text" {
		t.Fatalf("draft got %v", deref(got))
	}
	if !my.IsBusy([]string{"Thinking...", "my> ", "status"}) {
		t.Fatal("expected myagent to match busy pattern")
	}
	if sv := my.StableView([]string{"a", "b", "tick"}); len(sv) != 2 || sv[1] != "b" {
		t.Fatalf("StableView = %v", sv)
	}
}

func TestLoadExternalProfilesValidationErrors(t *testing.T) {
	cases := map[string]struct {
		file string
		body string
		want string
	}{
		"unknown key": {
			file: "bad.toml",
			body: "interupt_keys = [\"ctrl-c\"]\n",
			want: "unknown key",
		},
		"invalid regex": {
			file: "bad.toml",
			body: "busy_patterns = [\"[unclosed\"]\n",
			want: "busy_patterns[0]",
		},
		"missing input mark": {
			file: "bad.toml",
			body: "[input]\nkind = \"ruled_box\"\n",
			want: "input.mark is required",
		},
		"invalid trust order": {
			file: "bad.toml",
			body: "[trust]\nyes_line = \"y\"\nno_line = \"n\"\norder = \"sideways\"\nmarker = \">\"\nfooter = \"Enter\"\n",
			want: "trust.order",
		},
		"invalid input exclude_body": {
			file: "bad.toml",
			body: "[input]\nkind = \"ruled_box\"\nmark = \">\"\nexclude_body = \"[unclosed\"\n",
			want: "input.exclude_body",
		},
		"unknown input kind": {
			file: "bad.toml",
			body: "[input]\nkind = \"magic\"\n",
			want: "unknown input.kind",
		},
		"invalid filename": {
			file: "bad name.toml",
			body: "command = \"x\"\n",
			want: "invalid harness name",
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Cleanup(ResetProfiles)
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, tc.file), []byte(tc.body), 0o644); err != nil {
				t.Fatal(err)
			}
			err := ReloadProfiles(dir)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got err=%v, want substring %q", err, tc.want)
			}
		})
	}
}

func TestExternalProfileExcludeBody(t *testing.T) {
	t.Cleanup(ResetProfiles)
	dir := t.TempDir()
	body := "[input]\nkind = \"ruled_box\"\nmark = \">\"\nwidest = true\nexclude_body = '^tray:'\n"
	if err := os.WriteFile(filepath.Join(dir, "boxy.toml"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := ReloadProfiles(dir); err != nil {
		t.Fatal(err)
	}
	p := Profiles["boxy"]
	if p == nil || p.ReadInput == nil {
		t.Fatalf("boxy not loaded: %+v", p)
	}
	rule := strings.Repeat("─", 40)
	screen := []string{rule, "> draft", rule, "> tray: job 1", rule, "status"}
	if got := p.ReadInput(screen); got == nil || *got != "draft" {
		t.Fatalf("ReadInput = %v, want the box above the excluded tray", deref(got))
	}
	if bot, ok := p.InputBottom(screen); !ok || bot != 2 {
		t.Fatalf("InputBottom = %d %v, want 2", bot, ok)
	}
}

func TestTestProfileDiagnostics(t *testing.T) {
	res := TestProfile(Profiles["claude"], claudeIdle)
	if !res.InputFound || res.Draft == nil || *res.Draft != "" || res.Busy || res.Dialog != nil || res.Trust != nil {
		t.Fatalf("unexpected claudeIdle result: %+v", res)
	}
	busyLines := append([]string{"✽ Gesticulating… (6s · ↓ 243 tokens)"}, claudeIdle[1:]...)
	resBusy := TestProfile(Profiles["claude"], busyLines)
	if !resBusy.Busy || !resBusy.BusyAbove || len(resBusy.MatchedBusy) == 0 {
		t.Fatalf("expected claude busy above box: %+v", resBusy)
	}
}

func TestProfileDeliveryDefaultsAndOverrides(t *testing.T) {
	t.Cleanup(ResetProfiles)

	agy := Profiles["agy"]
	if agy == nil || agy.MsgQueue || !agy.DeliverWhenBusy || agy.BatchWindow != nil {
		t.Fatalf("agy delivery defaults: MsgQueue=%v DeliverWhenBusy=%v BatchWindow=%v (want false, true, nil)",
			agy.MsgQueue, agy.DeliverWhenBusy, agy.BatchWindow)
	}
	for _, name := range []string{"claude", "generic"} {
		p := Profiles[name]
		if p == nil || !p.MsgQueue || p.DeliverWhenBusy || p.BatchWindow != nil {
			t.Fatalf("%s delivery defaults: MsgQueue=%v DeliverWhenBusy=%v BatchWindow=%v (want true, false, nil)",
				name, p.MsgQueue, p.DeliverWhenBusy, p.BatchWindow)
		}
	}

	dir := t.TempDir()
	// Override built-in agy and claude via TOML overlays.
	if err := os.WriteFile(filepath.Join(dir, "agy.toml"), []byte("msg_queue = true\ndeliver_when_busy = false\nbatch_window = \"0s\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "claude.toml"), []byte("msg_queue = false\ndeliver_when_busy = true\nbatch_window = \"4s\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := ReloadProfiles(dir); err != nil {
		t.Fatal(err)
	}
	agy = Profiles["agy"]
	if !agy.MsgQueue || agy.DeliverWhenBusy || agy.BatchWindow == nil || *agy.BatchWindow != 0 {
		t.Fatalf("agy overlay failed: MsgQueue=%v DeliverWhenBusy=%v BatchWindow=%v", agy.MsgQueue, agy.DeliverWhenBusy, agy.BatchWindow)
	}
	cl := Profiles["claude"]
	if cl.MsgQueue || !cl.DeliverWhenBusy || cl.BatchWindow == nil || *cl.BatchWindow != 4.0 {
		t.Fatalf("claude overlay failed: MsgQueue=%v DeliverWhenBusy=%v BatchWindow=%v", cl.MsgQueue, cl.DeliverWhenBusy, cl.BatchWindow)
	}

	// Invalid batch_window must fail to load.
	if err := os.WriteFile(filepath.Join(dir, "claude.toml"), []byte("batch_window = \"999s\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := ReloadProfiles(dir); err == nil || !strings.Contains(err.Error(), "batch-window") {
		t.Fatalf("expected invalid batch_window error, got %v", err)
	}
}
