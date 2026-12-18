package cli

import (
	"fmt"
	"time"

	"github.com/samhvw8/termctl/internal/harness"
	"github.com/samhvw8/termctl/internal/tui"
)

const uiUsage = `usage: harness-ops ui [--tab inbox|board|fleet] [--project DIR] [--interval 1.5s] [--allow-live-backends]`

type cliTUIProvider struct {
	cp *harness.ControlPlane
}

func (p cliTUIProvider) Snapshot(project string) (tui.Snapshot, error) {
	s, err := p.cp.Snapshot(project, false, false)
	if err != nil {
		return tui.Snapshot{}, err
	}
	fleet := make([]tui.FleetPane, 0, len(s.Fleet))
	for _, fp := range s.Fleet {
		fleet = append(fleet, tui.FleetPane{
			Address: fp.Address,
			ID:      fp.ID,
			Backend: fp.Backend,
			Harness: fp.Harness,
			Title:   fp.Title,
			Label:   fp.Label,
			Folder:  fp.Folder,
			Status:  fp.Status,
			Self:    fp.Self,
			Ref:     fp.Ref,
		})
	}
	return tui.Snapshot{
		Inbox:     s.Inbox,
		Board:     s.Board,
		Fleet:     fleet,
		UpdatedAt: s.UpdatedAt,
		Warnings:  s.Warnings,
	}, nil
}

func (p cliTUIProvider) ReplyAsk(id string, opts harness.ReplyOpts) error {
	_, err := p.cp.ReplyAsk(id, opts, true)
	return err
}

func (p cliTUIProvider) DismissAsk(id string) error {
	_, err := p.cp.DismissAsk(id, "tui")
	return err
}

func (p cliTUIProvider) AnswerDialog(target, expectFP string, choice int, persist bool) error {
	_, _, err := p.cp.AnswerDialog(target, expectFP, choice, persist)
	return err
}

func (p cliTUIProvider) DenyDialog(target, expectFP string) error {
	_, _, err := p.cp.DenyDialog(target, expectFP)
	return err
}

func (p cliTUIProvider) ReleaseBoard(id, status string) error {
	_, err := p.cp.ReleaseBoard(id, status, "")
	return err
}

func (p cliTUIProvider) ReadPane(paneID, backend string, ref map[string]string, lines int) ([]string, error) {
	return p.cp.ReadPane(paneID, backend, ref, lines)
}

func (p cliTUIProvider) SendPane(paneID, backend string, ref map[string]string, text string) error {
	return p.cp.SendPane(paneID, backend, ref, text)
}

func (p cliTUIProvider) InterruptPane(paneID, backend string, ref map[string]string) error {
	return p.cp.InterruptPane(paneID, backend, ref)
}

func (a *App) uiCmd(rest []string, o *Options) error {
	for _, arg := range rest {
		if arg == "-h" || arg == "--help" || arg == "help" {
			fmt.Fprintln(a.Out, uiUsage)
			return nil
		}
	}
	p, err := parseArgs(rest, []string{"--allow-live-backends"}, []string{"--tab", "--project", "--interval"}, -1)
	if err != nil {
		return err
	}
	if err := applyOptions(p, o); err != nil {
		return err
	}
	tab, err := tui.ParseTab(p.vals["--tab"])
	if err != nil {
		return err
	}
	interval := 1500 * time.Millisecond
	if raw := p.vals["--interval"]; raw != "" {
		interval, err = parseTTL(raw, interval)
		if err != nil {
			return err
		}
	}
	project := ""
	if p.vals["--project"] != "" {
		project = cwdOr(p.vals["--project"])
	}
	cp := a.controlPlaneWithLive(o, p.bools["--allow-live-backends"])
	if err := cp.ValidateIsolation(); err != nil {
		return err
	}
	return tui.Run(cliTUIProvider{cp: cp}, tab, project, interval)
}
