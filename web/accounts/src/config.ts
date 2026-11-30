// SPDX-License-Identifier: Apache-2.0
import { z } from 'zod';

export const ENVIRONMENTS = ['development', 'production'] as const;
export type Environment = (typeof ENVIRONMENTS)[number];

const required = z.string().min(1);
const optional = z
  .string()
  .optional()
  .transform((v) => (v === undefined || v === '' ? null : v));

/** A private Ed25519 JWK. A parse error never quotes the secret. */
const SigningJwk = z
  .string()
  .transform((text, ctx): unknown => {
    try {
      return JSON.parse(text);
    } catch {
      ctx.addIssue({ code: 'custom', message: 'not JSON' });
      return z.NEVER;
    }
  })
  .pipe(
    z.object({
      kty: z.literal('OKP'),
      crv: z.literal('Ed25519'),
      d: z.string().min(1),
      x: z.string().min(1),
    }),
  );
export type SigningJwk = z.infer<typeof SigningJwk>;

const EnvSchema = z.object({
  PUBLIC_URL: z.url({ protocol: /^https?$/ }),
  ENVIRONMENT: z.enum(ENVIRONMENTS),
  TURNSTILE_SITE_KEY: required,
  TURNSTILE_SECRET_KEY: required,
  GITHUB_CLIENT_ID: optional,
  GITHUB_CLIENT_SECRET: optional,
  EMAIL_FROM: required,
  TERMS_URL: z.url(),
  TERMS_VERSION: required,
  PRIVACY_URL: z.url(),
  PRIVACY_VERSION: required,
  DOCS_URL: z.url(),
  LICENSE_VALIDITY_DAYS: z.coerce.number().int().min(1).max(3650),
  LICENSE_SIGNING_KEY: SigningJwk,
  RATE_LIMIT_SECRET: z.string().min(16),
  ADMIN_EMAIL: z.string().trim().toLowerCase().pipe(z.email()),
  RESEND_API_KEY: optional,
  PADDLE_WEBHOOK_SECRET: optional,
});

export type Settings = z.infer<typeof EnvSchema>;

/** What the routes read. Adapter secrets stay in `Settings` and go only to the adapters. */
export interface Config {
  readonly origin: string;
  readonly hostname: string;
  readonly environment: Environment;
  readonly turnstileSiteKey: string;
  readonly terms: { readonly url: string; readonly version: string };
  readonly privacy: { readonly url: string; readonly version: string };
  readonly docsUrl: string;
  readonly licenseValidityDays: number;
  readonly licenseSigningKey: SigningJwk;
  readonly adminEmail: string;
  readonly rateLimitSecret: string;
}

const settingsCache = new WeakMap<object, Settings>();

export function readSettings(env: object): Settings {
  const cached = settingsCache.get(env);
  if (cached !== undefined) return cached;
  const parsed = EnvSchema.safeParse(env);
  if (!parsed.success) {
    const keys = [...new Set(parsed.error.issues.map((i) => i.path.join('.')))].join(', ');
    throw new Error(`invalid Worker configuration: ${keys}`);
  }
  settingsCache.set(env, parsed.data);
  return parsed.data;
}

const configCache = new WeakMap<object, Config>();

export function loadConfig(env: object): Config {
  const cached = configCache.get(env);
  if (cached !== undefined) return cached;
  const config = configFrom(readSettings(env));
  configCache.set(env, config);
  return config;
}

function configFrom(settings: Settings): Config {
  const url = new URL(settings.PUBLIC_URL);
  return {
    origin: url.origin,
    hostname: url.hostname,
    environment: settings.ENVIRONMENT,
    turnstileSiteKey: settings.TURNSTILE_SITE_KEY,
    terms: { url: settings.TERMS_URL, version: settings.TERMS_VERSION },
    privacy: { url: settings.PRIVACY_URL, version: settings.PRIVACY_VERSION },
    docsUrl: settings.DOCS_URL,
    licenseValidityDays: settings.LICENSE_VALIDITY_DAYS,
    licenseSigningKey: settings.LICENSE_SIGNING_KEY,
    adminEmail: settings.ADMIN_EMAIL,
    rateLimitSecret: settings.RATE_LIMIT_SECRET,
  };
}
