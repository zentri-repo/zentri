// SPDX-License-Identifier: Apache-2.0
import { env } from 'cloudflare:workers';
import { describe, expect, it } from 'vitest';
import {
  harness,
  lastLinkToken,
  signupForm,
  signUpAndVerify,
  type Browser,
  type Harness,
} from './harness.ts';

const ADMIN = 'admin@example.com';
const USER = 'ada@example.com';

async function orgId(email: string): Promise<string> {
  const id = await env.DB.prepare(
    'SELECT orgs.id FROM orgs JOIN users ON users.id = orgs.user_id WHERE users.email = ?',
  )
    .bind(email)
    .first<string>('id');
  if (id === null) throw new Error(`no org for ${email}`);
  return id;
}

/** The admin and one user, each signed in from their own IP. */
async function adminAndUser(h: Harness): Promise<{ admin: Browser; user: Browser }> {
  const user = h.browser('203.0.113.7');
  await signUpAndVerify(h, user, USER);
  const admin = h.browser('203.0.113.8');
  await signUpAndVerify(h, admin, ADMIN);
  return { admin, user };
}

async function approve(
  admin: Browser,
  email: string,
  form: Record<string, string>,
): Promise<Response> {
  return admin.post(`/admin/orgs/${await orgId(email)}/approve`, {
    _csrf: await admin.csrf(),
    ...form,
  });
}

describe('admin access', () => {
  it('answers 404 on every admin route for a signed-out visitor or a non-admin', async () => {
    const h = harness();
    const { user } = await adminAndUser(h);
    const org = await orgId(USER);
    const visitor = h.browser('203.0.113.9');

    for (const browser of [visitor, user]) {
      expect((await browser.get('/admin')).status).toBe(404);
      expect((await browser.get('/admin/export.csv')).status).toBe(404);
      const posted = await browser.post(`/admin/orgs/${org}/approve`, {
        _csrf: browser === user ? await user.csrf() : '',
        tier: 'business',
        seats: '50',
      });
      expect(posted.status).toBe(404);
    }
    expect(await env.DB.prepare('SELECT status FROM orgs WHERE id = ?').bind(org).first()).toEqual({
      status: 'waitlisted',
    });
    expect(await (await user.get('/dashboard')).text()).not.toContain('href="/admin"');
  });

  it('lists verified sign-ups and leaves out unverified ones', async () => {
    const h = harness();
    const { admin } = await adminAndUser(h);
    await h.browser('203.0.113.10').post('/signup', signupForm('grace@example.com'));
    const page = await (await admin.get('/admin')).text();

    expect(page).toContain('2 verified.');
    expect(page).toContain(`<td>${USER}</td>`);
    expect(page).not.toContain('grace@example.com');
    expect(page).toContain(`action="/admin/orgs/${await orgId(USER)}/approve"`);
  });
});

describe('approval', () => {
  it('approves an org with a tier and seats, and emails the user once', async () => {
    const h = harness();
    const { admin, user } = await adminAndUser(h);
    h.clock.now += 60;
    const sent = h.emails.length;

    const response = await approve(admin, USER, { tier: 'business', seats: '40' });
    expect(response.status).toBe(303);
    const org = await env.DB.prepare(
      'SELECT status, tier, seats, approved_at FROM orgs WHERE id = ?',
    )
      .bind(await orgId(USER))
      .first();
    expect(org).toEqual({
      status: 'approved',
      tier: 'business',
      seats: 40,
      approved_at: h.clock.now,
    });
    const [email, ...more] = h.emails.slice(sent);
    expect(more).toEqual([]);
    expect(email).toMatchObject({ to: USER, purpose: 'approved' });
    expect(email?.text).toContain('https://accounts.example.com/dashboard');
    expect((await user.post('/licenses', { _csrf: await user.csrf() })).status).toBe(303);
  });

  it('changes the tier and seats of an approved org without a second email', async () => {
    const h = harness();
    const { admin } = await adminAndUser(h);
    await approve(admin, USER, { tier: 'team', seats: '10' });
    const approvedAt = h.clock.now;
    const sent = h.emails.length;
    h.clock.now += 3600;

    expect((await approve(admin, USER, { tier: 'business', seats: '25' })).status).toBe(303);
    const org = await env.DB.prepare('SELECT tier, seats, approved_at FROM orgs WHERE id = ?')
      .bind(await orgId(USER))
      .first();
    expect(org).toEqual({ tier: 'business', seats: 25, approved_at: approvedAt });
    expect(h.emails).toHaveLength(sent);
  });

  it('refuses a bad tier or seat count and an unknown org, and changes nothing', async () => {
    const h = harness();
    const { admin } = await adminAndUser(h);

    expect((await approve(admin, USER, { tier: 'gold', seats: '10' })).status).toBe(400);
    expect((await approve(admin, USER, { tier: 'team', seats: '0' })).status).toBe(400);
    expect((await approve(admin, USER, { tier: 'team', seats: '10001' })).status).toBe(400);
    const unknown = await admin.post(`/admin/orgs/org_${'0'.repeat(32)}/approve`, {
      _csrf: await admin.csrf(),
      tier: 'team',
      seats: '10',
    });
    expect(unknown.status).toBe(404);
    const statuses = await env.DB.prepare('SELECT status FROM orgs').all();
    expect(statuses.results).toEqual([{ status: 'waitlisted' }, { status: 'waitlisted' }]);
  });

  it('refuses an approval without the CSRF token', async () => {
    const h = harness();
    const { admin } = await adminAndUser(h);
    const response = await admin.post(`/admin/orgs/${await orgId(USER)}/approve`, {
      tier: 'team',
      seats: '10',
    });
    expect(response.status).toBe(403);
  });
});

describe('CSV export', () => {
  it('quotes per RFC 4180 and defuses cells a spreadsheet would run as formulas', async () => {
    const h = harness();
    const user = h.browser('203.0.113.7');
    await user.post(
      '/signup',
      signupForm(USER, {
        name: '=HYPERLINK("https://example.com")',
        company: '+Example, Ltd',
        role: '@SUM(A1)',
        heard_from: '-1+1',
      }),
    );
    await user.post('/auth/verify', { token: lastLinkToken(h, USER) });
    const admin = h.browser('203.0.113.8');
    await signUpAndVerify(h, admin, ADMIN);

    const response = await admin.get('/admin/export.csv');
    expect(response.status).toBe(200);
    expect(response.headers.get('content-type')).toBe('text/csv; charset=utf-8');
    expect(response.headers.get('content-disposition')).toBe(
      'attachment; filename="zentri-signups-2027-01-15.csv"',
    );
    const csv = await response.text();
    const lines = csv.split('\r\n');
    expect(lines.at(-1)).toBe('');
    expect(lines).toHaveLength(4);
    expect(lines[0]).toMatch(/^user_id,email,name,role,country,agents,heard_from,/);
    const row = lines.find((line) => line.includes(USER)) ?? '';
    expect(row).toContain(`,${USER},"'=HYPERLINK(""https://example.com"")",'@SUM(A1),GB,`);
    expect(row).toContain(",claude-code codex,'-1+1,");
    expect(row).toContain(`,"'+Example, Ltd",11-50,waitlisted,,,`);
    expect(h.logs.at(-1)).toMatchObject({ event: 'admin_export', outcome: 'ok', count: 2 });
  });
});
