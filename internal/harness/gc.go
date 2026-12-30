package harness

import (
	"sort"
	"strings"
)

const gcGraceSeconds = 60.0

// GCResult summarizes stale active leases (and their open jobs) marked lost by Tasks.GC.
type GCResult struct {
	DryRun       bool     `json:"dry_run"`
	Backend      string   `json:"backend"`
	PrunedLeases int      `json:"pruned_leases"`
	PrunedJobs   int      `json:"pruned_jobs"`
	LeaseIDs     []string `json:"lease_ids,omitempty"`
	JobIDs       []string `json:"job_ids,omitempty"`
}

// GC finds active leases on the current backend whose pane no longer exists (after a 60s grace
// window for in-flight spawns) and marks them (and any open non-closed job attached to them) lost.
// When dryRun is true, no state is modified. Records are never deleted.
func (t *Tasks) GC(dryRun bool) (*GCResult, error) {
	panes, err := t.Backend.ListPanes()
	if err != nil {
		return nil, err
	}
	live := make(map[string]bool, len(panes))
	for _, p := range panes {
		live[p.ID] = true
	}
	backend := t.Backend.Name()
	prefix := backend + ":"
	ref := t.Backend.ServerRef()
	now := t.clock().Now()

	res := &GCResult{
		DryRun:  dryRun,
		Backend: backend,
	}
	scan := func(d *Data, mutate bool) {
		for _, l := range d.Leases {
			if l == nil || l.State != "active" {
				continue
			}
			if !strings.HasPrefix(l.Pane, prefix) || !envMatchesRef(l.Ref, ref) {
				continue
			}
			if live[l.Pane] {
				continue
			}
			if now-l.Started <= gcGraceSeconds {
				continue
			}
			res.PrunedLeases++
			res.LeaseIDs = append(res.LeaseIDs, l.ID)
			if mutate {
				l.State = "lost"
				l.Ended = now
			}
			if l.Job != "" {
				if j := d.Jobs[l.Job]; j != nil && !j.Closed && open(j.Status) {
					res.PrunedJobs++
					res.JobIDs = append(res.JobIDs, j.ID)
					if mutate {
						j.Status = "lost"
						j.Ended = now
					}
				}
			}
		}
	}

	if dryRun {
		d, err := t.Reg.Read()
		if err != nil {
			return nil, err
		}
		scan(d, false)
		sort.Strings(res.LeaseIDs)
		sort.Strings(res.JobIDs)
		return res, nil
	}
	err = t.Reg.Update(func(d *Data) error {
		scan(d, true)
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Strings(res.LeaseIDs)
	sort.Strings(res.JobIDs)
	return res, nil
}
