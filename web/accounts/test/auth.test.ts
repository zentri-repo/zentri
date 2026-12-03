// SPDX-License-Identifier: Apache-2.0
import { env } from 'cloudflare:workers';
import { describe, expect, it } from 'vitest';
import { sha256Hex } from '../src/crypto.ts';
import {
  formBody,
  githubRoundTrip,
  harness,
  lastLinkToken,
  ORIGIN,
  pageText,
  signupForm,
  signUpAndVerify,
} from './harness.ts';

const EMAIL = 'ada@example.com';

async function count(sql: string, ...params: unknown[]): Promise<number> {
  const row = await env.DB.prepare(`SELECT COUNT(*) AS n FROM ${sql}`)
    .bind(...params)
    .first<number>('n');
  return row ?? 0;
}

describe('sign-up', () => {
  it('creates a waitlisted user and org and sends one link', async () => {
    const h = harness();
    const response = await h.browser().post('/signup', signupForm('Ada@Example.com'));

    expect(response.status).toBe(200);
    expect(await response.text()).toContain('Check your email');
    const user = await env.DB.prepare('SELECT * FROM users').first();
    expect(user).toMatchObject({
      email: EMAIL,
      name: 'Ada Example',
      country: 'GB',
      agents: '["claude-code","codex"]',
      terms_version: '2026-12-03',
      privacy_version: '2026-12-03',
      terms_accepted_at: h.clock.now,
      marketing_opt_in_at: null,
      email_verified_at: null,
    });
    const org = await env.DB.prepare('SELECT * FROM orgs').first();
    expect(org).toMatchObject({ company: 'Example Ltd', team_size: '11-50', status: 'waitlisted' });
    expect(h.emails).toHaveLength(1);
    expect(h.emails[0]?.to).toBe(EMAIL);
    expect(h.emails[0]?.text).toMatch(/^https:\/\/accounts\.example\.com\/auth\/verify\?token=/m);
    expect(h.turnstile.actions).toEqual(['signup']);
  });

  it('stores the marketing opt-in time only when the box is ticked', async () => {
    const h = harness();
    await h.browser().post('/signup', signupForm(EMAIL, { marketing: 'on' }));
    const row = await env.DB.prepare('SELECT marketing_opt_in_at FROM users').first();
    expect(row).toEqual({ marketing_opt_in_at: h.clock.now });
  });

  it('answers an existing email with the identical page', async () => {
    const h = harness();
    const fresh = await pageText(await h.browser().post('/signup', signupForm(EMAIL)));
    const unverified = await pageText(await h.browser().post('/signup', signupForm(EMAIL)));
    await h.browser().post('/auth/verify', { token: lastLinkToken(h, EMAIL) });
    const verified = await pageText(
      await h.browser().post('/signup', signupForm(EMAIL, { company: 'Other Ltd' })),
    );

    expect(unverified).toBe(fresh);
    expect(verified).toBe(fresh);
    expect(await count('users')).toBe(1);
    expect(h.emails.map((m) => m.purpose)).toEqual(['signup_link', 'signup_link', 'login_link']);
    const org = await env.DB.prepare('SELECT company FROM orgs').first();
    expect(org).toEqual({ company: 'Example Ltd' });
  });

  it('answers sign-in for known and unknown emails with the identical page', async () => {
    const h = harness();
    await signUpAndVerify(h, h.browser(), EMAIL);
    const form = { 'cf-turnstile-response': 'XXXX.DUMMY.TOKEN.XXXX' };
    const known = await pageText(await h.browser().post('/login', { ...form, email: EMAIL }));
    const unknown = await pageText(
      await h.browser().post('/login', { ...form, email: 'nobody@example.com' }),
    );

    expect(unknown).toBe(known);
    expect(h.emails.filter((m) => m.to === 'nobody@example.com')).toHaveLength(0);
    expect(h.emails.filter((m) => m.purpose === 'login_link')).toHaveLength(1);
  });

  it('marks the fields that fail and creates nothing', async () => {
    const h = harness();
    const response = await h
      .browser()
      .post('/signup', signupForm(EMAIL, { country: 'XX', team_size: '3', terms: [] }));

    expect(response.status).toBe(400);
    expect(await response.text()).toContain('Check these fields: country, team_size, terms.');
    expect(await count('users')).toBe(0);
    expect(h.emails).toHaveLength(0);
  });

  it('rejects a failed Turnstile check and creates nothing', async () => {
    const h = harness();
    h.turnstile.pass = false;
    const response = await h.browser().post('/signup', signupForm(EMAIL));

    expect(response.status).toBe(400);
    expect(await count('users')).toBe(0);
    expect(h.emails).toHaveLength(0);
  });

  it('answers 503 when no email sender is configured', async () => {
    const h = harness({ email: false });
    const response = await h.browser().post('/signup', signupForm(EMAIL));
    expect(response.status).toBe(503);
    expect(await count('users')).toBe(0);
  });
});

describe('magic links', () => {
  it('shows a button on GET and signs in once on POST', async () => {
    const h = harness();
    const browser = h.browser();
    await browser.post('/signup', signupForm(EMAIL));
    const token = lastLinkToken(h, EMAIL);

    const page = await browser.get(`/auth/verify?token=${token}`);
    expect(page.status).toBe(200);
    expect(await page.text()).toContain(`name="token" value="${token}"`);
    expect(await browser.get(`/auth/verify?token=${token}`)).toHaveProperty('status', 200);

    const first = await browser.post('/auth/verify', { token });
    expect(first.status).toBe(303);
    expect(first.headers.get('location')).toBe('/dashboard');
    const user = await env.DB.prepare('SELECT email_verified_at FROM users').first();
    expect(user).toEqual({ email_verified_at: h.clock.now });

    const second = await h.browser().post('/auth/verify', { token });
    expect(second.status).toBe(400);
    expect(second.headers.getSetCookie()).toEqual([]);
    expect((await h.browser().get(`/auth/verify?token=${token}`)).status).toBe(400);
  });

  it('refuses a link after 15 minutes', async () => {
    const h = harness();
    await h.browser().post('/signup', signupForm(EMAIL));
    const token = lastLinkToken(h, EMAIL);
    h.clock.now += 15 * 60;

    const response = await h.browser().post('/auth/verify', { token });
    expect(response.status).toBe(400);
    expect(await count('sessions')).toBe(0);
  });

  it('refuses a made-up token', async () => {
    const h = harness();
    const response = await h.browser().post('/auth/verify', { token: 'A'.repeat(43) });
    expect(response.status).toBe(400);
  });

  it('stores only the SHA-256 of the link token', async () => {
    const h = harness();
    await h.browser().post('/signup', signupForm(EMAIL));
    const token = lastLinkToken(h, EMAIL);
    const row = await env.DB.prepare('SELECT token_hash FROM magic_links').first();
    expect(row).toEqual({ token_hash: await sha256Hex(token) });
  });
});

describe('sessions', () => {
  it('sets a __Host- cookie that is Secure, HttpOnly, SameSite=Lax, and lasts 7 days', async () => {
    const h = harness();
    const browser = h.browser();
    await browser.post('/signup', signupForm(EMAIL));
    const response = await browser.post('/auth/verify', { token: lastLinkToken(h, EMAIL) });

    const [cookie] = response.headers.getSetCookie();
    expect(cookie).toMatch(/^__Host-zentri_session=[A-Za-z0-9_-]{43}; /);
    const attributes = (cookie ?? '').split('; ').slice(1).sort();
    expect(attributes).toEqual(['HttpOnly', 'Max-Age=604800', 'Path=/', 'SameSite=Lax', 'Secure']);

    const token = browser.cookies.get('__Host-zentri_session') ?? '';
    const row = await env.DB.prepare('SELECT id_hash, expires_at FROM sessions').first();
    expect(row).toEqual({ id_hash: await sha256Hex(token), expires_at: h.clock.now + 604800 });
  });

  it('issues a fresh session ID at sign-in and drops the old one', async () => {
    const h = harness();
    const browser = h.browser();
    await signUpAndVerify(h, browser, EMAIL);
    const first = browser.cookies.get('__Host-zentri_session');
    await browser.post('/login', { email: EMAIL, 'cf-turnstile-response': 'x' });
    await browser.post('/auth/verify', { token: lastLinkToken(h, EMAIL) });

    expect(browser.cookies.get('__Host-zentri_session')).not.toBe(first);
    expect(await count('sessions')).toBe(1);
  });

  it('signs out, deleting the session and clearing the cookie', async () => {
    const h = harness();
    const browser = h.browser();
    await signUpAndVerify(h, browser, EMAIL);
    const response = await browser.post('/logout', { _csrf: await browser.csrf() });

    expect(response.status).toBe(303);
    expect(response.headers.getSetCookie()[0]).toMatch(/^__Host-zentri_session=; Max-Age=0/);
    expect(await count('sessions')).toBe(0);
    expect((await browser.get('/dashboard')).headers.get('location')).toBe('/login');
  });

  it('ends a session after 7 days', async () => {
    const h = harness();
    const browser = h.browser();
    await signUpAndVerify(h, browser, EMAIL);
    h.clock.now += 7 * 24 * 60 * 60;
    const response = await browser.get('/dashboard');
    expect(response.status).toBe(303);
  });
});

describe('cross-site requests', () => {
  it('rejects a POST from another origin or with no origin', async () => {
    const h = harness();
    const browser = h.browser();
    const evil = await browser.post('/signup', signupForm(EMAIL), {
      origin: 'https://evil.example.net',
    });
    const none = await h.request(
      new Request(`${ORIGIN}/signup`, {
        method: 'POST',
        body: formBody(signupForm(EMAIL)),
      }),
    );

    expect(evil.status).toBe(403);
    expect(none.status).toBe(403);
    expect(await count('users')).toBe(0);
  });

  it('accepts Origin null only when the browser says the request is same-origin', async () => {
    const h = harness();
    const crossSite = await h.browser().post('/signup', signupForm(EMAIL), {
      origin: 'null',
      'sec-fetch-site': 'cross-site',
    });
    const sameSite = await h.browser().post('/signup', signupForm(EMAIL), {
      origin: 'null',
      'sec-fetch-site': 'same-origin',
    });
    expect(crossSite.status).toBe(403);
    expect(sameSite.status).toBe(200);
  });

  it('rejects a signed-in POST without the session CSRF token', async () => {
    const h = harness();
    const browser = h.browser();
    await signUpAndVerify(h, browser, EMAIL);
    const missing = await browser.post('/logout', {});
    const wrong = await browser.post('/logout', { _csrf: 'B'.repeat(43) });

    expect(missing.status).toBe(403);
    expect(wrong.status).toBe(403);
    expect(await count('sessions')).toBe(1);
  });
});

describe('security headers', () => {
  it('sends a CSP that allows only this site and Turnstile, and the other headers', async () => {
    const h = harness();
    const response = await h.browser().get('/signup');
    const csp = response.headers.get('content-security-policy') ?? '';

    expect(csp).toContain("default-src 'none'");
    expect(csp).toMatch(/script-src 'nonce-[^']+' https:\/\/challenges\.cloudflare\.com/);
    expect(csp).toContain('frame-src https://challenges.cloudflare.com');
    expect(csp).toContain("frame-ancestors 'none'");
    expect(response.headers.get('strict-transport-security')).toMatch(/^max-age=\d+/);
    expect(response.headers.get('x-content-type-options')).toBe('nosniff');
    expect(response.headers.get('referrer-policy')).toBe('no-referrer');
  });
});

describe('rate limits', () => {
  it('answers 429 after 10 sign-up or sign-in posts from one IP in 10 minutes', async () => {
    const h = harness();
    const browser = h.browser('198.51.100.1');
    for (let i = 0; i < 10; i++) {
      const r = await browser.post('/signup', signupForm(`user${String(i)}@example.com`));
      expect(r.status).toBe(200);
    }
    const limited = await browser.post('/login', { email: EMAIL, 'cf-turnstile-response': 'x' });
    expect(limited.status).toBe(429);
    expect(await limited.text()).toContain('Too many requests');

    expect((await h.browser('198.51.100.2').post('/signup', signupForm(EMAIL))).status).toBe(200);
    h.clock.now += 10 * 60;
    expect((await browser.post('/signup', signupForm('late@example.com'))).status).toBe(200);
  });

  it('answers 429 after 3 links to one email in an hour', async () => {
    const h = harness();
    for (let i = 0; i < 3; i++) {
      const r = await h.browser(`198.51.100.${String(i)}`).post('/signup', signupForm(EMAIL));
      expect(r.status).toBe(200);
    }
    const limited = await h.browser('198.51.100.9').post('/signup', signupForm(EMAIL));
    expect(limited.status).toBe(429);
    expect(h.emails).toHaveLength(3);
  });

  it('stores an HMAC, not the IP or the email', async () => {
    const h = harness();
    await h.browser('198.51.100.1').post('/signup', signupForm(EMAIL));
    const { results } = await env.DB.prepare('SELECT key FROM rate_limits').all<{ key: string }>();
    expect(results).toHaveLength(2);
    for (const { key } of results) expect(key).toMatch(/^[0-9a-f]{64}$/);
  });
});

describe('GitHub sign-in', () => {
  const identity = { id: 4242, name: 'Grace GitHub', email: 'grace@example.com' };

  it('refuses a callback whose state does not match the cookie', async () => {
    const h = harness();
    h.github.identity = identity;
    const response = await githubRoundTrip(h.browser(), () => 'C'.repeat(43));
    expect(response.status).toBe(400);
    expect(await count('oauth_pending')).toBe(0);
  });

  it('refuses a callback with no state cookie', async () => {
    const h = harness();
    h.github.identity = identity;
    const response = await h.browser().get(`/auth/github/callback?code=x&state=${'C'.repeat(43)}`);
    expect(response.status).toBe(400);
  });

  it('has a new user finish the form, then creates a verified account', async () => {
    const h = harness();
    h.github.identity = identity;
    const browser = h.browser();
    const callback = await githubRoundTrip(browser);
    expect(callback.headers.get('location')).toBe('/signup/complete');
    expect(await count('users')).toBe(0);

    const page = await browser.get('/signup/complete');
    const html = await page.text();
    expect(html).toContain('grace@example.com');
    expect(html).not.toContain('name="email"');

    const form = Object.fromEntries(
      Object.entries(signupForm('')).filter(
        ([k]) => k !== 'email' && k !== 'cf-turnstile-response',
      ),
    );
    const done = await browser.post('/signup/complete', form);
    expect(done.status).toBe(303);
    expect(done.headers.get('location')).toBe('/dashboard');
    const user = await env.DB.prepare(
      'SELECT email, github_id, email_verified_at FROM users',
    ).first();
    expect(user).toEqual({
      email: 'grace@example.com',
      github_id: 4242,
      email_verified_at: h.clock.now,
    });
    expect(await count('orgs WHERE status = ?', 'waitlisted')).toBe(1);
    expect(await count('oauth_pending')).toBe(0);
    expect((await browser.get('/dashboard')).status).toBe(200);
  });

  it('signs in an existing user by verified email and links the GitHub ID', async () => {
    const h = harness();
    await signUpAndVerify(h, h.browser(), 'grace@example.com');
    h.github.identity = identity;
    const browser = h.browser();
    const response = await githubRoundTrip(browser);

    expect(response.headers.get('location')).toBe('/dashboard');
    expect(browser.cookies.has('__Host-zentri_session')).toBe(true);
    const user = await env.DB.prepare('SELECT github_id FROM users').first();
    expect(user).toEqual({ github_id: 4242 });
    expect(await count('users')).toBe(1);
  });

  it('hides the GitHub button and route when no client is configured', async () => {
    const h = harness({ github: false });
    expect(await (await h.browser().get('/signup')).text()).not.toContain('/auth/github');
    expect((await h.browser().get('/auth/github')).status).toBe(404);
  });

  it('never stores the GitHub access token', async () => {
    const h = harness();
    h.github.identity = identity;
    await githubRoundTrip(h.browser());
    const row = await env.DB.prepare('SELECT * FROM oauth_pending').first();
    expect(Object.keys(row ?? {}).sort()).toEqual([
      'email',
      'expires_at',
      'github_id',
      'id_hash',
      'name',
    ]);
  });
});
