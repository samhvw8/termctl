package harness

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/samhvw8/termctl/internal/term"
)

// Signal is one thing learned about a watched pane: a running task's worker (Task set), or a pane its
// owner started that no running task holds (Task "", the mark goes on the pane's record). Kind "dialog"
// carries the dialog on its screen; "clear" means its input line is back with no dialog, or the pane is
// gone. Status is the program's own reason from the terminal's status (the OSC 7501 msg) when it reported
// itself blocked; it rides along with a dialog and is never a dialog on its own.
type Signal struct {
	Task   string
	Lease  string // the lease of the pane, task or not
	Pane   string
	Kind   string
	Dialog *Dialog
	Status string
	At     float64 // when the screen was captured; 0 when unknown
	// Working: the program is working or blocked, by its own status where the terminal keeps one, else by
	// a busy pattern on its screen. A dialog is blocked whatever the status says.
	Working bool
	// ChildWorking: the harness's footer chrome strictly below the input box shows active child agents or
	// subagents (e.g. agy native swarm workers parked during SwarmWait). Suppresses stall notices without
	// blocking immediate message or notice delivery.
	ChildWorking bool
	// Idle: a calibrated harness, not working, no dialog, its input line read and empty. Only an idle look
	// counts toward a stall; any other look ends the idle stretch.
	Idle bool
	// Evidence says what the look was decided on, for a stall notice: "status=<state|none>,
	// screen=<busy|stale-busy|not-busy>, view=<changed|unchanged>". Never screen text: the owner reads it.
	Evidence string
	// Disagree: the terminal's status says the program is not working while its screen shows live work.
	Disagree bool
	// Tail is the last few lines above the input box of an idle look, for the watcher's own log only.
	Tail []string
}

// busyFresh is how long a busy line above the input box counts as work after the screen last changed. A
// live turn moves its timer or token count every second; a line left by a turn that died never moves.
const busyFresh = 60.0

// viewSeen is the last screen of a pane, by its stable view's hash, and when that view last changed.
type viewSeen struct {
	sum     [32]byte
	changed float64
}

// viewFresh reports whether the pane's stable view changed in the last busyFresh seconds. A pane seen for
// the first time counts as changed now. The record lives as long as the watcher process.
func (t *Tasks) viewFresh(pane string, prof *Profile, lines []string, at float64) bool {
	view := lines
	if prof.StableView != nil {
		view = prof.StableView(lines)
	}
	sum := sha256.Sum256([]byte(strings.Join(view, "\n")))
	t.viewMu.Lock()
	defer t.viewMu.Unlock()
	if t.views == nil {
		t.views = map[string]viewSeen{}
	}
	v, ok := t.views[pane]
	if !ok || v.sum != sum {
		v = viewSeen{sum: sum, changed: at}
		t.views[pane] = v
	}
	return at-v.changed < busyFresh
}

// lookEvidence names what a look was decided on (Signal.Evidence).
func lookEvidence(state string, footer, above, fresh, footerIdle bool) string {
	screen := "not-busy"
	switch {
	case footer || (!footerIdle && above && fresh):
		screen = "busy"
	case !footerIdle && above:
		screen = "stale-busy"
	}
	view := "unchanged"
	if fresh {
		view = "changed"
	}
	return "status=" + state + ", screen=" + screen + ", view=" + view
}

// lastLines returns the last n lines that are not blank.
func lastLines(lines []string, n int) []string {
	var out []string
	for i := len(lines) - 1; i >= 0 && len(out) < n; i-- {
		if strings.TrimSpace(lines[i]) != "" {
			out = append([]string{lines[i]}, out...)
		}
	}
	return out
}

// Source finds signals for the panes of leases. The screen source reads each worker's screen.
type Source interface {
	Signals(leases []*Lease) []Signal
}

const readWorkers = 8 // screens read at once

var (
	WatchInterval     = 3.0
	IdleWatchInterval = 30.0
	StatusEvery       = 1.0 // between screen rounds, a backend with a status source is asked this often
	blockedLook       = 0.5 // the status says blocked: look again this soon when the dialog was not drawn yet
	minGap            = 0.5 // the least pause between rounds, however long a round took
)

// worker is a watched live pane, resolved once per round: a running task's worker, or (task nil) a pane
// the owner started that no running task holds.
type worker struct {
	lease *Lease
	task  string // the running job the lease carries, "" for a pane no running task holds
	b     term.Backend
	p     *term.Pane
	prof  *Profile
}

// screenSource reads the dialog off each worker's screen, in parallel. A blocked program status (from a
// backend's StatusReader) is a hint to look again soon when no dialog is drawn yet, and its message goes
// into the notice; on its own it is never taken as a dialog.
type screenSource struct{ t *Tasks }

func (s screenSource) Signals(leases []*Lease) []Signal {
	ws := s.t.workers(leases)
	return s.t.read(ws, programStatuses(ws, nil))
}

// workers resolves the panes of launched tasks whose harness has a dialog reader. Panes are listed once
// per backend for the whole round.
func (t *Tasks) workers(leases []*Lease) []worker {
	memo := t.memo == nil
	if memo {
		t.startMemo()
		defer t.stopMemo()
	}
	var out []worker
	for _, l := range leases {
		if l == nil || l.Pane == "" || !l.Launched {
			continue
		}
		b, p, err := t.paneByID(l.Pane, l.Ref)
		if err != nil || p == nil {
			continue
		}
		prof := ForProcess(p.Process)
		if prof.ReadDialog == nil {
			continue
		}
		out = append(out, worker{lease: l, task: l.Job, b: b, p: p, prof: prof})
	}
	return out
}

// paneWorkers resolves the panes the owner started (spawn or task new) on its server that no running task
// holds, and whose harness has a dialog reader: a dialog there is marked on the pane's record. gone lists
// the recorded panes whose server answered without them that still carry a mark, so the mark can go.
func (t *Tasks) paneWorkers(d *Data, owner string, ref map[string]string) (out []worker, gone []*Lease) {
	memo := t.memo == nil
	if memo {
		t.startMemo()
		defer t.stopMemo()
	}
	byPane := map[string]*Lease{}
	var panes []string
	for _, l := range d.Leases {
		if l.State != "active" || l.Pane == "" || l.Owner != owner || l.Pane == owner || !sameServer(l.OwnerRef, ref) || paneHeld(d, l) {
			continue
		}
		if byPane[l.Pane] == nil {
			panes = append(panes, l.Pane)
		}
		if o := byPane[l.Pane]; o == nil || l.ID < o.ID {
			byPane[l.Pane] = l
		}
	}
	sort.Strings(panes)
	for _, id := range panes {
		l := byPane[id]
		b, p, err := t.paneByID(id, l.Ref)
		if err != nil { // unknown is not gone
			continue
		}
		if p == nil {
			if l.Dialog != nil {
				gone = append(gone, l)
			}
			continue
		}
		prof := ForProcess(p.Process)
		if prof.ReadDialog == nil && !(l.Scope != "" && prof.Calibrated && effectiveStallAfter(d, l) > 0) {
			continue
		}
		out = append(out, worker{lease: l, b: b, p: p, prof: prof})
	}
	return out, gone
}

// programStatuses asks each backend with a StatusReader once for the status of its workers' panes (tmux
// and Ghostty have none). A failed read keeps what was read, and its error goes to warn when given.
func programStatuses(ws []worker, warn func(error)) map[string]term.ProgramStatus {
	out := map[string]term.ProgramStatus{}
	groups := map[term.Backend][]*term.Pane{}
	var order []term.Backend
	for _, w := range ws {
		if _, ok := groups[w.b]; !ok {
			order = append(order, w.b)
		}
		groups[w.b] = append(groups[w.b], w.p)
	}
	for _, b := range order {
		r, ok := b.(term.StatusReader)
		if !ok {
			continue
		}
		st, err := r.ProgramStatuses(groups[b])
		if err != nil && warn != nil {
			warn(err)
		}
		for id, s := range st {
			out[id] = s
		}
	}
	return out
}

// parallel runs fn for each index, at most readWorkers at once.
func parallel(n int, fn func(i int)) {
	var wg sync.WaitGroup
	gate := make(chan struct{}, readWorkers)
	for i := 0; i < n; i++ {
		wg.Add(1)
		gate <- struct{}{}
		go func(i int) {
			defer wg.Done()
			defer func() { <-gate }()
			fn(i)
		}(i)
	}
	wg.Wait()
}

// read captures every worker's screen at once and reads its dialog. Workers whose status says blocked
// but whose screen shows no dialog yet get one more look after blockedLook.
func (t *Tasks) read(ws []worker, status map[string]term.ProgramStatus) []Signal {
	screens := make([][]string, len(ws))
	dialogs := make([]*Dialog, len(ws))
	ats := make([]float64, len(ws))
	look := func(i int) {
		ats[i] = t.clock().Now() // before the capture: an answer recorded after this time makes the read stale
		lines, err := ws[i].b.Capture(ws[i].p, screenLines(ws[i].p))
		if err != nil {
			return
		}
		screens[i], dialogs[i] = lines, readPaneDialog(ws[i].b, ws[i].p, ws[i].prof, lines)
	}
	parallel(len(ws), look)
	var again []int
	for i, w := range ws {
		if screens[i] != nil && dialogs[i] == nil && status[w.p.ID].Blocked() {
			again = append(again, i)
		}
	}
	if len(again) > 0 {
		t.clock().Sleep(blockedLook)
		parallel(len(again), func(k int) { look(again[k]) })
	}
	var out []Signal
	for i, w := range ws {
		// Working by the program's own status, or by its screen: a busy pattern the harness draws from the
		// input box down, or one above the box while the screen still changes. Both are read whatever the
		// status says: a status can be stale (2026-12-04: a 50-minute thinking step was told stalled).
		statusWorking, state := false, "none"
		if st, ok := status[w.p.ID]; ok && st.State != "" {
			statusWorking, state = st.State == "working" || st.Blocked(), st.State
		}
		var footer, above, fresh, footerIdle, childWorking bool
		if screens[i] != nil {
			footer, above = w.prof.busyParts(screens[i])
			footerIdle = !footer && w.prof.IsFooterIdle(screens[i])
			fresh = t.viewFresh(w.p.ID, w.prof, screens[i], ats[i])
			childWorking = w.prof.HasActiveChildren(screens[i])
		}
		if state == "working" && footerIdle {
			statusWorking = false
		}
		screenWorking := footer || (!footerIdle && above && fresh)
		working := statusWorking || screenWorking
		evidence := lookEvidence(state, footer, above, fresh, footerIdle)
		disagree := state != "none" && !statusWorking && screenWorking
		switch {
		case screens[i] == nil:
		case dialogs[i] != nil:
			sig := Signal{Task: w.task, Lease: w.lease.ID, Pane: w.p.ID, Kind: "dialog", Dialog: dialogs[i], At: ats[i],
				ChildWorking: childWorking}
			if st := status[w.p.ID]; st.Blocked() {
				sig.Status = st.Msg
			}
			out = append(out, sig)
		case w.prof.ReadInput(screens[i]) != nil:
			idle := w.prof.Calibrated && !working && *w.prof.ReadInput(screens[i]) == ""
			sig := Signal{Task: w.task, Lease: w.lease.ID, Pane: w.p.ID, Kind: "clear", At: ats[i], Working: working,
				ChildWorking: childWorking, Idle: idle, Evidence: evidence, Disagree: disagree}
			if idle {
				sig.Tail = lastLines(w.prof.StableView(screens[i]), 6)
			}
			out = append(out, sig)
		default: // no dialog and no input line: a turn in progress, or a screen this reader does not know
			out = append(out, Signal{Task: w.task, Lease: w.lease.ID, Pane: w.p.ID, Kind: "busy", At: ats[i], Working: working,
				ChildWorking: childWorking, Evidence: evidence, Disagree: disagree})
		}
	}
	return out
}

func (t *Tasks) sources() []Source { return []Source{screenSource{t}} }

func (t *Tasks) signals(leases []*Lease) []Signal {
	var out []Signal
	for _, s := range t.sources() {
		out = append(out, s.Signals(leases)...)
	}
	return out
}

// paneMemo keeps one pane list per backend server for the length of a watch round, so a round lists
// panes once per backend instead of once per task.
type paneMemo struct {
	mu    sync.Mutex
	lists map[string]*paneList
}

type paneList struct {
	b     term.Backend
	panes []*term.Pane
	err   error
}

func memoKey(paneID string, ref map[string]string) string {
	keys := make([]string, 0, len(ref))
	for k := range ref {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	b.WriteString(strings.SplitN(paneID, ":", 2)[0])
	for _, k := range keys {
		fmt.Fprintf(&b, "\x00%s=%s", k, ref[k])
	}
	return b.String()
}

func (t *Tasks) startMemo() { t.memo = &paneMemo{lists: map[string]*paneList{}} }
func (t *Tasks) stopMemo()  { t.memo = nil }

// listPanes lists the panes of the server a pane ID lives on, through the round's memo when one is on.
func (t *Tasks) listPanes(paneID string, ref map[string]string) (term.Backend, []*term.Pane, error) {
	m := t.memo
	key := memoKey(paneID, ref)
	if m != nil {
		m.mu.Lock()
		defer m.mu.Unlock()
		if l, ok := m.lists[key]; ok {
			return l.b, l.panes, l.err
		}
	}
	b, err := t.backendFor(paneID, ref)
	if err != nil {
		return nil, nil, err
	}
	panes, err := term.ListLive(b) // a server that does not answer is unknown, not a server with no panes
	if m != nil {
		m.lists[key] = &paneList{b, panes, err}
	}
	return b, panes, err
}

// dialogOnScreen: the task's worker still waits on dialog fp. A task that is no longer running (lost,
// exited, reported) or was closed waits on nothing, whatever mark it kept.
func dialogOnScreen(j *Job, l *Lease, fp string) bool {
	return j != nil && l != nil && j.Status == "running" && !j.Closed && l.Dialog != nil && l.Dialog.Fingerprint == fp
}

// paneDialogOnScreen: the lease still marks dialog fp on its pane, and no running task holds the pane (the
// mark is the task's then).
func paneDialogOnScreen(d *Data, l *Lease, fp string) bool {
	return l != nil && l.State == "active" && l.Dialog != nil && l.Dialog.Fingerprint == fp && !paneHeld(d, l)
}

// noticeOnScreen: the dialog a dialog notice is about is still marked on screen: on its lease, by its task
// while the task runs, else as the mark of the pane. A closed task's lease marks nothing.
func noticeOnScreen(d *Data, n *Notice) bool {
	l := d.Leases[n.Lease]
	if l == nil || l.State != "active" {
		return false
	}
	if paneHeld(d, l) {
		return dialogOnScreen(d.jobOf(l), l, n.Dialog)
	}
	return paneDialogOnScreen(d, l, n.Dialog)
}

// signalMarked: the dialog of a signal is already the mark of its task or pane.
func signalMarked(d *Data, s Signal) bool {
	if s.Task != "" {
		j := d.Jobs[s.Task]
		return dialogOnScreen(j, d.leaseOf(j), s.Dialog.Fingerprint)
	}
	return paneDialogOnScreen(d, d.Leases[s.Lease], s.Dialog.Fingerprint)
}

// paneName names a pane in a notice: its label, set by the owner at spawn, else its ID. Never its title,
// which the program in the pane sets.
func paneName(id, label string) string {
	if label != "" {
		return label
	}
	return id
}

func paneTag(d *Data, l *Lease) string {
	return SenderTag(l.Pane)
}

// paneNotice is the owner's notice of a dialog on a pane it started that no running task holds. The
// commands it suggests name the pane by its ID, which answer looks up on the server its record names.
func paneNotice(d *Data, l *Lease, s Signal) string {
	label, _, _ := paneInfo(d, l)
	name := l.Pane
	if label != "" {
		name += " (" + label + ")"
	}
	return fmt.Sprintf("pane %s %s", name, dialogLine(l.Pane, s.Dialog, s.Status))
}

func dialogTag(j *Job, l *Lease) string {
	return SenderTag(l.Pane)
}

// dialogNotice is the owner's notice of a dialog, with the harness's own reason when its terminal kept one.
func dialogNotice(j *Job, s Signal) string {
	return fmt.Sprintf("task %s (%s) %s", j.ID, j.Title, dialogLine(j.ID, s.Dialog, s.Status))
}

// apply records signals under the lock: a new dialog replaces the mark, "clear" drops it. With notify,
// a dialog the owner has not been told about gets a pending notice, once per dialog while it stays on screen.
// A signal read before the task's last answer is stale: it would bring the answered dialog back.
func (t *Tasks) apply(sigs []Signal, notify bool) error {
	if len(sigs) == 0 {
		return nil
	}
	now := t.clock().Now()
	// Look on a read first, as escalate does: a round whose signals change no mark, idle time or notice
	// writes nothing (a write is a lock and two syncs, every few seconds per watcher).
	d, err := t.Reg.Read()
	if err != nil {
		return err
	}
	if !t.applyWithLog(d, sigs, notify, now, nil) {
		return nil
	}
	var stallLines []string
	err = t.Reg.Update(func(d *Data) error {
		stallLines = nil
		t.applyWithLog(d, sigs, notify, now, &stallLines)
		return nil
	})
	if err == nil && t.stallSay != nil {
		for _, ln := range stallLines {
			t.stallSay(ln)
		}
	}
	return err
}

// applyOn is apply on d and reports whether d changed.
func (t *Tasks) applyOn(d *Data, sigs []Signal, notify bool, now float64) bool {
	var stallLines []string
	changed := t.applyWithLog(d, sigs, notify, now, &stallLines)
	if t.stallSay != nil {
		for _, ln := range stallLines {
			t.stallSay(ln)
		}
	}
	return changed
}

func (t *Tasks) applyWithLog(d *Data, sigs []Signal, notify bool, now float64, stallLines *[]string) bool {
	changed := false
	for _, s := range sigs {
		if s.Task == "" {
			if t.applyPane(d, s, notify, now, stallLines) {
				changed = true
			}
			continue
		}
		j := d.Jobs[s.Task]
		if j == nil || !open(j.Status) {
			continue
		}
		l := d.leaseOf(j)
		if s.At > 0 && s.At < l.AnsweredAt {
			continue
		}
		if notify && j.Status == "running" && !j.Closed {
			if t.trackIdle(d, l, s, now, stallLines) {
				changed = true
			}
		}
		switch s.Kind {
		case "clear":
			if l.Dialog != nil {
				l.Dialog = nil
				changed = true
			}
		case "dialog":
			if l.Dialog == nil || l.Dialog.Fingerprint != s.Dialog.Fingerprint {
				l.Dialog = &DialogMark{Fingerprint: s.Dialog.Fingerprint, Question: s.Dialog.Question, Since: now}
				changed = true
			}
			if notify && !l.Dialog.Notified {
				if d.enqueueNotice(&Notice{Lease: l.ID, Owner: l.Owner, OwnerRef: l.OwnerRef, Tag: dialogTag(j, l),
					Text: dialogNotice(j, s), Created: now, Kind: "dialog", Dialog: s.Dialog.Fingerprint}) {
					l.Dialog.Notified = true
					changed = true
				}
			}
		}
	}
	return changed
}

func trackIdle(d *Data, _ *Job, l *Lease, s Signal, now float64) bool {
	return trackLeaseIdle(d, l, s, now)
}

// trackIdle is trackLeaseIdle that collects a new stall for the watcher's log, with the lines above the
// input box that the owner's notice leaves out (screen text is untrusted: it stays in the log).
func (t *Tasks) trackIdle(d *Data, l *Lease, s Signal, now float64, stallLines *[]string) bool {
	had := l.Stall != nil
	changed := trackLeaseIdle(d, l, s, now)
	if !had && l.Stall != nil && stallLines != nil {
		*stallLines = append(*stallLines, fmt.Sprintf("stall %s (%s): %s", l.ID, l.Pane, s.Evidence))
		for _, ln := range s.Tail {
			*stallLines = append(*stallLines, "  | "+ln)
		}
	}
	return changed
}

// trackLeaseIdle times a running task or stalled-enabled scope's idle stretch from the watcher's own screen
// reads (no extra backend call). A look that is not idle ends the stretch and its stall mark. Once the
// worker has looked idle for effectiveStallAfter, counted from the later of the stretch's start and its
// last progress, the lease gets a stall mark and its owner one notice (kind "stall"); the mark keeps a
// second one from going out in the same stretch.
func trackLeaseIdle(d *Data, l *Lease, s Signal, now float64) bool {
	threshold := effectiveStallAfter(d, l)
	if threshold <= 0 {
		return false
	}
	if !s.Idle {
		if l.IdleSince != 0 || l.Stall != nil {
			l.IdleSince, l.Stall = 0, nil
			return true
		}
		return false
	}
	// A lead that waits on a working sub-task is not stalled (2026-11-19: a lead flagged twice while its
	// worker built). Its idle stretch starts again once no sub-task works. A sub-task that is stalled itself
	// does not cover for it: then the lead's notice names it.
	working, stalled := childWork(d, l.ID)
	if working || s.ChildWorking {
		if l.IdleSince != 0 || l.Stall != nil {
			l.IdleSince, l.Stall = 0, nil
			return true
		}
		return false
	}
	if l.IdleSince == 0 {
		v := now
		if s.At > 0 {
			v = s.At
		}
		l.IdleSince = v
		return v != 0
	}
	since := l.IdleSince
	if l.Progress != nil && l.Progress.At > since {
		since = l.Progress.At
	}
	if l.Stall != nil || now-since < threshold {
		return false
	}
	l.Stall = &StallMark{At: now}
	dur := fmt.Sprintf("%d min", int(threshold/60))
	if threshold < 60 {
		dur = fmt.Sprintf("%ds", int(threshold))
	}
	why := "" // what the last look was decided on, so a false stall shows its cause
	if s.Evidence != "" {
		why = " (evidence: " + s.Evidence + ")"
	}
	var text string
	if j := d.jobOf(l); j != nil {
		text = fmt.Sprintf("task %s (%s) looks stalled: idle for %s without task done or progress%s. read it: harness-ops read %s",
			j.ID, j.Title, dur, why, j.ID)
	} else if sc := d.Scopes[l.Scope]; sc != nil {
		text = fmt.Sprintf("scope %s (%s) looks stalled: idle for %s without report%s. read it: harness-ops read %s",
			sc.Name, sc.ID, dur, why, l.Pane)
	} else {
		text = fmt.Sprintf("pane %s looks stalled: idle for %s without report%s. read it: harness-ops read %s",
			l.Pane, dur, why, l.Pane)
	}
	if len(stalled) > 0 {
		text += "; its sub-tasks look stalled too: " + strings.Join(stalled, ", ")
	}
	d.enqueueNotice(&Notice{Lease: l.ID, Owner: l.Owner, OwnerRef: l.OwnerRef, Tag: leaseTag(d, l), Kind: "stall", Created: now, Text: text})
	return true
}

// childWork: whether a running, not closed sub-task of the lead's lease is not marked stalled (so the lead
// waits on it), and the IDs of the running sub-tasks that are.
func childWork(d *Data, parentLease string) (working bool, stalled []string) {
	for _, c := range d.Leases {
		j := d.jobOf(c)
		if c.Parent != parentLease || j == nil || j.Status != "running" || j.Closed || d.silentLease(c) {
			continue
		}
		if c.Stall != nil {
			stalled = append(stalled, j.ID)
		} else {
			working = true
		}
	}
	sort.Strings(stalled)
	return working, stalled
}

// applyPane records a signal of a pane no running task holds on the pane's lease, as apply does on a task.
func (t *Tasks) applyPane(d *Data, s Signal, notify bool, now float64, stallLines *[]string) bool {
	l := d.Leases[s.Lease]
	if l == nil || l.State != "active" || paneHeld(d, l) || (s.At > 0 && s.At < l.AnsweredAt) {
		return false
	}
	changed := false
	if notify && effectiveStallAfter(d, l) > 0 {
		if t.trackIdle(d, l, s, now, stallLines) {
			changed = true
		}
	}
	switch s.Kind {
	case "clear":
		if l.Dialog != nil {
			l.Dialog = nil
			changed = true
		}
	case "dialog":
		if l.Dialog == nil || l.Dialog.Fingerprint != s.Dialog.Fingerprint {
			l.Dialog = &DialogMark{Fingerprint: s.Dialog.Fingerprint, Question: s.Dialog.Question, Since: now}
			changed = true
		}
		if notify && !l.Dialog.Notified {
			l.Dialog.Notified = true
			ref := l.OwnerRef
			if ref == nil { // a lease from before owner_ref: the watcher serves its owner on its own server
				ref = t.SenderRef
			}
			tag, text := paneTag(d, l), paneNotice(d, l, s)
			if l.Scope != "" {
				sc := d.Scopes[l.Scope]
				tag, text = scopeTag(sc, l), scopeDialogNotice(sc, l, s)
			}
			d.enqueueNotice(&Notice{Lease: l.ID, Owner: l.Owner, OwnerRef: ref, Tag: tag,
				Text: text, Created: now, Kind: "dialog", Dialog: s.Dialog.Fingerprint})
			changed = true
		}
	}
	return changed
}

// runningLeases lists the leases of the owner's running tasks. Only these can show a live dialog: a ready,
// failed or blocked worker has reported, and task send makes it running again.
func runningLeases(d *Data, owner string, ref map[string]string) (running []*Lease) {
	for _, j := range d.Jobs {
		l := d.leaseOf(j)
		if l.Owner == owner && sameServer(l.OwnerRef, ref) && !j.Closed && j.Status == "running" {
			running = append(running, l)
		}
	}
	return running
}

// holdsNotice reports whether a notice for the owner is still waiting to be delivered.
func holdsNotice(d *Data, owner string, ref map[string]string) bool {
	for _, n := range d.Notices {
		if n.Owner == owner && sameServer(n.OwnerRef, ref) {
			return true
		}
	}
	return false
}

// ErrWatching means another watcher already serves this owner.
var ErrWatching = errors.New("a watcher already runs for this owner")

// ErrRestart means WatchOpts.Restart asked the watcher to stop so its process can start again: its
// executable changed. The lock is released when Watch returns it.
var ErrRestart = errors.New("the watcher's executable changed")

func (t *Tasks) watchPathsFor(owner string, ref map[string]string) (lock, log string) {
	name := owner
	if k := serverKey(ref); k != "" {
		name += "@" + k
	}
	name = unsafeName.ReplaceAllString(name, "_")
	dir := filepath.Join(t.Reg.Root, "watch")
	return filepath.Join(dir, name+".lock"), filepath.Join(dir, name+".log")
}

// watchPaths are keyed by the owner pane and its server: the same pane ID on another server is another owner.
func (t *Tasks) watchPaths(owner string) (lock, log string) {
	return t.watchPathsFor(owner, t.SenderRef)
}

// WatchLog is where a detached watcher writes, in the state directory.
func (t *Tasks) WatchLog(owner string) string {
	_, log := t.watchPaths(owner)
	return log
}

const (
	logMax  = 1 << 20   // a watcher log over this is cut when a watcher takes the owner's lock
	logKeep = 256 << 10 // to its last lines that fit this
)

// trimLog cuts a watcher log over logMax to its last whole lines within logKeep, in place: it copies the
// tail, truncates the file and writes the tail back. Watchers write their log with O_APPEND, so one that
// has it open goes on at the new end; a rename left such a watcher writing into the unlinked old file
// (round-5 review D3). Only the watcher that holds the owner's lock cuts it. A line written between the
// read and the truncate is lost.
func trimLog(path string) error {
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || st.Size() <= logMax {
		return err
	}
	tail := make([]byte, logKeep)
	n, err := f.ReadAt(tail, st.Size()-logKeep)
	if err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	tail = tail[:n]
	if i := bytes.IndexByte(tail, '\n'); i >= 0 {
		tail = tail[i+1:]
	}
	if err := f.Truncate(0); err != nil {
		return err
	}
	if _, err := f.WriteAt(tail, 0); err != nil {
		return err
	}
	return f.Close()
}

func (t *Tasks) lockWatcherAt(path string) (*os.File, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, term.BackendErr("watch: %v", err)
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return nil, term.BackendErr("watch: %v", err)
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, ErrWatching
		}
		return nil, term.BackendErr("watch lock: %v", err)
	}
	return f, nil
}

// lockWatcher takes the owner's watcher lock without waiting. It holds while the returned file is open.
func (t *Tasks) lockWatcher(owner string) (*os.File, error) {
	path, _ := t.watchPathsFor(owner, t.SenderRef)
	return t.lockWatcherAt(path)
}

func (t *Tasks) watchLockInfo(owner string, ref map[string]string) (pid int, canWake bool) {
	path, _ := t.watchPathsFor(owner, ref)
	f, err := t.lockWatcherAt(path)
	if err == nil {
		f.Close()
		return 0, false
	}
	if !errors.Is(err, ErrWatching) {
		return 0, false
	}
	data, _ := os.ReadFile(path)
	fields := strings.Fields(string(data))
	if len(fields) == 0 {
		return -1, false
	}
	pid, _ = strconv.Atoi(fields[0])
	if pid == 0 {
		pid = -1
	}
	return pid, len(fields) >= 2 && fields[1] == "wake"
}

// WatchingFor reports the pid of the watcher that serves owner on ref, or 0 when none runs.
func (t *Tasks) WatchingFor(owner string, ref map[string]string) int {
	pid, _ := t.watchLockInfo(owner, ref)
	return pid
}

// Watching reports the pid of the watcher that serves owner, or 0 when none runs.
func (t *Tasks) Watching(owner string) int {
	return t.WatchingFor(owner, t.SenderRef)
}

// WatchingWakeable reports whether a watcher with SIGUSR1 support ("wake" token) serves owner on ref.
func (t *Tasks) WatchingWakeable(owner string, ref map[string]string) bool {
	pid, canWake := t.watchLockInfo(owner, ref)
	return pid > 0 && canWake
}

// WakeWatcherFor signals owner's watcher on ref with SIGUSR1 if running and its lock advertises "wake".
func (t *Tasks) WakeWatcherFor(owner string, ref map[string]string) bool {
	pid, canWake := t.watchLockInfo(owner, ref)
	if pid <= 0 || !canWake {
		return false
	}
	return syscall.Kill(pid, syscall.SIGUSR1) == nil
}

// WakeWatcher asks the watcher that serves owner, if one runs and supports SIGUSR1 ("wake" token in its
// lock file), to start its next round now. A v0.10.x watcher has no handler for SIGUSR1 and dies by
// default, so watchers without the "wake" token are never signaled. It reports whether a signal was sent.
func (t *Tasks) WakeWatcher(owner string) bool {
	return t.WakeWatcherFor(owner, t.SenderRef)
}

func writeWatchLock(lock *os.File, canWake bool) {
	mark := strconv.Itoa(os.Getpid())
	if canWake {
		mark += " wake"
	}
	lock.Truncate(0)
	lock.WriteAt([]byte(mark+"\n"), 0)
}

// WatchOpts are options of Watch. Rounds stops after that many screen rounds (tests); 0 runs until no
// task is open. StatusEvery is how often, between rounds, backends with a status source are asked
// (0: the default; negative: never). Restart, checked each round, makes Watch return ErrRestart.
type WatchOpts struct {
	Interval    float64
	StatusEvery float64
	Rounds      int
	Log         func(string)
	Restart     func() bool
	// Wake, when set, ends the wait between two rounds at once (harness-ops watch: SIGUSR1, see WakeWatcher).
	Wake <-chan struct{}
}

// Watch polls the owner's running workers, tells the owner of each new dialog through the pending path
// (draft-safe, claimed under the lock), and delivers held-back results. Every Interval (start to start) it reads every
// worker's screen (in parallel, panes listed once per backend). In between, every StatusEvery, it asks
// backends with a status source for their workers' program status, and a worker that turned blocked
// gets its screen read at once. It returns when the owner pane is gone, or when the owner has no running
// task and no notice waiting to be delivered; with ErrWatching when another watcher serves the owner, or
// with ErrRestart.
func (t *Tasks) Watch(o WatchOpts) error {
	owner, err := t.owner()
	if err != nil {
		return err
	}
	if o.Interval <= 0 {
		o.Interval = WatchInterval
	}
	if o.StatusEvery == 0 {
		o.StatusEvery = StatusEvery
	}
	say := o.Log
	if say == nil {
		say = func(string) {}
	}
	lock, err := t.lockWatcher(owner.ID)
	if err != nil {
		return err
	}
	defer func() { lock.Close() }() // the lock in hand when Watch returns: it is taken again below
	writeWatchLock(lock, o.Wake != nil)
	if err := trimLog(t.WatchLog(owner.ID)); err != nil { // under the lock: no other watcher of this owner runs
		say("could not cut this log: " + err.Error())
	}
	say(fmt.Sprintf("watching the tasks of %s (pid %d)", owner.Address(), os.Getpid()))
	if note := uncalibratedLead(owner); note != "" {
		say(note)
	}
	w := &watchState{t: t, owner: owner.ID, say: say, seen: map[string]term.ProgramStatus{}, wake: o.Wake,
		streams: map[string]*statusStream{}, kick: make(chan struct{}, 1)}
	defer w.closeStreams()
	for round := 1; ; round++ {
		start := t.clock().Now()
		if o.Restart != nil && o.Restart() {
			say("the executable changed; restarting")
			return ErrRestart
		}
		if _, err := os.Stat(t.Reg.Path); errors.Is(err, os.ErrNotExist) {
			say("the registry is gone; stopping")
			return nil
		}
		t.startMemo()
		if err := t.Reconcile(); err != nil {
			say("reconcile: " + err.Error())
		}
		t.closeDeferred(owner.ID, say)
		if err := t.escalate(owner.ID); err != nil {
			say("escalate: " + err.Error())
		}
		d, err := t.Reg.Read()
		if err != nil {
			t.stopMemo()
			return err
		}
		if _, p, err := t.paneByID(owner.ID, t.SenderRef); err == nil && p == nil {
			// A deferred job outlives its owner: stay while one runs (its dialogs are denied) or one that
			// reported ok still has its pane open, and only then.
			if !deferredLeft(d, owner.ID, t.SenderRef) {
				t.stopMemo()
				say("the owner pane is gone; stopping")
				return nil
			}
			if !w.ownerGone {
				w.ownerGone = true
				say("the owner pane is gone; staying for its deferred tasks")
			}
		}
		running := runningLeases(d, owner.ID, t.SenderRef)
		panes, gone := t.paneWorkers(d, owner.ID, t.SenderRef)
		idle := len(running) == 0 && len(panes) == 0 && len(gone) == 0 && !t.keepOn(d, owner.ID)
		atWork := false
		if !idle {
			w.ws = append(t.workers(running), panes...)
			w.tendStreams(w.ws)
			status := w.statuses(w.ws)
			w.remember(status)
			sigs := t.read(w.ws, status)
			for _, l := range gone {
				sigs = append(sigs, Signal{Lease: l.ID, Pane: l.Pane, Kind: "clear"})
			}
			w.handle(d, sigs)
			atWork = panesAtWork(sigs)
			if atWork { // also while tasks run: a member at work beside them must not stop the watcher with the last task
				w.quiet, w.worked = 0, true
			}
			if len(running) == 0 {
				if dNow, rerr := t.Reg.Read(); rerr == nil {
					d = dNow
				}
				idle = w.quietRound(atWork || activeWork(d, owner.ID, t.SenderRef, t.clock().Now())) && !hasActiveScope(d, owner.ID, t.SenderRef)
			}
		}
		t.stopMemo()
		if idle {
			// Work given after the read above (a task new, task send, attach, or a msg to one of the owner's panes)
			// found this lock held, so it started no watcher. Look again once the lock is free, and serve
			// what came, unless a new watcher took the lock first.
			lock.Close()
			if !t.keepOn(nil, owner.ID) {
				say("no running task and no held notice left, and no pane of yours at work; stopping")
				return nil
			}
			if lock, err = t.lockWatcher(owner.ID); err != nil {
				if errors.Is(err, ErrWatching) {
					say("work came while stopping, and another watcher serves it; stopping")
					return nil
				}
				return err
			}
			writeWatchLock(lock, o.Wake != nil)
			say("work came while stopping; watching again")
			w.quiet = 0
			continue
		}
		if o.Rounds > 0 && round >= o.Rounds {
			return nil
		}
		interval, statusEvery := o.Interval, o.StatusEvery
		if dNow, rerr := t.Reg.Read(); rerr == nil {
			d = dNow
		}
		fast := activeWork(d, owner.ID, t.SenderRef, t.clock().Now()) || atWork || (w.worked && w.quiet < quietRounds)
		if !fast && hasActiveScope(d, owner.ID, t.SenderRef) {
			interval = max(o.Interval, IdleWatchInterval)
			statusEvery = -1
		}
		// Rounds start every Interval: the time a round took (lists, reads, notices) is not added on top.
		waitFor := max(interval-(t.clock().Now()-start), minGap)
		if dueAt, ok := t.nextBatchDue(d, owner.ID, t.SenderRef); ok {
			if now := t.clock().Now(); dueAt > now {
				waitFor = min(waitFor, max(dueAt-now, minGap))
			}
		}
		w.between(waitFor, statusEvery)
	}
}

func hasRunningDescendantJob(d *Data, lid string) bool {
	for _, g := range leaseDescendants(d, lid) {
		if isRunningJob(d, g) {
			return true
		}
	}
	return false
}

func hasActiveScope(d *Data, owner string, ref map[string]string) bool {
	for _, l := range d.Leases {
		if l.State == "active" && l.Scope != "" && l.Owner == owner && sameServer(l.OwnerRef, ref) {
			return true
		}
	}
	return false
}

func activeWork(d *Data, owner string, ref map[string]string, now float64) bool {
	if len(runningLeases(d, owner, ref)) > 0 || holdsNotice(d, owner, ref) || deferredLeft(d, owner, ref) {
		return true
	}
	for _, l := range d.Leases {
		if l.State == "active" && l.Owner == owner && l.Pane != owner && sameServer(l.OwnerRef, ref) {
			if (l.Worked > 0 && now-l.Worked < workGrace) || l.Dialog != nil || hasRunningDescendantJob(d, l.ID) {
				return true
			}
		}
	}
	return false
}

// keepOn: work the watcher must stay for whatever the screens show: activeWork (a running task, a notice
// waiting for the owner, work given less than workGrace ago, an open dialog, a running descendant job) OR
// an active Scope lease (watched at 30 s slow-idle cadence when idle). d nil reads the registry; a read that
// fails keeps the watcher on.
func (t *Tasks) keepOn(d *Data, owner string) bool {
	if d == nil {
		var err error
		if d, err = t.Reg.Read(); err != nil {
			return true
		}
	}
	return activeWork(d, owner, t.SenderRef, t.clock().Now()) || hasActiveScope(d, owner, t.SenderRef)
}

// workGrace is how long a pane given work counts as working: a harness takes a moment to show it is busy.
var workGrace = 15.0

// quietRounds is how many rounds in a row the owner's panes must look idle, once one was seen at work,
// before the watcher stops: one idle look can fall between two steps of a turn.
const quietRounds = 3

// panesAtWork: a pane of the owner's that no running task holds is working or blocked: by its program
// status where the terminal keeps one, else by its screen (a busy pattern), and always with a dialog on it.
func panesAtWork(sigs []Signal) bool {
	for _, s := range sigs {
		if s.Task == "" && (s.Kind == "dialog" || s.Working) {
			return true
		}
	}
	return false
}

// quietRound counts a round with no running task and says whether the watcher may stop: nothing keeps it
// on (busy: a pane at work, a held notice, work given less than workGrace ago), and, once a pane was seen
// at work, quietRounds such rounds have passed in a row.
func (w *watchState) quietRound(busy bool) bool {
	if busy {
		w.quiet, w.worked = 0, true
		return false
	}
	w.quiet++
	return !w.worked || w.quiet >= quietRounds
}

// watchState is what a watcher keeps between rounds: the workers of the last round and the status each
// had, so that a status poll can tell which worker turned blocked.
type watchState struct {
	t         *Tasks
	owner     string
	say       func(string)
	ws        []worker
	seen      map[string]term.ProgramStatus
	lastErr   string
	disagree  map[string]bool // by pane: the last look's status and screen disagreed; logged once per stretch
	quiet     int             // rounds in a row with no running task and no pane at work
	worked    bool            // a pane of the owner's was seen at work since the watcher started
	ownerGone bool            // said once: the owner pane is gone, the watcher stays for deferred tasks
	wake      <-chan struct{}
	streams   map[string]*statusStream // by streamKey: pushed status, kept across rounds
	kick      chan struct{}            // a stream reported a blocked pane
}

// napEnd says why a wait ended.
type napEnd int

const (
	napTime napEnd = iota // the time passed
	napWake               // a wake (WatchOpts.Wake): start a round now
	napKick               // a status stream reported a blocked pane
)

// nap sleeps s seconds, and reports false when a wake (WatchOpts.Wake) cut it short. Only the real clock
// can be cut short; with another clock a wake already sent ends the wait before it starts.
func (w *watchState) nap(s float64) bool { return w.wait(s, nil) != napWake }

// wait sleeps s seconds, cut short by a wake or by a send on kick (nil: none). Only the real clock
// can be cut short while it waits; with another clock a wake or kick already sent ends the wait
// before it starts, and a kick is taken before a wake.
func (w *watchState) wait(s float64, kick <-chan struct{}) napEnd {
	select {
	case <-kick:
		return napKick
	default:
	}
	select {
	case <-w.wake:
		return napWake
	default:
	}
	if _, real := w.t.clock().(RealClock); !real || (w.wake == nil && kick == nil) {
		w.t.clock().Sleep(s)
		return napTime
	}
	timer := time.NewTimer(time.Duration(s * float64(time.Second)))
	defer timer.Stop()
	select {
	case <-w.wake:
		return napWake
	case <-kick:
		return napKick
	case <-timer.C:
		return napTime
	}
}

// statusErr logs a failed status read once, until a different one comes: the read repeats every second.
func (w *watchState) statusErr(err error) {
	if msg := err.Error(); msg != w.lastErr {
		w.lastErr = msg
		w.say("status: " + msg)
	}
}

func (w *watchState) remember(status map[string]term.ProgramStatus) {
	for _, x := range w.ws {
		w.seen[x.p.ID] = status[x.p.ID]
	}
}

// handle logs new dialogs, records the signals and delivers what is pending.
func (w *watchState) handle(d *Data, sigs []Signal) {
	for _, s := range sigs {
		if s.Kind == "dialog" && !signalMarked(d, s) {
			what := "task " + s.Task
			if s.Task == "" {
				what = "pane " + s.Pane
			}
			w.say(fmt.Sprintf("%s: dialog %s: %s", what, s.Dialog.Fingerprint, s.Dialog.Question))
		}
	}
	for _, s := range sigs {
		if s.Disagree && !w.disagree[s.Pane] {
			w.say(fmt.Sprintf("pane %s: the status says not working, the screen shows work (%s)", s.Pane, s.Evidence))
		}
		if w.disagree == nil {
			w.disagree = map[string]bool{}
		}
		w.disagree[s.Pane] = s.Disagree
	}
	w.t.stallSay = w.say
	err := w.t.apply(sigs, true)
	w.t.stallSay = nil
	if err != nil {
		w.say("record: " + err.Error())
	}
	w.t.denyDeferred(sigs, w.say)
	if n, err := w.t.FlushOwner(w.owner, w.t.SenderRef); err != nil {
		w.say("deliver: " + err.Error())
	} else if n > 0 {
		w.say(fmt.Sprintf("delivered %d notice(s)", n))
	}
}

// between waits out the interval. Workers on a backend whose status read is free (term.FreeStatus) are
// asked for their status every statusEvery, on a deadline of its own that kicks do not move; workers whose status a stream pushes (term.StatusStreamer)
// are looked at when it reports a blocked pane, at once, whatever statusEvery says. A worker that turned
// blocked (or blocked with a new message) has its screen read at once: the status is a hint, the
// screen decides.
func (w *watchState) between(interval, statusEvery float64) {
	clock := w.t.clock()
	pushed := w.pushed(w.ws)
	var polled []worker
	for _, x := range w.ws {
		if slicesHas(pushed, x) {
			continue
		}
		_, reads := x.b.(term.StatusReader)
		if f, ok := x.b.(term.FreeStatus); reads && ok && f.StatusIsFree() {
			polled = append(polled, x)
		}
	}
	poll := statusEvery > 0 && len(polled) > 0 && statusEvery < interval
	if !poll && len(pushed) == 0 {
		w.nap(interval)
		return
	}
	var kick <-chan struct{}
	if len(pushed) > 0 {
		kick = w.kick
	}
	end := clock.Now() + interval // a deadline: time spent reading and announcing between polls counts too
	nextPoll := clock.Now() + statusEvery
	for {
		now := clock.Now()
		left := end - now
		if left <= 0 {
			return
		}
		step := left
		if poll {
			step = max(0, min(step, nextPoll-now))
		}
		switch w.wait(step, kick) {
		case napWake:
			return
		case napKick:
			// a stream that kicks often must not hold off the polls: they keep their own deadline
			w.lookTurned(pushed, w.streamed(pushed))
		}
		if clock.Now() >= end {
			return
		}
		if poll && clock.Now() >= nextPoll {
			w.lookTurned(polled, programStatuses(polled, w.statusErr))
			nextPoll = clock.Now() + statusEvery
		}
	}
}

func slicesHas(ws []worker, x worker) bool {
	for _, y := range ws {
		if y.p == x.p && y.b == x.b {
			return true
		}
	}
	return false
}

// lookTurned reads the screens of the workers whose status turned blocked since it was last seen.
func (w *watchState) lookTurned(ws []worker, status map[string]term.ProgramStatus) {
	var turned []worker
	for _, x := range ws {
		now, before := status[x.p.ID], w.seen[x.p.ID]
		if now.Blocked() && (!before.Blocked() || now.Msg != before.Msg) {
			turned = append(turned, x)
		}
		w.seen[x.p.ID] = now
	}
	if len(turned) == 0 {
		return
	}
	d, err := w.t.Reg.Read()
	if err != nil {
		return
	}
	w.handle(d, w.t.read(turned, status))
}
