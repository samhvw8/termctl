package web

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/samhvw8/termctl/internal/harness"
	"github.com/samhvw8/termctl/internal/term"
	"github.com/samhvw8/termctl/internal/termtest"
)

func TestRawHTTP10SSEAndNewControlEndpoints(t *testing.T) {
	t.Parallel()
	cp, b, p := testControlPlane(t)

	// Seed scope, task, and channel outbox failure.
	notePath := filepath.Join(cp.Root, "lead.md")
	if err := os.MkdirAll(cp.Root, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(notePath, []byte("# backend lead\nAll clear.\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := cp.Registry().Update(func(d *harness.Data) error {
		d.Leases["l-lead"] = &harness.Lease{
			ID:       "l-lead",
			Owner:    "fake:99",
			Pane:     p.ID,
			Scope:    "s-be",
			State:    "active",
			SubDepth: 1,
			Harness:  "claude",
			Progress: &harness.ProgressNote{Text: "tests green", At: 5000},
			Started:  4900,
		}
		d.Scopes["s-be"] = &harness.Scope{
			ID:      "s-be",
			Name:    "backend",
			About:   "note: " + notePath + "; worktype: build",
			Project: "/repo/demo",
			Lease:   "l-lead",
			Created: 4900,
		}
		d.Jobs["t-1"] = &harness.Job{
			ID:      "t-1",
			Lease:   "l-lead",
			Title:   "fix race",
			Status:  "running",
			Started: 4950,
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	if err := cp.Channels().Update(func(d *harness.ChannelsData, now float64) error {
		d.Outbox = append(d.Outbox, &harness.OutboxItem{
			ID:           "o-1",
			ChanID:       "chan:tg1",
			Adapter:      "telegram",
			ExternalChat: "123",
			Text:         "hi",
			Status:       "dead",
			Attempts:     3,
			MaxAttempts:  3,
			LastError:    "timeout",
			CreatedAt:    now,
			UpdatedAt:    now,
		})
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	// Put a real Claude permission dialog on the fake pane.
	b.State[p.ID].Dialog = &termtest.Dialog{
		Body:     "ls -la",
		Options:  []string{"Yes", "Yes, and don't ask again for ls commands", "No"},
		Selected: 1,
	}

	srv, err := NewServer(Config{Listen: "127.0.0.1:0", Token: "tok-123"}, cp)
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	addr := strings.TrimPrefix(ts.URL, "http://")

	// 1. Raw HTTP/1.0 SSE stream (exact pattern used by Herdr mod sse.js).
	conn, err := net.DialTimeout("tcp", addr, 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetReadDeadline(time.Now().Add(4 * time.Second))
	_, err = fmt.Fprintf(conn, "GET /api/events HTTP/1.0\r\nHost: %s\r\nAccept: text/event-stream\r\nAuthorization: Bearer tok-123\r\n\r\n", addr)
	if err != nil {
		t.Fatal(err)
	}
	br := bufio.NewReader(conn)
	statusLine, err := br.ReadString('\n')
	if err != nil || !strings.Contains(statusLine, "200") {
		t.Fatalf("SSE HTTP/1.0 status = %q err=%v", statusLine, err)
	}
	sawReady := false
	for i := 0; i < 20; i++ {
		line, err := br.ReadString('\n')
		if err != nil {
			t.Fatalf("reading SSE headers/ready: %v", err)
		}
		if strings.HasPrefix(line, "event: ready") {
			sawReady = true
			break
		}
	}
	if !sawReady {
		t.Fatal("did not see event: ready on HTTP/1.0 SSE")
	}

	// Trigger a change in inbox.json and confirm changed[] mentions it.
	if _, err := cp.Inbox().Ask(harness.AskOpts{Title: "Check SSE", Risk: "low"}); err != nil {
		t.Fatal(err)
	}
	sawChange := false
	for i := 0; i < 20; i++ {
		line, err := br.ReadString('\n')
		if err != nil {
			t.Fatalf("waiting for SSE change: %v", err)
		}
		if strings.Contains(line, `"inbox.json"`) {
			sawChange = true
			break
		}
	}
	if !sawChange {
		t.Fatal("expected SSE change payload naming inbox.json")
	}

	// 2. Toggle coordinator on via API.
	reqBody := bytes.NewBufferString(`{"pane":"` + p.ID + `","active":true,"note":"` + notePath + `","project":"/repo/demo"}`)
	req, _ := http.NewRequest("POST", ts.URL+"/api/coordinators/toggle", reqBody)
	req.Header.Set("Authorization", "Bearer tok-123")
	resp, err := http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("toggle coordinator: resp=%v err=%v", resp, err)
	}
	resp.Body.Close()

	// 3. Snapshot ?fleet=0 excludes fleet but includes coordinators/scopes/tasks/channels.
	snapReq, _ := http.NewRequest("GET", ts.URL+"/api/snapshot?fleet=0", nil)
	snapReq.Header.Set("Authorization", "Bearer tok-123")
	snapResp, err := http.DefaultClient.Do(snapReq)
	if err != nil || snapResp.StatusCode != 200 {
		t.Fatalf("snapshot fleet=0: resp=%v err=%v", snapResp, err)
	}
	var snap harness.ControlSnapshot
	if err := json.NewDecoder(snapResp.Body).Decode(&snap); err != nil {
		t.Fatal(err)
	}
	snapResp.Body.Close()
	if snap.FleetIncluded || len(snap.Fleet) != 0 {
		t.Fatalf("expected fleet excluded, got included=%v len=%d", snap.FleetIncluded, len(snap.Fleet))
	}
	if len(snap.Coordinators) != 1 || len(snap.Scopes) != 1 || len(snap.Tasks) != 1 {
		t.Fatalf("expected 1 coord/scope/task, got %d/%d/%d", len(snap.Coordinators), len(snap.Scopes), len(snap.Tasks))
	}
	if snap.Scopes[0].Note != notePath || snap.Scopes[0].LastProgress != "tests green" {
		t.Fatalf("unexpected scope summary: %+v", snap.Scopes[0])
	}
	if snap.Channels.FailedOutbox != 1 || snap.Channels.LastError != "timeout" {
		t.Fatalf("unexpected channel health: %+v", snap.Channels)
	}

	// 4. Snapshot ?fleet=1 includes fleet.
	snapReq2, _ := http.NewRequest("GET", ts.URL+"/api/snapshot?fleet=1", nil)
	snapReq2.Header.Set("Authorization", "Bearer tok-123")
	snapResp2, err := http.DefaultClient.Do(snapReq2)
	if err != nil || snapResp2.StatusCode != 200 {
		t.Fatalf("snapshot fleet=1: resp=%v err=%v", snapResp2, err)
	}
	var snap2 harness.ControlSnapshot
	if err := json.NewDecoder(snapResp2.Body).Decode(&snap2); err != nil {
		t.Fatal(err)
	}
	snapResp2.Body.Close()
	if !snap2.FleetIncluded || len(snap2.Fleet) != 1 {
		t.Fatalf("expected fleet included with 1 pane, got included=%v len=%d", snap2.FleetIncluded, len(snap2.Fleet))
	}

	// 5. Dialog inspect returns parsed choices and persist flags.
	inspReq, _ := http.NewRequest("GET", ts.URL+"/api/dialogs/"+url.PathEscape(p.ID)+"/inspect", nil)
	inspReq.Header.Set("Authorization", "Bearer tok-123")
	inspResp, err := http.DefaultClient.Do(inspReq)
	if err != nil || inspResp.StatusCode != 200 {
		t.Fatalf("dialog inspect: resp=%v err=%v", inspResp, err)
	}
	var insp harness.DialogInspectResult
	if err := json.NewDecoder(inspResp.Body).Decode(&insp); err != nil {
		t.Fatal(err)
	}
	inspResp.Body.Close()
	if insp.Dialog == nil || len(insp.Dialog.Options) < 2 || !insp.Dialog.Options[1].Persist {
		t.Fatalf("unexpected inspected dialog: %+v", insp)
	}

	// 6. Note read allows allowed root and refuses /etc/passwd.
	noteReq, _ := http.NewRequest("GET", ts.URL+"/api/notes/read?path="+url.QueryEscape(notePath), nil)
	noteReq.Header.Set("Authorization", "Bearer tok-123")
	noteResp, err := http.DefaultClient.Do(noteReq)
	if err != nil || noteResp.StatusCode != 200 {
		t.Fatalf("note read allowed: resp=%v err=%v", noteResp, err)
	}
	var noteBody map[string]string
	if err := json.NewDecoder(noteResp.Body).Decode(&noteBody); err != nil {
		t.Fatal(err)
	}
	noteResp.Body.Close()
	if !strings.Contains(noteBody["content"], "All clear.") {
		t.Fatalf("unexpected note body: %+v", noteBody)
	}

	badReq, _ := http.NewRequest("GET", ts.URL+"/api/notes/read?path="+url.QueryEscape("/etc/passwd"), nil)
	badReq.Header.Set("Authorization", "Bearer tok-123")
	badResp, err := http.DefaultClient.Do(badReq)
	if err != nil || badResp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for /etc/passwd, got resp=%v err=%v", badResp, err)
	}
	badResp.Body.Close()
}

func TestCoordinatorToggleOffEmitsEmptySnapshotArray(t *testing.T) {
	t.Parallel()
	cp, _, p := testControlPlane(t)
	srv, err := NewServer(Config{Listen: "127.0.0.1:0", Token: "tok-toggle"}, cp)
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	toggle := func(active bool) {
		t.Helper()
		payload := fmt.Sprintf(`{"pane":%q,"active":%v,"project":"/repo/demo"}`, p.ID, active)
		req, _ := http.NewRequest("POST", ts.URL+"/api/coordinators/toggle", strings.NewReader(payload))
		req.Header.Set("Authorization", "Bearer tok-toggle")
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil || resp.StatusCode != http.StatusOK {
			t.Fatalf("toggle(%v): resp=%v err=%v", active, resp, err)
		}
		resp.Body.Close()
	}

	getSnap := func() string {
		t.Helper()
		req, _ := http.NewRequest("GET", ts.URL+"/api/snapshot?fleet=0", nil)
		req.Header.Set("Authorization", "Bearer tok-toggle")
		resp, err := http.DefaultClient.Do(req)
		if err != nil || resp.StatusCode != http.StatusOK {
			t.Fatalf("snapshot: resp=%v err=%v", resp, err)
		}
		defer resp.Body.Close()
		raw, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}

	toggle(true)
	rawOn := getSnap()
	var snapOn harness.ControlSnapshot
	if err := json.Unmarshal([]byte(rawOn), &snapOn); err != nil {
		t.Fatal(err)
	}
	if len(snapOn.Coordinators) != 1 || snapOn.Coordinators[0].Pane != p.ID {
		t.Fatalf("expected 1 coordinator after toggle ON, got %#v", snapOn.Coordinators)
	}

	toggle(false)
	rawOff := getSnap()
	if !strings.Contains(rawOff, `"coordinators":[]`) {
		t.Fatalf("expected empty coordinators array in snapshot JSON after toggle OFF, got: %s", rawOff)
	}
}

func TestCoordinatorMultiHierarchyAPI(t *testing.T) {
	t.Parallel()
	cp, _, p := testControlPlane(t)
	srv, err := NewServer(Config{Listen: "127.0.0.1:0", Token: "tok-multi"}, cp)
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	postToggle := func(body string) map[string]any {
		t.Helper()
		req, _ := http.NewRequest("POST", ts.URL+"/api/coordinators/toggle", strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer tok-multi")
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil || resp.StatusCode != http.StatusOK {
			t.Fatalf("toggle %s: resp=%v err=%v", body, resp, err)
		}
		defer resp.Body.Close()
		var out map[string]any
		if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	getCoords := func() []*harness.Coordinator {
		t.Helper()
		req, _ := http.NewRequest("GET", ts.URL+"/api/snapshot?fleet=0", nil)
		req.Header.Set("Authorization", "Bearer tok-multi")
		resp, err := http.DefaultClient.Do(req)
		if err != nil || resp.StatusCode != http.StatusOK {
			t.Fatalf("snapshot: resp=%v err=%v", resp, err)
		}
		defer resp.Body.Close()
		var snap harness.ControlSnapshot
		if err := json.NewDecoder(resp.Body).Decode(&snap); err != nil {
			t.Fatal(err)
		}
		return snap.Coordinators
	}

	// Create Lead Router on p.ID and Sub-Coordinator on p2.
	p2 := "fake:sub2"
	postToggle(fmt.Sprintf(`{"pane":%q,"active":true,"name":"router","lead":true,"project":"/ws"}`, p.ID))
	postToggle(fmt.Sprintf(`{"pane":%q,"active":true,"name":"growtrics","parent":%q,"project":"/ws/growtrics"}`, p2, p.ID))

	coords := getCoords()
	if len(coords) != 2 || !coords[0].Lead || coords[0].Pane != p.ID || coords[1].Parent != p.ID || coords[1].Name != "growtrics" {
		t.Fatalf("unexpected hierarchy snapshot: %+v", coords)
	}

	// Detach parent explicitly with "parent": "".
	postToggle(fmt.Sprintf(`{"pane":%q,"active":true,"parent":""}`, p2))
	coords = getCoords()
	if coords[1].Parent != "" {
		t.Fatalf("expected parent detached, got: %+v", coords[1])
	}

	// Promote p2 to Lead -> clears Lead on p.ID and sorts p2 first.
	postToggle(fmt.Sprintf(`{"pane":%q,"active":true,"lead":true}`, p2))
	coords = getCoords()
	if len(coords) != 2 || coords[0].Pane != p2 || !coords[0].Lead || coords[1].Lead {
		t.Fatalf("expected single lead swap to %s, got: %+v", p2, coords)
	}
}

func TestEmptyInboxAndBoardEmitEmptySnapshotArrays(t *testing.T) {
	t.Parallel()
	cp, b, p := testControlPlane(t)
	b.State[p.ID].Dialog = &termtest.Dialog{
		Body:     "Run rm -rf tmp/?",
		Options:  []string{"Yes", "No"},
		Selected: 1,
	}
	lines, err := b.Capture(p, 40)
	if err != nil {
		t.Fatal(err)
	}
	dlg := harness.ForProcess("claude").ReadDialog(lines)
	if dlg == nil {
		t.Fatal("expected claude dialog on fake pane")
	}
	if err := cp.Registry().Update(func(d *harness.Data) error {
		d.Leases["l-dlg"] = &harness.Lease{
			ID:      "l-dlg",
			Owner:   "fake:99",
			Pane:    p.ID,
			Scope:   "s-dlg",
			State:   "active",
			Harness: "claude",
			Started: 4900,
			Dialog: &harness.DialogMark{
				Fingerprint: dlg.Fingerprint,
				Question:    dlg.Question,
				Since:       5000,
			},
		}
		d.Scopes["s-dlg"] = &harness.Scope{
			ID:      "s-dlg",
			Name:    "dlg-scope",
			Project: "/repo/demo",
			Lease:   "l-dlg",
			Created: 4900,
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	asked, err := cp.Inbox().Ask(harness.AskOpts{
		Title:   "Approve deploy?",
		Project: "/repo/demo",
	})
	if err != nil {
		t.Fatal(err)
	}
	item, err := cp.Board().Post(harness.BoardPostOpts{
		Title:   "Fix widget",
		Oracle:  "go test ./...",
		Project: "/repo/demo",
	})
	if err != nil {
		t.Fatal(err)
	}

	srv, err := NewServer(Config{Listen: "127.0.0.1:0", Token: "tok-empty"}, cp)
	if err != nil {
		t.Fatal(err)
	}
	h := srv.Handler()

	doGet := func(path string) string {
		t.Helper()
		req := httptest.NewRequest("GET", "http://127.0.0.1"+path, nil)
		req.Header.Set("Authorization", "Bearer tok-empty")
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, req)
		if rr.Code != http.StatusOK {
			t.Fatalf("GET %s: status=%d body=%s", path, rr.Code, rr.Body.String())
		}
		return rr.Body.String()
	}

	// Initially snapshot contains both inbox items (dialog + ask) and 1 board item.
	rawBefore := doGet("/api/snapshot?fleet=1")
	var snapBefore harness.ControlSnapshot
	if err := json.Unmarshal([]byte(rawBefore), &snapBefore); err != nil {
		t.Fatal(err)
	}
	if len(snapBefore.Inbox) != 2 || len(snapBefore.Board) != 1 {
		t.Fatalf("before: got inbox=%d board=%d, want 2 and 1", len(snapBefore.Inbox), len(snapBefore.Board))
	}

	// Simulate user answering the dialog directly in the terminal (input line returns).
	b.State[p.ID].Dialog = nil
	b.State[p.ID].Input = ""

	// Inspecting the dialog must return dialog:null AND clear the stale DialogMark in registry.json.
	rawInspect := doGet("/api/dialogs/dlg-scope/inspect")
	var insp harness.DialogInspectResult
	if err := json.Unmarshal([]byte(rawInspect), &insp); err != nil {
		t.Fatal(err)
	}
	if insp.Dialog != nil {
		t.Fatalf("expected nil dialog after passing in terminal, got %+v", insp.Dialog)
	}
	dAfterInspect, err := cp.Registry().Read()
	if err != nil {
		t.Fatal(err)
	}
	if dAfterInspect.Leases["l-dlg"].Dialog != nil {
		t.Fatalf("expected InspectDialog to clear stale DialogMark, still got %+v", dAfterInspect.Leases["l-dlg"].Dialog)
	}

	// Dismiss the ask and complete the board item.
	if _, err := cp.DismissAsk(asked.ID, "test"); err != nil {
		t.Fatal(err)
	}
	if _, err := cp.ReleaseBoard(item.ID, "done", "verified"); err != nil {
		t.Fatal(err)
	}

	// Empty inbox and board must serialize as [] (never null), so clients clear stale UI state.
	rawAfter := doGet("/api/snapshot?fleet=1")
	if !strings.Contains(rawAfter, `"inbox":[]`) {
		t.Fatalf("expected empty inbox array in snapshot JSON, got: %s", rawAfter)
	}
	if !strings.Contains(rawAfter, `"board":[]`) {
		t.Fatalf("expected empty board array in snapshot JSON, got: %s", rawAfter)
	}
	if strings.Contains(rawAfter, `"fleet":null`) {
		t.Fatalf("expected non-null fleet array when fleet=1, got: %s", rawAfter)
	}
}

func TestHerdrBoardLifecycleSnapshotAndLastClaim(t *testing.T) {
	t.Parallel()
	cp, _, _ := testControlPlane(t)
	srv, err := NewServer(Config{Listen: "127.0.0.1:0", Token: "tok-board"}, cp)
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	doReq := func(method, path, body string) (int, []byte) {
		t.Helper()
		var r io.Reader
		if body != "" {
			r = strings.NewReader(body)
		}
		req, _ := http.NewRequest(method, ts.URL+path, r)
		req.Header.Set("Authorization", "Bearer tok-board")
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("%s %s: %v", method, path, err)
		}
		defer resp.Body.Close()
		raw, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatal(err)
		}
		return resp.StatusCode, raw
	}

	// 1. POST /api/board with exact mod payload.
	code, raw := doReq("POST", "/api/board", `{"title":"Add last_claim","oracle":"go test ./...","paths":["internal/harness/board.go"],"risk":"medium","spec":"keep last worker","project":"/repo/demo"}`)
	if code != http.StatusCreated {
		t.Fatalf("post board: status=%d body=%s", code, raw)
	}
	var posted harness.BoardItem
	if err := json.Unmarshal(raw, &posted); err != nil {
		t.Fatal(err)
	}

	// 2. Claim as hc:t1.
	if _, err := cp.Board().Claim(posted.ID, harness.BoardClaimOpts{Owner: "hc:t1", OwnerName: "worker-1", TaskID: "t123456"}); err != nil {
		t.Fatal(err)
	}

	// 3. Releasing a live claim with force:false must return 409 Conflict.
	code, raw = doReq("POST", "/api/board/"+posted.ID+"/release", `{"status":"open","force":false}`)
	if code != http.StatusConflict {
		t.Fatalf("expected 409 for force:false release on live claim, got status=%d body=%s", code, raw)
	}

	// 4. Releasing with force:true returns 200 and clears Claim & LastClaim.
	code, raw = doReq("POST", "/api/board/"+posted.ID+"/release", `{"status":"open","force":true}`)
	if code != http.StatusOK {
		t.Fatalf("force release: status=%d body=%s", code, raw)
	}
	var reopened harness.BoardItem
	if err := json.Unmarshal(raw, &reopened); err != nil {
		t.Fatal(err)
	}
	if reopened.Status != "open" || reopened.Claim != nil || reopened.LastClaim != nil {
		t.Fatalf("expected open with nil claim/last_claim, got %+v", reopened)
	}

	// 5. Re-claim and release to verify -> preserves last_claim.
	if _, err := cp.Board().Claim(posted.ID, harness.BoardClaimOpts{Owner: "hc:t1", OwnerName: "worker-1", TaskID: "t123456"}); err != nil {
		t.Fatal(err)
	}
	if _, err := cp.Board().Release(posted.ID, harness.BoardReleaseOpts{Owner: "hc:t1", Status: "verify", Summary: "ready", Evidence: "pass"}); err != nil {
		t.Fatal(err)
	}

	// Also add an answered ask to verify board=all keeps inbox pending-only.
	answeredAsk, err := cp.Inbox().Ask(harness.AskOpts{Title: "Old ask", Project: "/repo/demo"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cp.DismissAsk(answeredAsk.ID, "test"); err != nil {
		t.Fatal(err)
	}

	// 6. GET /api/snapshot?fleet=0&board=all returns verify item with last_claim and empty inbox.
	code, raw = doReq("GET", "/api/snapshot?fleet=0&board=all", "")
	if code != http.StatusOK {
		t.Fatalf("snapshot board=all: status=%d body=%s", code, raw)
	}
	var snap harness.ControlSnapshot
	if err := json.Unmarshal(raw, &snap); err != nil {
		t.Fatal(err)
	}
	if len(snap.Board) != 1 || snap.Board[0].Claim != nil || snap.Board[0].LastClaim == nil || snap.Board[0].LastClaim.Owner != "hc:t1" {
		t.Fatalf("expected verify item with last_claim hc:t1, got %+v", snap.Board)
	}
	if len(snap.Inbox) != 0 {
		t.Fatalf("expected board=all to keep inbox pending-only, got %d inbox items", len(snap.Inbox))
	}

	// 7. Mark done.
	code, raw = doReq("POST", "/api/board/"+posted.ID+"/release", `{"status":"done","force":true}`)
	if code != http.StatusOK {
		t.Fatalf("mark done: status=%d body=%s", code, raw)
	}

	// 8. Default snapshot omits done; board=all includes done with last_claim.
	_, rawDefault := doReq("GET", "/api/snapshot?fleet=0", "")
	var snapDefault harness.ControlSnapshot
	if err := json.Unmarshal(rawDefault, &snapDefault); err != nil {
		t.Fatal(err)
	}
	if len(snapDefault.Board) != 0 {
		t.Fatalf("expected default snapshot to omit done item, got %+v", snapDefault.Board)
	}
	_, rawAll := doReq("GET", "/api/snapshot?fleet=0&board=all", "")
	var snapAll harness.ControlSnapshot
	if err := json.Unmarshal(rawAll, &snapAll); err != nil {
		t.Fatal(err)
	}
	if len(snapAll.Board) != 1 || snapAll.Board[0].Status != "done" || snapAll.Board[0].LastClaim == nil || snapAll.Board[0].LastClaim.Owner != "hc:t1" {
		t.Fatalf("expected board=all to include done item with last_claim, got %+v", snapAll.Board)
	}
}

func TestArchiveAndGCEndpointsAndAutoGC(t *testing.T) {
	t.Parallel()
	cp, b, p := testControlPlane(t)
	cp.Clock = &termtest.Clock{T: 1_700_000_000}
	now := cp.Clock.Now()
	day := float64(24 * time.Hour / time.Second)
	if err := cp.Registry().Update(func(d *harness.Data) error {
		d.Leases["l1"] = &harness.Lease{ID: "l1", Owner: p.ID, Pane: p.ID, Job: "t1", State: "active", Started: now - 10*day, Ended: now - 10*day}
		d.Jobs["t1"] = &harness.Job{ID: "t1", Lease: "l1", Title: "old done", Status: "done", Started: now - 10*day, Ended: now - 10*day}
		d.Leases["l2"] = &harness.Lease{ID: "l2", Owner: p.ID, Pane: p.ID, Job: "t2", State: "active", Started: now - 100}
		d.Jobs["t2"] = &harness.Job{ID: "t2", Lease: "l2", Title: "fresh done", Status: "done", Started: now - 100}
		d.Leases["l3"] = &harness.Lease{ID: "l3", Owner: p.ID, Pane: p.ID, Job: "t3", State: "ended", Started: now - 100, Ended: now - 100}
		d.Jobs["t3"] = &harness.Job{ID: "t3", Lease: "l3", Title: "fresh lost", Status: "lost", Started: now - 100, Ended: now - 100}
		d.Leases["ls"] = &harness.Lease{ID: "ls", Owner: p.ID, Pane: p.ID, Scope: "s1", State: "active", Started: now - 100}
		d.Scopes["s1"] = &harness.Scope{ID: "s1", Name: "api-lead", Project: "/repo/demo", Lease: "ls", Created: now - 100}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	archDur := 7 * 24 * time.Hour
	srv, err := NewServer(Config{
		Listen:             "127.0.0.1:0",
		Token:              "tok-gc",
		AutoGCInterval:     25 * time.Millisecond,
		GCArchiveAfterFunc: func() time.Duration { return archDur },
		GCPurgeAfterFunc:   func() time.Duration { return 30 * 24 * time.Hour },
	}, cp)
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	addrCh := make(chan string, 1)
	doneCh := make(chan struct{})
	go func() {
		defer close(doneCh)
		_ = srv.ListenAndServe(ctx, func(addr string) { addrCh <- addr })
	}()
	defer func() {
		cancel()
		<-doneCh
	}()
	baseURL := "http://" + <-addrCh

	// Wait briefly for AutoGC to archive t1 (10d old) while leaving t2/t3 open.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		d, err := cp.Registry().Read()
		if err == nil && d.Jobs["t1"] != nil && d.Jobs["t1"].Closed {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	d, err := cp.Registry().Read()
	if err != nil {
		t.Fatal(err)
	}
	if !d.Jobs["t1"].Closed {
		t.Fatalf("expected AutoGC to archive 10d-old done task t1")
	}
	if d.Jobs["t2"].Closed || d.Jobs["t3"].Closed {
		t.Fatalf("expected AutoGC to keep fresh tasks t2/t3 open")
	}

	doPost := func(path, body string) (int, []byte) {
		t.Helper()
		req, _ := http.NewRequest("POST", baseURL+path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer tok-gc")
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, raw
	}

	if code, raw := doPost("/api/tasks/t2/archive", `{}`); code != http.StatusOK {
		t.Fatalf("archive t2: %d %s", code, raw)
	}
	if code, raw := doPost("/api/tasks/archive-settled", `{}`); code != http.StatusOK {
		t.Fatalf("archive-settled: %d %s", code, raw)
	}
	if code, raw := doPost("/api/scopes/s1/archive", `{}`); code != http.StatusOK {
		t.Fatalf("archive scope s1: %d %s", code, raw)
	}
	if code, raw := doPost("/api/state/gc", `{"dry_run":true}`); code != http.StatusOK {
		t.Fatalf("state gc dry_run: %d %s", code, raw)
	}
	d, _ = cp.Registry().Read()
	if !d.Jobs["t2"].Closed || !d.Jobs["t3"].Closed || !d.Scopes["s1"].Dropped {
		t.Fatalf("expected t2, t3 closed and s1 dropped, got t2=%v t3=%v s1=%v",
			d.Jobs["t2"].Closed, d.Jobs["t3"].Closed, d.Scopes["s1"].Dropped)
	}
	if b.Has("close", p.ID) {
		t.Fatalf("API archive/GC must never close live panes")
	}
}

type stoppedWebBackend struct {
	*termtest.Fake
	name string
}

func (s *stoppedWebBackend) Name() string                      { return s.name }
func (s *stoppedWebBackend) Available() bool                   { return false }
func (s *stoppedWebBackend) ConfirmedStopped() (bool, map[string]string) { return true, map[string]string{} }

func TestServerLiveGCPrunesStoppedCoordinator(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	clk := &termtest.Clock{T: 1_700_000_000}
	now := clk.Now()

	cp := harness.NewControlPlane(dir, "", clk)
	cp.Factory = func(string, map[string]string) (term.Backend, error) {
		return &stoppedWebBackend{Fake: termtest.New(nil, nil), name: "iterm2"}, nil
	}
	if err := cp.Registry().Update(func(d *harness.Data) error {
		d.Coordinators = map[string]*harness.Coordinator{
			"iterm2:dead1": {Pane: "iterm2:dead1", Started: now - 120},
			"hc:keep1":     {Pane: "hc:keep1", Started: now - 120},
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	srv, err := NewServer(Config{
		Listen:         "127.0.0.1:0",
		LiveGCInterval: 40 * time.Millisecond,
	}, cp)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	errCh := make(chan error, 1)
	go func() {
		errCh <- srv.ListenAndServe(ctx, nil)
	}()

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		d, err := cp.Registry().Read()
		if err == nil && d.Coordinators["iterm2:dead1"] == nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	d, err := cp.Registry().Read()
	if err != nil {
		t.Fatal(err)
	}
	if d.Coordinators["iterm2:dead1"] != nil {
		t.Fatalf("expected LiveGC to prune dead coordinator iterm2:dead1")
	}
	if d.Coordinators["hc:keep1"] == nil {
		t.Fatalf("expected LiveGC to keep unrelated coordinator hc:keep1")
	}

	// Subsequent clean ticks must not rewrite registry.json.
	regPath := filepath.Join(dir, "registry.json")
	stBefore, err := os.Stat(regPath)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(120 * time.Millisecond)
	stAfter, err := os.Stat(regPath)
	if err != nil {
		t.Fatal(err)
	}
	if !stAfter.ModTime().Equal(stBefore.ModTime()) {
		t.Fatalf("registry.json rewritten on clean LiveGC ticks: before=%v after=%v", stBefore.ModTime(), stAfter.ModTime())
	}

	cancel()
	if err := <-errCh; err != nil {
		t.Fatalf("server exited with error: %v", err)
	}
}

type blockingWebProbeBackend struct {
	*termtest.Fake
	name    string
	started chan struct{}
	release chan struct{}
}

func (b *blockingWebProbeBackend) Name() string    { return b.name }
func (b *blockingWebProbeBackend) Available() bool { return true }
func (b *blockingWebProbeBackend) ListPanes() ([]*term.Pane, error) {
	select {
	case b.started <- struct{}{}:
	default:
	}
	<-b.release
	return nil, nil
}

func TestServerLiveGCShutdownCancelsSlowProbe(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	clk := &termtest.Clock{T: 1_700_000_000}
	now := clk.Now()

	b := &blockingWebProbeBackend{
		Fake:    termtest.New(nil, nil),
		name:    "iterm2",
		started: make(chan struct{}, 1),
		release: make(chan struct{}),
	}
	defer close(b.release)

	cp := harness.NewControlPlane(dir, "", clk)
	cp.Factory = func(string, map[string]string) (term.Backend, error) { return b, nil }
	if err := cp.Registry().Update(func(d *harness.Data) error {
		d.Coordinators = map[string]*harness.Coordinator{
			"iterm2:slow": {Pane: "iterm2:slow", Started: now - 120},
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	srv, err := NewServer(Config{
		Listen:         "127.0.0.1:0",
		LiveGCInterval: 20 * time.Millisecond,
	}, cp)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	errCh := make(chan error, 1)
	go func() {
		errCh <- srv.ListenAndServe(ctx, nil)
	}()

	select {
	case <-b.started:
	case <-time.After(2 * time.Second):
		cancel()
		t.Fatal("timed out waiting for LiveGC probe to start")
	}

	start := time.Now()
	cancel()
	select {
	case err := <-errCh:
		if err != nil {
			t.Fatalf("server exited with error: %v", err)
		}
	case <-time.After(500 * time.Millisecond):
		t.Fatal("server shutdown blocked on slow LiveGC probe")
	}
	if time.Since(start) > 500*time.Millisecond {
		t.Fatalf("shutdown took %v, want <= 500ms", time.Since(start))
	}
}
