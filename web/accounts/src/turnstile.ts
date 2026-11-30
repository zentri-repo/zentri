// SPDX-License-Identifier: Apache-2.0
// ADR-0013 section 5.1.
import { z } from 'zod';
import type { Environment } from './config.ts';
import type { Fetch } from './fetch.ts';

export type TurnstileAction = 'signup' | 'login';

export interface TurnstileVerifier {
  verify(input: { token: string; ip: string | null; action: TurnstileAction }): Promise<boolean>;
}

/** Cloudflare's documented test secrets: always passes, always fails, already spent. */
export const TURNSTILE_TEST_SECRETS: readonly string[] = [
  '1x0000000000000000000000000000000AA',
  '2x0000000000000000000000000000000AA',
  '3x0000000000000000000000000000000AA',
];

const SITEVERIFY_URL = 'https://challenges.cloudflare.com/turnstile/v0/siteverify';

const SiteverifyResponse = z.object({
  success: z.boolean(),
  action: z.string().optional(),
  hostname: z.string().optional(),
});

export function turnstileVerifier(options: {
  secret: string;
  environment: Environment;
  hostname: string;
  fetch: Fetch;
  idempotencyKey: () => string;
}): TurnstileVerifier {
  const testSecret = TURNSTILE_TEST_SECRETS.includes(options.secret);
  return {
    async verify({ token, ip, action }) {
      if (testSecret && options.environment === 'production') return false;
      if (token === '' || token.length > 2048) return false;
      const body = new FormData();
      body.set('secret', options.secret);
      body.set('response', token);
      if (ip !== null) body.set('remoteip', ip);
      body.set('idempotency_key', options.idempotencyKey());
      const response = await options.fetch(SITEVERIFY_URL, { method: 'POST', body });
      if (!response.ok) return false;
      const result = SiteverifyResponse.safeParse(await response.json().catch(() => null));
      if (!result.success || !result.data.success) return false;
      // Test secrets answer without an action and with a fixed hostname, so only real
      // secrets can be held to both.
      if (testSecret) return true;
      return result.data.action === action && result.data.hostname === options.hostname;
    },
  };
}
