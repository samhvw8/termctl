package harness

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/samhvw8/termctl/internal/term"
)

const boardVersion = 1

// DefaultClaimTTL is how long a board claim stays valid before auto-expiring back to open.
const DefaultClaimTTL = 30 * time.Minute

// BoardItem is one oracle-backed work item on the Software Factory Usenet claim board.
type BoardItem struct {
	ID        string      `json:"id"` // "b" + 6 hex
	Title     string      `json:"title"`
	Project   string      `json:"project"`
	Spec      string      `json:"spec,omitempty"`
	SpecFile  string      `json:"spec_file,omitempty"`
	Oracle    string      `json:"oracle"`
	Paths     []string    `json:"paths,omitempty"`
	Risk      string      `json:"risk"` // low, medium, high
	Priority  int         `json:"priority,omitempty"`
	Status    string      `json:"status"` // open, claimed, verify, needs-human, done, failed
	Claim     *BoardClaim `json:"claim,omitempty"`
	LastClaim *BoardClaim `json:"last_claim,omitempty"`
	Summary   string      `json:"summary,omitempty"`
	Evidence  string      `json:"evidence,omitempty"`
	AskID     string      `json:"ask_id,omitempty"`
	Attempts  int         `json:"attempts,omitempty"`
	CreatedAt float64     `json:"created_at"`
	UpdatedAt float64     `json:"updated_at"`
	Unknown   Unknown     `json:"-"`
}

// BoardClaim records an active TTL lease held by one worker over an item and its declared paths.
type BoardClaim struct {
	Owner     string   `json:"owner"`
	OwnerName string   `json:"owner_name,omitempty"`
	TaskID    string   `json:"task_id,omitempty"`
	Paths     []string `json:"paths,omitempty"`
	ClaimedAt float64  `json:"claimed_at"`
	ExpiresAt float64  `json:"expires_at"`
	Unknown   Unknown  `json:"-"`
}

// BoardData is the persisted claim board state.
type BoardData struct {
	Version int                   `json:"version"`
	Items   map[string]*BoardItem `json:"items"`
	Unknown Unknown               `json:"-"`
}

func (x *BoardData) UnmarshalJSON(b []byte) (err error) {
	type plain BoardData
	x.Unknown, err = decodeKeeping(b, (*plain)(x))
	return err
}

func (x BoardData) MarshalJSON() ([]byte, error) {
	type plain BoardData
	return encodeKeeping(plain(x), x.Unknown)
}

func (x *BoardItem) UnmarshalJSON(b []byte) (err error) {
	type plain BoardItem
	x.Unknown, err = decodeKeeping(b, (*plain)(x))
	return err
}

func (x BoardItem) MarshalJSON() ([]byte, error) {
	type plain BoardItem
	return encodeKeeping(plain(x), x.Unknown)
}

func (x *BoardClaim) UnmarshalJSON(b []byte) (err error) {
	type plain BoardClaim
	x.Unknown, err = decodeKeeping(b, (*plain)(x))
	return err
}

func (x BoardClaim) MarshalJSON() ([]byte, error) {
	type plain BoardClaim
	return encodeKeeping(plain(x), x.Unknown)
}

// BoardStore manages atomic, flock-guarded reads and writes to <root>/board.json.
type BoardStore struct {
	Root    string
	Path    string
	Clock   Clock
	Journal *Journal
}

// NewBoardStore creates a BoardStore under root (DefaultRoot when empty).
func NewBoardStore(root string, clock Clock) *BoardStore {
	if root == "" {
		root = DefaultRoot()
	}
	if clock == nil {
		clock = RealClock{}
	}
	return &BoardStore{
		Root:    root,
		Path:    filepath.Join(root, "board.json"),
		Clock:   clock,
		Journal: &Journal{Root: root, Clock: clock},
	}
}

func emptyBoardData() *BoardData {
	return &BoardData{Version: boardVersion, Items: map[string]*BoardItem{}}
}

func (s *BoardStore) now() float64 {
	if s.Clock == nil {
		return RealClock{}.Now()
	}
	return s.Clock.Now()
}

func (s *BoardStore) decode(raw []byte, readErr error) (*BoardData, error) {
	if errors.Is(readErr, os.ErrNotExist) {
		return emptyBoardData(), nil
	}
	if readErr != nil {
		return nil, term.BackendErr("board store: %v", readErr)
	}
	d := emptyBoardData()
	if err := json.Unmarshal(raw, d); err != nil {
		return nil, term.BackendErr("board store is corrupt: %s: %v", s.Path, err)
	}
	if d.Version == 0 {
		d.Version = boardVersion
	}
	if d.Items == nil {
		d.Items = map[string]*BoardItem{}
	}
	for id, it := range d.Items {
		if it == nil {
			return nil, term.BackendErr("board store is corrupt: %s: item %s is null", s.Path, id)
		}
	}
	return d, nil
}

// Read returns a consistent snapshot of the board with expired claims resolved in memory.
func (s *BoardStore) Read() (*BoardData, error) {
	raw, err := os.ReadFile(s.Path)
	d, err := s.decode(raw, err)
	if err != nil {
		return nil, err
	}
	expireClaims(d, s.now())
	return d, nil
}

// Update locks the board, expires stale claims, runs fn, and writes back on success.
func (s *BoardStore) Update(fn func(*BoardData, float64) error) error {
	return withFlock(s.Root, "board.lock", "board store", func() error {
		raw, readErr := os.ReadFile(s.Path)
		d, err := s.decode(raw, readErr)
		if err != nil {
			return err
		}
		now := s.now()
		expireClaims(d, now)
		if err := fn(d, now); err != nil {
			return err
		}
		return atomicWriteJSON(s.Root, s.Path, ".board-", "board store", d)
	})
}

func expireClaims(d *BoardData, now float64) bool {
	changed := false
	for _, it := range d.Items {
		if it.Status == "claimed" && it.Claim != nil && now >= it.Claim.ExpiresAt {
			it.Status = "open"
			it.Claim = nil
			it.LastClaim = nil
			it.UpdatedAt = now
			changed = true
		}
	}
	return changed
}

// ValidBoardRisk reports whether risk is low, medium, or high.
func ValidBoardRisk(risk string) bool {
	return risk == "low" || risk == "medium" || risk == "high"
}

// ValidBoardStatus reports whether status is a known board state.
func ValidBoardStatus(status string) bool {
	switch status {
	case "open", "claimed", "verify", "needs-human", "done", "failed":
		return true
	default:
		return false
	}
}

func cleanPaths(paths []string) []string {
	var out []string
	seen := map[string]bool{}
	for _, raw := range paths {
		for _, part := range strings.Split(raw, ",") {
			p := normalizeBoardPath(part)
			if p == "" || seen[p] {
				continue
			}
			seen[p] = true
			out = append(out, p)
		}
	}
	return out
}

func normalizeBoardPath(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	s = filepath.ToSlash(s)
	s = strings.TrimPrefix(s, "./")
	s = strings.TrimSuffix(s, "/")
	if s == "" {
		return "."
	}
	cleaned := filepath.ToSlash(filepath.Clean(s))
	if cleaned == "" {
		return "."
	}
	return cleaned
}

func stripGlobSuffix(p string) string {
	p = strings.TrimSuffix(p, "/**")
	p = strings.TrimSuffix(p, "/*")
	if p == "" {
		return "."
	}
	return p
}

func hasGlobMeta(p string) bool {
	return strings.ContainsAny(p, "*?[\\")
}

// globDirPrefix returns the longest prefix of complete literal path segments
// strictly before the first segment containing glob metacharacters, or "*" if
// the first segment itself contains glob metacharacters.
func globDirPrefix(p string) string {
	segs := strings.Split(p, "/")
	for i, seg := range segs {
		if hasGlobMeta(seg) {
			if i == 0 {
				return "*"
			}
			prefix := strings.Join(segs[:i], "/")
			if prefix == "" {
				return "*"
			}
			return prefix
		}
	}
	return p
}

// PathsOverlap reports whether two declared repo-relative path specs can touch the same files.
func PathsOverlap(a, b string) bool {
	na, nb := normalizeBoardPath(a), normalizeBoardPath(b)
	if na == "" || nb == "" {
		return false
	}
	if na == "." || na == "*" || na == "**" || nb == "." || nb == "*" || nb == "**" {
		return true
	}
	sa, sb := stripGlobSuffix(na), stripGlobSuffix(nb)
	if sa == "." || sa == "*" || sb == "." || sb == "*" {
		return true
	}
	if sa == sb || strings.HasPrefix(sa, sb+"/") || strings.HasPrefix(sb, sa+"/") {
		return true
	}
	if hasGlobMeta(na) {
		if ok, _ := filepath.Match(na, nb); ok {
			return true
		}
		if ok, _ := filepath.Match(na, sb); ok {
			return true
		}
	}
	if hasGlobMeta(nb) {
		if ok, _ := filepath.Match(nb, na); ok {
			return true
		}
		if ok, _ := filepath.Match(nb, sa); ok {
			return true
		}
	}
	if hasGlobMeta(na) || hasGlobMeta(nb) {
		pa, pb := globDirPrefix(sa), globDirPrefix(sb)
		if pa == "*" || pb == "*" {
			return true
		}
		if pa == pb || strings.HasPrefix(pa, pb+"/") || strings.HasPrefix(pb, pa+"/") {
			return true
		}
	}
	return false
}

// PathsListOverlap reports the first overlapping path pair across two path slices, if any.
func PathsListOverlap(a, b []string) (string, string, bool) {
	for _, pa := range a {
		for _, pb := range b {
			if PathsOverlap(pa, pb) {
				return pa, pb, true
			}
		}
	}
	return "", "", false
}

func cleanProject(project string) string {
	if strings.TrimSpace(project) == "" {
		return ""
	}
	p := ExpandHome(strings.TrimSpace(project))
	if abs, err := filepath.Abs(p); err == nil {
		p = abs
	}
	return filepath.Clean(p)
}

func sameProject(a, b string) bool {
	ca, cb := cleanProject(a), cleanProject(b)
	if ca == "" || cb == "" {
		return ca == cb
	}
	return ca == cb
}

// BoardPostOpts configures posting a new spec item onto the board.
type BoardPostOpts struct {
	Title    string
	Project  string
	Spec     string
	SpecFile string
	Oracle   string
	Paths    []string
	Risk     string
	Priority int
	Actor    string
}

// Post creates and stores a new open spec item.
func (s *BoardStore) Post(opts BoardPostOpts) (*BoardItem, error) {
	title := strings.TrimSpace(opts.Title)
	if title == "" {
		return nil, term.UsageErr("board post needs --title")
	}
	oracle := strings.TrimSpace(opts.Oracle)
	if oracle == "" {
		return nil, term.UsageErr("board post needs --oracle (a failing command or check)")
	}
	risk := strings.ToLower(strings.TrimSpace(opts.Risk))
	if risk == "" {
		risk = "medium"
	}
	if !ValidBoardRisk(risk) {
		return nil, term.UsageErr("board post: unknown --risk %q (want low, medium, or high)", opts.Risk)
	}
	project := cleanProject(opts.Project)
	if project == "" {
		project = ProjectOf(nil)
	}
	var item *BoardItem
	err := s.Update(func(d *BoardData, now float64) error {
		id := newID("b", func(cand string) bool { return d.Items[cand] != nil })
		item = &BoardItem{
			ID:        id,
			Title:     title,
			Project:   project,
			Spec:      strings.TrimSpace(opts.Spec),
			SpecFile:  strings.TrimSpace(opts.SpecFile),
			Oracle:    oracle,
			Paths:     cleanPaths(opts.Paths),
			Risk:      risk,
			Priority:  opts.Priority,
			Status:    "open",
			CreatedAt: now,
			UpdatedAt: now,
		}
		d.Items[id] = item
		return nil
	})
	if err != nil {
		return nil, err
	}
	s.Journal.Record(Entry{
		Event:   "board.post",
		Project: item.Project,
		From:    opts.Actor,
		ID:      item.ID,
		Status:  item.Status,
		Text:    fmt.Sprintf("%s [risk=%s]", item.Title, item.Risk),
		File:    item.SpecFile,
	})
	return item, nil
}

// List returns board items filtered by project and status (empty means all), sorted by priority then time.
func (s *BoardStore) List(project, status string) ([]*BoardItem, error) {
	if status != "" && !ValidBoardStatus(status) {
		return nil, term.UsageErr("board ls: unknown --status %q", status)
	}
	d, err := s.Read()
	if err != nil {
		return nil, err
	}
	proj := cleanProject(project)
	out := []*BoardItem{}
	for _, it := range d.Items {
		if proj != "" && !sameProject(it.Project, proj) {
			continue
		}
		if status != "" && it.Status != status {
			continue
		}
		out = append(out, it)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Priority != out[j].Priority {
			return out[i].Priority > out[j].Priority
		}
		if out[i].CreatedAt != out[j].CreatedAt {
			return out[i].CreatedAt < out[j].CreatedAt
		}
		return out[i].ID < out[j].ID
	})
	return out, nil
}

// Get fetches one board item by ID with expiry applied.
func (s *BoardStore) Get(id string) (*BoardItem, error) {
	d, err := s.Read()
	if err != nil {
		return nil, err
	}
	it := d.Items[id]
	if it == nil {
		return nil, term.TargetErr("board item %s not found", id)
	}
	return it, nil
}

// BoardClaimOpts configures claiming a board item.
type BoardClaimOpts struct {
	Owner     string
	OwnerName string
	TaskID    string
	Paths     []string
	TTL       time.Duration
}

// Claim atomically claims an open item (or renews an existing claim by the same owner) if no live
// claim in the same project holds an overlapping path.
func (s *BoardStore) Claim(id string, opts BoardClaimOpts) (*BoardItem, error) {
	owner := strings.TrimSpace(opts.Owner)
	if owner == "" {
		return nil, term.UsageErr("board claim needs --owner (or run from inside a pane)")
	}
	ttl := opts.TTL
	if ttl <= 0 {
		ttl = DefaultClaimTTL
	}
	var item *BoardItem
	err := s.Update(func(d *BoardData, now float64) error {
		it := d.Items[id]
		if it == nil {
			return term.TargetErr("board item %s not found", id)
		}
		switch it.Status {
		case "open":
		case "claimed":
			if it.Claim != nil && it.Claim.Owner != owner {
				return term.Errf(term.CodeGuard, "board %s is already claimed by %s (%ds left)", id, it.Claim.Owner, int(it.Claim.ExpiresAt-now))
			}
		default:
			return term.Errf(term.CodeGuard, "board %s has status %s and cannot be claimed", id, it.Status)
		}
		paths := cleanPaths(opts.Paths)
		if len(paths) == 0 {
			paths = append([]string{}, it.Paths...)
		}
		for _, other := range d.Items {
			if other.ID == it.ID || other.Status != "claimed" || other.Claim == nil {
				continue
			}
			if !sameProject(it.Project, other.Project) || other.Claim.Owner == owner {
				continue
			}
			if pa, pb, ok := PathsListOverlap(paths, other.Claim.Paths); ok {
				return term.Errf(term.CodeGuard, "board %s path %q overlaps live claim %s (%q owned by %s)", id, pa, other.ID, pb, other.Claim.Owner)
			}
		}
		isNew := it.Status != "claimed"
		if isNew {
			it.Attempts++
		}
		it.Status = "claimed"
		it.LastClaim = nil
		it.Claim = &BoardClaim{
			Owner:     owner,
			OwnerName: strings.TrimSpace(opts.OwnerName),
			TaskID:    strings.TrimSpace(opts.TaskID),
			Paths:     paths,
			ClaimedAt: now,
			ExpiresAt: now + ttl.Seconds(),
		}
		it.UpdatedAt = now
		item = it
		return nil
	})
	if err != nil {
		return nil, err
	}
	s.Journal.Record(Entry{
		Event:   "board.claim",
		Project: item.Project,
		From:    owner,
		Task:    item.Claim.TaskID,
		ID:      item.ID,
		Status:  item.Status,
		Text:    fmt.Sprintf("claimed %s (ttl=%s, paths=%s)", item.ID, ttl.Round(time.Second), strings.Join(item.Claim.Paths, ",")),
	})
	return item, nil
}

// Renew extends an active claim's TTL.
func (s *BoardStore) Renew(id, owner string, ttl time.Duration, force bool) (*BoardItem, error) {
	owner = strings.TrimSpace(owner)
	if ttl <= 0 {
		ttl = DefaultClaimTTL
	}
	var item *BoardItem
	err := s.Update(func(d *BoardData, now float64) error {
		it := d.Items[id]
		if it == nil {
			return term.TargetErr("board item %s not found", id)
		}
		if it.Status != "claimed" || it.Claim == nil {
			return term.Errf(term.CodeGuard, "board %s is not claimed (status=%s)", id, it.Status)
		}
		if !force && (owner == "" || it.Claim.Owner != owner) {
			if owner == "" {
				return term.Errf(term.CodeGuard, "board %s is claimed by %s; specify --owner %s or --force", id, it.Claim.Owner, it.Claim.Owner)
			}
			return term.Errf(term.CodeGuard, "board %s is claimed by %s, not %s", id, it.Claim.Owner, owner)
		}
		it.Claim.ExpiresAt = now + ttl.Seconds()
		it.UpdatedAt = now
		item = it
		return nil
	})
	if err != nil {
		return nil, err
	}
	return item, nil
}

// BoardReleaseOpts configures releasing or advancing a board item.
type BoardReleaseOpts struct {
	Owner    string
	Status   string
	Summary  string
	Evidence string
	AskID    string
	Force    bool
}

// Release releases a claim and transitions the item to open, verify, needs-human, done, or failed.
func (s *BoardStore) Release(id string, opts BoardReleaseOpts) (*BoardItem, error) {
	owner := strings.TrimSpace(opts.Owner)
	status := strings.TrimSpace(opts.Status)
	if status == "" {
		status = "open"
	}
	if status == "claimed" || !ValidBoardStatus(status) {
		return nil, term.UsageErr("board release: invalid --status %q (want open, verify, needs-human, done, or failed)", opts.Status)
	}
	var item *BoardItem
	err := s.Update(func(d *BoardData, now float64) error {
		it := d.Items[id]
		if it == nil {
			return term.TargetErr("board item %s not found", id)
		}
		if it.Status == "claimed" && it.Claim != nil && !opts.Force && (owner == "" || it.Claim.Owner != owner) {
			if owner == "" {
				return term.Errf(term.CodeGuard, "board %s is claimed by %s; specify --owner %s or --force", id, it.Claim.Owner, it.Claim.Owner)
			}
			return term.Errf(term.CodeGuard, "board %s is claimed by %s, not %s (use --force to override)", id, it.Claim.Owner, owner)
		}
		if status == "open" {
			it.LastClaim = nil
		} else if it.Claim != nil {
			cp := *it.Claim
			if it.Claim.Paths != nil {
				cp.Paths = append([]string(nil), it.Claim.Paths...)
			}
			it.LastClaim = &cp
		}
		it.Status = status
		it.Claim = nil
		if s := strings.TrimSpace(opts.Summary); s != "" {
			it.Summary = s
		}
		if e := strings.TrimSpace(opts.Evidence); e != "" {
			it.Evidence = e
		}
		if a := strings.TrimSpace(opts.AskID); a != "" {
			it.AskID = a
		}
		it.UpdatedAt = now
		item = it
		return nil
	})
	if err != nil {
		return nil, err
	}
	s.Journal.Record(Entry{
		Event:   "board.release",
		Project: item.Project,
		From:    owner,
		ID:      item.ID,
		Status:  item.Status,
		Text:    item.Summary,
	})
	return item, nil
}

// PurgeDone counts (and deletes when dryRun is false) completed board items with no active claim
// whose latest timestamp (UpdatedAt, else CreatedAt) is strictly positive and <= cutoff.
func (s *BoardStore) PurgeDone(cutoff float64, dryRun bool) (int, error) {
	if cutoff <= 0 {
		return 0, nil
	}
	count := 0
	scan := func(d *BoardData, mutate bool) {
		if d == nil {
			return
		}
		for id, it := range d.Items {
			if it == nil || it.Status != "done" || it.Claim != nil {
				continue
			}
			ts := it.UpdatedAt
			if it.CreatedAt > ts {
				ts = it.CreatedAt
			}
			if ts <= 0 || ts > cutoff {
				continue
			}
			count++
			if mutate {
				delete(d.Items, id)
			}
		}
	}
	if dryRun {
		d, err := s.Read()
		if err != nil {
			return 0, err
		}
		scan(d, false)
		return count, nil
	}
	err := s.Update(func(d *BoardData, _ float64) error {
		scan(d, true)
		return nil
	})
	return count, err
}
