package tui

import (
	"strings"
	"testing"
	"time"

	"github.com/samhvw8/termctl/internal/harness"
)

type fakeProvider struct {
	snap       Snapshot
	replied    []string
	dismissed  []string
	answered   []string
	denied     []string
	released   []string
	sent       []string
	interrupted []string
}

func (f *fakeProvider) Snapshot(string) (Snapshot, error) { return f.snap, nil }

func (f *fakeProvider) ReplyAsk(id string, opts harness.ReplyOpts) error {
	f.replied = append(f.replied, id+":"+opts.Pick+":"+opts.Action+":"+opts.Text)
	for i := range f.snap.Inbox {
		if f.snap.Inbox[i].ID == id {
			f.snap.Inbox[i].Status = "answered"
		}
	}
	return nil
}

func (f *fakeProvider) DismissAsk(id string) error {
	f.dismissed = append(f.dismissed, id)
	return nil
}

func (f *fakeProvider) AnswerDialog(target, expectFP string, choice int, _ bool) error {
	f.answered = append(f.answered, target+":"+expectFP)
	return nil
}

func (f *fakeProvider) DenyDialog(target, expectFP string) error {
	f.denied = append(f.denied, target+":"+expectFP)
	return nil
}

func (f *fakeProvider) ReleaseBoard(id, status string) error {
	f.released = append(f.released, id+":"+status)
	return nil
}

func (f *fakeProvider) ReadPane(paneID, _ string, _ map[string]string, _ int) ([]string, error) {
	return []string{"line 1 on " + paneID, "line 2 ready >"}, nil
}

func (f *fakeProvider) SendPane(paneID, _ string, _ map[string]string, text string) error {
	f.sent = append(f.sent, paneID+":"+text)
	return nil
}

func (f *fakeProvider) InterruptPane(paneID, _ string, _ map[string]string) error {
	f.interrupted = append(f.interrupted, paneID)
	return nil
}

func seededProvider() *fakeProvider {
	return &fakeProvider{
		snap: Snapshot{
			UpdatedAt: time.Unix(1700000000, 0),
			Inbox: []harness.UnifiedInboxItem{
				{
					Source: "dialog", ID: "dlg-abcd1234", Status: "pending", Kind: "dialog", Risk: "high",
					Title: "Run npm test?", Summary: "npm test -- --watch=false",
					Backend: "hc", Harness: "claude", Pane: "hc:t7",
					Dialog: &harness.UnifiedDialog{Target: "t111111", Fingerprint: "abcd1234", Question: "Run npm test?"},
				},
				{
					Source: "ask", ID: "a123456", Status: "pending", Kind: "decision", Risk: "medium",
					Title: "Choose storage backend", Summary: "SQLite or Turso?",
					Backend: "iterm2", Harness: "agy", Pane: "11112222",
					Ask: &harness.AskItem{
						ID: "a123456", Kind: "decision", Risk: "medium", Title: "Choose storage backend",
						Summary: "SQLite or Turso?", Artifact: "reports/storage/index.html",
						Options: []harness.AskOption{
							{Key: "1", Label: "SQLite", Description: "Local zero-ops", Recommended: true},
							{Key: "2", Label: "Turso", Description: "Remote sync"},
						},
					},
				},
			},
			Board: []*harness.BoardItem{
				{
					ID: "b112233", Title: "Fix TTL lock", Status: "claimed", Risk: "low",
					Oracle: "go test ./internal/harness", Paths: []string{"internal/harness/board.go"},
					Claim: &harness.BoardClaim{Owner: "t111111", TaskID: "t111111"},
				},
			},
			Fleet: []FleetPane{
				{Address: "hc:t7", ID: "t7", Backend: "hc", Harness: "claude", Label: "builder", Folder: "/repo", Status: "working"},
				{Address: "iterm2/11112222", ID: "11112222", Backend: "iterm2", Harness: "agy", Label: "advisor", Folder: "/repo", Status: "idle"},
			},
		},
	}
}

func TestParseKeysAndModelFlows(t *testing.T) {
	t.Parallel()
	keys := ParseKeys([]byte("\x1b[B\x1b[A\t\r\x7f\x03"))
	if len(keys) != 6 || keys[0].Kind != KeyDown || keys[1].Kind != KeyUp || keys[2].Kind != KeyTab || keys[3].Kind != KeyEnter || keys[4].Kind != KeyBackspace || keys[5].Kind != KeyCtrlC {
		t.Fatalf("unexpected ParseKeys: %+v", keys)
	}

	fp := seededProvider()
	m := NewModel(fp, TabInbox, "")

	// Wide and mobile narrow renders both include expected titles and status.
	wide := Render(m, 120, 34)
	if !strings.Contains(wide, "Run npm test?") || !strings.Contains(wide, "Inbox(2)") || !strings.Contains(wide, "│") {
		t.Fatalf("wide render missing expected content:\n%s", wide)
	}
	narrow := Render(m, 50, 24)
	if !strings.Contains(narrow, "Run npm test?") || strings.Contains(narrow, " │ ") {
		t.Fatalf("narrow render should stack without wide divider:\n%s", narrow)
	}

	// Answer dialog on item 0 via '1', then move to AskItem and reply via custom prompt.
	m.HandleKey(KeyEvent{Kind: KeyRune, Rune: '1'})
	if len(fp.answered) != 1 || fp.answered[0] != "t111111:abcd1234" {
		t.Fatalf("expected dialog answer, got %v", fp.answered)
	}
	m.HandleKey(KeyEvent{Kind: KeyDown})
	m.HandleKey(KeyEvent{Kind: KeyRune, Rune: '1'})
	if len(fp.replied) != 1 || !strings.HasPrefix(fp.replied[0], "a123456:1:") {
		t.Fatalf("expected ask pick 1, got %v", fp.replied)
	}
	m.HandleKey(KeyEvent{Kind: KeyRune, Rune: 'c'})
	for _, r := range "ship it" {
		m.HandleKey(KeyEvent{Kind: KeyRune, Rune: r})
	}
	m.HandleKey(KeyEvent{Kind: KeyEnter})
	if len(fp.replied) != 2 || fp.replied[1] != "a123456:::ship it" {
		t.Fatalf("expected custom reply, got %v", fp.replied)
	}

	// Switch to Board tab and release item.
	m.HandleKey(KeyEvent{Kind: KeyTab})
	if m.Tab != TabBoard {
		t.Fatalf("expected TabBoard, got %v", m.Tab)
	}
	m.HandleKey(KeyEvent{Kind: KeyRune, Rune: 'R'})
	if len(fp.released) != 1 || fp.released[0] != "b112233:open" {
		t.Fatalf("expected board release, got %v", fp.released)
	}

	// Switch to Fleet tab, read screen, send text, interrupt.
	m.HandleKey(KeyEvent{Kind: KeyTab})
	if m.Tab != TabFleet {
		t.Fatalf("expected TabFleet, got %v", m.Tab)
	}
	m.HandleKey(KeyEvent{Kind: KeyEnter})
	if len(m.PreviewText) != 2 || !strings.Contains(m.PreviewText[0], "t7") {
		t.Fatalf("expected pane preview, got %+v", m.PreviewText)
	}
	m.HandleKey(KeyEvent{Kind: KeyRune, Rune: 's'})
	for _, r := range "status?" {
		m.HandleKey(KeyEvent{Kind: KeyRune, Rune: r})
	}
	m.HandleKey(KeyEvent{Kind: KeyEnter})
	if len(fp.sent) != 1 || fp.sent[0] != "t7:status?" {
		t.Fatalf("expected fleet send, got %v", fp.sent)
	}
	m.HandleKey(KeyEvent{Kind: KeyRune, Rune: 'i'})
	if len(fp.interrupted) != 1 || fp.interrupted[0] != "t7" {
		t.Fatalf("expected fleet interrupt, got %v", fp.interrupted)
	}
}

func TestRenderEmptyStates(t *testing.T) {
	t.Parallel()
	m := NewModel(&fakeProvider{}, TabInbox, "/repo/termctl")
	for _, tab := range []Tab{TabInbox, TabBoard, TabFleet} {
		m.Tab = tab
		out := Render(m, 50, 20)
		if out == "" {
			t.Fatalf("empty render for tab %v", tab)
		}
	}
}
