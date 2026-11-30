// SPDX-License-Identifier: Apache-2.0
// Builds the real dependencies from the Worker's env and hands requests to the app.
import type { Hono } from 'hono';
import { createApp } from './app.ts';
import { readSettings, type Settings } from './config.ts';
import type { AppEnv, Deps } from './context.ts';
import { consoleSender, resendSender, type EmailSender } from './email/sender.ts';
import type { Fetch } from './fetch.ts';
import { githubClient } from './github.ts';
import { jsonLogger } from './log.ts';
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
    logger: jsonLogger(write),
  };
}

const apps = new WeakMap<Env, Hono<AppEnv>>();

function appFor(env: Env): Hono<AppEnv> {
  let app = apps.get(env);
  if (app === undefined) {
    app = createApp(realDeps(env));
    apps.set(env, app);
  }
  return app;
}

export default {
  fetch(request, env, ctx) {
    return appFor(env).fetch(request, env, ctx);
  },
} satisfies ExportedHandler<Env>;
