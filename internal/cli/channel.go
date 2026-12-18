package cli

import (
	"context"
	"fmt"
	"os/signal"
	"strings"
	"syscall"

	"github.com/samhvw8/termctl/internal/channel"
	"github.com/samhvw8/termctl/internal/harness"
	"github.com/samhvw8/termctl/internal/term"
)

const channelUsage = `usage: harness-ops channel <ls|outbox|bind|route|enqueue|replay|drop> [options]

  ls [--adapter A] [--json]
  outbox [--adapter A] [--status pending|sent|dead] [--json]
  bind CHAN_ID (--scope S | --pane P) [--json]
  route default TARGET [--json]
  route set --adapter A [--chat C] (--scope S | --pane P) [--allow-user U]... [--allow-chat C]... [--allow-all] [--json]
  enqueue --adapter A --chat C [--thread T] [--user U] [--name N] [--event-id E] [--scope S | --pane P] [--allow-all] TEXT...
  replay OUTBOX_ID [--json]
  drop OUTBOX_ID`

const bridgeUsage = `usage: harness-ops bridge [--config PATH] [--allow-live-backends]`

func (a *App) sendChannelMsg(o *Options, chanID, text string, again bool) error {
	from := "agent"
	if b, err := a.OpenBackend(o, ""); err == nil && b != nil {
		if sender, serr := a.OpenSender(o, b); serr == nil && sender != nil {
			from = sender.Address()
		}
	}
	store := harness.NewChannelStore(harness.DefaultRoot(), a.Clock)
	it, err := store.EnqueueOutbound(harness.OutboundOpts{
		ChanID: chanID,
		Text:   text,
		From:   from,
		Key:    harness.MsgKey(from, chanID, text),
		Again:  again,
	})
	if err != nil {
		return err
	}
	fmt.Fprintf(a.Out, "queued %s for %s (%s:%s)\n", it.ID, it.ChanID, it.Adapter, it.ExternalChat)
	return nil
}

func (a *App) channelCmd(rest []string, o *Options) error {
	if len(rest) == 0 {
		return term.UsageErr("%s", channelUsage)
	}
	cmd, rest := rest[0], rest[1:]
	store := harness.NewChannelStore(harness.DefaultRoot(), a.Clock)
	switch cmd {
	case "-h", "--help", "help":
		fmt.Fprintln(a.Out, channelUsage)
		return nil
	case "ls":
		p, err := parseArgs(rest, []string{"--json"}, []string{"--adapter"}, -1)
		if err != nil {
			return err
		}
		if err := applyOptions(p, o); err != nil {
			return err
		}
		items, err := store.ListThreads(p.vals["--adapter"])
		if err != nil {
			return err
		}
		if p.bools["--json"] {
			a.writeJSON(items)
			return nil
		}
		if len(items) == 0 {
			fmt.Fprintln(a.Out, "(no channel threads)")
			return nil
		}
		for _, th := range items {
			target := th.TargetScope
			if target == "" {
				target = th.TargetPane
			}
			fmt.Fprintf(a.Out, "%-16s %-9s %-16s target=%-12s sender=%s\n", th.ID, th.Adapter, th.ExternalChat, target, th.SenderName)
		}
		return nil
	case "outbox":
		p, err := parseArgs(rest, []string{"--json"}, []string{"--adapter", "--status"}, -1)
		if err != nil {
			return err
		}
		if err := applyOptions(p, o); err != nil {
			return err
		}
		items, err := store.ListOutbox(p.vals["--adapter"], p.vals["--status"])
		if err != nil {
			return err
		}
		if p.bools["--json"] {
			a.writeJSON(items)
			return nil
		}
		if len(items) == 0 {
			fmt.Fprintln(a.Out, "(outbox empty)")
			return nil
		}
		for _, it := range items {
			fmt.Fprintf(a.Out, "%-8s %-8s %-15s tries=%d %s\n", it.ID, it.Status, it.ChanID, it.Attempts, strings.ReplaceAll(it.Text, "\n", " "))
		}
		return nil
	case "bind":
		p, err := parseArgs(rest, []string{"--json"}, []string{"--scope", "--pane"}, 1)
		if err != nil {
			return err
		}
		if err := applyOptions(p, o); err != nil {
			return err
		}
		if len(p.pos) != 1 {
			return term.UsageErr("usage: harness-ops channel bind CHAN_ID (--scope S | --pane P) [--json]")
		}
		th, err := store.BindThread(p.pos[0], p.vals["--scope"], p.vals["--pane"])
		if err != nil {
			return err
		}
		if p.bools["--json"] {
			a.writeJSON(th)
			return nil
		}
		fmt.Fprintf(a.Out, "bound %s\n", th.ID)
		return nil
	case "route":
		if len(rest) == 0 {
			return term.UsageErr("usage: harness-ops channel route <default|set> ...")
		}
		sub, srest := rest[0], rest[1:]
		switch sub {
		case "default":
			p, err := parseArgs(srest, []string{"--json"}, nil, 1)
			if err != nil {
				return err
			}
			if len(p.pos) != 1 {
				return term.UsageErr("usage: harness-ops channel route default TARGET")
			}
			if err := store.SetDefaultTarget(p.pos[0]); err != nil {
				return err
			}
			if p.bools["--json"] {
				a.writeJSON(map[string]string{"default_target": p.pos[0]})
				return nil
			}
			fmt.Fprintf(a.Out, "default_target = %s\n", p.pos[0])
			return nil
		case "set":
			p, err := parseArgs(srest, []string{"--allow-all", "--json"}, []string{"--adapter", "--chat", "--scope", "--pane", "--allow-user", "--allow-chat"}, -1)
			if err != nil {
				return err
			}
			if err := applyOptions(p, o); err != nil {
				return err
			}
			r := harness.ChannelRoute{
				Adapter:      p.vals["--adapter"],
				ExternalChat: p.vals["--chat"],
				TargetScope:  p.vals["--scope"],
				TargetPane:   p.vals["--pane"],
				AllowedUsers: p.multi["--allow-user"],
				AllowedChats: p.multi["--allow-chat"],
				AllowAll:     p.bools["--allow-all"],
			}
			if err := store.SetRoute(r); err != nil {
				return err
			}
			if p.bools["--json"] {
				a.writeJSON(r)
				return nil
			}
			fmt.Fprintf(a.Out, "route set for %s\n", r.Adapter)
			return nil
		default:
			return term.UsageErr("unknown channel route subcommand %q", sub)
		}
	case "enqueue":
		p, err := parseArgs(rest, []string{"--allow-all", "--json"}, []string{"--adapter", "--chat", "--thread", "--user", "--name", "--event-id", "--scope", "--pane"}, -1)
		if err != nil {
			return err
		}
		if err := applyOptions(p, o); err != nil {
			return err
		}
		text := strings.TrimSpace(strings.Join(p.pos, " "))
		if text == "" {
			return term.UsageErr("usage: harness-ops channel enqueue --adapter A --chat C [options] TEXT...")
		}
		var pol *harness.ChannelRoute
		if p.bools["--allow-all"] || p.vals["--user"] != "" {
			pol = &harness.ChannelRoute{
				Adapter:      p.vals["--adapter"],
				TargetScope:  p.vals["--scope"],
				TargetPane:   p.vals["--pane"],
				AllowAll:     p.bools["--allow-all"],
				AllowedUsers: []string{p.vals["--user"]},
			}
		}
		cp := a.controlPlane(o)
		th, dedup, err := cp.DeliverInboundChannel(harness.InboundEvent{
			Adapter:        p.vals["--adapter"],
			ExternalChat:   p.vals["--chat"],
			ExternalThread: p.vals["--thread"],
			SenderID:       p.vals["--user"],
			SenderName:     p.vals["--name"],
			EventID:        p.vals["--event-id"],
			Text:           text,
			TargetScope:    p.vals["--scope"],
			TargetPane:     p.vals["--pane"],
			Policy:         pol,
		})
		if err != nil {
			return err
		}
		if !dedup {
			_, _ = cp.FlushPendingChannelNotices()
		}
		if p.bools["--json"] {
			a.writeJSON(map[string]any{"thread": th, "deduplicated": dedup})
			return nil
		}
		fmt.Fprintf(a.Out, "queued %s (dedup=%v)\n", th.ID, dedup)
		return nil
	case "replay":
		p, err := parseArgs(rest, []string{"--json"}, nil, 1)
		if err != nil {
			return err
		}
		if len(p.pos) != 1 {
			return term.UsageErr("usage: harness-ops channel replay OUTBOX_ID [--json]")
		}
		it, err := store.ReplayOutbound(p.pos[0])
		if err != nil {
			return err
		}
		if p.bools["--json"] {
			a.writeJSON(it)
			return nil
		}
		fmt.Fprintf(a.Out, "replayed %s\n", it.ID)
		return nil
	case "drop":
		p, err := parseArgs(rest, nil, nil, 1)
		if err != nil {
			return err
		}
		if len(p.pos) != 1 {
			return term.UsageErr("usage: harness-ops channel drop OUTBOX_ID")
		}
		if err := store.DropOutbound(p.pos[0]); err != nil {
			return err
		}
		fmt.Fprintf(a.Out, "dropped %s\n", p.pos[0])
		return nil
	default:
		return term.UsageErr("unknown channel subcommand %q\n%s", cmd, channelUsage)
	}
}

func (a *App) bridgeCmd(rest []string, o *Options) error {
	for _, arg := range rest {
		if arg == "-h" || arg == "--help" || arg == "help" {
			fmt.Fprintln(a.Out, bridgeUsage)
			return nil
		}
	}
	p, err := parseArgs(rest, []string{"--allow-live-backends"}, []string{"--config"}, -1)
	if err != nil {
		return err
	}
	if err := applyOptions(p, o); err != nil {
		return err
	}
	cp := a.controlPlaneWithLive(o, p.bools["--allow-live-backends"])
	if err := cp.ValidateIsolation(); err != nil {
		return err
	}
	cfg, err := channel.LoadConfig(p.vals["--config"])
	if err != nil {
		return err
	}
	bridge := channel.NewBridge(cp, cfg, func(format string, args ...any) {
		fmt.Fprintf(a.Err, "bridge: "+format+"\n", args...)
	})
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	fmt.Fprintf(a.Out, "bridge running (%d plugin(s))\n", len(cfg.Plugins))
	return bridge.Run(ctx)
}
