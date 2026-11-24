// SPDX-License-Identifier: Apache-2.0

package audit

import (
	"context"

	"github.com/jackc/pgx/v5"
)

// Log collects the entries of one transaction so they can be appended as its
// last statements. Taking the chain lock last keeps it held briefly and
// avoids lock-order deadlocks with the rows the transaction changes.
type Log struct {
	entries []Entry
}

// Add queues an entry.
func (l *Log) Add(e Entry) { l.entries = append(l.entries, e) }

// Flush appends every queued entry in order inside tx.
func (l *Log) Flush(ctx context.Context, tx pgx.Tx) error {
	for _, e := range l.entries {
		if _, err := Append(ctx, tx, e); err != nil {
			return err
		}
	}
	l.entries = nil
	return nil
}
