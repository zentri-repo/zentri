// SPDX-License-Identifier: Apache-2.0
// ADR-0013 section 13: the Paddle webhook records each signed event once and trusts nothing else.
import { env } from 'cloudflare:workers';
import { describe, expect, it } from 'vitest';
import { harness, paddleSignature, type Harness } from './harness.ts';

const WEBHOOK_URL = 'https://accounts.example.com/webhooks/paddle';

function eventBody(eventId: string, type = 'transaction.completed'): string {
  return JSON.stringify({
    event_id: eventId,
    event_type: type,
    occurred_at: '2027-01-15T08:00:00Z',
    data: { id: 'txn_01', customer: { email: 'buyer@example.com' } },
  });
}

/** What Paddle's servers send: no Origin, no cookie, no CSRF token. */
function deliver(h: Harness, body: string, signature: string | null): Promise<Response> {
  const headers = new Headers({ 'content-type': 'application/json' });
  if (signature !== null) headers.set('paddle-signature', signature);
  return h.request(new Request(WEBHOOK_URL, { method: 'POST', headers, body }));
}

async function events(): Promise<Record<string, unknown>[]> {
  const { results } = await env.DB.prepare(
    'SELECT provider, event_id, type, received_at FROM billing_events ORDER BY event_id',
  ).all();
  return results;
}

describe('signed events', () => {
  it('records a correctly signed event sent with no Origin, and answers 200', async () => {
    const h = harness();
    const body = eventBody('evt_01');
    const response = await deliver(
      h,
      body,
      await paddleSignature(h.paddleSecret, h.clock.now, body),
    );

    expect(response.status).toBe(200);
    expect(await events()).toEqual([
      {
        provider: 'paddle',
        event_id: 'evt_01',
        type: 'transaction.completed',
        received_at: h.clock.now,
      },
    ]);
    const logged = h.logs.filter((l) => l.event === 'webhook');
    expect(logged.map((l) => [l.outcome, l.code])).toEqual([['ok', undefined]]);
  });

  it('accepts either signature while Paddle rotates the secret', async () => {
    const h = harness();
    const body = eventBody('evt_02');
    const right = await paddleSignature(h.paddleSecret, h.clock.now, body);
    const wrong = await paddleSignature('pdl_ntfset_old', h.clock.now, body);
    const both = `${wrong};${right.split(';')[1] ?? ''}`;

    expect((await deliver(h, body, both)).status).toBe(200);
    expect(await events()).toHaveLength(1);
  });

  it('records a retried event once and answers 200 both times', async () => {
    const h = harness();
    const body = eventBody('evt_03');
    const first = await deliver(h, body, await paddleSignature(h.paddleSecret, h.clock.now, body));
    h.clock.now += 60;
    const retry = await deliver(h, body, await paddleSignature(h.paddleSecret, h.clock.now, body));

    expect([first.status, retry.status]).toEqual([200, 200]);
    expect(await events()).toEqual([
      {
        provider: 'paddle',
        event_id: 'evt_03',
        type: 'transaction.completed',
        received_at: h.clock.now - 60,
      },
    ]);
    expect(h.logs.filter((l) => l.event === 'webhook').map((l) => l.code)).toEqual([
      undefined,
      'duplicate',
    ]);
  });
});

describe('refused events', () => {
  it('refuses a missing, malformed, wrong-secret, or tampered signature, and records nothing', async () => {
    const h = harness();
    const body = eventBody('evt_04');
    const good = await paddleSignature(h.paddleSecret, h.clock.now, body);
    const attempts: [string, string | null][] = [
      [body, null],
      [body, 'h1=deadbeef'],
      [body, `ts=${String(h.clock.now)}`],
      [body, await paddleSignature('pdl_ntfset_guess', h.clock.now, body)],
      [eventBody('evt_05'), good],
      [body, good.replace(`ts=${String(h.clock.now)}`, `ts=${String(h.clock.now + 1)}`)],
    ];

    for (const [sent, signature] of attempts) {
      expect((await deliver(h, sent, signature)).status).toBe(400);
    }
    expect(await events()).toEqual([]);
    expect(new Set(h.logs.filter((l) => l.event === 'webhook').map((l) => l.code))).toEqual(
      new Set(['bad_signature']),
    );
  });

  it('refuses a signature more than 5 minutes from now, either way', async () => {
    const h = harness();
    const body = eventBody('evt_06');
    const now = h.clock.now;

    for (const ts of [now - 301, now + 301]) {
      expect((await deliver(h, body, await paddleSignature(h.paddleSecret, ts, body))).status).toBe(
        400,
      );
    }
    expect(await events()).toEqual([]);
    expect(h.logs.filter((l) => l.event === 'webhook').map((l) => l.code)).toEqual([
      'stale_signature',
      'stale_signature',
    ]);

    const edge = await deliver(h, body, await paddleSignature(h.paddleSecret, now - 300, body));
    expect(edge.status).toBe(200);
  });

  it('refuses a signed body that is not a Paddle event', async () => {
    const h = harness();
    for (const body of ['not json', JSON.stringify({ event_type: 'x' }), '[]']) {
      const signature = await paddleSignature(h.paddleSecret, h.clock.now, body);
      expect((await deliver(h, body, signature)).status).toBe(400);
    }
    expect(await events()).toEqual([]);
    expect(new Set(h.logs.filter((l) => l.event === 'webhook').map((l) => l.code))).toEqual(
      new Set(['invalid_body']),
    );
  });

  it('refuses a body over 256 KiB before checking it', async () => {
    const h = harness();
    const body = JSON.stringify({
      event_id: 'evt_07',
      event_type: 'x',
      pad: 'a'.repeat(256 * 1024),
    });
    const signature = await paddleSignature(h.paddleSecret, h.clock.now, body);

    expect((await deliver(h, body, signature)).status).toBe(413);
    expect(await events()).toEqual([]);
  });

  it('answers 404 when no webhook secret is configured', async () => {
    const h = harness({ merchant: false });
    const body = eventBody('evt_08');
    const signature = await paddleSignature(h.paddleSecret, h.clock.now, body);

    expect((await deliver(h, body, signature)).status).toBe(404);
    expect(await events()).toEqual([]);
  });

  it('keeps the buyer email in the body out of the logs', async () => {
    const h = harness();
    const body = eventBody('evt_09');
    await deliver(h, body, await paddleSignature(h.paddleSecret, h.clock.now, body));
    await deliver(h, body, 'ts=1;h1=00');

    const logged = JSON.stringify(h.logs);
    expect(logged).not.toContain('buyer@example.com');
    expect(logged).not.toContain(h.paddleSecret);
  });
});
