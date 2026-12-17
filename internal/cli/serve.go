package cli

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/samhvw8/termctl/internal/web"
)

const serveUsage = `usage: harness-ops serve [--listen 127.0.0.1:7509] [--token T] [--trust-proxy-header H] [--require-auth] [--project DIR]`

func (a *App) serveCmd(rest []string, o *Options) error {
	for _, arg := range rest {
		if arg == "-h" || arg == "--help" || arg == "help" {
			fmt.Fprintln(a.Out, serveUsage)
			return nil
		}
	}
	p, err := parseArgs(rest, []string{"--require-auth"}, []string{"--listen", "--token", "--trust-proxy-header", "--project"}, -1)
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
	srv, err := web.NewServer(web.Config{
		Listen:           listen,
		Token:            token,
		TrustProxyHeader: p.vals["--trust-proxy-header"],
		RequireAuth:      p.bools["--require-auth"],
		Project:          project,
	}, a.controlPlane(o))
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	return srv.ListenAndServe(ctx, func(addr string) {
		fmt.Fprintf(a.Out, "listening on http://%s\n", addr)
	})
}
