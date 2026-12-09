// SPDX-License-Identifier: Apache-2.0
import type { Message } from '../slack.js';
import {
  CONTEXT_TOO_LARGE,
  contextAddedMessage,
  contextModal,
  contextRefusalMessage,
  LIMITS,
  noticeMessage,
  refusalMessage,
} from '../render.js';
import {
  type Ack,
  type Deps,
  type Interaction,
  logOutcome,
  outcomeOf,
  reply,
  type ViewAck,
} from './deps.js';

// MAX_BODY_BYTES and MAX_TITLE_BYTES match the coordinator's knowledge-base
// limits (server/internal/kb). The bot refuses a larger message itself and
// never cuts it.
export const MAX_BODY_BYTES = 64 * 1024;
export const MAX_TITLE_BYTES = LIMITS.contextTitle;
const FALLBACK_TITLE = 'Slack message';

export interface ContextShortcutInput extends Interaction {
  readonly triggerId: string;
  readonly responseUrl: string;
  readonly text: string;
}

export interface ContextSubmitInput extends Interaction {
  readonly key: string;
  readonly projectId: string;
  readonly title: string;
}

/**
 * handleContextShortcut holds the message's text for its author and opens a
 * modal to pick a project and a title. The text is never logged.
 */
export async function handleContextShortcut(
  deps: Deps,
  input: ContextShortcutInput,
  ack: Ack,
): Promise<void> {
  await ack();
  const action = 'context_open';
  const notice = async (message: Message, outcome: string): Promise<void> => {
    await reply(deps, {
      responseUrl: input.responseUrl,
      reply: { kind: 'ephemeral', message },
      requestId: input.requestId,
      action,
    });
    logOutcome(deps, { requestId: input.requestId, action, outcome });
  };
  const text = plainTextOf(input.text);
  if (text.trim() === '') {
    await notice(
      noticeMessage('This message has no text to add. Files and attachments are left out.'),
      'empty',
    );
    return;
  }
  if (byteLength(text) > MAX_BODY_BYTES) {
    await notice(noticeMessage(CONTEXT_TOO_LARGE), 'too_large');
    return;
  }
  const projects = await deps.coordinator.projects(input.user);
  if (!projects.ok) {
    await notice(refusalMessage(projects.error), outcomeOf(projects.error));
    return;
  }
  if (projects.value.length === 0) {
    await notice(noticeMessage('You have no projects in Zentri to add this to.'), 'no_projects');
    return;
  }
  const key = deps.drafts.put({
    user: input.user,
    text,
    responseUrl: input.responseUrl,
    projects: projects.value,
  });
  const opened = await deps.slack.openView({
    triggerId: input.triggerId,
    view: contextModal({
      projects: projects.value,
      title: titleOf(text),
      preview: text,
      metadata: key,
    }),
  });
  if (!opened.ok) {
    deps.drafts.take({ key, user: input.user });
  }
  logOutcome(deps, {
    requestId: input.requestId,
    action,
    outcome: opened.ok ? 'ok' : `slack:${opened.failure.kind}`,
  });
}

/**
 * handleContextSubmit adds the held message to the chosen project as the
 * linked user, and tells only that user how it went.
 */
export async function handleContextSubmit(
  deps: Deps,
  input: ContextSubmitInput,
  ack: ViewAck,
): Promise<void> {
  const action = 'context_add';
  const title = input.title.trim();
  if (title === '') {
    await ack('Write a title first.');
    return;
  }
  if (byteLength(title) > MAX_TITLE_BYTES) {
    await ack(`The title holds at most ${String(MAX_TITLE_BYTES)} bytes.`);
    return;
  }
  const taken = deps.drafts.take({ key: input.key, user: input.user });
  if (!taken.ok) {
    await ack(
      taken.reason === 'wrong_user'
        ? 'Only the person who used the shortcut can add this message.'
        : 'This expired. Use Add to Zentri context on the message again.',
    );
    logOutcome(deps, { requestId: input.requestId, action, outcome: taken.reason });
    return;
  }
  const draft = taken.value;
  const project = draft.projects.find((candidate) => candidate.id === input.projectId);
  if (project === undefined) {
    taken.restore();
    await ack('Choose one of the listed projects.');
    logOutcome(deps, { requestId: input.requestId, action, outcome: 'unknown_project' });
    return;
  }
  await ack();
  const done = async (message: Message, outcome: string): Promise<void> => {
    await reply(deps, {
      responseUrl: draft.responseUrl,
      reply: { kind: 'ephemeral', message },
      requestId: input.requestId,
      action,
    });
    logOutcome(deps, { requestId: input.requestId, action, outcome });
  };
  const handle = await deps.coordinator.handle(input.user);
  if (!handle.ok) {
    await done(refusalMessage(handle.error), outcomeOf(handle.error));
    return;
  }
  const body = `Added from Slack by @${handle.value}.\n\n${draft.text}`;
  if (byteLength(body) > MAX_BODY_BYTES) {
    await done(noticeMessage(CONTEXT_TOO_LARGE), 'too_large');
    return;
  }
  const added = await deps.coordinator.addContext(input.user, {
    projectId: project.id,
    title,
    body,
  });
  if (!added.ok) {
    await done(contextRefusalMessage(added.error), outcomeOf(added.error));
    return;
  }
  await done(
    contextAddedMessage({
      projectName: project.name,
      title: added.value.title,
      redacted: added.value.redacted,
    }),
    added.value.redacted ? 'ok:redacted' : 'ok',
  );
}

function byteLength(text: string): number {
  return Buffer.byteLength(text, 'utf8');
}

/**
 * plainTextOf turns a Slack message's text into plain text with no Slack IDs.
 * A mention keeps its label, a link keeps its label and URL, and the three
 * escaped characters are restored.
 */
export function plainTextOf(slackText: string): string {
  return slackText
    .replaceAll(/<([^<>\s][^<>]*)>/g, (_whole, inner: string) => {
      const bar = inner.indexOf('|');
      const target = bar === -1 ? inner : inner.slice(0, bar);
      const label = bar === -1 ? '' : inner.slice(bar + 1);
      if (target.startsWith('@')) {
        return label === '' ? '@someone' : `@${label.replace(/^@/, '')}`;
      }
      if (target.startsWith('#')) {
        return label === '' ? '#a-channel' : `#${label.replace(/^#/, '')}`;
      }
      if (target.startsWith('!')) {
        const special = /^!(here|channel|everyone)\b/.exec(target)?.[1];
        if (special !== undefined) {
          return `@${special}`;
        }
        return label === '' ? '' : label;
      }
      return label === '' || label === target ? target : `${label} (${target})`;
    })
    .replaceAll('&lt;', '<')
    .replaceAll('&gt;', '>')
    .replaceAll('&amp;', '&');
}

/** titleOf is the first line of text with words in it, cut to MAX_TITLE_BYTES. */
export function titleOf(text: string): string {
  const line =
    text
      .split(/\r?\n/)
      .map((candidate) => candidate.replaceAll(/\s+/g, ' ').trim())
      .find((candidate) => candidate !== '') ?? '';
  let title = '';
  for (const char of line) {
    if (byteLength(title + char) > MAX_TITLE_BYTES) {
      break;
    }
    title += char;
  }
  title = title.trim();
  return title === '' ? FALLBACK_TITLE : title;
}
