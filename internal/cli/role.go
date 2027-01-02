package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/samhvw8/termctl/internal/harness"
	"github.com/samhvw8/termctl/internal/term"
)

const roleUsage = `usage: harness-ops role <subcommand> [options]

  lead | sub-coord | coord | area-lead | off
      [--pane TARGET] [--parent PANE] [--name SLUG] [--project DIR] [--sub-depth K] [--notify] [--force] [--json]
  status [--pane TARGET] [--json]
  attach <TARGET> [--to same-folder|lead|same-folder-or-lead|PANE] [--owner PANE] [--name SLUG] [--sub-depth K] [--notify] [--force] [--json]
  adopt-batch --owner PANE --panes P1,P2,... [--force] [--json]
  auto-role <on|off|inherit|toggle|status> [--space DIR] [--json]`

func (a *App) roleCmd(rest []string, o *Options) error {
	if len(rest) == 0 {
		return term.UsageErr("%s", roleUsage)
	}
	sub, args := rest[0], rest[1:]
	switch sub {
	case "-h", "--help", "help":
		fmt.Fprintln(a.Out, roleUsage)
		return nil

	case "status":
		p, err := parseArgs(args, []string{"--json"}, []string{"--pane"}, 0)
		if err != nil {
			return err
		}
		if err := applyOptions(p, o); err != nil {
			return err
		}
		paneID := strings.TrimSpace(p.vals["--pane"])
		if paneID == "" {
			paneID = term.EnvPaneID(os.Getenv)
		}
		if paneID == "" {
			return term.UsageErr("cannot tell which pane this runs in; pass --pane TARGET")
		}
		cp := a.controlPlane(o)
		ctx, err := cp.ResolvePaneContext(paneID)
		if err != nil {
			return err
		}
		if p.bools["--json"] {
			return json.NewEncoder(a.Out).Encode(ctx)
		}
		fmt.Fprintf(a.Out, "pane: %s\nrole: %s\n", ctx.Pane, ctx.Role)
		if ctx.Name != "" {
			fmt.Fprintf(a.Out, "name: %s\n", ctx.Name)
		}
		if ctx.ParentLabel != "" {
			fmt.Fprintf(a.Out, "parent: %s\n", ctx.ParentLabel)
		} else if ctx.Parent != "" {
			fmt.Fprintf(a.Out, "parent: %s\n", ctx.Parent)
		}
		if ctx.Folder != "" {
			fmt.Fprintf(a.Out, "folder: %s\n", ctx.Folder)
		}
		if ctx.LeadPane != "" {
			fmt.Fprintf(a.Out, "lead: %s (%s)\n", ctx.LeadName, ctx.LeadPane)
		}
		fmt.Fprintf(a.Out, "auto-role: %s (%s)\n", ctx.AutoRole.Value, ctx.AutoRole.Source)
		if len(ctx.FolderCoordinators) > 0 {
			var parts []string
			for _, fc := range ctx.FolderCoordinators {
				parts = append(parts, fmt.Sprintf("%s (%s)", fc.Name, fc.Pane))
			}
			fmt.Fprintf(a.Out, "same-folder coordinators: %s\n", strings.Join(parts, ", "))
		}
		return nil

	case "lead", "sub-coord", "sub", "subcoord", "coord", "standalone", "area-lead", "lead-scope", "off", "none", "detach":
		p, err := parseArgs(args, []string{"--notify", "--force", "--json"}, []string{"--pane", "--parent", "--name", "--project", "--sub-depth"}, 0)
		if err != nil {
			return err
		}
		if err := applyOptions(p, o); err != nil {
			return err
		}
		paneID := strings.TrimSpace(p.vals["--pane"])
		if paneID == "" {
			paneID = term.EnvPaneID(os.Getenv)
		}
		if paneID == "" {
			return term.UsageErr("cannot tell which pane this runs in; pass --pane TARGET")
		}
		subDepth, err := p.int("--sub-depth", 0)
		if err != nil {
			return err
		}
		cp := a.controlPlane(o)
		res, err := cp.AssignRole(harness.AssignRoleOpts{
			Pane:        paneID,
			Role:        sub,
			Parent:      p.vals["--parent"],
			Name:        p.vals["--name"],
			Project:     p.vals["--project"],
			SubDepth:    subDepth,
			Notify:      p.bools["--notify"],
			Force:       p.bools["--force"],
			RequireLive: true,
		})
		if err != nil {
			return a.writeRoleError(err, p.bools["--json"])
		}
		if p.bools["--json"] {
			return json.NewEncoder(a.Out).Encode(res)
		}
		switch res.Role {
		case "lead":
			fmt.Fprintf(a.Out, "lead meta-coordinator on: %s\n", res.Pane)
		case "sub-coord":
			fmt.Fprintf(a.Out, "sub-coordinator on: %s (parent=%s)\n", res.Pane, res.Coordinator.Parent)
		case "coord":
			fmt.Fprintf(a.Out, "coordinator on: %s\n", res.Pane)
		case "area-lead":
			scopeName := ""
			if res.Scope != nil {
				scopeName = res.Scope.Name
			}
			fmt.Fprintf(a.Out, "area-lead attached: %s -> %s (scope=%s)\n", res.Pane, res.Owner, scopeName)
		case "off":
			if res.Detached != "" {
				fmt.Fprintf(a.Out, "role off: %s (detached scope %s)\n", res.Pane, res.Detached)
			} else if res.WasActive {
				fmt.Fprintf(a.Out, "role off: %s\n", res.Pane)
			} else {
				fmt.Fprintf(a.Out, "no active role on %s\n", res.Pane)
			}
		}
		return nil

	case "attach":
		p, err := parseArgs(args, []string{"--notify", "--force", "--json"}, []string{"--to", "--owner", "--name", "--sub-depth"}, -1)
		if err != nil {
			return err
		}
		if len(p.pos) != 1 {
			return term.UsageErr("usage: role attach <TARGET> [--to same-folder|lead|same-folder-or-lead|PANE] [--owner PANE] [--name SLUG] [--sub-depth K] [--notify] [--force] [--json]")
		}
		if err := applyOptions(p, o); err != nil {
			return err
		}
		_, hasSubDepth := p.vals["--sub-depth"]
		subDepth, err := p.int("--sub-depth", 0)
		if err != nil {
			return err
		}
		cp := a.controlPlane(o)
		res, err := cp.AttachPane(harness.AttachPaneOpts{
			Pane:        p.pos[0],
			To:          p.vals["--to"],
			Owner:       p.vals["--owner"],
			Name:        p.vals["--name"],
			SubDepth:    subDepth,
			HasSubDepth: hasSubDepth,
			Notify:      p.bools["--notify"],
			Force:       p.bools["--force"],
			RequireLive: true,
		})
		if err != nil {
			return a.writeRoleError(err, p.bools["--json"])
		}
		if p.bools["--json"] {
			return json.NewEncoder(a.Out).Encode(res)
		}
		ownerLabel := res.Owner
		if res.OwnerName != "" {
			ownerLabel = fmt.Sprintf("%s (%s)", res.OwnerName, res.Owner)
		}
		fmt.Fprintf(a.Out, "attached %s -> %s (scope %s)\n", res.Pane, ownerLabel, res.Scope.Name)
		return nil

	case "adopt-batch":
		p, err := parseArgs(args, []string{"--force", "--json"}, []string{"--owner", "--panes"}, 0)
		if err != nil {
			return err
		}
		if err := applyOptions(p, o); err != nil {
			return err
		}
		owner := strings.TrimSpace(p.vals["--owner"])
		if owner == "" {
			owner = term.EnvPaneID(os.Getenv)
		}
		rawPanes := strings.TrimSpace(p.vals["--panes"])
		if owner == "" || rawPanes == "" {
			return term.UsageErr("usage: role adopt-batch --owner PANE --panes P1,P2,... [--force] [--json]")
		}
		var targets []string
		for _, part := range strings.Split(rawPanes, ",") {
			if s := strings.TrimSpace(part); s != "" {
				targets = append(targets, s)
			}
		}
		cp := a.controlPlane(o)
		res, err := cp.AdoptPanes(owner, targets, p.bools["--force"])
		if err != nil {
			return err
		}
		if p.bools["--json"] {
			return json.NewEncoder(a.Out).Encode(res)
		}
		fmt.Fprintf(a.Out, "owner %s: adopted %d, skipped %d\n", res.Owner, len(res.Adopted), len(res.Skipped))
		return nil

	case "auto-role":
		p, err := parseArgs(args, []string{"--json"}, []string{"--space"}, -1)
		if err != nil {
			return err
		}
		if len(p.pos) != 1 {
			return term.UsageErr("usage: role auto-role <on|off|inherit|toggle|status> [--space DIR] [--json]")
		}
		if err := applyOptions(p, o); err != nil {
			return err
		}
		space := strings.TrimSpace(p.vals["--space"])
		if space == "" {
			wd, _ := os.Getwd()
			space = wd
		}
		val := strings.ToLower(strings.TrimSpace(p.pos[0]))
		if val == "status" {
			res := harness.ResolveAutoRole(space, os.Getenv)
			if p.bools["--json"] {
				return json.NewEncoder(a.Out).Encode(res)
			}
			fmt.Fprintf(a.Out, "auto-role = %s (%s)\n", res.Value, res.Source)
			return nil
		}
		cp := a.controlPlane(o)
		res, err := cp.SetAutoRole(space, val, val == "toggle")
		if err != nil {
			return err
		}
		if res.Overridden {
			fmt.Fprintf(a.Err, "note: wrote %s, but %s wins and keeps auto-role=%s\n", res.WrittenValue, res.Source, res.Value)
		}
		if p.bools["--json"] {
			return json.NewEncoder(a.Out).Encode(res)
		}
		fmt.Fprintf(a.Out, "auto-role = %s (%s)\n", res.Value, res.Source)
		return nil

	default:
		return term.UsageErr("unknown role subcommand %q\n%s", sub, roleUsage)
	}
}

func (a *App) writeRoleError(err error, asJSON bool) error {
	var amb *harness.AmbiguousTargetError
	if asJSON && errors.As(err, &amb) {
		payload := map[string]any{
			"error":      amb.Error(),
			"code":       "ambiguous",
			"selector":   amb.Selector,
			"folder":     amb.Folder,
			"candidates": amb.Candidates,
		}
		_ = json.NewEncoder(a.Out).Encode(payload)
		return term.Errf(term.CodeGuard, "%s", amb.Error())
	}
	return err
}
