package web

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"testing"

	"github.com/samhvw8/termctl/internal/harness"
	"github.com/samhvw8/termctl/internal/term"
	"github.com/samhvw8/termctl/internal/termtest"
)

func TestRoleAttachAdoptAndAutoRoleEndpoints(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "config")
	t.Setenv("TERMCTL_CONFIG", cfgPath)
	t.Setenv("TERMCTL_AUTO_ROLE", "")

	repo := t.TempDir()
	pLead := termtest.MakePane(1, "lead", "claude", repo, "claude")
	pSub1 := termtest.MakePane(2, "sub1", "claude", repo, "claude")
	pSub2 := termtest.MakePane(3, "sub2", "claude", repo, "claude")
	pWorker := termtest.MakePane(4, "worker", "claude", repo, "claude")
	pAgent := termtest.MakePane(5, "agent", "codex", repo, "codex")
	pShell := termtest.MakePane(6, "sh", "zsh", repo, "zsh")

	root := filepath.Join(t.TempDir(), "state")
	b := termtest.New([]*term.Pane{pLead, pSub1, pSub2, pWorker, pAgent, pShell}, pLead)
	cp := harness.NewControlPlane(root, "", &termtest.Clock{T: 5000})
	cp.Factory = func(string, map[string]string) (term.Backend, error) { return b, nil }

	srv, err := NewServer(Config{Listen: "127.0.0.1:0"}, cp)
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	post := func(path string, body any) (int, map[string]any) {
		t.Helper()
		raw, _ := json.Marshal(body)
		resp, err := http.Post(ts.URL+path, "application/json", bytes.NewReader(raw))
		if err != nil {
			t.Fatalf("POST %s: %v", path, err)
		}
		defer resp.Body.Close()
		var out map[string]any
		_ = json.NewDecoder(resp.Body).Decode(&out)
		return resp.StatusCode, out
	}

	// Promote lead, sub1, sub2.
	if code, out := post("/api/panes/role", map[string]any{"pane": pLead.ID, "role": "lead"}); code != 200 || out["role"] != "lead" {
		t.Fatalf("role lead: %d %+v", code, out)
	}
	if code, out := post("/api/panes/role", map[string]any{"pane": pSub1.ID, "role": "sub-coord"}); code != 200 || out["role"] != "sub-coord" {
		t.Fatalf("role sub1: %d %+v", code, out)
	}
	if code, out := post("/api/panes/role", map[string]any{"pane": pSub2.ID, "role": "sub-coord"}); code != 200 || out["role"] != "sub-coord" {
		t.Fatalf("role sub2: %d %+v", code, out)
	}

	// Ambiguous same-folder attach returns 409 with code="ambiguous" and 2 candidates.
	code, amb := post("/api/panes/attach", map[string]any{"pane": pWorker.ID, "to": "same-folder"})
	if code != http.StatusConflict || amb["code"] != "ambiguous" {
		t.Fatalf("expected 409 ambiguous, got %d %+v", code, amb)
	}
	cands, _ := amb["candidates"].([]any)
	if len(cands) != 2 {
		t.Fatalf("expected 2 candidates, got %+v", amb["candidates"])
	}

	// Explicit owner attach succeeds.
	code, att := post("/api/panes/attach", map[string]any{"pane": pWorker.ID, "owner": pSub1.ID, "name": "api-worker"})
	if code != 200 || att["owner"] != pSub1.ID {
		t.Fatalf("attach explicit: %d %+v", code, att)
	}

	// GET /api/panes/context reflects worker role and parent.
	resp, err := http.Get(ts.URL + "/api/panes/context?pane=" + url.QueryEscape(pWorker.ID))
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("context: resp=%v err=%v", resp, err)
	}
	var ctx map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&ctx)
	resp.Body.Close()
	if ctx["role"] != "worker" || ctx["parent"] != pSub1.ID {
		t.Fatalf("unexpected context: %+v", ctx)
	}

	// Batch adopt skips shell and already-owned worker, adopts pAgent.
	code, batch := post("/api/panes/adopt-batch", map[string]any{
		"owner": pSub1.ID,
		"panes": []string{pSub1.ID, pWorker.ID, pAgent.ID, pShell.ID},
	})
	if code != 200 {
		t.Fatalf("adopt-batch: %d %+v", code, batch)
	}
	adopted, _ := batch["adopted"].([]any)
	if len(adopted) != 1 {
		t.Fatalf("expected 1 adopted, got %+v", batch)
	}

	// Toggle auto-role for repo.
	code, ar := post("/api/config/auto-role", map[string]any{"space": repo, "toggle": true})
	if code != 200 || ar["value"] != "off" {
		t.Fatalf("auto-role toggle off: %d %+v", code, ar)
	}
	code, ar = post("/api/config/auto-role", map[string]any{"space": repo, "toggle": true})
	if code != 200 || ar["value"] != "on" {
		t.Fatalf("auto-role toggle on: %d %+v", code, ar)
	}
}
