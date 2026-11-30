// SPDX-License-Identifier: Apache-2.0

package license_test

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"zentri.dev/zentri/pkg/license"
)

var b64 = base64.RawURLEncoding

// signer is a key made at test time and the trust table that holds it.
type signer struct {
	priv ed25519.PrivateKey
	kid  string
	keys license.Keys
}

func newSigner(t *testing.T) signer {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	keys, err := license.ParseKeys(map[string]string{license.KeyID(pub): b64.EncodeToString(pub)})
	if err != nil {
		t.Fatal(err)
	}
	return signer{priv: priv, kid: license.KeyID(pub), keys: keys}
}

// file signs claims, a JSON text, the way the Worker does.
func (s signer) file(t *testing.T, claims string) []byte {
	t.Helper()
	return s.envelope(t, b64.EncodeToString([]byte(claims)))
}

// envelope signs an encoded claims string as is.
func (s signer) envelope(t *testing.T, encoded string) []byte {
	t.Helper()
	sig := ed25519.Sign(s.priv, []byte("zentri-license-v1."+encoded))
	b, err := json.Marshal(map[string]any{"v": 1, "kid": s.kid, "claims": encoded, "sig": b64.EncodeToString(sig)})
	if err != nil {
		t.Fatal(err)
	}
	return append(b, '\n')
}

// claims returns valid claims with the fields in set replaced, and those in
// drop left out.
func claims(t *testing.T, set map[string]any, drop ...string) string {
	t.Helper()
	c := map[string]any{
		"lid": "lic_01", "org": "org_01", "org_name": "Acme", "tier": "business", "seats": 25,
		"iat": 1_800_000_000, "exp": 1_831_536_000, "features": []string{"sso", "analytics"},
	}
	for k, v := range set {
		c[k] = v
	}
	for _, k := range drop {
		delete(c, k)
	}
	b, err := json.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestVerifyReadsAGoodFile(t *testing.T) {
	s := newSigner(t)
	file := s.file(t, claims(t, map[string]any{
		"features":   []string{"analytics", "teleport", "sso", "sso"},
		"future_one": map[string]any{"ignored": true},
		"org_name":   "",
	}))
	l, err := license.Verify(file, s.keys)
	if err != nil {
		t.Fatalf("Verify: %v", err)
	}
	if l.ID() != "lic_01" || l.OrgID() != "org_01" || l.OrgName() != "" || l.Tier() != license.TierBusiness ||
		l.Seats() != 25 || l.KeyID() != s.kid {
		t.Fatalf("license = %+v", l)
	}
	if !l.IssuedAt().Equal(time.Unix(1_800_000_000, 0)) || !l.ExpiresAt().Equal(time.Unix(1_831_536_000, 0)) {
		t.Fatalf("issued %v, expires %v", l.IssuedAt(), l.ExpiresAt())
	}
	if !l.GraceEndsAt().Equal(l.ExpiresAt().Add(30 * 24 * time.Hour)) {
		t.Fatalf("grace ends %v", l.GraceEndsAt())
	}
	// Unknown names drop out, duplicates fold, and the order is ADR-0002's.
	if got := l.Features(); !slices.Equal(got, []license.Feature{license.FeatureSSO, license.FeatureAnalytics}) {
		t.Fatalf("features = %v", got)
	}
	got := l.Features()
	got[0] = license.FeatureSCIM
	if l.Features()[0] != license.FeatureSSO {
		t.Fatal("changing the returned features changed the license")
	}
}

func TestVerifyAcceptsTheTeamTier(t *testing.T) {
	s := newSigner(t)
	l, err := license.Verify(s.file(t, claims(t, map[string]any{"tier": "team", "features": []string{}})), s.keys)
	if err != nil || l.Tier() != license.TierTeam || len(l.Features()) != 0 {
		t.Fatalf("Verify = %+v, %v", l, err)
	}
}

func TestVerifyRefusesBadFiles(t *testing.T) {
	s := newSigner(t)
	other := newSigner(t)
	good := s.file(t, claims(t, nil))
	var env map[string]any
	if err := json.Unmarshal(good, &env); err != nil {
		t.Fatal(err)
	}
	with := func(k string, v any) []byte {
		e := map[string]any{}
		for kk, vv := range env {
			e[kk] = vv
		}
		if v == nil {
			delete(e, k)
		} else {
			e[k] = v
		}
		b, _ := json.Marshal(e)
		return b
	}
	// tampered keeps the signature but changes one claim.
	tampered := with("claims", b64.EncodeToString([]byte(claims(t, map[string]any{"seats": 2500}))))

	cases := []struct {
		name string
		file []byte
		want error
	}{
		{"over 16 KiB", append(good, make([]byte, license.MaxFileBytes)...), license.ErrTooLarge},
		{"empty", nil, license.ErrMalformed},
		{"not JSON", []byte("not a license"), license.ErrMalformed},
		{"a JSON array", []byte(`[1]`), license.ErrMalformed},
		{"no v", with("v", nil), license.ErrMalformed},
		{"v a string", with("v", "1"), license.ErrMalformed},
		{"v 2", with("v", 2), license.ErrUnsupportedVersion},
		{"v 0", with("v", 0), license.ErrUnsupportedVersion},
		{"no kid", with("kid", nil), license.ErrMalformed},
		{"kid a number", with("kid", 7), license.ErrMalformed},
		{"no claims", with("claims", nil), license.ErrMalformed},
		{"no sig", with("sig", nil), license.ErrMalformed},
		{"unknown kid", with("kid", "0123456789abcdef"), license.ErrUnknownKey},
		{"signed by an untrusted key", other.file(t, claims(t, nil)), license.ErrUnknownKey},
		{"sig not base64url", with("sig", "a+b/"), license.ErrMalformed},
		{"sig too short", with("sig", b64.EncodeToString([]byte("short"))), license.ErrMalformed},
		{"claims tampered", tampered, license.ErrBadSignature},
		{"sig from another key under this kid", with("sig", b64.EncodeToString(
			ed25519.Sign(other.priv, []byte("zentri-license-v1."+env["claims"].(string))))), license.ErrBadSignature},
		{"claims signed but not base64url", s.envelope(t, "not base64!"), license.ErrMalformed},
		{"claims not an object", s.file(t, `["lid"]`), license.ErrMalformed},
		{"claims null", s.file(t, `null`), license.ErrMalformed},
		{"no lid", s.file(t, claims(t, nil, "lid")), license.ErrMalformed},
		{"empty lid", s.file(t, claims(t, map[string]any{"lid": ""})), license.ErrMalformed},
		{"lid null", s.file(t, claims(t, map[string]any{"lid": nil})), license.ErrMalformed},
		{"no org", s.file(t, claims(t, nil, "org")), license.ErrMalformed},
		{"empty org", s.file(t, claims(t, map[string]any{"org": ""})), license.ErrMalformed},
		{"no org_name", s.file(t, claims(t, nil, "org_name")), license.ErrMalformed},
		{"unknown tier", s.file(t, claims(t, map[string]any{"tier": "enterprise"})), license.ErrMalformed},
		{"no tier", s.file(t, claims(t, nil, "tier")), license.ErrMalformed},
		{"zero seats", s.file(t, claims(t, map[string]any{"seats": 0})), license.ErrMalformed},
		{"negative seats", s.file(t, claims(t, map[string]any{"seats": -3})), license.ErrMalformed},
		{"fractional seats", s.file(t, claims(t, map[string]any{"seats": 1.5})), license.ErrMalformed},
		{"seats a string", s.file(t, claims(t, map[string]any{"seats": "25"})), license.ErrMalformed},
		{"seats past 2^53", s.file(t, claims(t, map[string]any{"seats": int64(1) << 53})), license.ErrMalformed},
		{"no iat", s.file(t, claims(t, nil, "iat")), license.ErrMalformed},
		{"no exp", s.file(t, claims(t, nil, "exp")), license.ErrMalformed},
		{"exp equals iat", s.file(t, claims(t, map[string]any{"exp": 1_800_000_000})), license.ErrMalformed},
		{"exp before iat", s.file(t, claims(t, map[string]any{"exp": 1_700_000_000})), license.ErrMalformed},
		{"no features", s.file(t, claims(t, nil, "features")), license.ErrMalformed},
		{"features a string", s.file(t, claims(t, map[string]any{"features": "sso"})), license.ErrMalformed},
		{"features with a number", s.file(t, claims(t, map[string]any{"features": []any{"sso", 3}})), license.ErrMalformed},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := license.Verify(c.file, s.keys)
			if !errors.Is(err, c.want) {
				t.Fatalf("Verify = %v, want %v", err, c.want)
			}
		})
	}
}

// No license verifies against an empty trust table, which is what a build
// holds before the key ceremony.
func TestVerifyTrustsNothingWithoutKeys(t *testing.T) {
	s := newSigner(t)
	if _, err := license.Verify(s.file(t, claims(t, nil)), license.Keys{}); !errors.Is(err, license.ErrUnknownKey) {
		t.Fatalf("Verify = %v, want ErrUnknownKey", err)
	}
}

func TestErrorsNeverEchoTheFile(t *testing.T) {
	s := newSigner(t)
	file := s.file(t, claims(t, map[string]any{"tier": "SECRET-TIER-MARKER", "lid": "SECRET-LID-MARKER"}))
	_, err := license.Verify(file, s.keys)
	if err == nil || strings.Contains(err.Error(), "MARKER") {
		t.Fatalf("Verify = %v", err)
	}
}

func TestStatusPhases(t *testing.T) {
	s := newSigner(t)
	l, err := license.Verify(s.file(t, claims(t, map[string]any{"features": []string{"sso"}})), s.keys)
	if err != nil {
		t.Fatal(err)
	}
	exp := l.ExpiresAt()
	day := 24 * time.Hour
	cases := []struct {
		at    time.Time
		phase license.Phase
	}{
		{l.IssuedAt(), license.PhaseActive},
		{exp.Add(-30*day - time.Second), license.PhaseActive},
		{exp.Add(-30 * day), license.PhaseExpiring},
		{exp.Add(-time.Second), license.PhaseExpiring},
		{exp, license.PhaseGrace},
		{exp.Add(30*day - time.Second), license.PhaseGrace},
		{exp.Add(30 * day), license.PhaseLapsed},
		{exp.Add(400 * day), license.PhaseLapsed},
	}
	for _, c := range cases {
		st := license.StatusAt(&l, c.at)
		if st.Phase() != c.phase {
			t.Errorf("at exp%+v: phase %s, want %s", c.at.Sub(exp), st.Phase(), c.phase)
		}
		on := c.phase != license.PhaseLapsed
		if st.Enabled() != on || st.Allows(license.FeatureSSO) != on {
			t.Errorf("at exp%+v (%s): enabled %v, allows sso %v, want %v", c.at.Sub(exp), c.phase, st.Enabled(), st.Allows(license.FeatureSSO), on)
		}
		if st.Allows(license.FeatureSCIM) {
			t.Errorf("at exp%+v: allows scim, which the license does not name", c.at.Sub(exp))
		}
		if got, ok := st.License(); !ok || got.ID() != l.ID() {
			t.Errorf("at exp%+v: License() = %+v, %v", c.at.Sub(exp), got, ok)
		}
	}
}

func TestNoLicenseAllowsNothing(t *testing.T) {
	for _, st := range []license.Status{{}, license.StatusAt(nil, time.Now())} {
		if st.Phase() != license.PhaseNone || st.Enabled() {
			t.Fatalf("phase %s, enabled %v", st.Phase(), st.Enabled())
		}
		for _, f := range []license.Feature{license.FeatureSSO, license.FeatureAnalytics} {
			if st.Allows(f) {
				t.Fatalf("no license allows %s", f)
			}
		}
		if _, ok := st.License(); ok {
			t.Fatal("no license returned one")
		}
	}
}

// A feature name this build does not know never unlocks, even when the
// license names it.
func TestAllowsIgnoresUnknownFeatures(t *testing.T) {
	s := newSigner(t)
	l, err := license.Verify(s.file(t, claims(t, map[string]any{"features": []string{"teleport"}})), s.keys)
	if err != nil {
		t.Fatal(err)
	}
	if license.StatusAt(&l, l.IssuedAt()).Allows("teleport") {
		t.Fatal("an unknown feature unlocked")
	}
}
