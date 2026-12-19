package harness

import (
	"os"
	"testing"

	"github.com/samhvw8/termctl/internal/term"
	"github.com/samhvw8/termctl/internal/termtest"
)

func setupOutboxFixture(t *testing.T, maxAttempts int) (*ChannelStore, *termtest.Clock, *OutboxItem) {
	t.Helper()
	root := t.TempDir()
	clk := &termtest.Clock{T: 1000}
	cs := NewChannelStore(root, clk)
	if err := cs.SetRoute(ChannelRoute{
		Adapter:      "telegram",
		TargetScope:  "supervisor",
		AllowedUsers: []string{"u-ok"},
	}); err != nil {
		t.Fatal(err)
	}
	th, _, _, err := cs.ReceiveInbound(InboundEvent{
		Adapter:      "telegram",
		ExternalChat: "chat-1",
		SenderID:     "u-ok",
		Text:         "hello",
		EventID:      "ev-1",
	})
	if err != nil {
		t.Fatal(err)
	}
	it, err := cs.EnqueueOutbound(OutboundOpts{
		ChanID: th.ID,
		Text:   "reply",
		From:   "supervisor",
	})
	if err != nil {
		t.Fatal(err)
	}
	if maxAttempts > 0 {
		if err := cs.Update(func(d *ChannelsData, _ float64) error {
			for _, cur := range d.Outbox {
				if cur.ID == it.ID {
					cur.MaxAttempts = maxAttempts
				}
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	return cs, clk, it
}

func TestFormalChannelZombieAckNackCannotCorruptLiveClaimOrTerminals(t *testing.T) {
	t.Parallel()
	cs, clk, it := setupOutboxFixture(t, 2)

	// Worker 1 (simulated live PID that later dies) claims with seq=1.
	c1, err := cs.ClaimNextOutbound("telegram", 9999999, 60)
	if err != nil || c1 == nil || c1.ClaimSeq != 1 {
		t.Fatalf("expected claim seq=1, got %+v err=%v", c1, err)
	}

	// Worker 2 (this live process) reclaims after dead-PID check -> seq=2.
	c2, err := cs.ClaimNextOutbound("telegram", os.Getpid(), 60)
	if err != nil || c2 == nil || c2.ClaimSeq != 2 {
		t.Fatalf("expected reclaim seq=2, got %+v err=%v", c2, err)
	}

	// Zombie worker 1 tries fenced Nack with stale seq=1 -> refused, worker 2's live claim intact.
	if _, err := cs.NackOutboundFenced(it.ID, c1.ClaimSeq, "stale failure", 5); !isCode(err, term.CodeGuard) {
		t.Fatalf("expected CodeGuard on stale NackOutboundFenced, got %v", err)
	}
	// Zombie worker 1 tries fenced Ack with stale seq=1 -> refused, worker 2's live claim intact.
	if _, err := cs.AckOutboundFenced(it.ID, c1.ClaimSeq); !isCode(err, term.CodeGuard) {
		t.Fatalf("expected CodeGuard on stale AckOutboundFenced, got %v", err)
	}
	// Missing token (seq=0) is also refused by fenced calls.
	if _, err := cs.AckOutboundFenced(it.ID, 0); !isCode(err, term.CodeGuard) {
		t.Fatalf("expected CodeGuard on zero-seq AckOutboundFenced, got %v", err)
	}
	if _, err := cs.NackOutboundFenced(it.ID, 0, "missing seq", 5); !isCode(err, term.CodeGuard) {
		t.Fatalf("expected CodeGuard on zero-seq NackOutboundFenced, got %v", err)
	}

	items, err := cs.ListOutbox("telegram", "")
	if err != nil || len(items) != 1 {
		t.Fatalf("list outbox failed: %+v err=%v", items, err)
	}
	got := items[0]
	if got.Status != "pending" || got.ClaimSeq != 2 || got.ClaimPid != os.Getpid() || got.ClaimedAt == 0 || got.Attempts != 0 || got.LastError != "" {
		t.Fatalf("stale zombie corrupted live claim: %+v", got)
	}

	// Worker 2 legitimately acks with seq=2 -> "sent".
	acked, err := cs.AckOutboundFenced(it.ID, c2.ClaimSeq)
	if err != nil || acked.Status != "sent" || acked.ClaimSeq != 2 {
		t.Fatalf("expected sent with seq=2, got %+v err=%v", acked, err)
	}

	// Retrying the winning claimSeq is idempotent.
	ackedAgain, err := cs.AckOutboundFenced(it.ID, c2.ClaimSeq)
	if err != nil || ackedAgain.Status != "sent" {
		t.Fatalf("expected idempotent re-ack for winning seq, got %+v err=%v", ackedAgain, err)
	}
	// Unfenced AckOutbound on "sent" is also idempotent.
	ackedUnfenced, err := cs.AckOutbound(it.ID)
	if err != nil || ackedUnfenced.Status != "sent" {
		t.Fatalf("expected idempotent unfenced re-ack, got %+v err=%v", ackedUnfenced, err)
	}
	// Stale fenced AckOutbound on "sent" is refused.
	if _, err := cs.AckOutboundFenced(it.ID, c1.ClaimSeq); !isCode(err, term.CodeGuard) {
		t.Fatalf("expected CodeGuard on stale AckOutboundFenced after sent, got %v", err)
	}
	// Both unfenced and fenced Nack on "sent" are refused (cannot flip "sent" -> "dead").
	if _, err := cs.NackOutbound(it.ID, "zombie nack", 5); !isCode(err, term.CodeGuard) {
		t.Fatalf("expected CodeGuard on unfenced NackOutbound after sent, got %v", err)
	}
	if _, err := cs.NackOutboundFenced(it.ID, c2.ClaimSeq, "late nack", 5); !isCode(err, term.CodeGuard) {
		t.Fatalf("expected CodeGuard on fenced NackOutbound after sent, got %v", err)
	}

	// Confirm dead-letter monotonicity on a second item.
	it2, err := cs.EnqueueOutbound(OutboundOpts{ChanID: it.ChanID, Text: "reply-2", From: "supervisor"})
	if err != nil {
		t.Fatal(err)
	}
	if err := cs.Update(func(d *ChannelsData, _ float64) error {
		for _, cur := range d.Outbox {
			if cur.ID == it2.ID {
				cur.MaxAttempts = 2
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	dc1, err := cs.ClaimNextOutbound("telegram", os.Getpid(), 60)
	if err != nil || dc1 == nil {
		t.Fatalf("claim it2 failed: %+v err=%v", dc1, err)
	}
	n1, err := cs.NackOutboundFenced(it2.ID, dc1.ClaimSeq, "err1", 1)
	if err != nil || n1.Status != "pending" || n1.Attempts != 1 {
		t.Fatalf("nack 1 failed: %+v err=%v", n1, err)
	}
	clk.Sleep(10)
	dc2, err := cs.ClaimNextOutbound("telegram", os.Getpid(), 60)
	if err != nil || dc2 == nil || dc2.ClaimSeq != dc1.ClaimSeq+1 {
		t.Fatalf("claim it2 #2 failed: %+v err=%v", dc2, err)
	}
	n2, err := cs.NackOutboundFenced(it2.ID, dc2.ClaimSeq, "err2", 1)
	if err != nil || n2.Status != "dead" || n2.Attempts != 2 {
		t.Fatalf("nack 2 should dead-letter: %+v err=%v", n2, err)
	}
	// Neither Ack nor Nack can mutate a "dead" item or push Attempts past MaxAttempts.
	if _, err := cs.AckOutbound(it2.ID); !isCode(err, term.CodeGuard) {
		t.Fatalf("expected CodeGuard on AckOutbound for dead item, got %v", err)
	}
	if _, err := cs.AckOutboundFenced(it2.ID, dc2.ClaimSeq); !isCode(err, term.CodeGuard) {
		t.Fatalf("expected CodeGuard on AckOutboundFenced for dead item, got %v", err)
	}
	if _, err := cs.NackOutbound(it2.ID, "err3", 1); !isCode(err, term.CodeGuard) {
		t.Fatalf("expected CodeGuard on NackOutbound for dead item, got %v", err)
	}
	if _, err := cs.NackOutboundFenced(it2.ID, dc2.ClaimSeq, "err3", 1); !isCode(err, term.CodeGuard) {
		t.Fatalf("expected CodeGuard on NackOutboundFenced for dead item, got %v", err)
	}

	// ReplayOutbound preserves monotonic ClaimSeq so pre-replay tokens stay stale.
	replayed, err := cs.ReplayOutbound(it2.ID)
	if err != nil || replayed.Status != "pending" || replayed.Attempts != 0 || replayed.ClaimSeq != dc2.ClaimSeq {
		t.Fatalf("replay should preserve ClaimSeq=%d, got %+v err=%v", dc2.ClaimSeq, replayed, err)
	}
	if _, err := cs.AckOutboundFenced(it2.ID, dc2.ClaimSeq); !isCode(err, term.CodeGuard) {
		t.Fatalf("expected CodeGuard for pre-replay token after replay, got %v", err)
	}
	dc3, err := cs.ClaimNextOutbound("telegram", os.Getpid(), 60)
	if err != nil || dc3 == nil || dc3.ClaimSeq <= dc2.ClaimSeq {
		t.Fatalf("expected strictly greater ClaimSeq after replay, got %+v (prev %d) err=%v", dc3, dc2.ClaimSeq, err)
	}
	if _, err := cs.AckOutboundFenced(it2.ID, dc2.ClaimSeq); !isCode(err, term.CodeGuard) {
		t.Fatalf("expected CodeGuard for pre-replay token after new claim, got %v", err)
	}
	if final, err := cs.AckOutboundFenced(it2.ID, dc3.ClaimSeq); err != nil || final.Status != "sent" {
		t.Fatalf("expected final ack to succeed, got %+v err=%v", final, err)
	}
}

func TestFormalChannelRoutePermitsUserPriority(t *testing.T) {
	t.Parallel()
	// Simultaneous AllowedUsers and AllowedChats enforces user-priority (does not widen to arbitrary chat senders).
	r := ChannelRoute{
		Adapter:      "telegram",
		AllowedUsers: []string{"u-ok"},
		AllowedChats: []string{"chat-1"},
	}
	if routePermits(r, "u-intruder", "chat-1") {
		t.Fatal("expected unlisted user in allowlisted chat to be refused when AllowedUsers is non-empty")
	}
	if !routePermits(r, "u-ok", "chat-other") {
		t.Fatal("expected allowlisted user to be permitted")
	}
	// When AllowedUsers is empty, AllowedChats permits matching chats only.
	chatOnly := ChannelRoute{
		Adapter:      "telegram",
		AllowedChats: []string{"chat-1"},
	}
	if !routePermits(chatOnly, "anyone", "chat-1") {
		t.Fatal("expected matching chat permitted when AllowedUsers is empty")
	}
	if routePermits(chatOnly, "anyone", "chat-2") {
		t.Fatal("expected non-matching chat refused")
	}
	// Empty route fails closed.
	empty := ChannelRoute{Adapter: "telegram"}
	if routePermits(empty, "u-ok", "chat-1") {
		t.Fatal("expected empty route to fail closed")
	}
}

func TestFormalChannelInboundSeenEventExpiresBeforeDedup(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	clk := &termtest.Clock{T: 1000}
	cs := NewChannelStore(root, clk)
	if err := cs.SetRoute(ChannelRoute{
		Adapter:      "telegram",
		TargetScope:  "supervisor",
		AllowedUsers: []string{"u-ok"},
	}); err != nil {
		t.Fatal(err)
	}
	ev := InboundEvent{
		Adapter:      "telegram",
		ExternalChat: "chat-1",
		SenderID:     "u-ok",
		Text:         "hello",
		EventID:      "ev-ttl",
	}
	if _, _, dedup, err := cs.ReceiveInbound(ev); err != nil || dedup {
		t.Fatalf("first delivery failed: dedup=%v err=%v", dedup, err)
	}
	// Exactly at TTL boundary: still deduplicated (prune deletes strictly when now - ts > seenEventTTL).
	clk.Sleep(seenEventTTL)
	if _, _, dedup, err := cs.ReceiveInbound(ev); err != nil || !dedup {
		t.Fatalf("expected dedup=true at exact TTL boundary, got dedup=%v err=%v", dedup, err)
	}
	// Strictly past TTL: must be accepted on the very first call after expiry.
	clk.Sleep(1)
	if _, _, dedup, err := cs.ReceiveInbound(ev); err != nil || dedup {
		t.Fatalf("expected expired event accepted immediately past TTL, got dedup=%v err=%v", dedup, err)
	}
}
