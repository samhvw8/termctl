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

func snapshotOutboxFromStore(t *testing.T, cs *ChannelStore, itemID string, pidToWorker map[int]string) map[string]any {
	t.Helper()
	items, err := cs.ListOutbox("telegram", "")
	if err != nil {
		t.Fatalf("ListOutbox failed: %v", err)
	}
	if itemID == "" || len(items) == 0 {
		return map[string]any{
			"status":     map[string]string{"o1": "none"},
			"attempts":   map[string]int{"o1": 0},
			"claimSeq":   map[string]int{"o1": 0},
			"claimOwner": map[string]string{"o1": "none"},
		}
	}
	var got *OutboxItem
	for _, it := range items {
		if it.ID == itemID {
			got = it
			break
		}
	}
	if got == nil {
		t.Fatalf("outbox item %s missing from ListOutbox", itemID)
	}
	owner := "none"
	if got.ClaimedAt != 0 && got.ClaimPid != 0 {
		mapped, ok := pidToWorker[got.ClaimPid]
		if !ok {
			t.Fatalf("unexpected claim_pid %d in outbox snapshot", got.ClaimPid)
		}
		owner = mapped
	}
	return map[string]any{
		"status":     map[string]string{"o1": got.Status},
		"attempts":   map[string]int{"o1": got.Attempts},
		"claimSeq":   map[string]uint64{"o1": got.ClaimSeq},
		"claimOwner": map[string]string{"o1": owner},
	}
}

func snapshotSeenAtFromStore(t *testing.T, cs *ChannelStore, evKey string, tsMap map[float64]int) map[string]int {
	t.Helper()
	d, err := cs.Read()
	if err != nil {
		t.Fatalf("Read failed: %v", err)
	}
	ts, ok := d.SeenEvents[evKey]
	if !ok {
		return map[string]int{"e1": -1}
	}
	absTS, mapped := tsMap[ts]
	if !mapped {
		t.Fatalf("unmapped SeenEvents timestamp %v", ts)
	}
	return map[string]int{"e1": absTS}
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

	w1PID := deadTestPID(t)
	w2PID := os.Getpid()
	pidToWorker := map[int]string{
		w1PID: "w1",
		w2PID: "w2",
	}
	tsMap := map[float64]int{
		1000:                   0,
		1000 + seenEventTTL + 1: 2,
	}
	evKey := "telegram:e1"
	accepts := 0

	var trace []conformanceObs
	initState := snapshotOutboxFromStore(t, cs, "", pidToWorker)
	initState["now"] = 0
	initState["seenAt"] = snapshotSeenAtFromStore(t, cs, evKey, tsMap)
	trace = append(trace, conformanceObs{State: initState})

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
			"seenAt":        snapshotSeenAtFromStore(t, cs, evKey, tsMap),
		},
	})

	// 2. Authorized sender accepted.
	th, _, dedup, err := cs.ReceiveInbound(InboundEvent{
		Adapter: "telegram", ExternalChat: "c1", SenderID: "ok", Text: "hi", EventID: "e1",
	})
	if err != nil || dedup {
		t.Fatalf("inbound failed: dedup=%v err=%v", dedup, err)
	}
	accepts++
	trace = append(trace, conformanceObs{
		Action: "ReceiveInbound",
		Params: []string{"ok", "e1"},
		State: map[string]any{
			"seenAt":       snapshotSeenAtFromStore(t, cs, evKey, tsMap),
			"eventAccepts": map[string]int{"e1": accepts},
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
			"seenAt":       snapshotSeenAtFromStore(t, cs, evKey, tsMap),
			"eventAccepts": map[string]int{"e1": accepts},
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
		State:  snapshotOutboxFromStore(t, cs, it.ID, pidToWorker),
	})

	// 5. w1 (verified-dead child PID) claims -> seq read from real returned item.
	c1, err := cs.ClaimNextOutbound("telegram", w1PID, 60)
	if err != nil || c1 == nil || c1.ClaimSeq != 1 {
		t.Fatalf("claim w1 failed: %+v err=%v", c1, err)
	}
	trace = append(trace, conformanceObs{
		Action: "ClaimNext",
		Params: []string{"w1", "o1"},
		State:  snapshotOutboxFromStore(t, cs, it.ID, pidToWorker),
	})

	// 6. w1 is dead (confirmed via claimerDead).
	if !claimerDead(w1PID) {
		t.Fatalf("expected w1PID=%d to be dead", w1PID)
	}
	trace = append(trace, conformanceObs{
		Action: "WorkerCrash",
		Params: []string{"w1"},
		State: map[string]any{
			"workerAlive": map[string]bool{"w1": !claimerDead(w1PID), "w2": !claimerDead(w2PID)},
		},
	})

	// 7. w2 (live process) reclaims -> seq read from real store.
	c2, err := cs.ClaimNextOutbound("telegram", w2PID, 60)
	if err != nil || c2 == nil || c2.ClaimSeq <= c1.ClaimSeq {
		t.Fatalf("claim w2 failed: %+v err=%v", c2, err)
	}
	trace = append(trace, conformanceObs{
		Action: "ClaimNext",
		Params: []string{"w2", "o1"},
		State:  snapshotOutboxFromStore(t, cs, it.ID, pidToWorker),
	})

	// 8. Zombie w1 attempts stale NackFenced(c1.ClaimSeq) -> refused, re-read real store.
	if _, err := cs.NackOutboundFenced(it.ID, c1.ClaimSeq, "stale", 2); !isCode(err, term.CodeGuard) {
		t.Fatalf("expected CodeGuard for stale nack, got %v", err)
	}
	afterStaleNack := snapshotOutboxFromStore(t, cs, it.ID, pidToWorker)
	afterStaleNack["staleRejected"] = true
	trace = append(trace, conformanceObs{
		Action: "NackFenced",
		State:  afterStaleNack,
	})

	// 9. w2 legitimately acks with c2.ClaimSeq -> "sent", re-read real store.
	acked, err := cs.AckOutboundFenced(it.ID, c2.ClaimSeq)
	if err != nil || acked.Status != "sent" {
		t.Fatalf("ack w2 failed: %+v err=%v", acked, err)
	}
	trace = append(trace, conformanceObs{
		Action: "AckFenced",
		State:  snapshotOutboxFromStore(t, cs, it.ID, pidToWorker),
	})

	// 10. Advance clock strictly past DedupTTL (24h+1s) and re-accept same event_id.
	clk.Sleep(seenEventTTL + 1)
	trace = append(trace, conformanceObs{
		Action: "AdvanceTime",
		State:  map[string]any{"now": 1},
	})
	_, _, dedup3, err := cs.ReceiveInbound(InboundEvent{
		Adapter: "telegram", ExternalChat: "c1", SenderID: "ok", Text: "after ttl", EventID: "e1",
	})
	if err != nil || dedup3 {
		t.Fatalf("expected re-delivery accepted after TTL, got dedup=%v err=%v", dedup3, err)
	}
	accepts++
	trace = append(trace, conformanceObs{
		Action: "AdvanceTime",
		State:  map[string]any{"now": 2},
	})
	trace = append(trace, conformanceObs{
		Action: "ReceiveInbound",
		Params: []string{"ok", "e1"},
		State: map[string]any{
			"seenAt":       snapshotSeenAtFromStore(t, cs, evKey, tsMap),
			"eventAccepts": map[string]int{"e1": accepts},
		},
	})

	runChannelEverystateConform(t, "sent_and_zombie", trace)
}

func TestFormalChannelConformanceStaleAckRejected(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	clk := &termtest.Clock{T: 2000}
	cs := NewChannelStore(root, clk)
	if err := cs.SetRoute(ChannelRoute{
		Adapter:      "telegram",
		TargetScope:  "supervisor",
		AllowedUsers: []string{"ok"},
	}); err != nil {
		t.Fatal(err)
	}
	w1PID := deadTestPID(t)
	w2PID := os.Getpid()
	pidToWorker := map[int]string{w1PID: "w1", w2PID: "w2"}

	th, _, _, err := cs.ReceiveInbound(InboundEvent{
		Adapter: "telegram", ExternalChat: "c1", SenderID: "ok", Text: "hi", EventID: "e1",
	})
	if err != nil {
		t.Fatal(err)
	}
	it, err := cs.EnqueueOutbound(OutboundOpts{ChanID: th.ID, Text: "reply"})
	if err != nil {
		t.Fatal(err)
	}
	c1, err := cs.ClaimNextOutbound("telegram", w1PID, 60)
	if err != nil || c1 == nil {
		t.Fatalf("claim w1 failed: %+v err=%v", c1, err)
	}
	sAfterC1 := snapshotOutboxFromStore(t, cs, it.ID, pidToWorker)

	c2, err := cs.ClaimNextOutbound("telegram", w2PID, 60)
	if err != nil || c2 == nil {
		t.Fatalf("claim w2 failed: %+v err=%v", c2, err)
	}
	sAfterC2 := snapshotOutboxFromStore(t, cs, it.ID, pidToWorker)

	if _, err := cs.AckOutboundFenced(it.ID, c1.ClaimSeq); !isCode(err, term.CodeGuard) {
		t.Fatalf("expected CodeGuard for stale AckOutboundFenced, got %v", err)
	}
	sAfterStaleAck := snapshotOutboxFromStore(t, cs, it.ID, pidToWorker)
	sAfterStaleAck["staleRejected"] = true

	if _, err := cs.AckOutboundFenced(it.ID, c2.ClaimSeq); err != nil {
		t.Fatalf("ack w2 failed: %v", err)
	}
	sAfterAck := snapshotOutboxFromStore(t, cs, it.ID, pidToWorker)

	trace := []conformanceObs{
		{State: map[string]any{"now": 0, "status": map[string]string{"o1": "none"}, "attempts": map[string]int{"o1": 0}, "claimSeq": map[string]int{"o1": 0}, "claimOwner": map[string]string{"o1": "none"}}},
		{Action: "ReceiveInbound", Params: []string{"ok", "e1"}, State: map[string]any{"eventAccepts": map[string]int{"e1": 1}}},
		{Action: "Enqueue", Params: []string{"o1"}, State: map[string]any{"status": map[string]string{"o1": "pending"}, "attempts": map[string]int{"o1": 0}}},
		{Action: "ClaimNext", Params: []string{"w1", "o1"}, State: sAfterC1},
		{Action: "WorkerCrash", Params: []string{"w1"}, State: map[string]any{"workerAlive": map[string]bool{"w1": false, "w2": true}}},
		{Action: "ClaimNext", Params: []string{"w2", "o1"}, State: sAfterC2},
		{Action: "AckFenced", State: sAfterStaleAck},
		{Action: "AckFenced", State: sAfterAck},
	}

	runChannelEverystateConform(t, "stale_ack_rejected", trace)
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
	pidToWorker := map[int]string{os.Getpid(): "w1"}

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
	sEnq := snapshotOutboxFromStore(t, cs, it.ID, pidToWorker)

	c1, err := cs.ClaimNextOutbound("telegram", os.Getpid(), 60)
	if err != nil || c1 == nil {
		t.Fatalf("claim 1 failed: %+v err=%v", c1, err)
	}
	sC1 := snapshotOutboxFromStore(t, cs, it.ID, pidToWorker)

	n1, err := cs.NackOutboundFenced(it.ID, c1.ClaimSeq, "err1", 1)
	if err != nil || n1.Status != "pending" || n1.Attempts != 1 {
		t.Fatalf("nack 1 failed: %+v err=%v", n1, err)
	}
	sN1 := snapshotOutboxFromStore(t, cs, it.ID, pidToWorker)

	clk.Sleep(10)
	c2, err := cs.ClaimNextOutbound("telegram", os.Getpid(), 60)
	if err != nil || c2 == nil {
		t.Fatalf("claim 2 failed: %+v err=%v", c2, err)
	}
	sC2 := snapshotOutboxFromStore(t, cs, it.ID, pidToWorker)

	n2, err := cs.NackOutboundFenced(it.ID, c2.ClaimSeq, "err2", 1)
	if err != nil || n2.Status != "dead" || n2.Attempts != 2 {
		t.Fatalf("nack 2 failed: %+v err=%v", n2, err)
	}
	sN2 := snapshotOutboxFromStore(t, cs, it.ID, pidToWorker)

	trace := []conformanceObs{
		{State: map[string]any{"now": 0, "status": map[string]string{"o1": "none"}, "attempts": map[string]int{"o1": 0}, "claimSeq": map[string]int{"o1": 0}, "claimOwner": map[string]string{"o1": "none"}}},
		{Action: "ReceiveInbound", Params: []string{"ok", "e1"}, State: map[string]any{"eventAccepts": map[string]int{"e1": 1}}},
		{Action: "Enqueue", Params: []string{"o1"}, State: sEnq},
		{Action: "ClaimNext", Params: []string{"w1", "o1"}, State: sC1},
		{Action: "NackFenced", State: sN1},
		{Action: "AdvanceTime", State: map[string]any{"now": 1}},
		{Action: "ClaimNext", Params: []string{"w1", "o1"}, State: sC2},
		{Action: "NackFenced", State: sN2},
	}

	runChannelEverystateConform(t, "dead_letter", trace)
}
