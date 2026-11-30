// SPDX-License-Identifier: Apache-2.0
// What every route shares: the app's dependencies, the request's variables, and the guards.
import type { Context } from 'hono';
import { deleteCookie, getCookie, setCookie } from 'hono/cookie';
import type { SecureHeadersVariables } from 'hono/secure-headers';
import type { Config } from './config.ts';
import { constantTimeEqual, newToken, sha256Hex, TOKEN_PATTERN, type Random } from './crypto.ts';
import { createSession, deleteSession, type Session } from './db.ts';
import { SESSION_TTL_SEC } from './domain.ts';
import type { EmailMessage, EmailSender } from './email/sender.ts';
import type { GitHubClient } from './github.ts';
import type { RequestId, UserId } from './ids.ts';
import type { ErrorCode, LogEvent, Logger } from './log.ts';
import type { MerchantOfRecord } from './merchant.ts';
import { hit, type LimitName } from './ratelimit.ts';
import { errorPage, type ErrorStatus, type PageContext } from './pages/layout.ts';
import type { TurnstileVerifier } from './turnstile.ts';

export interface Deps {
  /** Unix seconds. */
  readonly now: () => number;
  readonly random: Random;
  /** Null when no sender is configured, so mail-sending routes answer 503. */
  readonly email: EmailSender | null;
  readonly turnstile: TurnstileVerifier;
  /** Null when GitHub sign-in is not configured. */
  readonly github: GitHubClient | null;
  /** Null when no webhook secret is configured, so the webhook route answers 404. */
  readonly merchant: MerchantOfRecord | null;
  readonly logger: Logger;
}

export interface AppEnv {
  Bindings: Env;
  Variables: SecureHeadersVariables & {
    config: Config;
    requestId: RequestId;
    session: Session | null;
  };
}

export type AppContext = Context<AppEnv>;

export const SESSION_COOKIE = 'zentri_session';
export const OAUTH_COOKIE = 'zentri_oauth';
export const PENDING_COOKIE = 'zentri_pending';

export function isAdmin(config: Config, session: Session | null): boolean {
  return (
    session !== null &&
    session.user.email_verified_at !== null &&
    session.user.email === config.adminEmail
  );
}

export function pageContext(c: AppContext): PageContext {
  const session = c.var.session;
  return {
    nonce: c.var.secureHeadersNonce ?? '',
    signedIn:
      session === null ? null : { csrf: session.csrf, admin: isAdmin(c.var.config, session) },
  };
}

/** The visitor's IP, which only ever reaches D1 as an HMAC and Turnstile as `remoteip`. */
export function clientIp(c: AppContext): string | null {
  return c.req.header('cf-connecting-ip') ?? null;
}

export function refuse(
  c: AppContext,
  deps: Deps,
  status: ErrorStatus,
  event: LogEvent,
  code: ErrorCode,
): Response | Promise<Response> {
  deps.logger.log({
    event,
    requestId: c.var.requestId,
    outcome: status === 429 ? 'limited' : status >= 500 ? 'failed' : 'rejected',
    code,
  });
  return c.html(errorPage(pageContext(c), status), status);
}

export async function withinLimit(
  c: AppContext,
  deps: Deps,
  name: LimitName,
  subject: string,
): Promise<boolean> {
  return hit(c.env.DB, c.var.config.rateLimitSecret, name, subject, deps.now());
}

export function hostCookie(c: AppContext, name: string, value: string, maxAge: number): void {
  setCookie(c, name, value, {
    prefix: 'host',
    path: '/',
    secure: true,
    httpOnly: true,
    sameSite: 'Lax',
    maxAge,
  });
}

export function readHostCookie(c: AppContext, name: string): string | undefined {
  return getCookie(c, name, 'host');
}

export function clearHostCookie(c: AppContext, name: string): void {
  deleteCookie(c, name, {
    prefix: 'host',
    path: '/',
    secure: true,
    httpOnly: true,
    sameSite: 'Lax',
  });
}

/** Signs in with a fresh session ID and drops the session the browser held before. */
export async function startSession(c: AppContext, deps: Deps, userId: UserId): Promise<void> {
  const previous = readHostCookie(c, SESSION_COOKIE);
  if (previous !== undefined && TOKEN_PATTERN.test(previous)) {
    await deleteSession(c.env.DB, await sha256Hex(previous));
  }
  const token = newToken(deps.random);
  const nowSec = deps.now();
  await createSession(c.env.DB, {
    idHash: await sha256Hex(token),
    userId,
    csrf: newToken(deps.random),
    nowSec,
    expiresAt: nowSec + SESSION_TTL_SEC,
  });
  hostCookie(c, SESSION_COOKIE, token, SESSION_TTL_SEC);
}

/** Sends after the response, and logs the outcome without the address or the link. */
export function deliver(
  c: AppContext,
  deps: Deps,
  sender: EmailSender,
  message: EmailMessage,
  user: UserId,
): void {
  const requestId = c.var.requestId;
  c.executionCtx.waitUntil(
    sender.send(message).then(
      () => {
        deps.logger.log({ event: 'email_send', requestId, outcome: 'ok', user });
      },
      () => {
        deps.logger.log({
          event: 'email_send',
          requestId,
          outcome: 'failed',
          code: 'email_failed',
          user,
        });
      },
    ),
  );
}

/** The form body. Hono keeps the first parse, so every reader goes through here. */
export function readForm(
  c: AppContext,
): Promise<Record<string, string | File | (string | File)[]>> {
  return c.req.parseBody({ all: true });
}

async function csrfMatches(c: AppContext, session: Session): Promise<boolean> {
  const token = (await readForm(c))['_csrf'];
  return typeof token === 'string' && constantTimeEqual(token, session.csrf);
}

type Guarded = (c: AppContext, session: Session) => Response | Promise<Response>;

/** Runs `handler` for a signed-in user. A form it receives must carry the session's CSRF token. */
export function signedIn(deps: Deps, handler: Guarded): (c: AppContext) => Promise<Response> {
  return async (c) => {
    const session = c.var.session;
    if (session === null) {
      if (c.req.method === 'GET') return c.redirect('/login', 303);
      return refuse(c, deps, 403, 'request', 'no_session');
    }
    if (c.req.method === 'POST' && !(await csrfMatches(c, session))) {
      return refuse(c, deps, 403, 'request', 'bad_csrf');
    }
    return handler(c, session);
  };
}

/** Runs `handler` for the admin. Everyone else gets 404, as if the page did not exist. */
export function adminOnly(deps: Deps, handler: Guarded): (c: AppContext) => Promise<Response> {
  return async (c) => {
    const session = c.var.session;
    if (session === null || !isAdmin(c.var.config, session)) {
      return refuse(c, deps, 404, 'request', 'not_found');
    }
    if (c.req.method === 'POST' && !(await csrfMatches(c, session))) {
      return refuse(c, deps, 403, 'request', 'bad_csrf');
    }
    return handler(c, session);
  };
}
