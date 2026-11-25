// SPDX-License-Identifier: Apache-2.0

//go:build integration

package audit_test

import (
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"zentri.dev/zentri/server/internal/audit"
	"zentri.dev/zentri/server/internal/store"
	"zentri.dev/zentri/server/internal/testdb"
)

// appendN writes n entries through the app role, one transaction each.
func appendN(t *testing.T, db *testdb.DB, n int, at time.Time) {
	t.Helper()
	ctx := testdb.Ctx(t)
	for i := range n {
		err := store.InTx(ctx, db.App, func(tx pgx.Tx) error {
			_, err := audit.Append(ctx, tx, audit.Entry{
				At: at.Add(time.Duration(i) * time.Millisecond), Actor: audit.System, Action: "test.append",
				TargetKind: "test", TargetID: fmt.Sprint(i), Detail: map[string]any{"i": i, "note": "<ok> & \"quoted\""},
			})
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
	}
}

func verify(t *testing.T, db *testdb.DB) audit.Report {
	t.Helper()
	rep, err := audit.Verify(testdb.Ctx(t), db.App)
	if err != nil {
		t.Fatal(err)
	}
	return rep
}

func TestAuditChainDetectsTampering(t *testing.T) {
	cases := []struct {
		name   string
		tamper string
		broken int64
	}{
		{"edited detail", `UPDATE audit_log SET detail = '{"i": 99}' WHERE seq = 4`, 4},
		{"edited actor", `UPDATE audit_log SET actor_kind = 'user', actor_id = '00000000-0000-7000-8000-000000000001' WHERE seq = 3`, 3},
		{"edited time", `UPDATE audit_log SET at = at + interval '1 second' WHERE seq = 2`, 2},
		{"rehashed row breaks the next link", `UPDATE audit_log SET hash = sha256(hash) WHERE seq = 5`, 5},
		{"deleted row", `DELETE FROM audit_log WHERE seq = 3`, 3},
		{"deleted first row", `DELETE FROM audit_log WHERE seq = 1`, 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			db := testdb.New(t)
			appendN(t, db, 8, testdb.Start)
			if rep := verify(t, db); !rep.OK() || rep.Rows != 8 {
				t.Fatalf("before tampering: %+v", rep)
			}
			// Only the schema owner can do this. The app role cannot (below).
			if _, err := db.Owner.Exec(testdb.Ctx(t), tc.tamper); err != nil {
				t.Fatal(err)
			}
			rep := verify(t, db)
			if rep.OK() || rep.BrokenSeq != tc.broken {
				t.Fatalf("after tampering: %+v, want broken at seq %d", rep, tc.broken)
			}
			if rep.Rows != tc.broken-1 {
				t.Errorf("rows verified before the break = %d, want %d", rep.Rows, tc.broken-1)
			}
		})
	}

	t.Run("truncated tail changes the head", func(t *testing.T) {
		db := testdb.New(t)
		appendN(t, db, 5, testdb.Start)
		before := verify(t, db)
		if _, err := db.Owner.Exec(testdb.Ctx(t), `DELETE FROM audit_log WHERE seq = 5`); err != nil {
			t.Fatal(err)
		}
		after := verify(t, db)
		// The chain alone still verifies. Only the exported head shows it.
		if !after.OK() || string(after.Head) == string(before.Head) {
			t.Fatalf("after truncation: %+v, want a valid chain with a different head", after)
		}
	})
}

func TestAppRoleCannotRewriteAudit(t *testing.T) {
	db := testdb.New(t)
	appendN(t, db, 2, testdb.Start)
	for _, sql := range []string{
		`UPDATE audit_log SET action = 'forged' WHERE seq = 1`,
		`DELETE FROM audit_log WHERE seq = 2`,
		`TRUNCATE audit_log`,
		`UPDATE users SET role = 'admin'`,
		`DELETE FROM sessions`,
		`DELETE FROM tokens`,
		`DROP TABLE audit_log`,
	} {
		_, err := db.App.Exec(testdb.Ctx(t), sql)
		var pgErr *pgconn.PgError
		if !errors.As(err, &pgErr) || pgErr.Code != "42501" {
			t.Errorf("%s as zentri_app: err = %v, want permission denied (42501)", sql, err)
		}
	}
	if rep := verify(t, db); !rep.OK() || rep.Rows != 2 {
		t.Fatalf("chain after refused writes: %+v", rep)
	}
}

func TestConcurrentAppendsKeepTheChain(t *testing.T) {
	db := testdb.New(t)
	const writers, each = 16, 10
	var wg sync.WaitGroup
	errs := make(chan error, writers*each)
	ctx := testdb.Ctx(t)
	gate := make(chan struct{})
	for w := range writers {
		wg.Go(func() {
			<-gate
			for i := range each {
				errs <- store.InTx(ctx, db.App, func(tx pgx.Tx) error {
					_, err := audit.Append(ctx, tx, audit.Entry{
						At: testdb.Start, Actor: audit.System, Action: "test.concurrent",
						TargetKind: "test", TargetID: fmt.Sprintf("%d-%d", w, i),
					})
					return err
				})
			}
		})
	}
	close(gate)
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	if rep := verify(t, db); !rep.OK() || rep.Rows != writers*each {
		t.Fatalf("chain = %+v, want %d intact rows", rep, writers*each)
	}
}

func TestRolledBackChangeLeavesNoAuditRow(t *testing.T) {
	db := testdb.New(t)
	ctx := testdb.Ctx(t)
	boom := errors.New("boom")
	err := store.InTx(ctx, db.App, func(tx pgx.Tx) error {
		if _, err := audit.Append(ctx, tx, audit.Entry{At: testdb.Start, Actor: audit.System, Action: "test.rollback", TargetKind: "test"}); err != nil {
			return err
		}
		return boom
	})
	if !errors.Is(err, boom) {
		t.Fatalf("err = %v", err)
	}
	appendN(t, db, 1, testdb.Start)
	if rep := verify(t, db); !rep.OK() || rep.Rows != 1 {
		t.Fatalf("chain = %+v, want one row with seq 1", rep)
	}
}
