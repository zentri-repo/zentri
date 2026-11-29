// SPDX-License-Identifier: Apache-2.0

package client

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"zentri.dev/zentri/pkg/launcher"
)

func TestSandboxHostAliasIsTheLaunchers(t *testing.T) {
	if sandboxHostAlias != launcher.SandboxHostAlias {
		t.Fatalf("sandboxHostAlias = %q, launcher.SandboxHostAlias = %q", sandboxHostAlias, launcher.SandboxHostAlias)
	}
}

func TestCheckServerAllowsPlainHTTPOnlyForLoopback(t *testing.T) {
	ok := map[string]string{
		"https://zentri.example.com/":         "https://zentri.example.com",
		"https://zentri.example.com/api/":     "https://zentri.example.com/api",
		"http://localhost:8080":               "http://localhost:8080",
		"http://127.0.0.2:8080/":              "http://127.0.0.2:8080",
		"http://[::1]:8080":                   "http://[::1]:8080",
		"http://host.openshell.internal:8080": "http://host.openshell.internal:8080",
	}
	for in, want := range ok {
		got, err := CheckServer(in)
		if err != nil || got != want {
			t.Errorf("CheckServer(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, in := range []string{"http://zentri.example.com", "http://10.0.0.5", "http://localhost.example.com",
		"http://host.openshell.internal.example.com", "http://evil-host.openshell.internal", "http://openshell.internal"} {
		if _, err := CheckServer(in); !errors.Is(err, ErrInsecureServer) {
			t.Errorf("CheckServer(%q) err = %v, want ErrInsecureServer", in, err)
		}
	}
	for _, in := range []string{"", "ftp://zentri.example.com", "https://zentri.example.com?x=1", "zentri.example.com"} {
		if _, err := CheckServer(in); err == nil {
			t.Errorf("CheckServer(%q) accepted it", in)
		}
	}
}

func TestCheckServerDoesNotEchoUserinfo(t *testing.T) {
	const secret = "zt_u_FAKE-pasted-into-the-url"
	for _, in := range []string{"https://alice:" + secret + "@zentri.example.com", "https://" + secret + "@zentri.example.com"} {
		_, err := CheckServer(in)
		if err == nil || strings.Contains(err.Error(), secret) {
			t.Errorf("CheckServer(userinfo URL) err = %v, want a refusal without the secret", err)
		}
	}
}

func TestProbesSendNoTokenAndReturnA503Body(t *testing.T) {
	var auth []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth = append(auth, r.Header.Get("Authorization"))
		switch r.URL.Path {
		case "/healthz":
			_, _ = w.Write([]byte(`{"status":"ok"}`))
		case "/readyz":
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte("{\"status\":\"unavailable\",\"reason\":\"database\\u001b[2J unreachable\"}"))
		}
	}))
	defer srv.Close()
	c, err := New(srv.URL, "zt_u_FAKE-test-token")
	if err != nil {
		t.Fatal(err)
	}
	code, s, err := c.Healthz(context.Background())
	if err != nil || code != http.StatusOK || s.Status != "ok" {
		t.Fatalf("Healthz = %d, %+v, %v; want 200 ok", code, s, err)
	}
	code, s, err = c.Readyz(context.Background())
	if err != nil || code != http.StatusServiceUnavailable || s.Status != "unavailable" || s.Reason != "database [2J unreachable" {
		t.Fatalf("Readyz = %d, %+v, %v; want 503 with a cleaned reason", code, s, err)
	}
	if strings.Join(auth, "") != "" {
		t.Fatalf("a probe sent Authorization %q", auth)
	}
}

func TestClientDoesNotFollowRedirects(t *testing.T) {
	var followed bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/elsewhere" {
			followed = true
			return
		}
		http.Redirect(w, r, "/elsewhere", http.StatusFound)
	}))
	defer srv.Close()
	c, err := New(srv.URL, "zt_u_FAKE-test-token")
	if err != nil {
		t.Fatal(err)
	}
	_, err = c.Me(context.Background())
	if !HasStatus(err, http.StatusFound) || followed {
		t.Fatalf("err = %v, followed = %v; want a 302 error and no second request", err, followed)
	}
	if strings.Contains(err.Error(), "zt_u_") {
		t.Fatal("the error holds the token")
	}
}
