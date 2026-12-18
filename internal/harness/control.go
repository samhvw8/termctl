package harness

import (
	"fmt"
	"os"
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
	Factory           func(paneID string, ref map[string]string) (term.Backend, error)
	Sender            *term.Pane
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

func (c *ControlPlane) newTasks(b term.Backend, sender *term.Pane) *Tasks {
	return &Tasks{
		Reg:         c.Registry(),
		Backend:     b,
		Sender:      sender,
		Clock:       c.Clock,
		BatchWindow: DefaultBatchWindow,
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

// ControlSnapshot holds the unified Inbox, Board, and Fleet state.
type ControlSnapshot struct {
	Inbox     []UnifiedInboxItem `json:"inbox"`
	Board     []*BoardItem       `json:"board"`
	Fleet     []FleetPaneInfo    `json:"fleet"`
	Warnings  []string           `json:"warnings,omitempty"`
	UpdatedAt time.Time          `json:"updated_at"`
}

// Snapshot gathers Inbox, Board, and all-backend Fleet state.
func (c *ControlPlane) Snapshot(project string, includeAllInbox, includeDoneBoard bool) (ControlSnapshot, error) {
	inbox, err := c.Inbox().UnifiedInbox(c.Registry(), includeAllInbox, project)
	if err != nil {
		return ControlSnapshot{}, err
	}
	boardAll, err := c.Board().List(project, "")
	if err != nil {
		return ControlSnapshot{}, err
	}
	var board []*BoardItem
	for _, it := range boardAll {
		if !includeDoneBoard && it.Status == "done" {
			continue
		}
		board = append(board, it)
	}
	fleet, warns := c.ListAllPanes()
	return ControlSnapshot{
		Inbox:     inbox,
		Board:     board,
		Fleet:     fleet,
		Warnings:  warns,
		UpdatedAt: time.Now(),
	}, nil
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
