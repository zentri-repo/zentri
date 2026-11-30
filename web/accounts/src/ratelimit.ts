// SPDX-License-Identifier: Apache-2.0
// ADR-0013 section 5.2: fixed windows counted in D1. The key is an HMAC, so D1 never holds
// the IP or the email it counts.
import { hmacHex } from './crypto.ts';

export interface Limit {
  readonly max: number;
  readonly windowSec: number;
}

export const LIMITS = {
  auth_post: { max: 10, windowSec: 10 * 60 },
  link_sent: { max: 3, windowSec: 60 * 60 },
  oauth_or_confirm: { max: 20, windowSec: 10 * 60 },
  license_generate: { max: 10, windowSec: 24 * 60 * 60 },
} as const satisfies Record<string, Limit>;

export type LimitName = keyof typeof LIMITS;

export function windowFor(limit: Limit, nowSec: number): { start: number; end: number } {
  const start = nowSec - (nowSec % limit.windowSec);
  return { start, end: start + limit.windowSec };
}

/** Counts one hit and answers whether it is within the limit. */
export async function hit(
  db: D1Database,
  secret: string,
  name: LimitName,
  subject: string,
  nowSec: number,
): Promise<boolean> {
  const limit = LIMITS[name];
  const { start, end } = windowFor(limit, nowSec);
  const key = await hmacHex(secret, `${name}:${subject}`);
  const count = await db
    .prepare(
      `INSERT INTO rate_limits (key, window_start, window_end, count) VALUES (?, ?, ?, 1)
       ON CONFLICT (key, window_start) DO UPDATE SET count = count + 1
       RETURNING count`,
    )
    .bind(key, start, end)
    .first<number>('count');
  return count !== null && count <= limit.max;
}
