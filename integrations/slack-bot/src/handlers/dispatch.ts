// SPDX-License-Identifier: Apache-2.0
import { dispatchedMessage, dispatchRefusalMessage } from '../render.js';
import { type Ack, type Deps, type Interaction, logOutcome, outcomeOf, reply } from './deps.js';

export interface DispatchInput extends Interaction {
  readonly intentId: string;
  readonly responseUrl: string;
}

/**
 * handleDispatch dispatches a queued intent as the person who pressed the
 * button. The coordinator applies the dispatch rule, so a requester is
 * refused and a second press finds the intent already dispatched.
 */
export async function handleDispatch(deps: Deps, input: DispatchInput, ack: Ack): Promise<void> {
  await ack();
  const dispatched = await deps.coordinator.dispatch(input.user, { intentId: input.intentId });
  await reply(deps, {
    responseUrl: input.responseUrl,
    reply: dispatched.ok
      ? { kind: 'replace', message: dispatchedMessage(dispatched.value) }
      : { kind: 'ephemeral', message: dispatchRefusalMessage(dispatched.error) },
    requestId: input.requestId,
    action: 'dispatch',
  });
  logOutcome(deps, {
    requestId: input.requestId,
    action: 'dispatch',
    outcome: dispatched.ok ? 'ok' : outcomeOf(dispatched.error),
  });
}
