// SPDX-License-Identifier: Apache-2.0
// ADR-0013 section 2: the daily cron deletes rows past their retention time.
import { DAY_SEC } from './domain.ts';
import type { RequestId } from './ids.ts';
import type { Logger, RetentionTable } from './log.ts';

export const UNVERIFIED_USER_TTL_SEC = 7 * DAY_SEC;
export const MAGIC_LINK_GRACE_SEC = DAY_SEC;
export const RATE_LIMIT_GRACE_SEC = DAY_SEC;
export const BILLING_EVENT_TTL_SEC = 90 * DAY_SEC;

/** Never-verified users older than 7 days, with the org and links that hang off them. */
const STALE_USERS = 'SELECT id FROM users WHERE email_verified_at IS NULL AND created_at < ?1';

const DELETES: readonly { table: RetentionTable | null; sql: string; age: number }[] = [
  {
    table: 'magic_links',
    sql: `DELETE FROM magic_links WHERE user_id IN (${STALE_USERS})`,
    age: UNVERIFIED_USER_TTL_SEC,
  },
  {
    table: null,
    sql: `DELETE FROM orgs WHERE user_id IN (${STALE_USERS})`,
    age: UNVERIFIED_USER_TTL_SEC,
  },
  {
    table: 'users',
    sql: 'DELETE FROM users WHERE email_verified_at IS NULL AND created_at < ?1',
    age: UNVERIFIED_USER_TTL_SEC,
  },
  {
    table: 'magic_links',
    sql: 'DELETE FROM magic_links WHERE expires_at < ?1',
    age: MAGIC_LINK_GRACE_SEC,
  },
  { table: 'sessions', sql: 'DELETE FROM sessions WHERE expires_at <= ?1', age: 0 },
  { table: 'oauth_pending', sql: 'DELETE FROM oauth_pending WHERE expires_at <= ?1', age: 0 },
  {
    table: 'rate_limits',
    sql: 'DELETE FROM rate_limits WHERE window_end < ?1',
    age: RATE_LIMIT_GRACE_SEC,
  },
  {
    table: 'billing_events',
    sql: 'DELETE FROM billing_events WHERE received_at < ?1',
    age: BILLING_EVENT_TTL_SEC,
  },
];

/** Runs every delete in one batch and logs how many rows each table lost. */
export async function runRetention(
  db: D1Database,
  input: { nowSec: number; logger: Logger; requestId: RequestId },
): Promise<void> {
  const results = await db.batch(
    DELETES.map(({ sql, age }) => db.prepare(sql).bind(input.nowSec - age)),
  );
  const counts = new Map<RetentionTable, number>();
  DELETES.forEach(({ table }, i) => {
    if (table !== null)
      counts.set(table, (counts.get(table) ?? 0) + (results[i]?.meta.changes ?? 0));
  });
  for (const [table, count] of counts) {
    input.logger.log({
      event: 'retention',
      requestId: input.requestId,
      outcome: 'ok',
      table,
      count,
    });
  }
}
