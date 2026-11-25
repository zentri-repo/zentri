// SPDX-License-Identifier: Apache-2.0

//go:build integration

package auth_test

import (
	"bytes"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"zentri.dev/zentri/server/internal/apperr"
	"zentri.dev/zentri/server/internal/audit"
	"zentri.dev/zentri/server/internal/auth"
	"zentri.dev/zentri/server/internal/clock"
	"zentri.dev/zentri/server/internal/domain"
	"zentri.dev/zentri/server/internal/telemetry"
	"zentri.dev/zentri/server/internal/testdb"
)

func wantStatus(t *testing.T, err error, status int, what string) {
	t.Helper()
	if ae, ok := apperr.As(err); !ok || ae.Status != status {
		t.Fatalf("%s: err = %v, want %d", what, err, status)
	}
}

func TestBootstrapPrintsTheTokenOnce(t *testing.T) {
	w := testdb.NewWorld(t)
	if n := strings.Count(w.BootstrapOutput, "zt_a_"); n != 1 {
		t.Fatalf("bootstrap output holds %d tokens, want 1", n)
	}
	var again bytes.Buffer
	res, err := w.Auth.Bootstrap(testdb.Ctx(t), "", &again)
	if err != nil {
		t.Fatal(err)
	}
	if res.Created || res.Generated || again.Len() != 0 {
		t.Fatalf("second bootstrap = %+v and printed %q, want nothing", res, again.String())
	}
	if strings.Contains(w.Logs.String(), w.Admin.Token) || strings.Contains(w.Logs.String(), "zt_a_") {
		t.Fatal("the admin token reached the log")
	}
	if w.Admin.P.Role != domain.RoleAdmin || w.Admin.P.Handle != "admin" {
		t.Fatalf("bootstrap principal = %+v", w.Admin.P)
	}
}

func TestBootstrapFromTokenFile(t *testing.T) {
	db := testdb.New(t)
	clk := clock.NewFake(testdb.Start)
	var logs bytes.Buffer
	svc := auth.NewService(db.App, clk, telemetry.NewLogger(&logs, slog.LevelDebug))
	dir := t.TempDir()

	bad := filepath.Join(dir, "bad")
	if err := os.WriteFile(bad, []byte("zt_u_notanadmintoken\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Bootstrap(testdb.Ctx(t), bad, io.Discard); err == nil || strings.Contains(err.Error(), "zt_u_not") {
		t.Fatalf("bad token file: err = %v, want a rejection that does not echo the file", err)
	}

	sec, err := auth.NewToken(domain.TokenAdmin)
	if err != nil {
		t.Fatal(err)
	}
	good := filepath.Join(dir, "good")
	if err := os.WriteFile(good, []byte(sec.Value+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	res, err := svc.Bootstrap(testdb.Ctx(t), good, &out)
	if err != nil || !res.Created || res.Generated {
		t.Fatalf("bootstrap from file = %+v, %v", res, err)
	}
	if out.Len() != 0 || strings.Contains(logs.String(), sec.Value) {
		t.Fatal("a token from a file must be neither printed nor logged")
	}
	if _, err := svc.Authenticate(testdb.Ctx(t), sec.Value); err != nil {
		t.Fatalf("the file's token does not authenticate: %v", err)
	}
}

func TestInvites(t *testing.T) {
	w := testdb.NewWorld(t)
	ctx := testdb.Ctx(t)
	u, err := w.Auth.CreateUser(ctx, w.Admin.P, auth.NewUser{Handle: "ana", Role: domain.RoleEngineer, DisplayName: "Ana"})
	if err != nil {
		t.Fatal(err)
	}

	t.Run("single use", func(t *testing.T) {
		inv, err := w.Auth.CreateInvite(ctx, w.Admin.P, u.ID)
		if err != nil {
			t.Fatal(err)
		}
		r, err := w.Auth.RedeemInvite(ctx, inv.Code, "laptop")
		if err != nil {
			t.Fatal(err)
		}
		p, err := w.Auth.Authenticate(ctx, r.Token)
		if err != nil || p.Kind != domain.TokenUser || p.Role != domain.RoleEngineer || p.UserID != u.ID {
			t.Fatalf("redeemed token = %+v, %v", p, err)
		}
		if r.TokenInfo.ExpiresAt == nil || !r.TokenInfo.ExpiresAt.Equal(testdb.Start.Add(auth.UserTokenTTL)) {
			t.Errorf("user token expires %v, want 90 days out", r.TokenInfo.ExpiresAt)
		}
		_, err = w.Auth.RedeemInvite(ctx, inv.Code, "again")
		wantStatus(t, err, 401, "second redeem")
	})

	t.Run("expires after 15 minutes", func(t *testing.T) {
		inv, err := w.Auth.CreateInvite(ctx, w.Admin.P, u.ID)
		if err != nil {
			t.Fatal(err)
		}
		w.Clock.Advance(auth.InviteTTL)
		_, err = w.Auth.RedeemInvite(ctx, inv.Code, "late")
		wantStatus(t, err, 401, "redeem at the TTL")
	})

	t.Run("unknown codes look the same", func(t *testing.T) {
		_, err := w.Auth.RedeemInvite(ctx, auth.InvitePrefix+strings.Repeat("A", 43), "x")
		wantStatus(t, err, 401, "unknown code")
		_, err = w.Auth.RedeemInvite(ctx, "not-a-code", "x")
		wantStatus(t, err, 401, "malformed code")
	})

	t.Run("the code is stored only as a hash", func(t *testing.T) {
		inv, err := w.Auth.CreateInvite(ctx, w.Admin.P, u.ID)
		if err != nil {
			t.Fatal(err)
		}
		var stored []byte
		if err := w.Owner.QueryRow(ctx, `SELECT code_hash FROM invites WHERE id = $1`, inv.ID).Scan(&stored); err != nil {
			t.Fatal(err)
		}
		var auditHits int
		if err := w.Owner.QueryRow(ctx, `SELECT count(*) FROM audit_log WHERE detail::text LIKE '%' || $1 || '%'`,
			inv.Code).Scan(&auditHits); err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(stored, auth.Hash(inv.Code)) || auditHits != 0 {
			t.Fatalf("invite code: stored %x, audit rows holding it %d, want only its hash", stored, auditHits)
		}
	})
}

func TestTokenLifetimes(t *testing.T) {
	w := testdb.NewWorld(t)
	ctx := testdb.Ctx(t)

	t.Run("revoked tokens are rejected", func(t *testing.T) {
		eng := w.User(t, "rev", domain.RoleEngineer)
		info, err := w.Auth.RevokeToken(ctx, eng.P, eng.P.TokenID)
		if err != nil || info.RevokedAt == nil {
			t.Fatalf("revoke = %+v, %v", info, err)
		}
		_, err = w.Auth.Authenticate(ctx, eng.Token)
		wantStatus(t, err, 401, "revoked token")
		// Revoking twice keeps the first revocation time.
		again, err := w.Auth.RevokeToken(ctx, w.Admin.P, eng.P.TokenID)
		if err != nil || !again.RevokedAt.Equal(*info.RevokedAt) {
			t.Fatalf("second revoke = %+v, %v", again, err)
		}
	})

	t.Run("user tokens expire after 90 days", func(t *testing.T) {
		eng := w.User(t, "old", domain.RoleEngineer)
		w.Clock.Advance(auth.UserTokenTTL - time.Second)
		if _, err := w.Auth.Authenticate(ctx, eng.Token); err != nil {
			t.Fatalf("a second before expiry: %v", err)
		}
		w.Clock.Advance(time.Second)
		_, err := w.Auth.Authenticate(ctx, eng.Token)
		wantStatus(t, err, 401, "expired user token")
	})

	t.Run("session tokens expire, refresh, and cap at 24 hours", func(t *testing.T) {
		eng := w.User(t, "sess", domain.RoleEngineer)
		proj := w.Project(t, "lifetimes")
		_, tok := w.Session(t, eng, proj.ID)
		for range 3 {
			w.Clock.Advance(7 * time.Hour)
			info, err := w.Auth.RefreshSessionToken(ctx, tok.P)
			if err != nil {
				t.Fatalf("refresh at %s: %v", w.Clock.Now().Sub(testdb.Start), err)
			}
			if !info.ExpiresAt.After(w.Clock.Now()) {
				t.Fatalf("refreshed token already expired: %v", info.ExpiresAt)
			}
		}
		// 21 hours in, the refresh above hit the 24 hour cap.
		w.Clock.Advance(3 * time.Hour)
		_, err := w.Auth.Authenticate(ctx, tok.Token)
		wantStatus(t, err, 401, "session token past its max age")
		_, err = w.Auth.RefreshSessionToken(ctx, tok.P)
		wantStatus(t, err, 401, "refresh past max age")
	})

	t.Run("a token presented as another kind is rejected", func(t *testing.T) {
		eng := w.User(t, "kind", domain.RoleEngineer)
		forged := "zt_a_" + strings.TrimPrefix(eng.Token, "zt_u_")
		_, err := w.Auth.Authenticate(ctx, forged)
		wantStatus(t, err, 401, "user token relabeled as admin")
	})

	t.Run("integration tokens carry exactly one scope and no user", func(t *testing.T) {
		sec, info, err := w.Auth.CreateIntegrationToken(ctx, w.Admin.P, "slack", auth.ScopeChecksRead)
		if err != nil {
			t.Fatal(err)
		}
		p, err := w.Auth.Authenticate(ctx, sec.Value)
		if err != nil || p.Kind != domain.TokenIntegration || p.Human() || len(p.Scopes) != 1 || info.UserID != nil {
			t.Fatalf("integration principal = %+v, info %+v, %v", p, info, err)
		}
		_, _, err = w.Auth.CreateIntegrationToken(ctx, w.Admin.P, "bad", "*")
		wantStatus(t, err, 400, "wildcard integration scope")
	})

	rep, err := audit.Verify(ctx, w.App)
	if err != nil || !rep.OK() {
		t.Fatalf("audit chain: %+v, %v", rep, err)
	}
}

func TestTokensAreStoredOnlyAsHashes(t *testing.T) {
	w := testdb.NewWorld(t)
	ctx := testdb.Ctx(t)
	eng := w.User(t, "eng", domain.RoleEngineer)
	_, sess := w.Session(t, eng, w.Project(t, "core").ID)
	for _, tok := range []string{w.Admin.Token, eng.Token, sess.Token} {
		for _, q := range []string{
			`SELECT count(*) FROM tokens WHERE display_prefix = $1 OR label = $1`,
			`SELECT count(*) FROM audit_log WHERE detail::text LIKE '%' || $1 || '%'`,
		} {
			var n int
			if err := w.Owner.QueryRow(ctx, q, tok).Scan(&n); err != nil {
				t.Fatal(err)
			}
			if n != 0 {
				t.Fatalf("%s: found a full token in the database", q)
			}
		}
	}
	if strings.Contains(w.Logs.String(), eng.Token) || strings.Contains(w.Logs.String(), sess.Token) {
		t.Fatal("a token reached the log")
	}
}
