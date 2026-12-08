// SPDX-License-Identifier: Apache-2.0
import { z } from 'zod';
import type { AckOutcome, Coordinator } from './coordinator.js';
import { parseJson } from './json.js';
import type { Logger } from './log.js';
import {
  decisionMessage,
  escalatedMessage,
  pullRequestMessage,
  questionMessage,
  queuedMessage,
  runFinishedMessage,
  textMessage,
  unblockedMessage,
  watcherMessage,
} from './render.js';
import type { Message, SlackApi, SlackFailure } from './slack.js';

export const BATCH_SIZE = 10;
export const LEASE_SECONDS = 60;

const Delivery = z.object({
  id: z.string().min(1).max(255),
  lease_id: z.string().min(1).max(255),
  attempt: z.number().int().optional(),
  team_id: z.string(),
  slack_user_id: z.string().regex(/^[UW][A-Z0-9]{2,}$/),
  kind: z.string(),
  text: z.string(),
  payload: z.unknown(),
});
type Delivery = z.infer<typeof Delivery>;

const DeliveryIds = Delivery.pick({ id: true, lease_id: true });

const by = z.string().optional().catch(undefined);
const reminder = z.boolean().optional().catch(undefined);
const QuestionPayload = z.object({
  question_id: z.string().min(1).max(255),
  question: z.string(),
  by,
  reminder,
});
const DecisionPayload = z.object({
  decision_id: z.string().min(1).max(255),
  title: z.string(),
  by,
  reminder,
});
const intentId = z.string().min(1).max(255);
const IntentPayload = z.object({
  intent_id: intentId,
  matched_intent_id: intentId.optional().catch(undefined),
});
const QueuedPayload = z.object({
  intent_id: intentId,
  summary: z.string().optional().catch(undefined),
  by,
});
const PullRequestPayload = z.object({
  intent_id: intentId,
  number: z.number().int().positive().optional().catch(undefined),
  url: z.string().max(2000).optional().catch(undefined),
});
const RunFinishedPayload = z.object({
  outcome: z.string().max(50).optional().catch(undefined),
});
const UnblockedPayload = z.object({
  intent_id: intentId,
  summary: z.string().optional().catch(undefined),
  waited_on_status: z.string().max(50).optional().catch(undefined),
});

export interface OutboxOptions {
  readonly coordinator: Coordinator;
  readonly slack: SlackApi;
  readonly log: Logger;
  readonly teamId: string;
  readonly intervalMs: number;
  readonly maxBackoffMs?: number;
  readonly sleep?: (ms: number, signal: AbortSignal) => Promise<void>;
}

export function sleep(ms: number, signal: AbortSignal): Promise<void> {
  return new Promise((resolve) => {
    if (signal.aborted) {
      resolve();
      return;
    }
    const wake = (): void => {
      clearTimeout(timer);
      signal.removeEventListener('abort', wake);
      resolve();
    };
    const timer = setTimeout(wake, ms);
    signal.addEventListener('abort', wake, { once: true });
  });
}

export async function runOutbox(options: OutboxOptions, signal: AbortSignal): Promise<void> {
  const { coordinator, intervalMs, maxBackoffMs = 60_000, sleep: wait = sleep } = options;
  let failures = 0;
  while (!signal.aborted) {
    const leased = await coordinator.lease({ max: BATCH_SIZE, leaseSeconds: LEASE_SECONDS });
    if (!leased.ok) {
      failures += 1;
      await wait(Math.min(maxBackoffMs, intervalMs * 2 ** Math.min(failures, 10)), signal);
      continue;
    }
    failures = 0;
    const pauseSeconds = await deliverBatch(options, leased.value, signal);
    if (pauseSeconds !== undefined) {
      await wait(pauseSeconds * 1000, signal);
    } else if (leased.value.length < BATCH_SIZE) {
      await wait(intervalMs, signal);
    }
  }
}

export async function deliverBatch(
  options: OutboxOptions,
  batch: readonly unknown[],
  signal: AbortSignal,
): Promise<number | undefined> {
  let pauseSeconds: number | undefined;
  for (const raw of batch) {
    if (signal.aborted) {
      break;
    }
    const parsed = Delivery.safeParse(raw);
    if (!parsed.success) {
      await dropMalformed(options, raw);
      continue;
    }
    const delivery = parsed.data;
    if (pauseSeconds !== undefined) {
      await acknowledge(options, delivery, {
        outcome: 'retry',
        errorType: 'slack_rate_limited',
        retryAfterSeconds: pauseSeconds,
      });
      continue;
    }
    if (delivery.team_id !== options.teamId) {
      await acknowledge(options, delivery, { outcome: 'failed', errorType: 'slack_rejected' });
      continue;
    }
    const posted = await options.slack.postMessage({
      channel: delivery.slack_user_id,
      message: renderDelivery(delivery),
    });
    if (posted.ok) {
      await acknowledge(options, delivery, { outcome: 'delivered' });
      continue;
    }
    if (posted.failure.kind === 'rate_limited') {
      pauseSeconds = posted.failure.retryAfterSeconds;
    }
    await acknowledge(options, delivery, ackFor(posted.failure));
  }
  return pauseSeconds;
}

export function renderDelivery({
  kind,
  text,
  payload,
}: Pick<Delivery, 'kind' | 'text' | 'payload'>): Message {
  const data = typeof payload === 'string' ? parseJson(payload) : payload;
  switch (kind) {
    case 'question_asked':
    case 'question_escalated': {
      const question = QuestionPayload.safeParse(data);
      if (question.success) {
        return questionMessage({
          questionId: question.data.question_id,
          question: question.data.question,
          by: question.data.by,
          kind:
            kind === 'question_escalated'
              ? 'escalated'
              : question.data.reminder === true
                ? 'reminder'
                : 'asked',
        });
      }
      break;
    }
    case 'decision_pending': {
      const decision = DecisionPayload.safeParse(data);
      if (decision.success) {
        return decisionMessage({
          decisionId: decision.data.decision_id,
          title: decision.data.title,
          by: decision.data.by,
          reminder: decision.data.reminder === true,
        });
      }
      break;
    }
    case 'intent_watcher':
    case 'intent_escalated': {
      const intent = IntentPayload.safeParse(data);
      if (intent.success) {
        const render = kind === 'intent_watcher' ? watcherMessage : escalatedMessage;
        return render({
          text,
          intentId: intent.data.intent_id,
          matchedIntentId: intent.data.matched_intent_id,
        });
      }
      break;
    }
    case 'intent_queued': {
      const queued = QueuedPayload.safeParse(data);
      if (queued.success) {
        return queuedMessage({
          text,
          intentId: queued.data.intent_id,
          summary: queued.data.summary,
          by: queued.data.by,
        });
      }
      break;
    }
    case 'run_pr_opened': {
      const pr = PullRequestPayload.safeParse(data);
      if (pr.success) {
        return pullRequestMessage({
          text,
          intentId: pr.data.intent_id,
          number: pr.data.number,
          url: pr.data.url,
        });
      }
      break;
    }
    case 'run_finished': {
      const run = RunFinishedPayload.safeParse(data);
      if (run.success) {
        return runFinishedMessage({ text, outcome: run.data.outcome });
      }
      break;
    }
    case 'intent_unblocked': {
      const unblocked = UnblockedPayload.safeParse(data);
      if (unblocked.success) {
        return unblockedMessage({
          text,
          intentId: unblocked.data.intent_id,
          summary: unblocked.data.summary,
          waitedOnStatus: unblocked.data.waited_on_status,
        });
      }
      break;
    }
  }
  return textMessage(text);
}

function ackFor(failure: SlackFailure): AckOutcome {
  switch (failure.kind) {
    case 'rate_limited':
      return {
        outcome: 'retry',
        errorType: 'slack_rate_limited',
        retryAfterSeconds: failure.retryAfterSeconds,
      };
    case 'unavailable':
      return { outcome: 'retry', errorType: 'slack_unavailable' };
    case 'timeout':
      return { outcome: 'retry', errorType: 'timeout' };
    case 'rejected':
      return { outcome: 'failed', errorType: 'slack_rejected' };
  }
}

async function acknowledge(
  { coordinator, log }: OutboxOptions,
  delivery: Delivery,
  outcome: AckOutcome,
): Promise<void> {
  const acked = await coordinator.ack({
    deliveryId: delivery.id,
    leaseId: delivery.lease_id,
    outcome,
  });
  log.info('delivery', {
    delivery_id: delivery.id,
    kind: delivery.kind,
    attempt: delivery.attempt,
    outcome: outcome.outcome,
    error_type: outcome.outcome === 'delivered' ? undefined : outcome.errorType,
    ack: acked.ok ? acked.value : acked.error.kind,
  });
}

async function dropMalformed(options: OutboxOptions, raw: unknown): Promise<void> {
  const ids = DeliveryIds.safeParse(raw);
  options.log.warn('delivery_malformed', { delivery_id: ids.success ? ids.data.id : undefined });
  if (ids.success) {
    await options.coordinator.ack({
      deliveryId: ids.data.id,
      leaseId: ids.data.lease_id,
      outcome: { outcome: 'failed', errorType: 'slack_rejected' },
    });
  }
}
