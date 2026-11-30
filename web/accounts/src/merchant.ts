// SPDX-License-Identifier: Apache-2.0
// ADR-0013 section 13: a merchant of record turns a verified webhook into a billing event.
// Paddle Billing is a stub for now. It records events and takes no business action.
import { z } from 'zod';
import { constantTimeEqual, hmacHex } from './crypto.ts';

export interface BillingEvent {
  readonly provider: 'paddle';
  readonly eventId: string;
  readonly type: string;
}

export type WebhookResult =
  | { readonly ok: true; readonly event: BillingEvent }
  | { readonly ok: false; readonly code: 'bad_signature' | 'stale_signature' | 'invalid_body' };

export interface MerchantOfRecord {
  readonly provider: BillingEvent['provider'];
  verify(input: { headers: Headers; body: string; nowSec: number }): Promise<WebhookResult>;
}

/** How far the signed time may be from ours, either way. */
export const SIGNATURE_TOLERANCE_SEC = 5 * 60;

const PaddleBody = z.object({
  event_id: z.string().min(1).max(200),
  event_type: z.string().min(1).max(200),
});

/** `ts=<unix>;h1=<hex>[;h1=<hex>]`. Paddle sends two `h1` while a secret rotates. */
function parsePaddleSignature(header: string): { ts: string; h1: string[] } | null {
  let ts: string | null = null;
  const h1: string[] = [];
  for (const part of header.split(';')) {
    const eq = part.indexOf('=');
    const name = part.slice(0, eq).trim();
    const value = part.slice(eq + 1).trim();
    if (name === 'ts' && /^\d{1,12}$/.test(value)) ts = value;
    else if (name === 'h1' && /^[0-9a-f]{64}$/.test(value)) h1.push(value);
  }
  return ts === null || h1.length === 0 ? null : { ts, h1 };
}

export function paddleMerchant(secret: string): MerchantOfRecord {
  return {
    provider: 'paddle',
    async verify({ headers, body, nowSec }) {
      const signature = parsePaddleSignature(headers.get('paddle-signature') ?? '');
      if (signature === null) return { ok: false, code: 'bad_signature' };
      const expected = await hmacHex(secret, `${signature.ts}:${body}`);
      // Check every candidate, so the time taken does not say which one matched.
      const matched = signature.h1
        .map((candidate) => constantTimeEqual(candidate, expected))
        .reduce((a, b) => a || b, false);
      if (!matched) return { ok: false, code: 'bad_signature' };
      if (Math.abs(nowSec - Number(signature.ts)) > SIGNATURE_TOLERANCE_SEC) {
        return { ok: false, code: 'stale_signature' };
      }
      let json: unknown;
      try {
        json = JSON.parse(body);
      } catch {
        return { ok: false, code: 'invalid_body' };
      }
      const parsed = PaddleBody.safeParse(json);
      if (!parsed.success) return { ok: false, code: 'invalid_body' };
      return {
        ok: true,
        event: { provider: 'paddle', eventId: parsed.data.event_id, type: parsed.data.event_type },
      };
    },
  };
}
