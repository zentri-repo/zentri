// SPDX-License-Identifier: Apache-2.0
import { helpMessage, noticeMessage, refusalMessage } from '../render.js';
import {
  type CommandAck,
  type Deps,
  type Interaction,
  logOutcome,
  outcomeOf,
  reply,
} from './deps.js';
import { handleRequest } from './request.js';

export interface CommandInput extends Interaction {
  readonly text: string;
  readonly responseUrl: string;
}

const LINK = /^link(?:\s+(\S+))?\s*$/i;
const UNLINK = /^unlink\s*$/i;
const REQUEST = /^request(?:\s+(\S+)(?:\s+([\s\S]+))?)?$/i;
const HELP = /^(?:help)?\s*$/i;

export async function handleCommand(
  deps: Deps,
  input: CommandInput,
  ack: CommandAck,
): Promise<void> {
  const text = input.text.trim();
  const link = LINK.exec(text);
  if (link !== null) {
    await handleLink(deps, input, link[1], ack);
    return;
  }
  if (UNLINK.test(text)) {
    await handleUnlink(deps, input, ack);
    return;
  }
  const request = REQUEST.exec(text);
  if (request !== null) {
    await handleRequest(
      deps,
      { ...input, projectName: request[1], prompt: request[2]?.trim() },
      ack,
    );
    return;
  }
  await ack(
    HELP.test(text)
      ? helpMessage
      : noticeMessage('That is not a Zentri command. Try /zentri help.'),
  );
  logOutcome(deps, { requestId: input.requestId, action: 'help', outcome: 'ok' });
}

async function handleLink(
  deps: Deps,
  input: CommandInput,
  code: string | undefined,
  ack: CommandAck,
): Promise<void> {
  if (code === undefined) {
    await ack(noticeMessage('Send /zentri link <code> with the code from `zt slack link`.'));
    return;
  }
  await ack();
  const linked = await deps.coordinator.link(input.user, code);
  const message = linked.ok
    ? noticeMessage(
        `Linked. You are @${linked.value.user.handle} (${linked.value.user.role}) in Zentri.${
          linked.value.replaced ? ' This replaced your earlier link.' : ''
        }`,
      )
    : refusalMessage(linked.error);
  await reply(deps, {
    responseUrl: input.responseUrl,
    reply: { kind: 'ephemeral', message },
    requestId: input.requestId,
    action: 'link',
  });
  logOutcome(deps, {
    requestId: input.requestId,
    action: 'link',
    outcome: linked.ok ? 'ok' : outcomeOf(linked.error),
  });
}

async function handleUnlink(deps: Deps, input: CommandInput, ack: CommandAck): Promise<void> {
  await ack();
  const unlinked = await deps.coordinator.unlink(input.user);
  await reply(deps, {
    responseUrl: input.responseUrl,
    reply: {
      kind: 'ephemeral',
      message: unlinked.ok
        ? noticeMessage('Unlinked. Zentri no longer acts for this Slack account.')
        : refusalMessage(unlinked.error),
    },
    requestId: input.requestId,
    action: 'unlink',
  });
  logOutcome(deps, {
    requestId: input.requestId,
    action: 'unlink',
    outcome: unlinked.ok ? 'ok' : outcomeOf(unlinked.error),
  });
}
