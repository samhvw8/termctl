package web

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/samhvw8/termctl/internal/harness"
)

func TestArtifactPreviewPathTraversalSymlinkAndSecrets(t *testing.T) {
	t.Parallel()
	cp, b, p := testControlPlane(t)
	projDir := t.TempDir()
	outsideDir := t.TempDir()

	outsideSecret := filepath.Join(outsideDir, "outside.md")
	if err := os.WriteFile(outsideSecret, []byte("TOP SECRET OUTSIDE"), 0o644); err != nil {
		t.Fatal(err)
	}
	symlinkInProj := filepath.Join(projDir, "symlink.md")
	if err := os.Symlink(outsideSecret, symlinkInProj); err != nil {
		t.Fatal(err)
	}

	// Secret files inside the project directory must also be blocked.
	for _, rel := range []string{".env", ".env.local", ".ssh/id_ed25519", "config/prod.key", "certs/server.pem", "data/app.sqlite", "secrets/token.txt"} {
		full := filepath.Join(projDir, rel)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte("SECRET_DATA"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	binFile := filepath.Join(projDir, "binary.txt")
	if err := os.WriteFile(binFile, []byte{'a', 'b', 0, 'c'}, 0o644); err != nil {
		t.Fatal(err)
	}
	okFile := filepath.Join(projDir, ".okf", "architecture", "ok.md")
	if err := os.MkdirAll(filepath.Dir(okFile), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(okFile, []byte("# Safe OKF Doc"), 0o644); err != nil {
		t.Fatal(err)
	}

	blocked := []string{
		"/etc/passwd",
		"../../../etc/passwd",
		outsideSecret,
		symlinkInProj,
		".env",
		".env.local",
		".ssh/id_ed25519",
		"config/prod.key",
		"certs/server.pem",
		"data/app.sqlite",
		"secrets/token.txt",
		binFile,
	}
	srv, err := NewServer(Config{Listen: "127.0.0.1:0", Project: projDir}, cp)
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	for i, art := range blocked {
		ask, err := cp.Inbox().Ask(harness.AskOpts{
			Title:    fmt.Sprintf("Blocked-%d", i),
			Project:  projDir,
			Pane:     p.ID,
			Backend:  b.Name(),
			Artifact: art,
		})
		if err != nil {
			t.Fatal(err)
		}
		resp, err := http.Get(ts.URL + "/api/inbox/" + ask.ID)
		if err != nil || resp.StatusCode != 200 {
			t.Fatalf("get ask %s: %v %v", art, err, resp)
		}
		var out struct {
			ArtifactPreview string `json:"artifact_preview"`
		}
		_ = json.NewDecoder(resp.Body).Decode(&out)
		resp.Body.Close()
		if out.ArtifactPreview != "" {
			t.Fatalf("blocked artifact %q leaked preview: %q", art, out.ArtifactPreview)
		}
	}

	// Legitimate .okf doc in project must preview.
	askOK, err := cp.Inbox().Ask(harness.AskOpts{
		Title:    "Allowed OKF",
		Project:  projDir,
		Pane:     p.ID,
		Backend:  b.Name(),
		Artifact: ".okf/architecture/ok.md",
	})
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.Get(ts.URL + "/api/inbox/" + askOK.ID)
	if err != nil || resp.StatusCode != 200 {
		t.Fatal(err, resp)
	}
	var okOut struct {
		ArtifactPreview string `json:"artifact_preview"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&okOut)
	resp.Body.Close()
	if !strings.Contains(okOut.ArtifactPreview, "Safe OKF Doc") {
		t.Fatalf("expected safe OKF artifact preview, got %q", okOut.ArtifactPreview)
	}

	// Poisoned item.Project pointing at system/hidden roots must be blocked both with and without server Project set.
	unpinnedSrv, err := NewServer(Config{Listen: "127.0.0.1:0"}, cp)
	if err != nil {
		t.Fatal(err)
	}
	unpinnedTS := httptest.NewServer(unpinnedSrv.Handler())
	defer unpinnedTS.Close()

	for _, tc := range []struct {
		name    string
		project string
		art     string
	}{
		{"etc-hosts", "/etc", "hosts"},
		{"private-etc", "/private/etc", "hosts"},
		{"ssh-dir", "~/.ssh", "config"},
		{"outside-when-pinned", outsideDir, "outside.md"},
	} {
		a, err := cp.Inbox().Ask(harness.AskOpts{
			Title:    tc.name,
			Project:  tc.project,
			Pane:     p.ID,
			Backend:  b.Name(),
			Artifact: tc.art,
		})
		if err != nil {
			t.Fatal(err)
		}
		for _, baseURL := range []string{ts.URL, unpinnedTS.URL} {
			if tc.name == "outside-when-pinned" && baseURL == unpinnedTS.URL {
				continue
			}
			r2, err := http.Get(baseURL + "/api/inbox/" + a.ID)
			if err != nil || r2.StatusCode != 200 {
				t.Fatalf("%s (%s): %v %v", tc.name, baseURL, err, r2)
			}
			var got struct {
				ArtifactPreview string `json:"artifact_preview"`
			}
			_ = json.NewDecoder(r2.Body).Decode(&got)
			r2.Body.Close()
			if got.ArtifactPreview != "" {
				t.Fatalf("%s leaked preview under %s: %q", tc.name, baseURL, got.ArtifactPreview)
			}
		}
	}
}

func TestCSRFAndAuthHardening(t *testing.T) {
	t.Parallel()
	cp, _, _ := testControlPlane(t)
	srv, err := NewServer(Config{
		Listen:           "127.0.0.1:0",
		Token:            "top-secret-token",
		TrustProxyHeader: "X-Forwarded-User",
		RequireAuth:      true,
	}, cp)
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	host := strings.TrimPrefix(ts.URL, "http://")

	postWith := func(path, body string, headers map[string]string) *http.Response {
		req, err := http.NewRequest("POST", ts.URL+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}

	boardBody := `{"title":"XSS","oracle":"go test","paths":["a"],"risk":"low"}`

	// 1. Userinfo authority confusion in Origin header must return 403.
	resp := postWith("/api/board", boardBody, map[string]string{
		"Origin":           "http://evil.com@" + host,
		"X-Forwarded-User": "sam",
	})
	resp.Body.Close()
	if resp.StatusCode != 403 {
		t.Fatalf("expected 403 for user@host origin bypass, got %d", resp.StatusCode)
	}

	// 2. Origin: null and Sec-Fetch-Site: same-site must be refused.
	for name, hdrs := range map[string]map[string]string{
		"null-origin":       {"Origin": "null", "X-Forwarded-User": "sam"},
		"same-site-fetch":   {"Sec-Fetch-Site": "same-site", "X-Forwarded-User": "sam"},
		"cross-site-fetch":  {"Sec-Fetch-Site": "cross-site", "X-Forwarded-User": "sam"},
		"evil-referer":      {"Referer": "https://evil.com/attack", "X-Forwarded-User": "sam"},
		"wrong-bearer-csrf": {"Origin": "https://evil.com", "Authorization": "Bearer wrong", "X-Forwarded-User": "sam"},
		"logout-csrf":       {"Origin": "https://evil.com", "X-Forwarded-User": "sam"},
	} {
		path := "/api/board"
		body := boardBody
		if name == "logout-csrf" {
			path = "/api/logout"
			body = "{}"
		}
		r := postWith(path, body, hdrs)
		r.Body.Close()
		if r.StatusCode != 403 {
			t.Fatalf("%s: expected 403, got %d", name, r.StatusCode)
		}
	}

	// 3. Valid Bearer token succeeds even from external origin (CLI/API caller).
	resp = postWith("/api/board", boardBody, map[string]string{
		"Authorization": "Bearer top-secret-token",
		"Origin":        "https://3cxo.work",
	})
	resp.Body.Close()
	if resp.StatusCode != 201 {
		t.Fatalf("expected 201 with valid bearer token, got %d", resp.StatusCode)
	}

	// 4. Oversized request body (> 1 MiB) is rejected cleanly without crashing.
	huge := strings.Repeat("a", 2*1024*1024)
	req, _ := http.NewRequest("POST", ts.URL+"/api/board", bytes.NewReader([]byte(`{"title":"`+huge+`","oracle":"ok"}`)))
	req.Header.Set("Authorization", "Bearer top-secret-token")
	req.Header.Set("Content-Type", "application/json")
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode < 400 || resp.StatusCode >= 500 {
		t.Fatalf("expected 4xx for oversized body, got %d", resp.StatusCode)
	}
}

func TestWebConcurrentMutationsAndSSE(t *testing.T) {
	t.Parallel()
	cp, _, _ := testControlPlane(t)
	srv, err := NewServer(Config{Listen: "127.0.0.1:0"}, cp)
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	sseReq, _ := http.NewRequestWithContext(ctx, "GET", ts.URL+"/api/events", nil)
	sseResp, err := http.DefaultClient.Do(sseReq)
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		_, _ = io.Copy(io.Discard, sseResp.Body)
		sseResp.Body.Close()
	}()

	var wg sync.WaitGroup
	for g := 0; g < 6; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			for i := 0; i < 6; i++ {
				payload := fmt.Sprintf(`{"title":"Spec-%d-%d","oracle":"ok","paths":["pkg/%d"],"risk":"low"}`, g, i, g)
				resp, err := http.Post(ts.URL+"/api/board", "application/json", strings.NewReader(payload))
				if err != nil {
					t.Errorf("post: %v", err)
					return
				}
				resp.Body.Close()
				gr, err := http.Get(ts.URL + "/api/inbox")
				if err == nil {
					gr.Body.Close()
				}
			}
		}(g)
	}
	wg.Wait()
}
