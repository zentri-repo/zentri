// SPDX-License-Identifier: Apache-2.0

package license_test

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	lic "zentri.dev/zentri/pkg/license"
	"zentri.dev/zentri/server/internal/apperr"
	"zentri.dev/zentri/server/internal/audit"
	"zentri.dev/zentri/server/internal/clock"
	"zentri.dev/zentri/server/internal/domain"
	"zentri.dev/zentri/server/internal/license"
)

var (
	b64   = base64.RawURLEncoding
	start = time.Date(2026, 3, 2, 9, 0, 0, 0, time.UTC)
	day   = 24 * time.Hour
	admin = audit.Actor{Kind: domain.ActorAdmin, ID: ptr(uuid.MustParse("0190c0de-0000-7000-8000-000000000001"))}
)

func ptr[T any](v T) *T { return &v }

// memStore is the license table and the token count, in memory.
type memStore struct {
	mu      sync.Mutex
	file    []byte
	audits  []audit.Entry
	humans  int64
	failing error
}

func (m *memStore) File(context.Context) ([]byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.failing != nil {
		return nil, m.failing
	}
	return bytes.Clone(m.file), nil
}

func (m *memStore) Replace(_ context.Context, file []byte, _ time.Time, e audit.Entry) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.failing != nil {
		return m.failing
	}
	m.file = bytes.Clone(file)
	m.audits = append(m.audits, e)
	return nil
}

func (m *memStore) ActiveHumans(context.Context, time.Time) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.humans, m.failing
}

func (m *memStore) set(f func(*memStore)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	f(m)
}

// logBuf collects log lines from concurrent writers.
type logBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *logBuf) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *logBuf) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// signer is a key made at test time.
type signer struct {
	priv ed25519.PrivateKey
	kid  string
	keys lic.Keys
}

func newSigner(t *testing.T) signer {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	keys, err := lic.ParseKeys(map[string]string{lic.KeyID(pub): b64.EncodeToString(pub)})
	if err != nil {
		t.Fatal(err)
	}
	return signer{priv: priv, kid: lic.KeyID(pub), keys: keys}
}

// file signs a license that expires at exp, with the claims in set
// replacing the defaults.
func (s signer) file(t *testing.T, exp time.Time, set map[string]any) []byte {
	t.Helper()
	c := map[string]any{
		"lid": "lic_a", "org": "org_1", "org_name": "Acme", "tier": "business", "seats": 10,
		"iat": exp.Add(-365 * day).Unix(), "exp": exp.Unix(), "features": []string{"sso"},
	}
	for k, v := range set {
		c[k] = v
	}
	raw, err := json.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	claims := b64.EncodeToString(raw)
	sig := ed25519.Sign(s.priv, []byte("zentri-license-v1."+claims))
	out, err := json.Marshal(map[string]any{"v": 1, "kid": s.kid, "claims": claims, "sig": b64.EncodeToString(sig)})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

type fixture struct {
	signer
	store *memStore
	clock *clock.Fake
	logs  *logBuf
	svc   *license.Service
}

func newFixture(t *testing.T) fixture {
	t.Helper()
	f := fixture{signer: newSigner(t), store: &memStore{humans: 3}, clock: clock.NewFake(start), logs: &logBuf{}}
	f.svc = f.service()
	return f
}

// service is another replica over the same table.
func (f fixture) service() *license.Service {
	return license.NewService(f.store, f.clock, f.keys, slog.New(slog.NewTextHandler(f.logs, nil)))
}

func (f fixture) install(t *testing.T, file []byte) license.View {
	t.Helper()
	v, err := f.svc.Install(context.Background(), admin, file)
	if err != nil {
		t.Fatalf("Install: %v", err)
	}
	return v
}

func (f fixture) view(t *testing.T) license.View {
	t.Helper()
	v, err := f.svc.View(context.Background())
	if err != nil {
		t.Fatalf("View: %v", err)
	}
	return v
}

func TestNoLicenseIsPhaseNone(t *testing.T) {
	f := newFixture(t)
	if err := f.svc.Load(context.Background()); err != nil {
		t.Fatal(err)
	}
	v := f.view(t)
	if v.Phase != lic.PhaseNone || v.EEEnabled || v.License != nil || v.GraceEndsAt != nil || v.Warnings == nil || len(v.Warnings) != 0 {
		t.Fatalf("view = %+v", v)
	}
	if f.svc.Status().Allows(lic.FeatureSSO) {
		t.Fatal("no license allowed sso")
	}
	b, err := json.Marshal(v)
	if err != nil || string(b) != `{"phase":"none","ee_enabled":false,"license":null,"warnings":[]}` {
		t.Fatalf("JSON = %s, %v", b, err)
	}
}

func TestPhasesAsTimePasses(t *testing.T) {
	f := newFixture(t)
	exp := start.Add(90 * day)
	v := f.install(t, f.file(t, exp, nil))
	if v.Phase != lic.PhaseActive || !v.EEEnabled || len(v.Warnings) != 0 {
		t.Fatalf("after install: %+v", v)
	}
	l := v.License
	if l == nil || l.ID != "lic_a" || l.OrgID != "org_1" || l.OrgName != "Acme" || l.Tier != lic.TierBusiness ||
		l.Seats != 10 || !l.ExpiresAt.Equal(exp) || len(l.Features) != 1 || l.Features[0] != lic.FeatureSSO {
		t.Fatalf("license = %+v", l)
	}
	if v.GraceEndsAt == nil || !v.GraceEndsAt.Equal(exp.Add(30*day)) {
		t.Fatalf("grace ends %v", v.GraceEndsAt)
	}

	steps := []struct {
		to    time.Time
		phase lic.Phase
		on    bool
		warn  license.WarningCode
	}{
		{exp.Add(-30 * day), lic.PhaseExpiring, true, license.WarnExpiring},
		{exp, lic.PhaseGrace, true, license.WarnInGrace},
		{exp.Add(30 * day), lic.PhaseLapsed, false, license.WarnLapsed},
	}
	for _, s := range steps {
		f.clock.Advance(s.to.Sub(f.clock.Now()))
		v := f.view(t)
		if v.Phase != s.phase || v.EEEnabled != s.on || len(v.Warnings) != 1 || v.Warnings[0].Code != s.warn {
			t.Fatalf("at %s: %+v", s.phase, v)
		}
		if got := f.svc.Status().Allows(lic.FeatureSSO); got != s.on {
			t.Fatalf("at %s: Allows(sso) = %v", s.phase, got)
		}
		if f.svc.Status().Allows(lic.FeatureSCIM) {
			t.Fatalf("at %s: allowed scim, which the license does not name", s.phase)
		}
	}
}

func TestSeatsOverTheLicenseWarnButBlockNothing(t *testing.T) {
	f := newFixture(t)
	f.store.set(func(m *memStore) { m.humans = 10 })
	f.install(t, f.file(t, start.Add(90*day), nil))
	if v := f.view(t); len(v.Warnings) != 0 {
		t.Fatalf("at the seat count: %+v", v.Warnings)
	}
	f.store.set(func(m *memStore) { m.humans = 11 })
	v := f.view(t)
	if len(v.Warnings) != 1 || v.Warnings[0].Code != license.WarnSeatsExceeded || !v.EEEnabled ||
		!strings.Contains(v.Warnings[0].Message, "11") || !f.svc.Status().Allows(lic.FeatureSSO) {
		t.Fatalf("over the seat count: %+v", v)
	}
}

func TestInstallAuditsTheClaimsNotTheFile(t *testing.T) {
	f := newFixture(t)
	exp := start.Add(90 * day)
	file := f.file(t, exp, nil)
	f.install(t, file)
	if len(f.store.audits) != 1 {
		t.Fatalf("audits = %+v", f.store.audits)
	}
	e := f.store.audits[0]
	if e.Action != "license.installed" || e.TargetKind != "license" || e.TargetID != "lic_a" || e.Actor != admin || !e.At.Equal(start) {
		t.Fatalf("entry = %+v", e)
	}
	want := map[string]any{"lid": "lic_a", "org": "org_1", "tier": "business", "exp": exp.Unix()}
	if len(e.Detail) != len(want) {
		t.Fatalf("detail = %v", e.Detail)
	}
	for k, v := range want {
		if e.Detail[k] != v {
			t.Fatalf("detail[%s] = %v, want %v", k, e.Detail[k], v)
		}
	}
}

func TestRejectedInstallsKeepTheOldLicense(t *testing.T) {
	f := newFixture(t)
	good := f.file(t, start.Add(90*day), nil)
	f.install(t, good)

	other := newSigner(t)
	// tampered keeps a good signature over other claims.
	var env map[string]any
	if err := json.Unmarshal(f.file(t, start.Add(90*day), map[string]any{"lid": "lic_b"}), &env); err != nil {
		t.Fatal(err)
	}
	env["claims"] = b64.EncodeToString([]byte(`{"lid":"lic_b","seats":5000}`))
	tampered, err := json.Marshal(env)
	if err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name   string
		file   []byte
		status int
		code   string
	}{
		{"malformed", []byte("not a license"), http.StatusUnprocessableEntity, "license_invalid"},
		{"tampered", tampered, http.StatusUnprocessableEntity, "license_invalid"},
		{"unknown key", other.file(t, start.Add(90*day), map[string]any{"lid": "lic_b"}), http.StatusUnprocessableEntity, "license_invalid"},
		{"unsupported version", []byte(`{"v":2}`), http.StatusUnprocessableEntity, "license_invalid"},
		{"past its grace", f.file(t, start.Add(-30*day), map[string]any{"lid": "lic_b"}), http.StatusUnprocessableEntity, "license_expired"},
		{"over 16 KiB", bytes.Repeat([]byte(" "), lic.MaxFileBytes+1), http.StatusRequestEntityTooLarge, "body_too_large"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := f.svc.Install(context.Background(), admin, c.file)
			ae, ok := apperr.As(err)
			if !ok || ae.Status != c.status || ae.Code != c.code {
				t.Fatalf("Install = %v, want %d %s", err, c.status, c.code)
			}
			if v := f.view(t); v.License == nil || v.License.ID != "lic_a" {
				t.Fatalf("view after a refused install = %+v", v)
			}
			if !bytes.Equal(f.store.file, good) || len(f.store.audits) != 1 {
				t.Fatal("a refused install changed the table or the audit log")
			}
		})
	}
}

// A license still in grace may be installed. It turns ee/ on until the
// grace ends.
func TestInstallAcceptsALicenseInGrace(t *testing.T) {
	f := newFixture(t)
	v := f.install(t, f.file(t, start.Add(-29*day), nil))
	if v.Phase != lic.PhaseGrace || !v.EEEnabled {
		t.Fatalf("view = %+v", v)
	}
}

func TestAFailedWriteKeepsTheOldLicense(t *testing.T) {
	f := newFixture(t)
	f.install(t, f.file(t, start.Add(90*day), nil))
	f.store.set(func(m *memStore) { m.failing = errors.New("connection reset") })
	if _, err := f.svc.Install(context.Background(), admin, f.file(t, start.Add(90*day), map[string]any{"lid": "lic_b"})); err == nil {
		t.Fatal("Install succeeded with the store down")
	}
	if l, ok := f.svc.Status().License(); !ok || l.ID() != "lic_a" {
		t.Fatalf("license = %+v", l)
	}
	// A failed reload keeps what is loaded, too.
	if err := f.svc.Tick(context.Background()); err == nil {
		t.Fatal("Tick succeeded with the store down")
	}
	if l, ok := f.svc.Status().License(); !ok || l.ID() != "lic_a" {
		t.Fatalf("license after a failed reload = %+v", l)
	}
}

// Readers see one whole license or the other while installs replace it,
// never a mix. Run with -race.
func TestInstallSwapsTheLicenseWhole(t *testing.T) {
	f := newFixture(t)
	a := f.file(t, start.Add(90*day), map[string]any{"lid": "lic_a", "features": []string{"sso"}})
	b := f.file(t, start.Add(90*day), map[string]any{"lid": "lic_b", "features": []string{"scim"}})
	f.install(t, a)

	ctx, cancel := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	errs := make(chan string, 4)
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for ctx.Err() == nil {
				st := f.svc.Status()
				l, _ := st.License()
				sso, scim := st.Allows(lic.FeatureSSO), st.Allows(lic.FeatureSCIM)
				if (l.ID() == "lic_a") != (sso && !scim) || (l.ID() == "lic_b") != (scim && !sso) {
					errs <- l.ID()
					return
				}
			}
		}()
	}
	for i := range 200 {
		file := a
		if i%2 == 0 {
			file = b
		}
		f.install(t, file)
	}
	cancel()
	wg.Wait()
	close(errs)
	for id := range errs {
		t.Fatalf("a reader saw %s with another license's features", id)
	}
	if l, _ := f.svc.Status().License(); l.ID() != "lic_a" {
		t.Fatalf("last install = %s", l.ID())
	}
}

// Every replica sees an install at its next reload.
func TestReloadPicksUpAnotherReplicasInstall(t *testing.T) {
	f := newFixture(t)
	other := f.service()
	if err := other.Load(context.Background()); err != nil {
		t.Fatal(err)
	}
	f.install(t, f.file(t, start.Add(90*day), nil))
	if other.Status().Phase() != lic.PhaseNone {
		t.Fatal("the other replica saw the install before reloading")
	}
	if err := other.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !other.Status().Allows(lic.FeatureSSO) {
		t.Fatalf("after reload: %s", other.Status().Phase())
	}
}

// A stored file this build cannot verify unlocks nothing, and the log never
// carries the file.
func TestLoadIgnoresAStoredFileThatDoesNotVerify(t *testing.T) {
	f := newFixture(t)
	stranger := newSigner(t)
	file := stranger.file(t, start.Add(90*day), map[string]any{"org_name": "SECRET-ORG-MARKER"})
	f.store.set(func(m *memStore) { m.file = file })
	if err := f.svc.Load(context.Background()); err != nil {
		t.Fatal(err)
	}
	if f.svc.Status().Phase() != lic.PhaseNone {
		t.Fatalf("phase = %s", f.svc.Status().Phase())
	}
	logs := f.logs.String()
	var env map[string]string
	_ = json.Unmarshal(file, &env)
	if !strings.Contains(logs, "does not verify") || strings.Contains(logs, env["claims"]) || strings.Contains(logs, env["sig"]) {
		t.Fatalf("logs = %s", logs)
	}
}

func TestWarningsLogOnceADay(t *testing.T) {
	f := newFixture(t)
	exp := start.Add(10 * day)
	f.install(t, f.file(t, exp, nil))
	f.store.set(func(m *memStore) { m.humans = 11 })
	count := func(code string) int { return strings.Count(f.logs.String(), "code="+code) }
	tick := func() {
		t.Helper()
		if err := f.svc.Tick(context.Background()); err != nil {
			t.Fatal(err)
		}
	}

	tick()
	if count("license_expiring") != 1 || count("seats_exceeded") != 1 {
		t.Fatalf("first tick logged:\n%s", f.logs)
	}
	for range 23 {
		f.clock.Advance(time.Hour)
		tick()
	}
	if count("license_expiring") != 1 || count("seats_exceeded") != 1 {
		t.Fatalf("a day's hourly ticks logged:\n%s", f.logs)
	}
	f.clock.Advance(time.Hour)
	tick()
	if count("license_expiring") != 2 || count("seats_exceeded") != 2 {
		t.Fatalf("the next day logged:\n%s", f.logs)
	}

	// A new warning is not held back by another's throttle.
	f.clock.Advance(exp.Sub(f.clock.Now()))
	tick()
	if count("license_in_grace") != 1 {
		t.Fatalf("grace logged:\n%s", f.logs)
	}
}

func TestNoWarningsLogWhileActive(t *testing.T) {
	f := newFixture(t)
	f.install(t, f.file(t, start.Add(90*day), nil))
	if err := f.svc.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if logs := f.logs.String(); strings.Contains(logs, "level=WARN") {
		t.Fatalf("logs = %s", logs)
	}
}

func TestRunTicksAtOnceAndStopsWithItsContext(t *testing.T) {
	f := newFixture(t)
	f.install(t, f.file(t, start.Add(10*day), nil))
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		f.svc.Run(ctx, time.Hour)
		close(done)
	}()
	deadline := time.Now().Add(5 * time.Second)
	for !strings.Contains(f.logs.String(), "code=license_expiring") {
		if time.Now().After(deadline) {
			t.Fatal("Run did not tick at start")
		}
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not stop")
	}
}
