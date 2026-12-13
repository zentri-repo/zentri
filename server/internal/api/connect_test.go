// SPDX-License-Identifier: Apache-2.0

package api

import (
	"crypto/tls"
	"net/http/httptest"
	"testing"
)

func TestSameOrigin(t *testing.T) {
	for _, c := range []struct {
		name, host, origin string
		tls, ok            bool
	}{
		{"https behind a proxy", "zentri.example.com", "https://zentri.example.com", false, true},
		{"https with a port", "zentri.example.com:8443", "https://zentri.example.com:8443", true, true},
		{"loopback", "127.0.0.1:8080", "http://127.0.0.1:8080", false, true},
		{"localhost", "localhost:8080", "http://localhost:8080", false, true},
		{"IPv6 loopback", "[::1]:8080", "http://[::1]:8080", false, true},
		{"missing", "zentri.example.com", "", false, false},
		{"null", "zentri.example.com", "null", false, false},
		{"another site", "zentri.example.com", "https://evil.example", false, false},
		{"another port", "127.0.0.1:8080", "http://127.0.0.1:9090", false, false},
		{"a subdomain", "zentri.example.com", "https://x.zentri.example.com", false, false},
		{"plain http beyond loopback", "zentri.example.com", "http://zentri.example.com", false, false},
		{"a name that starts like loopback", "127.0.0.1.evil.example", "http://127.0.0.1.evil.example", false, false},
	} {
		r := httptest.NewRequest("POST", "/connect/decide", nil)
		r.Host = c.host
		if c.origin != "" {
			r.Header.Set("Origin", c.origin)
		}
		if c.tls {
			r.TLS = &tls.ConnectionState{}
		}
		if err := sameOrigin(r); (err == nil) != c.ok {
			t.Errorf("%s: sameOrigin = %v, want allowed %v", c.name, err, c.ok)
		}
	}
}

// Only plain http on loopback may use a cookie that is not Secure.
func TestSessionCookie(t *testing.T) {
	r := httptest.NewRequest("GET", "/connect", nil)
	for host, name := range map[string]string{"zentri.example.com": "__Host-zentri", "10.0.0.5:8080": "__Host-zentri",
		"127.0.0.1:8080": "zentri-loopback", "localhost:8080": "zentri-loopback", "[::1]:8080": "zentri-loopback"} {
		r.Host = host
		c := sessionCookie(r, "v", 60e9)
		if c.Name != name || c.Secure != (name == "__Host-zentri") || !c.HttpOnly || c.Path != "/" || c.Domain != "" || c.MaxAge != 60 {
			t.Errorf("%s: cookie %+v", host, c)
		}
	}
}
