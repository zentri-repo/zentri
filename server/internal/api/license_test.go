// SPDX-License-Identifier: Apache-2.0

package api

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"log/slog"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	lic "zentri.dev/zentri/pkg/license"
	"zentri.dev/zentri/server/internal/audit"
	"zentri.dev/zentri/server/internal/auth"
	"zentri.dev/zentri/server/internal/clock"
	"zentri.dev/zentri/server/internal/domain"
	"zentri.dev/zentri/server/internal/license"
)

// licenseTable is the license table in memory.
type licenseTable struct {
	file   []byte
	audits []audit.Entry
}

func (m *licenseTable) File(context.Context) ([]byte, error) { return bytes.Clone(m.file), nil }

func (m *licenseTable) Replace(_ context.Context, file []byte, _ time.Time, e audit.Entry) error {
	m.file = bytes.Clone(file)
	m.audits = append(m.audits, e)
	return nil
}

func (m *licenseTable) ActiveHumans(context.Context, time.Time) (int64, error) { return 2, nil }

type licenseAPI struct {
	p     auth.Principal
	s     *Server
	table *licenseTable
	clock *clock.Fake
	priv  ed25519.PrivateKey
	kid   string
}

func newLicenseAPI(t *testing.T, p auth.Principal) licenseAPI {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	kid := lic.KeyID(pub)
	keys, err := lic.ParseKeys(map[string]string{kid: base64.RawURLEncoding.EncodeToString(pub)})
	if err != nil {
		t.Fatal(err)
	}
	a := licenseAPI{p: p, table: &licenseTable{}, clock: clock.NewFake(time.Date(2026, 3, 2, 9, 0, 0, 0, time.UTC)), priv: priv, kid: kid}
	svc := license.NewService(a.table, a.clock, keys, slog.New(slog.DiscardHandler))
	a.s = New(Deps{Authn: fakeAuthn{token: testToken, p: p}, Clock: a.clock, License: svc})
	return a
}

// file signs a license with ID lid that expires at exp.
func (a licenseAPI) file(t *testing.T, lid string, exp time.Time) []byte {
	t.Helper()
	raw, err := json.Marshal(map[string]any{
		"lid": lid, "org": "org_1", "org_name": "Acme", "tier": "team", "seats": 10,
		"iat": exp.AddDate(-1, 0, 0).Unix(), "exp": exp.Unix(), "features": []string{"analytics", "sso"},
	})
	if err != nil {
		t.Fatal(err)
	}
	claims := base64.RawURLEncoding.EncodeToString(raw)
	sig := ed25519.Sign(a.priv, []byte("zentri-license-v1."+claims))
	out, err := json.Marshal(map[string]any{"v": 1, "kid": a.kid, "claims": claims, "sig": base64.RawURLEncoding.EncodeToString(sig)})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func (a licenseAPI) status(t *testing.T, method string, body []byte) (int, license.View) {
	t.Helper()
	rec := do(t, a.s, method, "/v1/admin/license", testToken, bytes.NewReader(body))
	var v license.View
	if rec.Code == http.StatusOK {
		if err := json.Unmarshal(rec.Body.Bytes(), &v); err != nil {
			t.Fatalf("status body %q: %v", rec.Body, err)
		}
	}
	return rec.Code, v
}

func adminPrincipal() auth.Principal {
	p := leadPrincipal()
	p.Handle, p.Role, p.TokenHash = "ada", domain.RoleAdmin, []byte("admin-token-hash")
	return p
}

// Only an admin reads or installs the license. Everyone else gets 403, even
// with a valid file, and the table is untouched.
func TestLicenseRoutesNeedAnAdmin(t *testing.T) {
	for _, c := range []struct {
		name string
		p    auth.Principal
	}{{"lead", leadPrincipal()}, {"session", sessionPrincipal()}} {
		a := newLicenseAPI(t, c.p)
		exp := a.clock.Now().AddDate(1, 0, 0)
		for _, body := range [][]byte{a.file(t, "lic_a", exp), bytes.Repeat([]byte("x"), lic.MaxFileBytes+1)} {
			if code, _ := a.status(t, http.MethodPut, body); code != http.StatusForbidden {
				t.Errorf("%s PUT: got %d, want 403", c.name, code)
			}
		}
		if code, _ := a.status(t, http.MethodGet, nil); code != http.StatusForbidden {
			t.Errorf("%s GET: got %d, want 403", c.name, code)
		}
		if a.table.file != nil || len(a.table.audits) != 0 {
			t.Errorf("%s: a refused caller changed the table", c.name)
		}
	}
	a := newLicenseAPI(t, adminPrincipal())
	for _, m := range []string{http.MethodGet, http.MethodPut} {
		if rec := do(t, a.s, m, "/v1/admin/license", "", nil); rec.Code != http.StatusUnauthorized {
			t.Errorf("%s with no token: got %d, want 401", m, rec.Code)
		}
	}
	rec := do(t, a.s, http.MethodGet, "/v1/admin/license", testToken, nil)
	want := `{"phase":"none","ee_enabled":false,"license":null,"warnings":[]}`
	if rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != want {
		t.Fatalf("admin GET with no license: %d %s, want 200 %s", rec.Code, rec.Body, want)
	}
}

func TestInstallLicenseReturnsTheStatus(t *testing.T) {
	a := newLicenseAPI(t, adminPrincipal())
	exp := a.clock.Now().AddDate(1, 0, 0)
	code, v := a.status(t, http.MethodPut, a.file(t, "lic_a", exp))
	if code != http.StatusOK {
		t.Fatalf("PUT: got %d", code)
	}
	if v.Phase != lic.PhaseActive || !v.EEEnabled || v.License == nil || v.License.ID != "lic_a" ||
		!slices.Equal(v.License.Features, []lic.Feature{lic.FeatureSSO, lic.FeatureAnalytics}) {
		t.Fatalf("PUT status = %+v", v)
	}
	if _, got := a.status(t, http.MethodGet, nil); got.License == nil || got.License.ID != "lic_a" || got.Phase != lic.PhaseActive {
		t.Fatalf("GET after install = %+v", got)
	}
	if len(a.table.audits) != 1 || !reflect.DeepEqual(a.table.audits[0].Actor, a.p.Actor()) {
		t.Fatalf("audit = %+v, want one entry by %+v", a.table.audits, a.p.Actor())
	}
}

// A refused file gets its code, and the installed license stays.
func TestInstallLicenseRefusesBadFilesAndKeepsTheOldOne(t *testing.T) {
	a := newLicenseAPI(t, adminPrincipal())
	now := a.clock.Now()
	if code, _ := a.status(t, http.MethodPut, a.file(t, "lic_a", now.AddDate(1, 0, 0))); code != http.StatusOK {
		t.Fatalf("first install: %d", code)
	}
	tampered := a.file(t, "lic_b", now.AddDate(1, 0, 0))
	tampered[bytes.Index(tampered, []byte(`"sig":"`))+7] ^= 1
	cases := []struct {
		name string
		body []byte
		code int
		err  string
	}{
		{"tampered", tampered, http.StatusUnprocessableEntity, "license_invalid"},
		{"empty", nil, http.StatusUnprocessableEntity, "license_invalid"},
		{"16 KiB of junk", bytes.Repeat([]byte("x"), lic.MaxFileBytes), http.StatusUnprocessableEntity, "license_invalid"},
		{"past its grace", a.file(t, "lic_c", now.AddDate(0, 0, -31)), http.StatusUnprocessableEntity, "license_expired"},
		{"over 16 KiB", bytes.Repeat([]byte(" "), lic.MaxFileBytes+1), http.StatusRequestEntityTooLarge, "body_too_large"},
	}
	for _, c := range cases {
		rec := do(t, a.s, http.MethodPut, "/v1/admin/license", testToken, bytes.NewReader(c.body))
		if rec.Code != c.code || errorCode(t, rec) != c.err {
			t.Errorf("%s: got %d %s, want %d %s", c.name, rec.Code, rec.Body, c.code, c.err)
		}
		if _, v := a.status(t, http.MethodGet, nil); v.License == nil || v.License.ID != "lic_a" {
			t.Errorf("%s: the installed license is now %+v", c.name, v.License)
		}
	}
	if len(a.table.audits) != 1 {
		t.Fatalf("audits = %d, want only the first install", len(a.table.audits))
	}
}
