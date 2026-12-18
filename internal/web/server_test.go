package web

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/samhvw8/termctl/internal/harness"
	"github.com/samhvw8/termctl/internal/term"
	"github.com/samhvw8/termctl/internal/termtest"
)

func TestValidateConfigRefusesUnauthenticatedPublicBind(t *testing.T) {
	t.Parallel()
	if err := ValidateConfig(Config{Listen: "0.0.0.0:7509"}); err == nil {
		t.Fatal("expected refusal for 0.0.0.0 without auth")
	}
	if err := ValidateConfig(Config{Listen: "127.0.0.1:7509", RequireAuth: true}); err == nil {
		t.Fatal("expected refusal for RequireAuth without token/header")
	}
	if err := ValidateConfig(Config{Listen: "127.0.0.1:7509"}); err != nil {
		t.Fatalf("loopback without auth should succeed: %v", err)
	}
	if err := ValidateConfig(Config{Listen: "0.0.0.0:7509", Token: "secret"}); err != nil {
		t.Fatalf("0.0.0.0 with token should succeed: %v", err)
	}
	if err := ValidateConfig(Config{Listen: "0.0.0.0:7509", TrustProxyHeader: "X-Auth-User"}); err != nil {
		t.Fatalf("0.0.0.0 with proxy header should succeed: %v", err)
	}
}

func testControlPlane(t *testing.T) (*harness.ControlPlane, *termtest.Fake, *term.Pane) {
	t.Helper()
	root := filepath.Join(t.TempDir(), "state")
	p := termtest.MakePane(1, "worker", "claude", "/repo/demo", "claude")
	b := termtest.New([]*term.Pane{p}, p)
	cp := harness.NewControlPlane(root, "", &termtest.Clock{T: 5000})
	cp.Factory = func(string, map[string]string) (term.Backend, error) { return b, nil }
	return cp, b, p
}

func TestAuthTokenCookieAndProxyHeader(t *testing.T) {
	t.Parallel()
	cp, _, _ := testControlPlane(t)
	srv, err := NewServer(Config{Listen: "127.0.0.1:0", Token: "topsecret"}, cp)
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	// Unauthenticated /api/snapshot returns 401; /api/health returns 200.
	resp, err := http.Get(ts.URL + "/api/health")
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("health: resp=%v err=%v", resp, err)
	}
	resp.Body.Close()

	resp, err = http.Get(ts.URL + "/api/snapshot")
	if err != nil || resp.StatusCode != 401 {
		t.Fatalf("unauth snapshot: resp=%v err=%v", resp, err)
	}
	resp.Body.Close()

	// Bearer token succeeds.
	req, _ := http.NewRequest("GET", ts.URL+"/api/snapshot", nil)
	req.Header.Set("Authorization", "Bearer topsecret")
	resp, err = http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("bearer snapshot: resp=%v err=%v", resp, err)
	}
	resp.Body.Close()

	// Cookie login flow succeeds.
	resp, err = http.Post(ts.URL+"/api/login", "application/json", strings.NewReader(`{"token":"topsecret"}`))
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("login: resp=%v err=%v", resp, err)
	}
	cookies := resp.Cookies()
	resp.Body.Close()
	if len(cookies) == 0 {
		t.Fatal("expected session cookie")
	}
	req2, _ := http.NewRequest("GET", ts.URL+"/api/snapshot", nil)
	for _, c := range cookies {
		req2.AddCookie(c)
	}
	resp, err = http.DefaultClient.Do(req2)
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("cookie snapshot: resp=%v err=%v", resp, err)
	}
	resp.Body.Close()

	// Trusted proxy header mode.
	psrv, err := NewServer(Config{Listen: "127.0.0.1:0", TrustProxyHeader: "X-Forwarded-User"}, cp)
	if err != nil {
		t.Fatal(err)
	}
	pts := httptest.NewServer(psrv.Handler())
	defer pts.Close()

	preq, _ := http.NewRequest("GET", pts.URL+"/api/auth", nil)
	preq.Header.Set("X-Forwarded-User", "sam@3cxo.work")
	presp, err := http.DefaultClient.Do(preq)
	if err != nil || presp.StatusCode != 200 {
		t.Fatal(err, presp)
	}
	var authBody struct {
		Authenticated bool   `json:"authenticated"`
		User          string `json:"user"`
	}
	_ = json.NewDecoder(presp.Body).Decode(&authBody)
	presp.Body.Close()
	if !authBody.Authenticated || authBody.User != "sam@3cxo.work" {
		t.Fatalf("unexpected proxy auth: %+v", authBody)
	}
}

func TestWebEndpointsInboxBoardDialogPanePNGAndSSE(t *testing.T) {
	t.Parallel()
	cp, b, p := testControlPlane(t)
	projDir := t.TempDir()
	artifactPath := filepath.Join(projDir, "notes.md")
	if err := os.WriteFile(artifactPath, []byte("# Artifact\nDetails here."), 0o644); err != nil {
		t.Fatal(err)
	}
	ask, err := cp.Inbox().Ask(harness.AskOpts{
		Title:    "Pick deploy target",
		Summary:  "Ready to ship",
		Risk:     "high",
		Project:  projDir,
		Pane:     p.ID,
		Backend:  b.Name(),
		Artifact: artifactPath,
		Options:  []harness.AskOption{{Key: "1", Label: "3cxo", Recommended: true}},
	})
	if err != nil {
		t.Fatal(err)
	}
	b.State[p.ID].Log = []string{"$ npm test", "all 12 passed"}

	srv, err := NewServer(Config{Listen: "127.0.0.1:0"}, cp)
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	// SSE stream receives ready and then change on board post.
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	sseReq, _ := http.NewRequestWithContext(ctx, "GET", ts.URL+"/api/events", nil)
	sseResp, err := http.DefaultClient.Do(sseReq)
	if err != nil {
		t.Fatal(err)
	}
	defer sseResp.Body.Close()
	sc := bufio.NewScanner(sseResp.Body)
	if !sc.Scan() || !strings.Contains(sc.Text(), "event: ready") {
		t.Fatalf("expected SSE ready, got %q", sc.Text())
	}

	// Inbox detail with artifact preview.
	resp, err := http.Get(ts.URL + "/api/inbox/" + ask.ID)
	if err != nil || resp.StatusCode != 200 {
		t.Fatal(err, resp)
	}
	var detail struct {
		ArtifactPreview string `json:"artifact_preview"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&detail)
	resp.Body.Close()
	if !strings.Contains(detail.ArtifactPreview, "# Artifact") {
		t.Fatalf("expected artifact preview, got %q", detail.ArtifactPreview)
	}

	// Reply to ask delivers to pane.
	resp, err = http.Post(ts.URL+"/api/inbox/"+ask.ID+"/reply", "application/json", strings.NewReader(`{"pick":"1"}`))
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("reply: resp=%v err=%v", resp, err)
	}
	resp.Body.Close()
	if !strings.Contains(strings.Join(b.Texts(p.ID), "\n"), "3cxo") {
		t.Fatalf("expected reply delivered to pane, got %v", b.Texts(p.ID))
	}

	// Post + release board item triggers SSE change event.
	resp, err = http.Post(ts.URL+"/api/board", "application/json", strings.NewReader(`{"title":"New spec","oracle":"go test ./...","paths":["internal/web"],"risk":"low"}`))
	if err != nil || resp.StatusCode != 201 {
		t.Fatalf("board post: resp=%v err=%v", resp, err)
	}
	var posted harness.BoardItem
	_ = json.NewDecoder(resp.Body).Decode(&posted)
	resp.Body.Close()

	foundChange := false
	for sc.Scan() {
		if strings.Contains(sc.Text(), "event: change") {
			foundChange = true
			break
		}
	}
	if !foundChange {
		t.Fatal("expected SSE change event after board post")
	}

	resp, err = http.Post(ts.URL+"/api/board/"+posted.ID+"/release", "application/json", strings.NewReader(`{"status":"done"}`))
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("board release: resp=%v err=%v", resp, err)
	}
	resp.Body.Close()

	// Pane text and PNG endpoints.
	resp, err = http.Get(ts.URL + "/api/panes/fake/" + p.ID + "/read")
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("pane read: resp=%v err=%v", resp, err)
	}
	resp.Body.Close()

	resp, err = http.Get(ts.URL + "/api/panes/fake/" + p.ID + "/image?px=10")
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("pane image: resp=%v err=%v", resp, err)
	}
	var img bytes.Buffer
	_, _ = img.ReadFrom(resp.Body)
	resp.Body.Close()
	if !bytes.HasPrefix(img.Bytes(), []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}) {
		t.Fatalf("expected valid PNG magic bytes, got %d bytes", img.Len())
	}
}
