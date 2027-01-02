package harness

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/samhvw8/termctl/internal/term"
)

const gcGraceSeconds = 60.0

// Default retention policies for age-based garbage collection.
const (
	DefaultGCArchiveAfter = 7 * 24 * time.Hour
	DefaultGCPurgeAfter   = 30 * 24 * time.Hour
	DefaultAutoGCInterval = 6 * time.Hour
	DefaultLiveGCInterval = 30 * time.Second
)

// GCOptions configures the 3-stage GC pass:
//  1. Mark dead active leases, open jobs, stale coordinators, and dead CreatedPane entries lost (unless SkipLiveCheck).
//  2. Auto-archive terminal jobs and inactive unbound scopes older than ArchiveAfter (or all settled jobs if ArchiveSettled).
//  3. Purge closed jobs, dropped scopes, orphaned old notices, unreferenced ended leases, stale CreatedPane entries,
//     done board items, and resolved asks older than PurgeAfter.
type GCOptions struct {
	DryRun                 bool
	ArchiveAfter           time.Duration // 0 disables age-based auto-archive
	PurgeAfter             time.Duration // 0 disables age-based purge
	ArchiveSettled         bool          // archive all settled tasks (done/lost) and unbound scopes regardless of age
	SkipLiveCheck          bool          // true for zero-IPC background retention GC
	OnlyReferencedBackends bool          // probe only backends with eligible records past gcGraceSeconds
}

// DefaultGCOptions returns the default retention GC settings (7d archive, 30d purge).
func DefaultGCOptions() GCOptions {
	return GCOptions{
		ArchiveAfter: DefaultGCArchiveAfter,
		PurgeAfter:   DefaultGCPurgeAfter,
	}
}

// GCResult summarizes stale leases, jobs, coordinators, archived records, and purged records handled by GC.
type GCResult struct {
	DryRun             bool     `json:"dry_run"`
	Backend            string   `json:"backend"`
	PrunedLeases       int      `json:"pruned_leases"`
	PrunedJobs         int      `json:"pruned_jobs"`
	PrunedCoordinators int      `json:"pruned_coordinators,omitempty"`
	PrunedLeads        int      `json:"pruned_leads,omitempty"`
	LeaseIDs           []string `json:"lease_ids,omitempty"`
	JobIDs             []string `json:"job_ids,omitempty"`
	CoordinatorPanes   []string `json:"coordinator_panes,omitempty"`
	LeadPanes          []string `json:"lead_panes,omitempty"`
	ArchivedJobs       int      `json:"archived_jobs,omitempty"`
	ArchivedJobIDs     []string `json:"archived_job_ids,omitempty"`
	ArchivedScopes     int      `json:"archived_scopes,omitempty"`
	ArchivedScopeIDs   []string `json:"archived_scope_ids,omitempty"`
	PurgedJobs         int      `json:"purged_jobs,omitempty"`
	PurgedLeases       int      `json:"purged_leases,omitempty"`
	PurgedScopes       int      `json:"purged_scopes,omitempty"`
	PurgedCreated      int      `json:"purged_created,omitempty"`
	PurgedNotices      int      `json:"purged_notices,omitempty"`
	PurgedBoard        int      `json:"purged_board,omitempty"`
	PurgedInbox        int      `json:"purged_inbox,omitempty"`
}

// Changed reports whether GC modified (or in dry-run, would modify) any record.
func (r *GCResult) Changed() bool {
	if r == nil {
		return false
	}
	return r.PrunedLeases > 0 || r.PrunedJobs > 0 ||
		r.PrunedCoordinators > 0 || r.PrunedLeads > 0 ||
		r.ArchivedJobs > 0 || r.ArchivedScopes > 0 ||
		r.PurgedJobs > 0 || r.PurgedLeases > 0 ||
		r.PurgedScopes > 0 || r.PurgedCreated > 0 ||
		r.PurgedNotices > 0 || r.PurgedBoard > 0 ||
		r.PurgedInbox > 0
}

func gcRefMatches(stored, bsRef map[string]string) bool {
	if stored["socket_path"] != "" && stored["socket_path"] != bsRef["socket_path"] {
		return false
	}
	return envMatchesRef(stored, bsRef)
}

func referencedBackends(d *Data, now float64) map[string]bool {
	out := make(map[string]bool)
	if d == nil {
		return out
	}
	add := func(pane string) {
		if prefix, _, ok := strings.Cut(pane, ":"); ok && prefix != "" {
			out[prefix] = true
		}
	}
	for pane, co := range d.Coordinators {
		if co != nil && now-co.Started > gcGraceSeconds {
			add(pane)
		}
	}
	for pane, ld := range d.Leads {
		if ld != nil && now-ld.Started > gcGraceSeconds {
			add(pane)
		}
	}
	for _, l := range d.Leases {
		if l != nil && l.State == "active" && now-l.Started > gcGraceSeconds {
			add(l.Pane)
		}
	}
	for pane, cp := range d.Created {
		if cp == nil || now-cp.CreatedAt > gcGraceSeconds {
			add(pane)
		}
	}
	return out
}

// BackendLiveSet holds the live pane IDs discovered on one backend/server ref.
// When UnreachableOnly is true, the backend socket was unreachable (e.g. hc server
// restart): GC stamps Unreachable on matching records and prunes only once
// now - Unreachable > unreachableTTL.
type BackendLiveSet struct {
	Name            string
	Prefix          string
	Ref             map[string]string
	Live            map[string]bool
	UnreachableOnly bool
}

// IsTerminalTaskStatus reports whether a task status represents finished/terminal work eligible for age-based archiving.
func IsTerminalTaskStatus(status string) bool {
	switch status {
	case "done", "lost", "exited", "failed":
		return true
	default:
		return false
	}
}

// ParseRetentionDuration parses a retention duration string supporting mo (30d), w (7d), d (24h),
// standard Go durations (e.g. 24h, 30m), or disable keywords (0, 0s, off, none, never).
func ParseRetentionDuration(raw string) (time.Duration, error) {
	s := strings.TrimSpace(strings.ToLower(raw))
	if s == "" {
		return 0, term.UsageErr("retention duration cannot be empty")
	}
	switch s {
	case "0", "0s", "off", "none", "never":
		return 0, nil
	}
	if strings.HasPrefix(s, "-") {
		return 0, term.UsageErr("retention duration cannot be negative: %q", raw)
	}
	if strings.HasSuffix(s, "mo") {
		nStr := strings.TrimSpace(strings.TrimSuffix(s, "mo"))
		n, err := strconv.ParseFloat(nStr, 64)
		if err != nil || n < 0 {
			return 0, term.UsageErr("invalid retention duration %q", raw)
		}
		return time.Duration(n * float64(30*24*time.Hour)), nil
	}
	if strings.HasSuffix(s, "w") {
		nStr := strings.TrimSpace(strings.TrimSuffix(s, "w"))
		n, err := strconv.ParseFloat(nStr, 64)
		if err != nil || n < 0 {
			return 0, term.UsageErr("invalid retention duration %q", raw)
		}
		return time.Duration(n * float64(7*24*time.Hour)), nil
	}
	if strings.HasSuffix(s, "d") {
		nStr := strings.TrimSpace(strings.TrimSuffix(s, "d"))
		n, err := strconv.ParseFloat(nStr, 64)
		if err != nil || n < 0 {
			return 0, term.UsageErr("invalid retention duration %q", raw)
		}
		return time.Duration(n * float64(24*time.Hour)), nil
	}
	d, err := time.ParseDuration(s)
	if err != nil {
		return 0, term.UsageErr("invalid retention duration %q (use e.g. 24h, 7d, 2w, 1mo, or off)", raw)
	}
	if d < 0 {
		return 0, term.UsageErr("retention duration cannot be negative: %q", raw)
	}
	return d, nil
}

// GC runs the 3-stage GC pass against the task backend using default retention thresholds (7d archive, 30d purge).
func (t *Tasks) GC(dryRun bool) (*GCResult, error) {
	opts := DefaultGCOptions()
	opts.DryRun = dryRun
	return t.GCWithOpts(opts)
}

// GCWithOpts runs the 3-stage GC pass against the task backend's live panes and the registry.
// It does not purge board/inbox stores; callers that own a root (CLI, ControlPlane) call PurgeDone/PurgeResolved.
func (t *Tasks) GCWithOpts(opts GCOptions) (*GCResult, error) {
	var sets []BackendLiveSet
	backendName := "retention"
	if !opts.SkipLiveCheck && t.Backend != nil {
		panes, err := term.ListLive(t.Backend)
		if err != nil {
			return nil, err
		}
		live := make(map[string]bool, len(panes))
		for _, p := range panes {
			live[p.ID] = true
		}
		backendName = t.Backend.Name()
		sets = append(sets, BackendLiveSet{
			Name:   backendName,
			Prefix: backendName + ":",
			Ref:    t.Backend.ServerRef(),
			Live:   live,
		})
	}
	return runRegistryGC(t.Reg, t.clock(), backendName, sets, opts)
}

// closeLease ends both active and exited leases so terminal jobs never leave exited leases dangling.
func closeLease(l *Lease, now float64) {
	if l == nil {
		return
	}
	l.Dialog = nil
	l.Restarted = false
	if l.State == "active" || l.State == "exited" {
		l.State = "ended"
		if l.Ended == 0 {
			l.Ended = now
		}
	}
}

func jobAgeTimestamp(j *Job, l *Lease) float64 {
	if j == nil {
		return 0
	}
	if j.Ended > 0 {
		return j.Ended
	}
	if l != nil && l.Ended > 0 {
		return l.Ended
	}
	return j.Started
}

func scopeInactiveTimestamp(s *Scope, l *Lease) float64 {
	if l != nil && l.Ended > 0 {
		return l.Ended
	}
	if l != nil && l.Started > 0 {
		return l.Started
	}
	if s != nil {
		return s.Created
	}
	return 0
}

func scopeDroppedTimestamp(s *Scope) float64 {
	if s == nil {
		return 0
	}
	if s.DroppedAt > 0 {
		return s.DroppedAt
	}
	return s.Created
}

func leaseAgeTimestamp(l *Lease) float64 {
	if l == nil {
		return 0
	}
	if l.Ended > l.Started {
		return l.Ended
	}
	return l.Started
}

func runRegistryGC(reg *Registry, clock Clock, backendLabel string, sets []BackendLiveSet, opts GCOptions) (*GCResult, error) {
	if clock == nil {
		clock = RealClock{}
	}
	now := clock.Now()
	if backendLabel == "" {
		backendLabel = "retention"
	}
	res := &GCResult{
		DryRun:  opts.DryRun,
		Backend: backendLabel,
	}
	var journalEntries []Entry
	unreachableChanged := false

	// Single mutation function executed on an in-memory copy for DryRun, or under reg.Update otherwise,
	// guaranteeing exact Stage 1 -> Stage 2 -> Stage 3 parity.
	scan := func(d *Data) {
		if d == nil {
			return
		}
		journalEntries = nil
		unreachableChanged = false

		// Stage 1: mark dead active leases, open jobs, stale coordinators, and dead CreatedPane entries lost.
		if !opts.SkipLiveCheck && len(sets) > 0 {
			for _, bs := range sets {
				pruneLease := func(l *Lease, text string) {
					res.PrunedLeases++
					res.LeaseIDs = append(res.LeaseIDs, l.ID)
					l.State = "lost"
					l.Ended = now
					l.Dialog = nil
					l.Unreachable = 0
					if l.Scope != "" {
						if s := d.Scopes[l.Scope]; s != nil && s.Lease == l.ID {
							s.Lease = ""
							journalEntries = append(journalEntries, Entry{
								Event:   "scope.lost",
								Project: s.Project,
								ID:      s.ID,
								Scope:   s.Name,
								To:      l.Pane,
								Status:  "lost",
								Text:    text,
							})
						}
					}
					if l.Job != "" {
						if j := d.Jobs[l.Job]; j != nil && !j.Closed && open(j.Status) {
							res.PrunedJobs++
							res.JobIDs = append(res.JobIDs, j.ID)
							j.Status = "lost"
							j.Ended = now
							journalEntries = append(journalEntries, Entry{
								Event:   "task.lost",
								Project: l.Project,
								Task:    j.ID,
								To:      l.Pane,
								Status:  "lost",
								Text:    text,
							})
						}
					}
				}
				if bs.UnreachableOnly {
					for _, l := range d.Leases {
						if l == nil || l.State != "active" {
							continue
						}
						if !strings.HasPrefix(l.Pane, bs.Prefix) || !gcRefMatches(l.Ref, bs.Ref) {
							continue
						}
						if now-l.Started <= gcGraceSeconds {
							continue
						}
						if l.Unreachable == 0 {
							l.Unreachable = now
							unreachableChanged = true
							continue
						}
						if now-l.Unreachable <= unreachableTTL {
							continue
						}
						pruneLease(l, fmt.Sprintf("backend socket unreachable past %gs during state gc", unreachableTTL))
					}
					for pane, co := range d.Coordinators {
						if co == nil {
							continue
						}
						if !strings.HasPrefix(co.Pane, bs.Prefix) || !gcRefMatches(co.Ref, bs.Ref) {
							continue
						}
						if now-co.Started <= gcGraceSeconds {
							continue
						}
						if co.Unreachable == 0 {
							co.Unreachable = now
							unreachableChanged = true
							continue
						}
						if now-co.Unreachable <= unreachableTTL {
							continue
						}
						res.PrunedCoordinators++
						res.CoordinatorPanes = append(res.CoordinatorPanes, pane)
						delete(d.Coordinators, pane)
					}
					for pane, ld := range d.Leads {
						if ld == nil {
							continue
						}
						if !strings.HasPrefix(ld.Pane, bs.Prefix) || !gcRefMatches(ld.Ref, bs.Ref) {
							continue
						}
						if now-ld.Started <= gcGraceSeconds {
							continue
						}
						if ld.Unreachable == 0 {
							ld.Unreachable = now
							unreachableChanged = true
							continue
						}
						if now-ld.Unreachable <= unreachableTTL {
							continue
						}
						res.PrunedLeads++
						res.LeadPanes = append(res.LeadPanes, pane)
						delete(d.Leads, pane)
					}
					continue
				}
				for _, l := range d.Leases {
					if l == nil || l.State != "active" {
						continue
					}
					if !strings.HasPrefix(l.Pane, bs.Prefix) || !gcRefMatches(l.Ref, bs.Ref) {
						continue
					}
					if bs.Live[l.Pane] {
						if l.Unreachable > 0 {
							l.Unreachable = 0
							unreachableChanged = true
						}
						continue
					}
					if now-l.Started <= gcGraceSeconds {
						continue
					}
					pruneLease(l, "pane missing during state gc")
				}
				isStaleRole := func(pane string, ref map[string]string) bool {
					if !strings.HasPrefix(pane, bs.Prefix) {
						return false
					}
					if ref["socket_path"] != "" && ref["socket_path"] != bs.Ref["socket_path"] {
						return false
					}
					if ref["core_id"] != "" && bs.Ref["core_id"] != "" {
						return ref["core_id"] == bs.Ref["core_id"] && !bs.Live[pane]
					}
					if ref["socket_path"] != "" && bs.Ref["socket_path"] != "" && ref["socket_path"] == bs.Ref["socket_path"] &&
						ref["pid"] != "" && bs.Ref["pid"] != "" && ref["pid"] != bs.Ref["pid"] {
						return true // restarted server on same socket reused/abandoned PID
					}
					return envMatchesRef(ref, bs.Ref) && !bs.Live[pane]
				}
				for pane, co := range d.Coordinators {
					if co == nil {
						continue
					}
					if !isStaleRole(co.Pane, co.Ref) {
						if strings.HasPrefix(co.Pane, bs.Prefix) && gcRefMatches(co.Ref, bs.Ref) && bs.Live[co.Pane] && co.Unreachable > 0 {
							co.Unreachable = 0
							unreachableChanged = true
						}
						continue
					}
					if now-co.Started <= gcGraceSeconds {
						continue
					}
					res.PrunedCoordinators++
					res.CoordinatorPanes = append(res.CoordinatorPanes, pane)
					delete(d.Coordinators, pane)
				}
				for pane, ld := range d.Leads {
					if ld == nil {
						continue
					}
					if !isStaleRole(ld.Pane, ld.Ref) {
						if strings.HasPrefix(ld.Pane, bs.Prefix) && gcRefMatches(ld.Ref, bs.Ref) && bs.Live[ld.Pane] && ld.Unreachable > 0 {
							ld.Unreachable = 0
							unreachableChanged = true
						}
						continue
					}
					if now-ld.Started <= gcGraceSeconds {
						continue
					}
					res.PrunedLeads++
					res.LeadPanes = append(res.LeadPanes, pane)
					delete(d.Leads, pane)
				}
				for pane, cp := range d.Created {
					if cp == nil {
						delete(d.Created, pane)
						res.PurgedCreated++
						continue
					}
					if !strings.HasPrefix(pane, bs.Prefix) || !gcRefMatches(cp.Ref, bs.Ref) {
						continue
					}
					if bs.Live[pane] {
						continue
					}
					if now-cp.CreatedAt <= gcGraceSeconds {
						continue
					}
					delete(d.Created, pane)
					res.PurgedCreated++
				}
			}
		}

		// Stage 2: auto-archive terminal jobs and inactive unbound scopes.
		// ArchiveSettled archives settled jobs (done/lost) immediately; ArchiveAfter archives all terminal jobs past threshold.
		if opts.ArchiveSettled || opts.ArchiveAfter > 0 {
			for _, j := range d.Jobs {
				if j == nil || j.Closed {
					continue
				}
				l := d.Leases[j.Lease]
				ts := jobAgeTimestamp(j, l)
				eligibleSettled := opts.ArchiveSettled && settled(j.Status)
				eligibleAge := opts.ArchiveAfter > 0 && IsTerminalTaskStatus(j.Status) && ts > 0 && now-ts >= opts.ArchiveAfter.Seconds()
				if !eligibleSettled && !eligibleAge {
					continue
				}
				res.ArchivedJobs++
				res.ArchivedJobIDs = append(res.ArchivedJobIDs, j.ID)
				j.Closed = true
				if j.Ended == 0 {
					if ts > 0 {
						j.Ended = ts
					} else {
						j.Ended = now
					}
				}
				closeLease(l, now)
				proj := ""
				pane := ""
				if l != nil {
					proj = l.Project
					pane = l.Pane
				}
				journalEntries = append(journalEntries, Entry{
					Event:   "task.archive",
					Project: proj,
					Task:    j.ID,
					To:      pane,
					Status:  j.Status,
					Text:    "auto-archived by state gc",
				})
			}
			for _, s := range d.Scopes {
				if s == nil || s.Dropped {
					continue
				}
				l := d.Leases[s.Lease]
				if s.Lease != "" && l != nil && l.State == "active" {
					continue
				}
				ts := scopeInactiveTimestamp(s, l)
				eligible := opts.ArchiveSettled || (opts.ArchiveAfter > 0 && ts > 0 && now-ts >= opts.ArchiveAfter.Seconds())
				if !eligible {
					continue
				}
				res.ArchivedScopes++
				res.ArchivedScopeIDs = append(res.ArchivedScopeIDs, s.ID)
				s.Dropped = true
				s.Lease = ""
				if ts > 0 {
					s.DroppedAt = ts
				} else {
					s.DroppedAt = now
				}
				journalEntries = append(journalEntries, Entry{
					Event:   "scope.archive",
					Project: s.Project,
					ID:      s.ID,
					Scope:   s.Name,
					Status:  "dropped",
					Text:    "auto-archived by state gc",
				})
			}
		}

		// Stage 3: purge old archived jobs, dropped scopes, orphaned old notices, unreachable ended leases, and stale CreatedPane records.
		if opts.PurgeAfter > 0 {
			cutoff := now - opts.PurgeAfter.Seconds()
			for id, j := range d.Jobs {
				if j == nil || !j.Closed {
					continue
				}
				ts := jobAgeTimestamp(j, d.Leases[j.Lease])
				if ts <= 0 || ts > cutoff {
					continue
				}
				res.PurgedJobs++
				delete(d.Jobs, id)
			}

			for id, s := range d.Scopes {
				if s == nil || !s.Dropped || s.Lease != "" {
					continue
				}
				ts := scopeDroppedTimestamp(s)
				if ts <= 0 || ts > cutoff {
					continue
				}
				res.PurgedScopes++
				delete(d.Scopes, id)
			}

			// Drop orphaned notices older than cutoff whose lease is gone or no longer active.
			if len(d.Notices) > 0 {
				keptNotices := d.Notices[:0]
				for _, n := range d.Notices {
					if n == nil {
						res.PurgedNotices++
						continue
					}
					leaseActive := n.Lease != "" && d.Leases[n.Lease] != nil && d.Leases[n.Lease].State == "active"
					if !leaseActive && n.Created > 0 && n.Created <= cutoff {
						res.PurgedNotices++
						continue
					}
					keptNotices = append(keptNotices, n)
				}
				d.Notices = keptNotices
			}

			// Fixed-point reachability pass: do NOT seed from d.Created (otherwise archived spawned tasks pin leases forever).
			keep := make(map[string]bool, len(d.Leases))
			for id, l := range d.Leases {
				if l == nil {
					continue
				}
				if l.State == "active" {
					keep[id] = true
					continue
				}
				ts := leaseAgeTimestamp(l)
				if ts <= 0 || ts > cutoff {
					keep[id] = true
				}
			}
			for _, j := range d.Jobs {
				if j != nil && j.Lease != "" {
					keep[j.Lease] = true
				}
			}
			for _, s := range d.Scopes {
				if s != nil && s.Lease != "" {
					keep[s.Lease] = true
				}
			}
			for _, n := range d.Notices {
				if n != nil && n.Lease != "" {
					keep[n.Lease] = true
				}
			}
			changed := true
			for changed {
				changed = false
				for id := range keep {
					l := d.Leases[id]
					if l == nil {
						continue
					}
					if l.Parent != "" && !keep[l.Parent] {
						keep[l.Parent] = true
						changed = true
					}
					if l.Root != "" && !keep[l.Root] {
						keep[l.Root] = true
						changed = true
					}
				}
			}
			for id, l := range d.Leases {
				if l == nil || keep[id] {
					continue
				}
				res.PurgedLeases++
				delete(d.Leases, id)
			}

			// Prune CreatedPane records whose ForLease was purged (or old unowned entries) when no kept active lease uses that pane.
			for pane, cp := range d.Created {
				if cp == nil {
					delete(d.Created, pane)
					res.PurgedCreated++
					continue
				}
				hasActiveLease := false
				for id, l := range d.Leases {
					if l != nil && keep[id] && l.State == "active" && l.Pane == pane && sameServer(cp.Ref, l.Ref) {
						hasActiveLease = true
						break
					}
				}
				if hasActiveLease {
					continue
				}
				if cp.ForLease != "" && !keep[cp.ForLease] {
					delete(d.Created, pane)
					res.PurgedCreated++
					continue
				}
				if cp.ForLease == "" && cp.CreatedAt > 0 && cp.CreatedAt <= cutoff {
					delete(d.Created, pane)
					res.PurgedCreated++
				}
			}
		}
	}

	if opts.DryRun {
		d, err := reg.Read()
		if err != nil {
			return nil, err
		}
		scan(d)
	} else {
		if err := reg.Update(func(d *Data) error {
			scan(d)
			if !res.Changed() && !unreachableChanged {
				return errSkipWrite
			}
			return nil
		}); err != nil {
			return nil, err
		}
		if len(journalEntries) > 0 {
			jrn := &Journal{Root: reg.Root, Clock: clock}
			for _, e := range journalEntries {
				jrn.Record(e)
			}
		}
	}
	sort.Strings(res.LeaseIDs)
	sort.Strings(res.JobIDs)
	sort.Strings(res.CoordinatorPanes)
	sort.Strings(res.LeadPanes)
	sort.Strings(res.ArchivedJobIDs)
	sort.Strings(res.ArchivedScopeIDs)
	return res, nil
}

func findJobByID(d *Data, id string) (*Job, error) {
	if d == nil {
		return nil, term.TargetErr("no task matches '%s'", id)
	}
	if j := d.Jobs[id]; j != nil {
		return j, nil
	}
	if len(id) < 3 {
		return nil, term.TargetErr("no task matches '%s' (use exact ID or at least 3 prefix characters)", id)
	}
	var matches []*Job
	for _, j := range d.Jobs {
		if j != nil && strings.HasPrefix(j.ID, id) {
			matches = append(matches, j)
		}
	}
	if len(matches) == 1 {
		return matches[0], nil
	}
	if len(matches) > 1 {
		var openMatches []*Job
		for _, j := range matches {
			if !j.Closed {
				openMatches = append(openMatches, j)
			}
		}
		if len(openMatches) == 1 {
			return openMatches[0], nil
		}
		ids := make([]string, len(matches))
		for i, m := range matches {
			ids[i] = m.ID
		}
		sort.Strings(ids)
		return nil, term.TargetErr("ambiguous task ID '%s' (matches: %s)", id, strings.Join(ids, ", "))
	}
	return nil, term.TargetErr("no task matches '%s'", id)
}

// ArchiveTask archives a single task record (sets Closed=true, ends lease, clears dialog) without closing its pane.
// Non-terminal tasks are refused unless force is true.
func ArchiveTask(reg *Registry, clock Clock, id string, force bool) (*Task, error) {
	if clock == nil {
		clock = RealClock{}
	}
	id = strings.TrimSpace(id)
	if id == "" {
		return nil, term.UsageErr("task ID is required")
	}
	var out *Task
	var entry Entry
	err := reg.Update(func(d *Data) error {
		j, err := findJobByID(d, id)
		if err != nil {
			return err
		}
		if j.Closed {
			return term.UsageErr("task %s is already closed", j.ID)
		}
		if !IsTerminalTaskStatus(j.Status) && !force {
			return term.Errf(term.CodeGuard, "task %s is %s, not finished; use --force to archive", j.ID, j.Status)
		}
		now := clock.Now()
		l := d.Leases[j.Lease]
		ts := jobAgeTimestamp(j, l)
		j.Closed = true
		if j.Status == "running" {
			j.Status = "failed"
			if j.Summary == "" {
				j.Summary = "archived by operator"
			}
		}
		if j.Ended == 0 {
			if ts > 0 {
				j.Ended = ts
			} else {
				j.Ended = now
			}
		}
		closeLease(l, now)
		out = d.TaskView(j.ID)
		proj := ""
		pane := ""
		if l != nil {
			proj = l.Project
			pane = l.Pane
		}
		text := "archived by operator"
		if force {
			text = "force-archived by operator"
		}
		entry = Entry{
			Event:   "task.archive",
			Project: proj,
			Task:    j.ID,
			To:      pane,
			Status:  j.Status,
			Text:    text,
		}
		return nil
	})
	if err == nil {
		(&Journal{Root: reg.Root, Clock: clock}).Record(entry)
	}
	return out, err
}

// ArchiveAllSettledTasks atomically archives all non-closed settled jobs (done/lost) without closing any pane.
func ArchiveAllSettledTasks(reg *Registry, clock Clock) ([]string, error) {
	if clock == nil {
		clock = RealClock{}
	}
	var ids []string
	var entries []Entry
	err := reg.Update(func(d *Data) error {
		now := clock.Now()
		for _, j := range d.Jobs {
			if j == nil || j.Closed || !settled(j.Status) {
				continue
			}
			l := d.Leases[j.Lease]
			ts := jobAgeTimestamp(j, l)
			j.Closed = true
			if j.Ended == 0 {
				if ts > 0 {
					j.Ended = ts
				} else {
					j.Ended = now
				}
			}
			closeLease(l, now)
			ids = append(ids, j.ID)
			proj := ""
			pane := ""
			if l != nil {
				proj = l.Project
				pane = l.Pane
			}
			entries = append(entries, Entry{
				Event:   "task.archive",
				Project: proj,
				Task:    j.ID,
				To:      pane,
				Status:  j.Status,
				Text:    "archived settled task",
			})
		}
		return nil
	})
	if err == nil && len(entries) > 0 {
		jrn := &Journal{Root: reg.Root, Clock: clock}
		for _, e := range entries {
			jrn.Record(e)
		}
	}
	sort.Strings(ids)
	return ids, err
}

// ArchiveScope ends a scope's active lease (if any) and marks it dropped without closing its pane.
func ArchiveScope(reg *Registry, clock Clock, target string) (*ScopeView, error) {
	if clock == nil {
		clock = RealClock{}
	}
	target = strings.TrimSpace(target)
	if target == "" {
		return nil, term.UsageErr("scope target is required")
	}
	var view *ScopeView
	var entry Entry
	err := reg.Update(func(d *Data) error {
		s, err := d.FindScope(target, "")
		if err != nil {
			return err
		}
		now := clock.Now()
		pane := ""
		if s.Lease != "" {
			if l := d.Leases[s.Lease]; l != nil {
				pane = l.Pane
				closeLease(l, now)
			}
		}
		s.Lease = ""
		s.Dropped = true
		s.DroppedAt = now
		view = d.ScopeView(s.ID)
		entry = Entry{
			Event:   "scope.archive",
			Project: s.Project,
			ID:      s.ID,
			Scope:   s.Name,
			To:      pane,
			Status:  "dropped",
			Text:    "archived by operator",
		}
		return nil
	})
	if err == nil {
		(&Journal{Root: reg.Root, Clock: clock}).Record(entry)
	}
	return view, err
}

// FormatGCSummary renders a concise human-readable summary of a GCResult.
func (r *GCResult) FormatGCSummary() string {
	if r == nil {
		return "gc: no result"
	}
	mode := "pruned"
	if r.DryRun {
		mode = "would prune"
	}
	msg := fmt.Sprintf("state gc (%s): %s %d lease(s), %d job(s)", r.Backend, mode, r.PrunedLeases, r.PrunedJobs)
	if r.PrunedCoordinators > 0 {
		msg += fmt.Sprintf(", %d coord(s)", r.PrunedCoordinators)
	}
	if r.PrunedLeads > 0 {
		msg += fmt.Sprintf(", %d lead(s)", r.PrunedLeads)
	}
	if r.ArchivedJobs > 0 || r.ArchivedScopes > 0 {
		verb := "archived"
		if r.DryRun {
			verb = "would archive"
		}
		msg += fmt.Sprintf(", %s %d job(s), %d scope(s)", verb, r.ArchivedJobs, r.ArchivedScopes)
	}
	if r.PurgedJobs > 0 || r.PurgedLeases > 0 || r.PurgedScopes > 0 || r.PurgedCreated > 0 || r.PurgedNotices > 0 || r.PurgedBoard > 0 || r.PurgedInbox > 0 {
		verb := "purged"
		if r.DryRun {
			verb = "would purge"
		}
		msg += fmt.Sprintf(", %s %d job(s), %d lease(s), %d scope(s), %d created, %d notice(s), %d board, %d inbox",
			verb, r.PurgedJobs, r.PurgedLeases, r.PurgedScopes, r.PurgedCreated, r.PurgedNotices, r.PurgedBoard, r.PurgedInbox)
	}
	return msg
}
