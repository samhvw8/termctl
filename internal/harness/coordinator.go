package harness

import (
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/samhvw8/termctl/internal/term"
)

// CoordinatorOpts configures CoordinatorOn.
type CoordinatorOpts struct {
	Name    string
	Lead    *bool
	Auto    bool
	Parent  *string
	Note    string
	Context string
	Project string
}

// DefaultCoordinatorNote returns the conventional agent-note path for a project's meta-coordinator.
func DefaultCoordinatorNote(project string) string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" || project == "" {
		return ""
	}
	slug := ProjectSlug(project)
	if slug == "" {
		return ""
	}
	return filepath.Join(home, ".local", "state", "agent-ops", "agents", slug, "meta-coordinator.md")
}

func defaultCoordinatorName(project string) string {
	project = strings.TrimSpace(project)
	if project == "" {
		return ""
	}
	base := filepath.Base(project)
	if base == "" || base == "." || base == "/" {
		return ""
	}
	return base
}

func validateCoordinatorParent(coords map[string]*Coordinator, paneID, parent string) error {
	if parent == "" {
		return nil
	}
	if parent == paneID {
		return term.UsageErr("coordinator parent cycle: %s cannot be its own parent", paneID)
	}
	visited := map[string]bool{paneID: true}
	cur := parent
	for cur != "" {
		if visited[cur] {
			return term.UsageErr("coordinator parent cycle: %s -> %s", paneID, parent)
		}
		visited[cur] = true
		next := coords[cur]
		if next == nil {
			break
		}
		cur = strings.TrimSpace(next.Parent)
	}
	return nil
}

func sortCoordinators(list []*Coordinator) {
	sort.Slice(list, func(i, j int) bool {
		if list[i].Lead != list[j].Lead {
			return list[i].Lead
		}
		iRoot := strings.TrimSpace(list[i].Parent) == ""
		jRoot := strings.TrimSpace(list[j].Parent) == ""
		if iRoot != jRoot {
			return iRoot
		}
		if list[i].Started != list[j].Started {
			return list[i].Started < list[j].Started
		}
		return list[i].Pane < list[j].Pane
	})
}

func clearCoordinatorParent(coords map[string]*Coordinator, paneID string) {
	for _, other := range coords {
		if other != nil && other.Parent == paneID {
			other.Parent = ""
		}
	}
}

func applyCoordinatorUpdate(d *Data, paneID string, ref map[string]string, opts CoordinatorOpts, now float64) (*Coordinator, bool, error) {
	if d.Coordinators == nil {
		d.Coordinators = map[string]*Coordinator{}
	}
	if opts.Lead != nil && *opts.Lead && opts.Parent != nil && strings.TrimSpace(*opts.Parent) != "" {
		return nil, false, term.UsageErr("lead coordinator cannot have a parent")
	}

	prev := d.Coordinators[paneID]
	if prev != nil && len(prev.Ref) > 0 && len(ref) > 0 && !sameServer(prev.Ref, ref) {
		prev = nil
	}
	wasActive := prev != nil
	started := now
	var unknown Unknown
	var mergedRef map[string]string
	proj := strings.TrimSpace(opts.Project)
	note := strings.TrimSpace(opts.Note)
	name := strings.TrimSpace(opts.Name)
	ctx := strings.TrimSpace(opts.Context)
	lead := false
	auto := false
	parent := ""

	if prev != nil {
		if prev.Started > 0 {
			started = prev.Started
		}
		if len(prev.Unknown) > 0 {
			unknown = make(Unknown, len(prev.Unknown))
			for k, v := range prev.Unknown {
				unknown[k] = v
			}
		}
		mergedRef = copyRef(prev.Ref)
		if proj == "" {
			proj = prev.Project
		}
		if note == "" {
			note = prev.Note
		}
		if name == "" {
			name = prev.Name
		}
		if ctx == "" {
			ctx = prev.Context
		}
		lead = prev.Lead
		auto = prev.Auto
		parent = strings.TrimSpace(prev.Parent)
	}
	if opts.Auto {
		auto = prev == nil || prev.Auto
	} else {
		auto = false
	}
	if len(ref) > 0 {
		mergedRef = copyRef(ref)
	}
	if opts.Lead != nil {
		lead = *opts.Lead
	}
	if opts.Parent != nil {
		parent = strings.TrimSpace(*opts.Parent)
	}
	if lead {
		parent = ""
	} else if parent != "" {
		if err := validateCoordinatorParent(d.Coordinators, paneID, parent); err != nil {
			return nil, wasActive, err
		}
	}
	if name == "" {
		name = defaultCoordinatorName(proj)
	}
	if note == "" && proj != "" && !auto {
		note = DefaultCoordinatorNote(proj)
	}
	if lead {
		for id, other := range d.Coordinators {
			if id != paneID && other != nil && other.Lead {
				other.Lead = false
			}
		}
	}
	c := &Coordinator{
		Pane:    paneID,
		Ref:     mergedRef,
		Name:    name,
		Lead:    lead,
		Auto:    auto,
		Parent:  parent,
		Project: proj,
		Note:    note,
		Context: ctx,
		Started: started,
		Unknown: unknown,
	}
	d.Coordinators[paneID] = c
	delete(d.Leads, paneID)
	cp := *c
	cp.Ref = copyRef(c.Ref)
	return &cp, wasActive, nil
}

// CoordinatorOn registers the caller pane as an active meta-coordinator. It preserves Started when
// re-run on the same pane so toggling is idempotent.
func (t *Tasks) CoordinatorOn(opts CoordinatorOpts) (*Coordinator, error) {
	me, err := t.owner()
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(opts.Project) == "" {
		opts.Project = ProjectOf(me)
	}
	ref := copyRef(t.callerRef())
	now := t.clock().Now()
	var saved *Coordinator
	if err := t.Reg.Update(func(d *Data) error {
		c, _, err := applyCoordinatorUpdate(d, me.ID, ref, opts, now)
		if err != nil {
			return err
		}
		saved = c
		return nil
	}); err != nil {
		return nil, err
	}
	t.journal().Record(Entry{
		Event:   "coordinator.on",
		Project: saved.Project,
		From:    me.ID,
		Harness: HarnessName(me),
		Text:    saved.Note,
	})
	return saved, nil
}

// CoordinatorOff removes the caller pane from the active coordinators table and clears any child
// coordinators that pointed to it as their parent.
func (t *Tasks) CoordinatorOff() (bool, error) {
	me, err := t.owner()
	if err != nil {
		return false, err
	}
	project := ProjectOf(me)
	wasActive := false
	if err := t.Reg.Update(func(d *Data) error {
		if prev := d.Coordinators[me.ID]; prev != nil {
			wasActive = true
			if prev.Project != "" {
				project = prev.Project
			}
			delete(d.Coordinators, me.ID)
			clearCoordinatorParent(d.Coordinators, me.ID)
		}
		if prev := d.Leads[me.ID]; prev != nil {
			wasActive = true
			if prev.Project != "" {
				project = prev.Project
			}
			delete(d.Leads, me.ID)
		}
		return nil
	}); err != nil {
		return false, err
	}
	if wasActive {
		t.journal().Record(Entry{
			Event:   "coordinator.off",
			Project: project,
			From:    me.ID,
			Harness: HarnessName(me),
		})
	}
	return wasActive, nil
}

// CoordinatorStatus returns active coordinator records: all of them when all is true, or only the
// caller pane's record otherwise.
func (t *Tasks) CoordinatorStatus(all bool) ([]*Coordinator, error) {
	d, err := t.Reg.Read()
	if err != nil {
		return nil, err
	}
	if all {
		out := make([]*Coordinator, 0, len(d.Coordinators))
		for _, c := range d.Coordinators {
			if c != nil {
				out = append(out, c)
			}
		}
		sortCoordinators(out)
		return out, nil
	}
	paneID := ""
	if t.Sender != nil {
		paneID = t.Sender.ID
	} else {
		paneID = term.EnvPaneID(os.Getenv)
	}
	if paneID == "" {
		return nil, nil
	}
	if c := d.Coordinators[paneID]; c != nil {
		if t.Backend != nil || len(t.SenderRef) > 0 {
			if !sameServer(c.Ref, t.callerRef()) {
				return nil, nil
			}
		}
		return []*Coordinator{c}, nil
	}
	return nil, nil
}

func copyRef(ref map[string]string) map[string]string {
	if len(ref) == 0 {
		return nil
	}
	out := make(map[string]string, len(ref))
	for k, v := range ref {
		out[k] = v
	}
	return out
}

// SameServer exposes server-ref matching (core_id first for Herdr, else pid) to CLI callers.
func SameServer(stored, current map[string]string) bool {
	return sameServer(stored, current)
}

// clearAutoRoleOnPane removes any auto-promoted Lead or Coordinator record for paneID on ref
// when binding a new supervised worker/lead lease to that pane.
func clearAutoRoleOnPane(d *Data, paneID string, ref map[string]string) {
	if d == nil || paneID == "" {
		return
	}
	if ld := d.Leads[paneID]; ld != nil && sameServer(ld.Ref, ref) {
		delete(d.Leads, paneID)
	}
	if c := d.Coordinators[paneID]; c != nil && c.Auto && sameServer(c.Ref, ref) {
		delete(d.Coordinators, paneID)
		clearCoordinatorParent(d.Coordinators, paneID)
	}
}

func isCallerAncestor(d *Data, heldLease *Lease, callerPane, targetPane string) bool {
	if targetPane == "" {
		return false
	}
	type node struct {
		pane string
		ref  map[string]string
	}
	visited := map[string]bool{callerPane: true}
	queue := []node{{pane: callerPane}}
	if heldLease != nil {
		owner := strings.TrimSpace(heldLease.Owner)
		if owner == targetPane {
			return true
		}
		if owner != "" && !visited[owner] {
			visited[owner] = true
			queue = append(queue, node{pane: owner, ref: heldLease.OwnerRef})
		}
	}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		if l := activeLeaseForPane(d, cur.pane, cur.ref); l != nil {
			owner := strings.TrimSpace(l.Owner)
			if owner == targetPane {
				return true
			}
			if owner != "" && !visited[owner] {
				visited[owner] = true
				queue = append(queue, node{pane: owner, ref: l.OwnerRef})
			}
		}
		if c := d.Coordinators[cur.pane]; c != nil && (len(cur.ref) == 0 || sameServer(c.Ref, cur.ref)) {
			parent := strings.TrimSpace(c.Parent)
			if parent == targetPane {
				return true
			}
			if parent != "" && !visited[parent] {
				visited[parent] = true
				queue = append(queue, node{pane: parent})
			}
		}
	}
	return false
}

// applyAutoPromote monotonically promotes caller's pane role in d based on the target it
// activated, spawned, attached, adopted, or messaged via harness-ops.
// Returns true if d was modified.
func applyAutoPromote(d *Data, caller *term.Pane, callerRef map[string]string, targetPane string, targetRef map[string]string, targetSubDepth int, hasTargetSubDepth bool, now float64, getenv func(string) string) bool {
	if d == nil || caller == nil || caller.ID == "" || targetPane == caller.ID {
		return false
	}
	if !AutoRoleEnabled(ProjectOf(caller), getenv) {
		return false
	}
	heldLease := activeLeaseForPane(d, caller.ID, callerRef)
	// Managed leaf workers are never promoted.
	if heldLease != nil && heldLease.SubDepth == 0 {
		return false
	}
	// Upward messages/reports to any ancestor never promote caller.
	if isCallerAncestor(d, heldLease, caller.ID, targetPane) {
		return false
	}
	// Messaging the global Lead Router never promotes caller or steals Lead: true.
	if targetPane != "" {
		if tc := d.Coordinators[targetPane]; tc != nil && sameServer(tc.Ref, targetRef) && tc.Lead {
			if !hasTargetSubDepth {
				return false
			}
		}
	}

	targetIsSubCoord := false
	targetIsLead := false
	if hasTargetSubDepth {
		// Explicit lease sub-depth wins over any stale role record on the target pane (e.g. --reuse).
		targetIsLead = targetSubDepth >= 1
	} else if targetPane != "" {
		if tc := d.Coordinators[targetPane]; tc != nil && sameServer(tc.Ref, targetRef) && !tc.Lead {
			targetIsSubCoord = true
		}
		if !targetIsSubCoord {
			if tl := activeLeaseForPane(d, targetPane, targetRef); tl != nil && tl.SubDepth >= 1 {
				active := true
				if tl.Scope != "" {
					if s := d.Scopes[tl.Scope]; s == nil || s.Dropped {
						active = false
					}
				}
				if tl.Job != "" {
					if j := d.Jobs[tl.Job]; j == nil || j.Closed {
						active = false
					}
				}
				if active {
					targetIsLead = true
				}
			}
			if !targetIsLead {
				if ld := d.Leads[targetPane]; ld != nil && sameServer(ld.Ref, targetRef) {
					targetIsLead = true
				}
			}
		}
	}

	// Treat existing records from a different server/PID as absent on a reused pane ID.
	existingCoord := d.Coordinators[caller.ID]
	if existingCoord != nil && len(existingCoord.Ref) > 0 && len(callerRef) > 0 && !sameServer(existingCoord.Ref, callerRef) {
		existingCoord = nil
	}
	existingLead := d.Leads[caller.ID]
	if existingLead != nil && len(existingLead.Ref) > 0 && len(callerRef) > 0 && !sameServer(existingLead.Ref, callerRef) {
		existingLead = nil
	}

	proj := ProjectOf(caller)
	if targetIsSubCoord {
		if heldLease != nil && heldLease.SubDepth < 2 {
			return false
		}
		hasParent := (existingCoord != nil && strings.TrimSpace(existingCoord.Parent) != "") || heldLease != nil
		otherLead := false
		for id, c := range d.Coordinators {
			if id != caller.ID && c != nil && c.Lead {
				if c.Auto && !AutoRoleEnabled(c.Project, getenv) {
					continue
				}
				otherLead = true
				break
			}
		}
		if !hasParent && !otherLead {
			if existingCoord != nil && existingCoord.Lead {
				return false
			}
			lead := true
			if _, _, err := applyCoordinatorUpdate(d, caller.ID, callerRef, CoordinatorOpts{Lead: &lead, Auto: true, Project: proj}, now); err != nil {
				return false
			}
			return true
		}
		if existingCoord != nil {
			return false
		}
		if _, _, err := applyCoordinatorUpdate(d, caller.ID, callerRef, CoordinatorOpts{Auto: true, Project: proj}, now); err != nil {
			return false
		}
		return true
	}

	if targetIsLead {
		if heldLease != nil && heldLease.SubDepth < 2 {
			return false
		}
		if existingCoord != nil {
			return false
		}
		if _, _, err := applyCoordinatorUpdate(d, caller.ID, callerRef, CoordinatorOpts{Auto: true, Project: proj}, now); err != nil {
			return false
		}
		return true
	}

	// Target is a worker.
	if existingCoord != nil {
		return false
	}
	if heldLease != nil && heldLease.SubDepth >= 1 {
		return false
	}
	if d.Leads == nil {
		d.Leads = map[string]*AutoLead{}
	}
	if existingLead != nil {
		if len(existingLead.Ref) == 0 && len(callerRef) > 0 {
			existingLead.Ref = copyRef(callerRef)
			return true
		}
		return false
	}
	d.Leads[caller.ID] = &AutoLead{
		Pane:    caller.ID,
		Ref:     copyRef(callerRef),
		Name:    defaultCoordinatorName(proj),
		Project: proj,
		Started: now,
	}
	return true
}

// AutoPromoteForTarget best-effort promotes the caller pane after messaging or calling target.
func (t *Tasks) AutoPromoteForTarget(b term.Backend, target *term.Pane) {
	if t == nil || t.Reg == nil || t.Sender == nil || target == nil || target.ID == "" {
		return
	}
	var targetRef map[string]string
	if b != nil {
		targetRef = b.ServerRef()
	}
	t.autoPromote(target.ID, targetRef, 0, false)
}

// AutoPromoteForTargetRef best-effort promotes the caller pane using an already-fetched target ServerRef.
func (t *Tasks) AutoPromoteForTargetRef(targetPane string, targetRef map[string]string) {
	if t == nil || t.Reg == nil || t.Sender == nil || targetPane == "" {
		return
	}
	t.autoPromote(targetPane, targetRef, 0, false)
}

// AutoPromoteForSubDepth best-effort promotes the caller pane for a target with a known SubDepth.
func (t *Tasks) AutoPromoteForSubDepth(targetPane string, targetRef map[string]string, subDepth int) {
	if t == nil || t.Reg == nil || t.Sender == nil || targetPane == "" {
		return
	}
	t.autoPromote(targetPane, targetRef, subDepth, true)
}

func (t *Tasks) autoPromote(targetPane string, targetRef map[string]string, subDepth int, hasSubDepth bool) {
	if t.Sender.ID == targetPane {
		return
	}
	getenv := t.getenv()
	if !AutoRoleEnabled(ProjectOf(t.Sender), getenv) {
		return
	}
	callerRef := copyRef(t.callerRef())
	now := t.clock().Now()
	_ = t.Reg.Update(func(d *Data) error {
		if !applyAutoPromote(d, t.Sender, callerRef, targetPane, targetRef, subDepth, hasSubDepth, now, getenv) {
			return errSkipWrite
		}
		return nil
	})
}
