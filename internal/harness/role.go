package harness

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/samhvw8/termctl/internal/term"
)

// CoordinatorSummary is a compact JSON-friendly summary of an active coordinator.
type CoordinatorSummary struct {
	Pane       string `json:"pane"`
	Name       string `json:"name,omitempty"`
	Lead       bool   `json:"lead,omitempty"`
	Auto       bool   `json:"auto,omitempty"`
	Parent     string `json:"parent,omitempty"`
	Project    string `json:"project,omitempty"`
	SameFolder bool   `json:"same_folder,omitempty"`
}

// AmbiguousTargetError is returned when an automatic selector (such as "same-folder") matches
// more than one active coordinator. Callers can surface Candidates in a picker UI or 409 JSON body.
type AmbiguousTargetError struct {
	Selector   string               `json:"selector"`
	Folder     string               `json:"folder,omitempty"`
	Candidates []CoordinatorSummary `json:"candidates"`
}

func (e *AmbiguousTargetError) Error() string {
	names := make([]string, 0, len(e.Candidates))
	for _, c := range e.Candidates {
		if c.Name != "" {
			names = append(names, fmt.Sprintf("%s (%s)", c.Name, c.Pane))
		} else {
			names = append(names, c.Pane)
		}
	}
	if e.Folder != "" {
		return fmt.Sprintf("multiple coordinators match %s for %s: %s", e.Selector, e.Folder, strings.Join(names, ", "))
	}
	return fmt.Sprintf("multiple coordinators match %s: %s", e.Selector, strings.Join(names, ", "))
}

// PaneRoleContext describes the focused/target pane's current role, topology, and candidate coordinators.
type PaneRoleContext struct {
	Pane               string               `json:"pane"`
	Label              string               `json:"label,omitempty"`
	Harness            string               `json:"harness,omitempty"`
	Folder             string               `json:"folder,omitempty"`
	GitRoot            string               `json:"git_root,omitempty"`
	Role               string               `json:"role"` // lead | sub-coord | coord | area-lead | auto-lead | worker | none
	Name               string               `json:"name,omitempty"`
	Auto               bool                 `json:"auto,omitempty"`
	Parent             string               `json:"parent,omitempty"`
	ParentLabel        string               `json:"parent_label,omitempty"`
	ScopeID            string               `json:"scope_id,omitempty"`
	ScopeName          string               `json:"scope_name,omitempty"`
	SubDepth           int                  `json:"sub_depth,omitempty"`
	LeadPane           string               `json:"lead_pane,omitempty"`
	LeadName           string               `json:"lead_name,omitempty"`
	FolderCoordinators []CoordinatorSummary `json:"folder_coordinators"`
	AllCoordinators    []CoordinatorSummary `json:"all_coordinators"`
	AutoRole           AutoRoleResolution   `json:"auto_role"`
}

// AssignRoleOpts configures ControlPlane.AssignRole.
type AssignRoleOpts struct {
	Pane        string `json:"pane"`
	Role        string `json:"role"` // lead | sub-coord | coord | area-lead | off
	Parent      string `json:"parent,omitempty"`
	Name        string `json:"name,omitempty"`
	Project     string `json:"project,omitempty"`
	SubDepth    int    `json:"sub_depth,omitempty"`
	Notify      bool   `json:"notify,omitempty"`
	Force       bool   `json:"force,omitempty"`
	RequireLive bool   `json:"-"`
}

// AssignRoleResult summarizes the outcome of ControlPlane.AssignRole.
type AssignRoleResult struct {
	Pane        string       `json:"pane"`
	Role        string       `json:"role"`
	WasActive   bool         `json:"was_active,omitempty"`
	Coordinator *Coordinator `json:"coordinator,omitempty"`
	Scope       *ScopeView   `json:"scope,omitempty"`
	Owner       string       `json:"owner,omitempty"`
	OwnerName   string       `json:"owner_name,omitempty"`
	Detached    string       `json:"detached,omitempty"`
}

// AttachPaneOpts configures ControlPlane.AttachPane.
type AttachPaneOpts struct {
	Pane        string  `json:"pane"`
	To          string  `json:"to,omitempty"`      // same-folder | lead | same-folder-or-lead | <pane>
	Owner       string  `json:"owner,omitempty"`   // explicit supervisor pane ID
	Project     string  `json:"project,omitempty"` // optional folder fallback when pane metadata is unavailable
	Name        string  `json:"name,omitempty"`
	About       string  `json:"about,omitempty"`
	HasAbout    bool    `json:"-"`
	Stall       float64 `json:"stall,omitempty"`
	HasStall    bool    `json:"-"`
	SubDepth    int     `json:"sub_depth,omitempty"`
	HasSubDepth bool    `json:"-"`
	TreeMax     int     `json:"tree_max,omitempty"`
	HasTreeMax  bool    `json:"-"`
	Badge       string  `json:"badge,omitempty"`
	Notify      bool    `json:"notify,omitempty"`
	Force       bool    `json:"force,omitempty"`
	RequireLive bool    `json:"-"`
}

// AttachPaneResult summarizes the outcome of ControlPlane.AttachPane.
type AttachPaneResult struct {
	Pane      string     `json:"pane"`
	Owner     string     `json:"owner"`
	OwnerName string     `json:"owner_name,omitempty"`
	Updated   bool       `json:"updated"`
	Scope     *ScopeView `json:"scope"`
}

// AdoptSkippedItem records one pane skipped during AdoptPanes and why.
type AdoptSkippedItem struct {
	Pane   string `json:"pane"`
	Reason string `json:"reason"`
}

// AdoptBatchResult summarizes the outcome of ControlPlane.AdoptPanes.
type AdoptBatchResult struct {
	Owner   string             `json:"owner"`
	Adopted []*ScopeView       `json:"adopted"`
	Skipped []AdoptSkippedItem `json:"skipped"`
}

// GitRootOf resolves the git repository common root (main checkout root for regular worktrees,
// or bare-repo / submodule common dir) in a single git subprocess, falling back to
// NormalizeSpaceDir(dir) when not in a git repo.
func GitRootOf(dir string) string {
	norm := NormalizeSpaceDir(dir)
	if norm == "" {
		return ""
	}
	fi, err := os.Stat(norm)
	if err != nil || !fi.IsDir() {
		return norm
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "git", "-C", norm, "rev-parse", "--path-format=absolute", "--git-common-dir").Output()
	if err != nil {
		return norm
	}
	commonDir := filepath.Clean(strings.TrimSpace(string(out)))
	if commonDir == "" {
		return norm
	}
	if filepath.Base(commonDir) == ".git" {
		return NormalizeSpaceDir(filepath.Dir(commonDir))
	}
	return NormalizeSpaceDir(commonDir)
}

func coordinatorSummary(c *Coordinator, sameFolder bool) CoordinatorSummary {
	name := strings.TrimSpace(c.Name)
	if name == "" {
		name = defaultCoordinatorName(c.Project)
	}
	return CoordinatorSummary{
		Pane:       c.Pane,
		Name:       name,
		Lead:       c.Lead,
		Auto:       c.Auto,
		Parent:     strings.TrimSpace(c.Parent),
		Project:    c.Project,
		SameFolder: sameFolder,
	}
}

func findLeadCoordinator(d *Data, excludePane string) *Coordinator {
	if d == nil {
		return nil
	}
	for _, c := range d.Coordinators {
		if c != nil && c.Lead && c.Pane != "" && c.Pane != excludePane {
			return c
		}
	}
	return nil
}

// FindFolderCoordinators returns active coordinators whose normalized Project or GitRootOf(Project)
// matches folder's normalized path or git root, excluding excludePane. Non-lead sub-coordinators
// are sorted ahead of the global Lead coordinator.
func FindFolderCoordinators(d *Data, folder, excludePane string) []*Coordinator {
	if d == nil || strings.TrimSpace(folder) == "" {
		return nil
	}
	normFolder := NormalizeSpaceDir(folder)
	gitFolder := GitRootOf(normFolder)
	var out []*Coordinator
	for _, c := range d.Coordinators {
		if c == nil || c.Pane == "" || c.Pane == excludePane || strings.TrimSpace(c.Project) == "" {
			continue
		}
		normProj := NormalizeSpaceDir(c.Project)
		gitProj := GitRootOf(normProj)
		if normProj == normFolder || (gitFolder != "" && gitProj == gitFolder) || (gitFolder != "" && normProj == gitFolder) || (gitProj != "" && normFolder == gitProj) {
			out = append(out, c)
		}
	}
	sortCoordinators(out)
	if len(out) > 1 {
		subs := make([]*Coordinator, 0, len(out))
		leads := make([]*Coordinator, 0, 1)
		for _, c := range out {
			if c.Lead {
				leads = append(leads, c)
			} else {
				subs = append(subs, c)
			}
		}
		out = append(subs, leads...)
	}
	return out
}

func (c *ControlPlane) resolvePaneMeta(paneID string, hintRef map[string]string) (canonicalID, folder, label, hName string, ref map[string]string, err error) {
	paneID = strings.TrimSpace(paneID)
	if paneID == "" {
		return "", "", "", "", nil, term.UsageErr("pane id is required")
	}
	b, p, rerr := c.resolvePane(paneID, "", hintRef)
	if rerr != nil || p == nil {
		return paneID, "", "", "", copyRef(hintRef), rerr
	}
	label = p.Label
	if label == "" {
		label = p.Title
	}
	return p.ID, ProjectOf(p), label, HarnessName(p), copyRef(b.ServerRef()), nil
}

func activeLeaseOnPane(d *Data, paneID string, ref map[string]string) *Lease {
	if d == nil || paneID == "" {
		return nil
	}
	var best *Lease
	for _, l := range d.Leases {
		if l == nil || l.State != "active" || l.Pane != paneID {
			continue
		}
		if len(ref) > 0 && len(l.Ref) > 0 && !sameServer(l.Ref, ref) {
			continue
		}
		if best == nil || l.SubDepth > best.SubDepth || (l.SubDepth == best.SubDepth && l.Started > best.Started) {
			best = l
		}
	}
	return best
}

func (c *ControlPlane) detachActiveLeaseOnPane(paneID string, ref map[string]string) (string, error) {
	d, err := c.Registry().Read()
	if err != nil {
		return "", err
	}
	l := activeLeaseOnPane(d, paneID, ref)
	if l == nil {
		return "", nil
	}
	target := l.Pane
	if l.Scope != "" {
		target = l.Scope
	}
	var b term.Backend
	if ob, oerr := c.OpenBackend(paneID, "", l.Ref); oerr == nil {
		b = ob
	} else if ob, oerr := c.OpenBackend(l.Owner, "", l.OwnerRef); oerr == nil {
		b = ob
	}
	if b != nil {
		tasks := c.newTasks(b, nil)
		if sv, derr := tasks.Detach(DetachOpts{Target: target, Keep: true, Force: true}); derr == nil && sv != nil {
			return sv.Name, nil
		}
	}
	// Fallback when neither backend is reachable: end the lease directly in registry.json.
	now := c.now()
	detachedName := ""
	uerr := c.Registry().Update(func(d *Data) error {
		cur := d.Leases[l.ID]
		if cur == nil || cur.State != "active" {
			return nil
		}
		cur.State = "ended"
		cur.Ended = now
		if cur.Scope != "" {
			if s := d.Scopes[cur.Scope]; s != nil && s.Lease == cur.ID {
				s.Lease = ""
				s.Dropped = true
				s.DroppedAt = now
				detachedName = s.Name
			}
		}
		if detachedName == "" {
			detachedName = cur.ID
		}
		return nil
	})
	return detachedName, uerr
}

// ResolvePaneContext inspects registry state, live pane metadata (best-effort), folder-matched
// coordinators, and auto-role settings for paneID. Optional fallbackFolder is used when the pane's
// live cwd cannot be determined from the backend.
func (c *ControlPlane) ResolvePaneContext(paneID string, fallbackFolder ...string) (*PaneRoleContext, error) {
	paneID = strings.TrimSpace(paneID)
	if paneID == "" {
		return nil, term.UsageErr("pane id is required")
	}
	d, err := c.Registry().Read()
	if err != nil {
		return nil, err
	}
	var hintRef map[string]string
	if co := d.Coordinators[paneID]; co != nil {
		hintRef = co.Ref
	}
	canonID, folder, label, hName, ref, _ := c.resolvePaneMeta(paneID, hintRef)
	paneID = canonID
	if folder == "" {
		if co := d.Coordinators[paneID]; co != nil && co.Project != "" {
			folder = co.Project
		} else if ld := d.Leads[paneID]; ld != nil && ld.Project != "" {
			folder = ld.Project
		} else if l := activeLeaseOnPane(d, paneID, ref); l != nil && l.Project != "" {
			folder = l.Project
		} else if len(fallbackFolder) > 0 && strings.TrimSpace(fallbackFolder[0]) != "" {
			folder = fallbackFolder[0]
		}
	}
	normFolder := NormalizeSpaceDir(folder)
	gitRoot := GitRootOf(normFolder)

	ctx := &PaneRoleContext{
		Pane:               paneID,
		Label:              label,
		Harness:            hName,
		Folder:             normFolder,
		GitRoot:            gitRoot,
		Role:               "none",
		FolderCoordinators: []CoordinatorSummary{},
		AllCoordinators:    []CoordinatorSummary{},
		AutoRole:           ResolveAutoRole(normFolder, os.Getenv),
	}

	if lead := findLeadCoordinator(d, ""); lead != nil {
		ctx.LeadPane = lead.Pane
		ctx.LeadName = coordinatorSummary(lead, false).Name
	}

	folderMatches := FindFolderCoordinators(d, normFolder, paneID)
	folderSet := make(map[string]bool, len(folderMatches))
	for _, mc := range folderMatches {
		folderSet[mc.Pane] = true
		ctx.FolderCoordinators = append(ctx.FolderCoordinators, coordinatorSummary(mc, true))
	}

	var all []*Coordinator
	for _, co := range d.Coordinators {
		if co == nil || co.Pane == "" || co.Pane == paneID {
			continue
		}
		all = append(all, co)
	}
	sortCoordinators(all)
	pinned := make([]CoordinatorSummary, 0, len(all))
	rest := make([]CoordinatorSummary, 0, len(all))
	for _, co := range all {
		s := coordinatorSummary(co, folderSet[co.Pane])
		if s.SameFolder {
			pinned = append(pinned, s)
		} else {
			rest = append(rest, s)
		}
	}
	ctx.AllCoordinators = append(pinned, rest...)

	if co := d.Coordinators[paneID]; co != nil {
		ctx.Auto = co.Auto
		ctx.Name = coordinatorSummary(co, false).Name
		ctx.Parent = strings.TrimSpace(co.Parent)
		if ctx.Parent != "" {
			ctx.ParentLabel = formatOwnerLabel(d, ctx.Parent)
		}
		switch {
		case co.Lead:
			ctx.Role = "lead"
		case ctx.Parent != "":
			ctx.Role = "sub-coord"
		default:
			ctx.Role = "coord"
		}
		return ctx, nil
	}
	if l := activeLeaseOnPane(d, paneID, ref); l != nil {
		ctx.SubDepth = l.SubDepth
		ctx.Parent = strings.TrimSpace(l.Owner)
		if ctx.Parent != "" {
			ctx.ParentLabel = formatOwnerLabel(d, ctx.Parent)
		}
		if l.Scope != "" {
			if s := d.Scopes[l.Scope]; s != nil {
				ctx.ScopeID = s.ID
				ctx.ScopeName = s.Name
				ctx.Name = s.Name
			}
		}
		if l.SubDepth >= 1 {
			ctx.Role = "area-lead"
		} else {
			ctx.Role = "worker"
		}
		return ctx, nil
	}
	if ld := d.Leads[paneID]; ld != nil {
		ctx.Role = "auto-lead"
		ctx.Auto = true
		ctx.Name = strings.TrimSpace(ld.Name)
		if ctx.Name == "" {
			ctx.Name = defaultCoordinatorName(ld.Project)
		}
		return ctx, nil
	}
	return ctx, nil
}

// resolveAttachOwner resolves "same-folder", "lead", "same-folder-or-lead", or an explicit pane ID
// to a single active supervisor pane ID.
func resolveAttachOwner(d *Data, targetPane, folder, to string) (string, string, error) {
	to = strings.TrimSpace(to)
	switch to {
	case "lead":
		lead := findLeadCoordinator(d, targetPane)
		if lead == nil {
			return "", "", term.TargetErr("no active lead meta-coordinator found")
		}
		return lead.Pane, coordinatorSummary(lead, false).Name, nil
	case "same-folder", "same-folder-or-lead", "":
		matches := FindFolderCoordinators(d, folder, targetPane)
		var subs []*Coordinator
		for _, m := range matches {
			if !m.Lead {
				subs = append(subs, m)
			}
		}
		if len(subs) == 1 {
			return subs[0].Pane, coordinatorSummary(subs[0], true).Name, nil
		}
		if len(subs) > 1 {
			cands := make([]CoordinatorSummary, 0, len(subs))
			for _, m := range subs {
				cands = append(cands, coordinatorSummary(m, true))
			}
			return "", "", &AmbiguousTargetError{
				Selector:   to,
				Folder:     NormalizeSpaceDir(folder),
				Candidates: cands,
			}
		}
		if len(matches) == 1 {
			return matches[0].Pane, coordinatorSummary(matches[0], true).Name, nil
		}
		if to == "same-folder-or-lead" {
			if lead := findLeadCoordinator(d, targetPane); lead != nil {
				return lead.Pane, coordinatorSummary(lead, false).Name, nil
			}
			return "", "", term.TargetErr("no same-folder coordinator or active lead meta-coordinator found for %s", NormalizeSpaceDir(folder))
		}
		return "", "", term.TargetErr("no active coordinator found in folder %s", NormalizeSpaceDir(folder))
	default:
		if to == targetPane {
			return "", "", term.TargetErr("cannot attach pane %s to itself", targetPane)
		}
		name := ""
		if co := d.Coordinators[to]; co != nil {
			name = coordinatorSummary(co, false).Name
		}
		return to, name, nil
	}
}

// AssignRole promotes, links, or clears a pane's role through ControlPlane.
func (c *ControlPlane) AssignRole(opts AssignRoleOpts) (*AssignRoleResult, error) {
	paneID := strings.TrimSpace(opts.Pane)
	if paneID == "" {
		return nil, term.UsageErr("pane id is required")
	}
	role := strings.ToLower(strings.TrimSpace(opts.Role))
	if role == "" {
		return nil, term.UsageErr("role is required (lead, sub-coord, coord, area-lead, or off)")
	}
	d, err := c.Registry().Read()
	if err != nil {
		return nil, err
	}
	var hintRef map[string]string
	if co := d.Coordinators[paneID]; co != nil {
		hintRef = co.Ref
	}
	canonID, folder, _, _, ref, rerr := c.resolvePaneMeta(paneID, hintRef)
	if opts.RequireLive && role != "off" && role != "none" && role != "detach" && rerr != nil {
		return nil, rerr
	}
	if rerr == nil {
		paneID = canonID
	}
	proj := strings.TrimSpace(opts.Project)
	if proj == "" {
		proj = folder
	}
	switch role {
	case "lead":
		if _, derr := c.detachActiveLeaseOnPane(paneID, ref); derr != nil {
			return nil, derr
		}
		leadTrue := true
		empty := ""
		co, existed, err := c.SetCoordinatorWithOpts(SetCoordinatorOpts{
			Pane:        paneID,
			Ref:         ref,
			Active:      true,
			Name:        opts.Name,
			Lead:        &leadTrue,
			Parent:      &empty,
			Project:     proj,
			RequireLive: opts.RequireLive,
		})
		if err != nil {
			return nil, err
		}
		return &AssignRoleResult{Pane: paneID, Role: "lead", WasActive: existed, Coordinator: co}, nil

	case "sub-coord", "sub", "subcoord":
		if _, derr := c.detachActiveLeaseOnPane(paneID, ref); derr != nil {
			return nil, derr
		}
		leadFalse := false
		parent := strings.TrimSpace(opts.Parent)
		if parent == "" {
			if lead := findLeadCoordinator(d, paneID); lead != nil {
				parent = lead.Pane
			}
		} else if pid, _, _, _, _, perr := c.resolvePaneMeta(parent, nil); perr == nil {
			parent = pid
		}
		if parent == paneID {
			return nil, term.TargetErr("coordinator %s cannot be its own parent", paneID)
		}
		co, existed, err := c.SetCoordinatorWithOpts(SetCoordinatorOpts{
			Pane:        paneID,
			Ref:         ref,
			Active:      true,
			Name:        opts.Name,
			Lead:        &leadFalse,
			Parent:      &parent,
			Project:     proj,
			RequireLive: opts.RequireLive,
		})
		if err != nil {
			return nil, err
		}
		effectiveRole := "coord"
		if strings.TrimSpace(co.Parent) != "" {
			effectiveRole = "sub-coord"
		}
		return &AssignRoleResult{Pane: paneID, Role: effectiveRole, WasActive: existed, Coordinator: co}, nil

	case "coord", "standalone":
		if _, derr := c.detachActiveLeaseOnPane(paneID, ref); derr != nil {
			return nil, derr
		}
		leadFalse := false
		empty := ""
		co, existed, err := c.SetCoordinatorWithOpts(SetCoordinatorOpts{
			Pane:        paneID,
			Ref:         ref,
			Active:      true,
			Name:        opts.Name,
			Lead:        &leadFalse,
			Parent:      &empty,
			Project:     proj,
			RequireLive: opts.RequireLive,
		})
		if err != nil {
			return nil, err
		}
		return &AssignRoleResult{Pane: paneID, Role: "coord", WasActive: existed, Coordinator: co}, nil

	case "area-lead", "lead-scope":
		to := strings.TrimSpace(opts.Parent)
		if to == "" {
			to = "same-folder-or-lead"
		}
		subDepth := opts.SubDepth
		if subDepth < 1 {
			subDepth = 1
		}
		att, err := c.AttachPane(AttachPaneOpts{
			Pane:        paneID,
			To:          to,
			Project:     proj,
			Name:        opts.Name,
			SubDepth:    subDepth,
			HasSubDepth: true,
			Notify:      opts.Notify,
			Force:       opts.Force,
			RequireLive: opts.RequireLive,
		})
		if err != nil {
			return nil, err
		}
		return &AssignRoleResult{
			Pane:      att.Pane,
			Role:      "area-lead",
			WasActive: att.Updated,
			Scope:     att.Scope,
			Owner:     att.Owner,
			OwnerName: att.OwnerName,
		}, nil

	case "off", "none", "detach":
		_, wasCoord, err := c.SetCoordinatorWithOpts(SetCoordinatorOpts{
			Pane:   paneID,
			Active: false,
		})
		if err != nil {
			return nil, err
		}
		detachedScope, derr := c.detachActiveLeaseOnPane(paneID, ref)
		if derr != nil && !wasCoord {
			return nil, derr
		}
		return &AssignRoleResult{
			Pane:      paneID,
			Role:      "off",
			WasActive: wasCoord || detachedScope != "",
			Detached:  detachedScope,
		}, nil

	default:
		return nil, term.UsageErr("unknown role %q (want lead, sub-coord, coord, area-lead, or off)", role)
	}
}

// AttachPane attaches target pane under an explicit owner pane or a selector ("same-folder",
// "lead", "same-folder-or-lead") using Tasks.Attach so all safety/depth/cycle guards apply verbatim.
func (c *ControlPlane) AttachPane(opts AttachPaneOpts) (*AttachPaneResult, error) {
	targetPane := strings.TrimSpace(opts.Pane)
	if targetPane == "" {
		return nil, term.UsageErr("pane id is required")
	}
	if strings.TrimSpace(opts.Owner) != "" && strings.TrimSpace(opts.To) != "" {
		return nil, term.UsageErr("pass --owner or --to, not both")
	}
	if opts.SubDepth < 0 {
		return nil, term.UsageErr("sub_depth must not be negative")
	}
	d, err := c.Registry().Read()
	if err != nil {
		return nil, err
	}
	var targetHintRef map[string]string
	if co := d.Coordinators[targetPane]; co != nil {
		targetHintRef = co.Ref
	}
	canonTarget, folder, _, _, targetRef, terr := c.resolvePaneMeta(targetPane, targetHintRef)
	if opts.RequireLive && terr != nil {
		return nil, terr
	}
	if terr == nil {
		targetPane = canonTarget
	}
	if folder == "" {
		if co := d.Coordinators[targetPane]; co != nil && co.Project != "" {
			folder = co.Project
		} else if strings.TrimSpace(opts.Project) != "" {
			folder = opts.Project
		}
	}
	selector := strings.TrimSpace(opts.Owner)
	if selector == "" {
		selector = strings.TrimSpace(opts.To)
	}
	if selector == "" {
		selector = "same-folder-or-lead"
	}
	ownerID, ownerName, err := resolveAttachOwner(d, targetPane, folder, selector)
	if err != nil {
		return nil, err
	}
	var ownerRef map[string]string
	if co := d.Coordinators[ownerID]; co != nil {
		ownerRef = co.Ref
	}
	ownerBackend, ownerPane, err := c.resolvePane(ownerID, "", ownerRef)
	if err != nil {
		return nil, err
	}
	ownerID = ownerPane.ID
	if ownerID == targetPane {
		return nil, term.TargetErr("cannot attach pane %s to itself", targetPane)
	}
	tasks := c.newTasks(ownerBackend, ownerPane)
	tasks.SenderRef = copyRef(ownerBackend.ServerRef())
	hasSubDepth := opts.HasSubDepth || opts.SubDepth > 0
	sv, updated, err := tasks.Attach(AttachOpts{
		Target:      targetPane,
		Name:        strings.TrimSpace(opts.Name),
		About:       opts.About,
		HasAbout:    opts.HasAbout,
		Stall:       opts.Stall,
		HasStall:    opts.HasStall,
		SubDepth:    opts.SubDepth,
		HasSubDepth: hasSubDepth,
		TreeMax:     opts.TreeMax,
		HasTreeMax:  opts.HasTreeMax,
		Badge:       opts.Badge,
		Notify:      opts.Notify,
		Force:       opts.Force,
	})
	if err != nil {
		return nil, err
	}
	// Clear any manual coordinator/auto-lead record on targetPane so it does not hold dual roles.
	if err := c.Registry().Update(func(d *Data) error {
		if co := d.Coordinators[targetPane]; co != nil && (len(targetRef) == 0 || len(co.Ref) == 0 || sameServer(co.Ref, targetRef)) {
			delete(d.Coordinators, targetPane)
			clearCoordinatorParent(d.Coordinators, targetPane)
		}
		if ld := d.Leads[targetPane]; ld != nil && (len(targetRef) == 0 || len(ld.Ref) == 0 || sameServer(ld.Ref, targetRef)) {
			delete(d.Leads, targetPane)
		}
		return nil
	}); err != nil {
		return nil, err
	}
	return &AttachPaneResult{
		Pane:      targetPane,
		Owner:     ownerID,
		OwnerName: ownerName,
		Updated:   updated,
		Scope:     sv,
	}, nil
}

// AdoptPanes batch-attaches unmanaged coding-agent panes in targetPanes under ownerPane.
// Skips self, non-agent shells, active coordinators, and panes already leased to ownerPane
// (or to another live owner unless force is true).
func (c *ControlPlane) AdoptPanes(ownerPane string, targetPanes []string, force bool) (*AdoptBatchResult, error) {
	ownerPane = strings.TrimSpace(ownerPane)
	if ownerPane == "" {
		return nil, term.UsageErr("owner pane id is required")
	}
	d, err := c.Registry().Read()
	if err != nil {
		return nil, err
	}
	var ownerRef map[string]string
	if co := d.Coordinators[ownerPane]; co != nil {
		ownerRef = co.Ref
	}
	ownerBackend, owner, err := c.resolvePane(ownerPane, "", ownerRef)
	if err != nil {
		return nil, err
	}
	ownerID := owner.ID
	tasks := c.newTasks(ownerBackend, owner)
	tasks.SenderRef = copyRef(ownerBackend.ServerRef())

	res := &AdoptBatchResult{
		Owner:   ownerID,
		Adopted: []*ScopeView{},
		Skipped: []AdoptSkippedItem{},
	}
	seen := make(map[string]bool, len(targetPanes))
	for _, raw := range targetPanes {
		rawID := strings.TrimSpace(raw)
		if rawID == "" {
			continue
		}
		tb, tp, terr := c.resolvePane(rawID, "", nil)
		if terr != nil || tp == nil {
			if !seen[rawID] {
				seen[rawID] = true
				res.Skipped = append(res.Skipped, AdoptSkippedItem{Pane: rawID, Reason: "not-found"})
			}
			continue
		}
		pid := tp.ID
		if seen[pid] {
			continue
		}
		seen[pid] = true
		if pid == ownerID {
			res.Skipped = append(res.Skipped, AdoptSkippedItem{Pane: pid, Reason: "self"})
			continue
		}
		if d.Coordinators[pid] != nil {
			res.Skipped = append(res.Skipped, AdoptSkippedItem{Pane: pid, Reason: "coordinator"})
			continue
		}
		if ForProcess(tp.Process).Name == "generic" {
			res.Skipped = append(res.Skipped, AdoptSkippedItem{Pane: pid, Reason: "not-agent"})
			continue
		}
		if l := activeLeaseOnPane(d, pid, tb.ServerRef()); l != nil {
			if l.Owner == ownerID {
				res.Skipped = append(res.Skipped, AdoptSkippedItem{Pane: pid, Reason: "already-owned"})
				continue
			}
			if !force {
				res.Skipped = append(res.Skipped, AdoptSkippedItem{Pane: pid, Reason: "owned-by-" + l.Owner})
				continue
			}
		}
		sv, _, aerr := tasks.Attach(AttachOpts{
			Target: pid,
			Force:  force,
		})
		if aerr != nil {
			res.Skipped = append(res.Skipped, AdoptSkippedItem{Pane: pid, Reason: aerr.Error()})
			continue
		}
		res.Adopted = append(res.Adopted, sv)
	}
	return res, nil
}

// SetAutoRole sets, removes ("inherit"), or toggles per-space auto-role in the user's termctl config.
func (c *ControlPlane) SetAutoRole(spaceDir, value string, toggle bool) (AutoRoleResolution, error) {
	if toggle {
		value = "toggle"
	}
	cfgPath := ConfigPathWith(os.Getenv)
	return SetSpaceAutoRole(cfgPath, spaceDir, value, os.Getenv)
}
