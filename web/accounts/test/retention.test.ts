// SPDX-License-Identifier: Apache-2.0
// ADR-0013 section 2: the daily cron deletes each row once its retention time has passed.
import {
  createExecutionContext,
  createScheduledController,
  waitOnExecutionContext,
} from 'cloudflare:test';
import { env } from 'cloudflare:workers';
import { describe, expect, it } from 'vitest';
import { DAY_SEC } from '../src/domain.ts';
import { RequestId } from '../src/ids.ts';
import worker from '../src/index.ts';
import { runRetention } from '../src/retention.ts';
import { harness, signupForm, signUpAndVerify, START, type Harness } from './harness.ts';

const NOW = START + 400 * DAY_SEC;
const REQUEST = RequestId.parse(`req_${'0'.repeat(32)}`);

function hexId(prefix: string, n: number): string {
  return `${prefix}_${n.toString(16).padStart(32, '0')}`;
}

async function insertUser(n: number, createdAt: number, verifiedAt: number | null): Promise<void> {
  await env.DB.batch([
    env.DB.prepare(
      `INSERT INTO users (id, email, name, role, country, heard_from, agents, terms_accepted_at,
         terms_version, privacy_accepted_at, privacy_version, email_verified_at, created_at)
       VALUES (?, ?, 'Ada', 'Lead', 'GB', '', '["codex"]', ?, 'v', ?, 'v', ?, ?)`,
    ).bind(
      hexId('usr', n),
      `user${String(n)}@example.com`,
      createdAt,
      createdAt,
      verifiedAt,
      createdAt,
    ),
    env.DB.prepare(
      `INSERT INTO orgs (id, user_id, company, team_size, status, created_at)
       VALUES (?, ?, 'Example Ltd', '1-10', 'waitlisted', ?)`,
    ).bind(hexId('org', n), hexId('usr', n), createdAt),
  ]);
}

async function insertLink(hash: string, user: number, expiresAt: number): Promise<void> {
  await env.DB.prepare(
    `INSERT INTO magic_links (token_hash, user_id, purpose, expires_at) VALUES (?, ?, 'login', ?)`,
  )
    .bind(hash, hexId('usr', user), expiresAt)
    .run();
}

async function insertSession(hash: string, user: number, expiresAt: number): Promise<void> {
  await env.DB.prepare(
    `INSERT INTO sessions (id_hash, user_id, csrf_token, created_at, expires_at)
     VALUES (?, ?, 'csrf', ?, ?)`,
  )
    .bind(hash, hexId('usr', user), expiresAt - 7 * DAY_SEC, expiresAt)
    .run();
}

async function insertOauthPending(hash: string, expiresAt: number): Promise<void> {
  await env.DB.prepare(
    `INSERT INTO oauth_pending (id_hash, github_id, email, name, expires_at)
     VALUES (?, 1, 'gh@example.com', 'Ada', ?)`,
  )
    .bind(hash, expiresAt)
    .run();
}

async function insertRateLimit(key: string, windowEnd: number): Promise<void> {
  await env.DB.prepare(
    'INSERT INTO rate_limits (key, window_start, window_end, count) VALUES (?, ?, ?, 1)',
  )
    .bind(key, windowEnd - 3600, windowEnd)
    .run();
}

async function insertBillingEvent(id: string, receivedAt: number): Promise<void> {
  await env.DB.prepare(
    `INSERT INTO billing_events (provider, event_id, type, received_at) VALUES ('paddle', ?, 'x', ?)`,
  )
    .bind(id, receivedAt)
    .run();
}

async function column(sql: string): Promise<unknown[]> {
  const rows = await env.DB.prepare(sql).raw();
  return rows.map((row) => row[0]);
}

async function remaining(): Promise<Record<string, unknown[]>> {
  return {
    users: await column('SELECT id FROM users ORDER BY id'),
    orgs: await column('SELECT id FROM orgs ORDER BY id'),
    magic_links: await column('SELECT token_hash FROM magic_links ORDER BY token_hash'),
    sessions: await column('SELECT id_hash FROM sessions ORDER BY id_hash'),
    oauth_pending: await column('SELECT id_hash FROM oauth_pending ORDER BY id_hash'),
    rate_limits: await column('SELECT key FROM rate_limits ORDER BY key'),
    billing_events: await column('SELECT event_id FROM billing_events ORDER BY event_id'),
  };
}

function retentionCounts(h: Harness): Record<string, number | undefined> {
  return Object.fromEntries(
    h.logs.filter((l) => l.event === 'retention').map((l) => [l.table ?? '', l.count]),
  );
}

describe('retention', () => {
  it('deletes each kind of row just past its time and keeps the row just inside it', async () => {
    const h = harness();
    // 1: never verified, 7 days and 1 second old. 2: never verified, exactly 7 days old.
    // 3: verified long ago, kept until the account is deleted.
    await insertUser(1, NOW - 7 * DAY_SEC - 1, null);
    await insertUser(2, NOW - 7 * DAY_SEC, null);
    await insertUser(3, NOW - 300 * DAY_SEC, NOW - 300 * DAY_SEC);
    await insertLink('link-of-stale-user', 1, NOW + 600);
    await insertLink('link-expired-a-day-ago', 3, NOW - DAY_SEC - 1);
    await insertLink('link-expired-just-under-a-day-ago', 3, NOW - DAY_SEC);
    await insertSession('session-expiring-now', 3, NOW);
    await insertSession('session-still-valid', 3, NOW + 1);
    await insertOauthPending('pending-expiring-now', NOW);
    await insertOauthPending('pending-still-valid', NOW + 1);
    await insertRateLimit('window-ended-a-day-ago', NOW - DAY_SEC - 1);
    await insertRateLimit('window-ended-just-under-a-day-ago', NOW - DAY_SEC);
    await insertBillingEvent('evt_old', NOW - 90 * DAY_SEC - 1);
    await insertBillingEvent('evt_recent', NOW - 90 * DAY_SEC);

    await runRetention(env.DB, { nowSec: NOW, logger: h.deps.logger, requestId: REQUEST });

    expect(await remaining()).toEqual({
      users: [hexId('usr', 2), hexId('usr', 3)],
      orgs: [hexId('org', 2), hexId('org', 3)],
      magic_links: ['link-expired-just-under-a-day-ago'],
      sessions: ['session-still-valid'],
      oauth_pending: ['pending-still-valid'],
      rate_limits: ['window-ended-just-under-a-day-ago'],
      billing_events: ['evt_recent'],
    });
    expect(retentionCounts(h)).toEqual({
      users: 1,
      magic_links: 2,
      sessions: 1,
      oauth_pending: 1,
      rate_limits: 1,
      billing_events: 1,
    });
  });

  it('keeps licenses and approved orgs however old they are', async () => {
    const h = harness();
    const browser = h.browser();
    await signUpAndVerify(h, browser, 'keeper@example.com');
    await env.DB.prepare(
      `INSERT INTO licenses (id, org_id, kid, tier, seats, features, issued_at, expires_at, file)
       SELECT ?, id, 'kid', 'team', 1, '[]', 1, 2, '{}' FROM orgs`,
    )
      .bind(hexId('lic', 1))
      .run();

    await runRetention(env.DB, {
      nowSec: START + 1000 * DAY_SEC,
      logger: h.deps.logger,
      requestId: REQUEST,
    });

    const left = await remaining();
    expect([left.users?.length, left.orgs?.length]).toEqual([1, 1]);
    expect(await column('SELECT id FROM licenses')).toEqual([hexId('lic', 1)]);
  });

  it('frees the email of a sign-up that was never verified, so it can sign up again', async () => {
    const h = harness();
    const browser = h.browser();
    await browser.post('/signup', signupForm('late@example.com'));
    const [firstId] = await column('SELECT id FROM users');

    h.clock.now += 7 * DAY_SEC + 1;
    await runRetention(env.DB, { nowSec: h.clock.now, logger: h.deps.logger, requestId: REQUEST });
    expect((await remaining()).users).toEqual([]);

    const sent = h.emails.length;
    expect((await browser.post('/signup', signupForm('late@example.com'))).status).toBe(200);
    const ids = await column('SELECT id FROM users');
    expect(ids).toHaveLength(1);
    expect(ids[0]).not.toBe(firstId);
    expect(h.emails.slice(sent).map((m) => m.to)).toEqual(['late@example.com']);
  });

  it('runs from the Worker cron trigger', async () => {
    await insertUser(1, 1, null);
    await insertUser(2, 1, 1);
    await insertSession('session-from-1970', 2, 1);
    await insertSession('session-far-ahead', 2, 4_000_000_000);
    await insertBillingEvent('evt_from_1970', 1);

    const ctx = createExecutionContext();
    worker.scheduled(
      createScheduledController({ scheduledTime: Date.now(), cron: '17 3 * * *' }),
      env,
      ctx,
    );
    await waitOnExecutionContext(ctx);

    const left = await remaining();
    expect(left.users).toEqual([hexId('usr', 2)]);
    expect(left.sessions).toEqual(['session-far-ahead']);
    expect(left.billing_events).toEqual([]);
  });
});
