// SPDX-License-Identifier: Apache-2.0
// What global setup hands the tests, through the environment of the worker processes.
import { z } from 'zod';

export const E2E_ENV = {
  url: 'ACCOUNTS_E2E_URL',
  log: 'ACCOUNTS_E2E_LOG',
  publicKey: 'ACCOUNTS_E2E_PUBLIC_KEY',
} as const;

const Env = z.object({
  [E2E_ENV.url]: z.url(),
  [E2E_ENV.log]: z.string().min(1),
  [E2E_ENV.publicKey]: z.string().regex(/^[A-Za-z0-9_-]{43}$/),
});

export interface E2eEnv {
  /** The Worker's origin under `wrangler dev`. */
  readonly url: string;
  /** wrangler's stdout and stderr, where the console mail adapter prints. */
  readonly log: string;
  /** The `x` of the run's Ed25519 public key, base64url. */
  readonly publicKey: string;
}

export function e2eEnv(): E2eEnv {
  const env = Env.parse(process.env);
  return {
    url: env[E2E_ENV.url],
    log: env[E2E_ENV.log],
    publicKey: env[E2E_ENV.publicKey],
  };
}
