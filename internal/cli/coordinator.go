package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"

	"github.com/samhvw8/termctl/hooks"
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
		p, err := parseArgs(args, []string{"--json", "--lead", "--no-lead"}, []string{"--pane", "--name", "--parent", "--note", "--context", "--project"}, 0)
		if err != nil {
			return err
		}
		if p.bools["--lead"] && p.bools["--no-lead"] {
			return term.UsageErr("cannot pass both --lead and --no-lead")
		}
		if err := applyOptions(p, o); err != nil {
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
		var c *harness.Coordinator
		if targetPane := strings.TrimSpace(p.vals["--pane"]); targetPane != "" {
			cp := a.controlPlane(o)
			c, _, err = cp.SetCoordinatorWithOpts(harness.SetCoordinatorOpts{
				Pane:        targetPane,
				Active:      true,
				Name:        p.vals["--name"],
				Lead:        lead,
				Parent:      parent,
				Note:        p.vals["--note"],
				Context:     p.vals["--context"],
				Project:     p.vals["--project"],
				RequireLive: true,
			})
			if err != nil {
				return err
			}
		} else {
			b, err := a.OpenBackend(o, "")
			if err != nil {
				return err
			}
			tasks, err := a.openTasks(o, b)
			if err != nil {
				return err
			}
			c, err = tasks.CoordinatorOn(harness.CoordinatorOpts{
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
		p, err := parseArgs(args, []string{"--json"}, []string{"--pane"}, 0)
		if err != nil {
			return err
		}
		if err := applyOptions(p, o); err != nil {
			return err
		}
		var wasActive bool
		if targetPane := strings.TrimSpace(p.vals["--pane"]); targetPane != "" {
			cp := a.controlPlane(o)
			_, wasActive, err = cp.SetCoordinatorWithOpts(harness.SetCoordinatorOpts{
				Pane:   targetPane,
				Active: false,
			})
			if err != nil {
				return err
			}
		} else {
			b, err := a.OpenBackend(o, "")
			if err != nil {
				return err
			}
			tasks, err := a.openTasks(o, b)
			if err != nil {
				return err
			}
			wasActive, err = tasks.CoordinatorOff()
			if err != nil {
				return err
			}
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
					t.SenderRef = b.ServerRef()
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
			if !all {
				paneID := ""
				var callerRef map[string]string
				if t.Sender != nil {
					paneID = t.Sender.ID
					callerRef = t.SenderRef
				} else {
					paneID = term.EnvPaneID(os.Getenv)
					callerRef = term.EnvServerRef(os.Getenv)
				}
				if paneID != "" {
					if d, rerr := reg.Read(); rerr == nil {
						if ld := d.Leads[paneID]; ld != nil && harness.SameServer(ld.Ref, callerRef) {
							if harness.AutoRoleEnabled(ld.Project, os.Getenv) {
								if ld.Name != "" {
									fmt.Fprintf(a.Out, "meta-coordinator: off (auto-lead: on, name=%s)\n", ld.Name)
								} else {
									fmt.Fprintln(a.Out, "meta-coordinator: off (auto-lead: on)")
								}
								return nil
							}
							fmt.Fprintln(a.Out, "meta-coordinator: off (auto-lead: opted-out)")
							return nil
						}
					}
				}
			}
			fmt.Fprintln(a.Out, "meta-coordinator: off")
			return nil
		}
		callerRef := t.SenderRef
		if len(callerRef) == 0 && !all {
			callerRef = term.EnvServerRef(os.Getenv)
		}
		for _, c := range list {
			if !all && len(callerRef) > 0 && !harness.SameServer(c.Ref, callerRef) {
				fmt.Fprintln(a.Out, "meta-coordinator: off")
				return nil
			}
			parts := []string{c.Pane}
			if c.Lead {
				parts = append(parts, "lead")
			}
			if c.Auto {
				parts = append(parts, "auto")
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
			if c.Auto && !harness.AutoRoleEnabled(c.Project, os.Getenv) {
				prefix = "meta-coordinator: opted-out"
			}
			fmt.Fprintf(a.Out, "%s (%s)\n", prefix, strings.Join(parts, " "))
		}
		return nil

	default:
		return term.UsageErr("usage: coordinator (on | off | status) [options]")
	}
}

func (a *App) hookCmd(rest []string) error {
	if len(rest) > 0 && rest[0] == "config" {
		return a.hookConfigCmd(rest[1:])
	}
	p, err := parseArgs(rest, nil, []string{"--format"}, 1)
	if err != nil {
		return err
	}
	if len(p.pos) != 1 {
		return term.UsageErr("usage: hook (session-start | prompt | post-compact | config) [options]")
	}
	var raw []byte
	if fi, err := os.Stdin.Stat(); err == nil && (fi.Mode()&os.ModeCharDevice) == 0 {
		raw, _ = io.ReadAll(os.Stdin)
	}
	a.lastHookFormat = harness.DetectHookHarness(p.vals["--format"], raw, os.Getenv)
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

func quoteHookBinary(bin string) string {
	if strings.ContainsAny(bin, " \t\n'\"\\$`()[]{}*?;&|<>!") {
		return strconv.Quote(bin)
	}
	return bin
}

func renderHookConfigJSON(binOverride string) ([]byte, error) {
	raw := hooks.TermctlHooksJSON
	if strings.TrimSpace(binOverride) == "" {
		return raw, nil
	}
	bin := quoteHookBinary(harness.ExpandHome(strings.TrimSpace(binOverride)))
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, term.BackendErr("parse embedded hooks.json: %v", err)
	}
	if events, ok := doc["hooks"].(map[string]any); ok {
		for _, ev := range events {
			groups, ok := ev.([]any)
			if !ok {
				continue
			}
			for _, g := range groups {
				gmap, ok := g.(map[string]any)
				if !ok {
					continue
				}
				list, ok := gmap["hooks"].([]any)
				if !ok {
					continue
				}
				for _, item := range list {
					hmap, ok := item.(map[string]any)
					if !ok {
						continue
					}
					if cmd, ok := hmap["command"].(string); ok && strings.HasPrefix(cmd, "harness-ops ") {
						hmap["command"] = bin + strings.TrimPrefix(cmd, "harness-ops")
					}
				}
			}
		}
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(doc); err != nil {
		return nil, term.BackendErr("encode hooks.json: %v", err)
	}
	return buf.Bytes(), nil
}

func (a *App) hookConfigCmd(rest []string) error {
	p, err := parseArgs(rest, []string{"--force"}, []string{"--bin", "--write"}, -1)
	if err != nil {
		return err
	}
	if len(p.pos) != 0 {
		return term.UsageErr("usage: hook config [--bin PATH] [--write PATH] [--force]")
	}
	data, err := renderHookConfigJSON(p.vals["--bin"])
	if err != nil {
		return err
	}
	writePath := strings.TrimSpace(p.vals["--write"])
	if writePath == "" {
		_, err = a.Out.Write(data)
		return err
	}
	dst := harness.ExpandHome(writePath)
	if existing, err := os.ReadFile(dst); err == nil {
		wantCanon, werr := canonicalJSONBytes(data)
		gotCanon, gerr := canonicalJSONBytes(existing)
		if werr == nil && gerr == nil && bytes.Equal(wantCanon, gotCanon) {
			fmt.Fprintf(a.Out, "hook config: already up to date (%s)\n", dst)
			return nil
		}
		if !p.bools["--force"] {
			return term.Errf(term.CodeGuard, "hook config %s already exists and differs; pass --force to overwrite", dst)
		}
	} else if !os.IsNotExist(err) {
		return term.BackendErr("read hook config %s: %v", dst, err)
	}
	if err := writeAtomicFile(dst, data, 0o644); err != nil {
		return term.BackendErr("write hook config %s: %v", dst, err)
	}
	fmt.Fprintf(a.Out, "wrote hook config to %s\n", dst)
	return nil
}
