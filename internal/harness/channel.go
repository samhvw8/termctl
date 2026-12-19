package harness

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/samhvw8/termctl/internal/term"
)

const (
	channelsVersion       = 1
	defaultMaxOutAttempts = 8
	seenEventTTL          = 24 * 3600.0
	sentOutboxRetainTTL   = 7 * 24 * 3600.0
)

// ChannelThread binds a routable "chan:<id>" identifier to an external chat/thread and target pane or scope.
type ChannelThread struct {
	ID             string            `json:"id"`
	Adapter        string            `json:"adapter"`
	ExternalChat   string            `json:"external_chat"`
	ExternalThread string            `json:"external_thread,omitempty"`
	SenderID       string            `json:"sender_id,omitempty"`
	SenderName     string            `json:"sender_name,omitempty"`
	TargetScope    string            `json:"target_scope,omitempty"`
	TargetPane     string            `json:"target_pane,omitempty"`
	TargetBackend  string            `json:"target_backend,omitempty"`
	TargetRef      map[string]string `json:"target_ref,omitempty"`
	LastEventID    string            `json:"last_event_id,omitempty"`
	Meta           map[string]string `json:"meta,omitempty"`
	CreatedAt      float64           `json:"created_at"`
	UpdatedAt      float64           `json:"updated_at"`
	Unknown        Unknown           `json:"-"`
}

// ChannelRoute defines allowlist access control and routing from an adapter/chat to a supervisor scope or pane.
type ChannelRoute struct {
	Adapter      string   `json:"adapter"`
	ExternalChat string   `json:"external_chat,omitempty"` // empty matches any chat on this adapter
	TargetScope  string   `json:"target_scope,omitempty"`
	TargetPane   string   `json:"target_pane,omitempty"`
	AllowedUsers []string `json:"allowed_users,omitempty"`
	AllowedChats []string `json:"allowed_chats,omitempty"`
	AllowAll     bool     `json:"allow_all,omitempty"`
	Unknown      Unknown  `json:"-"`
}

// OutboxItem represents one queued outbound reply targeting an external platform thread.
type OutboxItem struct {
	ID             string            `json:"id"`
	ChanID         string            `json:"chan_id"`
	Adapter        string            `json:"adapter"`
	ExternalChat   string            `json:"external_chat"`
	ExternalThread string            `json:"external_thread,omitempty"`
	Text           string            `json:"text"`
	File           string            `json:"file,omitempty"`
	From           string            `json:"from,omitempty"`
	Key            string            `json:"key,omitempty"`
	ReplyTo        string            `json:"reply_to,omitempty"`
	Meta           map[string]string `json:"meta,omitempty"`
	Status         string            `json:"status"` // pending, sent, dead
	Attempts       int               `json:"attempts"`
	MaxAttempts    int               `json:"max_attempts"`
	NextAt         float64           `json:"next_at"`
	ClaimedAt      float64           `json:"claimed_at,omitempty"`
	LeaseUntil     float64           `json:"lease_until,omitempty"`
	ClaimPid       int               `json:"claim_pid,omitempty"`
	ClaimSeq       uint64            `json:"claim_seq,omitempty"`
	LastError      string            `json:"last_error,omitempty"`
	CreatedAt      float64           `json:"created_at"`
	UpdatedAt      float64           `json:"updated_at"`
	Unknown        Unknown           `json:"-"`
}

// ChannelsData is the persisted JSON structure in <state>/channels.json.
type ChannelsData struct {
	Version       int                       `json:"version"`
	DefaultTarget string                    `json:"default_target,omitempty"`
	Threads       map[string]*ChannelThread `json:"threads"`
	Routes        []ChannelRoute            `json:"routes,omitempty"`
	Outbox        []*OutboxItem             `json:"outbox,omitempty"`
	SeenEvents    map[string]float64        `json:"seen_events,omitempty"`
	Unknown       Unknown                   `json:"-"`
}

func (x *ChannelsData) UnmarshalJSON(b []byte) (err error) {
	type plain ChannelsData
	x.Unknown, err = decodeKeeping(b, (*plain)(x))
	return err
}

func (x ChannelsData) MarshalJSON() ([]byte, error) {
	type plain ChannelsData
	return encodeKeeping(plain(x), x.Unknown)
}

func (x *ChannelThread) UnmarshalJSON(b []byte) (err error) {
	type plain ChannelThread
	x.Unknown, err = decodeKeeping(b, (*plain)(x))
	return err
}

func (x ChannelThread) MarshalJSON() ([]byte, error) {
	type plain ChannelThread
	return encodeKeeping(plain(x), x.Unknown)
}

func (x *ChannelRoute) UnmarshalJSON(b []byte) (err error) {
	type plain ChannelRoute
	x.Unknown, err = decodeKeeping(b, (*plain)(x))
	return err
}

func (x ChannelRoute) MarshalJSON() ([]byte, error) {
	type plain ChannelRoute
	return encodeKeeping(plain(x), x.Unknown)
}

func (x *OutboxItem) UnmarshalJSON(b []byte) (err error) {
	type plain OutboxItem
	x.Unknown, err = decodeKeeping(b, (*plain)(x))
	return err
}

func (x OutboxItem) MarshalJSON() ([]byte, error) {
	type plain OutboxItem
	return encodeKeeping(plain(x), x.Unknown)
}

// ChannelStore manages atomic, flock-guarded reads and writes to <root>/channels.json.
type ChannelStore struct {
	Root    string
	Path    string
	Clock   Clock
	Journal *Journal
}

// NewChannelStore creates a ChannelStore under root (DefaultRoot when empty).
func NewChannelStore(root string, clock Clock) *ChannelStore {
	if root == "" {
		root = DefaultRoot()
	}
	if clock == nil {
		clock = RealClock{}
	}
	return &ChannelStore{
		Root:    root,
		Path:    filepath.Join(root, "channels.json"),
		Clock:   clock,
		Journal: &Journal{Root: root, Clock: clock},
	}
}

func emptyChannelsData() *ChannelsData {
	return &ChannelsData{
		Version:    channelsVersion,
		Threads:    map[string]*ChannelThread{},
		SeenEvents: map[string]float64{},
	}
}

func (s *ChannelStore) now() float64 {
	if s.Clock == nil {
		return RealClock{}.Now()
	}
	return s.Clock.Now()
}

func (s *ChannelStore) decode(raw []byte, readErr error) (*ChannelsData, error) {
	if errors.Is(readErr, os.ErrNotExist) {
		return emptyChannelsData(), nil
	}
	if readErr != nil {
		return nil, term.BackendErr("channel store: %v", readErr)
	}
	d := emptyChannelsData()
	if err := json.Unmarshal(raw, d); err != nil {
		return nil, term.BackendErr("channel store is corrupt: %s: %v", s.Path, err)
	}
	if d.Version == 0 {
		d.Version = channelsVersion
	}
	if d.Threads == nil {
		d.Threads = map[string]*ChannelThread{}
	}
	if d.SeenEvents == nil {
		d.SeenEvents = map[string]float64{}
	}
	for id, th := range d.Threads {
		if th == nil {
			return nil, term.BackendErr("channel store is corrupt: %s: thread %s is null", s.Path, id)
		}
	}
	for i, it := range d.Outbox {
		if it == nil {
			return nil, term.BackendErr("channel store is corrupt: %s: outbox[%d] is null", s.Path, i)
		}
	}
	return d, nil
}

// Read returns a snapshot of channels.json.
func (s *ChannelStore) Read() (*ChannelsData, error) {
	raw, err := os.ReadFile(s.Path)
	return s.decode(raw, err)
}

// Update locks channels.json, runs fn, prunes stale dedup/sent entries, and writes back atomically.
func (s *ChannelStore) Update(fn func(*ChannelsData, float64) error) error {
	return withFlock(s.Root, "channels.lock", "channel store", func() error {
		raw, readErr := os.ReadFile(s.Path)
		d, err := s.decode(raw, readErr)
		if err != nil {
			return err
		}
		now := s.now()
		pruneChannels(d, now)
		if err := fn(d, now); err != nil {
			return err
		}
		return atomicWriteJSON(s.Root, s.Path, ".channels-", "channel store", d)
	})
}

func pruneChannels(d *ChannelsData, now float64) {
	for k, ts := range d.SeenEvents {
		if now-ts > seenEventTTL {
			delete(d.SeenEvents, k)
		}
	}
	if len(d.Outbox) > 0 {
		kept := d.Outbox[:0]
		for _, it := range d.Outbox {
			if it.Status == "sent" && now-it.UpdatedAt > sentOutboxRetainTTL {
				continue
			}
			kept = append(kept, it)
		}
		d.Outbox = kept
	}
}

func shortAdapterSlug(adapter string) string {
	low := strings.ToLower(strings.TrimSpace(adapter))
	switch low {
	case "telegram":
		return "tg"
	case "msteams", "ms-teams":
		return "teams"
	case "slack":
		return "slack"
	case "lark", "feishu":
		return "lark"
	}
	var b strings.Builder
	for _, r := range low {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' {
			b.WriteRune(r)
			if b.Len() >= 10 {
				break
			}
		}
	}
	if b.Len() == 0 {
		return "ch"
	}
	return b.String()
}

// ChannelIDFor deterministically computes the chan:<adapter>-<6hex> address for a platform thread.
func ChannelIDFor(adapter, externalChat, externalThread string) string {
	sum := sha256.Sum256([]byte(adapter + "\x00" + externalChat + "\x00" + externalThread))
	return "chan:" + shortAdapterSlug(adapter) + "-" + hex.EncodeToString(sum[:3])
}

// SanitizeChannelBody preserves newlines while stripping ANSI/OSC escape sequences and dangerous control bytes.
func SanitizeChannelBody(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	lines := strings.Split(s, "\n")
	for i, ln := range lines {
		lines[i] = strings.TrimRight(SanitizeTerminalText(ln), " ")
	}
	return strings.TrimSpace(strings.Join(lines, "\n"))
}

// InboundEvent describes one normalized incoming message from a chat plugin or webhook adapter.
type InboundEvent struct {
	Adapter        string            `json:"adapter"`
	ExternalChat   string            `json:"channel"`
	ExternalThread string            `json:"thread,omitempty"`
	SenderID       string            `json:"user_id,omitempty"`
	SenderName     string            `json:"user_name,omitempty"`
	Text           string            `json:"text"`
	EventID        string            `json:"event_id,omitempty"`
	Meta           map[string]string `json:"meta,omitempty"`
	TargetScope    string            `json:"target_scope,omitempty"`
	TargetPane     string            `json:"target_pane,omitempty"`
	Policy         *ChannelRoute     `json:"-"` // fallback route policy supplied by config when no stored route matches
}

// OutboundOpts describes a queued outbound reply to a chan:<id> thread.
type OutboundOpts struct {
	ChanID  string
	Text    string
	From    string
	Key     string
	ReplyTo string
	Again   bool
}

// SetDefaultTarget configures the default supervisor scope or pane used for unmatched routes.
func (s *ChannelStore) SetDefaultTarget(target string) error {
	target = strings.TrimSpace(target)
	return s.Update(func(d *ChannelsData, _ float64) error {
		d.DefaultTarget = target
		return nil
	})
}

// SetRoute inserts or replaces a route for (route.Adapter, route.ExternalChat).
func (s *ChannelStore) SetRoute(route ChannelRoute) error {
	route.Adapter = strings.TrimSpace(route.Adapter)
	route.ExternalChat = strings.TrimSpace(route.ExternalChat)
	if route.Adapter == "" {
		return term.UsageErr("channel route requires --adapter")
	}
	return s.Update(func(d *ChannelsData, _ float64) error {
		for i, cur := range d.Routes {
			if cur.Adapter == route.Adapter && cur.ExternalChat == route.ExternalChat {
				d.Routes[i] = route
				return nil
			}
		}
		d.Routes = append(d.Routes, route)
		return nil
	})
}

// SyncRoutes merges declarative config routes and default target without clobbering manual thread bindings.
func (s *ChannelStore) SyncRoutes(defaultTarget string, routes []ChannelRoute) error {
	return s.Update(func(d *ChannelsData, _ float64) error {
		if d.DefaultTarget == "" && strings.TrimSpace(defaultTarget) != "" {
			d.DefaultTarget = strings.TrimSpace(defaultTarget)
		}
		for _, r := range routes {
			r.Adapter = strings.TrimSpace(r.Adapter)
			r.ExternalChat = strings.TrimSpace(r.ExternalChat)
			if r.Adapter == "" {
				continue
			}
			replaced := false
			for i, cur := range d.Routes {
				if cur.Adapter == r.Adapter && cur.ExternalChat == r.ExternalChat {
					d.Routes[i] = r
					replaced = true
					break
				}
			}
			if !replaced {
				d.Routes = append(d.Routes, r)
			}
		}
		return nil
	})
}

// BindThread rebinds an existing chan:<id> thread to a target scope or pane.
func (s *ChannelStore) BindThread(chanID, targetScope, targetPane string) (*ChannelThread, error) {
	if strings.TrimSpace(targetScope) == "" && strings.TrimSpace(targetPane) == "" {
		return nil, term.UsageErr("channel bind requires --scope or --pane")
	}
	var out *ChannelThread
	err := s.Update(func(d *ChannelsData, now float64) error {
		th := d.Threads[chanID]
		if th == nil {
			return term.TargetErr("channel %s not found", chanID)
		}
		th.TargetScope = strings.TrimSpace(targetScope)
		th.TargetPane = strings.TrimSpace(targetPane)
		th.UpdatedAt = now
		cp := *th
		out = &cp
		return nil
	})
	return out, err
}

func matchStoredRoute(routes []ChannelRoute, adapter, chat string) (ChannelRoute, bool) {
	for _, r := range routes {
		if r.Adapter == adapter && r.ExternalChat != "" && r.ExternalChat == chat {
			return r, true
		}
	}
	for _, r := range routes {
		if r.Adapter == adapter && r.ExternalChat == "" {
			return r, true
		}
	}
	return ChannelRoute{}, false
}

func stringSliceHas(items []string, want string) bool {
	if want == "" {
		return false
	}
	for _, it := range items {
		if it == want {
			return true
		}
	}
	return false
}

func routePermits(r ChannelRoute, senderID, chatID string) bool {
	if r.AllowAll {
		return true
	}
	if stringSliceHas(r.AllowedUsers, senderID) {
		return true
	}
	if len(r.AllowedUsers) == 0 && stringSliceHas(r.AllowedChats, chatID) {
		return true
	}
	return false
}

// ReceiveInbound validates allowlist, deduplicates event_id, upserts the ChannelThread, and returns
// the formatted message text plus deduplicated flag.
func (s *ChannelStore) ReceiveInbound(in InboundEvent) (*ChannelThread, string, bool, error) {
	adapter := sanitizeSingleLine(in.Adapter)
	chat := strings.TrimSpace(in.ExternalChat)
	threadExt := strings.TrimSpace(in.ExternalThread)
	senderID := strings.TrimSpace(in.SenderID)
	senderName := sanitizeSingleLine(in.SenderName)
	body := SanitizeChannelBody(in.Text)
	if adapter == "" || chat == "" {
		return nil, "", false, term.UsageErr("inbound event requires adapter and channel")
	}
	if body == "" {
		return nil, "", false, term.UsageErr("inbound event text is empty")
	}

	var outThread *ChannelThread
	var dedup bool
	err := s.Update(func(d *ChannelsData, now float64) error {
		route, hasRoute := matchStoredRoute(d.Routes, adapter, chat)
		if !hasRoute && in.Policy != nil {
			route = *in.Policy
			hasRoute = true
		}
		if !hasRoute || !routePermits(route, senderID, chat) {
			return term.Errf(term.CodeGuard, "channel inbound refused: adapter=%s chat=%s user=%s is not allowlisted", adapter, chat, senderID)
		}
		if in.EventID != "" {
			evKey := adapter + ":" + in.EventID
			if _, seen := d.SeenEvents[evKey]; seen {
				dedup = true
				id := ChannelIDFor(adapter, chat, threadExt)
				if th := d.Threads[id]; th != nil {
					cp := *th
					outThread = &cp
				}
				return nil
			}
			d.SeenEvents[evKey] = now
		}

		id := ChannelIDFor(adapter, chat, threadExt)
		th := d.Threads[id]
		if th == nil {
			th = &ChannelThread{
				ID:             id,
				Adapter:        adapter,
				ExternalChat:   chat,
				ExternalThread: threadExt,
				CreatedAt:      now,
			}
			d.Threads[id] = th
		}
		if senderID != "" {
			th.SenderID = senderID
		}
		if senderName != "" {
			th.SenderName = senderName
		}
		if in.EventID != "" {
			th.LastEventID = in.EventID
		}
		if len(in.Meta) > 0 {
			if th.Meta == nil {
				th.Meta = map[string]string{}
			}
			for k, v := range in.Meta {
				th.Meta[k] = v
			}
		}
		if th.TargetScope == "" && th.TargetPane == "" {
			switch {
			case strings.TrimSpace(in.TargetScope) != "" || strings.TrimSpace(in.TargetPane) != "":
				th.TargetScope = strings.TrimSpace(in.TargetScope)
				th.TargetPane = strings.TrimSpace(in.TargetPane)
			case route.TargetScope != "" || route.TargetPane != "":
				th.TargetScope = route.TargetScope
				th.TargetPane = route.TargetPane
			case d.DefaultTarget != "":
				if strings.HasPrefix(d.DefaultTarget, "%") || strings.Contains(d.DefaultTarget, ":") {
					th.TargetPane = d.DefaultTarget
				} else {
					th.TargetScope = d.DefaultTarget
				}
			}
		}
		th.UpdatedAt = now
		cp := *th
		cp.Meta = copyMap(th.Meta)
		cp.TargetRef = copyMap(th.TargetRef)
		outThread = &cp
		return nil
	})
	if err != nil {
		if errors.Is(err, errGuardCheck(err)) {
			s.Journal.Record(Entry{
				Event: "channel.denied",
				From:  senderID,
				To:    adapter + ":" + chat,
				Text:  err.Error(),
			})
		}
		return nil, "", false, err
	}
	if dedup {
		return outThread, "", true, nil
	}

	who := senderName
	if who == "" {
		who = sanitizeSingleLine(senderID)
	}
	if who == "" {
		who = "user"
	}
	header := fmt.Sprintf("[%s:%s %s]", adapter, sanitizeSingleLine(chat), who)
	formatted := header + " " + body
	s.Journal.Record(Entry{
		Event: "channel.inbound",
		From:  outThread.ID,
		To:    outThread.TargetScope,
		Text:  formatted,
	})
	return outThread, formatted, false, nil
}

func errGuardCheck(err error) error {
	var te *term.Error
	if errors.As(err, &te) && te.Code == term.CodeGuard {
		return err
	}
	return nil
}

func (s *ChannelStore) writeOutboxBlob(id, body string) (string, error) {
	dir := filepath.Join(s.Root, "channels-blobs")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", term.BackendErr("channel blob dir: %v", err)
	}
	p := filepath.Join(dir, id+".txt")
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		return "", term.BackendErr("channel blob write: %v", err)
	}
	return p, nil
}

// EnqueueOutbound appends a durable reply targeting an existing chan:<id> thread.
func (s *ChannelStore) EnqueueOutbound(opts OutboundOpts) (*OutboxItem, error) {
	text := strings.TrimSpace(opts.Text)
	if text == "" {
		return nil, term.UsageErr("empty message")
	}
	chanID := strings.TrimSpace(opts.ChanID)
	if !strings.HasPrefix(chanID, "chan:") {
		return nil, term.UsageErr("expected chan:<id>, got %q", chanID)
	}
	var out *OutboxItem
	err := s.Update(func(d *ChannelsData, now float64) error {
		if opts.Key != "" && !opts.Again {
			for _, prev := range d.Outbox {
				if prev.Key == opts.Key && now-prev.CreatedAt <= keyWindow {
					return term.Errf(term.CodeGuard, "the same message went to %s at %s (%ds ago); not sent again. Pass --again to send it anyway",
						chanID, time.Unix(int64(prev.CreatedAt), 0).Format("15:04:05"), int64(now-prev.CreatedAt))
				}
			}
		}
		th := d.Threads[chanID]
		if th == nil {
			return term.TargetErr("channel %s not found", chanID)
		}
		taken := func(id string) bool {
			for _, cur := range d.Outbox {
				if cur.ID == id {
					return true
				}
			}
			return false
		}
		id := newID("o", taken)
		inline, filePath := text, ""
		if strings.Contains(text, "\n") || len([]rune(text)) > MaxInline {
			var berr error
			filePath, berr = s.writeOutboxBlob(id, text)
			if berr != nil {
				return berr
			}
			r := []rune(strings.ReplaceAll(text, "\n", " "))
			if len(r) > 120 {
				r = r[:120]
			}
			inline = string(r)
		}
		replyTo := opts.ReplyTo
		if replyTo == "" {
			replyTo = th.LastEventID
		}
		it := &OutboxItem{
			ID:             id,
			ChanID:         chanID,
			Adapter:        th.Adapter,
			ExternalChat:   th.ExternalChat,
			ExternalThread: th.ExternalThread,
			Text:           inline,
			File:           filePath,
			From:           opts.From,
			Key:            opts.Key,
			ReplyTo:        replyTo,
			Meta:           copyMap(th.Meta),
			Status:         "pending",
			MaxAttempts:    defaultMaxOutAttempts,
			NextAt:         now,
			CreatedAt:      now,
			UpdatedAt:      now,
		}
		d.Outbox = append(d.Outbox, it)
		cp := *it
		cp.Text = text
		cp.Meta = copyMap(it.Meta)
		out = &cp
		return nil
	})
	if err != nil {
		return nil, err
	}
	s.Journal.Record(Entry{
		Event: "channel.outbound",
		ID:    out.ID,
		From:  opts.From,
		To:    chanID,
		Key:   opts.Key,
		Text:  text,
	})
	return out, nil
}

// ClaimNextOutbound atomically claims the oldest ready pending outbox item for adapter (or any if "").
func (s *ChannelStore) ClaimNextOutbound(adapter string, pid int, leaseSec float64) (*OutboxItem, error) {
	return s.ClaimNextOutboundExcluding(adapter, pid, leaseSec, nil)
}

// ClaimNextOutboundExcluding behaves like ClaimNextOutbound while skipping any outbox ID present in exclude.
// It persists LeaseUntil at claim time so a later poller with a shorter leaseSec cannot steal a live claim early.
func (s *ChannelStore) ClaimNextOutboundExcluding(adapter string, pid int, leaseSec float64, exclude map[string]bool) (*OutboxItem, error) {
	if pid <= 0 {
		pid = os.Getpid()
	}
	if leaseSec <= 0 || math.IsNaN(leaseSec) || math.IsInf(leaseSec, 0) {
		leaseSec = 120
	}
	var claimed *OutboxItem
	err := s.Update(func(d *ChannelsData, now float64) error {
		for _, it := range d.Outbox {
			if it.Status != "pending" {
				continue
			}
			if exclude[it.ID] {
				continue
			}
			if adapter != "" && it.Adapter != adapter {
				continue
			}
			if it.NextAt > now {
				continue
			}
			leaseUntil := it.LeaseUntil
			if leaseUntil == 0 && it.ClaimedAt != 0 {
				// Legacy record written before LeaseUntil existed: fall back to caller leaseSec.
				leaseUntil = it.ClaimedAt + leaseSec
			}
			liveClaim := it.ClaimedAt != 0 && now <= leaseUntil && !claimerDead(it.ClaimPid)
			if liveClaim {
				continue
			}
			it.ClaimedAt = now
			it.LeaseUntil = now + leaseSec
			it.ClaimPid = pid
			it.ClaimSeq++
			it.UpdatedAt = now
			cp := *it
			cp.Meta = copyMap(it.Meta)
			claimed = &cp
			return nil
		}
		return nil
	})
	if err != nil || claimed == nil {
		return nil, err
	}
	if claimed.File != "" {
		raw, rerr := os.ReadFile(claimed.File)
		if rerr != nil {
			return nil, term.BackendErr("channel blob read %s: %v", claimed.File, rerr)
		}
		claimed.Text = string(raw)
	}
	return claimed, nil
}

// AckOutbound marks a pending outbox item delivered.
// It is idempotent if already "sent" and refuses "dead" items with CodeGuard.
func (s *ChannelStore) AckOutbound(id string) (*OutboxItem, error) {
	return s.ackOutbound(id, 0, false)
}

// AckOutboundFenced marks a pending outbox item delivered only when claimSeq matches the active claim.
// A retry of the winning claimSeq on an already-"sent" item is an idempotent no-op;
// any stale claimSeq or "dead" status returns CodeGuard without mutating durable state.
func (s *ChannelStore) AckOutboundFenced(id string, claimSeq uint64) (*OutboxItem, error) {
	return s.ackOutbound(id, claimSeq, true)
}

func (s *ChannelStore) ackOutbound(id string, claimSeq uint64, fenced bool) (*OutboxItem, error) {
	var out *OutboxItem
	var changed bool
	err := s.Update(func(d *ChannelsData, now float64) error {
		for _, it := range d.Outbox {
			if it.ID != id {
				continue
			}
			switch it.Status {
			case "sent":
				if fenced && (claimSeq == 0 || it.ClaimSeq != claimSeq) {
					return term.Errf(term.CodeGuard, "stale claim_seq %d for outbox item %s (current %d, status sent)", claimSeq, id, it.ClaimSeq)
				}
				cp := *it
				cp.Meta = copyMap(it.Meta)
				out = &cp
				return nil
			case "dead":
				return term.Errf(term.CodeGuard, "outbox item %s is dead; replay it before acking", id)
			case "pending":
				if fenced && (claimSeq == 0 || it.ClaimSeq != claimSeq || it.ClaimedAt == 0) {
					return term.Errf(term.CodeGuard, "stale or missing claim_seq %d for outbox item %s (current %d)", claimSeq, id, it.ClaimSeq)
				}
			default:
				return term.Errf(term.CodeGuard, "outbox item %s has unexpected status %q; cannot ack", id, it.Status)
			}
			it.Status = "sent"
			it.ClaimedAt = 0
			it.LeaseUntil = 0
			it.ClaimPid = 0
			it.LastError = ""
			it.UpdatedAt = now
			changed = true
			cp := *it
			cp.Meta = copyMap(it.Meta)
			out = &cp
			return nil
		}
		return term.TargetErr("outbox item %s not found", id)
	})
	if err != nil {
		return nil, err
	}
	if changed {
		s.Journal.Record(Entry{
			Event: "channel.sent",
			ID:    out.ID,
			To:    out.ChanID,
		})
	}
	return out, nil
}

// NackOutbound records a failed delivery on a pending item and schedules exponential backoff,
// dead-lettering at MaxAttempts. Terminal items ("sent", "dead") are refused with CodeGuard.
func (s *ChannelStore) NackOutbound(id, errMsg string, retryAfterSec float64) (*OutboxItem, error) {
	return s.nackOutbound(id, 0, false, errMsg, retryAfterSec)
}

// NackOutboundFenced records a failed delivery only when the item is "pending" and claimSeq matches
// the active claim. Stale claimSeq values and terminal states return CodeGuard without mutating state.
func (s *ChannelStore) NackOutboundFenced(id string, claimSeq uint64, errMsg string, retryAfterSec float64) (*OutboxItem, error) {
	return s.nackOutbound(id, claimSeq, true, errMsg, retryAfterSec)
}

func (s *ChannelStore) nackOutbound(id string, claimSeq uint64, fenced bool, errMsg string, retryAfterSec float64) (*OutboxItem, error) {
	var out *OutboxItem
	err := s.Update(func(d *ChannelsData, now float64) error {
		for _, it := range d.Outbox {
			if it.ID != id {
				continue
			}
			if it.Status != "pending" {
				return term.Errf(term.CodeGuard, "outbox item %s is %s; cannot nack", id, it.Status)
			}
			if fenced && (claimSeq == 0 || it.ClaimSeq != claimSeq || it.ClaimedAt == 0) {
				return term.Errf(term.CodeGuard, "stale or missing claim_seq %d for outbox item %s (current %d)", claimSeq, id, it.ClaimSeq)
			}
			it.Attempts++
			it.ClaimedAt = 0
			it.LeaseUntil = 0
			it.ClaimPid = 0
			it.LastError = sanitizeSingleLine(errMsg)
			it.UpdatedAt = now
			maxAtt := it.MaxAttempts
			if maxAtt <= 0 {
				maxAtt = defaultMaxOutAttempts
			}
			if it.Attempts >= maxAtt {
				it.Status = "dead"
			} else {
				delay := retryAfterSec
				exp := float64(int(1) << min(it.Attempts, 8))
				if exp > 300 {
					exp = 300
				}
				if math.IsNaN(delay) || delay < exp {
					delay = exp
				} else if math.IsInf(delay, 1) {
					delay = 300
				}
				it.NextAt = now + delay
			}
			cp := *it
			cp.Meta = copyMap(it.Meta)
			out = &cp
			return nil
		}
		return term.TargetErr("outbox item %s not found", id)
	})
	return out, err
}

// ReplayOutbound resets a dead or failed outbox item to pending immediately.
func (s *ChannelStore) ReplayOutbound(id string) (*OutboxItem, error) {
	var out *OutboxItem
	err := s.Update(func(d *ChannelsData, now float64) error {
		for _, it := range d.Outbox {
			if it.ID != id {
				continue
			}
			it.Status = "pending"
			it.Attempts = 0
			it.ClaimedAt = 0
			it.LeaseUntil = 0
			it.ClaimPid = 0
			it.LastError = ""
			it.NextAt = now
			it.UpdatedAt = now
			cp := *it
			out = &cp
			return nil
		}
		return term.TargetErr("outbox item %s not found", id)
	})
	return out, err
}

// DropOutbound removes an outbox item permanently.
func (s *ChannelStore) DropOutbound(id string) error {
	return s.Update(func(d *ChannelsData, _ float64) error {
		for i, it := range d.Outbox {
			if it.ID != id {
				continue
			}
			d.Outbox = append(d.Outbox[:i], d.Outbox[i+1:]...)
			return nil
		}
		return term.TargetErr("outbox item %s not found", id)
	})
}

// ListThreads returns all recorded ChannelThreads optionally filtered by adapter.
func (s *ChannelStore) ListThreads(adapter string) ([]*ChannelThread, error) {
	d, err := s.Read()
	if err != nil {
		return nil, err
	}
	var out []*ChannelThread
	for _, th := range d.Threads {
		if adapter != "" && th.Adapter != adapter {
			continue
		}
		cp := *th
		out = append(out, &cp)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].UpdatedAt != out[j].UpdatedAt {
			return out[i].UpdatedAt > out[j].UpdatedAt
		}
		return out[i].ID < out[j].ID
	})
	return out, nil
}

// ListOutbox returns outbox items optionally filtered by adapter and status.
func (s *ChannelStore) ListOutbox(adapter, status string) ([]*OutboxItem, error) {
	d, err := s.Read()
	if err != nil {
		return nil, err
	}
	var out []*OutboxItem
	for _, it := range d.Outbox {
		if adapter != "" && it.Adapter != adapter {
			continue
		}
		if status != "" && it.Status != status {
			continue
		}
		cp := *it
		out = append(out, &cp)
	}
	return out, nil
}
