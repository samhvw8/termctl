package tui

import (
	"fmt"
	"strings"
	"time"

	"github.com/samhvw8/termctl/internal/harness"
	"github.com/samhvw8/termctl/internal/term"
)

// Tab selects the active dashboard view.
type Tab int

const (
	TabInbox Tab = iota
	TabBoard
	TabFleet
)

// String returns the human label of a tab.
func (t Tab) String() string {
	switch t {
	case TabInbox:
		return "inbox"
	case TabBoard:
		return "board"
	case TabFleet:
		return "fleet"
	default:
		return "inbox"
	}
}

// ParseTab parses a tab name ("inbox", "board", "fleet").
func ParseTab(raw string) (Tab, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "inbox":
		return TabInbox, nil
	case "board", "factory":
		return TabBoard, nil
	case "fleet", "panes":
		return TabFleet, nil
	default:
		return TabInbox, term.UsageErr("unknown --tab %q (want inbox, board, or fleet)", raw)
	}
}

// FleetPane is one terminal pane rendered in the Fleet tab.
type FleetPane struct {
	Address string
	ID      string
	Backend string
	Harness string
	Title   string
	Label   string
	Folder  string
	Status  string
	Self    bool
	Ref     map[string]string
}

// Snapshot holds one complete state refresh across Inbox, Board, and Fleet.
type Snapshot struct {
	Inbox     []harness.UnifiedInboxItem
	Board     []*harness.BoardItem
	Fleet     []FleetPane
	UpdatedAt time.Time
	Warnings  []string
}

// Provider supplies state snapshots and executes operator actions.
type Provider interface {
	Snapshot(project string) (Snapshot, error)
	ReplyAsk(id string, opts harness.ReplyOpts) error
	DismissAsk(id string) error
	AnswerDialog(target, expectFP string, choice int, persist bool) error
	DenyDialog(target, expectFP string) error
	ReleaseBoard(id, status string) error
	ReadPane(paneID, backend string, ref map[string]string, lines int) ([]string, error)
	SendPane(paneID, backend string, ref map[string]string, text string) error
	InterruptPane(paneID, backend string, ref map[string]string) error
}

type promptKind int

const (
	promptNone promptKind = iota
	promptReply
	promptSendPane
)

// Model holds the interactive TUI state and handles key events purely.
type Model struct {
	Provider Provider
	Project  string
	Tab      Tab
	Snap     Snapshot

	Sel [3]int

	ShowPreview bool
	PreviewHead string
	PreviewText []string

	PromptKind   promptKind
	PromptTarget string
	PromptBuf    string

	Status string
	IsErr  bool
	Quit   bool
}

// NewModel constructs a Model and loads its initial snapshot if Provider is non-nil.
func NewModel(p Provider, tab Tab, project string) *Model {
	m := &Model{Provider: p, Tab: tab, Project: project}
	m.Refresh()
	return m
}

// Refresh fetches the latest Snapshot and clamps selection indices.
func (m *Model) Refresh() {
	if m.Provider == nil {
		return
	}
	snap, err := m.Provider.Snapshot(m.Project)
	if err != nil {
		m.setErr(err.Error())
		return
	}
	m.Snap = snap
	m.clampSelections()
}

func (m *Model) setStatus(msg string) {
	m.Status = msg
	m.IsErr = false
}

func (m *Model) setErr(msg string) {
	m.Status = msg
	m.IsErr = true
}

func (m *Model) countFor(tab Tab) int {
	switch tab {
	case TabInbox:
		return len(m.Snap.Inbox)
	case TabBoard:
		return len(m.Snap.Board)
	case TabFleet:
		return len(m.Snap.Fleet)
	default:
		return 0
	}
}

func (m *Model) clampSelections() {
	for t := TabInbox; t <= TabFleet; t++ {
		n := m.countFor(t)
		if n == 0 {
			m.Sel[t] = 0
		} else if m.Sel[t] >= n {
			m.Sel[t] = n - 1
		} else if m.Sel[t] < 0 {
			m.Sel[t] = 0
		}
	}
}

func (m *Model) move(delta int) {
	n := m.countFor(m.Tab)
	if n == 0 {
		m.Sel[m.Tab] = 0
		return
	}
	idx := m.Sel[m.Tab] + delta
	if idx < 0 {
		idx = 0
	}
	if idx >= n {
		idx = n - 1
	}
	if idx != m.Sel[m.Tab] {
		m.Sel[m.Tab] = idx
		m.PreviewHead = ""
		m.PreviewText = nil
	}
}

func (m *Model) switchTab(delta int) {
	next := (int(m.Tab) + delta + 3) % 3
	m.Tab = Tab(next)
	m.PreviewHead = ""
	m.PreviewText = nil
	m.clampSelections()
}

func (m *Model) selectedInbox() *harness.UnifiedInboxItem {
	if m.Tab != TabInbox || len(m.Snap.Inbox) == 0 || m.Sel[TabInbox] >= len(m.Snap.Inbox) {
		return nil
	}
	return &m.Snap.Inbox[m.Sel[TabInbox]]
}

func (m *Model) selectedBoard() *harness.BoardItem {
	if m.Tab != TabBoard || len(m.Snap.Board) == 0 || m.Sel[TabBoard] >= len(m.Snap.Board) {
		return nil
	}
	return m.Snap.Board[m.Sel[TabBoard]]
}

func (m *Model) selectedFleet() *FleetPane {
	if m.Tab != TabFleet || len(m.Snap.Fleet) == 0 || m.Sel[TabFleet] >= len(m.Snap.Fleet) {
		return nil
	}
	return &m.Snap.Fleet[m.Sel[TabFleet]]
}

// HandleKey processes one KeyEvent and updates Model state.
func (m *Model) HandleKey(k KeyEvent) {
	if k.Kind == KeyCtrlC {
		m.Quit = true
		return
	}
	if m.PromptKind != promptNone {
		m.handlePromptKey(k)
		return
	}

	switch k.Kind {
	case KeyTab, KeyRight:
		m.switchTab(1)
		return
	case KeyLeft:
		m.switchTab(-1)
		return
	case KeyUp:
		m.move(-1)
		return
	case KeyDown:
		m.move(1)
		return
	case KeyEnter:
		if m.Tab == TabFleet {
			m.loadPanePreview()
			m.ShowPreview = true
		} else {
			m.ShowPreview = !m.ShowPreview
			if m.ShowPreview {
				m.loadInboxPanePreview()
			}
		}
		return
	}
	if k.Kind != KeyRune {
		return
	}

	switch k.Rune {
	case 'q':
		m.Quit = true
	case 'r':
		m.Refresh()
		if !m.IsErr {
			m.setStatus("refreshed")
		}
	case 'j':
		m.move(1)
	case 'k':
		m.move(-1)
	case '[':
		m.switchTab(-1)
	case ']':
		m.switchTab(1)
	case 'p':
		m.ShowPreview = !m.ShowPreview
		if m.ShowPreview {
			if m.Tab == TabFleet {
				m.loadPanePreview()
			} else if m.Tab == TabInbox {
				m.loadInboxPanePreview()
			}
		}
	default:
		switch m.Tab {
		case TabInbox:
			m.handleInboxRune(k.Rune)
		case TabBoard:
			m.handleBoardRune(k.Rune)
		case TabFleet:
			m.handleFleetRune(k.Rune)
		}
	}
}

func (m *Model) handlePromptKey(k KeyEvent) {
	switch k.Kind {
	case KeyEsc:
		m.PromptKind = promptNone
		m.PromptBuf = ""
		m.setStatus("cancelled")
	case KeyBackspace:
		if len(m.PromptBuf) > 0 {
			r := []rune(m.PromptBuf)
			m.PromptBuf = string(r[:len(r)-1])
		}
	case KeyEnter:
		text := strings.TrimSpace(m.PromptBuf)
		kind := m.PromptKind
		target := m.PromptTarget
		m.PromptKind = promptNone
		m.PromptBuf = ""
		if text == "" {
			m.setStatus("empty input ignored")
			return
		}
		switch kind {
		case promptReply:
			if err := m.Provider.ReplyAsk(target, harness.ReplyOpts{Text: text, By: "tui"}); err != nil {
				m.setErr(err.Error())
			} else {
				m.setStatus("replied to " + target)
				m.Refresh()
			}
		case promptSendPane:
			fp := m.selectedFleet()
			if fp == nil {
				return
			}
			if err := m.Provider.SendPane(fp.ID, fp.Backend, fp.Ref, text); err != nil {
				m.setErr(err.Error())
			} else {
				m.setStatus("sent to " + fp.Address)
				m.loadPanePreview()
			}
		}
	case KeyRune:
		m.PromptBuf += string(k.Rune)
	}
}

func (m *Model) handleInboxRune(r rune) {
	it := m.selectedInbox()
	if it == nil || m.Provider == nil {
		return
	}
	if r >= '1' && r <= '9' {
		pick := string(r)
		n := int(r - '0')
		if it.Source == "dialog" && it.Dialog != nil {
			if err := m.Provider.AnswerDialog(it.Dialog.Target, it.Dialog.Fingerprint, n, false); err != nil {
				m.setErr(err.Error())
			} else {
				m.setStatus(fmt.Sprintf("answered dialog %s choice %d", it.Dialog.Target, n))
				m.Refresh()
			}
			return
		}
		if err := m.Provider.ReplyAsk(it.ID, harness.ReplyOpts{Pick: pick, By: "tui"}); err != nil {
			m.setErr(err.Error())
		} else {
			m.setStatus(fmt.Sprintf("replied %s (choice %s)", it.ID, pick))
			m.Refresh()
		}
		return
	}
	switch r {
	case 'a':
		if it.Source == "dialog" && it.Dialog != nil {
			if err := m.Provider.AnswerDialog(it.Dialog.Target, it.Dialog.Fingerprint, 1, false); err != nil {
				m.setErr(err.Error())
			} else {
				m.setStatus("approved dialog " + it.Dialog.Target)
				m.Refresh()
			}
			return
		}
		if err := m.Provider.ReplyAsk(it.ID, harness.ReplyOpts{Action: "approved", By: "tui"}); err != nil {
			m.setErr(err.Error())
		} else {
			m.setStatus("approved " + it.ID)
			m.Refresh()
		}
	case 'x':
		if it.Source == "dialog" && it.Dialog != nil {
			if err := m.Provider.DenyDialog(it.Dialog.Target, it.Dialog.Fingerprint); err != nil {
				m.setErr(err.Error())
			} else {
				m.setStatus("denied dialog " + it.Dialog.Target)
				m.Refresh()
			}
			return
		}
		if err := m.Provider.ReplyAsk(it.ID, harness.ReplyOpts{Action: "rejected", By: "tui"}); err != nil {
			m.setErr(err.Error())
		} else {
			m.setStatus("rejected " + it.ID)
			m.Refresh()
		}
	case 'd':
		if it.Source != "ask" {
			return
		}
		if err := m.Provider.DismissAsk(it.ID); err != nil {
			m.setErr(err.Error())
		} else {
			m.setStatus("dismissed " + it.ID)
			m.Refresh()
		}
	case 'c':
		if it.Source != "ask" {
			return
		}
		m.PromptKind = promptReply
		m.PromptTarget = it.ID
		m.PromptBuf = ""
	}
}

func (m *Model) handleBoardRune(r rune) {
	it := m.selectedBoard()
	if it == nil || m.Provider == nil {
		return
	}
	switch r {
	case 'R':
		if err := m.Provider.ReleaseBoard(it.ID, "open"); err != nil {
			m.setErr(err.Error())
		} else {
			m.setStatus("released " + it.ID + " to open")
			m.Refresh()
		}
	case 'D':
		if err := m.Provider.ReleaseBoard(it.ID, "done"); err != nil {
			m.setErr(err.Error())
		} else {
			m.setStatus("marked " + it.ID + " done")
			m.Refresh()
		}
	}
}

func (m *Model) handleFleetRune(r rune) {
	fp := m.selectedFleet()
	if fp == nil || m.Provider == nil {
		return
	}
	switch r {
	case 's':
		m.PromptKind = promptSendPane
		m.PromptTarget = fp.ID
		m.PromptBuf = ""
	case 'i':
		if err := m.Provider.InterruptPane(fp.ID, fp.Backend, fp.Ref); err != nil {
			m.setErr(err.Error())
		} else {
			m.setStatus("interrupted " + fp.Address)
		}
	}
}

func (m *Model) loadPanePreview() {
	fp := m.selectedFleet()
	if fp == nil || m.Provider == nil {
		return
	}
	lines, err := m.Provider.ReadPane(fp.ID, fp.Backend, fp.Ref, 25)
	if err != nil {
		m.setErr(err.Error())
		return
	}
	m.PreviewHead = fp.Address
	m.PreviewText = lines
}

func (m *Model) loadInboxPanePreview() {
	it := m.selectedInbox()
	if it == nil || it.Pane == "" || m.Provider == nil {
		return
	}
	lines, err := m.Provider.ReadPane(it.Pane, it.Backend, it.Ref, 20)
	if err != nil {
		m.setErr(err.Error())
		return
	}
	m.PreviewHead = it.Pane
	m.PreviewText = lines
}
