package harness

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/samhvw8/termctl/internal/term"
	"github.com/samhvw8/termctl/internal/termtest"
)

type conformanceObs struct {
	Action string         `json:"action,omitempty"`
	Params any            `json:"params,omitempty"`
	State  map[string]any `json:"state,omitempty"`
}

func runChannelEverystateConform(t *testing.T, name string, obs []conformanceObs) {
	t.Helper()
	bin, err := exec.LookPath("everystate")
	if err != nil {
		if os.Getenv("TERMCTL_FORMAL_STRICT") == "1" {
			t.Fatalf("TERMCTL_FORMAL_STRICT=1 but everystate not found in PATH: %v", err)
		}
		t.Skipf("everystate not found in PATH (set TERMCTL_FORMAL_STRICT=1 to fail): %v", err)
	}
	tracePath := filepath.Join(t.TempDir(), name+".jsonl")
	f, err := os.Create(tracePath)
	if err != nil {
		t.Fatal(err)
	}
	enc := json.NewEncoder(f)
	for _, o := range obs {
		if err := enc.Encode(o); err != nil {
			_ = f.Close()
			t.Fatal(err)
		}
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}

	specPath := filepath.Join("..", "..", "formal", "tla", "ChannelOutboxProtocol.tla")
	cfgPath := filepath.Join("..", "..", "formal", "tla", "ChannelOutboxProtocol.cfg")
	cmd := exec.Command(bin, "conform", "-config", cfgPath, "-trace", tracePath, specPath)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("everystate conform (%s) failed: %v\n%s", name, err, string(out))
	}
}

func outboxStatusMap(status string) map[string]string {
	return map[string]string{"o1": status}
}

func TestFormalChannelConformanceSentAndZombieRejection(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	clk := &termtest.Clock{T: 1000}
	cs := NewChannelStore(root, clk)
	if err := cs.SetRoute(ChannelRoute{
		Adapter:      "telegram",
		TargetScope:  "supervisor",
		AllowedUsers: []string{"ok"},
	}); err != nil {
		t.Fatal(err)
	}

	var trace []conformanceObs
	// Initial state before any actions.
	trace = append(trace, conformanceObs{
		State: map[string]any{
			"now":        0,
			"status":     outboxStatusMap("none"),
			"attempts":   map[string]int{"o1": 0},
			"claimSeq":   map[string]int{"o1": 0},
			"claimOwner": map[string]string{"o1": "none"},
		},
	})

	// 1. Unauthorized sender refused.
	if _, _, _, err := cs.ReceiveInbound(InboundEvent{
		Adapter: "telegram", ExternalChat: "c1", SenderID: "bad", Text: "no", EventID: "e1",
	}); !isCode(err, term.CodeGuard) {
		t.Fatalf("expected CodeGuard, got %v", err)
	}
	trace = append(trace, conformanceObs{
		Action: "ReceiveInbound",
		Params: []string{"bad", "e1"},
		State: map[string]any{
			"inboundDenied": []map[string]string{{"sender": "bad", "event": "e1"}},
		},
	})

	// 2. Authorized sender accepted.
	th, _, dedup, err := cs.ReceiveInbound(InboundEvent{
		Adapter: "telegram", ExternalChat: "c1", SenderID: "ok", Text: "hi", EventID: "e1",
	})
	if err != nil || dedup {
		t.Fatalf("inbound failed: dedup=%v err=%v", dedup, err)
	}
	trace = append(trace, conformanceObs{
		Action: "ReceiveInbound",
		Params: []string{"ok", "e1"},
		State: map[string]any{
			"seenAt":       map[string]int{"e1": 0},
			"eventAccepts": map[string]int{"e1": 1},
		},
	})

	// 3. Duplicate within 24h TTL is silently dropped.
	_, _, dedup2, err := cs.ReceiveInbound(InboundEvent{
		Adapter: "telegram", ExternalChat: "c1", SenderID: "ok", Text: "hi again", EventID: "e1",
	})
	if err != nil || !dedup2 {
		t.Fatalf("expected dedup=true, got dedup=%v err=%v", dedup2, err)
	}
	trace = append(trace, conformanceObs{
		Action: "ReceiveInbound",
		Params: []string{"ok", "e1"},
		State: map[string]any{
			"seenAt":       map[string]int{"e1": 0},
			"eventAccepts": map[string]int{"e1": 1},
		},
	})

	// 4. Enqueue outbound item.
	it, err := cs.EnqueueOutbound(OutboundOpts{ChanID: th.ID, Text: "reply"})
	if err != nil {
		t.Fatal(err)
	}
	if err := cs.Update(func(d *ChannelsData, _ float64) error {
		for _, cur := range d.Outbox {
			if cur.ID == it.ID {
				cur.MaxAttempts = 2
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	trace = append(trace, conformanceObs{
		Action: "Enqueue",
		Params: []string{"o1"},
		State: map[string]any{
			"status":     outboxStatusMap("pending"),
			"attempts":   map[string]int{"o1": 0},
			"claimSeq":   map[string]int{"o1": 0},
			"claimOwner": map[string]string{"o1": "none"},
		},
	})

	// 5. w1 (dead PID stand-in) claims -> seq=1.
	c1, err := cs.ClaimNextOutbound("telegram", 9999999, 60)
	if err != nil || c1 == nil || c1.ClaimSeq != 1 {
		t.Fatalf("claim w1 failed: %+v err=%v", c1, err)
	}
	trace = append(trace, conformanceObs{
		Action: "ClaimNext",
		Params: []string{"w1", "o1"},
		State: map[string]any{
			"status":     outboxStatusMap("pending"),
			"claimSeq":   map[string]int{"o1": 1},
			"claimOwner": map[string]string{"o1": "w1"},
		},
	})

	// 6. w1 crashes (PID 9999999 is not running).
	trace = append(trace, conformanceObs{
		Action: "WorkerCrash",
		Params: []string{"w1"},
		State: map[string]any{
			"workerAlive": map[string]bool{"w1": false, "w2": true},
		},
	})

	// 7. w2 (live process) reclaims -> seq=2.
	c2, err := cs.ClaimNextOutbound("telegram", os.Getpid(), 60)
	if err != nil || c2 == nil || c2.ClaimSeq != 2 {
		t.Fatalf("claim w2 failed: %+v err=%v", c2, err)
	}
	trace = append(trace, conformanceObs{
		Action: "ClaimNext",
		Params: []string{"w2", "o1"},
		State: map[string]any{
			"status":     outboxStatusMap("pending"),
			"claimSeq":   map[string]int{"o1": 2},
			"claimOwner": map[string]string{"o1": "w2"},
		},
	})

	// 8. Zombie w1 attempts stale NackFenced(seq=1) -> refused, live claim intact.
	if _, err := cs.NackOutboundFenced(it.ID, c1.ClaimSeq, "stale", 2); !isCode(err, term.CodeGuard) {
		t.Fatalf("expected CodeGuard for stale nack, got %v", err)
	}
	trace = append(trace, conformanceObs{
		Action: "NackFenced",
		State: map[string]any{
			"status":        outboxStatusMap("pending"),
			"attempts":      map[string]int{"o1": 0},
			"claimSeq":      map[string]int{"o1": 2},
			"claimOwner":    map[string]string{"o1": "w2"},
			"staleRejected": true,
		},
	})

	// 9. w2 legitimately acks with seq=2 -> "sent".
	acked, err := cs.AckOutboundFenced(it.ID, c2.ClaimSeq)
	if err != nil || acked.Status != "sent" {
		t.Fatalf("ack w2 failed: %+v err=%v", acked, err)
	}
	trace = append(trace, conformanceObs{
		Action: "AckFenced",
		State: map[string]any{
			"status":     outboxStatusMap("sent"),
			"claimSeq":   map[string]int{"o1": 2},
			"claimOwner": map[string]string{"o1": "none"},
		},
	})

	// 10. Advance clock past DedupTTL (24h+1s) and re-accept same event_id.
	clk.Sleep(seenEventTTL + 1)
	trace = append(trace, conformanceObs{
		Action: "AdvanceTime",
		State:  map[string]any{"now": 1},
	})
	trace = append(trace, conformanceObs{
		Action: "AdvanceTime",
		State: map[string]any{
			"now":    2,
			"seenAt": map[string]int{"e1": -1},
		},
	})
	_, _, dedup3, err := cs.ReceiveInbound(InboundEvent{
		Adapter: "telegram", ExternalChat: "c1", SenderID: "ok", Text: "after ttl", EventID: "e1",
	})
	if err != nil || dedup3 {
		t.Fatalf("expected re-delivery accepted after TTL, got dedup=%v err=%v", dedup3, err)
	}
	trace = append(trace, conformanceObs{
		Action: "ReceiveInbound",
		Params: []string{"ok", "e1"},
		State: map[string]any{
			"seenAt":       map[string]int{"e1": 2},
			"eventAccepts": map[string]int{"e1": 2},
		},
	})

	runChannelEverystateConform(t, "sent_and_zombie", trace)
}

func TestFormalChannelConformanceDeadLetter(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	clk := &termtest.Clock{T: 5000}
	cs := NewChannelStore(root, clk)
	if err := cs.SetRoute(ChannelRoute{
		Adapter:      "telegram",
		TargetScope:  "supervisor",
		AllowedUsers: []string{"ok"},
	}); err != nil {
		t.Fatal(err)
	}
	th, _, _, err := cs.ReceiveInbound(InboundEvent{
		Adapter: "telegram", ExternalChat: "c1", SenderID: "ok", Text: "hi", EventID: "e1",
	})
	if err != nil {
		t.Fatal(err)
	}
	it, err := cs.EnqueueOutbound(OutboundOpts{ChanID: th.ID, Text: "fail twice"})
	if err != nil {
		t.Fatal(err)
	}
	if err := cs.Update(func(d *ChannelsData, _ float64) error {
		for _, cur := range d.Outbox {
			if cur.ID == it.ID {
				cur.MaxAttempts = 2
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	c1, err := cs.ClaimNextOutbound("telegram", os.Getpid(), 60)
	if err != nil || c1 == nil || c1.ClaimSeq != 1 {
		t.Fatalf("claim 1 failed: %+v err=%v", c1, err)
	}
	n1, err := cs.NackOutboundFenced(it.ID, c1.ClaimSeq, "err1", 1)
	if err != nil || n1.Status != "pending" || n1.Attempts != 1 {
		t.Fatalf("nack 1 failed: %+v err=%v", n1, err)
	}
	clk.Sleep(10)
	c2, err := cs.ClaimNextOutbound("telegram", os.Getpid(), 60)
	if err != nil || c2 == nil || c2.ClaimSeq != 2 {
		t.Fatalf("claim 2 failed: %+v err=%v", c2, err)
	}
	n2, err := cs.NackOutboundFenced(it.ID, c2.ClaimSeq, "err2", 1)
	if err != nil || n2.Status != "dead" || n2.Attempts != 2 {
		t.Fatalf("nack 2 failed: %+v err=%v", n2, err)
	}

	trace := []conformanceObs{
		{
			State: map[string]any{
				"now":        0,
				"status":     outboxStatusMap("none"),
				"attempts":   map[string]int{"o1": 0},
				"claimSeq":   map[string]int{"o1": 0},
				"claimOwner": map[string]string{"o1": "none"},
			},
		},
		{
			Action: "ReceiveInbound",
			Params: []string{"ok", "e1"},
			State:  map[string]any{"eventAccepts": map[string]int{"e1": 1}},
		},
		{
			Action: "Enqueue",
			Params: []string{"o1"},
			State:  map[string]any{"status": outboxStatusMap("pending"), "attempts": map[string]int{"o1": 0}},
		},
		{
			Action: "ClaimNext",
			Params: []string{"w1", "o1"},
			State:  map[string]any{"claimSeq": map[string]int{"o1": 1}, "claimOwner": map[string]string{"o1": "w1"}},
		},
		{
			Action: "NackFenced",
			State:  map[string]any{"status": outboxStatusMap("pending"), "attempts": map[string]int{"o1": 1}, "claimOwner": map[string]string{"o1": "none"}},
		},
		{
			Action: "AdvanceTime",
			State:  map[string]any{"now": 1},
		},
		{
			Action: "ClaimNext",
			Params: []string{"w1", "o1"},
			State:  map[string]any{"claimSeq": map[string]int{"o1": 2}, "claimOwner": map[string]string{"o1": "w1"}},
		},
		{
			Action: "NackFenced",
			State:  map[string]any{"status": outboxStatusMap("dead"), "attempts": map[string]int{"o1": 2}, "claimOwner": map[string]string{"o1": "none"}},
		},
	}

	runChannelEverystateConform(t, "dead_letter", trace)
}
