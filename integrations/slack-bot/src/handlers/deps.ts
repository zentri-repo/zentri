// SPDX-License-Identifier: Apache-2.0
import type { Coordinator, CoordinatorError, SlackUser } from '../coordinator.js';
import type { Logger } from '../log.js';
import type { ContextDraft, Pending, PendingRequest } from '../pending.js';
import type { Message, Reply, SlackApi } from '../slack.js';

export interface Deps {
  readonly coordinator: Coordinator;
  readonly slack: SlackApi;
  readonly pending: Pending<PendingRequest>;
  readonly drafts: Pending<ContextDraft>;
  readonly log: Logger;
}

export interface Interaction {
  readonly user: SlackUser;
  readonly requestId: string;
}

export type Ack = () => Promise<void>;
export type CommandAck = (message?: Message) => Promise<void>;
export type ViewAck = (error?: string) => Promise<void>;

export async function reply(
  { slack, log }: Deps,
  {
    responseUrl,
    reply,
    requestId,
    action,
  }: { responseUrl: string; reply: Reply; requestId: string; action: string },
): Promise<void> {
  const sent = await slack.respond({ responseUrl, reply });
  if (!sent.ok) {
    log.warn('slack_respond_failed', {
      request_id: requestId,
      action,
      error_type: sent.failure.kind,
    });
  }
}

export function outcomeOf(error: CoordinatorError): string {
  switch (error.kind) {
    case 'not_linked':
      return 'not_linked';
    case 'refused':
      return `refused:${error.code}`;
    case 'unavailable':
      return `unavailable:${error.reason}`;
    case 'rate_limited':
      return 'rate_limited';
  }
}

export function logOutcome(
  { log }: Deps,
  { requestId, action, outcome }: { requestId: string; action: string; outcome: string },
): void {
  log.info('slack_action', { request_id: requestId, action, outcome });
}
