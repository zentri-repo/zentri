// SPDX-License-Identifier: Apache-2.0
import { z } from 'zod';
import { answeredMessage, answerModal, viewErrorText } from '../render.js';
import type { MessageRef } from '../slack.js';
import {
  type Ack,
  type Deps,
  type Interaction,
  logOutcome,
  outcomeOf,
  type ViewAck,
} from './deps.js';

export const AnswerMetadata = z.object({
  question_id: z.string().min(1).max(255),
  channel: z.string().min(1).max(64).optional(),
  ts: z.string().min(1).max(64).optional(),
});
export type AnswerMetadata = z.infer<typeof AnswerMetadata>;

export interface AnswerClickInput extends Interaction {
  readonly questionId: string;
  readonly triggerId: string;
  readonly question: string | undefined;
  readonly message: MessageRef | undefined;
}

export interface AnswerSubmitInput extends Interaction {
  readonly questionId: string;
  readonly message: MessageRef | undefined;
  readonly text: string;
}

const ANSWER_DEADLINE_MS = 2000;

export async function handleAnswerClick(
  deps: Deps,
  input: AnswerClickInput,
  ack: Ack,
): Promise<void> {
  await ack();
  const metadata: AnswerMetadata = {
    question_id: input.questionId,
    ...(input.message === undefined
      ? {}
      : { channel: input.message.channel, ts: input.message.ts }),
  };
  const opened = await deps.slack.openView({
    triggerId: input.triggerId,
    view: answerModal({ question: input.question, metadata: JSON.stringify(metadata) }),
  });
  logOutcome(deps, {
    requestId: input.requestId,
    action: 'answer_open',
    outcome: opened.ok ? 'ok' : `slack:${opened.failure.kind}`,
  });
}

export async function handleAnswerSubmit(
  deps: Deps,
  input: AnswerSubmitInput,
  ack: ViewAck,
): Promise<void> {
  const text = input.text.trim();
  if (text === '') {
    await ack('Write an answer first.');
    return;
  }
  const answered = await deps.coordinator.answer(input.user, {
    questionId: input.questionId,
    text,
    timeoutMs: ANSWER_DEADLINE_MS,
  });
  if (!answered.ok) {
    await ack(viewErrorText(answered.error));
    logOutcome(deps, {
      requestId: input.requestId,
      action: 'answer',
      outcome: outcomeOf(answered.error),
    });
    return;
  }
  await ack();
  logOutcome(deps, { requestId: input.requestId, action: 'answer', outcome: 'ok' });
  if (input.message === undefined) {
    return;
  }
  const updated = await deps.slack.updateMessage({
    ref: input.message,
    message: answeredMessage(answered.value),
  });
  if (!updated.ok) {
    deps.log.warn('slack_update_failed', {
      request_id: input.requestId,
      action: 'answer',
      error_type: updated.failure.kind,
    });
  }
}
