package harness

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"

	"github.com/samhvw8/termctl/internal/term"
)

const inboxVersion = 1

// AskOption is one structured choice presented in an inbox card.
type AskOption struct {
	Key         string  `json:"key"`
	Label       string  `json:"label"`
	Description string  `json:"description,omitempty"`
	Recommended bool    `json:"recommended,omitempty"`
	Unknown     Unknown `json:"-"`
}

// AskAnswer records the operator's decision on an AskItem.
type AskAnswer struct {
	Pick    string  `json:"pick,omitempty"`
	Action  string  `json:"action,omitempty"`
	Text    string  `json:"text,omitempty"`
	By      string  `json:"by,omitempty"`
	At      float64 `json:"at"`
	Unknown Unknown `json:"-"`
}

// AskItem is one structured escalation or artifact review request sent to the human Decision Inbox.
type AskItem struct {
	ID           string            `json:"id"`   // "a" + 6 hex
	Kind         string            `json:"kind"` // decision, approval, info, artifact
	Risk         string            `json:"risk"` // low, medium, high
	Title        string            `json:"title"`
	Summary      string            `json:"summary,omitempty"`
	Body         string            `json:"body,omitempty"`
	Artifact     string            `json:"artifact,omitempty"`
	Options      []AskOption       `json:"options,omitempty"`
	Status       string            `json:"status"` // pending, answered, dismissed
	Project      string            `json:"project,omitempty"`
	Pane         string            `json:"pane,omitempty"`
	Backend      string            `json:"backend,omitempty"`
	Ref          map[string]string `json:"ref,omitempty"`
	Harness      string            `json:"harness,omitempty"`
	TaskID       string            `json:"task_id,omitempty"`
	Scope        string            `json:"scope,omitempty"`
	BoardID      string            `json:"board_id,omitempty"`
	WaiterPID    int               `json:"waiter_pid,omitempty"`
	CreatedAt    float64           `json:"created_at"`
	UpdatedAt    float64           `json:"updated_at"`
	Answer       *AskAnswer        `json:"answer,omitempty"`
	DeliverError string            `json:"deliver_error,omitempty"`
	Unknown      Unknown           `json:"-"`
}

// InboxData is the persisted Decision Inbox state.
type InboxData struct {
	Version int                 `json:"version"`
	Items   map[string]*AskItem `json:"items"`
	Unknown Unknown             `json:"-"`
}

func (x *InboxData) UnmarshalJSON(b []byte) (err error) {
	type plain InboxData
	x.Unknown, err = decodeKeeping(b, (*plain)(x))
	return err
}

func (x InboxData) MarshalJSON() ([]byte, error) {
	type plain InboxData
	return encodeKeeping(plain(x), x.Unknown)
}

func (x *AskItem) UnmarshalJSON(b []byte) (err error) {
	type plain AskItem
	x.Unknown, err = decodeKeeping(b, (*plain)(x))
	return err
}

func (x AskItem) MarshalJSON() ([]byte, error) {
	type plain AskItem
	return encodeKeeping(plain(x), x.Unknown)
}

func (x *AskOption) UnmarshalJSON(b []byte) (err error) {
	type plain AskOption
	x.Unknown, err = decodeKeeping(b, (*plain)(x))
	return err
}

func (x AskOption) MarshalJSON() ([]byte, error) {
	type plain AskOption
	return encodeKeeping(plain(x), x.Unknown)
}

func (x *AskAnswer) UnmarshalJSON(b []byte) (err error) {
	type plain AskAnswer
	x.Unknown, err = decodeKeeping(b, (*plain)(x))
	return err
}

func (x AskAnswer) MarshalJSON() ([]byte, error) {
	type plain AskAnswer
	return encodeKeeping(plain(x), x.Unknown)
}

// InboxStore manages atomic, flock-guarded reads and writes to <root>/inbox.json.
type InboxStore struct {
	Root    string
	Path    string
	Clock   Clock
	Journal *Journal
}

// NewInboxStore creates an InboxStore under root (DefaultRoot when empty).
func NewInboxStore(root string, clock Clock) *InboxStore {
	if root == "" {
		root = DefaultRoot()
	}
	if clock == nil {
		clock = RealClock{}
	}
	return &InboxStore{
		Root:    root,
		Path:    filepath.Join(root, "inbox.json"),
		Clock:   clock,
		Journal: &Journal{Root: root, Clock: clock},
	}
}

func emptyInboxData() *InboxData {
	return &InboxData{Version: inboxVersion, Items: map[string]*AskItem{}}
}

func (s *InboxStore) now() float64 {
	if s.Clock == nil {
		return RealClock{}.Now()
	}
	return s.Clock.Now()
}

func (s *InboxStore) decode(raw []byte, readErr error) (*InboxData, error) {
	if errors.Is(readErr, os.ErrNotExist) {
		return emptyInboxData(), nil
	}
	if readErr != nil {
		return nil, term.BackendErr("inbox store: %v", readErr)
	}
	d := emptyInboxData()
	if err := json.Unmarshal(raw, d); err != nil {
		return nil, term.BackendErr("inbox store is corrupt: %s: %v", s.Path, err)
	}
	if d.Version == 0 {
		d.Version = inboxVersion
	}
	if d.Items == nil {
		d.Items = map[string]*AskItem{}
	}
	for id, it := range d.Items {
		if it == nil {
			return nil, term.BackendErr("inbox store is corrupt: %s: item %s is null", s.Path, id)
		}
	}
	return d, nil
}

// Read returns a consistent snapshot of the inbox store.
func (s *InboxStore) Read() (*InboxData, error) {
	raw, err := os.ReadFile(s.Path)
	return s.decode(raw, err)
}

// Update locks the inbox, runs fn, and writes back on success.
func (s *InboxStore) Update(fn func(*InboxData, float64) error) error {
	return withFlock(s.Root, "inbox.lock", "inbox store", func() error {
		raw, readErr := os.ReadFile(s.Path)
		d, err := s.decode(raw, readErr)
		if err != nil {
			return err
		}
		if err := fn(d, s.now()); err != nil {
			return err
		}
		return atomicWriteJSON(s.Root, s.Path, ".inbox-", "inbox store", d)
	})
}

// ValidAskKind reports whether kind is decision, approval, info, or artifact.
func ValidAskKind(kind string) bool {
	switch kind {
	case "decision", "approval", "info", "artifact":
		return true
	default:
		return false
	}
}

// ParseAskOption parses "*Label:Description" or "Label" into an AskOption.
func ParseAskOption(raw string, index int) (AskOption, error) {
	s := strings.TrimSpace(raw)
	rec := false
	if strings.HasPrefix(s, "*") {
		rec = true
		s = strings.TrimSpace(strings.TrimPrefix(s, "*"))
	}
	label, desc, _ := strings.Cut(s, ":")
	label = strings.TrimSpace(label)
	desc = strings.TrimSpace(desc)
	if label == "" {
		return AskOption{}, term.UsageErr("ask --option %q needs a non-empty label", raw)
	}
	return AskOption{
		Key:         strconv.Itoa(index),
		Label:       label,
		Description: desc,
		Recommended: rec,
	}, nil
}

// AskOpts configures creating an inbox AskItem.
type AskOpts struct {
	Kind     string
	Risk     string
	Title    string
	Summary  string
	Body     string
	Artifact string
	Options  []AskOption
	Project  string
	Pane     string
	Backend  string
	Ref      map[string]string
	Harness  string
	TaskID   string
	Scope    string
	BoardID  string
}

// Ask creates and stores a new pending AskItem.
func (s *InboxStore) Ask(opts AskOpts) (*AskItem, error) {
	title := strings.TrimSpace(opts.Title)
	if title == "" {
		return nil, term.UsageErr("ask needs --title")
	}
	kind := strings.ToLower(strings.TrimSpace(opts.Kind))
	if kind == "" {
		kind = "decision"
	}
	if !ValidAskKind(kind) {
		return nil, term.UsageErr("ask: unknown --kind %q (want decision, approval, info, or artifact)", opts.Kind)
	}
	risk := strings.ToLower(strings.TrimSpace(opts.Risk))
	if risk == "" {
		risk = "medium"
	}
	if !ValidBoardRisk(risk) {
		return nil, term.UsageErr("ask: unknown --risk %q (want low, medium, or high)", opts.Risk)
	}
	var options []AskOption
	for i, o := range opts.Options {
		o.Label = strings.TrimSpace(o.Label)
		o.Description = strings.TrimSpace(o.Description)
		if o.Label == "" {
			return nil, term.UsageErr("ask option %d needs a label", i+1)
		}
		if strings.TrimSpace(o.Key) == "" {
			o.Key = strconv.Itoa(i + 1)
		}
		options = append(options, o)
	}
	project := cleanProject(opts.Project)
	var item *AskItem
	err := s.Update(func(d *InboxData, now float64) error {
		id := newID("a", func(cand string) bool { return d.Items[cand] != nil })
		item = &AskItem{
			ID:        id,
			Kind:      kind,
			Risk:      risk,
			Title:     title,
			Summary:   strings.TrimSpace(opts.Summary),
			Body:      strings.TrimSpace(opts.Body),
			Artifact:  strings.TrimSpace(opts.Artifact),
			Options:   options,
			Status:    "pending",
			Project:   project,
			Pane:      strings.TrimSpace(opts.Pane),
			Backend:   strings.TrimSpace(opts.Backend),
			Ref:       copyMap(opts.Ref),
			Harness:   strings.TrimSpace(opts.Harness),
			TaskID:    strings.TrimSpace(opts.TaskID),
			Scope:     strings.TrimSpace(opts.Scope),
			BoardID:   strings.TrimSpace(opts.BoardID),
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
		Event:   "inbox.ask",
		Project: item.Project,
		From:    item.Pane,
		Task:    item.TaskID,
		Scope:   item.Scope,
		ID:      item.ID,
		Status:  item.Status,
		Text:    fmt.Sprintf("[%s/%s] %s", item.Risk, item.Kind, item.Title),
	})
	return item, nil
}

func copyMap(m map[string]string) map[string]string {
	if len(m) == 0 {
		return nil
	}
	out := make(map[string]string, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

// Get fetches one AskItem by ID.
func (s *InboxStore) Get(id string) (*AskItem, error) {
	d, err := s.Read()
	if err != nil {
		return nil, err
	}
	it := d.Items[id]
	if it == nil {
		return nil, term.TargetErr("inbox item %s not found", id)
	}
	return it, nil
}

// List returns AskItems filtered by pending/all and optional project.
func (s *InboxStore) List(includeAll bool, project string) ([]*AskItem, error) {
	d, err := s.Read()
	if err != nil {
		return nil, err
	}
	proj := cleanProject(project)
	out := []*AskItem{}
	for _, it := range d.Items {
		if !includeAll && it.Status != "pending" {
			continue
		}
		if proj != "" && !sameProject(it.Project, proj) {
			continue
		}
		out = append(out, it)
	}
	sortAskItems(out)
	return out, nil
}

func riskRank(risk string) int {
	switch risk {
	case "high":
		return 3
	case "medium":
		return 2
	case "low":
		return 1
	default:
		return 0
	}
}

func sortAskItems(items []*AskItem) {
	sort.Slice(items, func(i, j int) bool {
		pi := items[i].Status == "pending"
		pj := items[j].Status == "pending"
		if pi != pj {
			return pi
		}
		ri, rj := riskRank(items[i].Risk), riskRank(items[j].Risk)
		if ri != rj {
			return ri > rj
		}
		if items[i].CreatedAt != items[j].CreatedAt {
			return items[i].CreatedAt > items[j].CreatedAt
		}
		return items[i].ID < items[j].ID
	})
}

// ReplyOpts configures answering an AskItem.
type ReplyOpts struct {
	Pick   string
	Action string
	Text   string
	By     string
	Force  bool
}

func resolveAskOption(options []AskOption, pick string) (string, string, error) {
	p := strings.TrimSpace(pick)
	if p == "" {
		return "", "", nil
	}
	if len(options) == 0 {
		return p, p, nil
	}
	for _, o := range options {
		if strings.EqualFold(o.Key, p) || strings.EqualFold(o.Label, p) {
			return o.Key, o.Label, nil
		}
	}
	if n, err := strconv.Atoi(p); err == nil && n >= 1 && n <= len(options) {
		o := options[n-1]
		return o.Key, o.Label, nil
	}
	return "", "", term.UsageErr("invalid choice %q (expected 1-%d or option label)", pick, len(options))
}

// Reply records the human decision on an AskItem and marks it answered.
func (s *InboxStore) Reply(id string, opts ReplyOpts) (*AskItem, error) {
	pick := strings.TrimSpace(opts.Pick)
	action := strings.TrimSpace(opts.Action)
	text := strings.TrimSpace(opts.Text)
	if pick == "" && action == "" && text == "" {
		return nil, term.UsageErr("inbox reply needs --pick, --approve, --reject, or --text")
	}
	by := strings.TrimSpace(opts.By)
	if by == "" {
		by = "human"
	}
	var item *AskItem
	err := s.Update(func(d *InboxData, now float64) error {
		it := d.Items[id]
		if it == nil {
			return term.TargetErr("inbox item %s not found", id)
		}
		if it.Status != "pending" && !opts.Force {
			return term.Errf(term.CodeGuard, "inbox %s is already %s", id, it.Status)
		}
		resolvedPick, pickLabel, err := resolveAskOption(it.Options, pick)
		if err != nil {
			return err
		}
		if action == "" && resolvedPick != "" {
			action = pickLabel
		}
		it.Answer = &AskAnswer{
			Pick:   resolvedPick,
			Action: action,
			Text:   text,
			By:     by,
			At:     now,
		}
		it.Status = "answered"
		it.WaiterPID = 0
		it.DeliverError = ""
		it.UpdatedAt = now
		item = it
		return nil
	})
	if err != nil {
		return nil, err
	}
	s.Journal.Record(Entry{
		Event:   "inbox.reply",
		Project: item.Project,
		To:      item.Pane,
		Task:    item.TaskID,
		Scope:   item.Scope,
		ID:      item.ID,
		Status:  item.Status,
		Text:    FormatReplyNotice(item),
	})
	return item, nil
}

// Dismiss marks an AskItem as dismissed without an answer.
func (s *InboxStore) Dismiss(id, by string) (*AskItem, error) {
	by = strings.TrimSpace(by)
	if by == "" {
		by = "human"
	}
	var item *AskItem
	err := s.Update(func(d *InboxData, now float64) error {
		it := d.Items[id]
		if it == nil {
			return term.TargetErr("inbox item %s not found", id)
		}
		if it.Status != "pending" {
			return term.Errf(term.CodeGuard, "inbox %s is already %s", id, it.Status)
		}
		it.Status = "dismissed"
		it.WaiterPID = 0
		it.UpdatedAt = now
		it.Answer = &AskAnswer{Action: "dismissed", By: by, At: now}
		item = it
		return nil
	})
	if err != nil {
		return nil, err
	}
	s.Journal.Record(Entry{
		Event:   "inbox.dismiss",
		Project: item.Project,
		To:      item.Pane,
		Task:    item.TaskID,
		Scope:   item.Scope,
		ID:      item.ID,
		Status:  item.Status,
		Text:    fmt.Sprintf("dismissed by %s", by),
	})
	return item, nil
}

// SetWaiterPID records or clears the PID of a synchronous `ask --wait` caller.
func (s *InboxStore) SetWaiterPID(id string, pid int) error {
	return s.Update(func(d *InboxData, _ float64) error {
		it := d.Items[id]
		if it == nil {
			return nil
		}
		it.WaiterPID = pid
		return nil
	})
}

// SetDeliverError records why a wake-up notice to the asking pane could not be delivered.
func (s *InboxStore) SetDeliverError(id, msg string) error {
	return s.Update(func(d *InboxData, _ float64) error {
		it := d.Items[id]
		if it == nil {
			return nil
		}
		it.DeliverError = strings.TrimSpace(msg)
		return nil
	})
}

// WaitForAnswer blocks until an AskItem leaves pending status or timeoutSec expires.
func (s *InboxStore) WaitForAnswer(id string, timeoutSec float64) (*AskItem, error) {
	if timeoutSec <= 0 {
		timeoutSec = DefaultTimeout
	}
	pid := os.Getpid()
	_ = s.SetWaiterPID(id, pid)
	defer func() {
		_ = s.Update(func(d *InboxData, _ float64) error {
			if it := d.Items[id]; it != nil && it.WaiterPID == pid {
				it.WaiterPID = 0
			}
			return nil
		})
	}()
	deadline := s.now() + timeoutSec
	for {
		it, err := s.Get(id)
		if err != nil {
			return nil, err
		}
		if it.Status != "pending" {
			return it, nil
		}
		if s.now() >= deadline {
			return nil, term.Errf(term.CodeTimeout, "timed out waiting for inbox %s after %.0fs", id, timeoutSec)
		}
		s.Clock.Sleep(poll)
	}
}

// ProcessAlive reports whether pid exists on this host.
func ProcessAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	return syscall.Kill(pid, 0) == nil
}

// SanitizeTerminalText strips ANSI/OSC escape sequences and replaces control bytes with spaces.
func SanitizeTerminalText(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	runes := []rune(s)
	for i := 0; i < len(runes); i++ {
		r := runes[i]
		if r == '\x1b' {
			if i+1 < len(runes) {
				next := runes[i+1]
				switch next {
				case '[': // CSI: ESC [ ... final byte 0x40..0x7e
					i += 2
					for i < len(runes) && (runes[i] < 0x40 || runes[i] > 0x7e) {
						i++
					}
					continue
				case ']': // OSC: ESC ] ... BEL or ST (ESC \)
					i += 2
					for i < len(runes) {
						if runes[i] == '\x07' {
							break
						}
						if runes[i] == '\x1b' && i+1 < len(runes) && runes[i+1] == '\\' {
							i++
							break
						}
						i++
					}
					continue
				default:
					i++
					continue
				}
			}
			continue
		}
		if r == '\n' || r == '\r' || r == '\t' {
			b.WriteByte(' ')
			continue
		}
		if r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f) {
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

func sanitizeSingleLine(s string) string {
	return strings.Join(strings.Fields(SanitizeTerminalText(s)), " ")
}

// FormatReplyNotice builds the concise wake-up notice delivered to an asking pane.
func FormatReplyNotice(item *AskItem) string {
	if item == nil || item.Answer == nil {
		return ""
	}
	by := sanitizeSingleLine(item.Answer.By)
	if by == "" {
		by = "human"
	}
	pick := sanitizeSingleLine(item.Answer.Pick)
	action := sanitizeSingleLine(item.Answer.Action)
	text := sanitizeSingleLine(item.Answer.Text)
	status := sanitizeSingleLine(item.Status)
	id := sanitizeSingleLine(item.ID)

	var parts []string
	if pick != "" && action != "" && action != pick {
		parts = append(parts, fmt.Sprintf("choice %s (%s)", pick, action))
	} else if action != "" {
		parts = append(parts, action)
	} else if pick != "" {
		parts = append(parts, "choice "+pick)
	}
	if text != "" {
		parts = append(parts, text)
	}
	if len(parts) == 0 {
		parts = append(parts, status)
	}
	return fmt.Sprintf("[inbox %s answered by %s] %s", id, by, strings.Join(parts, ": "))
}

// UnifiedDialog holds live pane permission dialog metadata surfaced alongside AskItems.
type UnifiedDialog struct {
	Target      string  `json:"target"`
	Fingerprint string  `json:"fingerprint"`
	Question    string  `json:"question"`
	Since       float64 `json:"since"`
	Notified    bool    `json:"notified,omitempty"`
	Escalated   bool    `json:"escalated,omitempty"`
}

// UnifiedInboxItem merges structured AskItems and active Registry permission dialogs into one view.
type UnifiedInboxItem struct {
	Source    string            `json:"source"` // "ask" or "dialog"
	ID        string            `json:"id"`
	Status    string            `json:"status"`
	Kind      string            `json:"kind"`
	Risk      string            `json:"risk"`
	Title     string            `json:"title"`
	Summary   string            `json:"summary,omitempty"`
	Project   string            `json:"project,omitempty"`
	Pane      string            `json:"pane,omitempty"`
	Backend   string            `json:"backend,omitempty"`
	Ref       map[string]string `json:"ref,omitempty"`
	Harness   string            `json:"harness,omitempty"`
	TaskID    string            `json:"task_id,omitempty"`
	Scope     string            `json:"scope,omitempty"`
	LeaseID   string            `json:"lease_id,omitempty"`
	BoardID   string            `json:"board_id,omitempty"`
	CreatedAt float64           `json:"created_at"`
	UpdatedAt float64           `json:"updated_at"`
	Ask       *AskItem          `json:"ask,omitempty"`
	Dialog    *UnifiedDialog    `json:"dialog,omitempty"`
}

// UnifiedInbox combines AskItems and open Registry permission dialogs sorted by urgency.
func (s *InboxStore) UnifiedInbox(reg *Registry, includeAll bool, project string) ([]UnifiedInboxItem, error) {
	asks, err := s.List(includeAll, project)
	if err != nil {
		return nil, err
	}
	var d *Data
	if reg != nil {
		d, err = reg.Read()
		if err != nil {
			return nil, err
		}
	}
	out := []UnifiedInboxItem{}
	for _, it := range asks {
		if it.Status == "pending" && d != nil && it.TaskID != "" {
			if j := d.Jobs[it.TaskID]; j != nil && (j.Closed || (j.Status != "running" && j.Status != "blocked")) {
				if updated, derr := s.Dismiss(it.ID, "task-ended"); derr == nil && updated != nil {
					it = updated
				}
				if !includeAll && it.Status != "pending" {
					continue
				}
			}
		}
		out = append(out, UnifiedInboxItem{
			Source:    "ask",
			ID:        it.ID,
			Status:    it.Status,
			Kind:      it.Kind,
			Risk:      it.Risk,
			Title:     it.Title,
			Summary:   it.Summary,
			Project:   it.Project,
			Pane:      it.Pane,
			Backend:   it.Backend,
			Ref:       copyMap(it.Ref),
			Harness:   it.Harness,
			TaskID:    it.TaskID,
			Scope:     it.Scope,
			BoardID:   it.BoardID,
			CreatedAt: it.CreatedAt,
			UpdatedAt: it.UpdatedAt,
			Ask:       it,
		})
	}
	if d != nil {
		proj := cleanProject(project)
		for _, id := range sortedLeaseIDs(d) {
			l := d.Leases[id]
			if l.State != "active" || l.Dialog == nil {
				continue
			}
			itemProj := l.Project
			if itemProj == "" {
				itemProj = l.Cwd
			}
			if proj != "" && !sameProject(itemProj, proj) {
				continue
			}
			target := l.Pane
			title := l.Label
			var scopeName string
			if l.Scope != "" {
				if sc := d.Scopes[l.Scope]; sc != nil {
					scopeName = sc.Name
					target = sc.Name
					if title == "" {
						title = "scope " + sc.Name
					}
				}
			}
			var taskID string
			if l.Job != "" {
				if j := d.Jobs[l.Job]; j != nil && !j.Closed && j.Status == "running" {
					taskID = j.ID
					target = j.ID
					if j.Title != "" {
						title = j.Title
					}
				}
			}
			if title == "" {
				title = l.Harness + " " + term.Cut(l.Pane, 8)
			}
			out = append(out, UnifiedInboxItem{
				Source:    "dialog",
				ID:        "dlg-" + l.Dialog.Fingerprint,
				Status:    "pending",
				Kind:      "dialog",
				Risk:      "high",
				Title:     title,
				Summary:   l.Dialog.Question,
				Project:   itemProj,
				Pane:      l.Pane,
				Backend:   l.Ref["backend"],
				Ref:       copyMap(l.Ref),
				Harness:   l.Harness,
				TaskID:    taskID,
				Scope:     scopeName,
				LeaseID:   l.ID,
				CreatedAt: l.Dialog.Since,
				UpdatedAt: l.Dialog.Since,
				Dialog: &UnifiedDialog{
					Target:      target,
					Fingerprint: l.Dialog.Fingerprint,
					Question:    l.Dialog.Question,
					Since:       l.Dialog.Since,
					Notified:    l.Dialog.Notified,
					Escalated:   l.Dialog.Escalated,
				},
			})
		}
	}
	sort.Slice(out, func(i, j int) bool {
		pi, pj := out[i].Status == "pending", out[j].Status == "pending"
		if pi != pj {
			return pi
		}
		di, dj := out[i].Source == "dialog", out[j].Source == "dialog"
		if di != dj && pi {
			return di
		}
		ri, rj := riskRank(out[i].Risk), riskRank(out[j].Risk)
		if ri != rj {
			return ri > rj
		}
		if out[i].CreatedAt != out[j].CreatedAt {
			return out[i].CreatedAt > out[j].CreatedAt
		}
		return out[i].ID < out[j].ID
	})
	return out, nil
}

// OpenRecordedBackend reopens a pane's backend from its recorded ID/backend name and ServerRef.
func OpenRecordedBackend(factory func(string, map[string]string) (term.Backend, error), paneID, backendName string, ref map[string]string) (term.Backend, error) {
	if factory != nil {
		return factory(paneID, ref)
	}
	name := strings.TrimSpace(backendName)
	if name == "" && ref != nil {
		name = strings.TrimSpace(ref["backend"])
	}
	if name == "" {
		if b, _, ok := strings.Cut(paneID, ":"); ok && term.IsBackend(b) {
			name = b
		} else if b, _, ok := strings.Cut(paneID, "/"); ok && term.IsBackend(b) {
			name = b
		} else if len(paneID) == 36 && strings.Count(paneID, "-") == 4 {
			name = "iterm2"
		}
	}
	if name == "" {
		return nil, term.UsageErr("cannot determine backend for pane %q", paneID)
	}
	sock := ""
	if ref != nil {
		sock = ref["socket_path"]
	}
	return term.Make(name, "", sock)
}

// ResolveDialogOperator lets a human operator answer or deny an open permission dialog from ui/serve
// by task ID, scope name, lease ID, or pane ID while keeping Ops.Answer safety checks and clearing
// the Registry dialog mark.
func ResolveDialogOperator(
	reg *Registry,
	openBackend func(pane string, ref map[string]string) (term.Backend, error),
	target string,
	opts AnswerOpts,
	clock Clock,
) (*Answered, *term.Pane, error) {
	if clock == nil {
		clock = RealClock{}
	}
	d, err := reg.Read()
	if err != nil {
		return nil, nil, err
	}
	var paneID string
	var ref map[string]string
	var leaseID string
	if j := d.Jobs[target]; j != nil {
		if l := d.Leases[j.Lease]; l != nil {
			paneID, ref, leaseID = l.Pane, l.Ref, l.ID
		}
	}
	if paneID == "" {
		if l := d.Leases[target]; l != nil {
			paneID, ref, leaseID = l.Pane, l.Ref, l.ID
		}
	}
	if paneID == "" {
		for _, sc := range d.Scopes {
			if sc.Name == target || sc.ID == target {
				if l := d.Leases[sc.Lease]; l != nil {
					paneID, ref, leaseID = l.Pane, l.Ref, l.ID
					break
				}
			}
		}
	}
	if paneID == "" {
		for _, id := range sortedLeaseIDs(d) {
			if l := d.Leases[id]; l.State == "active" && (l.Pane == target || strings.HasPrefix(l.Pane, target)) {
				paneID, ref, leaseID = l.Pane, l.Ref, l.ID
				break
			}
		}
	}
	if paneID == "" {
		paneID = target
	}
	b, err := openBackend(paneID, ref)
	if err != nil {
		return nil, nil, err
	}
	panes, err := b.ListPanes()
	if err != nil {
		return nil, nil, err
	}
	p, err := term.Resolve(panes, paneID)
	if err != nil {
		return nil, nil, err
	}
	ops := NewOps(b, nil, clock, reg.Root)
	ops.From = "operator"
	at := clock.Now()
	res, err := ops.Answer(p, opts)
	if res != nil {
		_ = reg.Update(func(data *Data) error {
			now := clock.Now()
			var cl *Lease
			if leaseID != "" {
				cl = data.Leases[leaseID]
			}
			if cl == nil {
				cl = activeLeaseForPane(data, p.ID, b.ServerRef())
			}
			if cl != nil {
				if cl.Dialog != nil && cl.Dialog.Fingerprint == res.Dialog.Fingerprint {
					cl.Dialog = nil
				}
				cl.AnsweredAt = now
			}
			return nil
		})
	} else if hasCode(err, term.CodeDialog) {
		liveDlg, rerr := ops.ReadDialog(p)
		_ = reg.Update(func(data *Data) error {
			now := clock.Now()
			var cl *Lease
			if leaseID != "" {
				cl = data.Leases[leaseID]
			}
			if cl == nil {
				cl = activeLeaseForPane(data, p.ID, b.ServerRef())
			}
			if cl == nil || cl.State != "active" || cl.Dialog == nil || at < cl.AnsweredAt {
				return nil
			}
			if opts.Expect != "" && cl.Dialog.Fingerprint != opts.Expect {
				return nil
			}
			if rerr == nil && liveDlg != nil {
				if cl.Dialog.Fingerprint != liveDlg.Fingerprint {
					cl.Dialog = &DialogMark{Fingerprint: liveDlg.Fingerprint, Question: liveDlg.Question, Since: now}
				}
			} else if rerr == nil && liveDlg == nil {
				cl.Dialog = nil
			}
			return nil
		})
	}
	return res, p, err
}

// PurgeResolved counts (and deletes when dryRun is false) answered or dismissed inbox asks
// whose latest timestamp (UpdatedAt, else CreatedAt) is strictly positive and <= cutoff.
func (s *InboxStore) PurgeResolved(cutoff float64, dryRun bool) (int, error) {
	if cutoff <= 0 {
		return 0, nil
	}
	count := 0
	scan := func(d *InboxData, mutate bool) {
		if d == nil {
			return
		}
		for id, it := range d.Items {
			if it == nil || (it.Status != "answered" && it.Status != "dismissed") {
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
	err := s.Update(func(d *InboxData, _ float64) error {
		scan(d, true)
		return nil
	})
	return count, err
}
