package harness

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/samhvw8/termctl/internal/term"
	"github.com/samhvw8/termctl/internal/termtest"
)

func hasUnsafeControlOrEscape(s string) bool {
	for _, r := range s {
		if r == '\x1b' || r == '\n' || r == '\r' || r == '\x07' || r == 0x7f || (r < 0x20) || (r >= 0x80 && r <= 0x9f) {
			return true
		}
	}
	return false
}

func FuzzParseAskOptionAndFormatReply(f *testing.F) {
	seeds := []struct {
		raw  string
		by   string
		pick string
		act  string
		text string
	}{
		{"1:Approve!|Run tests now", "sam", "1", "approve", "go ahead"},
		{"deploy:\x1b[31mRed\x1b[0m", "\x1b]52;c;YQ==\x07evil", "1\r\n", "act\x07", "line1\nline2\x1b[2J"},
		{"invalid-no-colon", "human", "", "", "\x1b[33mhi\x1b\\world\x7f\x9b"},
		{"", "", "", "", ""},
	}
	for _, s := range seeds {
		f.Add(s.raw, s.by, s.pick, s.act, s.text)
	}
	f.Fuzz(func(t *testing.T, raw, by, pick, act, text string) {
		_, _ = ParseAskOption(raw, 0)
		item := &AskItem{
			ID:     "ask-fuzz",
			Status: "answered",
			Answer: &AskAnswer{
				Pick:   pick,
				Action: act,
				Text:   text,
				By:     by,
			},
		}
		notice := FormatReplyNotice(item)
		if hasUnsafeControlOrEscape(notice) {
			t.Fatalf("FormatReplyNotice leaked unsafe byte in %q", notice)
		}
	})
}

func TestFormatReplyNoticeSanitizesEscapesAndControls(t *testing.T) {
	t.Parallel()
	item := &AskItem{
		ID:     "ask-1\x1b[31m",
		Status: "answered",
		Answer: &AskAnswer{
			By:     "alice\x1b]0;pwn\x07",
			Pick:   "1\n",
			Action: "ship\rit\x1b[2J",
			Text:   "deploy\tnow\x1b]52;c;AAAA\x1b\\safe",
		},
	}
	notice := FormatReplyNotice(item)
	if hasUnsafeControlOrEscape(notice) {
		t.Fatalf("notice contains escape or control char: %q", notice)
	}
	if !strings.Contains(notice, "alice") || !strings.Contains(notice, "deploy now") || !strings.Contains(notice, "safe") {
		t.Fatalf("expected sanitized readable content, got %q", notice)
	}
}

func TestInboxConcurrentContentionRace(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	store := NewInboxStore(root, RealClock{})

	var wg sync.WaitGroup
	ids := make(chan string, 40)
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			for i := 0; i < 4; i++ {
				it, err := store.Ask(AskOpts{
					Title:   fmt.Sprintf("Ask %d-%d", g, i),
					Project: "/tmp/proj-inbox-race",
					Risk:    "medium",
					Options: []AskOption{{Key: "1", Label: "Approve", Recommended: true}},
				})
				if err != nil {
					t.Errorf("ask %d-%d: %v", g, i, err)
					return
				}
				ids <- it.ID
				if i%2 == 0 {
					_, _ = store.Reply(it.ID, ReplyOpts{Pick: "1", By: "human"})
				} else {
					_, _ = store.Dismiss(it.ID, "human")
				}
				_, _ = store.List(true, "/tmp/proj-inbox-race")
			}
		}(g)
	}
	wg.Wait()
	close(ids)

	count := 0
	for id := range ids {
		count++
		if _, err := store.Get(id); err != nil {
			t.Fatalf("missing ask %s after concurrent writes: %v", id, err)
		}
	}
	if count != 32 {
		t.Fatalf("expected 32 asks created, got %d", count)
	}
}

func TestInboxCorruptFileFailsLoud(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	store := NewInboxStore(root, RealClock{})
	if err := os.WriteFile(filepath.Join(root, "inbox.json"), []byte("{bad"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Read(); err == nil {
		t.Fatal("expected error reading corrupt inbox.json")
	}
	if _, err := store.List(true, ""); err == nil {
		t.Fatal("expected error listing corrupt inbox.json")
	}
}

func TestControlPlaneBackendScopingAndSendPaneSanitization(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	cp := NewControlPlane(root, "nonexistent-sock", RealClock{})
	cp.Backend = "tmux"

	if _, err := cp.OpenBackend("iterm2:123", "iterm2", nil); !isCode(err, term.CodeUsage) {
		t.Fatalf("expected CodeUsage refusing iterm2 on tmux-scoped ControlPlane, got %v", err)
	}
	if _, err := cp.OpenBackend("hc:t1r", "", map[string]string{"backend": "hc"}); !isCode(err, term.CodeUsage) {
		t.Fatalf("expected CodeUsage refusing ref backend=hc on tmux-scoped ControlPlane, got %v", err)
	}
	if _, err := cp.OpenBackend("rex:u1", "", nil); !isCode(err, term.CodeUsage) {
		t.Fatalf("expected CodeUsage refusing rex: prefix on tmux-scoped ControlPlane, got %v", err)
	}

	p := termtest.MakePane(1, "worker", "claude", "/repo/demo", "claude")
	b := termtest.New([]*term.Pane{p}, nil)
	cpFake := NewControlPlane(root, "", RealClock{})
	cpFake.Factory = func(string, map[string]string) (term.Backend, error) { return b, nil }

	if err := cpFake.SendPane(p.ID, "", nil, "\x1b[31m\n\t\x1b]52;c;YQ==\x07"); !isCode(err, term.CodeUsage) {
		t.Fatalf("expected CodeUsage for empty/control-only SendPane text, got %v", err)
	}
	if err := cpFake.SendPane(p.ID, "", nil, "hello\x1b]52;c;YQ==\x07\nworld"); err != nil {
		t.Fatalf("SendPane failed: %v", err)
	}
	sent := strings.Join(b.Texts(p.ID), "\n")
	if strings.Contains(sent, "\x1b") || strings.Contains(sent, "\x07") || !strings.Contains(sent, "hello world") {
		t.Fatalf("expected sanitized single-line text, got %q", sent)
	}
}

func TestControlPlaneValidateIsolation(t *testing.T) {
	root := t.TempDir()

	// Unscoped isolated ControlPlane must refuse live backends.
	cpUnscoped := NewControlPlane(root, "", RealClock{})
	if err := cpUnscoped.ValidateIsolation(); !isCode(err, term.CodeGuard) {
		t.Fatalf("unscoped isolated ControlPlane: got %v, want CodeGuard", err)
	}
	if _, warns := cpUnscoped.ListAllPanes(); len(warns) == 0 || !strings.Contains(warns[0], "isolated state dir") {
		t.Fatalf("ListAllPanes warns=%v, want isolation refusal", warns)
	}
	if _, err := cpUnscoped.OpenBackend("iterm2:123", "iterm2", nil); !isCode(err, term.CodeGuard) {
		t.Fatalf("OpenBackend iterm2 on unscoped isolated: got %v, want CodeGuard", err)
	}

	// iterm2 explicitly scoped under isolated dir is refused unless AllowLiveBackends=true.
	cpIterm := NewControlPlane(root, "", RealClock{})
	cpIterm.Backend = "iterm2"
	if err := cpIterm.ValidateIsolation(); !isCode(err, term.CodeGuard) {
		t.Fatalf("iterm2 isolated ControlPlane: got %v, want CodeGuard", err)
	}
	cpIterm.AllowLiveBackends = true
	if err := cpIterm.ValidateIsolation(); err != nil {
		t.Fatalf("AllowLiveBackends should override: %v", err)
	}

	// tmux without private socket is refused; with private socket is allowed.
	cpTmuxNoSock := NewControlPlane(root, "", RealClock{})
	cpTmuxNoSock.Backend = "tmux"
	if err := cpTmuxNoSock.ValidateIsolation(); !isCode(err, term.CodeGuard) {
		t.Fatalf("tmux without socket: got %v, want CodeGuard", err)
	}
	cpTmuxPrivate := NewControlPlane(root, "termctl-test-iso", RealClock{})
	cpTmuxPrivate.Backend = "tmux"
	if err := cpTmuxPrivate.ValidateIsolation(); err != nil {
		t.Fatalf("tmux with private socket should pass: %v", err)
	}

	// hc requires HC_SESSION and unset HC_SOCKET; rex requires REX_SERVER.
	t.Setenv("HC_SESSION", "")
	t.Setenv("HC_SOCKET", "")
	cpHc := NewControlPlane(root, "", RealClock{})
	cpHc.Backend = "hc"
	if err := cpHc.ValidateIsolation(); !isCode(err, term.CodeGuard) {
		t.Fatalf("hc without HC_SESSION: got %v, want CodeGuard", err)
	}
	t.Setenv("HC_SESSION", "termctl-test-hc")
	if err := cpHc.ValidateIsolation(); err != nil {
		t.Fatalf("hc with private HC_SESSION should pass: %v", err)
	}
	t.Setenv("HC_SOCKET", "/tmp/live-hc.sock")
	if err := cpHc.ValidateIsolation(); !isCode(err, term.CodeGuard) {
		t.Fatalf("hc with HC_SOCKET set: got %v, want CodeGuard", err)
	}

	t.Setenv("REX_SERVER", "")
	cpRex := NewControlPlane(root, "", RealClock{})
	cpRex.Backend = "rex"
	if err := cpRex.ValidateIsolation(); !isCode(err, term.CodeGuard) {
		t.Fatalf("rex without REX_SERVER: got %v, want CodeGuard", err)
	}
	t.Setenv("REX_SERVER", "/tmp/rex-test.sock")
	if err := cpRex.ValidateIsolation(); err != nil {
		t.Fatalf("rex with private REX_SERVER should pass: %v", err)
	}
}
