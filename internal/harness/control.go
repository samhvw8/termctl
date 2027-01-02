package harness

import (
	"context"
	"fmt"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/samhvw8/termctl/internal/term"
)

// FillStatus populates each pane's Status using StatusReader where available, else NativeStatus.
func FillStatus(ops *Ops, panes []*term.Pane) {
	if len(panes) == 0 {
		return
	}
	if r, ok := ops.Backend.(term.StatusReader); ok {
		got, _ := r.ProgramStatuses(panes)
		for _, p := range panes {
			p.Status = ops.Status(p, got[p.ID].String())
		}
		return
	}
	natives := make([]string, len(panes))
	var wg sync.WaitGroup
	gate := make(chan struct{}, 8)
	for i, p := range panes {
		wg.Add(1)
		go func(i int, p *term.Pane) {
			defer wg.Done()
			gate <- struct{}{}
			natives[i] = ops.Backend.NativeStatus(p)
			<-gate
		}(i, p)
	}
	wg.Wait()
	for i, p := range panes {
		p.Status = ops.Status(p, natives[i])
	}
}

// FleetPaneInfo holds one live terminal pane plus its server reference across any backend.
type FleetPaneInfo struct {
	Address string            `json:"address"`
	ID      string            `json:"id"`
	Backend string            `json:"backend"`
	Harness string            `json:"harness"`
	Title   string            `json:"title"`
	Label   string            `json:"label"`
	Folder  string            `json:"folder"`
	Status  string            `json:"status"`
	Self    bool              `json:"self,omitempty"`
	Ref     map[string]string `json:"ref,omitempty"`
}

// ControlPlane bundles Inbox, Board, Registry, and multi-backend fleet actions for TUI and Web UI.
type ControlPlane struct {
	Root              string
	Backend           string // optional backend restriction (e.g. "tmux")
	Socket            string // optional tmux socket override
	AllowLiveBackends bool   // allow live desktop backends even when Root is an isolated state dir
	Clock             Clock
	Factory             func(paneID string, ref map[string]string) (term.Backend, error)
	Sender              *term.Pane
	BatchWindowFunc     func() float64
	BatchWindowForFunc  func(harnessName string) float64
	DeliverWhenBusyFunc func(harnessName string) bool
	BatchEnabledFunc    func() bool
}

// NewControlPlane returns a ControlPlane bound to root (DefaultRoot when empty).
func NewControlPlane(root, socket string, clock Clock) *ControlPlane {
	if root == "" {
		root = DefaultRoot()
	}
	if clock == nil {
		clock = RealClock{}
	}
	return &ControlPlane{Root: root, Socket: socket, Clock: clock}
}

func (c *ControlPlane) Registry() *Registry    { return NewRegistry(c.Root) }
func (c *ControlPlane) Board() *BoardStore      { return NewBoardStore(c.Root, c.Clock) }
func (c *ControlPlane) Inbox() *InboxStore      { return NewInboxStore(c.Root, c.Clock) }
func (c *ControlPlane) Channels() *ChannelStore { return NewChannelStore(c.Root, c.Clock) }

func (c *ControlPlane) now() float64 {
	if c.Clock != nil {
		return c.Clock.Now()
	}
	return RealClock{}.Now()
}

func (c *ControlPlane) newTasks(b term.Backend, sender *term.Pane) *Tasks {
	return &Tasks{
		Reg:                 c.Registry(),
		Backend:             b,
		Sender:              sender,
		Clock:               c.Clock,
		BatchWindow:         DefaultBatchWindow,
		BatchWindowFunc:     c.BatchWindowFunc,
		BatchWindowForFunc:  c.BatchWindowForFunc,
		DeliverWhenBusyFunc: c.DeliverWhenBusyFunc,
		BatchEnabledFunc:    c.BatchEnabledFunc,
		Factory: func(paneID string, ref map[string]string) (term.Backend, error) {
			return c.OpenBackend(paneID, "", ref)
		},
	}
}

// ResolveTargetPane resolves a target scope name (preferred) or pane address to a live backend and pane.
func (c *ControlPlane) ResolveTargetPane(targetScope, targetPane string) (term.Backend, *term.Pane, map[string]string, error) {
	if targetScope != "" {
		d, err := c.Registry().Read()
		if err != nil {
			return nil, nil, nil, err
		}
		sc, err := d.FindScope(targetScope, "")
		if err != nil {
			return nil, nil, nil, err
		}
		var lease *Lease
		for _, l := range d.Leases {
			if l != nil && l.Scope == sc.ID && l.State == "active" && l.Pane != "" {
				lease = l
				break
			}
		}
		if lease == nil {
			return nil, nil, nil, term.TargetErr("scope %s has no active pane lease", sc.Name)
		}
		b, err := c.OpenBackend(lease.Pane, "", lease.Ref)
		if err != nil {
			return nil, nil, nil, err
		}
		panes, err := b.ListPanes()
		if err != nil {
			return nil, nil, nil, err
		}
		pane, err := term.Resolve(panes, lease.Pane)
		if err != nil {
			return nil, nil, nil, err
		}
		ref := b.ServerRef()
		if ref == nil {
			ref = map[string]string{}
		}
		ref["backend"] = b.Name()
		return b, pane, ref, nil
	}
	if targetPane != "" {
		b, pane, err := c.resolvePane(targetPane, "", nil)
		if err != nil {
			return nil, nil, nil, err
		}
		ref := b.ServerRef()
		if ref == nil {
			ref = map[string]string{}
		}
		ref["backend"] = b.Name()
		return b, pane, ref, nil
	}
	return nil, nil, nil, term.UsageErr("no target scope or pane configured for channel delivery")
}

// DeliverInboundChannel validates allowlist/dedup on an inbound chat message and queues it via QueueMsg
// into d.Notices for the bound supervisor scope or pane.
func (c *ControlPlane) DeliverInboundChannel(in InboundEvent) (*ChannelThread, bool, error) {
	chStore := c.Channels()
	th, formatted, dedup, err := chStore.ReceiveInbound(in)
	if err != nil || dedup {
		return th, dedup, err
	}
	scopeTarget, paneTarget := th.TargetScope, th.TargetPane
	if scopeTarget == "" && paneTarget == "" {
		if d, rerr := chStore.Read(); rerr == nil && d.DefaultTarget != "" {
			if _, _, _, serr := c.ResolveTargetPane(d.DefaultTarget, ""); serr == nil {
				scopeTarget = d.DefaultTarget
			} else {
				paneTarget = d.DefaultTarget
			}
		}
	}
	if scopeTarget == "" && paneTarget == "" {
		if d, rerr := c.Registry().Read(); rerr == nil {
			for _, co := range d.Coordinators {
				if co != nil && co.Lead && co.Pane != "" {
					if co.Auto && !AutoRoleEnabled(co.Project, os.Getenv) {
						continue
					}
					paneTarget = co.Pane
					break
				}
			}
		}
	}
	b, pane, ref, err := c.ResolveTargetPane(scopeTarget, paneTarget)
	if err != nil {
		return th, false, err
	}
	ops := NewOps(b, nil, c.Clock, c.Root)
	ops.From = th.ID
	ops.Project = ProjectOf(pane)
	if scopeTarget != "" {
		if d, rerr := c.Registry().Read(); rerr == nil {
			if sc, serr := d.FindScope(scopeTarget, ""); serr == nil {
				ops.Scope = sc.ID
			}
		}
	}
	tasks := c.newTasks(b, nil)
	tag := SenderTag(th.ID)
	keySeed := in.EventID
	if keySeed == "" {
		keySeed = fmt.Sprintf("%s-%d", formatted, time.Now().UnixNano())
	}
	key := MsgKey(th.ID, pane.ID, keySeed)
	if _, qerr := tasks.QueueMsg(ops, pane, ref, formatted, tag, key, true); qerr != nil {
		return th, false, qerr
	}
	return th, false, nil
}

// FlushPendingChannelNotices flushes queued notices for panes (including standalone supervisor panes without a watcher).
func (c *ControlPlane) FlushPendingChannelNotices() (int, error) {
	tasks := c.newTasks(nil, nil)
	return tasks.FlushOrWakePending()
}

func isKnownBackend(name string) bool {
	for _, b := range term.BackendNames {
		if b == name {
			return true
		}
	}
	return false
}

func (c *ControlPlane) validateScopedBackend(paneID, backend string, ref map[string]string) (string, error) {
	if c.Backend == "" {
		return backend, nil
	}
	check := func(req string) error {
		if req != "" && req != c.Backend {
			return term.UsageErr("control plane is scoped to backend %q (refused %q)", c.Backend, req)
		}
		return nil
	}
	if err := check(backend); err != nil {
		return "", err
	}
	if ref != nil {
		if err := check(ref["backend"]); err != nil {
			return "", err
		}
	}
	if prefix, _, ok := strings.Cut(paneID, ":"); ok && isKnownBackend(prefix) {
		if err := check(prefix); err != nil {
			return "", err
		}
	}
	if backend == "" {
		return c.Backend, nil
	}
	return backend, nil
}

// ValidateIsolation refuses live desktop backends when ControlPlane runs against an isolated state dir
// unless explicitly scoped to an isolated test server or AllowLiveBackends is set.
func (c *ControlPlane) ValidateIsolation() error {
	if !IsIsolatedStateDir(c.Root) || c.Factory != nil || c.AllowLiveBackends {
		return nil
	}
	switch c.Backend {
	case "":
		return term.Errf(term.CodeGuard, "refusing to use unscoped live terminal backends with isolated state dir %s: pass --backend tmux -L <private-socket> (or --allow-live-backends)", c.Root)
	case "tmux":
		if strings.TrimSpace(c.Socket) == "" {
			return term.Errf(term.CodeGuard, "refusing to use the default live tmux server with isolated state dir %s: pass -L <private-socket> (or --allow-live-backends)", c.Root)
		}
	case "iterm2":
		return term.Errf(term.CodeGuard, "refusing to use live iTerm2 with isolated state dir %s (pass --allow-live-backends to override)", c.Root)
	case "hc":
		if strings.TrimSpace(os.Getenv("HC_SESSION")) == "" || strings.TrimSpace(os.Getenv("HC_SOCKET")) != "" {
			return term.Errf(term.CodeGuard, "refusing to use the live Herdr core with isolated state dir %s: set HC_SESSION=termctl-test-* and unset HC_SOCKET (or --allow-live-backends)", c.Root)
		}
	case "rex":
		if strings.TrimSpace(os.Getenv("REX_SERVER")) == "" {
			return term.Errf(term.CodeGuard, "refusing to use the live Rex server with isolated state dir %s: set REX_SERVER to a private socket (or --allow-live-backends)", c.Root)
		}
	}
	return nil
}

// OpenBackend opens a backend by name/socket or via Factory when configured.
func (c *ControlPlane) OpenBackend(paneID, backend string, ref map[string]string) (term.Backend, error) {
	scoped, err := c.validateScopedBackend(paneID, backend, ref)
	if err != nil {
		return nil, err
	}
	backend = scoped
	if c.Factory != nil {
		return c.Factory(paneID, ref)
	}
	if IsIsolatedStateDir(c.Root) && !c.AllowLiveBackends {
		eff := backend
		if eff == "" {
			if prefix, _, ok := strings.Cut(paneID, ":"); ok && isKnownBackend(prefix) {
				eff = prefix
			} else if ref != nil && ref["backend"] != "" {
				eff = ref["backend"]
			} else {
				eff = c.Backend
			}
		}
		tmuxWithSocket := eff == "tmux" && (strings.TrimSpace(c.Socket) != "" || (ref != nil && strings.TrimSpace(ref["socket_path"]) != ""))
		if !tmuxWithSocket {
			if err := c.ValidateIsolation(); err != nil {
				return nil, err
			}
		}
	}
	if c.Socket != "" && (backend == "" || backend == "tmux") {
		r := copyMap(ref)
		if r == nil {
			r = map[string]string{}
		}
		if r["socket_path"] == "" {
			return term.Make("tmux", c.Socket, "")
		}
	}
	return OpenRecordedBackend(nil, paneID, backend, ref)
}

// ListAllPanes enumerates live panes across every available terminal backend, or only c.Backend if scoped.
func (c *ControlPlane) ListAllPanes() ([]FleetPaneInfo, []string) {
	if c.Factory != nil {
		b, err := c.Factory("", nil)
		if err != nil {
			return nil, []string{err.Error()}
		}
		return c.collectBackend(b)
	}
	if err := c.ValidateIsolation(); err != nil {
		return nil, []string{err.Error()}
	}
	names := term.BackendNames
	if c.Backend != "" {
		names = []string{c.Backend}
	}
	var out []FleetPaneInfo
	var warns []string
	for _, name := range names {
		if name == "ghostty" {
			continue
		}
		sock := ""
		if name == "tmux" {
			sock = c.Socket
		}
		b, err := term.Make(name, sock, "")
		if err != nil {
			if c.Backend != "" {
				warns = append(warns, name+": "+err.Error())
			}
			continue
		}
		if !b.Available() {
			continue
		}
		panes, bwarns := c.collectBackend(b)
		out = append(out, panes...)
		warns = append(warns, bwarns...)
	}
	return out, warns
}

func (c *ControlPlane) collectBackend(b term.Backend) ([]FleetPaneInfo, []string) {
	panes, err := b.ListPanes()
	if err != nil {
		return nil, []string{b.Name() + ": " + err.Error()}
	}
	FillStatus(NewOps(b, nil, c.Clock, c.Root), panes)
	ref := b.ServerRef()
	if ref == nil {
		ref = map[string]string{}
	}
	ref["backend"] = b.Name()
	out := make([]FleetPaneInfo, 0, len(panes))
	for _, p := range panes {
		out = append(out, FleetPaneInfo{
			Address: p.Address(),
			ID:      p.ID,
			Backend: b.Name(),
			Harness: HarnessName(p),
			Title:   p.Title,
			Label:   p.Label,
			Folder:  p.Folder,
			Status:  p.Status,
			Self:    p.IsSelf,
			Ref:     copyMap(ref),
		})
	}
	return out, nil
}

// ScopeSummary describes one active attached scope for control-plane tree views.
type ScopeSummary struct {
	ID           string  `json:"id"`
	Name         string  `json:"name"`
	About        string  `json:"about,omitempty"`
	Note         string  `json:"note,omitempty"`
	Project      string  `json:"project,omitempty"`
	Owner        string  `json:"owner,omitempty"`
	Pane         string  `json:"pane,omitempty"`
	Harness      string  `json:"harness,omitempty"`
	State        string  `json:"state"`
	SubDepth     int     `json:"sub_depth,omitempty"`
	Badge        string  `json:"badge,omitempty"`
	LastProgress string  `json:"last_progress,omitempty"`
	IdleSince    float64 `json:"idle_since,omitempty"`
	Created      float64 `json:"created,omitempty"`
	HasDialog    bool    `json:"has_dialog,omitempty"`
}

// TaskSummary describes one open (non-closed) task for control-plane tree views.
type TaskSummary struct {
	ID        string  `json:"id"`
	Title     string  `json:"title"`
	Status    string  `json:"status"`
	Owner     string  `json:"owner,omitempty"`
	Pane      string  `json:"pane,omitempty"`
	Parent    string  `json:"parent,omitempty"`
	Scope     string  `json:"scope,omitempty"`
	Harness   string  `json:"harness,omitempty"`
	SubDepth  int     `json:"sub_depth,omitempty"`
	Summary   string  `json:"summary,omitempty"`
	Started   float64 `json:"started,omitempty"`
	Ended     float64 `json:"ended,omitempty"`
	HasDialog bool    `json:"has_dialog,omitempty"`
}

// ChannelHealth summarizes outbound chat-bridge queue health.
type ChannelHealth struct {
	Threads       int    `json:"threads"`
	PendingOutbox int    `json:"pending_outbox"`
	FailedOutbox  int    `json:"failed_outbox"`
	LastError     string `json:"last_error,omitempty"`
}

// DialogInspectResult holds the parsed live dialog and raw tail lines for a pane.
type DialogInspectResult struct {
	Target  string   `json:"target"`
	Pane    string   `json:"pane"`
	Harness string   `json:"harness"`
	Dialog  *Dialog  `json:"dialog,omitempty"`
	Lines   []string `json:"lines,omitempty"`
}

// SnapshotOpts controls which slices SnapshotWithOpts gathers.
type SnapshotOpts struct {
	Project          string
	IncludeAllInbox  bool
	IncludeDoneBoard bool
	IncludeFleet     bool
}

// ControlSnapshot holds the unified Inbox, Board, coordinator/scope/task tree, channel health, and optional Fleet state.
type ControlSnapshot struct {
	Inbox         []UnifiedInboxItem `json:"inbox"`
	Board         []*BoardItem       `json:"board"`
	Fleet         []FleetPaneInfo    `json:"fleet"`
	Coordinators  []*Coordinator     `json:"coordinators"`
	Scopes        []ScopeSummary     `json:"scopes"`
	Tasks         []TaskSummary      `json:"tasks"`
	Channels      ChannelHealth      `json:"channels"`
	FleetIncluded bool               `json:"fleet_included"`
	Warnings      []string           `json:"warnings,omitempty"`
	UpdatedAt     time.Time          `json:"updated_at"`
}

// Snapshot gathers Inbox, Board, coordinator/scope/task tree, channel health, and all-backend Fleet state.
func (c *ControlPlane) Snapshot(project string, includeAllInbox, includeDoneBoard bool) (ControlSnapshot, error) {
	return c.SnapshotWithOpts(SnapshotOpts{
		Project:          project,
		IncludeAllInbox:  includeAllInbox,
		IncludeDoneBoard: includeDoneBoard,
		IncludeFleet:     true,
	})
}

// SnapshotWithOpts gathers ControlSnapshot while skipping backend Fleet polling when IncludeFleet is false.
func (c *ControlPlane) SnapshotWithOpts(opts SnapshotOpts) (ControlSnapshot, error) {
	reg := c.Registry()
	d, err := reg.Read()
	if err != nil {
		return ControlSnapshot{}, err
	}
	inbox, err := c.Inbox().UnifiedInbox(reg, opts.IncludeAllInbox, opts.Project)
	if err != nil {
		return ControlSnapshot{}, err
	}
	boardAll, err := c.Board().List(opts.Project, "")
	if err != nil {
		return ControlSnapshot{}, err
	}
	board := []*BoardItem{}
	for _, it := range boardAll {
		if !opts.IncludeDoneBoard && it.Status == "done" {
			continue
		}
		board = append(board, it)
	}
	coords, scopes, tasks := summarizeRegistry(d)
	chHealth := summarizeChannelHealth(c.Channels())

	var fleet []FleetPaneInfo
	var warns []string
	if opts.IncludeFleet {
		fleet, warns = c.ListAllPanes()
		if fleet == nil {
			fleet = []FleetPaneInfo{}
		}
	}
	if inbox == nil {
		inbox = []UnifiedInboxItem{}
	}
	if coords == nil {
		coords = []*Coordinator{}
	}
	if scopes == nil {
		scopes = []ScopeSummary{}
	}
	if tasks == nil {
		tasks = []TaskSummary{}
	}
	return ControlSnapshot{
		Inbox:         inbox,
		Board:         board,
		Fleet:         fleet,
		Coordinators:  coords,
		Scopes:        scopes,
		Tasks:         tasks,
		Channels:      chHealth,
		FleetIncluded: opts.IncludeFleet,
		Warnings:      warns,
		UpdatedAt:     time.Now(),
	}, nil
}

func summarizeRegistry(d *Data) ([]*Coordinator, []ScopeSummary, []TaskSummary) {
	if d == nil {
		return []*Coordinator{}, []ScopeSummary{}, []TaskSummary{}
	}
	coords := make([]*Coordinator, 0, len(d.Coordinators))
	for _, co := range d.Coordinators {
		if co != nil {
			coords = append(coords, co)
		}
	}
	sortCoordinators(coords)

	scopes := make([]ScopeSummary, 0, len(d.Scopes))
	for _, s := range d.Scopes {
		if s == nil || s.Dropped {
			continue
		}
		ss := ScopeSummary{
			ID:      s.ID,
			Name:    s.Name,
			About:   s.About,
			Note:    parseNoteFromAbout(s.About),
			Project: s.Project,
			Badge:   s.Badge,
			Created: s.Created,
			State:   "dropped",
		}
		if l := d.Leases[s.Lease]; l != nil {
			ss.Owner = l.Owner
			ss.Pane = l.Pane
			ss.Harness = l.Harness
			ss.State = l.State
			ss.SubDepth = l.SubDepth
			ss.IdleSince = l.IdleSince
			ss.HasDialog = l.Dialog != nil
			if l.Progress != nil {
				ss.LastProgress = l.Progress.Text
			}
		}
		scopes = append(scopes, ss)
	}
	sort.Slice(scopes, func(i, j int) bool { return scopes[i].Name < scopes[j].Name })

	tasks := make([]TaskSummary, 0, len(d.Jobs))
	for _, j := range d.Jobs {
		if j == nil || j.Closed {
			continue
		}
		ts := TaskSummary{
			ID:      j.ID,
			Title:   j.Title,
			Status:  j.Status,
			Summary: j.Summary,
			Started: j.Started,
			Ended:   j.Ended,
		}
		if l := d.Leases[j.Lease]; l != nil {
			ts.Owner = l.Owner
			ts.Pane = l.Pane
			ts.Scope = l.Scope
			ts.Harness = l.Harness
			ts.SubDepth = l.SubDepth
			ts.HasDialog = l.Dialog != nil
			if ts.Ended == 0 && l.Ended > 0 {
				ts.Ended = l.Ended
			}
			if l.Parent != "" {
				if pl := d.Leases[l.Parent]; pl != nil {
					ts.Parent = pl.Job
				}
			}
		}
		tasks = append(tasks, ts)
	}
	sort.Slice(tasks, func(i, j int) bool { return tasks[i].ID < tasks[j].ID })
	return coords, scopes, tasks
}

func summarizeChannelHealth(store *ChannelStore) ChannelHealth {
	var h ChannelHealth
	if store == nil {
		return h
	}
	d, err := store.Read()
	if err != nil || d == nil {
		return h
	}
	h.Threads = len(d.Threads)
	var newestErrAt float64
	for _, item := range d.Outbox {
		if item == nil {
			continue
		}
		switch item.Status {
		case "pending", "claimed":
			h.PendingOutbox++
			if item.Attempts > 0 && item.LastError != "" {
				h.FailedOutbox++
				if item.UpdatedAt >= newestErrAt {
					newestErrAt = item.UpdatedAt
					h.LastError = item.LastError
				}
			}
		case "failed", "dead":
			h.FailedOutbox++
			if item.LastError != "" && item.UpdatedAt >= newestErrAt {
				newestErrAt = item.UpdatedAt
				h.LastError = item.LastError
			}
		}
	}
	return h
}

// InspectDialog resolves a task, scope, lease, or pane target, captures the screen tail, and parses any open dialog.
func (c *ControlPlane) InspectDialog(target string) (*DialogInspectResult, error) {
	target = strings.TrimSpace(target)
	if target == "" {
		return nil, term.UsageErr("dialog target is required")
	}
	paneID := target
	backend := ""
	leaseID := ""
	var ref map[string]string
	if d, err := c.Registry().Read(); err == nil && d != nil {
		if j := d.Jobs[target]; j != nil {
			if l := d.Leases[j.Lease]; l != nil && l.Pane != "" {
				paneID = l.Pane
				leaseID = l.ID
				ref = copyMap(l.Ref)
			}
		} else if l := d.Leases[target]; l != nil && l.Pane != "" {
			paneID = l.Pane
			leaseID = l.ID
			ref = copyMap(l.Ref)
		} else if sc := d.Scopes[target]; sc != nil {
			if l := d.Leases[sc.Lease]; l != nil && l.Pane != "" {
				paneID = l.Pane
				leaseID = l.ID
				ref = copyMap(l.Ref)
			}
		} else {
			for _, sc := range d.Scopes {
				if sc != nil && sc.Name == target {
					if l := d.Leases[sc.Lease]; l != nil && l.Pane != "" {
						paneID = l.Pane
						leaseID = l.ID
						ref = copyMap(l.Ref)
					}
					break
				}
			}
		}
	}
	if ref != nil {
		backend = ref["backend"]
	}
	b, p, err := c.resolvePane(paneID, backend, ref)
	if err != nil {
		return nil, err
	}
	at := c.now()
	lines, err := b.Capture(p, screenLines(p))
	if err != nil {
		return nil, err
	}
	prof := ForProcess(p.Process)
	dlg := readPaneDialog(b, p, prof, lines)

	// Reconcile stale DialogMark when the live screen proves the dialog passed or changed.
	if dNow, rerr := c.Registry().Read(); rerr == nil && dNow != nil {
		var cl *Lease
		if leaseID != "" {
			cl = dNow.Leases[leaseID]
		}
		if cl == nil {
			cl = activeLeaseForPane(dNow, p.ID, b.ServerRef())
		}
		cleared := dlg == nil && (isShell(p.Process) || (prof.ReadInput != nil && prof.ReadInput(lines) != nil))
		replaced := dlg != nil && cl != nil && cl.Dialog != nil && cl.Dialog.Fingerprint != dlg.Fingerprint
		if cl != nil && cl.State == "active" && cl.Dialog != nil && at >= cl.AnsweredAt && (cleared || replaced) {
			targetLeaseID := cl.ID
			_ = c.Registry().Update(func(data *Data) error {
				l := data.Leases[targetLeaseID]
				if l == nil || l.State != "active" || l.Dialog == nil || at < l.AnsweredAt {
					return nil
				}
				if cleared {
					l.Dialog = nil
				} else if replaced {
					l.Dialog = &DialogMark{
						Fingerprint: dlg.Fingerprint,
						Question:    dlg.Question,
						Since:       c.now(),
					}
				}
				return nil
			})
		}
	}

	tail := lines
	if len(tail) > 24 {
		tail = tail[len(tail)-24:]
	}
	return &DialogInspectResult{
		Target:  target,
		Pane:    p.ID,
		Harness: HarnessName(p),
		Dialog:  dlg,
		Lines:   tail,
	}, nil
}

// SetCoordinatorOpts configures SetCoordinatorWithOpts.
type SetCoordinatorOpts struct {
	Pane        string
	Ref         map[string]string
	Active      bool
	Name        string
	Lead        *bool
	Parent      *string
	Note        string
	Context     string
	Project     string
	RequireLive bool
}

// SetCoordinator toggles meta-coordinator state for a pane directly in registry.json.
func (c *ControlPlane) SetCoordinator(paneID string, active bool, note, context, project string) (*Coordinator, bool, error) {
	return c.SetCoordinatorWithOpts(SetCoordinatorOpts{
		Pane:    paneID,
		Active:  active,
		Note:    note,
		Context: context,
		Project: project,
	})
}

// SetCoordinatorWithOpts toggles or updates meta-coordinator fields (including name, lead, parent, ref)
// directly in registry.json using the same invariants as CoordinatorOn/CoordinatorOff.
func (c *ControlPlane) SetCoordinatorWithOpts(opts SetCoordinatorOpts) (*Coordinator, bool, error) {
	paneID := strings.TrimSpace(opts.Pane)
	if paneID == "" {
		return nil, false, term.UsageErr("pane id is required")
	}
	ref := copyRef(opts.Ref)
	proj := strings.TrimSpace(opts.Project)
	if b, p, err := c.resolvePane(paneID, "", ref); err == nil && p != nil {
		paneID = p.ID
		if len(ref) == 0 {
			ref = copyRef(b.ServerRef())
		}
		if proj == "" {
			proj = ProjectOf(p)
		}
	} else if opts.Active && opts.RequireLive {
		return nil, false, err
	}
	reg := c.Registry()
	now := c.Clock.Now()
	var saved *Coordinator
	wasActive := false
	err := reg.Update(func(d *Data) error {
		if !opts.Active {
			if prev := d.Coordinators[paneID]; prev != nil {
				wasActive = true
				delete(d.Coordinators, paneID)
				clearCoordinatorParent(d.Coordinators, paneID)
			}
			if prev := d.Leads[paneID]; prev != nil {
				wasActive = true
				delete(d.Leads, paneID)
			}
			return nil
		}
		coord, existed, err := applyCoordinatorUpdate(d, paneID, ref, CoordinatorOpts{
			Name:    opts.Name,
			Lead:    opts.Lead,
			Parent:  opts.Parent,
			Note:    opts.Note,
			Context: opts.Context,
			Project: proj,
		}, now)
		if err != nil {
			return err
		}
		wasActive = existed
		saved = coord
		return nil
	})
	if err != nil {
		return nil, false, err
	}
	return saved, wasActive, nil
}

// DeliverAskReply pushes a wake-up message to the asking pane if it is not waiting synchronously.
func (c *ControlPlane) DeliverAskReply(it *AskItem) {
	if it == nil || it.Pane == "" || ProcessAlive(it.WaiterPID) {
		return
	}
	b, err := c.OpenBackend(it.Pane, it.Backend, it.Ref)
	if err != nil {
		_ = c.Inbox().SetDeliverError(it.ID, err.Error())
		return
	}
	panes, err := b.ListPanes()
	if err != nil {
		_ = c.Inbox().SetDeliverError(it.ID, err.Error())
		return
	}
	pane, err := term.Resolve(panes, it.Pane)
	if err != nil {
		_ = c.Inbox().SetDeliverError(it.ID, err.Error())
		return
	}
	if c.Sender != nil && c.Sender.ID == pane.ID {
		return
	}
	ops := NewOps(b, c.Sender, c.Clock, c.Root)
	if ops.From == "" {
		ops.From = "inbox"
	}
	ops.Task = it.TaskID
	ops.Project = it.Project
	mo := MsgOpts{Timeout: DefaultTimeout}
	if c.Sender == nil {
		mo.Tag = SenderTag("inbox")
	}
	if _, err := ops.Msg(pane, FormatReplyNotice(it), mo); err != nil {
		_ = c.Inbox().SetDeliverError(it.ID, err.Error())
	}
}

// ReplyAsk resolves an AskItem and delivers the reply notice when notify is true.
func (c *ControlPlane) ReplyAsk(id string, opts ReplyOpts, notify bool) (*AskItem, error) {
	it, err := c.Inbox().Reply(id, opts)
	if err != nil {
		return nil, err
	}
	if notify {
		c.DeliverAskReply(it)
	}
	return it, nil
}

// DismissAsk dismisses an AskItem.
func (c *ControlPlane) DismissAsk(id, by string) (*AskItem, error) {
	return c.Inbox().Dismiss(id, by)
}

// AnswerDialog resolves an open pane dialog as the human operator.
func (c *ControlPlane) AnswerDialog(target, expectFP string, choice int, persist bool) (*Answered, *term.Pane, error) {
	return ResolveDialogOperator(c.Registry(), func(pane string, ref map[string]string) (term.Backend, error) {
		return c.OpenBackend(pane, "", ref)
	}, target, AnswerOpts{N: choice, Expect: expectFP, Persist: persist}, c.Clock)
}

// DenyDialog cancels an open pane dialog with Esc as the human operator.
func (c *ControlPlane) DenyDialog(target, expectFP string) (*Answered, *term.Pane, error) {
	return ResolveDialogOperator(c.Registry(), func(pane string, ref map[string]string) (term.Backend, error) {
		return c.OpenBackend(pane, "", ref)
	}, target, AnswerOpts{Deny: true, Expect: expectFP}, c.Clock)
}

// ReleaseBoard updates a board item's status as operator.
func (c *ControlPlane) ReleaseBoard(id, status, summary string) (*BoardItem, error) {
	return c.Board().Release(id, BoardReleaseOpts{Status: status, Summary: summary, Force: true})
}

func (c *ControlPlane) resolvePane(paneID, backend string, ref map[string]string) (term.Backend, *term.Pane, error) {
	b, err := c.OpenBackend(paneID, backend, ref)
	if err != nil {
		return nil, nil, err
	}
	panes, err := b.ListPanes()
	if err != nil {
		return nil, nil, err
	}
	p, err := term.Resolve(panes, paneID)
	if err != nil && backend != "" && !strings.Contains(paneID, ":") {
		if p2, err2 := term.Resolve(panes, backend+":"+paneID); err2 == nil {
			return b, p2, nil
		}
	}
	if err != nil {
		return nil, nil, err
	}
	return b, p, nil
}

// ReadPane captures the last n lines of a pane.
func (c *ControlPlane) ReadPane(paneID, backend string, ref map[string]string, lines int) ([]string, error) {
	b, p, err := c.resolvePane(paneID, backend, ref)
	if err != nil {
		return nil, err
	}
	return b.Capture(p, lines)
}

// CapturePaneRaw returns the backend, pane, plain lines, and optional styled screen for rendering.
func (c *ControlPlane) CapturePaneRaw(paneID, backend string, ref map[string]string, lines int) (term.Backend, *term.Pane, []string, []term.StyledLine, error) {
	b, p, err := c.resolvePane(paneID, backend, ref)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	if sc, ok := b.(term.StyledCapturer); ok {
		if st, serr := sc.CaptureStyled(p, lines); serr == nil {
			return b, p, nil, st, nil
		}
	}
	raw, err := b.Capture(p, lines)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	return b, p, raw, nil, nil
}

// SendPane sends a tagged operator message to a pane.
func (c *ControlPlane) SendPane(paneID, backend string, ref map[string]string, text string) error {
	clean := strings.TrimSpace(SanitizeTerminalText(text))
	if clean == "" {
		return term.UsageErr("message text is required")
	}
	b, p, err := c.resolvePane(paneID, backend, ref)
	if err != nil {
		return err
	}
	ops := NewOps(b, c.Sender, c.Clock, c.Root)
	if ops.From == "" {
		ops.From = "operator"
	}
	mo := MsgOpts{Timeout: DefaultTimeout}
	if c.Sender == nil {
		mo.Tag = SenderTag("operator")
	}
	_, err = ops.Msg(p, clean, mo)
	return err
}

// InterruptPane sends an interrupt key to a pane.
func (c *ControlPlane) InterruptPane(paneID, backend string, ref map[string]string) error {
	b, p, err := c.resolvePane(paneID, backend, ref)
	if err != nil {
		return err
	}
	ops := NewOps(b, c.Sender, c.Clock, c.Root)
	if ops.From == "" {
		ops.From = "operator"
	}
	_, _, err = ops.Interrupt(p, "")
	return err
}

// ArchiveTask archives a single task record without closing its pane.
func (c *ControlPlane) ArchiveTask(id string, force bool) (*Task, error) {
	return ArchiveTask(c.Registry(), c.Clock, id, force)
}

// ArchiveAllSettledTasks archives all non-closed terminal tasks without closing any pane.
func (c *ControlPlane) ArchiveAllSettledTasks() ([]string, error) {
	return ArchiveAllSettledTasks(c.Registry(), c.Clock)
}

// ArchiveScope ends a scope's active lease (if any) and marks it dropped without closing its pane.
func (c *ControlPlane) ArchiveScope(target string) (*ScopeView, error) {
	return ArchiveScope(c.Registry(), c.Clock, target)
}

func (c *ControlPlane) discoverLiveSetsFor(ctx context.Context, only map[string]bool) ([]BackendLiveSet, string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	var sets []BackendLiveSet
	var labels []string
	checkDown := func(b term.Backend) (BackendLiveSet, string, bool) {
		name := b.Name()
		if sd, ok := b.(term.StopDetector); ok {
			if stopped, ref := sd.ConfirmedStopped(); stopped {
				return BackendLiveSet{
					Name:   name,
					Prefix: name + ":",
					Ref:    ref,
					Live:   map[string]bool{},
				}, name + "(stopped)", true
			}
		}
		if ud, ok := b.(term.UnreachableSocketDetector); ok {
			if down, ref := ud.SocketDown(); down {
				return BackendLiveSet{
					Name:            name,
					Prefix:          name + ":",
					Ref:             ref,
					Live:            map[string]bool{},
					UnreachableOnly: true,
				}, name + "(unreachable)", true
			}
		}
		return BackendLiveSet{}, "", false
	}
	probeOne := func(b term.Backend) (BackendLiveSet, string, bool) {
		if b.Available() {
			panes, err := term.ListLive(b)
			if err != nil {
				// Skip unreachable backends unless confirmed stopped or socket-down so live panes are never wrongly marked lost.
				return checkDown(b)
			}
			live := make(map[string]bool, len(panes))
			for _, p := range panes {
				live[p.ID] = true
			}
			name := b.Name()
			return BackendLiveSet{
				Name:   name,
				Prefix: name + ":",
				Ref:    b.ServerRef(),
				Live:   live,
			}, name, true
		}
		return checkDown(b)
	}
	type probeResult struct {
		set   BackendLiveSet
		label string
		ok    bool
	}
	probe := func(b term.Backend) error {
		if b == nil {
			return nil
		}
		if only != nil && !only[b.Name()] {
			return nil
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		ch := make(chan probeResult, 1)
		go func() {
			set, label, ok := probeOne(b)
			ch <- probeResult{set: set, label: label, ok: ok}
		}()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case r := <-ch:
			if r.ok {
				sets = append(sets, r.set)
				labels = append(labels, r.label)
			}
			return nil
		}
	}
	if c.Factory != nil {
		if err := ctx.Err(); err != nil {
			return nil, "", err
		}
		if b, err := c.Factory("", nil); err == nil && b != nil {
			if err := probe(b); err != nil {
				return nil, "", err
			}
		}
	} else if c.ValidateIsolation() == nil {
		names := term.BackendNames
		if c.Backend != "" {
			names = []string{c.Backend}
		}
		for _, name := range names {
			if name == "ghostty" {
				continue
			}
			if only != nil && !only[name] {
				continue
			}
			if err := ctx.Err(); err != nil {
				return nil, "", err
			}
			sock := ""
			if name == "tmux" {
				sock = c.Socket
			}
			b, err := term.Make(name, sock, "")
			if err != nil {
				continue
			}
			if err := probe(b); err != nil {
				return nil, "", err
			}
		}
	}
	label := "retention"
	if len(labels) > 0 {
		label = strings.Join(labels, "+")
	}
	return sets, label, nil
}

// RunGC executes the 3-stage GC pass across registry, board, and inbox stores.
func (c *ControlPlane) RunGC(opts GCOptions) (*GCResult, error) {
	return c.RunGCContext(context.Background(), opts)
}

// RunGCContext executes the 3-stage GC pass, aborting promptly when ctx is canceled.
func (c *ControlPlane) RunGCContext(ctx context.Context, opts GCOptions) (*GCResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var sets []BackendLiveSet
	label := "retention"
	hasStage23 := opts.ArchiveAfter > 0 || opts.ArchiveSettled || opts.PurgeAfter > 0
	if !opts.SkipLiveCheck {
		var err error
		if opts.OnlyReferencedBackends {
			d, err := c.Registry().Read()
			if err != nil {
				return nil, err
			}
			refs := referencedBackends(d, c.now())
			if len(refs) == 0 && !hasStage23 {
				return &GCResult{DryRun: opts.DryRun, Backend: "idle"}, nil
			}
			sets, label, err = c.discoverLiveSetsFor(ctx, refs)
			if err != nil {
				return nil, err
			}
			if len(sets) == 0 && !hasStage23 {
				return &GCResult{DryRun: opts.DryRun, Backend: label}, nil
			}
		} else {
			sets, label, err = c.discoverLiveSetsFor(ctx, nil)
			if err != nil {
				return nil, err
			}
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	res, err := runRegistryGC(c.Registry(), c.Clock, label, sets, opts)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return res, err
	}
	if opts.PurgeAfter > 0 {
		cutoff := c.now() - opts.PurgeAfter.Seconds()
		purgedBoard, berr := c.Board().PurgeDone(cutoff, opts.DryRun)
		if berr != nil {
			return res, berr
		}
		purgedInbox, ierr := c.Inbox().PurgeResolved(cutoff, opts.DryRun)
		if ierr != nil {
			return res, ierr
		}
		res.PurgedBoard = purgedBoard
		res.PurgedInbox = purgedInbox
	}
	return res, nil
}
