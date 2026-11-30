// SPDX-License-Identifier: Apache-2.0
import { createHmac, timingSafeEqual } from 'node:crypto';
import { z } from 'zod';

export type Rejection = 'malformed' | 'stale' | 'future' | 'bad_signature' | 'replayed';

export type Verdict = { readonly ok: true } | { readonly ok: false; readonly reason: Rejection };

export interface SignedRequest {
  readonly signature: string | undefined;
  readonly timestamp: string | undefined;
  readonly body: Buffer;
}

const SIGNATURE = /^v0=[0-9a-f]{64}$/;
const TIMESTAMP = /^\d{1,12}$/;

export function sign({
  secret,
  timestamp,
  body,
}: {
  secret: string;
  timestamp: number;
  body: Buffer | string;
}): string {
  const hmac = createHmac('sha256', secret);
  hmac.update(`v0:${timestamp}:`);
  hmac.update(body);
  return `v0=${hmac.digest('hex')}`;
}

export class RequestVerifier {
  readonly #secret: string;
  readonly #now: () => number;
  readonly #windowSeconds: number;
  readonly #maxEntries: number;
  readonly #seen = new Map<string, number>();

  constructor({
    secret,
    now = Date.now,
    windowSeconds = 300,
    maxEntries = 50_000,
  }: {
    secret: string;
    now?: () => number;
    windowSeconds?: number;
    maxEntries?: number;
  }) {
    this.#secret = secret;
    this.#now = now;
    this.#windowSeconds = windowSeconds;
    this.#maxEntries = maxEntries;
  }

  verify({ signature, timestamp, body }: SignedRequest): Verdict {
    if (
      signature === undefined ||
      timestamp === undefined ||
      !SIGNATURE.test(signature) ||
      !TIMESTAMP.test(timestamp)
    ) {
      return { ok: false, reason: 'malformed' };
    }
    const nowSeconds = Math.floor(this.#now() / 1000);
    const sentSeconds = Number(timestamp);
    if (nowSeconds - sentSeconds > this.#windowSeconds) {
      return { ok: false, reason: 'stale' };
    }
    if (sentSeconds - nowSeconds > this.#windowSeconds) {
      return { ok: false, reason: 'future' };
    }
    const expected = Buffer.from(sign({ secret: this.#secret, timestamp: sentSeconds, body }));
    if (!timingSafeEqual(expected, Buffer.from(signature))) {
      return { ok: false, reason: 'bad_signature' };
    }
    this.#prune(nowSeconds);
    if (this.#seen.has(signature)) {
      return { ok: false, reason: 'replayed' };
    }
    this.#remember(signature, nowSeconds);
    return { ok: true };
  }

  #prune(nowSeconds: number): void {
    for (const [signature, expiresAt] of this.#seen) {
      if (expiresAt > nowSeconds) {
        return;
      }
      this.#seen.delete(signature);
    }
  }

  #remember(signature: string, nowSeconds: number): void {
    if (this.#seen.size >= this.#maxEntries) {
      const oldest = this.#seen.keys().next();
      if (oldest.done !== true) {
        this.#seen.delete(oldest.value);
      }
    }
    this.#seen.set(signature, nowSeconds + 2 * this.#windowSeconds);
  }
}

const TeamFields = z.object({
  team_id: z.string().optional().catch(undefined),
  team: z.object({ id: z.string() }).nullish().catch(undefined),
  user: z.object({ team_id: z.string().optional() }).nullish().catch(undefined),
});

export function teamIdOf(body: unknown): string | undefined {
  const parsed = TeamFields.safeParse(body);
  return parsed.success
    ? (parsed.data.team_id ?? parsed.data.team?.id ?? parsed.data.user?.team_id)
    : undefined;
}
