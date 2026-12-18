package main

import (
	"bytes"
	"context"
	"crypto"
	"crypto/hmac"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/samhvw8/termctl/internal/channel"
)

func TestTeamsWebhookHMACAndReply(t *testing.T) {
	t.Parallel()
	secret := []byte("super-secret-teams-key")
	var capturedBody string
	replySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var m map[string]any
		_ = json.NewDecoder(r.Body).Decode(&m)
		capturedBody, _ = m["text"].(string)
		w.WriteHeader(http.StatusOK)
	}))
	defer replySrv.Close()

	var out bytes.Buffer
	p := newTeamsPlugin(teamsConfig{
		Mode:            "webhook",
		HMACSecret:      secret,
		ReplyWebhookURL: replySrv.URL,
	}, &out)

	body := `{"id":"act-1","type":"message","text":"<at>Ops</at> status check","from":{"id":"u1","name":"Sam"},"conversation":{"id":"19:conv"},"channelData":{"channel":{"id":"19:chan"}}}`
	mac := hmac.New(sha256.New, secret)
	_, _ = mac.Write([]byte(body))
	sig := "HMAC " + base64.StdEncoding.EncodeToString(mac.Sum(nil))

	// Invalid HMAC rejected 401.
	p.handleHTTP(context.Background(), channel.Frame{
		Type:    "http",
		ID:      "r-bad",
		Headers: map[string]string{"Authorization": "HMAC invalid"},
		Body:    body,
	})
	// Valid HMAC emits inbound + 200.
	p.handleHTTP(context.Background(), channel.Frame{
		Type:    "http",
		ID:      "r-ok",
		Headers: map[string]string{"Authorization": sig},
		Body:    body,
	})
	p.handleSend(context.Background(), channel.Frame{
		Type:     "send",
		OutboxID: "o-1",
		Channel:  "19:chan",
		Text:     "all green",
	})

	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 4 {
		t.Fatalf("expected 4 frames (401 res, inbound, 200 res, ack), got %d: %v", len(lines), lines)
	}
	var resBad, inF, resOK, ackF channel.Frame
	_ = json.Unmarshal([]byte(lines[0]), &resBad)
	_ = json.Unmarshal([]byte(lines[1]), &inF)
	_ = json.Unmarshal([]byte(lines[2]), &resOK)
	_ = json.Unmarshal([]byte(lines[3]), &ackF)
	if resBad.Status != 401 {
		t.Fatalf("expected 401 for bad HMAC, got %d", resBad.Status)
	}
	if inF.Type != "inbound" || inF.Text != "status check" || inF.Channel != "19:chan" {
		t.Fatalf("unexpected inbound frame: %+v", inF)
	}
	if resOK.Status != 200 || ackF.Type != "ack" || capturedBody != "all green" {
		t.Fatalf("unexpected webhook/reply result: resOK=%+v ack=%+v captured=%q", resOK, ackF, capturedBody)
	}
}

func signTestJWT(t *testing.T, priv *rsa.PrivateKey, kid, aud string, exp time.Time) string {
	t.Helper()
	hdr, _ := json.Marshal(map[string]string{"alg": "RS256", "kid": kid})
	pay, _ := json.Marshal(map[string]any{"aud": aud, "exp": exp.Unix(), "nbf": time.Now().Add(-time.Minute).Unix()})
	p0 := base64.RawURLEncoding.EncodeToString(hdr)
	p1 := base64.RawURLEncoding.EncodeToString(pay)
	sum := sha256.Sum256([]byte(p0 + "." + p1))
	sig, err := rsa.SignPKCS1v15(rand.Reader, priv, crypto.SHA256, sum[:])
	if err != nil {
		t.Fatal(err)
	}
	return p0 + "." + p1 + "." + base64.RawURLEncoding.EncodeToString(sig)
}

func TestTeamsBotFrameworkJWTSSRFAndOAuth2Reply(t *testing.T) {
	t.Parallel()
	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	var gotAuth string
	var gotPath string
	apiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/jwks":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"keys": []map[string]string{{
					"kty": "RSA",
					"kid": "k1",
					"n":   base64.RawURLEncoding.EncodeToString(priv.N.Bytes()),
					"e":   base64.RawURLEncoding.EncodeToString(big.NewInt(int64(priv.E)).Bytes()),
				}},
			})
		case r.URL.Path == "/token":
			_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "bf-access-tok", "expires_in": 3600})
		case strings.Contains(r.URL.Path, "/v3/conversations/"):
			gotAuth = r.Header.Get("Authorization")
			gotPath = r.URL.Path
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "reply-1"})
		}
	}))
	defer apiSrv.Close()

	// SSRF protection must block untrusted non-Teams hosts when AllowInsecureURL=false.
	if _, err := validateServiceURL("https://evil.attacker.com", false); err == nil {
		t.Fatal("expected SSRF rejection for https://evil.attacker.com")
	}
	if _, err := validateServiceURL("https://smba.trafficmanager.net/amer/", false); err != nil {
		t.Fatalf("expected valid Teams trafficmanager URL, got %v", err)
	}

	var out bytes.Buffer
	p := newTeamsPlugin(teamsConfig{
		Mode:             "bot",
		AppID:            "app-123",
		AppSecret:        "sec-456",
		JWKSURL:          apiSrv.URL + "/jwks",
		TokenURL:         apiSrv.URL + "/token",
		AllowInsecureURL: true,
	}, &out)

	validJWT := signTestJWT(t, priv, "k1", "app-123", time.Now().Add(time.Hour))
	badAudJWT := signTestJWT(t, priv, "k1", "wrong-aud", time.Now().Add(time.Hour))
	body := `{"id":"act-9","type":"message","text":"ship it","serviceUrl":"` + apiSrv.URL + `","from":{"id":"u9","name":"Sam"},"conversation":{"id":"conv-9"}}`

	p.handleHTTP(context.Background(), channel.Frame{
		Type:    "http",
		ID:      "jwt-bad",
		Headers: map[string]string{"Authorization": "Bearer " + badAudJWT},
		Body:    body,
	})
	p.handleHTTP(context.Background(), channel.Frame{
		Type:    "http",
		ID:      "jwt-ok",
		Headers: map[string]string{"Authorization": "Bearer " + validJWT},
		Body:    body,
	})
	p.handleSend(context.Background(), channel.Frame{
		Type:     "send",
		OutboxID: "o-9",
		Channel:  "conv-9",
		Thread:   "act-9",
		Text:     "shipped",
		Meta:     map[string]string{"service_url": apiSrv.URL, "conversation_id": "conv-9"},
	})

	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 4 {
		t.Fatalf("expected 4 frames, got %d: %v", len(lines), lines)
	}
	var resBad, ackF channel.Frame
	_ = json.Unmarshal([]byte(lines[0]), &resBad)
	_ = json.Unmarshal([]byte(lines[3]), &ackF)
	if resBad.Status != 401 {
		t.Fatalf("expected 401 for wrong aud JWT, got %d", resBad.Status)
	}
	if ackF.Type != "ack" || gotAuth != "Bearer bf-access-tok" || !strings.HasSuffix(gotPath, "/conv-9/activities/act-9") {
		t.Fatalf("unexpected bot framework send: ack=%+v auth=%q path=%q", ackF, gotAuth, gotPath)
	}
}
