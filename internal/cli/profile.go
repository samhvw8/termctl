package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"github.com/samhvw8/termctl/internal/harness"
	"github.com/samhvw8/termctl/internal/term"
)

type profileLSRow struct {
	Name           string   `json:"name"`
	Source         string   `json:"source"`
	Processes      []string `json:"processes,omitempty"`
	Command        string   `json:"command,omitempty"`
	Calibrated     bool     `json:"calibrated"`
	PromptRequired bool     `json:"prompt_required"`
	HasTrust       bool     `json:"has_trust"`
	HasDialog      bool     `json:"has_dialog"`
	InputKind      string   `json:"input_kind"`
}

func (a *App) loadProfiles() error {
	return harness.ReloadProfiles(harness.DefaultHarnessDir())
}

func (a *App) profileCmd(rest []string, o *Options) error {
	if len(rest) == 0 {
		return term.UsageErr("usage: profile (ls | show | test) ...")
	}
	sub, args := rest[0], rest[1:]
	switch sub {
	case "ls":
		p, err := parseArgs(args, []string{"--json"}, nil, -1)
		if err != nil {
			return err
		}
		if len(p.pos) != 0 {
			return term.UsageErr("usage: profile ls [--json]")
		}
		names := harness.KnownProfileNames()
		rows := make([]profileLSRow, 0, len(names))
		for _, name := range names {
			prof := harness.Profiles[name]
			inputKind := "generic"
			if prof.Spec != nil && prof.Spec.Input != nil && prof.Spec.Input.Kind != "" {
				inputKind = prof.Spec.Input.Kind
			}
			rows = append(rows, profileLSRow{
				Name:           prof.Name,
				Source:         prof.Source,
				Processes:      prof.Processes,
				Command:        prof.Command,
				Calibrated:     prof.Calibrated,
				PromptRequired: prof.PromptRequired,
				HasTrust:       prof.ReadTrust != nil,
				HasDialog:      prof.ReadDialog != nil,
				InputKind:      inputKind,
			})
		}
		if p.bools["--json"] {
			data, _ := json.MarshalIndent(rows, "", " ")
			fmt.Fprintln(a.Out, string(data))
			return nil
		}
		fmt.Fprintf(a.Out, "%-14s %-10s %-5s %-6s %-16s %s\n", "NAME", "CALIBRATED", "TRUST", "DIALOG", "PROCESSES", "SOURCE")
		for _, r := range rows {
			fmt.Fprintf(a.Out, "%-14s %-10t %-5t %-6t %-16s %s\n",
				r.Name, r.Calibrated, r.HasTrust, r.HasDialog,
				term.Cut(strings.Join(r.Processes, ","), 16), r.Source)
		}
		return nil

	case "show":
		p, err := parseArgs(args, []string{"--json"}, nil, -1)
		if err != nil {
			return err
		}
		if len(p.pos) != 1 {
			return term.UsageErr("usage: profile show <name> [--json]")
		}
		name := p.pos[0]
		prof, ok := harness.Profiles[name]
		if !ok || prof == nil {
			return term.UsageErr("unknown profile %q (known: %s)", name, strings.Join(harness.KnownProfileNames(), ", "))
		}
		if p.bools["--json"] {
			data, _ := json.MarshalIndent(prof.Spec, "", " ")
			fmt.Fprintln(a.Out, string(data))
			return nil
		}
		a.printProfileShow(prof)
		return nil

	case "test":
		p, err := parseArgs(args, []string{"--json"}, []string{"--pane", "--file"}, -1)
		if err != nil {
			return err
		}
		if err := applyOptions(p, o); err != nil {
			return err
		}
		if len(p.pos) != 1 {
			return term.UsageErr("usage: profile test <name> (--pane TARGET | --file PATH) [--json]")
		}
		paneTarget := p.vals["--pane"]
		filePath := p.vals["--file"]
		if (paneTarget == "" && filePath == "") || (paneTarget != "" && filePath != "") {
			return term.UsageErr("usage: profile test <name> (--pane TARGET | --file PATH) [--json]")
		}
		name := p.pos[0]
		prof, ok := harness.Profiles[name]
		if !ok || prof == nil {
			return term.UsageErr("unknown profile %q (known: %s)", name, strings.Join(harness.KnownProfileNames(), ", "))
		}
		var lines []string
		if filePath != "" {
			data, err := os.ReadFile(harness.ExpandHome(filePath))
			if err != nil {
				return term.BackendErr("reading %s: %v", filePath, err)
			}
			text := strings.ReplaceAll(strings.TrimSuffix(string(data), "\n"), "\r\n", "\n")
			if text != "" {
				lines = strings.Split(text, "\n")
			}
		} else {
			b, err := a.OpenBackend(o, paneTarget)
			if err != nil {
				return err
			}
			pane, err := a.pick(b, paneTarget, false)
			if err != nil {
				return err
			}
			lines, err = b.Capture(pane, 200)
			if err != nil {
				return err
			}
		}
		res := harness.TestProfile(prof, lines)
		if p.bools["--json"] {
			data, _ := json.MarshalIndent(res, "", " ")
			fmt.Fprintln(a.Out, string(data))
			return nil
		}
		a.printProfileTest(res)
		return nil

	default:
		return term.UsageErr("unknown profile command %q (use ls, show, or test)", sub)
	}
}

func (a *App) printProfileShow(prof *harness.Profile) {
	spec := prof.Spec
	fmt.Fprintf(a.Out, "name:             %s\n", prof.Name)
	fmt.Fprintf(a.Out, "source:           %s\n", prof.Source)
	fmt.Fprintf(a.Out, "command:          %q\n", prof.Command)
	fmt.Fprintf(a.Out, "processes:        %s\n", strings.Join(prof.Processes, ", "))
	fmt.Fprintf(a.Out, "calibrated:       %t\n", prof.Calibrated)
	fmt.Fprintf(a.Out, "prompt_required:  %t\n", prof.PromptRequired)
	fmt.Fprintf(a.Out, "stable_seconds:   %g\n", prof.StableSeconds)
	fmt.Fprintf(a.Out, "interrupt_keys:   %s (verified: %t)\n", strings.Join(prof.InterruptKeys, ", "), prof.InterruptVerified)
	if prof.ReadOnlyFlags != "" {
		fmt.Fprintf(a.Out, "read_only_flags:  %s\n", prof.ReadOnlyFlags)
	}
	if prof.SessionEnv != "" || prof.ResumeFlag != "" {
		fmt.Fprintf(a.Out, "session:          env=%s resume=%s\n", prof.SessionEnv, prof.ResumeFlag)
	}
	bw := "inherit"
	if spec != nil && strings.TrimSpace(spec.BatchWindow) != "" {
		bw = strings.TrimSpace(spec.BatchWindow)
	}
	fmt.Fprintf(a.Out, "msg_queue:        %t\n", prof.MsgQueue)
	fmt.Fprintf(a.Out, "deliver_when_busy:%t\n", prof.DeliverWhenBusy)
	fmt.Fprintf(a.Out, "batch_window:     %s\n", bw)
	if spec != nil && spec.Input != nil {
		fmt.Fprintf(a.Out, "input.kind:       %s\n", spec.Input.Kind)
	}
	fmt.Fprintf(a.Out, "trust_parser:     %t\n", prof.ReadTrust != nil)
	fmt.Fprintf(a.Out, "dialog_parser:    %t\n", prof.ReadDialog != nil)
}

func (a *App) printProfileTest(res harness.ProfileTestResult) {
	fmt.Fprintf(a.Out, "harness:          %s (%s)\n", res.Harness, res.Source)
	if res.InputFound && res.Draft != nil {
		fmt.Fprintf(a.Out, "input:            found (draft=%q)\n", *res.Draft)
	} else {
		fmt.Fprintf(a.Out, "input:            not found\n")
	}
	fmt.Fprintf(a.Out, "busy:             %t (footer=%t, above=%t)\n", res.Busy, res.BusyFooter, res.BusyAbove)
	fmt.Fprintf(a.Out, "idle_footer:      %t\n", res.IdleFooter)
	if len(res.MatchedBusy) > 0 {
		fmt.Fprintf(a.Out, "matched_busy:     %s\n", strings.Join(res.MatchedBusy, " | "))
	}
	if len(res.MatchedIdle) > 0 {
		fmt.Fprintf(a.Out, "matched_idle:     %s\n", strings.Join(res.MatchedIdle, " | "))
	}
	if res.Dialog != nil {
		fmt.Fprintf(a.Out, "dialog:           %s (fp=%s, options=%d, selected=%d)\n",
			res.Dialog.Question, res.Dialog.Fingerprint, len(res.Dialog.Options), res.Dialog.Selected)
	} else {
		fmt.Fprintf(a.Out, "dialog:           none\n")
	}
	if res.Trust != nil {
		fmt.Fprintf(a.Out, "trust:            detected (yes_line=%d, no_line=%d, selected=%d, yes_selected=%t)\n",
			res.Trust.Yes, res.Trust.No, res.Trust.Selected, res.Trust.YesSelected)
	} else {
		fmt.Fprintf(a.Out, "trust:            none\n")
	}
}
