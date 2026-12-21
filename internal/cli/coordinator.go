package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/samhvw8/termctl/internal/harness"
	"github.com/samhvw8/termctl/internal/term"
)

func (a *App) coordinatorCmd(rest []string, o *Options) error {
	if len(rest) == 0 {
		return term.UsageErr("usage: coordinator (on | off | status) [options]")
	}
	sub, args := rest[0], rest[1:]
	switch sub {
	case "on":
		p, err := parseArgs(args, []string{"--json", "--lead", "--no-lead"}, []string{"--name", "--parent", "--note", "--context", "--project"}, 0)
		if err != nil {
			return err
		}
		if p.bools["--lead"] && p.bools["--no-lead"] {
			return term.UsageErr("cannot pass both --lead and --no-lead")
		}
		if err := applyOptions(p, o); err != nil {
			return err
		}
		b, err := a.OpenBackend(o, "")
		if err != nil {
			return err
		}
		tasks, err := a.openTasks(o, b)
		if err != nil {
			return err
		}
		var lead *bool
		if p.bools["--lead"] {
			v := true
			lead = &v
		} else if p.bools["--no-lead"] {
			v := false
			lead = &v
		}
		var parent *string
		if val, ok := p.vals["--parent"]; ok {
			v := val
			parent = &v
		}
		c, err := tasks.CoordinatorOn(harness.CoordinatorOpts{
			Name:    p.vals["--name"],
			Lead:    lead,
			Parent:  parent,
			Note:    p.vals["--note"],
			Context: p.vals["--context"],
			Project: p.vals["--project"],
		})
		if err != nil {
			return err
		}
		if p.bools["--json"] {
			return json.NewEncoder(a.Out).Encode(c)
		}
		label := "meta-coordinator on"
		if c.Lead {
			label = "lead meta-coordinator on"
		}
		var details []string
		if c.Name != "" {
			details = append(details, "name="+c.Name)
		}
		if c.Parent != "" {
			details = append(details, "parent="+c.Parent)
		}
		if c.Note != "" {
			details = append(details, "note="+c.Note)
		}
		if len(details) > 0 {
			fmt.Fprintf(a.Out, "%s: %s (%s)\n", label, c.Pane, strings.Join(details, " "))
		} else {
			fmt.Fprintf(a.Out, "%s: %s\n", label, c.Pane)
		}
		return nil

	case "off":
		p, err := parseArgs(args, []string{"--json"}, nil, 0)
		if err != nil {
			return err
		}
		if err := applyOptions(p, o); err != nil {
			return err
		}
		b, err := a.OpenBackend(o, "")
		if err != nil {
			return err
		}
		tasks, err := a.openTasks(o, b)
		if err != nil {
			return err
		}
		wasActive, err := tasks.CoordinatorOff()
		if err != nil {
			return err
		}
		if p.bools["--json"] {
			return json.NewEncoder(a.Out).Encode(map[string]any{"active": false, "was_active": wasActive})
		}
		if wasActive {
			fmt.Fprintf(a.Out, "meta-coordinator off\n")
		} else {
			fmt.Fprintf(a.Out, "meta-coordinator was not active\n")
		}
		return nil

	case "status":
		p, err := parseArgs(args, []string{"--all", "--json"}, nil, 0)
		if err != nil {
			return err
		}
		if err := applyOptions(p, o); err != nil {
			return err
		}
		reg := harness.NewRegistry("")
		var t harness.Tasks
		t.Reg = reg
		all := p.bools["--all"]
		if !all {
			if b, err := a.OpenBackend(o, ""); err == nil {
				if sender, serr := a.OpenSender(o, b); serr == nil && sender != nil {
					t.Backend = b
					t.Sender = sender
				}
			}
		}
		list, err := t.CoordinatorStatus(all)
		if err != nil {
			return err
		}
		if p.bools["--json"] {
			if list == nil {
				list = []*harness.Coordinator{}
			}
			return json.NewEncoder(a.Out).Encode(list)
		}
		if len(list) == 0 {
			fmt.Fprintln(a.Out, "meta-coordinator: off")
			return nil
		}
		for _, c := range list {
			parts := []string{c.Pane}
			if c.Lead {
				parts = append(parts, "lead")
			}
			if c.Name != "" {
				parts = append(parts, "name="+c.Name)
			}
			if c.Parent != "" {
				parts = append(parts, "parent="+c.Parent)
			}
			if c.Project != "" {
				parts = append(parts, "project="+c.Project)
			}
			if c.Note != "" {
				parts = append(parts, "note="+c.Note)
			}
			if c.Context != "" {
				parts = append(parts, "context="+c.Context)
			}
			prefix := "meta-coordinator: on"
			if c.Lead {
				prefix = "meta-coordinator: ★ lead"
			}
			fmt.Fprintf(a.Out, "%s (%s)\n", prefix, strings.Join(parts, " "))
		}
		return nil

	default:
		return term.UsageErr("usage: coordinator (on | off | status) [options]")
	}
}

func (a *App) hookCmd(rest []string) error {
	p, err := parseArgs(rest, nil, []string{"--format"}, 1)
	if err != nil {
		return err
	}
	if len(p.pos) != 1 {
		return term.UsageErr("usage: hook (session-start | prompt | post-compact) [--format claude|agy]")
	}
	var raw []byte
	if fi, err := os.Stdin.Stat(); err == nil && (fi.Mode()&os.ModeCharDevice) == 0 {
		raw, _ = io.ReadAll(os.Stdin)
	}
	format := strings.ToLower(strings.TrimSpace(p.vals["--format"]))
	if format == "" {
		format = "claude"
	}
	a.lastHookFormat = format
	out, err := harness.RunHook(p.pos[0], raw, harness.HookOpts{
		Format: p.vals["--format"],
	})
	if err != nil {
		return err
	}
	if out != "" {
		a.lastHookDetail = "reminded"
		_, err = io.WriteString(a.Out, out)
		return err
	}
	a.lastHookDetail = "silent"
	return nil
}
