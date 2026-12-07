package cli

import (
	"encoding/json"
	"fmt"

	"github.com/samhvw8/termctl/internal/harness"
	"github.com/samhvw8/termctl/internal/term"
)

// fillTermStatus fills Pane.Status from OSC 7501 on backends that keep it (best-effort, no screen reads).
func fillTermStatus(b term.Backend, panes []*term.Pane) {
	if len(panes) == 0 {
		return
	}
	r, ok := b.(term.StatusReader)
	if !ok {
		return
	}
	got, _ := r.ProgramStatuses(panes)
	for _, p := range panes {
		p.Status = got[p.ID].String()
	}
}

type statusRow struct {
	ID        string `json:"id"`
	Address   string `json:"address"`
	Backend   string `json:"backend"`
	Label     string `json:"label,omitempty"`
	State     string `json:"state"`
	Kind      string `json:"kind,omitempty"`
	Msg       string `json:"msg,omitempty"`
	Supported bool   `json:"supported"`
}

type harnessStatusRow struct {
	ID      string `json:"id"`
	PaneID  string `json:"pane_id"`
	Backend string `json:"backend"`
	Harness string `json:"harness"`
	Label   string `json:"label,omitempty"`
	State   string `json:"state"`
	Kind    string `json:"kind,omitempty"`
	Msg     string `json:"msg,omitempty"`
	Source  string `json:"source"` // "terminal", "screen", or "none"
}

type backendPanes struct {
	backend term.Backend
	panes   []*term.Pane
}

func (a *App) parseStatusArgs(cmd string, rest []string, o *Options) (target string, all, asJSON bool, err error) {
	p, err := parseArgs(rest, []string{"--json", "--all"}, nil, -1)
	if err != nil {
		return "", false, false, err
	}
	if err := applyOptions(p, o); err != nil {
		return "", false, false, err
	}
	all, asJSON = p.bools["--all"], p.bools["--json"]
	if len(p.pos) > 1 || (len(p.pos) == 1 && all) {
		return "", false, false, term.UsageErr("usage: %s [TARGET] [--all] [--json]", cmd)
	}
	if len(p.pos) == 1 {
		target = p.pos[0]
	}
	return target, all, asJSON, nil
}

func (a *App) statusGroups(o *Options, target string, all bool) ([]backendPanes, error) {
	if target != "" {
		b, err := a.OpenBackend(o, target)
		if err != nil {
			return nil, err
		}
		pane, err := a.pick(b, target, false)
		if err != nil {
			return nil, err
		}
		return []backendPanes{{backend: b, panes: []*term.Pane{pane}}}, nil
	}
	if !all {
		b, err := a.OpenBackend(o, "")
		if err != nil {
			return nil, err
		}
		found, err := b.ListPanes()
		if err != nil {
			return nil, err
		}
		return []backendPanes{{backend: b, panes: found}}, nil
	}
	var groups []backendPanes
	for _, name := range term.BackendNames {
		if name == "ghostty" {
			continue
		}
		b, err := a.OpenBackend(&Options{Backend: name, Socket: o.Socket}, "")
		if err != nil {
			return nil, err
		}
		if !b.Available() {
			continue
		}
		found, err := b.ListPanes()
		if err != nil {
			return nil, err
		}
		groups = append(groups, backendPanes{backend: b, panes: found})
	}
	return groups, nil
}

func readStatuses(b term.Backend, panes []*term.Pane) (map[string]term.ProgramStatus, bool, error) {
	r, supported := b.(term.StatusReader)
	if !supported {
		return nil, false, nil
	}
	if len(panes) == 0 {
		return map[string]term.ProgramStatus{}, true, nil
	}
	got, err := r.ProgramStatuses(panes)
	if err != nil {
		return nil, true, err
	}
	return got, true, nil
}

func (a *App) writeJSON(v any) {
	data, _ := json.MarshalIndent(v, "", " ")
	fmt.Fprintln(a.Out, string(data))
}

func (a *App) termctlStatus(rest []string, o *Options) error {
	target, all, asJSON, err := a.parseStatusArgs("status", rest, o)
	if err != nil {
		return err
	}
	groups, err := a.statusGroups(o, target, all)
	if err != nil {
		return err
	}
	rows := []statusRow{}
	var allPanes []*term.Pane
	for _, g := range groups {
		got, supported, err := readStatuses(g.backend, g.panes)
		if err != nil {
			return err
		}
		for _, p := range g.panes {
			st := got[p.ID]
			rows = append(rows, statusRow{
				ID:        p.ID,
				Address:   p.Address(),
				Backend:   g.backend.Name(),
				Label:     p.Label,
				State:     st.State,
				Kind:      st.Kind,
				Msg:       st.Msg,
				Supported: supported,
			})
			allPanes = append(allPanes, p)
		}
	}
	if asJSON {
		if target != "" {
			a.writeJSON(rows[0])
			return nil
		}
		a.writeJSON(rows)
		return nil
	}
	w := idWidth(allPanes)
	fmt.Fprintf(a.Out, "%-*s %-14s %-14s %-12s MESSAGE\n", w, "ID", "LABEL", "STATE", "KIND")
	for i, r := range rows {
		state := r.State
		if !r.Supported {
			state = "(unsupported)"
		} else if state == "" {
			state = "-"
		}
		fmt.Fprintf(a.Out, "%-*s %-14s %-14s %-12s %s\n", w, allPanes[i].Short(), term.Cut(r.Label, 14), term.Cut(state, 14), term.Cut(r.Kind, 12), term.Cut(r.Msg, 60))
	}
	return nil
}

func (a *App) harnessStatus(rest []string, o *Options) error {
	target, all, asJSON, err := a.parseStatusArgs("status", rest, o)
	if err != nil {
		return err
	}
	groups, err := a.statusGroups(o, target, all)
	if err != nil {
		return err
	}
	rows := []harnessStatusRow{}
	var allPanes []*term.Pane
	for _, g := range groups {
		got, _, err := readStatuses(g.backend, g.panes)
		if err != nil {
			return err
		}
		ops := a.newOps(g.backend, nil)
		for _, p := range g.panes {
			st := got[p.ID]
			r := harnessStatusRow{
				ID:      p.Address(),
				PaneID:  p.ID,
				Backend: g.backend.Name(),
				Harness: harness.HarnessName(p),
				Label:   p.Label,
			}
			if st.State != "" {
				r.State, r.Kind, r.Msg, r.Source = st.State, st.Kind, st.Msg, "terminal"
			} else if s := ops.Status(p, ""); s != "" && s != "?" {
				r.State, r.Source = s, "screen"
			} else {
				r.Source = "none"
			}
			rows = append(rows, r)
			allPanes = append(allPanes, p)
		}
	}
	if asJSON {
		if target != "" {
			a.writeJSON(rows[0])
			return nil
		}
		a.writeJSON(rows)
		return nil
	}
	w := idWidth(allPanes)
	fmt.Fprintf(a.Out, "%-*s %-9s %-14s %-10s %-12s %-8s MESSAGE\n", w, "ID", "HARNESS", "LABEL", "STATE", "KIND", "SOURCE")
	for i, r := range rows {
		state := r.State
		if state == "" {
			state = "?"
		}
		fmt.Fprintf(a.Out, "%-*s %-9s %-14s %-10s %-12s %-8s %s\n", w, allPanes[i].Short(), term.Cut(r.Harness, 9), term.Cut(r.Label, 14),
			term.Cut(state, 10), term.Cut(r.Kind, 12), r.Source, term.Cut(r.Msg, 60))
	}
	return nil
}
