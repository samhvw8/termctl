package harness

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/samhvw8/termctl/internal/term"
)

// HookInput holds the subset of Claude Code, Codex, and agy hook JSON payloads read by RunHook.
type HookInput struct {
	SessionID         string `json:"session_id"`
	ConversationID    string `json:"conversationId"`
	Source            string `json:"source"`
	HookEventName     string `json:"hook_event_name"`
	Harness           string `json:"harness"`
	TranscriptPath    string `json:"transcript_path"`
	AgyTranscriptPath string `json:"agy_transcript_path"`
	DirectTranscript  string `json:"transcriptPath"`
	Cwd               string `json:"cwd"`
	Prompt            string `json:"prompt"`
}

// HookOpts configures RunHook.
type HookOpts struct {
	Root   string
	Format string // "claude" (default) or "agy"
	Getenv func(string) string
	Now    func() float64
}

type hookState struct {
	CheckpointCount int     `json:"checkpoint_count"`
	RestoredAt      float64 `json:"restored_at"`
}

type funcClock struct {
	now func() float64
}

func (c funcClock) Now() float64 { return c.now() }
func (funcClock) Sleep(float64)  {}

type hookRoleKind int

const (
	hookRoleNone hookRoleKind = iota
	hookRoleLeadRouter
	hookRoleSubCoordinator
	hookRoleAreaLead
	hookRoleManagedWorker
	hookRoleFactoryWorker
)

type hookRole struct {
	kind           hookRoleKind
	standalone     bool
	name           string
	project        string
	note           string
	reportsTo      string
	reportsToLabel string
	subCoords      []string
	leads          []string
	openTasks      []string
	taskID         string
	taskTitle      string
	scopeName      string
	boardClaims    []*BoardItem
}

var (
	noteAboutRe    = regexp.MustCompile(`(?i)\bnote:\s*([^;\n]+)`)
	unsafeKeyChars = regexp.MustCompile(`[^A-Za-z0-9._-]+`)
)

// DetectHookHarness determines the active harness ("agy", "codex", "claude", ...)
// from an explicit --format flag, HORDO_HARNESS env var, or hook JSON payload.
func DetectHookHarness(format string, raw []byte, getenv func(string) string) string {
	f := strings.ToLower(strings.TrimSpace(format))
	if f == "agy" {
		return "agy"
	}
	var in HookInput
	if trimmed := bytes.TrimSpace(raw); len(trimmed) > 0 {
		_ = json.Unmarshal(trimmed, &in)
	}
	if getenv != nil {
		if h := strings.ToLower(strings.TrimSpace(getenv("HORDO_HARNESS"))); h != "" {
			return h
		}
	}
	if h := strings.ToLower(strings.TrimSpace(in.Harness)); h != "" {
		return h
	}
	if in.AgyTranscriptPath != "" || (in.DirectTranscript != "" && in.TranscriptPath == "") {
		return "agy"
	}
	if f != "" {
		return f
	}
	return "claude"
}

// RunHook evaluates a zero-IPC coordinator/area-lead reminder hook and returns encoded JSON
// (or empty string when the caller pane should stay silent).
func RunHook(event string, raw []byte, opts HookOpts) (string, error) {
	hookEventName, ok := canonicalHookEvent(event)
	if !ok {
		return "", term.UsageErr("unknown hook event %q (want session-start, prompt, or post-compact)", event)
	}
	format := strings.ToLower(strings.TrimSpace(opts.Format))
	if format == "" {
		format = "claude"
	}
	if format != "claude" && format != "agy" {
		return "", term.UsageErr("unknown hook format %q (want claude or agy)", format)
	}
	getenv := opts.Getenv
	if getenv == nil {
		getenv = os.Getenv
	}
	now := opts.Now
	if now == nil {
		now = func() float64 { return float64(time.Now().UnixNano()) / 1e9 }
	}
	root := opts.Root
	if root == "" {
		root = DefaultRoot()
	}

	paneID := term.EnvPaneID(getenv)
	if paneID == "" {
		return "", nil
	}
	envRef := term.EnvServerRef(getenv)

	d, err := NewRegistry(root).Read()
	if err != nil {
		// Fail-open so a hook never blocks a user session.
		return "", nil
	}
	var in HookInput
	if trimmed := bytes.TrimSpace(raw); len(trimmed) > 0 {
		_ = json.Unmarshal(trimmed, &in)
	}
	hookDir := strings.TrimSpace(in.Cwd)
	if hookDir == "" && d != nil {
		if c := d.Coordinators[paneID]; c != nil && envMatchesRef(c.Ref, envRef) && strings.TrimSpace(c.Project) != "" {
			hookDir = c.Project
		} else if ld := d.Leads[paneID]; ld != nil && envMatchesRef(ld.Ref, envRef) && strings.TrimSpace(ld.Project) != "" {
			hookDir = ld.Project
		} else {
			for _, l := range d.Leases {
				if l != nil && l.State == "active" && l.Owner == paneID && envMatchesRef(l.OwnerRef, envRef) && strings.TrimSpace(l.Project) != "" {
					hookDir = l.Project
					break
				}
			}
		}
	}
	if hookDir == "" {
		if wd, werr := os.Getwd(); werr == nil {
			hookDir = wd
		}
	}
	autoRoleOn := AutoRoleEnabled(hookDir, getenv)
	boardData, _ := NewBoardStore(root, funcClock{now: now}).Read()
	role := resolveHookRole(d, boardData, paneID, envRef, autoRoleOn)
	if role.kind == hookRoleNone {
		return "", nil
	}
	sessionID := in.SessionID
	if sessionID == "" {
		sessionID = in.ConversationID
	}
	detected := DetectHookHarness(opts.Format, raw, getenv)
	isAgy := detected == "agy"
	transcriptPath := in.AgyTranscriptPath
	if transcriptPath == "" {
		transcriptPath = in.DirectTranscript
	}

	statePath := filepath.Join(root, "hook-state", safeStateKey(sessionID, paneID)+".json")
	fullRestore := event == "session-start" || event == "post-compact"
	cpCount, hasTranscript := countAgyCheckpoints(transcriptPath)
	if fullRestore {
		if hasTranscript {
			writeHookState(statePath, hookState{CheckpointCount: cpCount, RestoredAt: now()})
		}
	} else {
		prev, exists := readHookState(statePath)
		if hasTranscript {
			if (!exists && cpCount > 0) || (exists && cpCount > prev.CheckpointCount) {
				fullRestore = true
				writeHookState(statePath, hookState{CheckpointCount: cpCount, RestoredAt: now()})
			} else if !exists && sessionID != "" {
				writeHookState(statePath, hookState{CheckpointCount: 0, RestoredAt: now()})
			}
		}
	}

	var text string
	if fullRestore {
		text = renderFullRestore(role, isAgy)
	} else {
		text = renderCompactAnchor(role, isAgy)
	}
	if text == "" {
		return "", nil
	}
	return encodeHookOutput(format, hookEventName, text)
}

func canonicalHookEvent(event string) (string, bool) {
	switch event {
	case "session-start":
		return "SessionStart", true
	case "prompt":
		return "UserPromptSubmit", true
	case "post-compact":
		return "PostCompact", true
	default:
		return "", false
	}
}

func envMatchesRef(stored, envRef map[string]string) bool {
	if stored["core_id"] != "" && envRef["core_id"] != "" {
		return stored["core_id"] == envRef["core_id"]
	}
	if envRef["pid"] != "" && stored["pid"] != "" {
		return stored["pid"] == envRef["pid"]
	}
	return true
}

func shortProjectLabel(project string) string {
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

func formatOwnerLabel(d *Data, ownerPane string) string {
	ownerPane = strings.TrimSpace(ownerPane)
	if ownerPane == "" {
		return ""
	}
	if d != nil {
		if c := d.Coordinators[ownerPane]; c != nil {
			label := strings.TrimSpace(c.Name)
			if label == "" {
				label = defaultCoordinatorName(c.Project)
			}
			if c.Lead {
				if label != "" {
					return fmt.Sprintf("lead %s (%s)", label, ownerPane)
				}
				return fmt.Sprintf("lead (%s)", ownerPane)
			}
			if label != "" {
				return fmt.Sprintf("%s (%s)", label, ownerPane)
			}
		}
		for _, s := range d.Scopes {
			if s == nil || s.Dropped || s.Lease == "" || s.Name == "" {
				continue
			}
			if l := d.Leases[s.Lease]; l != nil && l.State == "active" && l.Pane == ownerPane {
				return fmt.Sprintf("%s (%s)", s.Name, ownerPane)
			}
		}
	}
	return ownerPane
}

func formatListCapped(items []string, limit int) string {
	if len(items) == 0 {
		return "none"
	}
	if limit <= 0 || len(items) <= limit {
		return strings.Join(items, ", ")
	}
	return fmt.Sprintf("%s (+%d more)", strings.Join(items[:limit], ", "), len(items)-limit)
}

func formatCoordEntry(c *Coordinator, nestedLeads []string) string {
	label := strings.TrimSpace(c.Name)
	if label == "" {
		label = defaultCoordinatorName(c.Project)
	}
	if label == "" {
		label = c.Pane
	}
	var b strings.Builder
	b.WriteString(label)
	if proj := shortProjectLabel(c.Project); proj != "" && proj != label {
		fmt.Fprintf(&b, " [%s]", proj)
	}
	fmt.Fprintf(&b, " -> %s", c.Pane)
	if len(nestedLeads) > 0 {
		fmt.Fprintf(&b, " (leads: %s)", formatListCapped(nestedLeads, 4))
	}
	return b.String()
}

func formatScopeEntry(s *Scope, l *Lease, includeTarget bool) string {
	name := strings.TrimSpace(s.Name)
	if name == "" {
		name = s.ID
	}
	if !includeTarget {
		return name
	}
	proj := shortProjectLabel(s.Project)
	pane := ""
	if l != nil {
		pane = l.Pane
	}
	switch {
	case proj != "" && pane != "":
		return fmt.Sprintf("%s [%s -> %s]", name, proj, pane)
	case pane != "":
		return fmt.Sprintf("%s [-> %s]", name, pane)
	case proj != "":
		return fmt.Sprintf("%s [%s]", name, proj)
	default:
		return name
	}
}

func resolveActiveBoardClaims(board *BoardData, paneID, taskID, scopeName string) []*BoardItem {
	if board == nil {
		return nil
	}
	var claims []*BoardItem
	for _, it := range board.Items {
		if it == nil || it.Status != "claimed" || it.Claim == nil {
			continue
		}
		matched := it.Claim.Owner == paneID ||
			(taskID != "" && (it.Claim.TaskID == taskID || it.Claim.Owner == taskID)) ||
			(scopeName != "" && it.Claim.Owner == scopeName)
		if matched {
			claims = append(claims, it)
		}
	}
	sort.Slice(claims, func(i, j int) bool {
		return claims[i].ID < claims[j].ID
	})
	return claims
}

func resolveHookRole(d *Data, board *BoardData, paneID string, envRef map[string]string, autoRoleOn ...bool) hookRole {
	autoEnabled := true
	if len(autoRoleOn) > 0 {
		autoEnabled = autoRoleOn[0]
	}
	if d == nil && board == nil {
		return hookRole{}
	}
	if d == nil {
		claims := resolveActiveBoardClaims(board, paneID, "", "")
		if len(claims) > 0 {
			return hookRole{kind: hookRoleFactoryWorker, boardClaims: claims}
		}
		return hookRole{}
	}
	var heldLease *Lease
	for _, l := range d.Leases {
		if l != nil && l.State == "active" && l.Pane == paneID && envMatchesRef(l.Ref, envRef) {
			if heldLease == nil || l.SubDepth > heldLease.SubDepth || (l.SubDepth == heldLease.SubDepth && l.Started > heldLease.Started) {
				heldLease = l
			}
		}
	}
	heldTaskID := ""
	heldScopeName := ""
	if heldLease != nil {
		if heldLease.Job != "" {
			heldTaskID = heldLease.Job
		}
		if heldLease.Scope != "" {
			if s := d.Scopes[heldLease.Scope]; s != nil {
				heldScopeName = strings.TrimSpace(s.Name)
			}
		}
	}
	claims := resolveActiveBoardClaims(board, paneID, heldTaskID, heldScopeName)

	ownedScopes := make([]string, 0)
	allActiveScopes := make([]string, 0)
	scopeNamesByOwner := make(map[string][]string)
	hasLeadChild := false
	hasOwnedActiveWorker := false
	for _, s := range d.Scopes {
		if s == nil || s.Dropped || s.Lease == "" {
			continue
		}
		l := d.Leases[s.Lease]
		if l == nil || l.State != "active" {
			continue
		}
		allActiveScopes = append(allActiveScopes, formatScopeEntry(s, l, true))
		sName := strings.TrimSpace(s.Name)
		if sName == "" {
			sName = s.ID
		}
		if l.Owner != "" {
			scopeNamesByOwner[l.Owner] = append(scopeNamesByOwner[l.Owner], sName)
		}
		if l.Owner == paneID && envMatchesRef(l.OwnerRef, envRef) {
			ownedScopes = append(ownedScopes, sName)
			if l.SubDepth >= 1 {
				hasLeadChild = true
			} else {
				hasOwnedActiveWorker = true
			}
		}
	}
	for _, l := range d.Leases {
		if l == nil || l.State != "active" || l.Owner != paneID || !envMatchesRef(l.OwnerRef, envRef) {
			continue
		}
		if l.Scope != "" {
			continue // handled above with Dropped check
		}
		if l.Job != "" {
			j := d.Jobs[l.Job]
			if j == nil || j.Closed {
				continue
			}
			if l.SubDepth >= 1 {
				hasLeadChild = true
			} else {
				hasOwnedActiveWorker = true
			}
		} else {
			if l.SubDepth >= 1 {
				hasLeadChild = true
			} else {
				hasOwnedActiveWorker = true
			}
		}
	}
	sort.Strings(ownedScopes)
	sort.Strings(allActiveScopes)
	for owner := range scopeNamesByOwner {
		sort.Strings(scopeNamesByOwner[owner])
	}

	directChildCoords := make([]*Coordinator, 0)
	allOtherCoords := make([]*Coordinator, 0)
	for _, c := range d.Coordinators {
		if c == nil || c.Pane == paneID {
			continue
		}
		allOtherCoords = append(allOtherCoords, c)
		if c.Parent == paneID {
			directChildCoords = append(directChildCoords, c)
		}
	}
	sortCoordinators(directChildCoords)
	sortCoordinators(allOtherCoords)

	openTasks := make([]string, 0)
	for _, j := range d.Jobs {
		if j == nil || j.Closed {
			continue
		}
		l := d.Leases[j.Lease]
		if l == nil || l.Owner != paneID || !envMatchesRef(l.OwnerRef, envRef) {
			continue
		}
		if j.Title != "" {
			openTasks = append(openTasks, j.ID+": "+j.Title)
		} else {
			openTasks = append(openTasks, j.ID)
		}
	}
	sort.Strings(openTasks)
	if len(openTasks) > 6 {
		openTasks = openTasks[:6]
	}

	formatCoords := func(list []*Coordinator) []string {
		out := make([]string, 0, len(list))
		for _, sc := range list {
			out = append(out, formatCoordEntry(sc, scopeNamesByOwner[sc.Pane]))
		}
		return out
	}

	// 1. Explicit coordinator (Lead Router or Sub-Coordinator); auto-promoted ones respect auto-role opt-out
	// and never override an active supervised lease with SubDepth <= 1 (e.g. a reused leaf worker pane).
	if c := d.Coordinators[paneID]; c != nil && envMatchesRef(c.Ref, envRef) && (!c.Auto || (autoEnabled && (heldLease == nil || heldLease.SubDepth >= 2))) {
		if c.Lead {
			return hookRole{
				kind:        hookRoleLeadRouter,
				name:        strings.TrimSpace(c.Name),
				project:     c.Project,
				note:        c.Note,
				subCoords:   formatCoords(allOtherCoords),
				leads:       allActiveScopes,
				openTasks:   openTasks,
				boardClaims: claims,
			}
		}
		reportsTo := strings.TrimSpace(c.Parent)
		if reportsTo == "" && heldLease != nil && heldLease.Owner != "" {
			reportsTo = heldLease.Owner
		}
		return hookRole{
			kind:           hookRoleSubCoordinator,
			name:           strings.TrimSpace(c.Name),
			project:        c.Project,
			note:           c.Note,
			reportsTo:      reportsTo,
			reportsToLabel: formatOwnerLabel(d, reportsTo),
			subCoords:      formatCoords(directChildCoords),
			leads:          ownedScopes,
			openTasks:      openTasks,
			boardClaims:    claims,
		}
	}
	// 2. Implicit sub-coordinator: not itself leased, owns >= 1 active SubDepth>=1 child or child coordinator.
	if autoEnabled && heldLease == nil && (hasLeadChild || len(directChildCoords) > 0) {
		return hookRole{
			kind:        hookRoleSubCoordinator,
			subCoords:   formatCoords(directChildCoords),
			leads:       ownedScopes,
			openTasks:   openTasks,
			boardClaims: claims,
		}
	}
	// 3. Area lead: active lease held by this pane with SubDepth >= 1.
	if heldLease != nil && heldLease.SubDepth >= 1 {
		name := ""
		note := ""
		if heldLease.Scope != "" {
			if s := d.Scopes[heldLease.Scope]; s != nil {
				name = s.Name
				note = parseNoteFromAbout(s.About)
			}
		}
		if name == "" && heldLease.Job != "" {
			if j := d.Jobs[heldLease.Job]; j != nil {
				if j.Title != "" {
					name = j.Title
				} else {
					name = j.ID
				}
			}
		}
		if name == "" {
			name = heldLease.ID
		}
		return hookRole{
			kind:           hookRoleAreaLead,
			name:           name,
			note:           note,
			reportsTo:      heldLease.Owner,
			reportsToLabel: formatOwnerLabel(d, heldLease.Owner),
			openTasks:      openTasks,
			boardClaims:    claims,
		}
	}
	// 3b. Auto/implicit standalone area lead: not itself leased, auto-promoted or owns active SubDepth==0 worker(s).
	if autoEnabled && heldLease == nil {
		ld := d.Leads[paneID]
		autoMatched := ld != nil && envMatchesRef(ld.Ref, envRef)
		if autoMatched || hasOwnedActiveWorker {
			name := ""
			if autoMatched {
				name = strings.TrimSpace(ld.Name)
				if name == "" {
					name = shortProjectLabel(ld.Project)
				}
			}
			if name == "" {
				name = "lead"
			}
			return hookRole{
				kind:        hookRoleAreaLead,
				standalone:  true,
				name:        name,
				openTasks:   openTasks,
				boardClaims: claims,
			}
		}
	}
	// 4. Managed leaf worker: active lease with SubDepth == 0 and active Owner (restore-only unless holding a board claim).
	if heldLease != nil && heldLease.SubDepth == 0 && heldLease.Owner != "" {
		taskID := ""
		taskTitle := ""
		scopeName := ""
		note := ""
		if heldLease.Job != "" {
			if j := d.Jobs[heldLease.Job]; j != nil {
				taskID = j.ID
				taskTitle = j.Title
			}
		}
		if heldLease.Scope != "" {
			if s := d.Scopes[heldLease.Scope]; s != nil {
				scopeName = s.Name
				note = parseNoteFromAbout(s.About)
			}
		}
		return hookRole{
			kind:           hookRoleManagedWorker,
			note:           note,
			reportsTo:      heldLease.Owner,
			reportsToLabel: formatOwnerLabel(d, heldLease.Owner),
			taskID:         taskID,
			taskTitle:      taskTitle,
			scopeName:      scopeName,
			boardClaims:    claims,
		}
	}
	// 5. Standalone factory worker: no coordinator/lead/worker role, but holds active board claim(s).
	if len(claims) > 0 {
		return hookRole{
			kind:        hookRoleFactoryWorker,
			boardClaims: claims,
		}
	}
	return hookRole{}
}

func parseNoteFromAbout(about string) string {
	m := noteAboutRe.FindStringSubmatch(about)
	if len(m) < 2 {
		return ""
	}
	return strings.TrimSpace(m[1])
}

func formatFactoryClaimLines(claims []*BoardItem) string {
	var b strings.Builder
	for _, it := range claims {
		paths := "declared scope"
		if it.Claim != nil && len(it.Claim.Paths) > 0 {
			paths = strings.Join(it.Claim.Paths, ", ")
		} else if len(it.Paths) > 0 {
			paths = strings.Join(it.Paths, ", ")
		}
		title := strings.TrimSpace(it.Title)
		if title != "" {
			fmt.Fprintf(&b, "- %s (%s) | paths: %s | oracle: %s\n", it.ID, title, paths, it.Oracle)
		} else {
			fmt.Fprintf(&b, "- %s | paths: %s | oracle: %s\n", it.ID, paths, it.Oracle)
		}
	}
	return b.String()
}

func renderFactoryAnchor(claims []*BoardItem) string {
	if len(claims) == 0 {
		return ""
	}
	first := claims[0]
	paths := "declared scope"
	if first.Claim != nil && len(first.Claim.Paths) > 0 {
		paths = strings.Join(first.Claim.Paths, ", ")
	} else if len(first.Paths) > 0 {
		paths = strings.Join(first.Paths, ", ")
	}
	extra := ""
	if len(claims) > 1 {
		extra = fmt.Sprintf(" (+%d more claims)", len(claims)-1)
	}
	return fmt.Sprintf("[factory:%s] Stay inside claimed paths (%s); verify oracle before `harness-ops board release %s --status verify` (skill: software-factory).%s",
		first.ID, paths, first.ID, extra)
}

func renderFullRestore(r hookRole, isAgy bool) string {
	var b strings.Builder
	switch r.kind {
	case hookRoleLeadRouter:
		b.WriteString("<lead-router-restore>\n")
		if r.name != "" {
			fmt.Fprintf(&b, "Role: LEAD META-COORDINATOR (%s) — global chat router (NOT implementer). Context was compacted or restarted.\n", r.name)
		} else {
			b.WriteString("Role: LEAD META-COORDINATOR — global chat router (NOT implementer). Context was compacted or restarted.\n")
		}
		b.WriteString("Rule: route each job to the matching project's sub-coordinator or area lead (spawn or attach one via harness-ops if none exists). Never edit files, run batches, or execute long commands inline. Frame messages to leads as delegation briefs (assign/spawn a worker for X), not inline execution orders. Never block on `task wait`; end your turn after delegating.\n")
		if isAgy {
			b.WriteString("In agy: use harness-ops to route project work to visible sub-coordinators and area leads (or warm reused workers); avoid agy native swarm (SwarmWait) for >2 min work because it blocks incoming messages on this pane.\n")
		}
		if r.note != "" {
			fmt.Fprintf(&b, "Recover: load skill meta-coordinator, read %s, then run `harness-ops coordinator status --all`, `harness-ops scope ls --tree`, and `harness-ops resume .`.\n", r.note)
		} else {
			b.WriteString("Recover: load skill meta-coordinator, then run `harness-ops coordinator status --all`, `harness-ops scope ls --tree`, and `harness-ops resume .`.\n")
		}
		fmt.Fprintf(&b, "Sub-coordinators: %s\n", formatListCapped(r.subCoords, 8))
		fmt.Fprintf(&b, "Active leads: %s\n", formatListCapped(r.leads, 8))
		if len(r.openTasks) > 0 {
			fmt.Fprintf(&b, "Open tasks: %s\n", strings.Join(r.openTasks, "; "))
		}
		b.WriteString("</lead-router-restore>")
	case hookRoleSubCoordinator:
		b.WriteString("<meta-coordinator-restore>\n")
		if r.name != "" {
			fmt.Fprintf(&b, "Role: META-COORDINATOR for %s (coordinator, NOT implementer). Context was compacted or restarted.\n", r.name)
		} else {
			b.WriteString("Role: META-COORDINATOR (coordinator, NOT implementer). Context was compacted or restarted.\n")
		}
		b.WriteString("Rule: delegate any work that edits files, runs long commands, or waits. Only do fast reads, checks, and routing yourself. Frame messages to leads as delegation briefs (assign/spawn a worker for X), not inline execution orders. Never block on `task wait`; end your turn after delegating.\n")
		if isAgy {
			b.WriteString("In agy: avoid agy native swarm (SwarmWait) for >2 min work because it blocks incoming messages on this pane; use harness-ops workers (`task new` for short jobs, `spawn` + `attach --sub-depth 0` for long-term tracks).\n")
		}
		if r.note != "" {
			fmt.Fprintf(&b, "Recover: load skill meta-coordinator, read %s, then run `harness-ops resume .` and `harness-ops scope ls --tree`.\n", r.note)
		} else {
			b.WriteString("Recover: load skill meta-coordinator, then run `harness-ops resume .` and `harness-ops scope ls --tree`.\n")
		}
		if r.reportsTo != "" {
			fmt.Fprintf(&b, "Reports to: %s. Report milestones with `harness-ops report \"<summary>\" --notify` (or `harness-ops send %s \"...\"`).\n", r.reportsToLabel, r.reportsTo)
		}
		if len(r.subCoords) > 0 {
			fmt.Fprintf(&b, "Child coordinators: %s\n", formatListCapped(r.subCoords, 8))
		}
		if len(r.leads) > 0 {
			fmt.Fprintf(&b, "Active leads: %s\n", formatListCapped(r.leads, 8))
		} else {
			b.WriteString("Active leads: none\n")
		}
		if len(r.openTasks) > 0 {
			fmt.Fprintf(&b, "Open tasks: %s\n", strings.Join(r.openTasks, "; "))
		}
		b.WriteString("</meta-coordinator-restore>")
	case hookRoleAreaLead:
		b.WriteString("<area-lead-restore>\n")
		fmt.Fprintf(&b, "Role: AREA LEAD for %s (coordinator of this segment, NOT implementer). Context was compacted or restarted.\n", r.name)
		b.WriteString("Rule: coordinate and delegate — NEVER execute builds, edits, tests, reviews, or >2-min work inline (it blocks incoming messages on this pane). Spawn `harness-ops task new` workers for short/one-off jobs or `harness-ops spawn` + `attach --sub-depth 0` for long-term sub-tracks. Never block on `task wait`; end your turn and let the watcher wake you.\n")
		if isAgy {
			b.WriteString("In agy: native swarm (`SwarmWait`) still blocks incoming `harness-ops` messages on this pane, so use `harness-ops` workers (`task new` / `attach`) for any >2 min work when the coordinator may message you; keep native swarm only for quick isolated bursts when no upstream traffic is expected.\n")
		}
		if r.standalone {
			b.WriteString("Recover: load skill meta-coordinator (## Coordinators), then run `harness-ops resume .`.\n")
			b.WriteString("Report milestones and blockers directly to the user. Run `harness-ops coordinator off` to disable auto-lead reminders.\n")
		} else {
			if r.note != "" {
				fmt.Fprintf(&b, "Recover: load skill meta-coordinator (## Coordinators), read %s, then run `harness-ops resume %s`.\n", r.note, r.name)
			} else {
				fmt.Fprintf(&b, "Recover: load skill meta-coordinator (## Coordinators), then run `harness-ops resume %s`.\n", r.name)
			}
			if r.reportsToLabel != "" {
				fmt.Fprintf(&b, "Reports to: %s. Report milestones with `harness-ops report \"<summary>\" --notify`.\n", r.reportsToLabel)
			} else {
				b.WriteString("Report milestones with `harness-ops report \"<summary>\" --notify`.\n")
			}
		}
		if len(r.openTasks) > 0 {
			fmt.Fprintf(&b, "Open tasks: %s\n", strings.Join(r.openTasks, "; "))
		}
		b.WriteString("</area-lead-restore>")
	case hookRoleManagedWorker:
		b.WriteString("<managed-worker-restore>\n")
		switch {
		case r.taskID != "" && r.taskTitle != "":
			fmt.Fprintf(&b, "Role: MANAGED WORKER for task %s (%s). Context was compacted or restarted.\n", r.taskID, r.taskTitle)
		case r.taskID != "":
			fmt.Fprintf(&b, "Role: MANAGED WORKER for task %s. Context was compacted or restarted.\n", r.taskID)
		case r.scopeName != "":
			fmt.Fprintf(&b, "Role: MANAGED WORKER for scope %s. Context was compacted or restarted.\n", r.scopeName)
		default:
			b.WriteString("Role: MANAGED WORKER. Context was compacted or restarted.\n")
		}
		if r.reportsToLabel != "" {
			fmt.Fprintf(&b, "Reports to: %s.\n", r.reportsToLabel)
		}
		if r.taskID != "" {
			fmt.Fprintf(&b, "Report: `harness-ops task progress %s --summary \"<one line>\"` for updates and `harness-ops task done %s --status ok|failed|blocked --summary \"<one line>\"` when finished.\n", r.taskID, r.taskID)
		} else {
			b.WriteString("Report: `harness-ops report \"<summary>\" --notify` for milestones and completion.\n")
		}
		b.WriteString("Skill: load agent-ops if you need pane messaging or task commands.\n")
		if len(r.boardClaims) > 0 {
			b.WriteString("Active factory claims:\n")
			b.WriteString(formatFactoryClaimLines(r.boardClaims))
			b.WriteString("Factory skill: load skill software-factory.\n")
		}
		if r.note != "" {
			fmt.Fprintf(&b, "Note: %s\n", r.note)
		}
		b.WriteString("</managed-worker-restore>")
	case hookRoleFactoryWorker:
		b.WriteString("<factory-worker-restore>\n")
		b.WriteString("Role: FACTORY WORKER holding active claim(s). Context was compacted or restarted.\n")
		b.WriteString(formatFactoryClaimLines(r.boardClaims))
		firstID := r.boardClaims[0].ID
		fmt.Fprintf(&b, "Recover: load skill software-factory, run `harness-ops board show %s`, stay inside claimed paths, renew before TTL expiry if needed, and release with `harness-ops board release %s --status verify --summary \"...\" --evidence \"...\"` once the oracle passes.\n", firstID, firstID)
		b.WriteString("</factory-worker-restore>")
	}
	return b.String()
}

func renderCompactAnchor(r hookRole, isAgy bool) string {
	swarmHint := ""
	if isAgy {
		swarmHint = "; avoid agy SwarmWait for >2m work (blocks msgs)"
	}
	switch r.kind {
	case hookRoleLeadRouter:
		notePart := ""
		if r.note != "" {
			notePart = " Note: " + r.note
		}
		return fmt.Sprintf("[lead-router] Route each job to the matching project's sub-coordinator or area lead with delegation briefs (spawn/attach via harness-ops if none; never implement/edit/batch inline or block on task wait%s; skill: meta-coordinator).%s | Sub-coords: %s | Leads: %s",
			swarmHint, notePart, formatListCapped(r.subCoords, 8), formatListCapped(r.leads, 8))
	case hookRoleSubCoordinator:
		tag := "[meta-coordinator]"
		if r.name != "" {
			tag = fmt.Sprintf("[meta-coordinator:%s]", r.name)
		}
		notePart := ""
		if r.note != "" {
			notePart = " Note: " + r.note
		}
		extra := ""
		if len(r.subCoords) > 0 {
			extra += " | Sub-coords: " + formatListCapped(r.subCoords, 8)
		}
		extra += " | Leads: " + formatListCapped(r.leads, 8)
		if r.reportsToLabel != "" {
			extra += " | Report up -> " + r.reportsToLabel
		}
		return fmt.Sprintf("%s Delegate multi-step, editing, or waiting work with delegation briefs (leads/workers%s; never task wait). Only do fast reads/checks/routing yourself (skill: meta-coordinator).%s%s", tag, swarmHint, notePart, extra)
	case hookRoleAreaLead:
		if r.standalone {
			return fmt.Sprintf("[area-lead:%s] Stay free for incoming msgs: delegate edits/builds/tests/reviews/>2m work to workers (task new short-term, spawn+attach long-term%s; never task wait; skill: meta-coordinator). Only fast reads/routing inline.", r.name, swarmHint)
		}
		reportPart := "Report milestones with harness-ops report \"...\" --notify."
		if r.reportsToLabel != "" {
			reportPart = fmt.Sprintf("Report milestones to %s with harness-ops report \"...\" --notify.", r.reportsToLabel)
		}
		return fmt.Sprintf("[area-lead:%s] Stay free for incoming msgs: delegate edits/builds/tests/reviews/>2m work to workers (task new short-term, spawn+attach long-term%s; never task wait; skill: meta-coordinator). Only fast reads/routing inline. %s", r.name, swarmHint, reportPart)
	case hookRoleManagedWorker:
		if len(r.boardClaims) > 0 {
			return renderFactoryAnchor(r.boardClaims)
		}
		// Restore-only: zero per-prompt tokens for ordinary leaf workers.
		return ""
	case hookRoleFactoryWorker:
		return renderFactoryAnchor(r.boardClaims)
	default:
		return ""
	}
}

func encodeHookOutput(format, hookEventName, text string) (string, error) {
	var payload any
	if format == "agy" {
		payload = map[string]any{
			"injectSteps": []any{
				map[string]any{
					"systemMessage": map[string]any{
						"systemMessage": text,
					},
				},
			},
		}
	} else if hookEventName == "PostCompact" {
		// Top-level systemMessage works across Claude Code, ccp hook-adapt codex PostCompact,
		// and ccp hook-adapt agy without duplication.
		payload = map[string]any{
			"systemMessage": text,
		}
	} else {
		payload = map[string]any{
			"hookSpecificOutput": map[string]any{
				"hookEventName":     hookEventName,
				"additionalContext": text,
			},
		}
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(payload); err != nil {
		return "", err
	}
	return buf.String(), nil
}

// countAgyCheckpoints streams a JSONL transcript and counts top-level records with type == "CHECKPOINT".
// Uses bufio.Reader.ReadBytes so arbitrarily long lines never hit bufio.Scanner's token limit.
func countAgyCheckpoints(path string) (int, bool) {
	if path == "" {
		return 0, false
	}
	f, err := os.Open(path)
	if err != nil {
		return 0, false
	}
	defer f.Close()
	r := bufio.NewReader(f)
	marker := []byte(`"CHECKPOINT"`)
	count := 0
	for {
		line, err := r.ReadBytes('\n')
		if len(line) > 0 && bytes.Contains(line, marker) {
			var rec struct {
				Type string `json:"type"`
			}
			if json.Unmarshal(line, &rec) == nil && rec.Type == "CHECKPOINT" {
				count++
			}
		}
		if err != nil {
			if err == io.EOF {
				return count, true
			}
			return count, true
		}
	}
}

func safeStateKey(sessionID, paneID string) string {
	raw := sessionID
	if raw == "" {
		raw = "pane-" + paneID
	}
	s := unsafeKeyChars.ReplaceAllString(raw, "_")
	s = strings.Trim(s, "._-")
	if s == "" {
		s = "default"
	}
	if len(s) > 120 {
		s = s[:120]
	}
	return s
}

func readHookState(path string) (hookState, bool) {
	b, err := os.ReadFile(path)
	if err != nil {
		return hookState{}, false
	}
	var st hookState
	if json.Unmarshal(b, &st) != nil {
		return hookState{}, false
	}
	return st, true
}

func writeHookState(path string, st hookState) {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return
	}
	b, err := json.Marshal(st)
	if err != nil {
		return
	}
	tmp, err := os.CreateTemp(dir, ".hook-*.tmp")
	if err != nil {
		return
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(b); err != nil {
		tmp.Close()
		os.Remove(tmpName)
		return
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmpName)
		return
	}
	if err := os.Rename(tmpName, path); err != nil {
		os.Remove(tmpName)
	}
}
