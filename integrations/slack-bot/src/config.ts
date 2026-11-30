// SPDX-License-Identifier: Apache-2.0
import { inspect } from 'node:util';

const REDACTED = '[redacted]';

export class Secret {
  readonly #value: string;

  constructor(value: string) {
    this.#value = value;
  }

  reveal(): string {
    return this.#value;
  }

  toString(): string {
    return REDACTED;
  }

  toJSON(): string {
    return REDACTED;
  }

  [inspect.custom](): string {
    return REDACTED;
  }
}

export type Transport =
  | { readonly mode: 'socket'; readonly appToken: Secret }
  | { readonly mode: 'http'; readonly signingSecret: Secret; readonly port: number };

export interface Config {
  readonly transport: Transport;
  readonly botToken: Secret;
  readonly teamId: string;
  readonly botId: string;
  readonly botUserId: string;
  readonly slackApiUrl: string | undefined;
  readonly responseOrigin: string;
  readonly zentriUrl: URL;
  readonly zentriToken: Secret;
  readonly pollIntervalMs: number;
}

export class ConfigError extends Error {
  override readonly name = 'ConfigError';
}

export type Env = Readonly<Record<string, string | undefined>>;

export interface ConfigSource {
  readonly env: Env;
  readonly readFile: (path: string) => string;
}

const SLACK_HOOKS_ORIGIN = 'https://hooks.slack.com';

export function loadConfig(source: ConfigSource): Config {
  const mode = optional(source.env, 'SLACK_MODE') ?? 'socket';
  const transport: Transport =
    mode === 'socket'
      ? { mode, appToken: secret(source, 'SLACK_APP_TOKEN') }
      : mode === 'http'
        ? {
            mode,
            signingSecret: secret(source, 'SLACK_SIGNING_SECRET'),
            port: integer(source.env, 'PORT', { min: 1, max: 65535, fallback: 3000 }),
          }
        : fail('SLACK_MODE must be socket or http');
  const slackApiUrl = optionalUrl(source.env, 'SLACK_API_URL');
  return {
    transport,
    botToken: secret(source, 'SLACK_BOT_TOKEN'),
    teamId: slackId(source.env, 'SLACK_TEAM_ID', /^T[A-Z0-9]{2,}$/),
    botId: slackId(source.env, 'SLACK_BOT_ID', /^B[A-Z0-9]{2,}$/),
    botUserId: slackId(source.env, 'SLACK_BOT_USER_ID', /^[UW][A-Z0-9]{2,}$/),
    slackApiUrl: slackApiUrl?.href,
    responseOrigin: slackApiUrl?.origin ?? SLACK_HOOKS_ORIGIN,
    zentriUrl: optionalUrl(source.env, 'ZENTRI_URL') ?? fail('ZENTRI_URL is required'),
    zentriToken: secret(source, 'ZENTRI_TOKEN'),
    pollIntervalMs: integer(source.env, 'POLL_INTERVAL_MS', {
      min: 100,
      max: 60_000,
      fallback: 2000,
    }),
  };
}

function fail(message: string): never {
  throw new ConfigError(message);
}

function optional(env: Env, name: string): string | undefined {
  const value = env[name]?.trim();
  return value === '' ? undefined : value;
}

function secret({ env, readFile }: ConfigSource, name: string): Secret {
  const direct = optional(env, name);
  const file = optional(env, `${name}_FILE`);
  if (direct !== undefined && file !== undefined) {
    fail(`set ${name} or ${name}_FILE, not both`);
  }
  if (direct !== undefined) {
    return new Secret(direct);
  }
  if (file === undefined) {
    return fail(`${name} or ${name}_FILE is required`);
  }
  let contents: string;
  try {
    contents = readFile(file);
  } catch (error) {
    const code = error instanceof Error && 'code' in error ? String(error.code) : 'unreadable';
    return fail(`cannot read ${name}_FILE (${code})`);
  }
  const value = contents.trim();
  return value === '' ? fail(`${name}_FILE names an empty file`) : new Secret(value);
}

function slackId(env: Env, name: string, pattern: RegExp): string {
  const value = optional(env, name) ?? fail(`${name} is required`);
  return pattern.test(value) ? value : fail(`${name} does not look like a Slack ID of that kind`);
}

function integer(
  env: Env,
  name: string,
  { min, max, fallback }: { min: number; max: number; fallback: number },
): number {
  const raw = optional(env, name);
  if (raw === undefined) {
    return fallback;
  }
  const value = /^\d+$/.test(raw) ? Number(raw) : Number.NaN;
  return Number.isSafeInteger(value) && value >= min && value <= max
    ? value
    : fail(`${name} must be an integer from ${min} to ${max}`);
}

function optionalUrl(env: Env, name: string): URL | undefined {
  const raw = optional(env, name);
  if (raw === undefined) {
    return undefined;
  }
  const url = URL.parse(raw.endsWith('/') ? raw : `${raw}/`);
  if (url === null || (url.protocol !== 'https:' && url.protocol !== 'http:')) {
    return fail(`${name} must be an http or https URL`);
  }
  return url;
}
