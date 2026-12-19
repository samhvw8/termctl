package main

import (
	"context"
	"crypto"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

const defaultBotJWKSURL = "https://login.botframework.com/v1/.well-known/keys"

type jwksCache struct {
	mu      sync.Mutex
	url     string
	client  *http.Client
	keys    map[string]*rsa.PublicKey
	fetched time.Time
}

func newJWKSCache(jwksURL string) *jwksCache {
	if jwksURL == "" {
		jwksURL = defaultBotJWKSURL
	}
	return &jwksCache{
		url:    jwksURL,
		client: &http.Client{Timeout: 8 * time.Second},
		keys:   map[string]*rsa.PublicKey{},
	}
}

func (c *jwksCache) getKey(ctx context.Context, kid string) (*rsa.PublicKey, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if k := c.keys[kid]; k != nil && time.Since(c.fetched) < time.Hour {
		return k, nil
	}
	if err := c.refreshLocked(ctx); err != nil && len(c.keys) == 0 {
		return nil, err
	}
	k := c.keys[kid]
	if k == nil {
		return nil, fmt.Errorf("unknown JWT key id %q", kid)
	}
	return k, nil
}

func (c *jwksCache) refreshLocked(ctx context.Context) error {
	req, err := http.NewRequestWithContext(ctx, "GET", c.url, nil)
	if err != nil {
		return err
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("jwks HTTP %d", resp.StatusCode)
	}
	var doc struct {
		Keys []struct {
			Kty string `json:"kty"`
			Kid string `json:"kid"`
			N   string `json:"n"`
			E   string `json:"e"`
		} `json:"keys"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&doc); err != nil {
		return err
	}
	next := make(map[string]*rsa.PublicKey, len(doc.Keys))
	for _, k := range doc.Keys {
		if k.Kty != "RSA" || k.Kid == "" {
			continue
		}
		nb, err := base64.RawURLEncoding.DecodeString(k.N)
		eb, err2 := base64.RawURLEncoding.DecodeString(k.E)
		if err != nil || err2 != nil {
			continue
		}
		n := new(big.Int).SetBytes(nb)
		e := int(new(big.Int).SetBytes(eb).Int64())
		if n.Sign() <= 0 || e <= 1 {
			continue
		}
		next[k.Kid] = &rsa.PublicKey{N: n, E: e}
	}
	c.keys = next
	c.fetched = time.Now()
	return nil
}

func verifyBotJWT(ctx context.Context, cache *jwksCache, authHeader, expectedAud string, now time.Time) error {
	if !strings.HasPrefix(authHeader, "Bearer ") {
		return errors.New("missing Bearer token")
	}
	tok := strings.TrimSpace(strings.TrimPrefix(authHeader, "Bearer "))
	parts := strings.Split(tok, ".")
	if len(parts) != 3 {
		return errors.New("malformed JWT")
	}
	hdrBytes, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return err
	}
	var hdr struct {
		Alg string `json:"alg"`
		Kid string `json:"kid"`
	}
	if err := json.Unmarshal(hdrBytes, &hdr); err != nil || hdr.Alg != "RS256" || hdr.Kid == "" {
		return errors.New("unsupported JWT header")
	}
	payBytes, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return err
	}
	var claims struct {
		Aud string `json:"aud"`
		Exp int64  `json:"exp"`
		Nbf int64  `json:"nbf"`
	}
	if err := json.Unmarshal(payBytes, &claims); err != nil {
		return err
	}
	if claims.Aud != expectedAud {
		return fmt.Errorf("jwt aud mismatch: %q", claims.Aud)
	}
	unix := now.Unix()
	if claims.Exp <= unix-30 {
		return errors.New("jwt expired")
	}
	if claims.Nbf != 0 && claims.Nbf > unix+30 {
		return errors.New("jwt not yet valid")
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return err
	}
	pub, err := cache.getKey(ctx, hdr.Kid)
	if err != nil {
		return err
	}
	sum := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	return rsa.VerifyPKCS1v15(pub, crypto.SHA256, sum[:], sig)
}

func validateServiceURL(raw string, allowInsecure bool) (string, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return "", err
	}
	if allowInsecure {
		if u.Scheme != "http" && u.Scheme != "https" {
			return "", fmt.Errorf("invalid serviceUrl scheme %q", u.Scheme)
		}
		return strings.TrimRight(u.String(), "/"), nil
	}
	if u.Scheme != "https" || u.User != nil {
		return "", fmt.Errorf("refusing non-https or userinfo serviceUrl %q", raw)
	}
	host := strings.ToLower(u.Hostname())
	if net.ParseIP(host) != nil {
		return "", fmt.Errorf("refusing raw IP serviceUrl %q", raw)
	}
	for _, suf := range []string{".botframework.com", ".trafficmanager.net", ".teams.microsoft.com"} {
		if len(host) > len(suf) && strings.HasSuffix(host, suf) {
			return strings.TrimRight(u.String(), "/"), nil
		}
	}
	return "", fmt.Errorf("untrusted Teams serviceUrl host %q", host)
}
