package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/samhvw8/termctl/internal/channel"
	"github.com/samhvw8/termctl/internal/web"
)

const serveUsage = `usage: harness-ops serve [--listen 127.0.0.1:7509] [--token T] [--trust-proxy-header H] [--require-auth] [--project DIR] [--channels-config PATH] [--allow-live-backends]`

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
	for _, arg := range rest {
		if arg == "-h" || arg == "--help" || arg == "help" {
			fmt.Fprintln(a.Out, serveUsage)
			return nil
		}
	}
	p, err := parseArgs(rest, []string{"--require-auth", "--allow-live-backends"}, []string{"--listen", "--token", "--trust-proxy-header", "--project", "--channels-config"}, -1)
	if err != nil {
		return err
	}
	if err := applyOptions(p, o); err != nil {
		return err
	}
	listen := p.vals["--listen"]
	if listen == "" {
		listen = "127.0.0.1:7509"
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
		Webhook:          wh,
		OnOutboundWake:   wakeFn,
	}, cp)
	if err != nil {
		return err
	}
	return srv.ListenAndServe(ctx, func(addr string) {
		fmt.Fprintf(a.Out, "listening on http://%s\n", addr)
	})
}
