package channel

import (
	"bufio"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/samhvw8/termctl/internal/harness"
	"github.com/samhvw8/termctl/internal/term"
	"github.com/samhvw8/termctl/internal/termtest"
)

func TestBridgeHelperProcess(t *testing.T) {
	if os.Getenv("GO_WANT_CHANNEL_HELPER") != "1" {
		return
	}
	runTestSubprocessLoop(os.Getenv("CHANNEL_HELPER_MODE"))
	os.Exit(0)
}

func runTestSubprocessLoop(mode string) {
	sc := NewScanner(os.Stdin)
	_ = EncodeFrame(os.Stdout, Frame{Type: "ready", Adapter: "mock"})
	if mode == "inbound" {
		_ = EncodeFrame(os.Stdout, Frame{
			Type:     "inbound",
			Adapter:  "mock",
			Channel:  "c-1",
			Thread:   "t-1",
			UserID:   "u-1",
			UserName: "Sam",
			Text:     "hi from plugin",
			EventID:  "ev-sub-1",
		})
	}
	attempts := 0
	for sc.Scan() {
		var f Frame
		if err := json.Unmarshal(sc.Bytes(), &f); err != nil {
			continue
		}
		switch f.Type {
		case "http":
			_ = EncodeFrame(os.Stdout, Frame{
				Type:     "inbound",
				Adapter:  "mock",
				Channel:  "c-wh",
				UserID:   "u-1",
				UserName: "Webhook",
				Text:     "hook:" + f.Body,
				EventID:  "wh-" + f.ID,
			})
			_ = EncodeFrame(os.Stdout, Frame{
				Type:   "http_res",
				ID:     f.ID,
				Status: 202,
				Body:   `{"queued":true}`,
			})
		case "send":
			attempts++
			if mode == "nack-once" && attempts == 1 {
				_ = EncodeFrame(os.Stdout, Frame{
					Type:       "nack",
					OutboxID:   f.OutboxID,
					Error:      "transient 429",
					RetryAfter: 0.05,
				})
				continue
			}
			_ = EncodeFrame(os.Stdout, Frame{
				Type:     "ack",
				OutboxID: f.OutboxID,
			})
			if logPath := os.Getenv("MOCK_SENT_LOG"); logPath != "" {
				file, err := os.OpenFile(logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
				if err == nil {
					bw := bufio.NewWriter(file)
					_, _ = bw.WriteString(f.OutboxID + ":" + f.Text + "\n")
					_ = bw.Flush()
					_ = file.Close()
				}
			}
		}
	}
}

func TestConfigLoadAndDropinDiscovery(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	plugDir := filepath.Join(dir, "channels")
	if err := os.MkdirAll(plugDir, 0o755); err != nil {
		t.Fatal(err)
	}
	// Create executable TS drop-in plugin.
	tsPlug := filepath.Join(plugDir, "chan-lark.ts")
	if err := os.WriteFile(tsPlug, []byte("#!/usr/bin/env bun\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	cfgPath := filepath.Join(dir, "channels.toml")
	if err := os.WriteFile(cfgPath, []byte(`
default_target = "supervisor"
flush_interval = "500ms"

[[plugins]]
name = "telegram"
command = ["termctl-chan-telegram"]
allowed_users = ["123"]
`), 0o644); err != nil {
		t.Fatal(err)
	}

	cfg, err := LoadConfig(cfgPath)
	if err != nil {
		t.Fatalf("LoadConfig failed: %v", err)
	}
	if cfg.DefaultTarget != "supervisor" || len(cfg.Plugins) != 2 {
		t.Fatalf("unexpected config: %+v", cfg)
	}
	if cfg.Plugins[1].Name != "lark" || cfg.Plugins[1].Command[0] != "bun" {
		t.Fatalf("expected bun auto-discovered plugin, got %+v", cfg.Plugins[1])
	}
}

func TestBridgeSubprocessInboundWebhookAndOutboundRetry(t *testing.T) {
	t.Parallel()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(t.TempDir(), "state")
	sentLog := filepath.Join(t.TempDir(), "sent.log")
	p := termtest.MakePane(1, "supervisor", "claude", "/repo/demo", "claude")
	b := termtest.New([]*term.Pane{p}, p)
	cp := harness.NewControlPlane(root, "", harness.RealClock{})
	cp.Factory = func(string, map[string]string) (term.Backend, error) { return b, nil }

	cfg := &Config{
		DefaultTarget: p.ID,
		FlushInterval: "100ms",
		Plugins: []PluginConfig{
			{
				Name:         "mock",
				Command:      []string{exe, "-test.run=TestBridgeHelperProcess"},
				Webhook:      true,
				AllowedUsers: []string{"u-1"},
				Env: map[string]string{
					"GO_WANT_CHANNEL_HELPER": "1",
					"CHANNEL_HELPER_MODE":    "nack-once",
					"MOCK_SENT_LOG":          sentLog,
				},
			},
		},
	}

	bridge := NewBridge(cp, cfg, t.Logf)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- bridge.Run(ctx) }()

	// Wait for webhook handler to come online.
	var whResp HTTPWebhookResponse
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		whResp, err = bridge.HandleWebhook(ctx, "mock", HTTPWebhookRequest{
			Method: "POST",
			Path:   "/hooks/mock",
			Body:   "run tests",
		})
		if err == nil {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if err != nil || whResp.Status != 202 {
		t.Fatalf("HandleWebhook failed: resp=%+v err=%v", whResp, err)
	}

	// Verify inbound message queued & flushed to supervisor pane with chan: tag.
	deadline = time.Now().Add(5 * time.Second)
	var chanID string
	for time.Now().Before(deadline) {
		if strings.Contains(strings.Join(b.Texts(p.ID), "\n"), "hook:run tests") {
			ths, _ := cp.Channels().ListThreads("mock")
			if len(ths) > 0 {
				chanID = ths[0].ID
				break
			}
		}
		time.Sleep(40 * time.Millisecond)
	}
	if chanID == "" {
		t.Fatalf("inbound webhook message did not reach pane: texts=%v", b.Texts(p.ID))
	}

	// Enqueue outbound reply -> helper nacks once, retries, then acks.
	out, err := cp.Channels().EnqueueOutbound(harness.OutboundOpts{
		ChanID: chanID,
		Text:   "all tests green",
		From:   "supervisor",
	})
	if err != nil {
		t.Fatal(err)
	}
	bridge.WakeOutbound()

	deadline = time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		items, _ := cp.Channels().ListOutbox("mock", "sent")
		if len(items) == 1 && items[0].ID == out.ID {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	items, _ := cp.Channels().ListOutbox("mock", "sent")
	if len(items) != 1 || items[0].Attempts < 1 {
		t.Fatalf("expected sent outbox after 1 retry, got %+v", items)
	}
	rawSent, err := os.ReadFile(sentLog)
	if err != nil || !strings.Contains(string(rawSent), "all tests green") {
		t.Fatalf("expected plugin sent log, got %q err=%v", string(rawSent), err)
	}

	cancel()
	<-done
}

type noopWriteCloser struct{ count int }

func (n *noopWriteCloser) Write(p []byte) (int, error) {
	n.count++
	return len(p), nil
}
func (n *noopWriteCloser) Close() error { return nil }

func TestBridgeInFlightFIFOAndDuplicateDispatchRefusal(t *testing.T) {
	t.Parallel()
	root := filepath.Join(t.TempDir(), "state")
	clk := &termtest.Clock{T: 1000}
	cp := harness.NewControlPlane(root, "", clk)
	cs := cp.Channels()
	if err := cs.SetRoute(harness.ChannelRoute{
		Adapter:      "mock",
		TargetScope:  "supervisor",
		AllowedUsers: []string{"u-1"},
	}); err != nil {
		t.Fatal(err)
	}
	th, _, _, err := cs.ReceiveInbound(harness.InboundEvent{
		Adapter: "mock", ExternalChat: "c-1", SenderID: "u-1", Text: "hi", EventID: "e-fifo",
	})
	if err != nil {
		t.Fatal(err)
	}
	it, err := cs.EnqueueOutbound(harness.OutboundOpts{ChanID: th.ID, Text: "reply"})
	if err != nil {
		t.Fatal(err)
	}

	sink := &noopWriteCloser{}
	proc := &pluginProc{cfg: PluginConfig{Name: "mock"}, stdin: sink, inFlight: map[string][]uint64{}}
	bridge := NewBridge(cp, &Config{}, t.Logf)

	// First claim (seq=1) dispatches to proc.
	c1, err := cs.ClaimNextOutbound("mock", os.Getpid(), 10)
	if err != nil || c1 == nil || c1.ClaimSeq != 1 {
		t.Fatalf("claim 1 failed: %+v err=%v", c1, err)
	}
	if ok := bridge.dispatchItem(proc, cs, c1); !ok || sink.count != 1 {
		t.Fatalf("expected initial dispatch ok with sink.count=1, got ok=%v count=%d", ok, sink.count)
	}

	// Lease expires while proc still has attempt 1 in flight.
	// Another worker (or reclaim) gets seq=2, and dispatchReadyOutbound on the same proc
	// must skip the already-in-flight ID (zero duplicate send, ClaimSeq untouched).
	clk.Sleep(20)
	bridge.mu.Lock()
	bridge.procs["mock"] = proc
	bridge.mu.Unlock()
	bridge.dispatchReadyOutbound()
	if sink.count != 1 {
		t.Fatalf("expected duplicate dispatch skipped while in-flight, sink.count=%d", sink.count)
	}

	// Simulate an external reclaim winning seq=2.
	c2, err := cs.ClaimNextOutbound("mock", os.Getpid()+1, 60)
	if err != nil || c2 == nil || c2.ClaimSeq != 2 {
		t.Fatalf("reclaim seq=2 failed: %+v err=%v", c2, err)
	}
	// Direct duplicate dispatch attempt on proc must also be refused without overwriting seq=1.
	if ok := bridge.dispatchItem(proc, cs, c2); ok || sink.count != 1 {
		t.Fatalf("expected duplicate dispatchItem refused, got ok=%v count=%d", ok, sink.count)
	}

	// Delayed nack from proc for attempt 1 pops seq=1 (NOT seq=2!) and is safely rejected.
	bridge.handlePluginFrame(proc, Frame{Type: "nack", OutboxID: it.ID, Error: "late attempt 1", RetryAfter: 5})
	items, err := cs.ListOutbox("mock", "")
	if err != nil || len(items) != 1 {
		t.Fatalf("list outbox failed: %+v err=%v", items, err)
	}
	got := items[0]
	if got.Status != "pending" || got.ClaimSeq != 2 || got.ClaimPid != os.Getpid()+1 || got.Attempts != 0 {
		t.Fatalf("delayed attempt-1 nack corrupted attempt-2 claim: %+v", got)
	}

	// Unsolicited ack without an in-flight entry pops 0 and is refused with CodeGuard.
	bridge.handlePluginFrame(proc, Frame{Type: "ack", OutboxID: it.ID})
	items, err = cs.ListOutbox("mock", "")
	if err != nil || len(items) != 1 || items[0].Status != "pending" || items[0].ClaimSeq != 2 {
		t.Fatalf("unsolicited ack mutated active claim: %+v err=%v", items, err)
	}
}
