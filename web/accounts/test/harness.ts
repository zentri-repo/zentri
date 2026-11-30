// SPDX-License-Identifier: Apache-2.0
// Fakes for everything outside the Worker, and a browser with a cookie jar to drive it.
import { createExecutionContext, waitOnExecutionContext } from 'cloudflare:test';
import { env } from 'cloudflare:workers';
import { createApp, type Deps } from '../src/app.ts';
import { hmacHex, sha256Base64url, toHex } from '../src/crypto.ts';
import type { EmailMessage } from '../src/email/sender.ts';
import type { GitHubClient, GitHubIdentity } from '../src/github.ts';
import { base64urlDecode, keyId, type Tier } from '../src/license/sign.ts';
import type { LogEntry } from '../src/log.ts';
import { paddleMerchant } from '../src/merchant.ts';
import { z } from 'zod';

export const ORIGIN = 'https://accounts.example.com';
export const START = 1_800_000_000;

export interface FakeGitHub extends GitHubClient {
  identity: GitHubIdentity | null;
}

/**
 * Checks PKCE the way GitHub does: the verifier must hash to the challenge it was given.
 * It hands out the state itself as the authorization code.
 */
function fakeGitHub(): FakeGitHub {
  const challenges = new Map<string, string>();
  return {
    identity: null,
    authorizeUrl({ state, challenge }) {
      challenges.set(state, challenge);
      return `https://github.example.com/login/oauth/authorize?state=${state}`;
    },
    async identify({ code, verifier }) {
      const challenge = challenges.get(code);
      if (challenge === undefined || challenge !== (await sha256Base64url(verifier))) return null;
      return this.identity;
    },
  };
}

export interface Harness {
  readonly deps: Deps;
  readonly emails: EmailMessage[];
  readonly logs: LogEntry[];
  readonly clock: { now: number };
  readonly turnstile: { pass: boolean; actions: string[] };
  readonly github: FakeGitHub;
  /** The Paddle webhook secret, made fresh for each harness. */
  readonly paddleSecret: string;
  request(request: Request): Promise<Response>;
  browser(ip?: string): Browser;
}

export function harness(
  options: {
    email?: boolean;
    github?: boolean;
    merchant?: boolean;
    overrides?: Partial<Deps>;
  } = {},
): Harness {
  const paddleSecret = `pdl_ntfset_${toHex(crypto.getRandomValues(new Uint8Array(24)))}`;
  const emails: EmailMessage[] = [];
  const logs: LogEntry[] = [];
  const clock = { now: START };
  const turnstile: { pass: boolean; actions: string[] } = { pass: true, actions: [] };
  const github = fakeGitHub();
  const deps: Deps = {
    now: () => clock.now,
    random: (size) => crypto.getRandomValues(new Uint8Array(size)),
    email:
      options.email === false
        ? null
        : {
            send(message) {
              emails.push(message);
              return Promise.resolve();
            },
          },
    turnstile: {
      verify({ action }) {
        turnstile.actions.push(action);
        return Promise.resolve(turnstile.pass);
      },
    },
    github: options.github === false ? null : github,
    merchant: options.merchant === false ? null : paddleMerchant(paddleSecret),
    logger: {
      log(entry) {
        logs.push(entry);
      },
    },
    ...options.overrides,
  };
  const app = createApp(deps);
  const h: Harness = {
    deps,
    emails,
    logs,
    clock,
    turnstile,
    github,
    paddleSecret,
    async request(request) {
      const ctx = createExecutionContext();
      const response = await app.fetch(request, env, ctx);
      await waitOnExecutionContext(ctx);
      return response;
    },
    browser(ip = '203.0.113.7') {
      return new Browser(h, ip);
    },
  };
  return h;
}

export type Form = Record<string, string | readonly string[]>;

export function formBody(form: Form): URLSearchParams {
  const body = new URLSearchParams();
  for (const [name, value] of Object.entries(form)) {
    for (const v of typeof value === 'string' ? [value] : value) body.append(name, v);
  }
  return body;
}

/** Sends what a browser sends: the cookies it holds, its IP, and this site as the Origin. */
export class Browser {
  readonly cookies = new Map<string, string>();
  private readonly h: Harness;
  private readonly ip: string;

  constructor(h: Harness, ip: string) {
    this.h = h;
    this.ip = ip;
  }

  async get(path: string, headers: Record<string, string> = {}): Promise<Response> {
    return this.send(new Request(ORIGIN + path, { headers: this.headers(headers) }));
  }

  async post(path: string, form: Form, headers: Record<string, string> = {}): Promise<Response> {
    return this.send(
      new Request(ORIGIN + path, {
        method: 'POST',
        headers: this.headers({ origin: ORIGIN, ...headers }),
        body: formBody(form),
      }),
    );
  }

  /** The CSRF token the signed-in pages carry. */
  async csrf(): Promise<string> {
    const page = await (await this.get('/dashboard')).text();
    const match = /name="_csrf" value="([^"]+)"/.exec(page);
    if (match?.[1] === undefined) throw new Error('no CSRF token on the dashboard');
    return match[1];
  }

  private headers(extra: Record<string, string>): Headers {
    const headers = new Headers({ 'cf-connecting-ip': this.ip, ...extra });
    if (this.cookies.size > 0) {
      headers.set(
        'cookie',
        [...this.cookies].map(([name, value]) => `${name}=${value}`).join('; '),
      );
    }
    return headers;
  }

  private async send(request: Request): Promise<Response> {
    const response = await this.h.request(request);
    for (const header of response.headers.getSetCookie()) {
      const [pair = ''] = header.split(';');
      const eq = pair.indexOf('=');
      const name = pair.slice(0, eq);
      const value = pair.slice(eq + 1);
      if (/max-age=0/i.test(header) || value === '') this.cookies.delete(name);
      else this.cookies.set(name, value);
    }
    return response;
  }
}

export function signupForm(email: string, overrides: Form = {}): Form {
  return {
    name: 'Ada Example',
    email,
    company: 'Example Ltd',
    team_size: '11-50',
    agents: ['claude-code', 'codex'],
    role: 'Platform lead',
    country: 'GB',
    heard_from: 'A colleague',
    terms: 'on',
    privacy: 'on',
    'cf-turnstile-response': 'XXXX.DUMMY.TOKEN.XXXX',
    ...overrides,
  };
}

const LINK = /https:\/\/accounts\.example\.com\/auth\/verify\?token=([A-Za-z0-9_-]{43})/;

/** The token in the last email sent to `to`. */
export function lastLinkToken(h: Harness, to: string): string {
  const message = h.emails.findLast((m) => m.to === to);
  const token = message === undefined ? undefined : LINK.exec(message.text)?.[1];
  if (token === undefined) throw new Error(`no link was sent to ${to}`);
  return token;
}

/** Signs up, follows the emailed link, and leaves `browser` signed in. */
export async function signUpAndVerify(h: Harness, browser: Browser, email: string): Promise<void> {
  const signup = await browser.post('/signup', signupForm(email));
  if (signup.status !== 200) throw new Error(`sign-up answered ${String(signup.status)}`);
  const verify = await browser.post('/auth/verify', { token: lastLinkToken(h, email) });
  if (verify.status !== 303) throw new Error(`verify answered ${String(verify.status)}`);
}

/** Asks for a sign-in link, follows it, and leaves `browser` signed in. */
export async function signInByLink(h: Harness, browser: Browser, email: string): Promise<void> {
  const login = await browser.post('/login', {
    email,
    'cf-turnstile-response': 'XXXX.DUMMY.TOKEN.XXXX',
  });
  if (login.status !== 200) throw new Error(`login answered ${String(login.status)}`);
  const verify = await browser.post('/auth/verify', { token: lastLinkToken(h, email) });
  if (verify.status !== 303) throw new Error(`verify answered ${String(verify.status)}`);
}

/** Starts GitHub sign-in and comes back from GitHub as the fake would send the browser. */
export async function githubRoundTrip(
  browser: Browser,
  tamper: (state: string) => string = (s) => s,
): Promise<Response> {
  const start = await browser.get('/auth/github');
  const state = new URL(start.headers.get('location') ?? '').searchParams.get('state') ?? '';
  return browser.get(`/auth/github/callback?code=${state}&state=${tamper(state)}`);
}

/** A page with the per-response nonces blanked, so two answers can be compared. */
export async function pageText(response: Response): Promise<string> {
  return (await response.text()).replaceAll(/nonce="[^"]*"/g, 'nonce=""');
}

/** Approves the org of `email` straight in D1, for tests that are not about approval. */
export async function approveInDb(email: string, tier: Tier, seats: number): Promise<void> {
  await env.DB.prepare(
    `UPDATE orgs SET status = 'approved', tier = ?, seats = ?, approved_at = ?
     WHERE user_id = (SELECT id FROM users WHERE email = ?)`,
  )
    .bind(tier, seats, START, email)
    .run();
}

const Envelope = z.object({
  v: z.literal(1),
  kid: z.string(),
  claims: z.string(),
  sig: z.string(),
});

/** Checks a license file against the public half of the test signing key. */
export async function verifyLicense(
  file: string,
): Promise<{ kid: string; expectedKid: string; claims: unknown }> {
  const envelope = Envelope.parse(JSON.parse(file));
  const key = await crypto.subtle.importKey(
    'jwk',
    { kty: 'OKP', crv: 'Ed25519', x: env.TEST_LICENSE_PUBLIC_KEY },
    { name: 'Ed25519' },
    false,
    ['verify'],
  );
  const signed = new TextEncoder().encode(`zentri-license-v1.${envelope.claims}`);
  if (!(await crypto.subtle.verify('Ed25519', key, base64urlDecode(envelope.sig), signed))) {
    throw new Error('the license signature does not verify');
  }
  return {
    kid: envelope.kid,
    expectedKid: await keyId(base64urlDecode(env.TEST_LICENSE_PUBLIC_KEY)),
    claims: JSON.parse(new TextDecoder().decode(base64urlDecode(envelope.claims))),
  };
}

/** A `Paddle-Signature` header for `body`, signed the way Paddle signs. */
export async function paddleSignature(secret: string, ts: number, body: string): Promise<string> {
  return `ts=${String(ts)};h1=${await hmacHex(secret, `${String(ts)}:${body}`)}`;
}
