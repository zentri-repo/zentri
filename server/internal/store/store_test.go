// SPDX-License-Identifier: Apache-2.0

package store

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

func TestNewIDIsVersion7AndSorts(t *testing.T) {
	a, b := NewID(), NewID()
	if a.Version() != 7 {
		t.Fatalf("version = %d, want 7", a.Version())
	}
	if a.String() >= b.String() {
		t.Fatalf("IDs do not sort by creation: %s then %s", a, b)
	}
}

func TestOpenDoesNotEchoURL(t *testing.T) {
	_, err := Open(context.Background(), "postgres://u:hunter2@[::1")
	if err == nil {
		t.Fatal("want an error for a malformed URL")
	}
	if got := err.Error(); strings.Contains(got, "hunter2") {
		t.Fatalf("error leaks the password: %q", got)
	}
}

type fakeTx struct {
	pgx.Tx
	committed, rolledBack *int
}

func (f fakeTx) Commit(context.Context) error   { *f.committed++; return nil }
func (f fakeTx) Rollback(context.Context) error { *f.rolledBack++; return nil }

type fakeDB struct{ committed, rolledBack int }

func (d *fakeDB) Begin(context.Context) (pgx.Tx, error) {
	return fakeTx{committed: &d.committed, rolledBack: &d.rolledBack}, nil
}

func TestInTxRetriesDeadlocks(t *testing.T) {
	db := &fakeDB{}
	calls := 0
	err := InTx(context.Background(), db, func(pgx.Tx) error {
		calls++
		if calls < 3 {
			return &pgconn.PgError{Code: codeDeadlockDetected}
		}
		return nil
	})
	if err != nil || calls != 3 || db.committed != 1 || db.rolledBack != 2 {
		t.Fatalf("err=%v calls=%d committed=%d rolledBack=%d", err, calls, db.committed, db.rolledBack)
	}
}

func TestInTxStopsOnOtherErrors(t *testing.T) {
	db := &fakeDB{}
	boom := errors.New("boom")
	calls := 0
	err := InTx(context.Background(), db, func(pgx.Tx) error { calls++; return boom })
	if !errors.Is(err, boom) || calls != 1 || db.rolledBack != 1 || db.committed != 0 {
		t.Fatalf("err=%v calls=%d committed=%d rolledBack=%d", err, calls, db.committed, db.rolledBack)
	}
}

func TestInTxGivesUpAfterMaxAttempts(t *testing.T) {
	db := &fakeDB{}
	calls := 0
	err := InTx(context.Background(), db, func(pgx.Tx) error {
		calls++
		return &pgconn.PgError{Code: codeSerializationFailure}
	})
	if !Retryable(err) || calls != maxAttempts {
		t.Fatalf("err=%v calls=%d", err, calls)
	}
}
