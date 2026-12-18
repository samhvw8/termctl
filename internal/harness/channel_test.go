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

func TestChannelStoreAllowlistDedupSanitizeAndOutboxLifecycle(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	clk := &termtest.Clock{T: 1000}
	cs := NewChannelStore(root, clk)

	// Fail closed when no route is configured.
	if _, _, _, err := cs.ReceiveInbound(InboundEvent{
		Adapter: "telegram", ExternalChat: "chat-1", SenderID: "u1", Text: "hello",
	}); !isCode(err, term.CodeGuard) {
		t.Fatalf("expected CodeGuard with no route, got %v", err)
	}

	if err := cs.SetRoute(ChannelRoute{
		Adapter:      "telegram",
		TargetScope:  "supervisor",
		AllowedUsers: []string{"u-ok"},
	}); err != nil {
		t.Fatal(err)
	}

	// Reject non-allowlisted user.
	if _, _, _, err := cs.ReceiveInbound(InboundEvent{
		Adapter: "telegram", ExternalChat: "chat-1", SenderID: "u-evil", Text: "hello",
	}); !isCode(err, term.CodeGuard) {
		t.Fatalf("expected CodeGuard for unlisted user, got %v", err)
	}

	// Allowlisted user with ANSI/OSC escapes and multiline body succeeds cleanly.
	th, formatted, dedup, err := cs.ReceiveInbound(InboundEvent{
		Adapter:        "telegram",
		ExternalChat:   "chat-1",
		ExternalThread: "99",
		SenderID:       "u-ok",
		SenderName:     "Sam\x1b]52;c;YQ==\x07",
		Text:           "line1\x1b[31mred\x1b[0m\nline2",
		EventID:        "ev-1",
	})
	if err != nil || dedup {
		t.Fatalf("inbound failed: th=%v dedup=%v err=%v", th, dedup, err)
	}
	if !strings.HasPrefix(th.ID, "chan:tg-") {
		t.Fatalf("expected chan:tg-* id, got %q", th.ID)
	}
	if th.TargetScope != "supervisor" {
		t.Fatalf("expected target_scope supervisor, got %q", th.TargetScope)
	}
	if strings.Contains(formatted, "\x1b") || strings.Contains(formatted, "\x07") || !strings.Contains(formatted, "line1red\nline2") {
		t.Fatalf("unexpected formatted text: %q", formatted)
	}

	// Duplicate EventID is dropped cleanly.
	_, _, dedup2, err := cs.ReceiveInbound(InboundEvent{
		Adapter:        "telegram",
		ExternalChat:   "chat-1",
		ExternalThread: "99",
		SenderID:       "u-ok",
		Text:           "line1",
		EventID:        "ev-1",
	})
	if err != nil || !dedup2 {
		t.Fatalf("expected dedup=true, got dedup=%v err=%v", dedup2, err)
	}

	// Enqueue long multiline outbound reply -> claim-check blob, claim, nack, dead, replay, ack.
	longText := "Header line\n" + strings.Repeat("x", MaxInline+50)
	it, err := cs.EnqueueOutbound(OutboundOpts{
		ChanID: th.ID,
		Text:   longText,
		From:   "supervisor",
		Key:    "k1",
	})
	if err != nil {
		t.Fatal(err)
	}
	if it.File == "" {
		t.Fatal("expected long multiline outbound to use claim-check blob file")
	}

	// Dedup refuses identical key unless Again=true.
	if _, err := cs.EnqueueOutbound(OutboundOpts{ChanID: th.ID, Text: longText, From: "supervisor", Key: "k1"}); !isCode(err, term.CodeGuard) {
		t.Fatalf("expected CodeGuard duplicate key, got %v", err)
	}

	claimed, err := cs.ClaimNextOutbound("telegram", 9999999, 60)
	if err != nil || claimed == nil || claimed.ID != it.ID {
		t.Fatalf("claim got %+v err=%v", claimed, err)
	}
	if claimed.Text != longText {
		t.Fatalf("expected full blob text len=%d, got len=%d", len(longText), len(claimed.Text))
	}

	// Simulate dead-PID reclaim immediately by another worker.
	reclaimed, err := cs.ClaimNextOutbound("telegram", os.Getpid(), 60)
	if err != nil || reclaimed == nil || reclaimed.ID != it.ID {
		t.Fatalf("expected dead PID claim to be reclaimed, got %+v err=%v", reclaimed, err)
	}

	// Another live process cannot claim while lease held by living PID.
	if blocked, err := cs.ClaimNextOutbound("telegram", os.Getpid()+1, 60); err != nil || blocked != nil {
		t.Fatalf("expected no double-claim while live PID holds lease, got %+v err=%v", blocked, err)
	}

	// Exhaust attempts -> dead, then Replay -> Ack.
	for attempt := 0; attempt < defaultMaxOutAttempts; attempt++ {
		nacked, nerr := cs.NackOutbound(it.ID, "rate limited", 5)
		if nerr != nil {
			t.Fatal(nerr)
		}
		if attempt < defaultMaxOutAttempts-1 {
			clk.Sleep(301)
		} else if nacked.Status != "dead" {
			t.Fatalf("expected status dead after %d attempts, got %q", defaultMaxOutAttempts, nacked.Status)
		}
	}
	replayed, err := cs.ReplayOutbound(it.ID)
	if err != nil || replayed.Status != "pending" || replayed.Attempts != 0 {
		t.Fatalf("replay failed: %+v err=%v", replayed, err)
	}
	claimed2, err := cs.ClaimNextOutbound("telegram", os.Getpid(), 60)
	if err != nil || claimed2 == nil {
		t.Fatalf("claim after replay failed: %+v err=%v", claimed2, err)
	}
	acked, err := cs.AckOutbound(it.ID)
	if err != nil || acked.Status != "sent" {
		t.Fatalf("ack failed: %+v err=%v", acked, err)
	}
}

func TestControlPlaneInboundQueuesBehindBusyPaneAndFlushesWhenIdle(t *testing.T) {
	t.Parallel()
	root := filepath.Join(t.TempDir(), "state")
	clk := &termtest.Clock{T: 2000}
	p := termtest.MakePane(1, "supervisor", "claude", "/repo/demo", "claude")
	b := termtest.New([]*term.Pane{p}, p)
	cp := NewControlPlane(root, "", clk)
	cp.Factory = func(string, map[string]string) (term.Backend, error) { return b, nil }

	// Mark pane as having an unsent draft + busy turns so QueueMsg holds notice safely in d.Notices.
	b.State[p.ID].Input = "draft in progress"
	b.State[p.ID].Busy = 1
	if err := cp.Channels().SetDefaultTarget(p.ID); err != nil {
		t.Fatal(err)
	}

	th, dedup, err := cp.DeliverInboundChannel(InboundEvent{
		Adapter:      "teams",
		ExternalChat: "19:chan",
		SenderID:     "aad-1",
		SenderName:   "Sam",
		Text:         "deploy staging",
		EventID:      "msg-1",
		Policy:       &ChannelRoute{Adapter: "teams", AllowedUsers: []string{"aad-1"}},
	})
	if err != nil || dedup {
		t.Fatalf("DeliverInboundChannel failed: dedup=%v err=%v", dedup, err)
	}
	if len(b.Texts(p.ID)) != 0 {
		t.Fatalf("expected busy/draft pane to hold message in queue, got %v", b.Texts(p.ID))
	}

	// Clear draft & idle; Brick 4 flusher delivers queued message tagged with chan:<id>.
	b.State[p.ID].Input = ""
	b.State[p.ID].Busy = 0
	clk.Sleep(2)
	delivered, err := cp.FlushPendingChannelNotices()
	if err != nil || delivered != 1 {
		t.Fatalf("expected 1 flushed notice, got delivered=%d err=%v", delivered, err)
	}
	texts := strings.Join(b.Texts(p.ID), "\n")
	if !strings.Contains(texts, "deploy staging") || !strings.Contains(texts, th.ID+" via harness-ops") {
		t.Fatalf("expected tagged inbound message delivered to pane, got %q", texts)
	}
}

func TestChannelStoreConcurrentRace(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	cs := NewChannelStore(root, RealClock{})
	_ = cs.SetRoute(ChannelRoute{Adapter: "telegram", TargetPane: "%1", AllowAll: true})

	var wg sync.WaitGroup
	for g := 0; g < 6; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			for i := 0; i < 6; i++ {
				th, _, _, err := cs.ReceiveInbound(InboundEvent{
					Adapter:      "telegram",
					ExternalChat: fmt.Sprintf("chat-%d", g%2),
					SenderID:     fmt.Sprintf("u-%d", g),
					Text:         fmt.Sprintf("msg-%d-%d", g, i),
					EventID:      fmt.Sprintf("ev-%d-%d", g, i),
				})
				if err != nil {
					t.Errorf("inbound: %v", err)
					return
				}
				it, err := cs.EnqueueOutbound(OutboundOpts{
					ChanID: th.ID,
					Text:   fmt.Sprintf("reply-%d-%d", g, i),
				})
				if err != nil {
					t.Errorf("enqueue: %v", err)
					return
				}
				if claimed, err := cs.ClaimNextOutbound("telegram", os.Getpid(), 60); err == nil && claimed != nil {
					_, _ = cs.AckOutbound(claimed.ID)
				}
				_ = it
			}
		}(g)
	}
	wg.Wait()
}

func TestChannelCleanStateRemovesChannelAndPluginDirs(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	cs := NewChannelStore(root, RealClock{})
	_ = cs.SetDefaultTarget("supervisor")
	if err := os.MkdirAll(filepath.Join(root, "channels-blobs"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "plugins", "telegram"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "plugins", "telegram", "telegram-offset.json"), []byte(`{"offset":5}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := CleanState(root); err != nil {
		t.Fatalf("CleanState failed: %v", err)
	}
	if _, err := os.Stat(root); !os.IsNotExist(err) {
		t.Fatalf("expected temp state dir removed, got err=%v", err)
	}
}
