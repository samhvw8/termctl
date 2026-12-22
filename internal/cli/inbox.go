package cli

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/samhvw8/termctl/internal/harness"
	"github.com/samhvw8/termctl/internal/term"
)

const askUsage = `usage: harness-ops ask --title T [--summary S] [--body B | --context-file F]
                       [--kind decision|approval|info|artifact] [--risk low|medium|high]
                       [--option "*Label:Desc"]... [--artifact PATH_OR_URL]
                       [--task ID] [--scope NAME] [--board ID] [--project DIR]
                       [--wait [--timeout S]] [--json]`

const inboxUsage = `usage: harness-ops inbox <ls|show|reply|dismiss|answer|deny|send> [options]

  ls [--all] [--pending] [--project DIR] [--json]
  show ID [--json]
  reply ID (--pick N|LABEL | --approve | --reject | --text TEXT) [--note TEXT] [--by SOURCE] [--no-notify] [--force] [--json]
  dismiss ID [--by SOURCE] [--no-notify] [--json]
  answer TARGET N --expect FP [--persist]
  deny TARGET --expect FP
  send TARGET TEXT...`

func (a *App) inboxStore() *harness.InboxStore {
	return harness.NewInboxStore(harness.DefaultRoot(), a.Clock)
}

func (a *App) askCmd(rest []string, o *Options) error {
	p, err := parseArgs(
		rest,
		[]string{"--wait", "--json"},
		[]string{"--title", "--summary", "--body", "--context-file", "--kind", "--risk", "--option", "--artifact", "--task", "--scope", "--board", "--project", "--timeout"},
		-1,
	)
	if err != nil {
		return err
	}
	if err := applyOptions(p, o); err != nil {
		return err
	}
	if p.vals["--body"] != "" && p.vals["--context-file"] != "" {
		return term.UsageErr("ask: pass --body or --context-file, not both")
	}
	body := p.vals["--body"]
	if cf := p.vals["--context-file"]; cf != "" {
		raw, rerr := os.ReadFile(harness.ExpandHome(cf))
		if rerr != nil {
			return term.UsageErr("ask --context-file: %v", rerr)
		}
		body = string(raw)
	}
	var opts []harness.AskOption
	for i, raw := range p.list("--option") {
		opt, oerr := harness.ParseAskOption(raw, i+1)
		if oerr != nil {
			return oerr
		}
		opts = append(opts, opt)
	}
	paneID, _, defProj, defTask, defScope, backendName, harnessName, ref := a.callerIdentity(o)
	project := defProj
	if p.vals["--project"] != "" {
		project = cwdOr(p.vals["--project"])
	}
	taskID := p.vals["--task"]
	if taskID == "" {
		taskID = defTask
	}
	scopeName := p.vals["--scope"]
	if scopeName == "" {
		scopeName = defScope
	}
	item, err := a.inboxStore().Ask(harness.AskOpts{
		Kind:     p.vals["--kind"],
		Risk:     p.vals["--risk"],
		Title:    p.vals["--title"],
		Summary:  p.vals["--summary"],
		Body:     body,
		Artifact: p.vals["--artifact"],
		Options:  opts,
		Project:  project,
		Pane:     paneID,
		Backend:  backendName,
		Ref:      ref,
		Harness:  harnessName,
		TaskID:   taskID,
		Scope:    scopeName,
		BoardID:  p.vals["--board"],
	})
	if err != nil {
		return err
	}
	if item.BoardID != "" {
		_, _ = a.boardStore().Release(item.BoardID, harness.BoardReleaseOpts{
			Owner:  paneID,
			Status: "needs-human",
			AskID:  item.ID,
			Force:  true,
		})
	}
	a.fireNotifyCmd(item)

	if !p.bools["--wait"] {
		if p.bools["--json"] {
			a.writeJSON(item)
			return nil
		}
		fmt.Fprintln(a.Out, item.ID)
		return nil
	}
	timeout, err := p.float("--timeout", harness.WaitTimeout)
	if err != nil {
		return err
	}
	answered, err := a.inboxStore().WaitForAnswer(item.ID, timeout)
	if err != nil {
		return err
	}
	if p.bools["--json"] {
		a.writeJSON(answered)
		return nil
	}
	fmt.Fprintln(a.Out, harness.FormatReplyNotice(answered))
	return nil
}

func (a *App) fireNotifyCmd(item *harness.AskItem) {
	cmdStr, _, err := configValue("notify-cmd")
	if err != nil || strings.TrimSpace(cmdStr) == "" || item == nil {
		return
	}
	webURL, _, _ := configValue("web-url")
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		c := exec.CommandContext(ctx, "sh", "-c", cmdStr)
		c.Env = append(os.Environ(),
			"TERMCTL_ASK_ID="+item.ID,
			"TERMCTL_ASK_TITLE="+item.Title,
			"TERMCTL_ASK_RISK="+item.Risk,
			"TERMCTL_ASK_SUMMARY="+item.Summary,
			"TERMCTL_WEB_URL="+webURL,
		)
		_ = c.Run()
	}()
}

func (a *App) inboxCmd(rest []string, o *Options) error {
	if len(rest) == 0 {
		return term.UsageErr("%s", inboxUsage)
	}
	cmd, rest := rest[0], rest[1:]
	switch cmd {
	case "-h", "--help", "help":
		fmt.Fprintln(a.Out, inboxUsage)
		return nil
	case "ls":
		p, err := parseArgs(rest, []string{"--all", "--pending", "--json"}, []string{"--project"}, -1)
		if err != nil {
			return err
		}
		if err := applyOptions(p, o); err != nil {
			return err
		}
		includeAll := p.bools["--all"] && !p.bools["--pending"]
		project := ""
		if p.vals["--project"] != "" {
			project = cwdOr(p.vals["--project"])
		}
		items, err := a.inboxStore().UnifiedInbox(harness.NewRegistry(""), includeAll, project)
		if err != nil {
			return err
		}
		if p.bools["--json"] {
			if items == nil {
				items = []harness.UnifiedInboxItem{}
			}
			a.writeJSON(items)
			return nil
		}
		a.printInboxTable(items)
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
			return term.UsageErr("usage: inbox show ID [--json]")
		}
		it, err := a.inboxStore().Get(p.pos[0])
		if err != nil {
			return err
		}
		if p.bools["--json"] {
			a.writeJSON(it)
			return nil
		}
		a.printAskItem(it)
		return nil
	case "reply":
		p, err := parseArgs(rest, []string{"--approve", "--reject", "--no-notify", "--force", "--json"}, []string{"--pick", "--text", "--note", "--by"}, -1)
		if err != nil {
			return err
		}
		if err := applyOptions(p, o); err != nil {
			return err
		}
		if len(p.pos) != 1 {
			return term.UsageErr("usage: inbox reply ID (--pick N|LABEL | --approve | --reject | --text TEXT) [--note TEXT]")
		}
		if p.bools["--approve"] && p.bools["--reject"] {
			return term.UsageErr("inbox reply: pass --approve or --reject, not both")
		}
		action := ""
		if p.bools["--approve"] {
			action = "approved"
		} else if p.bools["--reject"] {
			action = "rejected"
		}
		text := p.vals["--text"]
		if note := p.vals["--note"]; note != "" {
			if text != "" {
				text += " — " + note
			} else {
				text = note
			}
		}
		it, err := a.inboxStore().Reply(p.pos[0], harness.ReplyOpts{
			Pick:   p.vals["--pick"],
			Action: action,
			Text:   text,
			By:     p.vals["--by"],
			Force:  p.bools["--force"],
		})
		if err != nil {
			return err
		}
		if !p.bools["--no-notify"] {
			a.deliverAskReply(o, it)
		}
		if p.bools["--json"] {
			a.writeJSON(it)
			return nil
		}
		fmt.Fprintf(a.Out, "%s\n", harness.FormatReplyNotice(it))
		return nil
	case "dismiss":
		p, err := parseArgs(rest, []string{"--no-notify", "--json"}, []string{"--by"}, -1)
		if err != nil {
			return err
		}
		if err := applyOptions(p, o); err != nil {
			return err
		}
		if len(p.pos) != 1 {
			return term.UsageErr("usage: inbox dismiss ID [--by SOURCE]")
		}
		it, err := a.inboxStore().Dismiss(p.pos[0], p.vals["--by"])
		if err != nil {
			return err
		}
		if p.bools["--json"] {
			a.writeJSON(it)
			return nil
		}
		fmt.Fprintf(a.Out, "dismissed %s\n", it.ID)
		return nil
	case "answer":
		p, err := parseArgs(rest, []string{"--persist"}, []string{"--expect"}, -1)
		if err != nil {
			return err
		}
		if err := applyOptions(p, o); err != nil {
			return err
		}
		if len(p.pos) != 2 || p.vals["--expect"] == "" {
			return term.UsageErr("usage: inbox answer TARGET N --expect FP [--persist]")
		}
		n, err := strconv.Atoi(p.pos[1])
		if err != nil || n < 1 {
			return term.UsageErr("inbox answer: choice must be >= 1, got %q", p.pos[1])
		}
		res, _, err := a.controlPlane(o).AnswerDialog(p.pos[0], p.vals["--expect"], n, p.bools["--persist"])
		if res != nil {
			a.printAnswered(p.pos[0], res)
		}
		return err
	case "deny":
		p, err := parseArgs(rest, nil, []string{"--expect"}, -1)
		if err != nil {
			return err
		}
		if err := applyOptions(p, o); err != nil {
			return err
		}
		if len(p.pos) != 1 || p.vals["--expect"] == "" {
			return term.UsageErr("usage: inbox deny TARGET --expect FP")
		}
		res, _, err := a.controlPlane(o).DenyDialog(p.pos[0], p.vals["--expect"])
		if res != nil {
			a.printAnswered(p.pos[0], res)
		}
		return err
	case "send":
		p, err := parseArgs(rest, nil, nil, 1)
		if err != nil {
			return err
		}
		if err := applyOptions(p, o); err != nil {
			return err
		}
		if len(p.pos) != 1 || len(p.rest) == 0 {
			return term.UsageErr("usage: inbox send TARGET TEXT...")
		}
		text := strings.Join(p.rest, " ")
		if err := a.controlPlane(o).SendPane(p.pos[0], o.Backend, nil, text); err != nil {
			return err
		}
		fmt.Fprintf(a.Out, "sent to %s\n", p.pos[0])
		return nil
	default:
		return term.UsageErr("unknown inbox command %q\n%s", cmd, inboxUsage)
	}
}

func (a *App) controlPlane(o *Options) *harness.ControlPlane {
	return a.controlPlaneWithLive(o, false)
}

func (a *App) controlPlaneWithLive(o *Options, allowLive bool) *harness.ControlPlane {
	cp := harness.NewControlPlane(harness.DefaultRoot(), o.Socket, a.Clock)
	cp.Backend = o.Backend
	if cp.Backend == "" && o.Socket != "" {
		cp.Backend = "tmux"
	}
	cp.AllowLiveBackends = allowLive
	cp.Factory = a.Factory
	cp.BatchWindowFunc = func() float64 {
		if v, err := batchWindowConfig(); err == nil {
			return v
		}
		return harness.DefaultBatchWindow
	}
	cp.BatchWindowForFunc = batchWindowForHarnessName
	cp.DeliverWhenBusyFunc = deliverWhenBusyForHarnessName
	cp.BatchEnabledFunc = anyBatchWindowEnabled
	if cp.ValidateIsolation() == nil {
		if b, err := a.OpenBackend(o, ""); err == nil && b != nil {
			if sender, serr := a.OpenSender(o, b); serr == nil {
				cp.Sender = sender
			}
		}
	}
	return cp
}

func (a *App) deliverAskReply(o *Options, it *harness.AskItem) {
	a.controlPlane(o).DeliverAskReply(it)
}

func (a *App) printInboxTable(items []harness.UnifiedInboxItem) {
	if len(items) == 0 {
		fmt.Fprintln(a.Out, "(inbox empty)")
		return
	}
	fmt.Fprintf(a.Out, "%-12s %-7s %-8s %-6s %-9s %-10s %s\n", "ID", "SOURCE", "KIND", "RISK", "STATUS", "PANE", "TITLE")
	for _, it := range items {
		pane := it.Pane
		if pane == "" {
			pane = "-"
		}
		fmt.Fprintf(a.Out, "%-12s %-7s %-8s %-6s %-9s %-10s %s\n",
			term.Cut(it.ID, 12), it.Source, it.Kind, it.Risk, it.Status, term.Cut(pane, 10), it.Title)
	}
}

func (a *App) printAskItem(it *harness.AskItem) {
	fmt.Fprintf(a.Out, "id:       %s\nstatus:   %s\nkind:     %s\nrisk:     %s\ntitle:    %s\n",
		it.ID, it.Status, it.Kind, it.Risk, it.Title)
	if it.Summary != "" {
		fmt.Fprintf(a.Out, "summary:  %s\n", it.Summary)
	}
	if it.Project != "" {
		fmt.Fprintf(a.Out, "project:  %s\n", it.Project)
	}
	if it.Pane != "" {
		fmt.Fprintf(a.Out, "pane:     %s (%s)\n", it.Pane, it.Backend)
	}
	if it.BoardID != "" {
		fmt.Fprintf(a.Out, "board:    %s\n", it.BoardID)
	}
	if it.Artifact != "" {
		fmt.Fprintf(a.Out, "artifact: %s\n", it.Artifact)
	}
	if len(it.Options) > 0 {
		fmt.Fprintln(a.Out, "options:")
		for _, o := range it.Options {
			star := " "
			if o.Recommended {
				star = "*"
			}
			if o.Description != "" {
				fmt.Fprintf(a.Out, "  %s %s. %s — %s\n", star, o.Key, o.Label, o.Description)
			} else {
				fmt.Fprintf(a.Out, "  %s %s. %s\n", star, o.Key, o.Label)
			}
		}
	}
	if it.Body != "" {
		fmt.Fprintf(a.Out, "body:\n%s\n", it.Body)
	}
	if it.Answer != nil {
		fmt.Fprintf(a.Out, "answer:   %s\n", harness.FormatReplyNotice(it))
	}
	if it.DeliverError != "" {
		fmt.Fprintf(a.Out, "deliver:  error: %s\n", it.DeliverError)
	}
}
