// SPDX-License-Identifier: Apache-2.0
import type { Verdict } from '../coordinator.js';
import { refusalMessage, reviewedMessage } from '../render.js';
import { type Ack, type Deps, type Interaction, logOutcome, outcomeOf, reply } from './deps.js';

export interface ReviewInput extends Interaction {
  readonly decisionId: string;
  readonly verdict: Verdict;
  readonly responseUrl: string;
}

export async function handleReview(deps: Deps, input: ReviewInput, ack: Ack): Promise<void> {
  await ack();
  const action = input.verdict === 'approved' ? 'approve' : 'reject';
  const reviewed = await deps.coordinator.review(input.user, {
    decisionId: input.decisionId,
    verdict: input.verdict,
  });
  await reply(deps, {
    responseUrl: input.responseUrl,
    reply: reviewed.ok
      ? { kind: 'replace', message: reviewedMessage(reviewed.value, input.verdict) }
      : { kind: 'ephemeral', message: refusalMessage(reviewed.error) },
    requestId: input.requestId,
    action,
  });
  logOutcome(deps, {
    requestId: input.requestId,
    action,
    outcome: reviewed.ok ? 'ok' : outcomeOf(reviewed.error),
  });
}
