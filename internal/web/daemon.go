package web

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/samhvw8/termctl/internal/harness"
)

const serveInfoFile = "serve.json"

// ServeInfo records the active loopback SSE/HTTP server for singleton auto-attach.
type ServeInfo struct {
	PID       int    `json:"pid"`
	Addr      string `json:"addr"`
	URL       string `json:"url"`
	Token     string `json:"token,omitempty"`
	StartedAt int64  `json:"started_at"`
	Version   string `json:"version"`
}

// ServeInfoPath returns <root>/serve.json.
func ServeInfoPath(root string) string {
	if root == "" {
		root = harness.DefaultRoot()
	}
	return filepath.Join(root, serveInfoFile)
}

// IsLoopbackListen reports whether listen binds strictly to a loopback host.
func IsLoopbackListen(listen string) bool {
	if strings.TrimSpace(listen) == "" {
		listen = "127.0.0.1:7509"
	}
	host, _, err := net.SplitHostPort(listen)
	if err != nil {
		return false
	}
	return isLoopbackHost(host)
}

// RandomToken returns a 32-char lowercase hex token generated from crypto/rand.
func RandomToken() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

// WriteServeInfo atomically writes serve.json with 0600 permissions.
func WriteServeInfo(root string, info ServeInfo) error {
	path := ServeInfoPath(root)
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(info, "", "  ")
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	tmp, err := os.CreateTemp(dir, ".serve-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(raw); err != nil {
		tmp.Close()
		os.Remove(tmpName)
		return err
	}
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		os.Remove(tmpName)
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmpName)
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		os.Remove(tmpName)
		return err
	}
	return nil
}

// ReadServeInfo reads <root>/serve.json.
func ReadServeInfo(root string) (*ServeInfo, error) {
	raw, err := os.ReadFile(ServeInfoPath(root))
	if err != nil {
		return nil, err
	}
	var info ServeInfo
	if err := json.Unmarshal(raw, &info); err != nil {
		return nil, err
	}
	return &info, nil
}

// RemoveServeInfoIfPID removes serve.json only if its recorded PID matches pid.
func RemoveServeInfoIfPID(root string, pid int) {
	info, err := ReadServeInfo(root)
	if err != nil || info == nil || info.PID != pid {
		return
	}
	_ = os.Remove(ServeInfoPath(root))
}

// CheckHealth returns true when the recorded process is alive and GET /api/health returns 200.
func CheckHealth(info *ServeInfo, timeout time.Duration) bool {
	if info == nil || info.Addr == "" || !harness.ProcessAlive(info.PID) {
		return false
	}
	if timeout <= 0 {
		timeout = 400 * time.Millisecond
	}
	client := &http.Client{Timeout: timeout}
	resp, err := client.Get("http://" + info.Addr + "/api/health")
	if err != nil {
		return false
	}
	_ = resp.Body.Close()
	return resp.StatusCode == http.StatusOK
}
