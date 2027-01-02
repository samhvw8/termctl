package web

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/samhvw8/termctl/internal/harness"
	"github.com/samhvw8/termctl/internal/term"
)

//go:embed static/*
var staticFS embed.FS

const sessionCookieName = "termctl_session"

// WebhookRequest is an inbound platform webhook forwarded to a registered adapter plugin.
type WebhookRequest struct {
	Method  string
	Path    string
	Query   string
	Headers map[string]string
	Body    string
}

// WebhookResponse is the HTTP response returned by a webhook adapter plugin.
type WebhookResponse struct {
	Status  int
	Headers map[string]string
	Body    string
}

// WebhookForwarder bridges POST /hooks/{adapter} to a running channel plugin.
type WebhookForwarder interface {
	HandleWebhook(ctx context.Context, adapter string, req WebhookRequest) (WebhookResponse, error)
}

// ErrUnknownWebhook is returned when no active webhook plugin owns the requested adapter.
var ErrUnknownWebhook = errors.New("unknown webhook adapter")

// Config configures the AFK Web Inbox HTTP server.
type Config struct {
	Listen           string
	Token            string
	TrustProxyHeader string
	RequireAuth      bool
	Project            string
	Webhook            WebhookForwarder
	OnOutboundWake     func()
	AutoGCInterval     time.Duration        // 0 disables background retention GC
	LiveGCInterval     time.Duration        // 0 disables background Stage-1 live-pane liveness GC
	GCArchiveAfterFunc func() time.Duration // nil uses harness.DefaultGCArchiveAfter; returning 0 disables auto-archive
	GCPurgeAfterFunc   func() time.Duration // nil uses harness.DefaultGCPurgeAfter; returning 0 disables purge
}

// Server serves the mobile-first Web Inbox UI and JSON/SSE API over a ControlPlane.
type Server struct {
	cfg    Config
	cp     *harness.ControlPlane
	secret []byte
	mux    *http.ServeMux
}

// ValidateConfig enforces fail-closed auth when binding beyond loopback or requiring auth.
func ValidateConfig(cfg Config) error {
	if strings.TrimSpace(cfg.Listen) == "" {
		cfg.Listen = "127.0.0.1:7509"
	}
	host, _, err := net.SplitHostPort(cfg.Listen)
	if err != nil {
		return term.UsageErr("serve: invalid --listen %q: %v", cfg.Listen, err)
	}
	hasAuth := strings.TrimSpace(cfg.Token) != "" || strings.TrimSpace(cfg.TrustProxyHeader) != ""
	if (!isLoopbackHost(host) || cfg.RequireAuth) && !hasAuth {
		return term.UsageErr("serve: refusing to bind %q without --token (or TERMCTL_WEB_TOKEN) or --trust-proxy-header", cfg.Listen)
	}
	return nil
}

func isLoopbackHost(host string) bool {
	h := strings.TrimSpace(strings.Trim(host, "[]"))
	if strings.EqualFold(h, "localhost") {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}

// NewServer constructs a validated Web Inbox Server.
func NewServer(cfg Config, cp *harness.ControlPlane) (*Server, error) {
	if strings.TrimSpace(cfg.Listen) == "" {
		cfg.Listen = "127.0.0.1:7509"
	}
	if err := ValidateConfig(cfg); err != nil {
		return nil, err
	}
	if cp == nil {
		cp = harness.NewControlPlane("", "", nil)
	}
	secret := make([]byte, 32)
	if _, err := rand.Read(secret); err != nil {
		return nil, term.BackendErr("serve: random secret: %v", err)
	}
	s := &Server{cfg: cfg, cp: cp, secret: secret, mux: http.NewServeMux()}
	s.routes()
	return s, nil
}

// Handler returns the HTTP handler with auth and origin guards applied.
func (s *Server) Handler() http.Handler {
	return s.mux
}

// ListenAndServe binds cfg.Listen, calls onBound with the actual address, and serves until ctx cancels.
func (s *Server) ListenAndServe(ctx context.Context, onBound func(addr string)) error {
	ln, err := net.Listen("tcp", s.cfg.Listen)
	if err != nil {
		return term.BackendErr("serve listen %s: %v", s.cfg.Listen, err)
	}
	if onBound != nil {
		onBound(ln.Addr().String())
	}
	gcCtx, gcCancel := context.WithCancel(ctx)
	var autoGCDone, liveGCDone chan struct{}
	if s.cfg.AutoGCInterval > 0 {
		autoGCDone = make(chan struct{})
		go s.runAutoGC(gcCtx, autoGCDone)
	}
	if s.cfg.LiveGCInterval > 0 {
		liveGCDone = make(chan struct{})
		go s.runLiveGC(gcCtx, liveGCDone)
	}
	defer func() {
		gcCancel()
		if autoGCDone != nil {
			<-autoGCDone
		}
		if liveGCDone != nil {
			<-liveGCDone
		}
	}()
	srv := &http.Server{
		Handler:           s.mux,
		ReadHeaderTimeout: 10 * time.Second,
	}
	errCh := make(chan error, 1)
	go func() {
		err := srv.Serve(ln)
		if errors.Is(err, http.ErrServerClosed) {
			err = nil
		}
		errCh <- err
	}()
	select {
	case <-ctx.Done():
		shutCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutCtx)
		return <-errCh
	case err := <-errCh:
		return err
	}
}

func (s *Server) routes() {
	sub, _ := fs.Sub(staticFS, "static")
	fileSrv := http.FileServer(http.FS(sub))

	s.mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		raw, err := fs.ReadFile(sub, "index.html")
		if err != nil {
			http.Error(w, "missing index.html", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write(raw)
	})
	s.mux.Handle("GET /static/", http.StripPrefix("/static/", fileSrv))
	s.mux.HandleFunc("GET /manifest.webmanifest", func(w http.ResponseWriter, r *http.Request) {
		raw, err := fs.ReadFile(sub, "manifest.webmanifest")
		if err != nil {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/manifest+json")
		_, _ = w.Write(raw)
	})

	s.mux.HandleFunc("GET /api/health", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	})
	s.mux.HandleFunc("GET /api/auth", s.handleAuthStatus)
	s.mux.HandleFunc("POST /api/login", s.handleLogin)
	s.mux.HandleFunc("POST /api/logout", s.handleLogout)

	s.mux.Handle("GET /api/snapshot", s.guardRoute("GET /api/snapshot", s.handleSnapshot))
	s.mux.Handle("GET /api/events", s.guard(s.handleEvents))
	s.mux.Handle("POST /api/telemetry", s.guard(s.handleTelemetry))
	s.mux.Handle("GET /api/telemetry/summary", s.guard(s.handleTelemetrySummary))
	s.mux.Handle("GET /api/inbox/{id}", s.guardRoute("GET /api/inbox/{id}", s.handleInboxGet))
	s.mux.Handle("POST /api/inbox/{id}/reply", s.guardRoute("POST /api/inbox/{id}/reply", s.handleInboxReply))
	s.mux.Handle("POST /api/inbox/{id}/dismiss", s.guardRoute("POST /api/inbox/{id}/dismiss", s.handleInboxDismiss))
	s.mux.Handle("POST /api/dialogs/{target}/answer", s.guardRoute("POST /api/dialogs/{target}/answer", s.handleDialogAnswer))
	s.mux.Handle("POST /api/dialogs/{target}/deny", s.guardRoute("POST /api/dialogs/{target}/deny", s.handleDialogDeny))
	s.mux.Handle("GET /api/dialogs/{target}/inspect", s.guardRoute("GET /api/dialogs/{target}/inspect", s.handleDialogInspect))
	s.mux.Handle("POST /api/coordinators/toggle", s.guardRoute("POST /api/coordinators/toggle", s.handleCoordinatorToggle))
	s.mux.Handle("GET /api/panes/context", s.guardRoute("GET /api/panes/context", s.handlePaneContext))
	s.mux.Handle("POST /api/panes/role", s.guardRoute("POST /api/panes/role", s.handlePaneRole))
	s.mux.Handle("POST /api/panes/attach", s.guardRoute("POST /api/panes/attach", s.handlePaneAttach))
	s.mux.Handle("POST /api/panes/adopt-batch", s.guardRoute("POST /api/panes/adopt-batch", s.handlePaneAdoptBatch))
	s.mux.Handle("POST /api/config/auto-role", s.guardRoute("POST /api/config/auto-role", s.handleConfigAutoRole))
	s.mux.Handle("GET /api/notes/read", s.guardRoute("GET /api/notes/read", s.handleNoteRead))
	s.mux.Handle("POST /api/board", s.guardRoute("POST /api/board", s.handleBoardPost))
	s.mux.Handle("POST /api/board/{id}/release", s.guardRoute("POST /api/board/{id}/release", s.handleBoardRelease))
	s.mux.Handle("POST /api/tasks/archive-settled", s.guardRoute("POST /api/tasks/archive-settled", s.handleTasksArchiveSettled))
	s.mux.Handle("POST /api/tasks/{id}/archive", s.guardRoute("POST /api/tasks/{id}/archive", s.handleTaskArchive))
	s.mux.Handle("POST /api/scopes/{id}/archive", s.guardRoute("POST /api/scopes/{id}/archive", s.handleScopeArchive))
	s.mux.Handle("POST /api/state/gc", s.guardRoute("POST /api/state/gc", s.handleStateGC))
	s.mux.Handle("GET /api/panes/{backend}/{id}/read", s.guardRoute("GET /api/panes/{backend}/{id}/read", s.handlePaneRead))
	s.mux.Handle("GET /api/panes/{backend}/{id}/image", s.guardRoute("GET /api/panes/{backend}/{id}/image", s.handlePaneImage))
	s.mux.Handle("POST /api/panes/{backend}/{id}/send", s.guardRoute("POST /api/panes/{backend}/{id}/send", s.handlePaneSend))
	s.mux.Handle("POST /api/panes/{backend}/{id}/interrupt", s.guardRoute("POST /api/panes/{backend}/{id}/interrupt", s.handlePaneInterrupt))

	// Channel bridge Shape 2 HTTP+SSE endpoints (authenticated & origin-checked).
	s.mux.Handle("GET /api/channels", s.guardRoute("GET /api/channels", s.handleChannelsList))
	s.mux.Handle("POST /api/channels/inbound", s.guardRoute("POST /api/channels/inbound", s.handleChannelInbound))
	s.mux.Handle("GET /api/channels/outbox", s.guardRoute("GET /api/channels/outbox", s.handleChannelOutboxList))
	s.mux.Handle("POST /api/channels/outbox/claim", s.guardRoute("POST /api/channels/outbox/claim", s.handleChannelOutboxClaim))
	s.mux.Handle("GET /api/channels/outbox/stream", s.guard(s.handleChannelOutboxStream))
	s.mux.Handle("POST /api/channels/outbox/{id}/ack", s.guardRoute("POST /api/channels/outbox/{id}/ack", s.handleChannelOutboxAck))
	s.mux.Handle("POST /api/channels/outbox/{id}/nack", s.guardRoute("POST /api/channels/outbox/{id}/nack", s.handleChannelOutboxNack))

	// External chat webhook ingress (verified per-adapter via HMAC / JWT inside plugin).
	s.mux.HandleFunc("POST /hooks/{adapter}", s.handleWebhook)
}

func (s *Server) authEnabled() bool {
	return strings.TrimSpace(s.cfg.Token) != "" || strings.TrimSpace(s.cfg.TrustProxyHeader) != ""
}

func (s *Server) gcArchiveAfter() time.Duration {
	if s.cfg.GCArchiveAfterFunc != nil {
		return s.cfg.GCArchiveAfterFunc()
	}
	return harness.DefaultGCArchiveAfter
}

func (s *Server) gcPurgeAfter() time.Duration {
	if s.cfg.GCPurgeAfterFunc != nil {
		return s.cfg.GCPurgeAfterFunc()
	}
	return harness.DefaultGCPurgeAfter
}

func (s *Server) runAutoGC(ctx context.Context, done chan struct{}) {
	defer close(done)
	delay := 15 * time.Second
	if s.cfg.AutoGCInterval < delay {
		delay = s.cfg.AutoGCInterval
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return
	case <-timer.C:
	}
	run := func() {
		arch := s.gcArchiveAfter()
		purge := s.gcPurgeAfter()
		if arch <= 0 && purge <= 0 {
			return
		}
		_, _ = s.cp.RunGCContext(ctx, harness.GCOptions{
			SkipLiveCheck: true,
			ArchiveAfter:  arch,
			PurgeAfter:    purge,
		})
	}
	run()
	ticker := time.NewTicker(s.cfg.AutoGCInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			run()
		}
	}
}

func (s *Server) runLiveGC(ctx context.Context, done chan struct{}) {
	defer close(done)
	delay := 5 * time.Second
	if s.cfg.LiveGCInterval < delay {
		delay = s.cfg.LiveGCInterval
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return
	case <-timer.C:
	}
	run := func() {
		_, _ = s.cp.RunGCContext(ctx, harness.GCOptions{
			OnlyReferencedBackends: true,
		})
	}
	run()
	ticker := time.NewTicker(s.cfg.LiveGCInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			run()
		}
	}
}

func (s *Server) authenticate(r *http.Request) (string, bool) {
	if !s.authEnabled() {
		return "web", true
	}
	if h := strings.TrimSpace(s.cfg.TrustProxyHeader); h != "" {
		if user := strings.TrimSpace(r.Header.Get(h)); user != "" {
			return user, true
		}
	}
	if tok := strings.TrimSpace(s.cfg.Token); tok != "" {
		if authz := r.Header.Get("Authorization"); strings.HasPrefix(authz, "Bearer ") {
			got := strings.TrimSpace(strings.TrimPrefix(authz, "Bearer "))
			if subtle.ConstantTimeCompare([]byte(got), []byte(tok)) == 1 {
				return "web", true
			}
		}
		if c, err := r.Cookie(sessionCookieName); err == nil && s.verifyCookie(c.Value) {
			return "web", true
		}
	}
	return "", false
}

func (s *Server) signCookie(exp time.Time) string {
	payload := strconv.FormatInt(exp.Unix(), 10)
	mac := hmac.New(sha256.New, s.secret)
	_, _ = mac.Write([]byte(payload))
	return payload + "." + hex.EncodeToString(mac.Sum(nil))
}

func (s *Server) verifyCookie(val string) bool {
	tsStr, sigHex, ok := strings.Cut(val, ".")
	if !ok {
		return false
	}
	expUnix, err := strconv.ParseInt(tsStr, 10, 64)
	if err != nil || time.Now().Unix() > expUnix {
		return false
	}
	sig, err := hex.DecodeString(sigHex)
	if err != nil {
		return false
	}
	mac := hmac.New(sha256.New, s.secret)
	_, _ = mac.Write([]byte(tsStr))
	return hmac.Equal(sig, mac.Sum(nil))
}

func (s *Server) sameOriginOK(r *http.Request) bool {
	if r.Method == http.MethodGet || r.Method == http.MethodHead {
		return true
	}
	if s.cfg.Token != "" {
		if auth := r.Header.Get("Authorization"); strings.HasPrefix(auth, "Bearer ") {
			tok := strings.TrimSpace(strings.TrimPrefix(auth, "Bearer "))
			if subtle.ConstantTimeCompare([]byte(tok), []byte(s.cfg.Token)) == 1 {
				return true
			}
			return false
		}
	}
	if sfs := strings.ToLower(strings.TrimSpace(r.Header.Get("Sec-Fetch-Site"))); sfs != "" && sfs != "same-origin" && sfs != "none" {
		return false
	}
	if origin := strings.TrimSpace(r.Header.Get("Origin")); origin != "" {
		u, err := url.Parse(origin)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || !strings.EqualFold(u.Host, r.Host) {
			return false
		}
	} else if ref := strings.TrimSpace(r.Header.Get("Referer")); ref != "" {
		u, err := url.Parse(ref)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || !strings.EqualFold(u.Host, r.Host) {
			return false
		}
	}
	return true
}

func (s *Server) guard(fn func(http.ResponseWriter, *http.Request, string)) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !s.sameOriginOK(r) {
			writeError(w, http.StatusForbidden, "cross-origin POST refused")
			return
		}
		actor, ok := s.authenticate(r)
		if !ok {
			writeError(w, http.StatusUnauthorized, "authentication required")
			return
		}
		fn(w, r, actor)
	})
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (sr *statusRecorder) WriteHeader(code int) {
	sr.status = code
	sr.ResponseWriter.WriteHeader(code)
}

func (sr *statusRecorder) Flush() {
	if fl, ok := sr.ResponseWriter.(http.Flusher); ok {
		fl.Flush()
	}
}

func (sr *statusRecorder) Unwrap() http.ResponseWriter {
	return sr.ResponseWriter
}

func surfaceFromReq(r *http.Request) string {
	if strings.EqualFold(strings.TrimSpace(r.Header.Get("X-Termctl-Surface")), "herdr") {
		return "herdr"
	}
	return "web"
}

func (s *Server) guardRoute(pattern string, fn func(http.ResponseWriter, *http.Request, string)) http.Handler {
	return s.guard(func(w http.ResponseWriter, r *http.Request, actor string) {
		start := time.Now()
		rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		fn(rec, r, actor)
		errKind := ""
		if rec.status >= 500 {
			errKind = "http_5xx"
		} else if rec.status >= 400 {
			errKind = "http_4xx"
		}
		harness.NewTelemetryStore(s.cp.Root, s.cp.Clock).Record(harness.TelemetryEvent{
			Surface:    surfaceFromReq(r),
			Event:      "http.req",
			Cmd:        pattern,
			HTTPStatus: rec.status,
			OK:         rec.status < 400,
			DurationMS: time.Since(start).Milliseconds(),
			ErrKind:    errKind,
		})
	})
}

func (s *Server) handleAuthStatus(w http.ResponseWriter, r *http.Request) {
	actor, ok := s.authenticate(r)
	writeJSON(w, http.StatusOK, map[string]any{
		"auth_required": s.authEnabled(),
		"authenticated": ok,
		"user":          actor,
	})
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	if !s.sameOriginOK(r) {
		writeError(w, http.StatusForbidden, "cross-origin POST refused")
		return
	}
	tok := strings.TrimSpace(s.cfg.Token)
	if tok == "" {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
		return
	}
	var body struct {
		Token string `json:"token"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json")
		return
	}
	if subtle.ConstantTimeCompare([]byte(strings.TrimSpace(body.Token)), []byte(tok)) != 1 {
		writeError(w, http.StatusUnauthorized, "invalid token")
		return
	}
	exp := time.Now().Add(7 * 24 * time.Hour)
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    s.signCookie(exp),
		Path:     "/",
		Expires:  exp,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
	})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	if !s.sameOriginOK(r) {
		writeError(w, http.StatusForbidden, "cross-origin POST refused")
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
	})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}
