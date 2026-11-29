// SPDX-License-Identifier: Apache-2.0

package app_test

import (
	"bytes"
	"crypto/hmac"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"zentri.dev/zentri/integrations/github-check/app"
)

const (
	testSecret    = "test-webhook-secret-0123456789"
	testProject   = "0b5c4f3e-8d0a-4b8e-9a43-2f1f1f6f6c11"
	testHeadSHA   = "8f14e45fceea167a5a36dedd4bea2543a1b2c3d4"
	testHeadRef   = "zentri/login-abcdef12"
	testRepoID    = 42
	testInstallID = 99
)

var (
	keyOnce sync.Once
	key     *rsa.PrivateKey
)

// testKey returns an RSA key made once per test binary. No key is stored in
// the repository.
func testKey(t *testing.T) *rsa.PrivateKey {
	t.Helper()
	keyOnce.Do(func() {
		k, err := rsa.GenerateKey(rand.Reader, 2048)
		if err != nil {
			panic(err)
		}
		key = k
	})
	return key
}

func keyPEM(t *testing.T) []byte {
	t.Helper()
	return pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(testKey(t))})
}

func sign(secret string, body []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(body)
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}

// prEvent returns a pull_request payload. Each edit changes the decoded
// payload before it is encoded.
func prEvent(t *testing.T, action string, edits ...func(map[string]any)) []byte {
	t.Helper()
	m := map[string]any{
		"action": action,
		"number": 7,
		"pull_request": map[string]any{
			"head": map[string]any{"ref": testHeadRef, "sha": testHeadSHA, "repo": map[string]any{"id": testRepoID}},
			"base": map[string]any{"ref": "main", "repo": map[string]any{"id": testRepoID}},
		},
		"repository":   map[string]any{"id": testRepoID, "full_name": "acme/api"},
		"installation": map[string]any{"id": testInstallID},
		"sender":       map[string]any{"login": "ana"},
	}
	for _, edit := range edits {
		edit(m)
	}
	b, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func head(m map[string]any) map[string]any {
	return m["pull_request"].(map[string]any)["head"].(map[string]any)
}

func testRepos(t *testing.T) app.RepoMap {
	t.Helper()
	m, err := app.ParseRepoMap([]byte(`{"repositories":{"acme/api":"` + testProject + `"}}`))
	if err != nil {
		t.Fatal(err)
	}
	return m
}

// lockedBuffer is a log sink that background checks can write to while a
// test reads it.
type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

func newLogger(buf *lockedBuffer) *slog.Logger {
	return slog.New(slog.NewJSONHandler(buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
}

// deliver sends a webhook signed with secret.
func deliver(h http.Handler, event, secret string, body []byte) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/webhook", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-GitHub-Event", event)
	req.Header.Set("X-GitHub-Delivery", "72d3162e-cc78-11e3-81ab-4c9367dc0958")
	req.Header.Set(app.SignatureHeader, sign(secret, body))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func writeFile(t *testing.T, dir, name, content string, mode os.FileMode) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(content), mode); err != nil {
		t.Fatal(err)
	}
	// WriteFile applies the umask, so set the mode outright.
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
	return path
}
