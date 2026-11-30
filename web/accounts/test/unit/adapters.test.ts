// SPDX-License-Identifier: Apache-2.0
// The Turnstile, Resend, and GitHub adapters, each over a fake fetch.
import { describe, expect, it } from 'vitest';
import { consoleSender, resendSender, type EmailMessage } from '../../src/email/sender.ts';
import { githubClient } from '../../src/github.ts';
import { turnstileVerifier } from '../../src/turnstile.ts';
import { fakeFetch, json, sentForm, sentJson } from './fake-fetch.ts';

const SITEVERIFY = 'https://challenges.cloudflare.com/turnstile/v0/siteverify';
const REAL_SECRET = '0x4AAAAAAA-not-a-test-secret';
const PASSING_TEST_SECRET = '1x0000000000000000000000000000000AA';

function turnstile(
  secret: string,
  answer: () => Response,
  environment: 'development' | 'production' = 'production',
) {
  const fake = fakeFetch({ [SITEVERIFY]: answer });
  const verifier = turnstileVerifier({
    secret,
    environment,
    hostname: 'accounts.example.com',
    fetch: fake.fetch,
    idempotencyKey: () => 'idem-1',
  });
  return { verifier, calls: fake.calls };
}

describe('Turnstile', () => {
  it('sends the secret, token, IP, and an idempotency key to siteverify', async () => {
    const { verifier, calls } = turnstile(
      REAL_SECRET,
      json({ success: true, action: 'signup', hostname: 'accounts.example.com' }),
    );

    expect(await verifier.verify({ token: 'tok', ip: '203.0.113.7', action: 'signup' })).toBe(true);
    expect(calls.map((c) => [c.method, c.url])).toEqual([['POST', SITEVERIFY]]);
    expect(sentForm(calls[0])).toEqual({
      secret: REAL_SECRET,
      response: 'tok',
      remoteip: '203.0.113.7',
      idempotency_key: 'idem-1',
    });
  });

  it('holds a real secret to the action and hostname it was given', async () => {
    const wrongAction = turnstile(
      REAL_SECRET,
      json({ success: true, action: 'login', hostname: 'accounts.example.com' }),
    );
    const wrongHost = turnstile(
      REAL_SECRET,
      json({ success: true, action: 'signup', hostname: 'evil.example.com' }),
    );

    for (const { verifier } of [wrongAction, wrongHost]) {
      expect(await verifier.verify({ token: 'tok', ip: null, action: 'signup' })).toBe(false);
    }
  });

  it('fails on a failed check, a server error, or a body it cannot read', async () => {
    for (const answer of [
      json({ success: false }),
      json({ success: true }, 500),
      () => new Response('<html>'),
    ]) {
      const { verifier } = turnstile(REAL_SECRET, answer);
      expect(await verifier.verify({ token: 'tok', ip: null, action: 'login' })).toBe(false);
    }
  });

  it('refuses an empty or oversized token without calling out', async () => {
    const { verifier, calls } = turnstile(REAL_SECRET, json({ success: true }));

    expect(await verifier.verify({ token: '', ip: null, action: 'login' })).toBe(false);
    expect(await verifier.verify({ token: 'x'.repeat(2049), ip: null, action: 'login' })).toBe(
      false,
    );
    expect(calls).toEqual([]);
  });

  it('passes a test secret in development and refuses it in production', async () => {
    const dev = turnstile(
      PASSING_TEST_SECRET,
      json({ success: true, hostname: 'example.com' }),
      'development',
    );
    const prod = turnstile(PASSING_TEST_SECRET, json({ success: true }), 'production');

    expect(await dev.verifier.verify({ token: 'tok', ip: null, action: 'signup' })).toBe(true);
    expect(await prod.verifier.verify({ token: 'tok', ip: null, action: 'signup' })).toBe(false);
    expect(prod.calls).toEqual([]);
  });
});

const MESSAGE: EmailMessage = {
  to: 'ada@example.com',
  subject: 'Your Zentri sign-in link',
  text: 'https://accounts.example.com/auth/verify?token=abc',
  purpose: 'login_link',
  recordId: 'hash123',
};

describe('Resend', () => {
  it('posts the message with the API key and an idempotency key per purpose and record', async () => {
    const fake = fakeFetch({ 'https://api.resend.com/emails': json({ id: 'em_1' }) });
    const sender = resendSender({
      apiKey: 're_test_key',
      from: 'Zentri <accounts@example.com>',
      fetch: fake.fetch,
    });

    await sender.send(MESSAGE);

    expect(fake.calls).toHaveLength(1);
    const [call] = fake.calls;
    expect(call?.method).toBe('POST');
    expect(call?.headers.get('authorization')).toBe('Bearer re_test_key');
    expect(call?.headers.get('idempotency-key')).toBe('login_link/hash123');
    expect(sentJson(call)).toEqual({
      from: 'Zentri <accounts@example.com>',
      to: ['ada@example.com'],
      subject: MESSAGE.subject,
      text: MESSAGE.text,
    });
  });

  it('throws when Resend refuses, so the caller can tell', async () => {
    const fake = fakeFetch({ 'https://api.resend.com/emails': json({ message: 'no' }, 422) });
    const sender = resendSender({ apiKey: 'k', from: 'a@example.com', fetch: fake.fetch });

    await expect(sender.send(MESSAGE)).rejects.toThrow('Resend answered 422');
  });

  it('prints mail only in development', () => {
    const lines: string[] = [];
    expect(() => consoleSender('production', (t) => lines.push(t))).toThrow(/development/);
    void consoleSender('development', (t) => lines.push(t)).send(MESSAGE);
    expect(lines.join('\n')).toContain(MESSAGE.text);
  });
});

const TOKEN_URL = 'https://github.com/login/oauth/access_token';
const USER_URL = 'https://api.github.com/user';
const EMAILS_URL = 'https://api.github.com/user/emails';

function github(routes: Record<string, () => Response>) {
  const fake = fakeFetch(routes);
  const client = githubClient({
    clientId: 'Iv1.test',
    clientSecret: 'client-secret',
    fetch: fake.fetch,
  });
  return { client, calls: fake.calls };
}

const IDENTIFY = {
  code: 'code-1',
  verifier: 'verifier-1',
  redirectUri: 'https://accounts.example.com/auth/github/callback',
};

describe('GitHub', () => {
  it('builds an authorize URL with PKCE, the state, and the two read scopes', () => {
    const { client } = github({});
    const url = new URL(
      client.authorizeUrl({ state: 's1', challenge: 'c1', redirectUri: IDENTIFY.redirectUri }),
    );

    expect(url.origin + url.pathname).toBe('https://github.com/login/oauth/authorize');
    expect(Object.fromEntries(url.searchParams)).toEqual({
      client_id: 'Iv1.test',
      redirect_uri: IDENTIFY.redirectUri,
      scope: 'read:user user:email',
      state: 's1',
      code_challenge: 'c1',
      code_challenge_method: 'S256',
    });
  });

  it('trades the code and verifier for a token, then reads the primary verified email', async () => {
    const { client, calls } = github({
      [TOKEN_URL]: json({ access_token: 'gho_fake' }),
      [USER_URL]: json({ id: 42, login: 'ada', name: '  ' }),
      [EMAILS_URL]: json([
        { email: 'other@example.com', primary: false, verified: true },
        { email: 'Ada@Example.COM', primary: true, verified: true },
      ]),
    });

    expect(await client.identify(IDENTIFY)).toEqual({
      id: 42,
      name: 'ada',
      email: 'ada@example.com',
    });
    expect(sentJson(calls[0])).toEqual({
      client_id: 'Iv1.test',
      client_secret: 'client-secret',
      code: 'code-1',
      redirect_uri: IDENTIFY.redirectUri,
      code_verifier: 'verifier-1',
    });
    expect(calls.slice(1).map((c) => c.headers.get('authorization'))).toEqual([
      'Bearer gho_fake',
      'Bearer gho_fake',
    ]);
  });

  it('gives no identity without a verified primary email, a token, or a readable answer', async () => {
    const unverified = github({
      [TOKEN_URL]: json({ access_token: 'gho_fake' }),
      [USER_URL]: json({ id: 42, login: 'ada', name: 'Ada' }),
      [EMAILS_URL]: json([{ email: 'ada@example.com', primary: true, verified: false }]),
    });
    const refused = github({ [TOKEN_URL]: json({ error: 'bad_verification_code' }) });
    const garbled = github({ [TOKEN_URL]: () => new Response('<html>') });
    const userDown = github({
      [TOKEN_URL]: json({ access_token: 'gho_fake' }),
      [USER_URL]: () => new Response('<html>'),
      [EMAILS_URL]: json([{ email: 'ada@example.com', primary: true, verified: true }]),
    });

    expect(await unverified.client.identify(IDENTIFY)).toBeNull();
    expect(await refused.client.identify(IDENTIFY)).toBeNull();
    expect(await garbled.client.identify(IDENTIFY)).toBeNull();
    expect(await userDown.client.identify(IDENTIFY)).toBeNull();
    expect(refused.calls).toHaveLength(1);
  });
});
