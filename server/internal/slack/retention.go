// SPDX-License-Identifier: Apache-2.0

package slack

import (
	"context"
	"fmt"
	"time"
)

// Prune deletes every delivery row created more than 30 days ago and
// returns how many it deleted. The coordinator's role cannot delete from the
// outbox, so it calls prune_slack_deliveries (migration 00012), which runs
// as zentri_retention and reads the 30 days from the database clock.
func (s *Service) Prune(ctx context.Context) (int64, error) {
	var n int64
	if err := s.db.QueryRow(ctx, `SELECT prune_slack_deliveries()`).Scan(&n); err != nil {
		return 0, fmt.Errorf("slack: prune deliveries: %w", err)
	}
	s.metrics.SlackDeliveriesPruned(n)
	return n, nil
}

// Run prunes the outbox every interval until ctx ends.
func (s *Service) Run(ctx context.Context, interval time.Duration) {
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			n, err := s.Prune(ctx)
			if err != nil && ctx.Err() == nil {
				s.log.Error("slack: prune deliveries", "error", err)
			}
			if n > 0 {
				s.log.Info("slack: prune deliveries", "pruned", n)
			}
		}
	}
}
