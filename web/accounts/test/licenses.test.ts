// SPDX-License-Identifier: Apache-2.0
import { env } from 'cloudflare:workers';
import { describe, expect, it } from 'vitest';
import { FEATURES } from '../src/license/sign.ts';
import {
  approveInDb,
  harness,
  signInByLink,
  signUpAndVerify,
  verifyLicense,
  type Browser,
  type Harness,
} from './harness.ts';

const EMAIL = 'ada@example.com';
const DAY = 24 * 60 * 60;

async function signedIn(h: Harness, email = EMAIL): Promise<Browser> {
  const browser = h.browser();
  await signUpAndVerify(h, browser, email);
  return browser;
}

async function generate(browser: Browser): Promise<Response> {
  return browser.post('/licenses', { _csrf: await browser.csrf() });
}

async function licenseIds(): Promise<string[]> {
  const { results } = await env.DB.prepare(
    'SELECT id FROM licenses ORDER BY issued_at, rowid',
  ).all<{ id: string }>();
  return results.map((r) => r.id);
}

async function revoke(browser: Browser, id: string): Promise<Response> {
  return browser.post(`/licenses/${id}/revoke`, { _csrf: await browser.csrf() });
}

/** One section of a page, with runs of whitespace collapsed so wrapped text matches. */
function section(page: string, id: string): string {
  const start = page.indexOf(`<section id="${id}">`);
  return page.slice(start, page.indexOf('</section>', start)).replaceAll(/\s+/g, ' ');
}

describe('dashboard', () => {
  it('sends a signed-out visitor to sign in', async () => {
    const h = harness();
    const response = await h.browser().get('/dashboard');
    expect(response.status).toBe(303);
    expect(response.headers.get('location')).toBe('/login');
  });

  it('shows a waitlisted org its place on the waitlist and no generate button', async () => {
    const h = harness();
    const page = await (await (await signedIn(h)).get('/dashboard')).text();

    expect(section(page, 'access')).toContain('<strong>Example Ltd</strong> is on the waitlist');
    expect(section(page, 'licenses')).toContain('once your organization has early access');
    expect(page).not.toContain('action="/licenses"');
  });

  it('shows an approved org its tier, seats, and the generate button', async () => {
    const h = harness();
    const browser = await signedIn(h);
    await approveInDb(EMAIL, 'team', 25);
    const page = await (await browser.get('/dashboard')).text();

    expect(section(page, 'access')).toMatch(/on the team tier with 25 seats/);
    expect(section(page, 'licenses')).toMatch(/0 of 5 active licenses/);
    expect(section(page, 'licenses')).toContain('action="/licenses"');
  });

  it('shows the install commands and links to the docs and releases', async () => {
    const h = harness();
    const downloads = section(
      await (await (await signedIn(h)).get('/dashboard')).text(),
      'downloads',
    );

    expect(downloads).toContain('curl -fsSL https://get.zentri.dev | sh');
    expect(downloads).toContain('irm https://get.zentri.dev/install.ps1 | iex');
    expect(downloads).toContain('href="https://docs.zentri.dev/"');
    expect(downloads).toContain('href="https://github.com/zentri-repo/zentri/releases"');
  });

  it('shows the profile with the email read-only', async () => {
    const h = harness();
    const profile = section(await (await (await signedIn(h)).get('/dashboard')).text(), 'profile');

    expect(profile).toContain('<strong>ada@example.com</strong>');
    expect(profile).not.toContain('name="email"');
    expect(profile).toContain('value="Ada Example"');
    expect(profile).toMatch(/value="GB" selected/);
    expect(profile).toMatch(/value="claude-code" checked/);
  });
});

describe('profile', () => {
  it('saves an edit and records the marketing opt-in time', async () => {
    const h = harness();
    const browser = await signedIn(h);
    h.clock.now += 60;
    const response = await browser.post('/account/profile', {
      _csrf: await browser.csrf(),
      name: 'Ada Lovelace',
      role: 'CTO',
      country: 'FR',
      agents: ['opencode'],
      marketing: 'on',
    });

    expect(response.status).toBe(303);
    const user = await env.DB.prepare(
      'SELECT name, role, country, agents, marketing_opt_in_at, email FROM users',
    ).first();
    expect(user).toEqual({
      name: 'Ada Lovelace',
      role: 'CTO',
      country: 'FR',
      agents: '["opencode"]',
      marketing_opt_in_at: h.clock.now,
      email: EMAIL,
    });
  });

  it('marks the fields that fail, keeps what was typed, and saves nothing', async () => {
    const h = harness();
    const browser = await signedIn(h);
    const response = await browser.post('/account/profile', {
      _csrf: await browser.csrf(),
      name: 'Ada Lovelace',
      role: '',
      country: 'GB',
      agents: ['nope'],
    });

    expect(response.status).toBe(400);
    const page = await response.text();
    expect(page).toContain('Check these fields: role, agents.');
    expect(page).toContain('value="Ada Lovelace"');
    const user = await env.DB.prepare('SELECT name FROM users').first();
    expect(user).toEqual({ name: 'Ada Example' });
  });
});

describe('licenses', () => {
  it('refuses to generate for a waitlisted org', async () => {
    const h = harness();
    const response = await generate(await signedIn(h));
    expect(response.status).toBe(403);
    expect(await licenseIds()).toEqual([]);
  });

  it('generates a team license whose download is the stored file and verifies', async () => {
    const h = harness();
    const browser = await signedIn(h);
    await approveInDb(EMAIL, 'team', 25);
    const response = await generate(browser);
    expect(response.status).toBe(303);
    expect(response.headers.get('location')).toBe('/dashboard');

    const row = await env.DB.prepare('SELECT * FROM licenses').first();
    const org = await env.DB.prepare('SELECT id FROM orgs').first<string>('id');
    const id = String(row?.['id']);
    const download = await browser.get(`/licenses/${id}/download`);
    expect(download.status).toBe(200);
    expect(download.headers.get('content-disposition')).toBe(
      `attachment; filename="zentri-license-${id}.json"`,
    );
    const file = await download.text();
    expect(file).toBe(row?.['file']);

    const license = await verifyLicense(file);
    expect(license.kid).toBe(license.expectedKid);
    expect(row?.['kid']).toBe(license.expectedKid);
    expect(license.claims).toEqual({
      lid: id,
      org,
      org_name: 'Example Ltd',
      tier: 'team',
      seats: 25,
      iat: h.clock.now,
      exp: h.clock.now + 365 * DAY,
      features: ['approval_policies', 'slack_advanced', 'analytics'],
    });
    const page = await (await browser.get('/dashboard')).text();
    expect(section(page, 'licenses')).toContain(id);
    expect(section(page, 'licenses')).toMatch(/1 of 5 active licenses/);
  });

  it('gives a business license all seven features', async () => {
    const h = harness();
    const browser = await signedIn(h);
    await approveInDb(EMAIL, 'business', 500);
    await generate(browser);
    const [id] = await licenseIds();
    const { claims } = await verifyLicense(
      await (await browser.get(`/licenses/${String(id)}/download`)).text(),
    );
    expect(claims).toMatchObject({ tier: 'business', seats: 500, features: [...FEATURES] });
  });

  it('holds at most 5 active licenses, and revoked or expired ones do not count', async () => {
    const h = harness();
    const browser = await signedIn(h);
    await approveInDb(EMAIL, 'team', 10);
    for (let i = 0; i < 5; i++) expect((await generate(browser)).status).toBe(303);

    expect((await generate(browser)).status).toBe(429);
    expect(await licenseIds()).toHaveLength(5);
    const full = section(await (await browser.get('/dashboard')).text(), 'licenses');
    expect(full).toContain('Revoke a license to generate another.');
    expect(full).not.toContain('action="/licenses"');

    const [first] = await licenseIds();
    expect((await revoke(browser, String(first))).status).toBe(303);
    expect((await generate(browser)).status).toBe(303);
    expect((await generate(browser)).status).toBe(429);

    h.clock.now += 366 * DAY;
    await signInByLink(h, browser, EMAIL);
    expect((await generate(browser)).status).toBe(303);
  });

  it('allows 10 generations a day per org', async () => {
    const h = harness();
    const browser = await signedIn(h);
    await approveInDb(EMAIL, 'team', 10);
    for (let i = 0; i < 10; i++) {
      expect((await generate(browser)).status).toBe(303);
      const ids = await licenseIds();
      await revoke(browser, String(ids.at(-1)));
    }
    const limited = await generate(browser);
    expect(limited.status).toBe(429);
    expect(h.logs.at(-1)).toMatchObject({ event: 'license_generate', code: 'rate_limited' });

    h.clock.now += DAY;
    expect((await generate(browser)).status).toBe(303);
  });

  it('revokes a license, which stops its download', async () => {
    const h = harness();
    const browser = await signedIn(h);
    await approveInDb(EMAIL, 'team', 10);
    await generate(browser);
    const [id] = await licenseIds();
    h.clock.now += 60;

    expect((await revoke(browser, String(id))).status).toBe(303);
    const row = await env.DB.prepare('SELECT revoked_at FROM licenses').first();
    expect(row).toEqual({ revoked_at: h.clock.now });
    expect((await browser.get(`/licenses/${String(id)}/download`)).status).toBe(404);
    expect((await revoke(browser, String(id))).status).toBe(404);
    const page = section(await (await browser.get('/dashboard')).text(), 'licenses');
    expect(page).toMatch(/<td>revoked<\/td>/);
    expect(page).not.toContain(`/licenses/${String(id)}/download`);
  });

  it('keeps one org away from another org’s licenses', async () => {
    const h = harness();
    const owner = await signedIn(h);
    await approveInDb(EMAIL, 'team', 10);
    await generate(owner);
    const [id] = await licenseIds();
    const other = await signedIn(h, 'grace@example.com');

    expect((await other.get(`/licenses/${String(id)}/download`)).status).toBe(404);
    expect((await revoke(other, String(id))).status).toBe(404);
    const row = await env.DB.prepare('SELECT revoked_at FROM licenses').first();
    expect(row).toEqual({ revoked_at: null });
  });

  it('answers 404 for a malformed license ID', async () => {
    const h = harness();
    const browser = await signedIn(h);
    expect((await browser.get('/licenses/nope/download')).status).toBe(404);
  });
});
