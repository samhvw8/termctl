package harness

import (
	"fmt"
	"os"
	"regexp"

	"github.com/samhvw8/termctl/internal/term"
)

// A session ID is printed in a command, so only plain IDs are kept.
var sessionRe = regexp.MustCompile(`^[0-9A-Za-z][0-9A-Za-z_-]{7,63}$`)

// SessionOf is the session ID the harness in pane p gives the commands it runs, or "". Only a profile whose
// variable was checked on the real harness has one.
func SessionOf(p *term.Pane) string {
	if p == nil {
		return ""
	}
	env := ForProcess(p.Process).SessionEnv
	if env == "" {
		return ""
	}
	if id := os.Getenv(env); sessionRe.MatchString(id) {
		return id
	}
	return ""
}

// resumeCommand continues lease l's harness session, or "" when it is not known how.
func resumeCommand(l *Lease) string {
	if l == nil || l.Session == "" || Profiles[l.Harness] == nil || Profiles[l.Harness].ResumeFlag == "" {
		return ""
	}
	return fmt.Sprintf("%s %s %s", Profiles[l.Harness].Command, Profiles[l.Harness].ResumeFlag, l.Session)
}

func resumeNote(l *Lease) string {
	if c := resumeCommand(l); c != "" {
		return "; continue the same session with: " + c
	}
	return ""
}

// ResumeCommand is how to continue the harness session of a job or scope whose harness exited, or "".
func (d *Data) ResumeCommand(id string) string {
	l := latestScopeLease(d, id)
	if j := d.Jobs[id]; j != nil {
		l = d.leaseOf(j)
	}
	if l == nil || (l.State != "exited" && l.State != "lost") {
		return ""
	}
	return resumeCommand(l)
}

// returning is the exited lease that session may take up again in the caller's pane: the pane's newest
// lease, of the same harness and the same session, whose job or scope nobody has closed, moved or replaced.
func (t *Tasks) returning(d *Data, session string) *Lease {
	var l *Lease
	for _, id := range sortedLeaseIDs(d) {
		if y := d.Leases[id]; y.Pane == t.Sender.ID && sameServer(y.Ref, t.callerRef()) && (l == nil || y.Started >= l.Started) {
			l = y
		}
	}
	if l == nil || l.State != "exited" || l.Session != session || l.Harness != HarnessName(t.Sender) {
		return nil
	}
	if j := d.jobOf(l); j != nil {
		if other, _ := otherTaskOnPane(d, j, l); j.Status != "exited" || j.Closed || other != nil {
			return nil
		}
		return l
	}
	if s := d.Scopes[l.Scope]; s != nil && !s.Dropped && s.Lease == "" {
		return l
	}
	return nil
}

// SeeSession is called on a call from a harness with session ID session. It records the ID on the pane's
// active lease. When the pane's harness exited and the same session is back, its lease is active again as it
// was: same owner, limits and sub-tasks. Another session gets nothing: it must not inherit a role.
func (t *Tasks) SeeSession(session string) error {
	if t.Sender == nil || !sessionRe.MatchString(session) {
		return nil
	}
	d, err := t.Reg.Read()
	if err != nil {
		return err
	}
	h := HarnessName(t.Sender)
	if l := activeLeaseForPane(d, t.Sender.ID, t.callerRef()); l != nil {
		if l.Harness != h || l.Session == session {
			return nil
		}
		return t.Reg.Update(func(d *Data) error {
			if l := activeLeaseForPane(d, t.Sender.ID, t.callerRef()); l != nil && l.Harness == h {
				l.Session = session
			}
			return nil
		})
	}
	if t.returning(d, session) == nil {
		return nil
	}
	var lease *Lease
	var job *Job
	var scope *Scope
	if err := t.Reg.Update(func(d *Data) error {
		if activeLeaseForPane(d, t.Sender.ID, t.callerRef()) != nil {
			return nil
		}
		l := t.returning(d, session)
		if l == nil {
			return nil
		}
		l.State, l.Ended = "active", 0
		l.Dialog, l.IdleSince, l.Stall = nil, 0, nil
		l.Unreachable, l.Orphaned, l.Restarted, l.Launched = 0, 0, false, true
		keep := d.Notices[:0]
		for _, n := range d.Notices { // an exit the lead was not told of yet is no longer true
			if n.Lease != l.ID || (n.Kind != "result" && n.Kind != "exited") {
				keep = append(keep, n)
			}
		}
		d.Notices = keep
		what := ""
		if j := d.jobOf(l); j != nil {
			j.Status, j.Ended, j.Summary, j.Notify, j.Seen, j.ExitCode = "running", 0, "", "none", false, nil
			what = fmt.Sprintf("task %s (%s)", j.ID, j.Title)
			c := *j
			job = &c
		} else {
			s := d.Scopes[l.Scope]
			s.Lease = l.ID
			what = fmt.Sprintf("scope %s (%s)", s.Name, s.ID)
			c := *s
			scope = &c
		}
		if job == nil || !job.Defer {
			d.Notices = append(d.Notices, &Notice{ID: newNoticeID(d), Lease: l.ID, Owner: l.Owner, OwnerRef: l.OwnerRef,
				Tag: SenderTag(l.Pane), Kind: "progress", Created: t.clock().Now(),
				Text: what + ": its harness is back in the same session and keeps its role; if your watcher stopped, run: harness-ops watch"})
		}
		c := *l
		lease = &c
		return nil
	}); err != nil || lease == nil {
		return err
	}
	if job != nil {
		t.logTask("task.return", job, lease, job.Status, "the same session is back")
	} else {
		t.logScope("scope.return", scope, lease, "live", "the same session is back")
	}
	return nil
}
