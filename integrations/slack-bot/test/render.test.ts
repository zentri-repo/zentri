// SPDX-License-Identifier: Apache-2.0
import { readFileSync } from 'node:fs';
import { describe, expect, it } from 'vitest';
import { RESOLUTIONS, type IntentCheck } from '../src/coordinator.js';
import { renderDelivery } from '../src/outbox.js';
import {
  ACTION,
  answerModal,
  CONTEXT_SHORTCUT,
  choicesMessage,
  decisionMessage,
  LIMITS,
  noticeMessage,
  questionMessage,
  questionTextOf,
  truncate,
} from '../src/render.js';
import type { Message } from '../src/slack.js';

const HOSTILE = 'Hi <@U0ADMIN> and <!channel>, see <https://evil.example|docs> & <#C1>';

function texts(message: Message): string[] {
  const out: string[] = [message.text];
  for (const block of message.blocks) {
    if (block.type === 'section' && block.text !== undefined) {
      out.push(block.text.text);
    }
    if (block.type === 'context') {
      for (const element of block.elements) {
        if ('text' in element) {
          out.push(element.text);
        }
      }
    }
    if (block.type === 'actions') {
      for (const element of block.elements) {
        if (element.type === 'button') {
          out.push(element.text.text);
        }
      }
    }
  }
  return out;
}

function buttons(message: Message) {
  return message.blocks.flatMap((block) =>
    block.type === 'actions' ? block.elements.filter((element) => element.type === 'button') : [],
  );
}

const check = (overrides: Partial<IntentCheck> = {}): IntentCheck => ({
  classification: 'active_duplicate',
  candidates: [],
  choices: ['merge', 'queue', 'escalate'],
  default_choice: 'queue',
  ...overrides,
});

describe('render', () => {
  it('disarms mentions and links in agent text', () => {
    const message = questionMessage({
      questionId: 'q1',
      question: HOSTILE,
      by: '<!here> agent',
      kind: 'asked',
    });
    for (const text of texts(message)) {
      expect(text).not.toMatch(/[<>]/);
    }
    expect(texts(message).join('\n')).toContain('&lt;@U0ADMIN&gt;');
    const sections = message.blocks.filter((block) => block.type === 'section');
    expect(sections[1]).toMatchObject({ text: { type: 'plain_text' } });
  });

  it('disarms mentions in candidate summaries, handles, and the prompt', () => {
    const message = choicesMessage({
      projectName: 'web<!here>',
      prompt: HOSTILE,
      pendingKey: 'k',
      check: check({
        candidates: [
          { intent_id: 'i1', status: 'active', user_handle: '<@U0X>', summary: HOSTILE },
        ],
      }),
    });
    for (const text of texts(message)) {
      expect(text).not.toMatch(/[<>]/);
    }
  });

  it('cuts long agent text to the section limit without a broken entity', () => {
    const message = questionMessage({
      questionId: 'q1',
      question: '&'.repeat(LIMITS.text),
      by: undefined,
      kind: 'asked',
    });
    for (const text of texts(message)) {
      expect(text.length).toBeLessThanOrEqual(LIMITS.text);
    }
    const question = texts(message)[2] ?? '';
    expect(question.endsWith('&amp;…')).toBe(true);
    expect(truncate('ab😀', 3)).toBe('ab…');
    expect(truncate('abc', 3)).toBe('abc');
  });

  it('keeps buttons inside Slack limits and makes the default choice primary', () => {
    const pendingKey = 'x'.repeat(24);
    const message = choicesMessage({
      projectName: 'web',
      prompt: 'p'.repeat(10_000),
      pendingKey,
      check: check({
        choices: [...RESOLUTIONS],
        candidates: Array.from({ length: 9 }, (_, index) => ({
          intent_id: `i${String(index)}`,
          status: 'active',
          summary: 's'.repeat(5000),
        })),
      }),
    });
    expect(message.blocks.length).toBeLessThanOrEqual(50);
    const sections = message.blocks.filter((block) => block.type === 'section');
    expect(sections).toHaveLength(2 + LIMITS.candidates);
    const shown = buttons(message);
    expect(shown).toHaveLength(RESOLUTIONS.length);
    for (const button of shown) {
      expect(button.text.text.length).toBeLessThanOrEqual(LIMITS.buttonText);
      expect(button.value?.length ?? 0).toBeLessThanOrEqual(LIMITS.buttonValue);
      expect(button.action_id?.length ?? 0).toBeLessThanOrEqual(LIMITS.actionId);
      expect(button.value).toBe(pendingKey);
    }
    expect(shown.filter((button) => button.style === 'primary')).toHaveLength(1);
    expect(shown.find((button) => button.style === 'primary')?.action_id).toBe(
      'zentri_resolve:queue',
    );
  });

  it('shows no buttons when the coordinator allows no choice', () => {
    const message = choicesMessage({
      projectName: 'web',
      prompt: 'p',
      pendingKey: 'k',
      check: check({ choices: [], default_choice: null }),
    });
    expect(buttons(message)).toHaveLength(0);
    expect(texts(message).join('\n')).toContain('Ask a project lead');
  });

  it('gives a decision Approve and Reject buttons that carry the decision ID', () => {
    const shown = buttons(
      decisionMessage({ decisionId: 'd1', title: 'Use Postgres', by: undefined, reminder: false }),
    );
    expect(shown.map((button) => [button.action_id, button.value, button.style])).toEqual([
      [ACTION.approve, 'd1', 'primary'],
      [ACTION.reject, 'd1', 'danger'],
    ]);
  });

  it('round-trips the question text into the answer modal without double escaping', () => {
    const message = questionMessage({
      questionId: 'q1',
      question: 'a < b & c',
      by: undefined,
      kind: 'asked',
    });
    const text = questionTextOf(message.blocks);
    expect(text).toBe('a < b & c');
    const modal = answerModal({ question: text, metadata: '{}' });
    expect(modal.blocks[0]).toMatchObject({
      text: { type: 'plain_text', text: 'a &lt; b &amp; c' },
    });
    expect(modal.title.text.length).toBeLessThanOrEqual(LIMITS.modalTitle);
  });

  it('escapes notices built from coordinator messages', () => {
    expect(noticeMessage('<!channel> hi').text).toBe('&lt;!channel&gt; hi');
  });
});

describe('intent notices', () => {
  const intent = { intent_id: 'i-2', matched_intent_id: 'i-1' };
  const notices = [
    { kind: 'intent_watcher', text: `@${HOSTILE} joined your intent`, payload: intent },
    { kind: 'intent_escalated', text: `@${HOSTILE} escalated a duplicate`, payload: intent },
    {
      kind: 'intent_unblocked',
      text: `The intent your queued intent waited on is done. ${HOSTILE}`,
      payload: { intent_id: 'i-2', summary: HOSTILE, waited_on_status: 'done' },
    },
  ];

  it('renders watcher, escalation, and unblocked notices with user text as plain text', () => {
    for (const notice of notices) {
      const message = renderDelivery(notice);
      for (const text of texts(message)) {
        expect(text).not.toMatch(/[<>]/);
      }
      expect(texts(message).join('\n')).toContain('&lt;@U0ADMIN&gt;');
      const [heading, ...rest] = message.blocks;
      expect(heading).toMatchObject({ type: 'section', text: { type: 'mrkdwn' } });
      expect(JSON.stringify(heading)).not.toContain('U0ADMIN');
      expect(JSON.stringify(rest)).not.toContain('"mrkdwn"');
      expect(buttons(message)).toEqual([]);
    }
  });

  it('names the intents and tells the owner how to start unblocked work', () => {
    const [watcher, escalated, unblocked] = notices.map((notice) => texts(renderDelivery(notice)));
    expect(watcher).toContain('Your intent i-1');
    expect(watcher).toContain('Their request i-2');
    expect(escalated).toContain('It duplicates intent i-1');
    expect(unblocked).toContain('The work it waited on is done.');
    expect(unblocked?.join('\n')).toContain('zt start --queued i-2');
  });

  it('falls back to the notice text when the payload does not parse', () => {
    for (const notice of notices) {
      const message = renderDelivery({ ...notice, payload: { intent_id: 7 } });
      expect(message.blocks).toHaveLength(1);
      expect(message.blocks[0]).toMatchObject({ type: 'section', text: { type: 'plain_text' } });
      expect(texts(message)).toEqual([message.text, message.text]);
      expect(message.text).not.toMatch(/[<>]/);
    }
  });
});

describe('runner notices', () => {
  it('gives a queued request a Dispatch button that carries the intent ID', () => {
    const message = renderDelivery({
      kind: 'intent_queued',
      text: 'rita asked from Slack for work a runner could do.',
      payload: { intent_id: 'i-9', project_id: 'p1', by: HOSTILE, summary: HOSTILE },
    });
    expect(buttons(message)).toMatchObject([
      { action_id: ACTION.dispatch, value: 'i-9', style: 'primary' },
    ]);
    for (const text of texts(message)) {
      expect(text).not.toMatch(/<[@!#]/);
    }
    expect(texts(message).join('\n')).toContain('zt dispatch i-9');
    expect(JSON.stringify(message.blocks.slice(1))).not.toContain('"mrkdwn"');
  });

  it('links the pull request only for an https URL', () => {
    const opened = (url: unknown) =>
      renderDelivery({
        kind: 'run_pr_opened',
        text: 'The pull request for intent i-9 is open.',
        payload: { intent_id: 'i-9', number: 42, url },
      });
    const good = opened('https://github.com/acme/web/pull/42');
    expect(JSON.stringify(good.blocks)).toContain(
      '<https://github.com/acme/web/pull/42|Pull request #42>',
    );
    for (const bad of [
      'http://github.com/acme/web/pull/42',
      'javascript:alert(1)',
      'https://evil.example/x|<!channel>',
      'https://user:pass@github.com/x',
      'not a url',
      7,
    ]) {
      const message = opened(bad);
      expect(message.blocks).toHaveLength(1);
      expect(message.blocks[0]).toMatchObject({ type: 'section', text: { type: 'plain_text' } });
    }
  });

  it('heads a finished run with its outcome in plain words', () => {
    const heading = (outcome: string) =>
      JSON.stringify(
        renderDelivery({ kind: 'run_finished', text: 'The runner finished.', payload: { outcome } })
          .blocks[0],
      );
    expect(heading('done')).toContain('finished your work');
    expect(heading('needs_human')).toContain('needs a person');
    expect(heading('failed')).toContain('could not finish');
  });
});

describe('manifest.yaml', () => {
  it('declares the message shortcut the bot listens for', () => {
    const manifest = readFileSync(new URL('../manifest.yaml', import.meta.url), 'utf8');
    expect(manifest).toMatch(
      new RegExp(
        `- name: Add to Zentri context\\n\\s+type: message\\n\\s+callback_id: ${CONTEXT_SHORTCUT}\\n`,
      ),
    );
  });
});
