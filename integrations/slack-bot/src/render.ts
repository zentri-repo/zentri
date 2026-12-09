// SPDX-License-Identifier: Apache-2.0
import type { types } from '@slack/bolt';
import { z } from 'zod';
import {
  RESOLUTIONS,
  type Classification,
  type CoordinatorError,
  type Decision,
  type Dispatched,
  type IntentCheck,
  type Project,
  type Question,
  type Resolution,
} from './coordinator.js';
import type { Block, Message, ModalView } from './slack.js';

export const LIMITS = {
  text: 3000,
  buttonText: 75,
  buttonValue: 2000,
  actionId: 255,
  modalTitle: 24,
  metadata: 3000,
  answer: 2048,
  viewError: 150,
  candidates: 3,
  options: 100,
  optionText: 75,
  contextTitle: 200,
  preview: 300,
} as const;

export const ACTION = {
  answer: 'zentri_answer',
  approve: 'zentri_approve',
  reject: 'zentri_reject',
  dispatch: 'zentri_dispatch',
} as const;

export const QUESTION_BLOCK_ID = 'zentri_question';

export const ANSWER_VIEW = {
  callbackId: 'zentri_answer_view',
  blockId: 'answer',
  actionId: 'text',
} as const;

/** CONTEXT_SHORTCUT is the callback ID of the message shortcut in manifest.yaml. */
export const CONTEXT_SHORTCUT = 'zentri_add_context';

export const CONTEXT_VIEW = {
  callbackId: 'zentri_context_view',
  projectBlockId: 'project',
  projectActionId: 'project',
  titleBlockId: 'title',
  titleActionId: 'title',
} as const;

const RESOLVE_PREFIX = 'zentri_resolve:';
export const RESOLVE_ACTION = new RegExp(`^${RESOLVE_PREFIX}(${RESOLUTIONS.join('|')})$`);

export function resolveActionId(resolution: Resolution): string {
  return `${RESOLVE_PREFIX}${resolution}`;
}

const CHOICE: Record<Resolution, { readonly label: string; readonly help: string }> = {
  merge: { label: 'Join it', help: 'join the matching work instead of starting new work' },
  queue: { label: 'Queue behind it', help: 'wait until the matching work ends' },
  run_anyway: { label: 'Run anyway', help: 'start a separate session anyway' },
  fork: { label: 'Fork it', help: 'start a competing attempt next to it' },
  join_as_watcher: { label: 'Watch it', help: "watch the owner's work; the owner is told" },
  escalate: { label: 'Ask the leads', help: 'ask the project leads to decide' },
};

const CLASSIFICATION: Record<Exclude<Classification, 'new'>, string> = {
  partial_overlap: 'partly overlaps work that already exists',
  already_done: 'looks already done',
  active_duplicate: 'duplicates work in progress',
};

export function escapeMrkdwn(text: string): string {
  return text.replaceAll('&', '&amp;').replaceAll('<', '&lt;').replaceAll('>', '&gt;');
}

export function unescapeMrkdwn(text: string): string {
  return text.replaceAll('&lt;', '<').replaceAll('&gt;', '>').replaceAll('&amp;', '&');
}

const SentBlocks = z.array(
  z.object({ block_id: z.string().optional(), text: z.object({ text: z.string() }).optional() }),
);

export function questionTextOf(blocks: unknown): string | undefined {
  const parsed = SentBlocks.safeParse(blocks);
  if (!parsed.success) {
    return undefined;
  }
  const text = parsed.data.find((block) => block.block_id === QUESTION_BLOCK_ID)?.text?.text;
  return text === undefined ? undefined : unescapeMrkdwn(text);
}

export function truncate(text: string, max: number): string {
  if (text.length <= max) {
    return text;
  }
  const low = text.charCodeAt(max - 1);
  let kept = text.slice(0, low >= 0xdc00 && low <= 0xdfff ? max - 2 : max - 1);
  const entity = kept.lastIndexOf('&');
  if (entity !== -1 && entity > kept.length - 5 && !kept.slice(entity).includes(';')) {
    kept = kept.slice(0, entity);
  }
  return `${kept}…`;
}

export function safe(text: string, max: number = LIMITS.text): string {
  return truncate(escapeMrkdwn(text), max);
}

function plain(text: string, max: number = LIMITS.text): types.PlainTextElement {
  const value = safe(text, max);
  return { type: 'plain_text', text: value.trim() === '' ? '-' : value, emoji: false };
}

function plainSection(text: string, blockId?: string): Block {
  return {
    type: 'section',
    text: plain(text),
    ...(blockId === undefined ? {} : { block_id: blockId }),
  };
}

function markdownSection(text: string): Block {
  return { type: 'section', text: { type: 'mrkdwn', text: truncate(text, LIMITS.text) } };
}

function context(lines: readonly string[]): Block {
  return { type: 'context', elements: lines.slice(0, 10).map((line) => plain(line)) };
}

function button({
  actionId,
  text,
  value,
  style,
}: {
  actionId: string;
  text: string;
  value: string;
  style?: 'primary' | 'danger';
}): types.Button {
  return {
    type: 'button',
    action_id: actionId,
    text: plain(text, LIMITS.buttonText),
    value,
    ...(style === undefined ? {} : { style }),
  };
}

function message(text: string, blocks: readonly Block[]): Message {
  return { text: safe(text), blocks };
}

export function questionMessage({
  questionId,
  question,
  by,
  kind,
}: {
  questionId: string;
  question: string;
  by: string | undefined;
  kind: 'asked' | 'reminder' | 'escalated';
}): Message {
  const heading = {
    asked: '*An agent has a question for you*',
    reminder: '*Reminder: an agent is still waiting for your answer*',
    escalated: '*A question was escalated to you*',
  }[kind];
  return message(`Question: ${question}`, [
    markdownSection(by === undefined ? heading : `${heading} (from ${safe(by, 200)})`),
    plainSection(question, QUESTION_BLOCK_ID),
    {
      type: 'actions',
      elements: [
        button({ actionId: ACTION.answer, text: 'Answer', value: questionId, style: 'primary' }),
      ],
    },
  ]);
}

export function decisionMessage({
  decisionId,
  title,
  by,
  reminder,
}: {
  decisionId: string;
  title: string;
  by: string | undefined;
  reminder: boolean;
}): Message {
  const heading = reminder
    ? '*Reminder: a decision still needs your review*'
    : '*A decision needs your review*';
  return message(`Decision to review: ${title}`, [
    markdownSection(by === undefined ? heading : `${heading} (proposed by ${safe(by, 200)})`),
    plainSection(title),
    {
      type: 'actions',
      elements: [
        button({ actionId: ACTION.approve, text: 'Approve', value: decisionId, style: 'primary' }),
        button({ actionId: ACTION.reject, text: 'Reject', value: decisionId, style: 'danger' }),
      ],
    },
  ]);
}

export function textMessage(text: string): Message {
  return message(text, [plainSection(text)]);
}

export function watcherMessage({
  text,
  intentId,
  matchedIntentId,
}: {
  text: string;
  intentId: string;
  matchedIntentId: string | undefined;
}): Message {
  return message(text, [
    markdownSection('*Someone is watching your work*'),
    plainSection(text),
    context([
      ...(matchedIntentId === undefined ? [] : [`Your intent ${matchedIntentId}`]),
      `Their request ${intentId}`,
    ]),
  ]);
}

export function escalatedMessage({
  text,
  intentId,
  matchedIntentId,
}: {
  text: string;
  intentId: string;
  matchedIntentId: string | undefined;
}): Message {
  return message(text, [
    markdownSection('*A duplicate request was escalated to you*'),
    plainSection(text),
    context([
      `Their request ${intentId}`,
      ...(matchedIntentId === undefined ? [] : [`It duplicates intent ${matchedIntentId}`]),
    ]),
  ]);
}

export function unblockedMessage({
  text,
  intentId,
  summary,
  waitedOnStatus,
}: {
  text: string;
  intentId: string;
  summary: string | undefined;
  waitedOnStatus: string | undefined;
}): Message {
  return message(text, [
    markdownSection('*Your queued work can start now*'),
    plainSection(summary === undefined || summary.trim() === '' ? text : summary),
    context([
      `The work it waited on is ${waitedOnStatus ?? 'ended'}.`,
      `Start it with zt start --queued ${intentId}, or ask a project lead to.`,
    ]),
  ]);
}

export function queuedMessage({
  text,
  intentId,
  summary,
  by,
}: {
  text: string;
  intentId: string;
  summary: string | undefined;
  by: string | undefined;
}): Message {
  const heading = '*A request is queued for a runner*';
  return message(text, [
    markdownSection(by === undefined ? heading : `${heading} (asked by ${safe(by, 200)})`),
    plainSection(summary === undefined || summary.trim() === '' ? text : summary),
    context([`Intent ${intentId}. Dispatch sends it to a runner, or run zt dispatch ${intentId}.`]),
    {
      type: 'actions',
      elements: [
        button({ actionId: ACTION.dispatch, text: 'Dispatch', value: intentId, style: 'primary' }),
      ],
    },
  ]);
}

export function dispatchedMessage(dispatched: Dispatched): Message {
  const text = `Dispatched intent ${dispatched.intent_id} to a runner with ${dispatched.agent}.`;
  return message(text, [
    markdownSection('*Dispatched*'),
    plainSection(text),
    context(['The person who asked hears when the pull request opens.']),
  ]);
}

/** httpsUrl returns url when it is an https URL safe to put in a Slack link, or undefined. */
export function httpsUrl(url: string): string | undefined {
  let parsed: URL;
  try {
    parsed = new URL(url);
  } catch {
    return undefined;
  }
  const href = parsed.href;
  if (
    parsed.protocol !== 'https:' ||
    parsed.username !== '' ||
    parsed.password !== '' ||
    href.length > 2000
  ) {
    return undefined;
  }
  return /[\s<>|&"]/.test(href) ? undefined : href;
}

export function pullRequestMessage({
  text,
  intentId,
  number,
  url,
}: {
  text: string;
  intentId: string;
  number: number | undefined;
  url: string | undefined;
}): Message {
  const link = url === undefined ? undefined : httpsUrl(url);
  if (link === undefined) {
    return textMessage(text);
  }
  const label = number === undefined ? 'Open the pull request' : `Pull request #${String(number)}`;
  return message(text, [
    markdownSection('*Your pull request is open*'),
    markdownSection(`<${link}|${label}>`),
    context([`Intent ${intentId}`]),
  ]);
}

export function runFinishedMessage({
  text,
  outcome,
}: {
  text: string;
  outcome: string | undefined;
}): Message {
  const heading =
    outcome === 'done'
      ? '*The runner finished your work*'
      : outcome === 'needs_human'
        ? '*The runner needs a person*'
        : '*The runner could not finish your work*';
  return message(text, [markdownSection(heading), plainSection(text)]);
}

export function choicesMessage({
  projectName,
  prompt,
  check,
  pendingKey,
  note,
}: {
  projectName: string;
  prompt: string;
  check: IntentCheck;
  pendingKey: string;
  note?: string;
}): Message {
  const verdict =
    check.classification === 'new'
      ? 'needs a choice before it can be registered'
      : CLASSIFICATION[check.classification];
  const candidates = check.candidates.slice(0, LIMITS.candidates).map((candidate) => {
    const owner = candidate.own === true ? 'you' : (candidate.user_handle ?? 'someone');
    return plainSection(
      `${candidate.summary ?? candidate.intent_id} (${candidate.status}, ${owner})`,
    );
  });
  const choices = check.choices;
  const blocks: Block[] = [
    markdownSection(
      `${note === undefined ? '' : `${safe(note, 300)} `}*Your request in ${safe(projectName, 100)} ${verdict}.*`,
    ),
    plainSection(`Your request: ${prompt}`),
    ...candidates,
  ];
  if (choices.length === 0) {
    blocks.push(context(['No choice is open to you here. Ask a project lead.']));
  } else {
    blocks.push(
      context(choices.map((choice) => `${CHOICE[choice].label}: ${CHOICE[choice].help}`)),
      {
        type: 'actions',
        elements: choices.map((choice) =>
          button({
            actionId: resolveActionId(choice),
            text: CHOICE[choice].label,
            value: pendingKey,
            ...(choice === check.default_choice ? { style: 'primary' as const } : {}),
          }),
        ),
      },
    );
  }
  return message(`Your request ${verdict}.`, blocks);
}

export function registeredMessage({
  projectName,
  intentId,
  status,
  summary,
}: {
  projectName: string;
  intentId: string;
  status: string;
  summary: string | null | undefined;
}): Message {
  const project = safe(projectName, 100);
  const outcome =
    {
      queued: `Your request is queued in *${project}*. A developer picks it up from there.`,
      merged: `Your request joined the matching work in *${project}*.`,
      watching: `You are watching the matching work in *${project}*. Its owner was told.`,
      escalated: `Your request went to the leads of *${project}* to decide.`,
      active: `Your request is registered in *${project}* and work has started.`,
    }[status] ?? `Your request is registered in *${project}* (${safe(status, 50)}).`;
  const details = [`Intent ${intentId}`];
  if (summary !== null && summary !== undefined && summary !== '') {
    details.push(summary);
  }
  return { text: outcome, blocks: [markdownSection(outcome), context(details)] };
}

export function answeredMessage(question: Question): Message {
  const answer = question.answer?.text;
  return message(`Answered: ${question.text}`, [
    markdownSection('*Question answered*'),
    plainSection(question.text),
    ...(answer === null || answer === undefined ? [] : [context([`Your answer: ${answer}`])]),
  ]);
}

export function reviewedMessage(decision: Decision, verdict: 'approved' | 'rejected'): Message {
  const shown = decision.review?.verdict ?? verdict;
  const heading = shown === 'approved' ? '*Decision approved*' : '*Decision rejected*';
  return message(`${heading.replaceAll('*', '')}: ${decision.title}`, [
    markdownSection(heading),
    plainSection(decision.title),
  ]);
}

export function answerModal({
  question,
  metadata,
}: {
  question: string | undefined;
  metadata: string;
}): ModalView {
  return {
    type: 'modal',
    callback_id: ANSWER_VIEW.callbackId,
    private_metadata: metadata,
    title: plain('Answer question', LIMITS.modalTitle),
    submit: plain('Send', LIMITS.modalTitle),
    close: plain('Cancel', LIMITS.modalTitle),
    blocks: [
      ...(question === undefined || question === '' ? [] : [plainSection(question)]),
      {
        type: 'input',
        block_id: ANSWER_VIEW.blockId,
        label: plain('Your answer', 2000),
        element: {
          type: 'plain_text_input',
          action_id: ANSWER_VIEW.actionId,
          multiline: true,
          max_length: LIMITS.answer,
        },
      },
    ],
  };
}

export function contextModal({
  projects,
  title,
  preview,
  metadata,
}: {
  projects: readonly Project[];
  title: string;
  preview: string;
  metadata: string;
}): ModalView {
  const options = projects.slice(0, LIMITS.options).map((project) => ({
    text: plain(project.name, LIMITS.optionText),
    value: project.id,
  }));
  const [only] = options;
  return {
    type: 'modal',
    callback_id: CONTEXT_VIEW.callbackId,
    private_metadata: metadata,
    title: plain('Add to Zentri', LIMITS.modalTitle),
    submit: plain('Add', LIMITS.modalTitle),
    close: plain('Cancel', LIMITS.modalTitle),
    blocks: [
      plainSection(truncate(preview, LIMITS.preview)),
      context(['Zentri adds the text of this message. Files and attachments are left out.']),
      {
        type: 'input',
        block_id: CONTEXT_VIEW.projectBlockId,
        label: plain('Project', 2000),
        element: {
          type: 'static_select',
          action_id: CONTEXT_VIEW.projectActionId,
          options,
          ...(options.length === 1 && only !== undefined ? { initial_option: only } : {}),
        },
      },
      {
        type: 'input',
        block_id: CONTEXT_VIEW.titleBlockId,
        label: plain('Title', 2000),
        element: {
          type: 'plain_text_input',
          action_id: CONTEXT_VIEW.titleActionId,
          initial_value: title,
          max_length: LIMITS.contextTitle,
        },
      },
    ],
  };
}

export function contextAddedMessage({
  projectName,
  title,
  redacted,
}: {
  projectName: string;
  title: string;
  redacted: boolean;
}): Message {
  const text = `Added *${safe(title, 300)}* to the knowledge base of *${safe(projectName, 100)}*.`;
  return {
    text,
    blocks: [
      markdownSection(text),
      ...(redacted
        ? [context(['Zentri found a secret in the message and redacted it before storing it.'])]
        : []),
    ],
  };
}

export function contextRefusalMessage(error: CoordinatorError): Message {
  if (error.kind !== 'refused') {
    return refusalMessage(error);
  }
  switch (error.status) {
    case 403:
      return noticeMessage('Only an engineer or above may add to the knowledge base.');
    case 413:
      return noticeMessage(CONTEXT_TOO_LARGE);
    case 422:
      return noticeMessage(
        `Zentri could not add this message: ${error.message === '' ? error.code : error.message}`,
      );
    default:
      return refusalMessage(error);
  }
}

export const CONTEXT_TOO_LARGE =
  'This message is too large for the knowledge base. A document holds at most 64 KiB of text. It was not added.';

const LINK_HINT =
  'Your Slack account is not linked to Zentri yet. In a terminal, run `zt slack link` and send `/zentri link <code>` here with the code it prints. No terminal? Ask a Zentri admin for a code.';

export const notLinkedMessage: Message = {
  text: escapeMrkdwn(LINK_HINT),
  blocks: [markdownSection(escapeMrkdwn(LINK_HINT))],
};

const HELP = [
  '*Zentri in Slack*',
  '`/zentri link <code>` links your Slack account. Get a code with `zt slack link`, or from an admin.',
  '`/zentri unlink` removes the link.',
  '`/zentri request <project> <what you need>` asks for work. Zentri checks for matching work first.',
  '`/zentri help` shows this message.',
]
  .map(escapeMrkdwn)
  .join('\n');

export const helpMessage: Message = { text: HELP, blocks: [markdownSection(HELP)] };

const REFUSAL_BY_CODE: Readonly<Record<string, string>> = {
  invalid_link_code:
    'That link code is not valid. A code works once and expires after 10 minutes. Run `zt slack link` for a new one.',
  question_closed: 'This question is already closed.',
  decision_not_proposed: 'This decision was already reviewed.',
  intent_not_queued: 'This request is no longer queued, so there is nothing to dispatch.',
  already_dispatched: 'This request is already dispatched.',
  no_provider:
    "No provider can run this request yet. A lead sets the project's service provider with `zt runner settings`.",
  no_prompt: 'Zentri holds no prompt for this request, so a runner cannot run it.',
  run_cap: 'The project reached its cap of runner runs for the last 24 hours. Try again later.',
};

export function dispatchRefusalMessage(error: CoordinatorError): Message {
  if (error.kind === 'refused' && error.status === 403) {
    const text = 'Only a lead, or the engineer who owns it, may dispatch this request.';
    return { text, blocks: [markdownSection(text)] };
  }
  return refusalMessage(error);
}

export function refusalText(error: CoordinatorError): string {
  switch (error.kind) {
    case 'not_linked':
      return LINK_HINT;
    case 'unavailable':
      return 'Zentri is not reachable right now. Try again in a minute.';
    case 'rate_limited':
      return `Too many requests. Try again in ${String(error.retryAfterSeconds)} s.`;
    case 'refused':
      return (
        REFUSAL_BY_CODE[error.code] ??
        `Zentri refused this: ${error.message === '' ? error.code : error.message}`
      );
  }
}

export function viewErrorText(error: CoordinatorError): string {
  return truncate(
    error.kind === 'not_linked'
      ? 'Your Slack account is not linked to Zentri yet. Send /zentri help to see how.'
      : refusalText(error),
    LIMITS.viewError,
  );
}

export function refusalMessage(error: CoordinatorError): Message {
  if (error.kind === 'not_linked') {
    return notLinkedMessage;
  }
  const text = safe(refusalText(error));
  return { text, blocks: [markdownSection(text)] };
}

export function noticeMessage(text: string): Message {
  const escaped = safe(text);
  return { text: escaped, blocks: [markdownSection(escaped)] };
}
