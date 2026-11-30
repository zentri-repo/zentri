// SPDX-License-Identifier: Apache-2.0
// Builds the real dependencies from the Worker's env and hands requests to the app.
import type { Hono } from 'hono';
import { createApp } from './app.ts';
import { readSettings, type Settings } from './config.ts';
import type { AppEnv, Deps } from './context.ts';
import { newHexId } from './crypto.ts';
import { consoleSender, resendSender, type EmailSender } from './email/sender.ts';
import type { Fetch } from './fetch.ts';
import { githubClient } from './github.ts';
import { RequestId } from './ids.ts';
import { jsonLogger } from './log.ts';
import { paddleMerchant } from './merchant.ts';
import { runRetention } from './retention.ts';
import { turnstileVerifier } from './turnstile.ts';

// Workers rejects a bare `fetch` reference called with another `this`.
const fetcher: Fetch = (input, init) => fetch(input, init);

// The one place that writes to the console. Entries never hold personal data (log.ts).
const write = (line: string): void => {
  // eslint-disable-next-line no-console
  console.log(line);
};

function emailSender(settings: Settings): EmailSender | null {
  if (settings.RESEND_API_KEY !== null) {
    return resendSender({
      apiKey: settings.RESEND_API_KEY,
      from: settings.EMAIL_FROM,
      fetch: fetcher,
    });
  }
  return settings.ENVIRONMENT === 'development' ? consoleSender(settings.ENVIRONMENT, write) : null;
}

export function realDeps(env: Env): Deps {
  const settings = readSettings(env);
  const { GITHUB_CLIENT_ID: clientId, GITHUB_CLIENT_SECRET: clientSecret } = settings;
  return {
    now: () => Math.floor(Date.now() / 1000),
    random: (size) => crypto.getRandomValues(new Uint8Array(size)),
    email: emailSender(settings),
    turnstile: turnstileVerifier({
      secret: settings.TURNSTILE_SECRET_KEY,
      environment: settings.ENVIRONMENT,
      hostname: new URL(settings.PUBLIC_URL).hostname,
      fetch: fetcher,
      idempotencyKey: () => crypto.randomUUID(),
    }),
    github:
      clientId !== null && clientSecret !== null
        ? githubClient({ clientId, clientSecret, fetch: fetcher })
        : null,
    merchant:
      settings.PADDLE_WEBHOOK_SECRET === null
        ? null
        : paddleMerchant(settings.PADDLE_WEBHOOK_SECRET),
    logger: jsonLogger(write),
  };
}

const workers = new WeakMap<Env, { deps: Deps; app: Hono<AppEnv> }>();

function workerFor(env: Env): { deps: Deps; app: Hono<AppEnv> } {
  let worker = workers.get(env);
  if (worker === undefined) {
    const deps = realDeps(env);
    worker = { deps, app: createApp(deps) };
    workers.set(env, worker);
  }
  return worker;
}

export default {
  fetch(request, env, ctx) {
    return workerFor(env).app.fetch(request, env, ctx);
  },
  scheduled(_controller, env, ctx) {
    const { deps } = workerFor(env);
    ctx.waitUntil(
      runRetention(env.DB, {
        nowSec: deps.now(),
        logger: deps.logger,
        requestId: RequestId.parse(`req_${newHexId(deps.random)}`),
      }),
    );
  },
} satisfies ExportedHandler<Env>;
