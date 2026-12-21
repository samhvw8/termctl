package harness

import (
	"errors"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/samhvw8/termctl/internal/term"
)

// badgeMax is the longest badge, in characters: the corner badge is large text, and the role word and the
// ID follow it.
const badgeMax = 24

// reservedBadge matches role words that only the registry may put on a pane: a badge that says LEAD on a
// leaf would tell a person it may start tasks.
var reservedBadge = regexp.MustCompile(`(?i)\b(lead|leads|reviewer|superagent|coordinator|meta[- ]coordinator|worker)\b`)

// CleanBadge checks a badge and returns it in the form the pane shows: control characters and the " · "
// separator (the corner badge is cut at it) removed, spaces collapsed. reserved allows the role words, for
// a pane no lease holds.
func CleanBadge(text string, reserved bool) (string, error) {
	text = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || r == '·' {
			return ' '
		}
		return r
	}, text)
	text = strings.Join(strings.Fields(text), " ")
	switch {
	case text == "":
		return "", term.UsageErr("a badge needs text (or --clear)")
	case utf8.RuneCountInString(text) > badgeMax:
		return "", term.UsageErr("badge %q is longer than %d characters", text, badgeMax)
	case !reserved && reservedBadge.MatchString(text):
		return "", term.UsageErr("badge %q uses a role word (LEAD, REVIEWER, COORDINATOR, META-COORDINATOR, WORKER): the pane shows its real role after the badge by itself", text)
	}
	return text, nil
}

func badgeRoleWord(review bool, subDepth int) string {
	switch {
	case review:
		return "REVIEWER"
	case subDepth >= 2:
		return "LEAD+"
	case subDepth == 1:
		return "LEAD"
	}
	return ""
}

// badgeRole is a badge with the real role after it: a badge names the job, the registry names what the
// pane may do. A leaf shows its badge alone.
func badgeRole(badge string, review bool, subDepth int) string {
	if role := badgeRoleWord(review, subDepth); role != "" {
		return badge + " " + role
	}
	return badge
}

func scopeDecor(badge string, l *Lease, name string) term.PaneDecor {
	return term.PaneDecor{Job: badge, Role: badgeRoleWord(false, l.SubDepth), ID: name, Folder: leaseFolder(l)}
}

// scopeTitle names an attached pane that has a badge: badge, role and scope name.
func scopeTitle(badge string, l *Lease, name string) string {
	return scopeDecor(badge, l, name).Format()
}

func leaseDecor(d *Data, l *Lease) term.PaneDecor {
	if j := d.jobOf(l); j != nil {
		return paneDecor(j, l)
	}
	if s := d.Scopes[l.Scope]; s != nil && l.Badge != "" {
		return scopeDecor(l.Badge, l, s.Name)
	}
	if l.Badge != "" {
		return term.PaneDecor{Job: l.Badge, Role: badgeRoleWord(false, l.SubDepth), Folder: leaseFolder(l)}
	}
	return term.PaneDecor{Text: l.Label}
}

// leaseTitle is the title a badged lease's pane shows, by what the lease holds.
func leaseTitle(d *Data, l *Lease) string {
	return leaseDecor(d, l).Format()
}

// BadgeResult says what a badge command changed.
type BadgeResult struct {
	Pane  string
	Title string
}

// Mark is Badge under its CLI name.
func (t *Tasks) Mark(target, text string, clear bool) (*BadgeResult, error) {
	return t.Badge(target, text, clear)
}

// Badge sets (or, with clear, removes) the mark of a task, scope or pane: the caller's own pane ("self"),
// one it leads, or one anywhere below it in its tree. Never a pane above it or beside it: a worker asks its
// lead in a message. The mark only names; the role word after it comes from the registry.
func (t *Tasks) Badge(target, text string, clear bool) (*BadgeResult, error) {
	me, err := t.owner()
	if err != nil {
		return nil, err
	}
	if err := t.Reconcile(); err != nil {
		return nil, err
	}
	d, err := t.Reg.Read()
	if err != nil {
		return nil, err
	}
	var l *Lease
	if target == "self" {
		l = activeLeaseForPane(d, me.ID, t.callerRef())
		if l == nil { // a pane no lease holds (the user's lead, a meta-coordinator): only its mark/title changes
			var decor term.PaneDecor
			if !clear {
				title, err := CleanBadge(text, true)
				if err != nil {
					return nil, err
				}
				decor = term.PaneDecor{Job: title, Folder: me.Folder}
			}
			if err := term.Decorate(t.Backend, me, decor); err != nil {
				return nil, err
			}
			return &BadgeResult{Pane: me.ID, Title: decor.Format()}, nil
		}
	} else if l, err = t.badgeLease(d, target); err != nil {
		return nil, err
	}
	if !t.mayBadge(d, l) {
		return nil, term.TargetErr("%s is not yours to badge: only the pane itself, its lead or a lead above it may", target)
	}
	badge := ""
	if !clear {
		if badge, err = CleanBadge(text, false); err != nil {
			return nil, err
		}
	}
	var decor term.PaneDecor
	if err := t.Reg.Update(func(d *Data) error {
		x := d.Leases[l.ID]
		if x == nil || x.State != "active" {
			return term.UsageErr("%s is no longer supervised", target)
		}
		x.Badge = badge
		if s := d.Scopes[x.Scope]; s != nil {
			s.Badge = badge
		}
		decor = leaseDecor(d, x)
		return nil
	}); err != nil {
		return nil, err
	}
	b, p, err := t.paneByID(l.Pane, l.Ref)
	if err != nil {
		return nil, err
	}
	if p == nil {
		return nil, term.UsageErr("%s: its pane is gone", target)
	}
	if err := term.Decorate(b, p, decor); err != nil {
		return nil, err
	}
	return &BadgeResult{Pane: p.ID, Title: decor.Format()}, nil
}

// badgeLease resolves a task ID, scope name or ID, lease ID or pane to its active lease.
func (t *Tasks) badgeLease(d *Data, target string) (*Lease, error) {
	if _, xl, err := t.find(d, target); err == nil {
		if xl == nil || xl.State != "active" || xl.Pane == "" {
			return nil, term.UsageErr("task %s has no live pane", target)
		}
		return xl, nil
	} else if errors.Is(err, errSeveral) {
		return nil, err
	}
	if sc, err := t.findScope(d, target); err == nil {
		if l := d.Leases[sc.Lease]; l != nil && l.State == "active" && l.Pane != "" {
			return l, nil
		}
		return nil, term.UsageErr("scope %s (%s) is not attached to a live pane", sc.Name, sc.ID)
	} else if errors.Is(err, errSeveralScopes) {
		return nil, err
	}
	if l, err := t.findLease(d, target); err == nil {
		if l.State != "active" || l.Pane == "" {
			return nil, term.UsageErr("%s is not supervised", target)
		}
		return l, nil
	} else if errors.Is(err, errSeveral) {
		return nil, err
	}
	b, p, err := t.paneTarget(d, target) // a label, title, folder or pane ID, as other commands take it
	if err != nil {
		return nil, err
	}
	if l := activeLeaseForPane(d, p.ID, b.ServerRef()); l != nil {
		return l, nil
	}
	return nil, term.TargetErr("%s is not a pane you started, attached or lead", target)
}

// mayBadge: the caller is the lease's pane, its owner, or the pane or owner of a lease above it.
func (t *Tasks) mayBadge(d *Data, l *Lease) bool {
	ref := t.callerRef()
	if l.Pane == t.Sender.ID && sameServer(l.Ref, ref) {
		return true
	}
	if t.owns(l) {
		return true
	}
	seen := map[string]bool{}
	for p := d.Leases[l.Parent]; p != nil && !seen[p.ID]; p = d.Leases[p.Parent] {
		seen[p.ID] = true
		if (p.Pane == t.Sender.ID && sameServer(p.Ref, ref)) || t.owns(p) {
			return true
		}
	}
	return false
}
