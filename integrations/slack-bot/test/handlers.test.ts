// SPDX-License-Identifier: Apache-2.0
import { afterEach, beforeEach, describe, expect, it } from 'vitest';
import { z } from 'zod';
import { handleCommand } from '../src/handlers/commands.js';
import { handleReview } from '../src/handlers/decisions.js';
import { handleDispatch } from '../src/handlers/dispatch.js';
import { handleAnswerClick, handleAnswerSubmit } from '../src/handlers/questions.js';
import { handleResolve } from '../src/handlers/request.js';
import type { Message } from '../src/slack.js';
import { ALICE, BOB, type Harness, noAck, startHarness } from './support/harness.js';

let h: Harness;
let responseUrl: string;

beforeEach(async () => {
  h = await startHarness();
  responseUrl = `${h.slack.url}/response/r1`;
});

afterEach(async () => {
  for (const secret of h.secrets) {
    expect(h.logs.join('')).not.toContain(secret);
  }
  await h.close();
});

const NEW_CHECK = { classification: 'new', candidates: [], choices: [], default_choice: null };
const DUPLICATE_CHECK = {
  classification: 'active_duplicate',
  candidates: [{ intent_id: 'i1', status: 'active', user_handle: 'bob', summary: 'Add login' }],
  choices: ['merge', 'queue', 'escalate'],
  default_choice: 'queue',
};

const Replies = z.array(
  z.object({
    method: z.literal('response_url'),
    args: z.object({
      response_type: z.string().optional(),
      replace_original: z.boolean(),
      text: z.string(),
      blocks: z.array(z.unknown()),
    }),
  }),
);

function replies() {
  return Replies.parse(h.slack.calls().filter((call) => call.method === 'response_url'));
}

function lastReply() {
  const all = replies();
  const last = all.at(-1);
  if (last === undefined) {
    throw new Error('no reply was sent');
  }
  return last.args;
}

const Blocks = z.array(z.object({ type: z.string(), elements: z.array(z.unknown()).optional() }));
const Buttons = z.array(z.object({ action_id: z.string(), value: z.string() }));

function buttonsOf(blocks: unknown): { action_id: string; value: string }[] {
  return Blocks.parse(blocks).flatMap((block) =>
    block.type === 'actions' ? Buttons.parse(block.elements) : [],
  );
}

function command(text: string, user = ALICE) {
  const acks: (Message | undefined)[] = [];
  return {
    acks,
    run: () =>
      handleCommand(h.deps, { user, requestId: 'req-1', text, responseUrl }, (message) => {
        acks.push(message);
        return Promise.resolve();
      }),
  };
}

function routeProjects() {
  h.coordinator.route('GET', '/v1/projects', {
    status: 200,
    body: { projects: [{ id: 'p1', name: 'web' }] },
  });
}

describe('/zentri link', () => {
  it('links the verified Slack user with the code', async () => {
    h.coordinator.route('POST', '/v1/integrations/slack/links', {
      status: 201,
      body: { user: { id: 'u1', handle: 'alice', role: 'member' }, replaced: false },
    });
    await command('link ZL-ABCD-EFGH-JKMN').run();

    expect(h.coordinator.requests).toEqual([
      {
        method: 'POST',
        path: '/v1/integrations/slack/links',
        authorized: true,
        slackUser: 'T0TEAM0001:U0ALICE001',
        body: { code: 'ZL-ABCD-EFGH-JKMN' },
      },
    ]);
    const reply = lastReply();
    expect(reply).toMatchObject({ response_type: 'ephemeral', replace_original: false });
    expect(reply.text).toContain('Linked. You are @alice (member)');
  });

  it('shows one generic error for an invalid code', async () => {
    h.coordinator.route('POST', '/v1/integrations/slack/links', {
      status: 401,
      body: { error: { code: 'invalid_link_code', message: 'invalid link code' } },
    });
    await command('link ZL-0000-0000-0000').run();

    const reply = lastReply();
    expect(reply.response_type).toBe('ephemeral');
    expect(reply.text).toContain('That link code is not valid');
  });

  it('tells a rate-limited Slack user how long to wait', async () => {
    h.coordinator.route('POST', '/v1/integrations/slack/links', {
      status: 429,
      headers: { 'retry-after': '7' },
      body: { error: { code: 'rate_limited', message: 'too many requests' } },
    });
    await command('link ZL-0000-0000-0000').run();

    expect(lastReply()).toMatchObject({
      response_type: 'ephemeral',
      replace_original: false,
      text: 'Too many requests. Try again in 7 s.',
    });
    const logged = h.logs.find((line) => line.includes('coordinator_rate_limited'));
    expect(logged).toContain('"retry_after_seconds":7');
  });
});

describe('/zentri request', () => {
  it('registers a new request at once, with no resolution', async () => {
    routeProjects();
    h.coordinator.route('POST', '/v1/projects/p1/intents/check', { status: 200, body: NEW_CHECK });
    h.coordinator.route('POST', '/v1/projects/p1/intents', {
      status: 201,
      body: { registered: true, intent: { id: 'i9', status: 'queued' }, check: NEW_CHECK },
    });
    const run = command('request web Add a dark mode toggle');
    await run.run();

    expect(run.acks[0]?.text).toContain('Checking web');
    expect(
      h.coordinator.requests.map((request) => [request.method, request.path, request.body]),
    ).toEqual([
      ['GET', '/v1/projects', undefined],
      ['POST', '/v1/projects/p1/intents/check', { prompt: 'Add a dark mode toggle' }],
      ['POST', '/v1/projects/p1/intents', { prompt: 'Add a dark mode toggle' }],
    ]);
    expect(lastReply().text).toContain('Your request is queued in *web*');
    expect(JSON.stringify(lastReply().blocks)).toContain('Intent i9');
  });

  it('shows the duplicate check, and a click registers with that choice', async () => {
    routeProjects();
    h.coordinator.route('POST', '/v1/projects/p1/intents/check', {
      status: 200,
      body: DUPLICATE_CHECK,
    });
    h.coordinator.route('POST', '/v1/projects/p1/intents', {
      status: 201,
      body: { registered: true, intent: { id: 'i9', status: 'queued' }, check: DUPLICATE_CHECK },
    });
    await command('request web Add login').run();

    const shown = lastReply();
    expect(shown.response_type).toBe('ephemeral');
    expect(shown.text).toContain('duplicates work in progress');
    expect(JSON.stringify(shown.blocks)).toContain('Add login (active, bob)');
    const buttons = buttonsOf(shown.blocks);
    expect(buttons.map((button) => button.action_id)).toEqual([
      'zentri_resolve:merge',
      'zentri_resolve:queue',
      'zentri_resolve:escalate',
    ]);
    expect(h.coordinator.requests.map((request) => request.path)).not.toContain(
      '/v1/projects/p1/intents',
    );
    const key = buttons[1]?.value ?? '';

    await handleResolve(
      h.deps,
      { user: BOB, requestId: 'req-2', responseUrl, key, resolution: 'queue' },
      noAck,
    );
    expect(lastReply().text).toContain('Only the person who sent this request');

    await handleResolve(
      h.deps,
      { user: ALICE, requestId: 'req-3', responseUrl, key, resolution: 'queue' },
      noAck,
    );
    const registered = h.coordinator.requests.filter(
      (request) => request.path === '/v1/projects/p1/intents',
    );
    expect(registered.map((request) => [request.slackUser, request.body])).toEqual([
      ['T0TEAM0001:U0ALICE001', { prompt: 'Add login', resolution: 'queue' }],
    ]);
    expect(lastReply()).toMatchObject({ replace_original: true });
    expect(lastReply().text).toContain('Your request is queued in *web*');

    await handleResolve(
      h.deps,
      { user: ALICE, requestId: 'req-4', responseUrl, key, resolution: 'queue' },
      noAck,
    );
    expect(lastReply().text).toContain('This request expired');
  });

  it('tells an unlinked user how to link', async () => {
    h.coordinator.route('GET', '/v1/projects', {
      status: 403,
      body: { code: 'slack_user_not_linked', message: 'not linked' },
    });
    await command('request web Add login').run();

    const reply = lastReply();
    expect(reply.response_type).toBe('ephemeral');
    expect(reply.text).toContain('not linked to Zentri yet');
    expect(reply.text).toContain('zt slack link');
  });
});

describe('decisions', () => {
  it('shows a refused review as an ephemeral error and calls nothing else', async () => {
    h.coordinator.route('POST', '/v1/decisions/d1/review', {
      status: 403,
      body: { error: { code: 'forbidden', message: 'only a project lead can review' } },
    });
    await handleReview(
      h.deps,
      { user: ALICE, requestId: 'req-1', decisionId: 'd1', verdict: 'approved', responseUrl },
      noAck,
    );

    expect(h.coordinator.requests.map((request) => [request.path, request.body])).toEqual([
      ['/v1/decisions/d1/review', { verdict: 'approved' }],
    ]);
    expect(h.slack.calls().map((call) => call.method)).toEqual(['response_url']);
    expect(lastReply()).toMatchObject({ response_type: 'ephemeral', replace_original: false });
    expect(lastReply().text).toContain('only a project lead can review');
  });

  it('replaces the buttons with the outcome after a review', async () => {
    h.coordinator.route('POST', '/v1/decisions/d1/review', {
      status: 200,
      body: {
        id: 'd1',
        title: 'Use Postgres',
        status: 'approved',
        review: { verdict: 'approved' },
      },
    });
    await handleReview(
      h.deps,
      { user: ALICE, requestId: 'req-1', decisionId: 'd1', verdict: 'approved', responseUrl },
      noAck,
    );

    expect(lastReply()).toMatchObject({
      replace_original: true,
      text: 'Decision approved: Use Postgres',
    });
    expect(buttonsOf(lastReply().blocks)).toEqual([]);
  });
});

describe('dispatch', () => {
  const dispatch = () =>
    handleDispatch(h.deps, { user: ALICE, requestId: 'req-1', intentId: 'i1', responseUrl }, noAck);

  it('dispatches as the person who pressed, and replaces the button', async () => {
    h.coordinator.route('POST', '/v1/intents/i1/dispatch', {
      status: 200,
      body: { intent_id: 'i1', dispatch: 'approved', agent: 'claude', provider_name: 'team' },
    });
    await dispatch();

    expect(h.coordinator.requests.map((request) => [request.path, request.body])).toEqual([
      ['/v1/intents/i1/dispatch', { agent: 'claude' }],
    ]);
    expect(lastReply()).toMatchObject({
      replace_original: true,
      text: 'Dispatched intent i1 to a runner with claude.',
    });
    expect(buttonsOf(lastReply().blocks)).toEqual([]);
  });

  it.each([
    [403, 'forbidden', 'Only a lead, or the engineer who owns it'],
    [409, 'already_dispatched', 'already dispatched'],
    [409, 'intent_not_queued', 'no longer queued'],
    [409, 'no_provider', 'zt runner settings'],
    [409, 'no_prompt', 'holds no prompt'],
    [409, 'run_cap', 'cap of runner runs'],
    [403, 'slack_user_not_linked', 'not linked'],
  ])('shows a %i %s refusal as an ephemeral reply', async (status, code, says) => {
    h.coordinator.route('POST', '/v1/intents/i1/dispatch', {
      status,
      body: { error: { code, message: 'the server says no' } },
    });
    await dispatch();

    expect(h.slack.calls().map((call) => call.method)).toEqual(['response_url']);
    expect(lastReply()).toMatchObject({ response_type: 'ephemeral', replace_original: false });
    expect(lastReply().text).toContain(says);
  });
});

describe('questions', () => {
  const message = { channel: 'D0ALICE001', ts: '1700000000.000100' };

  it('opens the answer modal, answers, and replaces the buttons', async () => {
    await handleAnswerClick(
      h.deps,
      {
        user: ALICE,
        requestId: 'req-1',
        questionId: 'q1',
        triggerId: 'trigger-1',
        question: 'Which port?',
        message,
      },
      noAck,
    );
    const opened = h.slack.calls().find((call) => call.method === 'views.open');
    expect(opened?.authorized).toBe(true);
    expect(opened?.args).toMatchObject({
      trigger_id: 'trigger-1',
      view: { callback_id: 'zentri_answer_view', blocks: [{ text: { text: 'Which port?' } }, {}] },
    });

    h.coordinator.route('POST', '/v1/questions/q1/answer', {
      status: 200,
      body: { id: 'q1', text: 'Which port?', status: 'answered', answer: { text: '8080' } },
    });
    const viewAcks: (string | undefined)[] = [];
    await handleAnswerSubmit(
      h.deps,
      { user: ALICE, requestId: 'req-2', questionId: 'q1', message, text: ' 8080 ' },
      (error) => {
        viewAcks.push(error);
        return Promise.resolve();
      },
    );

    expect(viewAcks).toEqual([undefined]);
    expect(h.coordinator.requests.at(-1)).toMatchObject({
      path: '/v1/questions/q1/answer',
      slackUser: 'T0TEAM0001:U0ALICE001',
      body: { text: '8080' },
    });
    const updated = h.slack.calls().find((call) => call.method === 'chat.update');
    expect(updated?.args).toMatchObject({ channel: message.channel, ts: message.ts });
    expect(JSON.stringify(updated?.args['blocks'])).toContain('Your answer: 8080');
  });

  it('keeps the modal open with the reason when the answer is refused', async () => {
    h.coordinator.route('POST', '/v1/questions/q1/answer', {
      status: 409,
      body: { error: { code: 'question_closed', message: 'question is not open' } },
    });
    const viewAcks: (string | undefined)[] = [];
    await handleAnswerSubmit(
      h.deps,
      { user: ALICE, requestId: 'req-1', questionId: 'q1', message, text: '8080' },
      (error) => {
        viewAcks.push(error);
        return Promise.resolve();
      },
    );

    expect(viewAcks).toEqual(['This question is already closed.']);
    expect(h.slack.calls()).toEqual([]);
  });

  it.each([
    ['no Retry-After', {}, 1],
    ['an HTTP-date Retry-After', { 'retry-after': 'Wed, 21 Oct 2026 07:28:00 GMT' }, 1],
    ['a huge Retry-After', { 'retry-after': '999999' }, 3600],
  ])('keeps the modal open with a wait when rate limited with %s', async (_, headers, seconds) => {
    h.coordinator.route('POST', '/v1/questions/q1/answer', {
      status: 429,
      headers,
      body: { error: { code: 'rate_limited', message: 'too many requests' } },
    });
    const viewAcks: (string | undefined)[] = [];
    await handleAnswerSubmit(
      h.deps,
      { user: ALICE, requestId: 'req-1', questionId: 'q1', message, text: '8080' },
      (error) => {
        viewAcks.push(error);
        return Promise.resolve();
      },
    );

    expect(viewAcks).toEqual([`Too many requests. Try again in ${String(seconds)} s.`]);
    expect(h.slack.calls()).toEqual([]);
  });
});
