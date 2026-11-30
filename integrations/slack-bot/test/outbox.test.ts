// SPDX-License-Identifier: Apache-2.0
import { afterEach, beforeEach, describe, expect, it } from 'vitest';
import { runOutbox, type OutboxOptions } from '../src/outbox.js';
import { ALICE, type Harness, startHarness, TEAM } from './support/harness.js';

let h: Harness;

beforeEach(async () => {
  h = await startHarness();
});

afterEach(async () => {
  for (const secret of h.secrets) {
    expect(h.logs.join('')).not.toContain(secret);
  }
  await h.close();
});

function delivery(id: string, overrides: Record<string, unknown> = {}) {
  return {
    id,
    lease_id: `lease-${id}`,
    attempt: 1,
    team_id: TEAM,
    slack_user_id: ALICE.userId,
    kind: 'question_asked',
    text: 'Agent asks: Which port?',
    payload: { question_id: `q-${id}`, question: 'Which port?', by: 'agent-7' },
    created_at: '2026-11-29T10:00:00Z',
    ...overrides,
  };
}

function leaseOnce(deliveries: unknown[]) {
  let served = false;
  h.coordinator.route('POST', '/v1/integrations/slack/deliveries/lease', () => {
    const batch = served ? [] : deliveries;
    served = true;
    return { status: 200, body: { deliveries: batch } };
  });
  for (const item of deliveries) {
    if (typeof item === 'object' && item !== null && 'id' in item && typeof item.id === 'string') {
      h.coordinator.route('POST', `/v1/integrations/slack/deliveries/${item.id}/ack`, {
        status: 200,
        body: { status: 'pending' },
      });
    }
  }
}

async function runOnce(overrides: Partial<OutboxOptions> = {}): Promise<number[]> {
  const stop = new AbortController();
  const sleeps: number[] = [];
  await runOutbox(
    {
      coordinator: h.deps.coordinator,
      slack: h.deps.slack,
      log: h.deps.log,
      teamId: TEAM,
      intervalMs: 2000,
      sleep: (ms) => {
        sleeps.push(ms);
        stop.abort();
        return Promise.resolve();
      },
      ...overrides,
    },
    stop.signal,
  );
  return sleeps;
}

function acks() {
  return h.coordinator.requests
    .filter((request) => request.path.endsWith('/ack'))
    .map((request) => [request.path.split('/').at(-2), request.body]);
}

describe('outbox', () => {
  it('posts a question to the linked user and acks it delivered', async () => {
    leaseOnce([delivery('d1')]);
    const sleeps = await runOnce();

    const lease = h.coordinator.requests[0];
    expect(lease).toMatchObject({ body: { max: 10, lease_seconds: 60 }, slackUser: undefined });
    const posted = h.slack.calls().filter((call) => call.method === 'chat.postMessage');
    expect(posted).toHaveLength(1);
    expect(posted[0]?.args).toMatchObject({ channel: ALICE.userId, unfurl_links: 'false' });
    expect(JSON.stringify(posted[0]?.args['blocks'])).toContain('"action_id":"zentri_answer"');
    expect(acks()).toEqual([['d1', { lease_id: 'lease-d1', outcome: 'delivered' }]]);
    expect(sleeps).toEqual([2000]);
  });

  it('acks retry with Retry-After on a 429 and holds the rest of the batch', async () => {
    leaseOnce([delivery('d1'), delivery('d2')]);
    h.slack.fail({ method: 'chat.postMessage', status: 429, retry_after: 7, error: 'ratelimited' });
    const sleeps = await runOnce();

    expect(h.slack.calls().filter((call) => call.method === 'chat.postMessage')).toHaveLength(1);
    const retry = { outcome: 'retry', error_type: 'slack_rate_limited', retry_after_seconds: 7 };
    expect(acks()).toEqual([
      ['d1', { lease_id: 'lease-d1', ...retry }],
      ['d2', { lease_id: 'lease-d2', ...retry }],
    ]);
    expect(sleeps).toEqual([7000]);
  });

  it('acks failed on a permanent Slack error', async () => {
    leaseOnce([delivery('d1')]);
    h.slack.fail({ method: 'chat.postMessage', status: 200, error: 'channel_not_found' });
    await runOnce();

    expect(acks()).toEqual([
      ['d1', { lease_id: 'lease-d1', outcome: 'failed', error_type: 'slack_rejected' }],
    ]);
  });

  it('acks retry when Slack is unavailable', async () => {
    leaseOnce([delivery('d1')]);
    h.slack.fail({ method: 'chat.postMessage', status: 503, error: 'service_unavailable' });
    await runOnce();

    expect(acks()).toEqual([
      ['d1', { lease_id: 'lease-d1', outcome: 'retry', error_type: 'slack_unavailable' }],
    ]);
  });

  it('never posts a delivery for another workspace or one it cannot read', async () => {
    leaseOnce([
      delivery('d1', { team_id: 'T0OTHER001' }),
      delivery('d2', { slack_user_id: '<!channel>' }),
    ]);
    await runOnce();

    expect(h.slack.calls()).toEqual([]);
    expect(acks()).toEqual([
      ['d1', { lease_id: 'lease-d1', outcome: 'failed', error_type: 'slack_rejected' }],
      ['d2', { lease_id: 'lease-d2', outcome: 'failed', error_type: 'slack_rejected' }],
    ]);
  });

  it('backs off while the coordinator is down', async () => {
    h.coordinator.route('POST', '/v1/integrations/slack/deliveries/lease', {
      status: 503,
      body: { error: { code: 'unavailable', message: 'down' } },
    });
    const stop = new AbortController();
    const sleeps: number[] = [];
    await runOutbox(
      {
        coordinator: h.deps.coordinator,
        slack: h.deps.slack,
        log: h.deps.log,
        teamId: TEAM,
        intervalMs: 2000,
        maxBackoffMs: 30_000,
        sleep: (ms) => {
          sleeps.push(ms);
          if (sleeps.length === 3) {
            void h.coordinator.close();
          }
          if (sleeps.length === 6) {
            stop.abort();
          }
          return Promise.resolve();
        },
      },
      stop.signal,
    );

    expect(sleeps).toEqual([4000, 8000, 16_000, 30_000, 30_000, 30_000]);
    expect(h.slack.calls()).toEqual([]);
  });
});
