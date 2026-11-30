// SPDX-License-Identifier: Apache-2.0
import { randomBytes } from 'node:crypto';
import { inspect } from 'node:util';
import { describe, expect, it } from 'vitest';
import { ConfigError, loadConfig, Secret, type Env } from '../src/config.js';

const secretValue = () => randomBytes(24).toString('hex');

function baseEnv(): Env {
  return {
    SLACK_SIGNING_SECRET: secretValue(),
    SLACK_BOT_TOKEN: `xoxb-${secretValue()}`,
    SLACK_TEAM_ID: 'T0TEAM0001',
    SLACK_BOT_ID: 'B0BOT00001',
    SLACK_BOT_USER_ID: 'U0BOT00001',
    ZENTRI_URL: 'https://zentri.example.test',
    ZENTRI_TOKEN: secretValue(),
  };
}

const noFiles = (): string => {
  throw Object.assign(new Error('ENOENT: no such file'), { code: 'ENOENT' });
};

function configError(env: Env, readFile: (path: string) => string = noFiles): ConfigError {
  try {
    loadConfig({ env, readFile });
  } catch (error) {
    if (error instanceof ConfigError) {
      return error;
    }
    throw error;
  }
  throw new Error('expected a ConfigError');
}

function secretsOf(env: Env): string[] {
  return ['SLACK_SIGNING_SECRET', 'SLACK_BOT_TOKEN', 'SLACK_APP_TOKEN', 'ZENTRI_TOKEN']
    .map((name) => env[name])
    .filter((value): value is string => value !== undefined);
}

describe('loadConfig', () => {
  it('loads HTTP mode and normalizes URLs', () => {
    const config = loadConfig({ env: baseEnv(), readFile: noFiles });
    expect(config.transport.mode).toBe('http');
    expect(config.zentriUrl.href).toBe('https://zentri.example.test/');
    expect(config.responseOrigin).toBe('https://hooks.slack.com');
    expect(config.pollIntervalMs).toBe(2000);
  });

  it('names a missing secret without printing any secret value', () => {
    const env = { ...baseEnv(), ZENTRI_TOKEN: undefined };
    const error = configError(env);
    expect(error.message).toBe('ZENTRI_TOKEN or ZENTRI_TOKEN_FILE is required');
    for (const value of secretsOf(env)) {
      expect(error.message).not.toContain(value);
      expect(error.stack ?? '').not.toContain(value);
    }
  });

  it('reads a secret from a _FILE variable and hides it when printed', () => {
    const token = secretValue();
    const env = { ...baseEnv(), ZENTRI_TOKEN: undefined, ZENTRI_TOKEN_FILE: '/run/secrets/zentri' };
    const config = loadConfig({
      env,
      readFile: (path) => (path === '/run/secrets/zentri' ? `${token}\n` : noFiles()),
    });
    expect(config.zentriToken.reveal()).toBe(token);
    const printed = [
      String(config.zentriToken),
      JSON.stringify(config),
      inspect(config, { depth: 5 }),
    ].join('\n');
    expect(printed).not.toContain(token);
    expect(printed).toContain('[redacted]');
  });

  it('reports an unreadable secret file by error code only', () => {
    const env = { ...baseEnv(), SLACK_BOT_TOKEN: undefined, SLACK_BOT_TOKEN_FILE: '/nope/x' };
    const error = configError(env);
    expect(error.message).toBe('cannot read SLACK_BOT_TOKEN_FILE (ENOENT)');
  });

  it('refuses a secret set both directly and as a file', () => {
    const env = { ...baseEnv(), ZENTRI_TOKEN_FILE: '/run/secrets/zentri' };
    expect(configError(env).message).toBe('set ZENTRI_TOKEN or ZENTRI_TOKEN_FILE, not both');
  });

  it('runs in HTTP mode by default and requires its signing secret', () => {
    const env = baseEnv();
    expect(loadConfig({ env, readFile: noFiles }).transport).toMatchObject({
      mode: 'http',
      port: 3000,
    });
    expect(configError({ ...env, SLACK_SIGNING_SECRET: undefined }).message).toBe(
      'SLACK_SIGNING_SECRET or SLACK_SIGNING_SECRET_FILE is required',
    );
  });

  it('requires the app-level token when Socket Mode is chosen', () => {
    const env = { ...baseEnv(), SLACK_MODE: 'socket', SLACK_SIGNING_SECRET: undefined };
    expect(configError(env).message).toBe('SLACK_APP_TOKEN or SLACK_APP_TOKEN_FILE is required');
    const token = `xapp-${secretValue()}`;
    expect(
      loadConfig({ env: { ...env, SLACK_APP_TOKEN: token }, readFile: noFiles }).transport.mode,
    ).toBe('socket');
  });

  it('rejects an unknown mode', () => {
    expect(configError({ ...baseEnv(), SLACK_MODE: 'websocket' }).message).toBe(
      'SLACK_MODE must be socket or http',
    );
  });

  it('rejects malformed IDs and numbers without echoing them', () => {
    const badTeam = configError({ ...baseEnv(), SLACK_TEAM_ID: 'not-a-team' });
    expect(badTeam.message).not.toContain('not-a-team');
    const badPort = configError({ ...baseEnv(), PORT: '70000' });
    expect(badPort.message).toBe('PORT must be an integer from 1 to 65535');
  });

  it('keeps Secret values out of string conversions', () => {
    const value = secretValue();
    const wrapped = new Secret(value);
    expect(`${String(wrapped)} ${JSON.stringify({ wrapped })} ${inspect(wrapped)}`).not.toContain(
      value,
    );
  });
});
