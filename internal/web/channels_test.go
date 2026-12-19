package web

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/samhvw8/termctl/internal/harness"
)

type fakeWebhookForwarder struct {
	handlers map[string]func(WebhookRequest) (WebhookResponse, error)
}

func (f fakeWebhookForwarder) HandleWebhook(_ context.Context, adapter string, req WebhookRequest) (WebhookResponse, error) {
	fn := f.handlers[adapter]
	if fn == nil {
		return WebhookResponse{}, ErrUnknownWebhook
	}
	return fn(req)
}

func TestChannelHTTPSSEShapeAndWebhookIngress(t *testing.T) {
	t.Parallel()
	cp, b, p := testControlPlane(t)
	if err := cp.Channels().SetRoute(harness.ChannelRoute{
		Adapter:      "slack",
		TargetPane:   p.ID,
		AllowedUsers: []string{"U1"},
	}); err != nil {
		t.Fatal(err)
	}

	wh := fakeWebhookForwarder{
		handlers: map[string]func(WebhookRequest) (WebhookResponse, error){
			"teams": func(req WebhookRequest) (WebhookResponse, error) {
				return WebhookResponse{Status: 200, Body: `{"text":"accepted:` + req.Body + `"}`}, nil
			},
		},
	}

	srv, err := NewServer(Config{
		Listen:      "127.0.0.1:0",
		Token:       "tok-ch",
		RequireAuth: true,
		Webhook:     wh,
	}, cp)
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	// 1. /api/channels/* requires auth (401 without token).
	rUnauth, err := http.Get(ts.URL + "/api/channels")
	if err != nil {
		t.Fatal(err)
	}
	rUnauth.Body.Close()
	if rUnauth.StatusCode != 401 {
		t.Fatalf("expected 401 unauthenticated GET /api/channels, got %d", rUnauth.StatusCode)
	}

	doAuthed := func(method, path, body string) *http.Response {
		t.Helper()
		req, err := http.NewRequest(method, ts.URL+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer tok-ch")
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}

	// 2. Shape 2 inbound pushes to supervisor pane with chan:<id> tag.
	rIn := doAuthed("POST", "/api/channels/inbound", `{"adapter":"slack","channel":"C1","user_id":"U1","user_name":"Sam","text":"check logs","event_id":"ev1"}`)
	var inOut struct {
		Thread harness.ChannelThread `json:"thread"`
	}
	_ = json.NewDecoder(rIn.Body).Decode(&inOut)
	rIn.Body.Close()
	if rIn.StatusCode != 200 || !strings.HasPrefix(inOut.Thread.ID, "chan:slack-") {
		t.Fatalf("inbound failed: status=%d out=%+v", rIn.StatusCode, inOut)
	}
	if got := strings.Join(b.Texts(p.ID), "\n"); !strings.Contains(got, "check logs") || !strings.Contains(got, inOut.Thread.ID) {
		t.Fatalf("expected inbound queued & flushed to pane, got %q", got)
	}

	// 3. Connect SSE outbox stream, enqueue reply, receive outbox event, claim, nack, claim, ack.
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	sseReq, _ := http.NewRequestWithContext(ctx, "GET", ts.URL+"/api/channels/outbox/stream?adapter=slack", nil)
	sseReq.Header.Set("Authorization", "Bearer tok-ch")
	sseResp, err := http.DefaultClient.Do(sseReq)
	if err != nil {
		t.Fatal(err)
	}
	defer sseResp.Body.Close()
	sc := bufio.NewScanner(sseResp.Body)
	if !sc.Scan() || !strings.Contains(sc.Text(), "event: ready") {
		t.Fatalf("expected SSE ready, got %q", sc.Text())
	}

	outItem, err := cp.Channels().EnqueueOutbound(harness.OutboundOpts{
		ChanID: inOut.Thread.ID,
		Text:   "logs look clean",
		From:   "supervisor",
	})
	if err != nil {
		t.Fatal(err)
	}

	sawOutbox := false
	for sc.Scan() {
		if strings.Contains(sc.Text(), "event: outbox") {
			sawOutbox = true
			break
		}
	}
	if !sawOutbox {
		t.Fatalf("did not receive outbox SSE event (err=%v)", sc.Err())
	}

	rClaim := doAuthed("POST", "/api/channels/outbox/claim", `{"adapter":"slack","lease_sec":60}`)
	var claimRes struct {
		Item *harness.OutboxItem `json:"item"`
	}
	_ = json.NewDecoder(rClaim.Body).Decode(&claimRes)
	rClaim.Body.Close()
	if rClaim.StatusCode != 200 || claimRes.Item == nil || claimRes.Item.ID != outItem.ID {
		t.Fatalf("claim failed: %d %+v", rClaim.StatusCode, claimRes)
	}

	// Missing/zero claim_seq must be refused with 409 Conflict (CodeGuard).
	rNoSeq := doAuthed("POST", fmt.Sprintf("/api/channels/outbox/%s/ack", outItem.ID), `{}`)
	rNoSeq.Body.Close()
	if rNoSeq.StatusCode != http.StatusConflict {
		t.Fatalf("expected 409 when claim_seq missing on ack, got %d", rNoSeq.StatusCode)
	}
	rNoSeqNack := doAuthed("POST", fmt.Sprintf("/api/channels/outbox/%s/nack", outItem.ID), `{"error":"boom"}`)
	rNoSeqNack.Body.Close()
	if rNoSeqNack.StatusCode != http.StatusConflict {
		t.Fatalf("expected 409 when claim_seq missing on nack, got %d", rNoSeqNack.StatusCode)
	}
	// Stale claim_seq must be refused with 409 Conflict without disturbing the live claim.
	rStale := doAuthed("POST", fmt.Sprintf("/api/channels/outbox/%s/ack", outItem.ID), fmt.Sprintf(`{"claim_seq":%d}`, claimRes.Item.ClaimSeq+99))
	rStale.Body.Close()
	if rStale.StatusCode != http.StatusConflict {
		t.Fatalf("expected 409 for stale claim_seq on ack, got %d", rStale.StatusCode)
	}

	rAck := doAuthed("POST", fmt.Sprintf("/api/channels/outbox/%s/ack", outItem.ID), fmt.Sprintf(`{"claim_seq":%d}`, claimRes.Item.ClaimSeq))
	rAck.Body.Close()
	if rAck.StatusCode != 200 {
		t.Fatalf("ack failed: %d", rAck.StatusCode)
	}
	sent, err := cp.Channels().ListOutbox("slack", "sent")
	if err != nil || len(sent) != 1 || sent[0].ID != outItem.ID {
		t.Fatalf("expected outbox sent, got %+v err=%v", sent, err)
	}

	// 4. Webhook ingress routes to registered adapter and returns 404 for unknown adapter.
	rHook, err := http.Post(ts.URL+"/hooks/teams", "application/json", strings.NewReader("ping"))
	if err != nil || rHook.StatusCode != 200 {
		t.Fatalf("webhook teams failed: %v %v", err, rHook)
	}
	rHook.Body.Close()

	rMissing, err := http.Post(ts.URL+"/hooks/unknown", "application/json", strings.NewReader("ping"))
	if err != nil {
		t.Fatal(err)
	}
	rMissing.Body.Close()
	if rMissing.StatusCode != 404 {
		t.Fatalf("expected 404 for unknown webhook adapter, got %d", rMissing.StatusCode)
	}
}
