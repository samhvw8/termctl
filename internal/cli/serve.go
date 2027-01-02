package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/samhvw8/termctl/internal/channel"
	"github.com/samhvw8/termctl/internal/harness"
	"github.com/samhvw8/termctl/internal/term"
	"github.com/samhvw8/termctl/internal/web"
)

const serveUsage = `usage: harness-ops serve [ensure|status|stop] [options]

  serve [options]         run the local HTTP/SSE server in the foreground
  serve ensure [options]  reuse a healthy loopback server, or start one in the background
  serve status [--json]   show whether the loopback server is running
  serve stop [--json]     stop the recorded loopback server

options:
  --listen ADDR           listen address (default 127.0.0.1:7509)
  --token T               bearer token (or TERMCTL_WEB_TOKEN; auto-generated on ensure)
  --trust-proxy-header H  trusted reverse-proxy auth header (foreground mode)
  --require-auth          require auth even on loopback
  --project DIR           default project filter
  --channels-config PATH  channel bridge config file
  --allow-live-backends   allow live desktop backends with an isolated TERMCTL_STATE_DIR
  --json                  JSON output for ensure/status/stop`

const defaultServeListen = "127.0.0.1:7509"

type bridgeWebhookAdapter struct {
	b *channel.Bridge
}

func (a bridgeWebhookAdapter) HandleWebhook(ctx context.Context, adapter string, req web.WebhookRequest) (web.WebhookResponse, error) {
	resp, err := a.b.HandleWebhook(ctx, adapter, channel.HTTPWebhookRequest{
		Method:  req.Method,
		Path:    req.Path,
		Query:   req.Query,
		Headers: req.Headers,
		Body:    req.Body,
	})
	if err != nil {
		if errors.Is(err, channel.ErrNoWebhookPlugin) {
			return web.WebhookResponse{}, web.ErrUnknownWebhook
		}
		return web.WebhookResponse{}, err
	}
	return web.WebhookResponse{
		Status:  resp.Status,
		Headers: resp.Headers,
		Body:    resp.Body,
	}, nil
}

func (a *App) serveCmd(rest []string, o *Options) error {
	if len(rest) > 0 {
		switch rest[0] {
		case "-h", "--help", "help":
			fmt.Fprintln(a.Out, serveUsage)
			return nil
		case "ensure":
			return a.serveEnsureCmd(rest[1:], o)
		case "status":
			return a.serveStatusCmd(rest[1:], o)
		case "stop":
			return a.serveStopCmd(rest[1:], o)
		}
	}
	for _, arg := range rest {
		if arg == "-h" || arg == "--help" || arg == "help" {
			fmt.Fprintln(a.Out, serveUsage)
			return nil
		}
	}
	p, err := parseArgs(rest, []string{"--require-auth", "--allow-live-backends", "--daemon-child"}, []string{"--listen", "--token", "--trust-proxy-header", "--project", "--channels-config"}, -1)
	if err != nil {
		return err
	}
	if err := applyOptions(p, o); err != nil {
		return err
	}
	listen := p.vals["--listen"]
	if listen == "" {
		listen = defaultServeListen
	}
	token := p.vals["--token"]
	if token == "" {
		token = os.Getenv("TERMCTL_WEB_TOKEN")
	}
	project := ""
	if p.vals["--project"] != "" {
		project = cwdOr(p.vals["--project"])
	}
	cp := a.controlPlaneWithLive(o, p.bools["--allow-live-backends"])
	if err := cp.ValidateIsolation(); err != nil {
		return err
	}

	chCfgPath := p.vals["--channels-config"]
	chCfg, err := channel.LoadConfig(chCfgPath)
	if err != nil {
		return err
	}
	var wh web.WebhookForwarder
	var wakeFn func()
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	if len(chCfg.Plugins) > 0 || len(chCfg.Routes) > 0 || chCfg.DefaultTarget != "" || chCfgPath != "" {
		bridge := channel.NewBridge(cp, chCfg, func(format string, args ...any) {
			fmt.Fprintf(a.Err, "bridge: "+format+"\n", args...)
		})
		wh = bridgeWebhookAdapter{b: bridge}
		wakeFn = bridge.WakeOutbound
		go func() {
			if berr := bridge.Run(ctx); berr != nil {
				fmt.Fprintf(a.Err, "bridge: %v\n", berr)
			}
		}()
	}

	srv, err := web.NewServer(web.Config{
		Listen:           listen,
		Token:            token,
		TrustProxyHeader: p.vals["--trust-proxy-header"],
		RequireAuth:      p.bools["--require-auth"],
		Project:          project,
		Webhook:            wh,
		OnOutboundWake:     wakeFn,
		AutoGCInterval:     harness.DefaultAutoGCInterval,
		LiveGCInterval:     harness.DefaultLiveGCInterval,
		GCArchiveAfterFunc: a.gcArchiveAfter,
		GCPurgeAfterFunc:   a.gcPurgeAfter,
	}, cp)
	if err != nil {
		return err
	}
	isLoopback := web.IsLoopbackListen(listen)
	pid := os.Getpid()
	if isLoopback {
		defer web.RemoveServeInfoIfPID(cp.Root, pid)
	}
	return srv.ListenAndServe(ctx, func(addr string) {
		if isLoopback {
			_ = web.WriteServeInfo(cp.Root, web.ServeInfo{
				PID:       pid,
				Addr:      addr,
				URL:       "http://" + addr,
				Token:     token,
				StartedAt: time.Now().Unix(),
				Version:   Version,
			})
		}
		fmt.Fprintf(a.Out, "listening on http://%s\n", addr)
	})
}

func serveVersionMatches(runningVer, cliVer string) bool {
	if cliVer == "" || cliVer == "dev" {
		return true
	}
	return runningVer == cliVer
}

func stopServeProcess(root string, info *web.ServeInfo) bool {
	if info == nil {
		return false
	}
	wasRunning := harness.ProcessAlive(info.PID)
	if wasRunning {
		if proc, perr := os.FindProcess(info.PID); perr == nil {
			_ = proc.Signal(syscall.SIGTERM)
		}
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) && harness.ProcessAlive(info.PID) {
			time.Sleep(40 * time.Millisecond)
		}
		if harness.ProcessAlive(info.PID) {
			if proc, perr := os.FindProcess(info.PID); perr == nil {
				_ = proc.Signal(syscall.SIGKILL)
			}
			time.Sleep(80 * time.Millisecond)
		}
	}
	web.RemoveServeInfoIfPID(root, info.PID)
	return wasRunning
}

func (a *App) serveEnsureCmd(rest []string, o *Options) error {
	p, err := parseArgs(rest, []string{"--allow-live-backends", "--json"}, []string{"--listen", "--token", "--project"}, 0)
	if err != nil {
		return err
	}
	if err := applyOptions(p, o); err != nil {
		return err
	}
	wantJSON := p.bools["--json"]
	root := harness.DefaultRoot()

	// Fast path: healthy singleton already running on the matching version.
	if info, rerr := web.ReadServeInfo(root); rerr == nil && serveVersionMatches(info.Version, Version) && web.CheckHealth(info, 400*time.Millisecond) {
		return writeServeInfoOut(a, info, wantJSON)
	}

	// Acquire exclusive lock so concurrent Herdr reloads / calls start only one server.
	if err := os.MkdirAll(root, 0o700); err != nil {
		return term.BackendErr("serve ensure: %v", err)
	}
	lockPath := filepath.Join(root, "serve.lock")
	lockFile, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return term.BackendErr("serve ensure lock: %v", err)
	}
	defer lockFile.Close()
	if err := syscall.Flock(int(lockFile.Fd()), syscall.LOCK_EX); err != nil {
		return term.BackendErr("serve ensure flock: %v", err)
	}
	defer func() { _ = syscall.Flock(int(lockFile.Fd()), syscall.LOCK_UN) }()

	// Re-check under lock; restart cleanly if an older binary version is still serving.
	var inheritedListen, inheritedToken string
	if info, rerr := web.ReadServeInfo(root); rerr == nil && web.CheckHealth(info, 400*time.Millisecond) {
		if serveVersionMatches(info.Version, Version) {
			return writeServeInfoOut(a, info, wantJSON)
		}
		inheritedListen = info.Addr
		inheritedToken = info.Token
		stopServeProcess(root, info)
	}

	explicitListen := p.vals["--listen"]
	listen := explicitListen
	if listen == "" && inheritedListen != "" && web.IsLoopbackListen(inheritedListen) {
		if ln, lerr := net.Listen("tcp", inheritedListen); lerr == nil {
			_ = ln.Close()
			listen = inheritedListen
		}
	}
	if listen == "" {
		listen = defaultServeListen
		if ln, lerr := net.Listen("tcp", listen); lerr != nil {
			// Default port taken by another process; pick an ephemeral loopback port instead.
			listen = "127.0.0.1:0"
		} else {
			_ = ln.Close()
		}
	}
	if !web.IsLoopbackListen(listen) {
		return term.UsageErr("serve ensure: only loopback --listen addresses are allowed (got %q)", listen)
	}

	token := p.vals["--token"]
	if token == "" {
		token = os.Getenv("TERMCTL_WEB_TOKEN")
	}
	if token == "" && inheritedToken != "" {
		token = inheritedToken
	}
	if token == "" {
		token, err = web.RandomToken()
		if err != nil {
			return term.BackendErr("serve ensure token: %v", err)
		}
	}

	exe, err := os.Executable()
	if err != nil {
		return term.BackendErr("serve ensure executable: %v", err)
	}
	var args []string
	if o.Backend != "" {
		args = append(args, "--backend", o.Backend)
	}
	if o.Socket != "" {
		args = append(args, "-L", o.Socket)
	}
	args = append(args, "serve", "--daemon-child", "--listen", listen, "--token", token)
	if proj := p.vals["--project"]; proj != "" {
		args = append(args, "--project", proj)
	}
	if p.bools["--allow-live-backends"] {
		args = append(args, "--allow-live-backends")
	}

	logPath := filepath.Join(root, "serve.log")
	logFile, err := os.OpenFile(logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return term.BackendErr("serve ensure log: %v", err)
	}
	defer logFile.Close()

	cmd := exec.Command(exe, args...)
	cmd.Stdout, cmd.Stderr = logFile, logFile
	cmd.Env = os.Environ()
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return term.BackendErr("serve ensure spawn: %v", err)
	}
	childPID := cmd.Process.Pid
	_ = cmd.Process.Release()

	deadline := time.Now().Add(3500 * time.Millisecond)
	for time.Now().Before(deadline) {
		if info, rerr := web.ReadServeInfo(root); rerr == nil && info.PID == childPID && web.CheckHealth(info, 300*time.Millisecond) {
			return writeServeInfoOut(a, info, wantJSON)
		}
		if !harness.ProcessAlive(childPID) {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if info, rerr := web.ReadServeInfo(root); rerr == nil && web.CheckHealth(info, 300*time.Millisecond) {
		return writeServeInfoOut(a, info, wantJSON)
	}
	return term.BackendErr("serve ensure: server failed to become healthy (check %s)", logPath)
}

func (a *App) serveStatusCmd(rest []string, o *Options) error {
	p, err := parseArgs(rest, []string{"--json"}, nil, 0)
	if err != nil {
		return err
	}
	if err := applyOptions(p, o); err != nil {
		return err
	}
	root := harness.DefaultRoot()
	info, rerr := web.ReadServeInfo(root)
	running := rerr == nil && web.CheckHealth(info, 400*time.Millisecond)
	if p.bools["--json"] {
		if !running {
			return json.NewEncoder(a.Out).Encode(map[string]any{"running": false})
		}
		return json.NewEncoder(a.Out).Encode(map[string]any{
			"running":    true,
			"pid":        info.PID,
			"addr":       info.Addr,
			"url":        info.URL,
			"started_at": info.StartedAt,
			"version":    info.Version,
		})
	}
	if !running {
		fmt.Fprintln(a.Out, "stopped")
		return nil
	}
	fmt.Fprintf(a.Out, "running %s (pid %d)\n", info.URL, info.PID)
	return nil
}

func (a *App) serveStopCmd(rest []string, o *Options) error {
	p, err := parseArgs(rest, []string{"--json"}, nil, 0)
	if err != nil {
		return err
	}
	if err := applyOptions(p, o); err != nil {
		return err
	}
	root := harness.DefaultRoot()
	info, err := web.ReadServeInfo(root)
	if err != nil || info == nil {
		if p.bools["--json"] {
			return json.NewEncoder(a.Out).Encode(map[string]any{"stopped": false, "was_running": false})
		}
		fmt.Fprintln(a.Out, "not running")
		return nil
	}
	wasRunning := stopServeProcess(root, info)
	if p.bools["--json"] {
		return json.NewEncoder(a.Out).Encode(map[string]any{"stopped": true, "was_running": wasRunning, "pid": info.PID})
	}
	if wasRunning {
		fmt.Fprintf(a.Out, "stopped pid %d\n", info.PID)
	} else {
		fmt.Fprintf(a.Out, "cleaned stale serve.json (pid %d)\n", info.PID)
	}
	return nil
}

func writeServeInfoOut(a *App, info *web.ServeInfo, wantJSON bool) error {
	if wantJSON {
		return json.NewEncoder(a.Out).Encode(info)
	}
	fmt.Fprintf(a.Out, "running %s (pid %d)\n", info.URL, info.PID)
	return nil
}
