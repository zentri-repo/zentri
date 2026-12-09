// SPDX-License-Identifier: Apache-2.0
import type { App } from '@slack/bolt';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { z } from 'zod';
import { createApp } from '../src/app.js';
import { actionBody, commandBody, send, shortcutBody, viewBody } from '../src/fake/send.js';
import { HttpReceiver } from '../src/receiver.js';
import { questionMessage } from '../src/render.js';
import { RequestVerifier } from '../src/verify.js';
import { ALICE, type Harness, randomSecret, startHarness, TEAM } from './support/harness.js';

let h: Harness;
let app: App;
let bot: string;
let secret: string;
// One frozen clock for the signer and the verifier, so the 300 s window's
// edges are exact however long the earlier requests took.
let clock: () => number;

const Address = z.object({ port: z.number() });

beforeEach(async () => {
  h = await startHarness();
  secret = randomSecret();
  const frozen = Date.now();
  clock = () => frozen;
  const receiver = new HttpReceiver({
    verifier: new RequestVerifier({ secret, now: () => clock() }),
    teamId: TEAM,
    port: 0,
    host: '127.0.0.1',
    log: h.deps.log,
    ackTimeoutMs: 1000,
  });
  app = createApp({
    config: {
      botToken: h.botToken,
      botId: 'B0BOT00001',
      botUserId: 'U0BOT00001',
      teamId: TEAM,
      slackApiUrl: `${h.slack.url}/api/`,
    },
    deps: h.deps,
    receiver,
  });
  const address = Address.parse(await app.start());
  bot = `http://127.0.0.1:${String(address.port)}/slack/events`;
});

afterEach(async () => {
  await app.stop();
  for (const value of [...h.secrets, secret]) {
    expect(h.logs.join('')).not.toContain(value);
  }
  await h.close();
});

const actor = (user = ALICE.userId, team = TEAM) => ({
  team,
  user,
  responseUrl: `${h.slack.url}/response/${crypto.randomUUID()}`,
});

async function post(body: string, options: { forge?: boolean; skewSeconds?: number } = {}) {
  const [result] = await send({ bot, secret, body, now: clock, ...options });
  if (result === undefined) {
    throw new Error('no response');
  }
  return result;
}

const Reply = z.object({
  method: z.literal('response_url'),
  args: z.object({ replace_original: z.boolean(), text: z.string(), blocks: z.array(z.unknown()) }),
});

async function nextReply(count: number) {
  return vi.waitFor(
    () => {
      const replies = h.slack.calls().filter((call) => call.method === 'response_url');
      const reply = replies[count - 1];
      if (reply === undefined) {
        throw new Error(`waiting for reply ${String(count)}`);
      }
      return Reply.parse(reply).args;
    },
    { timeout: 3000, interval: 20 },
  );
}

const DUPLICATE_CHECK = {
  classification: 'active_duplicate',
  candidates: [{ intent_id: 'i1', status: 'active', user_handle: 'bob', summary: 'Add login' }],
  choices: ['merge', 'queue'],
  default_choice: 'queue',
};

describe('HTTP receiver end to end', () => {
  it('answers a signed /zentri help within the ack', async () => {
    const result = await post(commandBody({ ...actor(), text: 'help' }));
    expect(result.status).toBe(200);
    expect(JSON.parse(result.body)).toMatchObject({ response_type: 'ephemeral' });
    expect(result.body).toContain('/zentri link');
  });

  it('refuses forged, stale, future, replayed, and foreign requests with a bare 401', async () => {
    const body = commandBody({ ...actor(), text: 'unlink' });
    const results = [
      await post(body, { forge: true }),
      await post(body, { skewSeconds: -301 }),
      await post(body, { skewSeconds: 301 }),
      ...(await send({ bot, secret, body, replay: true, now: clock })).slice(1),
      await post(commandBody({ ...actor(ALICE.userId, 'T0OTHER001'), text: 'unlink' })),
    ];
    expect(results.map((result) => [result.status, result.body])).toEqual(
      Array.from({ length: 5 }, () => [401, '']),
    );
    expect(h.coordinator.requests.filter((request) => request.method === 'DELETE')).toHaveLength(1);
    const reasons = h.logs.map(
      (line) => z.object({ reason: z.string().optional() }).parse(JSON.parse(line)).reason,
    );
    expect(reasons).toEqual(
      expect.arrayContaining(['bad_signature', 'stale', 'future', 'replayed', 'wrong_team']),
    );
  });

  it('runs a duplicate request and the follow-up click over signed HTTP', async () => {
    h.coordinator.route('GET', '/v1/projects', {
      status: 200,
      body: { projects: [{ id: 'p1', name: 'web' }] },
    });
    h.coordinator.route('POST', '/v1/projects/p1/intents/check', {
      status: 200,
      body: DUPLICATE_CHECK,
    });
    h.coordinator.route('POST', '/v1/projects/p1/intents', {
      status: 201,
      body: { registered: true, intent: { id: 'i9', status: 'queued' }, check: DUPLICATE_CHECK },
    });

    const who = actor();
    const ack = await post(commandBody({ ...who, text: 'request web Add login' }));
    expect(ack.status).toBe(200);
    expect(ack.body).toContain('Checking web');

    const choices = await nextReply(1);
    const key = /"value":"([A-Za-z0-9_-]+)"/.exec(JSON.stringify(choices.blocks))?.[1] ?? '';
    expect(key).not.toBe('');

    const click = await post(actionBody({ ...who, actionId: 'zentri_resolve:queue', value: key }));
    expect([click.status, click.body]).toEqual([200, '']);

    const outcome = await nextReply(2);
    expect(outcome).toMatchObject({ replace_original: true });
    expect(outcome.text).toContain('queued');
    expect(h.coordinator.requests.at(-1)).toMatchObject({
      path: '/v1/projects/p1/intents',
      slackUser: `${TEAM}:${ALICE.userId}`,
      body: { prompt: 'Add login', resolution: 'queue' },
    });
  });

  it('opens the answer modal and submits the answer over signed HTTP', async () => {
    const question = questionMessage({
      questionId: 'q1',
      question: 'Which port & host?',
      by: 'agent-7',
      kind: 'asked',
    });
    const click = await post(
      actionBody({ ...actor(), actionId: 'zentri_answer', value: 'q1', blocks: question.blocks }),
    );
    expect(click.status).toBe(200);
    const opened = await vi.waitFor(() => {
      const call = h.slack.calls().find((candidate) => candidate.method === 'views.open');
      if (call === undefined) {
        throw new Error('waiting for views.open');
      }
      return z
        .object({ view: z.object({ private_metadata: z.string(), blocks: z.array(z.unknown()) }) })
        .parse(call.args);
    });
    expect(opened.view.blocks[0]).toMatchObject({ text: { text: 'Which port &amp; host?' } });

    h.coordinator.route('POST', '/v1/questions/q1/answer', {
      status: 409,
      body: { error: { code: 'question_closed', message: 'question is not open' } },
    });
    const refused = await post(
      viewBody({
        team: TEAM,
        user: ALICE.userId,
        metadata: opened.view.private_metadata,
        value: 'x',
      }),
    );
    expect(refused.status).toBe(200);
    expect(JSON.parse(refused.body)).toEqual({
      response_action: 'errors',
      errors: { answer: 'This question is already closed.' },
    });

    h.coordinator.route('POST', '/v1/questions/q1/answer', {
      status: 200,
      body: { id: 'q1', text: 'Which port & host?', status: 'answered', answer: { text: '8080' } },
    });
    const submitted = await post(
      viewBody({
        team: TEAM,
        user: ALICE.userId,
        metadata: opened.view.private_metadata,
        value: '8080',
      }),
    );
    expect([submitted.status, submitted.body]).toEqual([200, '']);
    await vi.waitFor(() => {
      expect(h.slack.calls().map((call) => call.method)).toContain('chat.update');
    });
  });

  it('adds a message to the knowledge base from the shortcut over signed HTTP', async () => {
    h.coordinator.route('GET', '/v1/projects', {
      status: 200,
      body: { projects: [{ id: 'p1', name: 'web' }] },
    });
    const who = actor();
    const shortcut = await post(
      shortcutBody({ ...who, text: 'Deploys freeze on Fridays.\nAsk <@U0LEAD0001> first.' }),
    );
    expect([shortcut.status, shortcut.body]).toEqual([200, '']);
    const opened = await vi.waitFor(() => {
      const call = h.slack.calls().find((candidate) => candidate.method === 'views.open');
      if (call === undefined) {
        throw new Error('waiting for views.open');
      }
      return z
        .object({ view: z.object({ callback_id: z.string(), private_metadata: z.string() }) })
        .parse(call.args);
    });
    expect(opened.view.callback_id).toBe('zentri_context_view');

    h.coordinator.route('GET', '/v1/me', {
      status: 200,
      body: { token_id: 't1', kind: 'integration', org_id: 'o1', handle: 'alice', scopes: [] },
    });
    h.coordinator.route('POST', '/v1/projects/p1/context', {
      status: 201,
      body: { id: 'd1', title: 'Deploy freeze', redacted: false, author: { handle: 'alice' } },
    });
    const values = {
      project: { project: { type: 'static_select', selected_option: { value: 'p1' } } },
      title: { title: { type: 'plain_text_input', value: ' ' } },
    };
    const blank = await post(
      viewBody({
        team: TEAM,
        user: ALICE.userId,
        callbackId: 'zentri_context_view',
        metadata: opened.view.private_metadata,
        values,
      }),
    );
    expect(JSON.parse(blank.body)).toEqual({
      response_action: 'errors',
      errors: { title: 'Write a title first.' },
    });

    const submitted = await post(
      viewBody({
        team: TEAM,
        user: ALICE.userId,
        callbackId: 'zentri_context_view',
        metadata: opened.view.private_metadata,
        values: {
          ...values,
          title: { title: { type: 'plain_text_input', value: 'Deploy freeze' } },
        },
      }),
    );
    expect([submitted.status, submitted.body]).toEqual([200, '']);
    const reply = await nextReply(1);
    expect(reply.text).toBe('Added *Deploy freeze* to the knowledge base of *web*.');
    expect(h.coordinator.requests.at(-1)).toMatchObject({
      path: '/v1/projects/p1/context',
      slackUser: `${TEAM}:${ALICE.userId}`,
      body: {
        title: 'Deploy freeze',
        body: 'Added from Slack by @alice.\n\nDeploys freeze on Fridays.\nAsk @someone first.',
      },
    });
    expect(h.logs.join('')).not.toContain('Fridays');
  });

  it('answers 404 for a request no listener acknowledges', async () => {
    const result = await post(actionBody({ ...actor(), actionId: 'unknown_action', value: 'x' }));
    expect(result.status).toBe(404);
  });
});
