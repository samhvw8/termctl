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
	wasActive := prev != nil
	started := now
	var unknown Unknown
	var mergedRef map[string]string
	proj := strings.TrimSpace(opts.Project)
	note := strings.TrimSpace(opts.Note)
	name := strings.TrimSpace(opts.Name)
	ctx := strings.TrimSpace(opts.Context)
	lead := false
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
		parent = strings.TrimSpace(prev.Parent)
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
	if note == "" && proj != "" {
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
		Parent:  parent,
		Project: proj,
		Note:    note,
		Context: ctx,
		Started: started,
		Unknown: unknown,
	}
	d.Coordinators[paneID] = c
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
