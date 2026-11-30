// SPDX-License-Identifier: Apache-2.0
// ADR-0013 sections 3 and 4: sign-up, magic links, GitHub, and sessions.
import { Hono } from 'hono';
import { z } from 'zod';
import {
  clearHostCookie,
  clientIp,
  deliver,
  hostCookie,
  OAUTH_COOKIE,
  pageContext,
  PENDING_COOKIE,
  readForm,
  readHostCookie,
  refuse,
  signedIn,
  SESSION_COOKIE,
  startSession,
  withinLimit,
  type AppContext,
  type AppEnv,
  type Deps,
} from '../context.ts';
import {
  constantTimeEqual,
  newHexId,
  newToken,
  sha256Base64url,
  sha256Hex,
  TOKEN_PATTERN,
} from '../crypto.ts';
import {
  consumeMagicLink,
  createAccount,
  createMagicLink,
  createOAuthPending,
  deleteOAuthPending,
  deleteSession,
  findOAuthPending,
  findUserByEmail,
  findUserByGithubId,
  isMagicLinkUsable,
  linkGithub,
  markVerified,
  replaceUnverifiedSignup,
  type LinkPurpose,
  type OAuthPending,
} from '../db.ts';
import { MAGIC_LINK_TTL_SEC, OAUTH_PENDING_TTL_SEC, OAUTH_STATE_TTL_SEC } from '../domain.ts';
import { linkEmail } from '../email/messages.ts';
import type { EmailSender } from '../email/sender.ts';
import { CompleteForm, invalidFields, LoginForm, SignupForm, Token, TokenForm } from '../forms.ts';
import { OrgId, UserId } from '../ids.ts';
import {
  checkEmailPage,
  completePage,
  formValues,
  invalidLinkPage,
  loginPage,
  signupPage,
  verifyPage,
} from '../pages/auth.ts';

const CallbackQuery = z.object({ code: z.string().min(1).max(512), state: Token });

export function authRoutes(deps: Deps): Hono<AppEnv> {
  const app = new Hono<AppEnv>();
  const github = deps.github !== null;

  async function sendLink(
    c: AppContext,
    sender: EmailSender,
    input: { userId: UserId; email: string; purpose: LinkPurpose },
  ): Promise<void> {
    const token = newToken(deps.random);
    const tokenHash = await sha256Hex(token);
    await createMagicLink(c.env.DB, {
      tokenHash,
      userId: input.userId,
      purpose: input.purpose,
      expiresAt: deps.now() + MAGIC_LINK_TTL_SEC,
    });
    const url = new URL('/auth/verify', c.var.config.origin);
    url.searchParams.set('token', token);
    const message = linkEmail({
      to: input.email,
      purpose: input.purpose,
      url: url.toString(),
      recordId: tokenHash,
    });
    deliver(c, deps, sender, message, input.userId);
  }

  async function loadPending(c: AppContext): Promise<OAuthPending | null> {
    const id = readHostCookie(c, PENDING_COOKIE);
    if (id === undefined || !TOKEN_PATTERN.test(id)) return null;
    return findOAuthPending(c.env.DB, await sha256Hex(id), deps.now());
  }

  app.get('/', (c) => c.redirect(c.var.session === null ? '/signup' : '/dashboard', 303));

  app.get('/signup', (c) =>
    c.html(signupPage(pageContext(c), c.var.config, { values: {}, invalid: [], github })),
  );

  app.post('/signup', async (c) => {
    const { config } = c.var;
    const sender = deps.email;
    if (sender === null) return refuse(c, deps, 503, 'signup', 'email_unavailable');
    const ip = clientIp(c);
    if (!(await withinLimit(c, deps, 'auth_post', ip ?? 'unknown'))) {
      return refuse(c, deps, 429, 'signup', 'rate_limited');
    }
    const body = await readForm(c);
    const form = SignupForm.safeParse(body);
    if (!form.success) {
      deps.logger.log({
        event: 'signup',
        requestId: c.var.requestId,
        outcome: 'rejected',
        code: 'invalid_form',
      });
      const page = signupPage(pageContext(c), config, {
        values: formValues(body),
        invalid: invalidFields(form.error),
        github,
      });
      return c.html(page, 400);
    }
    const { email, 'cf-turnstile-response': token, ...details } = form.data;
    if (!(await deps.turnstile.verify({ token, ip, action: 'signup' }))) {
      deps.logger.log({
        event: 'signup',
        requestId: c.var.requestId,
        outcome: 'rejected',
        code: 'turnstile_failed',
      });
      const page = signupPage(pageContext(c), config, {
        values: formValues(body),
        invalid: ['bot check'],
        github,
      });
      return c.html(page, 400);
    }
    if (!(await withinLimit(c, deps, 'link_sent', email))) {
      return refuse(c, deps, 429, 'signup', 'rate_limited');
    }
    const consent = { termsVersion: config.terms.version, privacyVersion: config.privacy.version };
    const nowSec = deps.now();
    const existing = await findUserByEmail(c.env.DB, email);
    let userId: UserId;
    let purpose: LinkPurpose;
    if (existing === null) {
      userId = UserId.parse(`usr_${newHexId(deps.random)}`);
      await createAccount(c.env.DB, {
        userId,
        orgId: OrgId.parse(`org_${newHexId(deps.random)}`),
        email,
        details,
        consent,
        githubId: null,
        verifiedAt: null,
        nowSec,
      });
      purpose = 'signup';
    } else if (existing.email_verified_at === null) {
      userId = existing.id;
      await replaceUnverifiedSignup(c.env.DB, { userId, details, consent, nowSec });
      purpose = 'signup';
    } else {
      userId = existing.id;
      purpose = 'login';
    }
    await sendLink(c, sender, { userId, email, purpose });
    deps.logger.log({ event: 'signup', requestId: c.var.requestId, outcome: 'ok', user: userId });
    return c.html(checkEmailPage(pageContext(c)));
  });

  app.get('/login', (c) =>
    c.html(loginPage(pageContext(c), c.var.config, { invalid: [], github })),
  );

  app.post('/login', async (c) => {
    const sender = deps.email;
    if (sender === null) return refuse(c, deps, 503, 'login', 'email_unavailable');
    const ip = clientIp(c);
    if (!(await withinLimit(c, deps, 'auth_post', ip ?? 'unknown'))) {
      return refuse(c, deps, 429, 'login', 'rate_limited');
    }
    const form = LoginForm.safeParse(await readForm(c));
    if (!form.success) {
      const page = loginPage(pageContext(c), c.var.config, {
        invalid: invalidFields(form.error),
        github,
      });
      return c.html(page, 400);
    }
    const { email, 'cf-turnstile-response': token } = form.data;
    if (!(await deps.turnstile.verify({ token, ip, action: 'login' }))) {
      deps.logger.log({
        event: 'login',
        requestId: c.var.requestId,
        outcome: 'rejected',
        code: 'turnstile_failed',
      });
      const page = loginPage(pageContext(c), c.var.config, { invalid: ['bot check'], github });
      return c.html(page, 400);
    }
    // Counted for unknown addresses too, so the limit does not reveal which ones exist.
    if (!(await withinLimit(c, deps, 'link_sent', email))) {
      return refuse(c, deps, 429, 'login', 'rate_limited');
    }
    const user = await findUserByEmail(c.env.DB, email);
    if (user !== null) await sendLink(c, sender, { userId: user.id, email, purpose: 'login' });
    deps.logger.log({ event: 'login', requestId: c.var.requestId, outcome: 'ok' });
    return c.html(checkEmailPage(pageContext(c)));
  });

  // Opening a link only shows a button, so a mail scanner that fetches it does not use it up.
  app.get('/auth/verify', async (c) => {
    const token = Token.safeParse(c.req.query('token'));
    const usable =
      token.success && (await isMagicLinkUsable(c.env.DB, await sha256Hex(token.data), deps.now()));
    if (!usable) return c.html(invalidLinkPage(pageContext(c)), 400);
    return c.html(verifyPage(pageContext(c), token.data));
  });

  app.post('/auth/verify', async (c) => {
    if (!(await withinLimit(c, deps, 'oauth_or_confirm', clientIp(c) ?? 'unknown'))) {
      return refuse(c, deps, 429, 'verify', 'rate_limited');
    }
    const form = TokenForm.safeParse(await readForm(c));
    const userId = form.success
      ? await consumeMagicLink(c.env.DB, await sha256Hex(form.data.token), deps.now())
      : null;
    if (userId === null) {
      deps.logger.log({
        event: 'verify',
        requestId: c.var.requestId,
        outcome: 'rejected',
        code: 'invalid_token',
      });
      return c.html(invalidLinkPage(pageContext(c)), 400);
    }
    await markVerified(c.env.DB, userId, deps.now());
    await startSession(c, deps, userId);
    deps.logger.log({ event: 'verify', requestId: c.var.requestId, outcome: 'ok', user: userId });
    return c.redirect('/dashboard', 303);
  });

  app.post(
    '/logout',
    signedIn(deps, async (c, session) => {
      await deleteSession(c.env.DB, session.idHash);
      clearHostCookie(c, SESSION_COOKIE);
      deps.logger.log({
        event: 'logout',
        requestId: c.var.requestId,
        outcome: 'ok',
        user: session.user.id,
      });
      return c.redirect('/login', 303);
    }),
  );

  app.get('/auth/github', async (c) => {
    if (deps.github === null) return refuse(c, deps, 404, 'oauth_start', 'not_found');
    if (!(await withinLimit(c, deps, 'oauth_or_confirm', clientIp(c) ?? 'unknown'))) {
      return refuse(c, deps, 429, 'oauth_start', 'rate_limited');
    }
    const state = newToken(deps.random);
    const verifier = newToken(deps.random);
    hostCookie(c, OAUTH_COOKIE, `${state}.${verifier}`, OAUTH_STATE_TTL_SEC);
    const url = deps.github.authorizeUrl({
      state,
      challenge: await sha256Base64url(verifier),
      redirectUri: new URL('/auth/github/callback', c.var.config.origin).toString(),
    });
    deps.logger.log({ event: 'oauth_start', requestId: c.var.requestId, outcome: 'ok' });
    return c.redirect(url, 302);
  });

  app.get('/auth/github/callback', async (c) => {
    if (deps.github === null) return refuse(c, deps, 404, 'oauth_callback', 'not_found');
    const cookie = readHostCookie(c, OAUTH_COOKIE) ?? '';
    clearHostCookie(c, OAUTH_COOKIE);
    const [state = '', verifier = ''] = cookie.split('.');
    const query = CallbackQuery.safeParse(c.req.query());
    if (
      !query.success ||
      !TOKEN_PATTERN.test(state) ||
      !TOKEN_PATTERN.test(verifier) ||
      !constantTimeEqual(state, query.data.state)
    ) {
      return refuse(c, deps, 400, 'oauth_callback', 'state_mismatch');
    }
    const identity = await deps.github.identify({
      code: query.data.code,
      verifier,
      redirectUri: new URL('/auth/github/callback', c.var.config.origin).toString(),
    });
    if (identity === null) return refuse(c, deps, 400, 'oauth_callback', 'github_failed');

    const nowSec = deps.now();
    let user = await findUserByGithubId(c.env.DB, identity.id);
    if (user === null) {
      user = await findUserByEmail(c.env.DB, identity.email);
      if (user !== null) await linkGithub(c.env.DB, user.id, identity.id, nowSec);
    }
    if (user !== null) {
      await startSession(c, deps, user.id);
      deps.logger.log({
        event: 'oauth_callback',
        requestId: c.var.requestId,
        outcome: 'ok',
        user: user.id,
      });
      return c.redirect('/dashboard', 303);
    }

    const pendingId = newToken(deps.random);
    await createOAuthPending(c.env.DB, {
      id_hash: await sha256Hex(pendingId),
      github_id: identity.id,
      email: identity.email,
      name: identity.name,
      expires_at: nowSec + OAUTH_PENDING_TTL_SEC,
    });
    hostCookie(c, PENDING_COOKIE, pendingId, OAUTH_PENDING_TTL_SEC);
    deps.logger.log({ event: 'oauth_callback', requestId: c.var.requestId, outcome: 'ok' });
    return c.redirect('/signup/complete', 303);
  });

  app.get('/signup/complete', async (c) => {
    const pending = await loadPending(c);
    if (pending === null) return c.html(invalidLinkPage(pageContext(c)), 400);
    const page = completePage(pageContext(c), c.var.config, {
      email: pending.email,
      values: { name: pending.name },
      invalid: [],
    });
    return c.html(page);
  });

  app.post('/signup/complete', async (c) => {
    if (!(await withinLimit(c, deps, 'auth_post', clientIp(c) ?? 'unknown'))) {
      return refuse(c, deps, 429, 'signup_complete', 'rate_limited');
    }
    const pending = await loadPending(c);
    if (pending === null) {
      deps.logger.log({
        event: 'signup_complete',
        requestId: c.var.requestId,
        outcome: 'rejected',
        code: 'pending_expired',
      });
      return c.html(invalidLinkPage(pageContext(c)), 400);
    }
    const body = await readForm(c);
    const form = CompleteForm.safeParse(body);
    if (!form.success) {
      const page = completePage(pageContext(c), c.var.config, {
        email: pending.email,
        values: formValues(body),
        invalid: invalidFields(form.error),
      });
      return c.html(page, 400);
    }
    const nowSec = deps.now();
    // Someone may have finished another way since GitHub answered, so look once more.
    const existing =
      (await findUserByGithubId(c.env.DB, pending.github_id)) ??
      (await findUserByEmail(c.env.DB, pending.email));
    let userId: UserId;
    if (existing === null) {
      userId = UserId.parse(`usr_${newHexId(deps.random)}`);
      await createAccount(c.env.DB, {
        userId,
        orgId: OrgId.parse(`org_${newHexId(deps.random)}`),
        email: pending.email,
        details: form.data,
        consent: {
          termsVersion: c.var.config.terms.version,
          privacyVersion: c.var.config.privacy.version,
        },
        githubId: pending.github_id,
        verifiedAt: nowSec,
        nowSec,
      });
    } else {
      userId = existing.id;
      await linkGithub(c.env.DB, userId, pending.github_id, nowSec);
    }
    await deleteOAuthPending(c.env.DB, pending.id_hash);
    clearHostCookie(c, PENDING_COOKIE);
    await startSession(c, deps, userId);
    deps.logger.log({
      event: 'signup_complete',
      requestId: c.var.requestId,
      outcome: 'ok',
      user: userId,
    });
    return c.redirect('/dashboard', 303);
  });

  return app;
}
