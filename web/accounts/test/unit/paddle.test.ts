// SPDX-License-Identifier: Apache-2.0
// The Paddle-Signature check of ADR-0013 section 13.
import { describe, expect, it } from 'vitest';
import { hmacHex } from '../../src/crypto.ts';
import { paddleMerchant } from '../../src/merchant.ts';

const SECRET = 'pdl_ntfset_unit';
const NOW = 1_800_000_000;
const BODY = JSON.stringify({ event_id: 'evt_1', event_type: 'transaction.completed' });

async function h1(ts: number, body = BODY, secret = SECRET): Promise<string> {
  return hmacHex(secret, `${String(ts)}:${body}`);
}

function verify(header: string, body = BODY, nowSec = NOW) {
  return paddleMerchant(SECRET).verify({
    headers: new Headers({ 'paddle-signature': header }),
    body,
    nowSec,
  });
}

describe('Paddle signature', () => {
  it('accepts an HMAC-SHA256 of "<ts>:<body>" and returns the event', async () => {
    expect(await verify(`ts=${String(NOW)};h1=${await h1(NOW)}`)).toEqual({
      ok: true,
      event: { provider: 'paddle', eventId: 'evt_1', type: 'transaction.completed' },
    });
  });

  it('accepts a header with spaces and any one matching h1 of several', async () => {
    const header = ` ts=${String(NOW)} ; h1=${await h1(NOW, BODY, 'old')} ; h1=${await h1(NOW)} `;
    expect((await verify(header)).ok).toBe(true);
  });

  it('allows 300 seconds of drift either way and no more', async () => {
    const at = async (ts: number) => verify(`ts=${String(ts)};h1=${await h1(ts)}`);

    expect((await at(NOW - 300)).ok).toBe(true);
    expect((await at(NOW + 300)).ok).toBe(true);
    expect(await at(NOW - 301)).toEqual({ ok: false, code: 'stale_signature' });
    expect(await at(NOW + 301)).toEqual({ ok: false, code: 'stale_signature' });
  });

  it('refuses a header it cannot parse or an HMAC that does not match', async () => {
    const good = await h1(NOW);
    for (const header of [
      '',
      `h1=${good}`,
      `ts=${String(NOW)}`,
      `ts=abc;h1=${good}`,
      `ts=${String(NOW)};h1=${good.toUpperCase()}`,
      `ts=${String(NOW)};h1=${await h1(NOW, `${BODY} `)}`,
    ]) {
      expect(await verify(header)).toEqual({ ok: false, code: 'bad_signature' });
    }
  });
});
