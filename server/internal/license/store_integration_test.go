// SPDX-License-Identifier: Apache-2.0

//go:build integration

package license_test

import (
	"bytes"
	"encoding/json"
	"testing"

	"zentri.dev/zentri/server/internal/audit"
	"zentri.dev/zentri/server/internal/auth"
	"zentri.dev/zentri/server/internal/domain"
	"zentri.dev/zentri/server/internal/license"
	"zentri.dev/zentri/server/internal/testdb"
)

// Seats count people with a live credential of their own, not agents or
// integrations.
func TestStoreCountsActiveHumans(t *testing.T) {
	w := testdb.NewWorld(t)
	ctx := testdb.Ctx(t)
	st := license.NewStore(w.App)
	count := func(want int64, why string) {
		t.Helper()
		got, err := st.ActiveHumans(ctx, w.Clock.Now())
		if err != nil || got != want {
			t.Fatalf("%s: ActiveHumans = %d, %v, want %d", why, got, err, want)
		}
	}

	count(1, "the bootstrap admin")
	eng := w.User(t, "eng", domain.RoleEngineer)
	p := w.Project(t, "core")
	w.Session(t, eng, p.ID)
	if _, _, err := w.Auth.CreateIntegrationToken(ctx, w.Admin.P, "slack", auth.ScopeChecksRead); err != nil {
		t.Fatal(err)
	}
	count(2, "an engineer with a session and an integration token")
	viewer := w.User(t, "viewer", domain.RoleViewer)
	count(3, "a second user")
	if _, err := w.Auth.RevokeToken(ctx, w.Admin.P, viewer.P.TokenID); err != nil {
		t.Fatal(err)
	}
	count(2, "a revoked user token")
	w.Clock.Advance(auth.UserTokenTTL)
	count(1, "expired user tokens; the admin token never expires")
}

func TestStoreReplacesTheOneRowAndAudits(t *testing.T) {
	w := testdb.NewWorld(t)
	ctx := testdb.Ctx(t)
	st := license.NewStore(w.App)

	if f, err := st.File(ctx); err != nil || f != nil {
		t.Fatalf("File before any install = %q, %v", f, err)
	}
	for i, file := range [][]byte{[]byte(`{"first":1}`), []byte(`{"second":2}`)} {
		e := audit.Entry{At: w.Clock.Now(), Actor: w.Admin.P.Actor(), Action: "license.installed", TargetKind: "license",
			TargetID: "lic_" + string(rune('a'+i)), Detail: map[string]any{"lid": "lic_" + string(rune('a'+i))}}
		if err := st.Replace(ctx, file, w.Clock.Now(), e); err != nil {
			t.Fatalf("Replace %d: %v", i, err)
		}
		got, err := st.File(ctx)
		if err != nil || !bytes.Equal(got, file) {
			t.Fatalf("File after Replace %d = %q, %v", i, got, err)
		}
	}
	var rows int
	if err := w.Owner.QueryRow(ctx, "SELECT count(*) FROM license").Scan(&rows); err != nil || rows != 1 {
		t.Fatalf("license rows = %d, %v", rows, err)
	}
	var detail []byte
	if err := w.Owner.QueryRow(ctx,
		"SELECT detail FROM audit_log WHERE action = 'license.installed' ORDER BY seq DESC LIMIT 1").Scan(&detail); err != nil {
		t.Fatal(err)
	}
	var d map[string]any
	if err := json.Unmarshal(detail, &d); err != nil || d["lid"] != "lic_b" {
		t.Fatalf("audit detail = %s, %v", detail, err)
	}
}

// zentri_app may not delete the license or store a second row.
func TestAppRoleCannotDeleteOrDuplicateTheLicense(t *testing.T) {
	w := testdb.NewWorld(t)
	ctx := testdb.Ctx(t)
	if err := license.NewStore(w.App).Replace(ctx, []byte(`{}`), w.Clock.Now(), audit.Entry{
		At: w.Clock.Now(), Actor: audit.System, Action: "license.installed", TargetKind: "license",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := w.App.Exec(ctx, "DELETE FROM license"); err == nil {
		t.Fatal("zentri_app deleted the license")
	}
	if _, err := w.App.Exec(ctx, "INSERT INTO license (id, file, installed_at) VALUES (false, '\\x7b7d', $1)", w.Clock.Now()); err == nil {
		t.Fatal("zentri_app stored a second license row")
	}
	if _, err := w.App.Exec(ctx, "UPDATE license SET file = '' WHERE id"); err == nil {
		t.Fatal("zentri_app stored an empty file")
	}
}
