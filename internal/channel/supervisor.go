package channel

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"

	"github.com/samhvw8/termctl/internal/harness"
	"github.com/samhvw8/termctl/internal/term"
)

const webhookTimeout = 10 * time.Second

type pluginProc struct {
	cfg      PluginConfig
	stdin    io.WriteCloser
	mu       sync.Mutex
	ready    bool
	inFlight map[string][]uint64
}

func (p *pluginProc) hasInFlight(outboxID string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.inFlight[outboxID]) > 0
}

func (p *pluginProc) inFlightIDs() map[string]bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.inFlight) == 0 {
		return nil
	}
	out := make(map[string]bool, len(p.inFlight))
	for id, q := range p.inFlight {
		if len(q) > 0 {
			out[id] = true
		}
	}
	return out
}

func (p *pluginProc) pushInFlight(outboxID string, claimSeq uint64) {
	p.mu.Lock()
	if p.inFlight == nil {
		p.inFlight = map[string][]uint64{}
	}
	p.inFlight[outboxID] = append(p.inFlight[outboxID], claimSeq)
	p.mu.Unlock()
}

func (p *pluginProc) popInFlight(outboxID string) uint64 {
	p.mu.Lock()
	defer p.mu.Unlock()
	q := p.inFlight[outboxID]
	if len(q) == 0 {
		return 0
	}
	seq := q[0]
	if len(q) == 1 {
		delete(p.inFlight, outboxID)
	} else {
		p.inFlight[outboxID] = q[1:]
	}
	return seq
}

func (p *pluginProc) removeLastInFlight(outboxID string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	q := p.inFlight[outboxID]
	if len(q) <= 1 {
		delete(p.inFlight, outboxID)
		return
	}
	p.inFlight[outboxID] = q[:len(q)-1]
}

func (p *pluginProc) send(f Frame) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.stdin == nil {
		return fmt.Errorf("plugin %s stdin closed", p.cfg.Name)
	}
	return EncodeFrame(p.stdin, f)
}

// Bridge supervises configured stdio channel plugins, dispatches outbound replies, forwards HTTP
// webhooks, and flushes queued inbound notices to standalone supervisor panes.
type Bridge struct {
	CP     *harness.ControlPlane
	Config *Config
	Logf   func(string, ...any)

	mu          sync.Mutex
	procs       map[string]*pluginProc
	pendingHTTP map[string]chan HTTPWebhookResponse
	outWake     chan struct{}
	flushWake   chan struct{}
}

// NewBridge creates a Bridge wired to cp and cfg.
func NewBridge(cp *harness.ControlPlane, cfg *Config, logf func(string, ...any)) *Bridge {
	if cfg == nil {
		cfg = &Config{}
	}
	if logf == nil {
		logf = func(string, ...any) {}
	}
	return &Bridge{
		CP:          cp,
		Config:      cfg,
		Logf:        logf,
		procs:       map[string]*pluginProc{},
		pendingHTTP: map[string]chan HTTPWebhookResponse{},
		outWake:     make(chan struct{}, 1),
		flushWake:   make(chan struct{}, 1),
	}
}

// WakeOutbound signals the outbound dispatcher immediately (e.g. after HTTP POST).
func (b *Bridge) WakeOutbound() {
	select {
	case b.outWake <- struct{}{}:
	default:
	}
}

// WakeFlush signals the standalone notice flusher immediately.
func (b *Bridge) WakeFlush() {
	select {
	case b.flushWake <- struct{}{}:
	default:
	}
}

// Run supervises all enabled plugins, dispatches outbox items, and flushes idle panes until ctx cancels.
func (b *Bridge) Run(ctx context.Context) error {
	if err := b.CP.Channels().SyncRoutes(b.Config.DefaultTarget, b.Config.HarnessRoutes()); err != nil {
		return err
	}
	flushEvery, err := b.Config.ParsedFlushInterval()
	if err != nil {
		return err
	}

	var wg sync.WaitGroup
	for _, pc := range b.Config.Plugins {
		if !pc.IsEnabled() {
			continue
		}
		pc := pc
		wg.Add(1)
		go func() {
			defer wg.Done()
			b.supervisePlugin(ctx, pc)
		}()
	}

	wg.Add(1)
	go func() {
		defer wg.Done()
		b.runOutboundLoop(ctx)
	}()

	wg.Add(1)
	go func() {
		defer wg.Done()
		b.runFlushLoop(ctx, flushEvery)
	}()

	<-ctx.Done()
	wg.Wait()
	return nil
}

func (b *Bridge) supervisePlugin(ctx context.Context, pc PluginConfig) {
	backoff := time.Second
	for {
		if ctx.Err() != nil {
			return
		}
		started := time.Now()
		err := b.runPluginOnce(ctx, pc)
		if ctx.Err() != nil {
			return
		}
		if time.Since(started) > 15*time.Second {
			backoff = time.Second
		}
		b.Logf("channel plugin %s exited (%v); restarting in %s", pc.Name, err, backoff)
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
		backoff *= 2
		if backoff > 30*time.Second {
			backoff = 30 * time.Second
		}
	}
}

func (b *Bridge) runPluginOnce(ctx context.Context, pc PluginConfig) error {
	cmdPath := harness.ExpandHome(pc.Command[0])
	cmd := exec.CommandContext(ctx, cmdPath, pc.Command[1:]...)
	if pc.Workdir != "" {
		cmd.Dir = harness.ExpandHome(pc.Workdir)
	}
	cmd.Env = pc.buildEnv(b.CP.Root)

	stdin, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}

	proc := &pluginProc{cfg: pc, stdin: stdin, inFlight: map[string][]uint64{}}
	b.mu.Lock()
	b.procs[pc.Name] = proc
	b.mu.Unlock()
	b.WakeOutbound()

	defer func() {
		_ = stdin.Close()
		b.mu.Lock()
		if b.procs[pc.Name] == proc {
			delete(b.procs, pc.Name)
		}
		b.mu.Unlock()
	}()

	go func() {
		sc := NewScanner(stderr)
		for sc.Scan() {
			b.Logf("[%s stderr] %s", pc.Name, sc.Text())
		}
	}()

	sc := NewScanner(stdout)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var f Frame
		if err := json.Unmarshal([]byte(line), &f); err != nil {
			b.Logf("[%s] malformed frame: %v", pc.Name, err)
			continue
		}
		b.handlePluginFrame(proc, f)
	}
	if serr := sc.Err(); serr != nil && ctx.Err() == nil {
		_ = cmd.Wait()
		return serr
	}
	return cmd.Wait()
}

func (b *Bridge) handlePluginFrame(proc *pluginProc, f Frame) {
	switch f.Type {
	case "ready":
		proc.mu.Lock()
		proc.ready = true
		proc.mu.Unlock()
		b.WakeOutbound()
	case "log":
		b.Logf("[%s] %s", proc.cfg.Name, f.Text)
	case "inbound":
		adapter := proc.cfg.Name
		if strings.TrimSpace(f.Adapter) != "" && f.Adapter == proc.cfg.Name {
			adapter = f.Adapter
		}
		_, dedup, err := b.CP.DeliverInboundChannel(harness.InboundEvent{
			Adapter:        adapter,
			ExternalChat:   f.Channel,
			ExternalThread: f.Thread,
			SenderID:       f.UserID,
			SenderName:     f.UserName,
			Text:           f.Text,
			EventID:        f.EventID,
			Meta:           f.Meta,
			Policy:         proc.cfg.Policy(),
		})
		if err != nil {
			b.Logf("[%s] inbound delivery failed: %v", proc.cfg.Name, err)
		} else if !dedup {
			b.WakeFlush()
		}
	case "ack":
		seq := proc.popInFlight(f.OutboxID)
		if _, err := b.CP.Channels().AckOutboundFenced(f.OutboxID, seq); err != nil {
			b.Logf("[%s] ack %s failed: %v", proc.cfg.Name, f.OutboxID, err)
		}
		b.WakeOutbound()
	case "nack":
		seq := proc.popInFlight(f.OutboxID)
		if _, err := b.CP.Channels().NackOutboundFenced(f.OutboxID, seq, f.Error, f.RetryAfter); err != nil {
			b.Logf("[%s] nack %s failed: %v", proc.cfg.Name, f.OutboxID, err)
		}
	case "http_res":
		b.mu.Lock()
		ch := b.pendingHTTP[f.ID]
		delete(b.pendingHTTP, f.ID)
		b.mu.Unlock()
		if ch != nil {
			status := f.Status
			if status == 0 {
				status = http.StatusOK
			}
			ch <- HTTPWebhookResponse{Status: status, Headers: f.Headers, Body: f.Body}
		}
	}
}

func (b *Bridge) runOutboundLoop(ctx context.Context) {
	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()
	for {
		b.dispatchReadyOutbound()
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		case <-b.outWake:
		}
	}
}

func (b *Bridge) dispatchItem(p *pluginProc, store *harness.ChannelStore, it *harness.OutboxItem) bool {
	if p.hasInFlight(it.ID) {
		b.Logf("[%s] skipping duplicate in-flight dispatch for %s (claim_seq=%d)", p.cfg.Name, it.ID, it.ClaimSeq)
		return false
	}
	p.pushInFlight(it.ID, it.ClaimSeq)
	err := p.send(Frame{
		Type:     "send",
		OutboxID: it.ID,
		Adapter:  it.Adapter,
		Channel:  it.ExternalChat,
		Thread:   it.ExternalThread,
		Text:     it.Text,
		ReplyTo:  it.ReplyTo,
		Meta:     it.Meta,
	})
	if err != nil {
		p.removeLastInFlight(it.ID)
		_, _ = store.NackOutboundFenced(it.ID, it.ClaimSeq, err.Error(), 2)
		return false
	}
	return true
}

func (b *Bridge) dispatchReadyOutbound() {
	b.mu.Lock()
	procs := make([]*pluginProc, 0, len(b.procs))
	for _, p := range b.procs {
		procs = append(procs, p)
	}
	b.mu.Unlock()

	pid := os.Getpid()
	store := b.CP.Channels()
	for _, p := range procs {
		for {
			it, err := store.ClaimNextOutboundExcluding(p.cfg.Name, pid, 120, p.inFlightIDs())
			if err != nil {
				b.Logf("[%s] claim outbox error: %v", p.cfg.Name, err)
				break
			}
			if it == nil {
				break
			}
			if !b.dispatchItem(p, store, it) {
				break
			}
		}
	}
}

func (b *Bridge) runFlushLoop(ctx context.Context, interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		_, _ = b.CP.FlushPendingChannelNotices()
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		case <-b.flushWake:
		}
	}
}

// HandleWebhook forwards an HTTP webhook payload to the named plugin and awaits its http_res frame.
func (b *Bridge) HandleWebhook(ctx context.Context, adapter string, req HTTPWebhookRequest) (HTTPWebhookResponse, error) {
	b.mu.Lock()
	proc := b.procs[adapter]
	if proc == nil || !proc.cfg.Webhook {
		b.mu.Unlock()
		return HTTPWebhookResponse{}, fmt.Errorf("%w: %s", ErrNoWebhookPlugin, adapter)
	}
	reqID := randomReqID()
	ch := make(chan HTTPWebhookResponse, 1)
	b.pendingHTTP[reqID] = ch
	b.mu.Unlock()

	cleanup := func() {
		b.mu.Lock()
		delete(b.pendingHTTP, reqID)
		b.mu.Unlock()
	}

	if err := proc.send(Frame{
		Type:    "http",
		ID:      reqID,
		Adapter: adapter,
		Method:  req.Method,
		Path:    req.Path,
		Query:   req.Query,
		Headers: req.Headers,
		Body:    req.Body,
	}); err != nil {
		cleanup()
		return HTTPWebhookResponse{}, err
	}

	timer := time.NewTimer(webhookTimeout)
	defer timer.Stop()
	select {
	case resp := <-ch:
		return resp, nil
	case <-timer.C:
		cleanup()
		return HTTPWebhookResponse{}, term.Errf(term.CodeTimeout, "webhook plugin %s timed out", adapter)
	case <-ctx.Done():
		cleanup()
		return HTTPWebhookResponse{}, ctx.Err()
	}
}

func randomReqID() string {
	var raw [6]byte
	_, _ = rand.Read(raw[:])
	return "wh-" + hex.EncodeToString(raw[:])
}
