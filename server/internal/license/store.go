// SPDX-License-Identifier: Apache-2.0

package license

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"zentri.dev/zentri/server/internal/audit"
	"zentri.dev/zentri/server/internal/store"
)

// Store keeps the installed license file and counts seats.
type Store interface {
	// File returns the installed file, or nil when none is installed.
	File(ctx context.Context) ([]byte, error)
	// Replace installs file in place of any other and records e in the
	// audit log, both in one transaction.
	Replace(ctx context.Context, file []byte, at time.Time, e audit.Entry) error
	// ActiveHumans counts the users who hold a live user or admin token at
	// now. Agents' session tokens and integration tokens do not count.
	ActiveHumans(ctx context.Context, now time.Time) (int64, error)
}

// NewStore returns the Postgres Store over the license table.
func NewStore(db store.DB) Store { return pgStore{db: db} }

type pgStore struct{ db store.DB }

func (p pgStore) File(ctx context.Context) ([]byte, error) {
	var file []byte
	err := p.db.QueryRow(ctx, "SELECT file FROM license WHERE id").Scan(&file)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return nil, nil
	case err != nil:
		return nil, fmt.Errorf("license: read: %w", err)
	}
	return file, nil
}

func (p pgStore) Replace(ctx context.Context, file []byte, at time.Time, e audit.Entry) error {
	return store.InTx(ctx, p.db, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `
			INSERT INTO license (id, file, installed_at) VALUES (true, $1, $2)
			ON CONFLICT (id) DO UPDATE SET file = EXCLUDED.file, installed_at = EXCLUDED.installed_at`,
			file, at)
		if err != nil {
			return fmt.Errorf("license: write: %w", err)
		}
		_, err = audit.Append(ctx, tx, e)
		return err
	})
}

func (p pgStore) ActiveHumans(ctx context.Context, now time.Time) (int64, error) {
	var n int64
	err := p.db.QueryRow(ctx, `
		SELECT count(DISTINCT user_id) FROM tokens
		WHERE kind IN ('user', 'admin') AND revoked_at IS NULL AND (expires_at IS NULL OR expires_at > $1)`,
		now).Scan(&n)
	if err != nil {
		return 0, fmt.Errorf("license: count users: %w", err)
	}
	return n, nil
}
