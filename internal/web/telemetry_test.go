package web

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/samhvw8/termctl/internal/harness"
)

func TestWebTelemetryEndpointsAndSSESession(t *testing.T) {
	t.Parallel()
	cp, _, _ := testControlPlane(t)
	srv, err := NewServer(Config{Listen: "127.0.0.1:0", Token: "secret-tok-123"}, cp)
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	// 1. Unauthenticated POST /api/telemetry is rejected (401).
	req, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/telemetry", strings.NewReader(`{"event":"herdr.tab","ok":true}`))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 unauth, got %d", resp.StatusCode)
	}

	// 2. Bad event prefix returns 400.
	req, _ = http.NewRequest(http.MethodPost, ts.URL+"/api/telemetry", strings.NewReader(`{"event":"cli.bad","ok":true}`))
	req.Header.Set("Authorization", "Bearer secret-tok-123")
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 bad prefix, got %d", resp.StatusCode)
	}

	// 3. Valid herdr.tab POST returns 204.
	body, _ := json.Marshal(map[string]any{
		"event":       "herdr.tab",
		"cmd":         "switch",
		"ok":          true,
		"duration_ms": 15,
		"detail":      "tab:board",
	})
	req, _ = http.NewRequest(http.MethodPost, ts.URL+"/api/telemetry", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer secret-tok-123")
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("expected 204, got %d", resp.StatusCode)
	}

	// 4. GET /api/snapshot with X-Termctl-Surface: herdr logs surface="herdr" http.req.
	req, _ = http.NewRequest(http.MethodGet, ts.URL+"/api/snapshot?fleet=0", nil)
	req.Header.Set("Authorization", "Bearer secret-tok-123")
	req.Header.Set("X-Termctl-Surface", "herdr")
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 snapshot, got %d", resp.StatusCode)
	}

	// 5. GET /api/events preserves Flusher and logs sse.session on disconnect.
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	req, _ = http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+"/api/events", nil)
	req.Header.Set("Authorization", "Bearer secret-tok-123")
	req.Header.Set("X-Termctl-Surface", "herdr")
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	br := bufio.NewReader(resp.Body)
	line, err := br.ReadString('\n')
	if err != nil || !strings.HasPrefix(line, "event: ready") {
		cancel()
		resp.Body.Close()
		t.Fatalf("expected SSE ready event, got %q err=%v", line, err)
	}
	cancel()
	resp.Body.Close()

	// Allow handler defer to flush telemetry.jsonl.
	var events []harness.TelemetryEvent
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		events, err = harness.NewTelemetryStore(cp.Root, nil).Read(0)
		if err == nil && len(events) >= 3 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if len(events) < 3 {
		t.Fatalf("expected >=3 telemetry events, got %d (%#v)", len(events), events)
	}
	var gotTab, gotSnap, gotSSE bool
	for _, ev := range events {
		switch ev.Event {
		case "herdr.tab":
			gotTab = ev.Surface == "herdr" && ev.Detail == "tab:board" && ev.OK
		case "http.req":
			if ev.Cmd == "GET/api/snapshot" {
				gotSnap = ev.Surface == "herdr" && ev.HTTPStatus == 200 && ev.OK
			}
		case "sse.session":
			gotSSE = ev.Surface == "herdr" && ev.OK && strings.HasPrefix(ev.Detail, "pushes:")
		}
	}
	if !gotTab || !gotSnap || !gotSSE {
		t.Fatalf("missing expected events: tab=%v snap=%v sse=%v events=%#v", gotTab, gotSnap, gotSSE, events)
	}

	// 6. GET /api/telemetry/summary?days=7 returns aggregated totals without inflating telemetry.
	req, _ = http.NewRequest(http.MethodGet, ts.URL+"/api/telemetry/summary?days=7", nil)
	req.Header.Set("Authorization", "Bearer secret-tok-123")
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 summary, got %d", resp.StatusCode)
	}
	var sum harness.TelemetrySummary
	if err := json.NewDecoder(resp.Body).Decode(&sum); err != nil {
		t.Fatalf("decode summary: %v", err)
	}
	if sum.Total < 3 || sum.BySurface["herdr"] < 3 || sum.Herdr["herdr.tab:tab:board"] != 1 {
		t.Fatalf("unexpected summary: %#v", sum)
	}
}
