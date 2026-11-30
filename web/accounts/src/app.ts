// SPDX-License-Identifier: Apache-2.0
// The Worker as a function of its dependencies, so tests swap the outside world for fakes.
import { Hono } from 'hono';
import { bodyLimit } from 'hono/body-limit';
import { NONCE, secureHeaders } from 'hono/secure-headers';
import { loadConfig } from './config.ts';
import {
  readHostCookie,
  refuse,
  SESSION_COOKIE,
  type AppContext,
  type AppEnv,
  type Deps,
} from './context.ts';
import { newHexId, sha256Hex, TOKEN_PATTERN } from './crypto.ts';
import { findSession } from './db.ts';
import { RequestId } from './ids.ts';
import { errorPage } from './pages/layout.ts';
import { adminRoutes } from './routes/admin.ts';
import { authRoutes } from './routes/auth.ts';
import { dashboardRoutes } from './routes/dashboard.ts';
import { webhookRoutes } from './routes/webhooks.ts';

export type { Deps } from './context.ts';

const TURNSTILE_ORIGIN = 'https://challenges.cloudflare.com';
const FORM_BODY_LIMIT = 16 * 1024;
const WEBHOOK_BODY_LIMIT = 256 * 1024;

function isWebhook(path: string): boolean {
  return path.startsWith('/webhooks/');
}

/**
 * A form POST must come from this origin. Under `Referrer-Policy: no-referrer` browsers send
 * `Origin: null` on same-origin form posts, so that counts only when the browser itself says
 * the request is same-origin through `Sec-Fetch-Site`, which a page cannot set.
 */
function sameOrigin(c: AppContext): boolean {
  const origin = c.req.header('origin');
  if (origin === c.var.config.origin) return true;
  return origin === 'null' && c.req.header('sec-fetch-site') === 'same-origin';
}

export function createApp(deps: Deps): Hono<AppEnv> {
  const app = new Hono<AppEnv>();

  app.get('/healthz', (c) => c.text('ok\n'));

  app.use(async (c, next) => {
    c.set('requestId', RequestId.parse(`req_${newHexId(deps.random)}`));
    c.set('session', null);
    c.set('config', loadConfig(c.env));
    await next();
    c.header('cache-control', 'no-store');
  });

  app.use(
    secureHeaders({
      contentSecurityPolicy: {
        defaultSrc: ["'none'"],
        scriptSrc: [NONCE, TURNSTILE_ORIGIN],
        styleSrc: [NONCE],
        frameSrc: [TURNSTILE_ORIGIN],
        connectSrc: ["'self'"],
        imgSrc: ["'self'"],
        formAction: ["'self'"],
        baseUri: ["'none'"],
        frameAncestors: ["'none'"],
      },
      strictTransportSecurity: 'max-age=63072000; includeSubDomains',
      xFrameOptions: 'DENY',
      referrerPolicy: 'no-referrer',
    }),
  );

  app.use(async (c, next) => {
    if (c.req.method !== 'POST') {
      await next();
      return undefined;
    }
    // A webhook comes from the merchant, not a browser, and proves itself by its signature.
    const webhook = isWebhook(c.req.path);
    if (!webhook && !sameOrigin(c)) return refuse(c, deps, 403, 'request', 'bad_origin');
    return bodyLimit({
      maxSize: webhook ? WEBHOOK_BODY_LIMIT : FORM_BODY_LIMIT,
      onError: () => refuse(c, deps, 413, webhook ? 'webhook' : 'request', 'invalid_body'),
    })(c, next);
  });

  app.use(async (c, next) => {
    const token = readHostCookie(c, SESSION_COOKIE);
    if (token !== undefined && TOKEN_PATTERN.test(token)) {
      c.set('session', await findSession(c.env.DB, await sha256Hex(token), deps.now()));
    }
    await next();
  });

  app.route('/', authRoutes(deps));
  app.route('/', dashboardRoutes(deps));
  app.route('/', adminRoutes(deps));
  app.route('/', webhookRoutes(deps));

  app.notFound((c) => refuse(c, deps, 404, 'request', 'not_found'));

  app.onError((_error, c) => {
    deps.logger.log({
      event: 'request',
      requestId: c.var.requestId,
      outcome: 'failed',
      code: 'internal',
    });
    return c.html(errorPage({ nonce: c.var.secureHeadersNonce ?? '', signedIn: null }, 500), 500);
  });

  return app;
}
