package cli

import (
	"fmt"
	"strings"

	"github.com/samhvw8/termctl/internal/term"
)

// markCmd: mark TARGET TEXT..., mark TARGET --clear, mark self TEXT....
// badge is kept as an alias.
func (a *App) markCmd(rest []string, o *Options) error {
	p, err := parseArgs(rest, []string{"--clear"}, nil, -1)
	if err != nil {
		return err
	}
	if err := applyOptions(p, o); err != nil {
		return err
	}
	clear := p.bools["--clear"]
	if len(p.pos) == 0 || (clear && len(p.pos) != 1) || (!clear && len(p.pos) < 2) {
		return term.UsageErr("usage: mark (TARGET | self) TEXT...  or  mark (TARGET | self) --clear")
	}
	target := p.pos[0]
	backendTarget := target
	if target == "self" {
		backendTarget = ""
	}
	b, err := a.OpenBackend(o, backendTarget)
	if err != nil {
		return err
	}
	tasks, err := a.openTasks(o, b)
	if err != nil {
		return err
	}
	res, err := tasks.Mark(target, strings.Join(p.pos[1:], " "), clear)
	if err != nil {
		return err
	}
	fmt.Fprintf(a.Out, "%s: %s\n", res.Pane, res.Title)
	return nil
}

func markFlag(vals map[string]string) (string, error) {
	mark, hasMark := vals["--mark"]
	badge, hasBadge := vals["--badge"]
	if hasMark && hasBadge {
		return "", term.UsageErr("use --mark or --badge, not both")
	}
	if hasMark {
		return mark, nil
	}
	return badge, nil
}
