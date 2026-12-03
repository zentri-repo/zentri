// SPDX-License-Identifier: Apache-2.0
import { env } from 'cloudflare:workers';
import { describe, expect, it } from 'vitest';
import {
  approveInDb,
  githubRoundTrip,
  harness,
  lastLinkToken,
  signUpAndVerify,
  type Browser,
  type Harness,
} from './harness.ts';

const EMAIL = 'ada@example.com';
const OTHER = 'grace@example.com';

/** Rows tied to the user with `email`, table by table. */
async function rowsOf(email: string): Promise<Record<string, number>> {
  const user = '(SELECT id FROM users WHERE email = ?1)';
  const org = `(SELECT id FROM orgs WHERE user_id IN ${user})`;
  const counts: Record<string, string> = {
    users: 'SELECT COUNT(*) AS n FROM users WHERE email = ?1',
    orgs: `SELECT COUNT(*) AS n FROM orgs WHERE user_id IN ${user}`,
    licenses: `SELECT COUNT(*) AS n FROM licenses WHERE org_id IN ${org}`,
    sessions: `SELECT COUNT(*) AS n FROM sessions WHERE user_id IN ${user}`,
    magic_links: `SELECT COUNT(*) AS n FROM magic_links WHERE user_id IN ${user}`,
    oauth_pending: 'SELECT COUNT(*) AS n FROM oauth_pending WHERE email = ?1',
  };
  const result: Record<string, number> = {};
  for (const [table, sql] of Object.entries(counts)) {
    result[table] = (await env.DB.prepare(sql).bind(email).first<number>('n')) ?? 0;
  }
  return result;
}

/** A user with a row in every table that can hold their data. */
async function fullAccount(h: Harness, email: string, ip: string): Promise<Browser> {
  const browser = h.browser(ip);
  await signUpAndVerify(h, browser, email);
  await approveInDb(email, 'team', 10);
  await browser.post('/licenses', { _csrf: await browser.csrf() });
  await env.DB.prepare(
    `INSERT INTO oauth_pending (id_hash, github_id, email, name, expires_at)
     VALUES (?, ?, ?, 'Someone', ?)`,
  )
    .bind(`pending-${email}`, 4242, email, h.clock.now + 1800)
    .run();
  return browser;
}

describe('export', () => {
  it('returns everything stored about the user as a JSON attachment, and nothing else', async () => {
    const h = harness();
    const browser = await fullAccount(h, EMAIL, '203.0.113.7');
    await fullAccount(h, OTHER, '203.0.113.8');

    const response = await browser.get('/account/export');
    expect(response.status).toBe(200);
    expect(response.headers.get('content-type')).toBe('application/json; charset=utf-8');
    expect(response.headers.get('content-disposition')).toBe(
      'attachment; filename="zentri-account.json"',
    );
    const text = await response.text();
    expect(text).not.toContain(OTHER);
    const data: unknown = JSON.parse(text);
    const file = await env.DB.prepare(
      'SELECT file FROM licenses WHERE org_id IN (SELECT id FROM orgs WHERE user_id IN (SELECT id FROM users WHERE email = ?))',
    )
      .bind(EMAIL)
      .first<string>('file');
    expect(data).toMatchObject({
      user: {
        email: EMAIL,
        name: 'Ada Example',
        role: 'Platform lead',
        country: 'GB',
        heard_from: 'A colleague',
        agents: ['claude-code', 'codex'],
        terms_version: '2026-12-03',
        privacy_version: '2026-12-03',
      },
      org: { company: 'Example Ltd', team_size: '11-50', status: 'approved', tier: 'team' },
      licenses: [{ tier: 'team', seats: 10, file }],
      sessions: [{ created_at: h.clock.now }],
      magic_links: [{ purpose: 'signup', used_at: h.clock.now }],
    });
    expect(h.logs.at(-1)).toMatchObject({ event: 'account_export', outcome: 'ok' });
  });
});

describe('delete', () => {
  it('needs the confirmation box and deletes nothing without it', async () => {
    const h = harness();
    const browser = await fullAccount(h, EMAIL, '203.0.113.7');
    const before = await rowsOf(EMAIL);

    const response = await browser.post('/account/delete', { _csrf: await browser.csrf() });
    expect(response.status).toBe(400);
    expect(await response.text()).toContain('Check these fields: confirm.');
    expect(await rowsOf(EMAIL)).toEqual(before);
  });

  it('removes every row tied to the user, signs them out, and leaves others alone', async () => {
    const h = harness();
    const browser = await fullAccount(h, EMAIL, '203.0.113.7');
    await fullAccount(h, OTHER, '203.0.113.8');
    expect(Object.values(await rowsOf(EMAIL)).every((n) => n > 0)).toBe(true);
    const otherBefore = await rowsOf(OTHER);

    const response = await browser.post('/account/delete', {
      _csrf: await browser.csrf(),
      confirm: 'on',
    });
    expect(response.status).toBe(200);
    expect(await response.text()).toContain('Account deleted');
    expect(response.headers.getSetCookie().join()).toMatch(/__Host-zentri_session=;.*Max-Age=0/);

    expect(await rowsOf(EMAIL)).toEqual({
      users: 0,
      orgs: 0,
      licenses: 0,
      sessions: 0,
      magic_links: 0,
      oauth_pending: 0,
    });
    expect(await rowsOf(OTHER)).toEqual(otherBefore);
    expect((await browser.get('/dashboard')).status).toBe(303);
  });

  it('lets the same email sign up again afterwards', async () => {
    const h = harness();
    const browser = await fullAccount(h, EMAIL, '203.0.113.7');
    await browser.post('/account/delete', { _csrf: await browser.csrf(), confirm: 'on' });

    await signUpAndVerify(h, h.browser('203.0.113.9'), EMAIL);
    expect(await rowsOf(EMAIL)).toMatchObject({ users: 1, orgs: 1, licenses: 0 });
  });
});

describe('logs', () => {
  it('hold no email, name, company, token, cookie, IP, or license through a whole visit', async () => {
    const h = harness();
    const admin = h.browser('203.0.113.8');
    await signUpAndVerify(h, admin, 'admin@example.com');
    const browser = h.browser('203.0.113.7');
    await signUpAndVerify(h, browser, EMAIL);
    const linkToken = lastLinkToken(h, EMAIL);
    const session = browser.cookies.get('__Host-zentri_session') ?? '';
    const csrf = await browser.csrf();
    const org = await env.DB.prepare(
      'SELECT id FROM orgs WHERE user_id = (SELECT id FROM users WHERE email = ?)',
    )
      .bind(EMAIL)
      .first<string>('id');
    await admin.post(`/admin/orgs/${String(org)}/approve`, {
      _csrf: await admin.csrf(),
      tier: 'business',
      seats: '20',
    });
    await admin.get('/admin/export.csv');
    await browser.post('/account/profile', {
      _csrf: csrf,
      name: 'Ada Lovelace',
      role: 'CTO',
      country: 'FR',
      agents: 'codex',
    });
    await browser.post('/licenses', { _csrf: csrf });
    const license = await env.DB.prepare('SELECT id, file FROM licenses').first<{
      id: string;
      file: string;
    }>();
    await browser.get(`/licenses/${String(license?.id)}/download`);
    await browser.get('/account/export');
    h.github.identity = { id: 99, email: 'new@example.com', name: 'New Person' };
    await githubRoundTrip(h.browser('203.0.113.11'));
    await browser.post('/account/delete', { _csrf: csrf, confirm: 'on' });

    const events = new Set(h.logs.map((entry) => entry.event));
    for (const event of ['signup', 'verify', 'admin_approve', 'email_send', 'license_generate']) {
      expect(events).toContain(event);
    }
    for (const event of [
      'license_download',
      'account_export',
      'account_delete',
      'oauth_callback',
    ]) {
      expect(events).toContain(event);
    }
    const signature = /"sig":"([^"]+)"/.exec(String(license?.file))?.[1] ?? 'no signature';
    const logs = JSON.stringify(h.logs);
    for (const secret of [
      '@example.com',
      'Ada Example',
      'Ada Lovelace',
      'New Person',
      'Example Ltd',
      linkToken,
      session,
      csrf,
      '203.0.113.',
      signature,
    ]) {
      expect(logs).not.toContain(secret);
    }
  });
});
