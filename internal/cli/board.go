package cli

import (
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/samhvw8/termctl/internal/harness"
	"github.com/samhvw8/termctl/internal/term"
)

const boardUsage = `usage: harness-ops board <post|ls|show|claim|renew|release> [options]

  post --title T --oracle CMD [--spec S | --spec-file F] [--paths P1,P2] [--risk low|medium|high] [--priority N] [--project DIR] [--json]
  ls [--status S] [--project DIR] [--all] [--json]
  show ID [--json]
  claim ID [--paths P1,P2] [--ttl 30m] [--owner O] [--task T] [--json]
  renew ID [--ttl 30m] [--owner O] [--force] [--json]
  release ID [--status open|verify|needs-human|done|failed] [--summary S] [--evidence E] [--ask ID] [--owner O] [--force] [--json]`

func (a *App) boardStore() *harness.BoardStore {
	return harness.NewBoardStore(harness.DefaultRoot(), a.Clock)
}

func (a *App) callerIdentity(o *Options) (paneID, ownerName, project, taskID, scopeName, backendName, harnessName string, ref map[string]string) {
	project = cwdOr("")
	b, err := a.OpenBackend(o, "")
	if err != nil || b == nil {
		return
	}
	sender, err := a.OpenSender(o, b)
	if err != nil || sender == nil {
		return
	}
	paneID = sender.ID
	ownerName = sender.Label
	if ownerName == "" {
		ownerName = sender.Title
	}
	backendName = b.Name()
	ref = b.ServerRef()
	if ref == nil {
		ref = map[string]string{}
	}
	ref["backend"] = backendName
	harnessName = harness.HarnessName(sender)
	if sender.Folder != "" && sender.Folder != "-" {
		project = harness.ProjectOf(sender)
	}
	reg := harness.NewRegistry("")
	if d, rerr := reg.Read(); rerr == nil {
		for _, l := range d.Leases {
			if l.State != "active" || l.Pane != sender.ID {
				continue
			}
			if l.Job != "" {
				taskID = l.Job
			}
			if l.Scope != "" {
				if sc := d.Scopes[l.Scope]; sc != nil {
					scopeName = sc.Name
				}
			}
			break
		}
	}
	return
}

func (a *App) boardCmd(rest []string, o *Options) error {
	if len(rest) == 0 {
		return term.UsageErr("%s", boardUsage)
	}
	cmd, rest := rest[0], rest[1:]
	switch cmd {
	case "-h", "--help", "help":
		fmt.Fprintln(a.Out, boardUsage)
		return nil
	case "post":
		p, err := parseArgs(rest, []string{"--json"}, []string{"--title", "--oracle", "--spec", "--spec-file", "--paths", "--risk", "--priority", "--project"}, -1)
		if err != nil {
			return err
		}
		if err := applyOptions(p, o); err != nil {
			return err
		}
		if p.vals["--spec"] != "" && p.vals["--spec-file"] != "" {
			return term.UsageErr("board post: pass --spec or --spec-file, not both")
		}
		spec := p.vals["--spec"]
		if sf := p.vals["--spec-file"]; sf != "" {
			raw, rerr := os.ReadFile(harness.ExpandHome(sf))
			if rerr != nil {
				return term.UsageErr("board post --spec-file: %v", rerr)
			}
			spec = string(raw)
		}
		prio, err := p.int("--priority", 0)
		if err != nil {
			return err
		}
		paneID, _, defProj, _, _, _, _, _ := a.callerIdentity(o)
		project := p.vals["--project"]
		if project == "" {
			project = defProj
		} else {
			project = cwdOr(project)
		}
		it, err := a.boardStore().Post(harness.BoardPostOpts{
			Title:    p.vals["--title"],
			Project:  project,
			Spec:     spec,
			SpecFile: p.vals["--spec-file"],
			Oracle:   p.vals["--oracle"],
			Paths:    p.list("--paths"),
			Risk:     p.vals["--risk"],
			Priority: prio,
			Actor:    paneID,
		})
		if err != nil {
			return err
		}
		if p.bools["--json"] {
			a.writeJSON(it)
			return nil
		}
		fmt.Fprintf(a.Out, "%s\n", it.ID)
		return nil
	case "ls":
		p, err := parseArgs(rest, []string{"--all", "--json"}, []string{"--status", "--project"}, -1)
		if err != nil {
			return err
		}
		if err := applyOptions(p, o); err != nil {
			return err
		}
		project := ""
		if p.vals["--project"] != "" {
			project = cwdOr(p.vals["--project"])
		}
		items, err := a.boardStore().List(project, p.vals["--status"])
		if err != nil {
			return err
		}
		if !p.bools["--all"] && p.vals["--status"] == "" {
			var filtered []*harness.BoardItem
			for _, it := range items {
				if it.Status != "done" {
					filtered = append(filtered, it)
				}
			}
			items = filtered
		}
		if p.bools["--json"] {
			if items == nil {
				items = []*harness.BoardItem{}
			}
			a.writeJSON(items)
			return nil
		}
		a.printBoardTable(items)
		return nil
	case "show":
		p, err := parseArgs(rest, []string{"--json"}, nil, -1)
		if err != nil {
			return err
		}
		if err := applyOptions(p, o); err != nil {
			return err
		}
		if len(p.pos) != 1 {
			return term.UsageErr("usage: board show ID [--json]")
		}
		it, err := a.boardStore().Get(p.pos[0])
		if err != nil {
			return err
		}
		if p.bools["--json"] {
			a.writeJSON(it)
			return nil
		}
		a.printBoardItem(it)
		return nil
	case "claim":
		p, err := parseArgs(rest, []string{"--json"}, []string{"--paths", "--ttl", "--owner", "--task"}, -1)
		if err != nil {
			return err
		}
		if err := applyOptions(p, o); err != nil {
			return err
		}
		if len(p.pos) != 1 {
			return term.UsageErr("usage: board claim ID [--paths P1,P2] [--ttl 30m] [--owner O] [--task T]")
		}
		ttl, err := parseTTL(p.vals["--ttl"], harness.DefaultClaimTTL)
		if err != nil {
			return err
		}
		paneID, ownerName, _, taskID, _, _, _, _ := a.callerIdentity(o)
		owner := p.vals["--owner"]
		if owner == "" {
			owner = paneID
		}
		if owner == "" {
			owner = fmt.Sprintf("pid:%d", os.Getpid())
		}
		if t := p.vals["--task"]; t != "" {
			taskID = t
		}
		it, err := a.boardStore().Claim(p.pos[0], harness.BoardClaimOpts{
			Owner:     owner,
			OwnerName: ownerName,
			TaskID:    taskID,
			Paths:     p.list("--paths"),
			TTL:       ttl,
		})
		if err != nil {
			return err
		}
		if p.bools["--json"] {
			a.writeJSON(it)
			return nil
		}
		fmt.Fprintf(a.Out, "claimed %s (owner=%s, ttl=%s)\n", it.ID, it.Claim.Owner, ttl.Round(time.Second))
		return nil
	case "renew":
		p, err := parseArgs(rest, []string{"--force", "--json"}, []string{"--ttl", "--owner"}, -1)
		if err != nil {
			return err
		}
		if err := applyOptions(p, o); err != nil {
			return err
		}
		if len(p.pos) != 1 {
			return term.UsageErr("usage: board renew ID [--ttl 30m] [--owner O] [--force]")
		}
		ttl, err := parseTTL(p.vals["--ttl"], harness.DefaultClaimTTL)
		if err != nil {
			return err
		}
		paneID, _, _, _, _, _, _, _ := a.callerIdentity(o)
		owner := p.vals["--owner"]
		if owner == "" {
			owner = paneID
		}
		it, err := a.boardStore().Renew(p.pos[0], owner, ttl, p.bools["--force"])
		if err != nil {
			return err
		}
		if p.bools["--json"] {
			a.writeJSON(it)
			return nil
		}
		fmt.Fprintf(a.Out, "renewed %s (ttl=%s)\n", it.ID, ttl.Round(time.Second))
		return nil
	case "release":
		p, err := parseArgs(rest, []string{"--force", "--json"}, []string{"--status", "--summary", "--evidence", "--ask", "--owner"}, -1)
		if err != nil {
			return err
		}
		if err := applyOptions(p, o); err != nil {
			return err
		}
		if len(p.pos) != 1 {
			return term.UsageErr("usage: board release ID [--status open|verify|needs-human|done|failed] [--summary S] [--evidence E] [--ask ID] [--owner O] [--force]")
		}
		paneID, _, _, _, _, _, _, _ := a.callerIdentity(o)
		owner := p.vals["--owner"]
		if owner == "" {
			owner = paneID
		}
		it, err := a.boardStore().Release(p.pos[0], harness.BoardReleaseOpts{
			Owner:    owner,
			Status:   p.vals["--status"],
			Summary:  p.vals["--summary"],
			Evidence: p.vals["--evidence"],
			AskID:    p.vals["--ask"],
			Force:    p.bools["--force"],
		})
		if err != nil {
			return err
		}
		if p.bools["--json"] {
			a.writeJSON(it)
			return nil
		}
		fmt.Fprintf(a.Out, "released %s (%s)\n", it.ID, it.Status)
		return nil
	default:
		return term.UsageErr("unknown board command %q\n%s", cmd, boardUsage)
	}
}

func parseTTL(raw string, def time.Duration) (time.Duration, error) {
	if strings.TrimSpace(raw) == "" {
		return def, nil
	}
	d, err := time.ParseDuration(strings.TrimSpace(raw))
	if err != nil || d <= 0 {
		return 0, term.UsageErr("invalid --ttl %q (want positive duration like 30m or 1h)", raw)
	}
	return d, nil
}

func (a *App) printBoardTable(items []*harness.BoardItem) {
	if len(items) == 0 {
		fmt.Fprintln(a.Out, "(no board items)")
		return
	}
	fmt.Fprintf(a.Out, "%-8s %-11s %-6s %-22s %-28s %s\n", "ID", "STATUS", "RISK", "OWNER", "PATHS", "TITLE")
	for _, it := range items {
		owner := "-"
		if it.Claim != nil {
			owner = term.Cut(it.Claim.Owner, 12)
		}
		paths := strings.Join(it.Paths, ",")
		if paths == "" {
			paths = "-"
		}
		fmt.Fprintf(a.Out, "%-8s %-11s %-6s %-22s %-28s %s\n",
			it.ID, it.Status, it.Risk, term.Cut(owner, 22), term.Cut(paths, 28), it.Title)
	}
}

func (a *App) printBoardItem(it *harness.BoardItem) {
	fmt.Fprintf(a.Out, "id:       %s\nstatus:   %s\nrisk:     %s\ntitle:    %s\nproject:  %s\noracle:   %s\n",
		it.ID, it.Status, it.Risk, it.Title, it.Project, it.Oracle)
	if len(it.Paths) > 0 {
		fmt.Fprintf(a.Out, "paths:    %s\n", strings.Join(it.Paths, ", "))
	}
	if it.Claim != nil {
		fmt.Fprintf(a.Out, "claim:    owner=%s task=%s expires=%s\n", it.Claim.Owner, it.Claim.TaskID, when(it.Claim.ExpiresAt))
	}
	if it.Summary != "" {
		fmt.Fprintf(a.Out, "summary:  %s\n", it.Summary)
	}
	if it.Evidence != "" {
		fmt.Fprintf(a.Out, "evidence: %s\n", it.Evidence)
	}
	if it.AskID != "" {
		fmt.Fprintf(a.Out, "ask:      %s\n", it.AskID)
	}
	if it.Spec != "" {
		fmt.Fprintf(a.Out, "spec:\n%s\n", it.Spec)
	}
}
