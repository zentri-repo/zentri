// SPDX-License-Identifier: Apache-2.0
import { z } from 'zod';
import type { Secret } from './config.js';
import type { Logger } from './log.js';

export interface SlackUser {
  readonly teamId: string;
  readonly userId: string;
}

export const RESOLUTIONS = [
  'merge',
  'queue',
  'run_anyway',
  'fork',
  'join_as_watcher',
  'escalate',
] as const;
export const Resolution = z.enum(RESOLUTIONS);
export type Resolution = z.infer<typeof Resolution>;

const knownResolutions = z.array(z.unknown()).transform((values) =>
  values.flatMap((value) => {
    const parsed = Resolution.safeParse(value);
    return parsed.success ? [parsed.data] : [];
  }),
);

const Candidate = z.object({
  intent_id: z.string(),
  status: z.string(),
  user_handle: z.string().nullish(),
  summary: z.string().nullish(),
  own: z.boolean().optional(),
});

const IntentCheck = z.object({
  classification: z.enum(['new', 'partial_overlap', 'already_done', 'active_duplicate']),
  candidates: z.array(Candidate),
  choices: knownResolutions,
  default_choice: Resolution.nullish().catch(null),
  degraded: z.boolean().optional(),
});
export type IntentCheck = z.infer<typeof IntentCheck>;
export type Classification = IntentCheck['classification'];

const Intent = z.object({ id: z.string(), status: z.string(), summary: z.string().nullish() });

const Registered = z.discriminatedUnion('registered', [
  z.object({ registered: z.literal(true), intent: Intent, check: IntentCheck }),
  z.object({
    registered: z.literal(false),
    reason: z.string().optional(),
    check: IntentCheck,
  }),
]);
export type Registration = z.infer<typeof Registered>;

const Project = z.object({ id: z.string(), name: z.string() });
export type Project = z.infer<typeof Project>;
const Projects = z.object({ projects: z.array(Project) });

const Linked = z.object({
  user: z.object({ id: z.string(), handle: z.string(), role: z.string() }),
  replaced: z.boolean(),
});
export type Linked = z.infer<typeof Linked>;

const Question = z.object({
  id: z.string(),
  text: z.string(),
  status: z.string(),
  answer: z.object({ text: z.string().nullish() }).nullish(),
});
export type Question = z.infer<typeof Question>;

const Decision = z.object({
  id: z.string(),
  title: z.string(),
  status: z.string(),
  review: z.object({ verdict: z.string() }).nullish(),
});
export type Decision = z.infer<typeof Decision>;
export type Verdict = 'approved' | 'rejected';

const Dispatched = z.object({
  intent_id: z.string(),
  dispatch: z.string(),
  agent: z.string(),
});
export type Dispatched = z.infer<typeof Dispatched>;

const Me = z.object({ handle: z.string().min(1) });

const ContextDocument = z.object({ id: z.string(), title: z.string(), redacted: z.boolean() });
export type ContextDocument = z.infer<typeof ContextDocument>;

const Lease = z.object({ deliveries: z.array(z.unknown()) });

const Acked = z.object({ status: z.string() });

export type AckOutcome =
  | { readonly outcome: 'delivered' }
  | {
      readonly outcome: 'retry';
      readonly errorType: DeliveryErrorType;
      readonly retryAfterSeconds?: number;
    }
  | { readonly outcome: 'failed'; readonly errorType: DeliveryErrorType };

export type DeliveryErrorType =
  'slack_rate_limited' | 'slack_unavailable' | 'slack_rejected' | 'timeout';

const ErrorBody = z.union([
  z.object({ error: z.object({ code: z.string(), message: z.string().optional() }) }),
  z.object({ code: z.string(), message: z.string().optional() }),
]);

export type CoordinatorError =
  | { readonly kind: 'not_linked' }
  | { readonly kind: 'rate_limited'; readonly retryAfterSeconds: number }
  | {
      readonly kind: 'refused';
      readonly status: number;
      readonly code: string;
      readonly message: string;
    }
  | {
      readonly kind: 'unavailable';
      readonly reason: 'network' | 'timeout' | 'server_error' | 'bad_response';
    };

export type CoordinatorResult<T> =
  | { readonly ok: true; readonly value: T }
  | { readonly ok: false; readonly error: CoordinatorError };

type Sent =
  | {
      readonly ok: true;
      readonly status: number;
      readonly json: unknown;
      readonly retryAfter: string | null;
    }
  | { readonly ok: false; readonly error: CoordinatorError };

interface Call {
  readonly route: string;
  readonly method: 'GET' | 'POST' | 'DELETE';
  readonly path: string;
  readonly as?: SlackUser;
  readonly body?: unknown;
  readonly timeoutMs?: number;
}

const unavailable = (reason: Extract<CoordinatorError, { kind: 'unavailable' }>['reason']) =>
  ({ ok: false, error: { kind: 'unavailable', reason } }) as const;

export class Coordinator {
  readonly #baseUrl: URL;
  readonly #token: Secret;
  readonly #timeoutMs: number;
  readonly #log: Logger;

  constructor({
    baseUrl,
    token,
    log,
    timeoutMs = 10_000,
  }: {
    baseUrl: URL;
    token: Secret;
    log: Logger;
    timeoutMs?: number;
  }) {
    this.#baseUrl = baseUrl;
    this.#token = token;
    this.#log = log;
    this.#timeoutMs = timeoutMs;
  }

  link(as: SlackUser, code: string): Promise<CoordinatorResult<Linked>> {
    return this.#expect(Linked, {
      route: 'slack.link',
      method: 'POST',
      path: 'v1/integrations/slack/links',
      as,
      body: { code },
    });
  }

  async unlink(as: SlackUser): Promise<CoordinatorResult<undefined>> {
    const sent = await this.#send({
      route: 'slack.unlink',
      method: 'DELETE',
      path: 'v1/me/slack-link',
      as,
    });
    return sent.ok && isSuccess(sent.status)
      ? { ok: true, value: undefined }
      : this.#failure('slack.unlink', sent);
  }

  async projects(as: SlackUser): Promise<CoordinatorResult<readonly Project[]>> {
    const result = await this.#expect(Projects, {
      route: 'projects.list',
      method: 'GET',
      path: 'v1/projects',
      as,
    });
    return result.ok ? { ok: true, value: result.value.projects } : result;
  }

  checkIntent(
    as: SlackUser,
    { projectId, prompt }: { projectId: string; prompt: string },
  ): Promise<CoordinatorResult<IntentCheck>> {
    return this.#expect(IntentCheck, {
      route: 'intents.check',
      method: 'POST',
      path: `v1/projects/${encodeURIComponent(projectId)}/intents/check`,
      as,
      body: { prompt },
    });
  }

  async registerIntent(
    as: SlackUser,
    {
      projectId,
      prompt,
      resolution,
    }: { projectId: string; prompt: string; resolution: Resolution | undefined },
  ): Promise<CoordinatorResult<Registration>> {
    const route = 'intents.create';
    const sent = await this.#send({
      route,
      method: 'POST',
      path: `v1/projects/${encodeURIComponent(projectId)}/intents`,
      as,
      body: resolution === undefined ? { prompt } : { prompt, resolution },
    });
    if (sent.ok && (isSuccess(sent.status) || sent.status === 409)) {
      const parsed = Registered.safeParse(sent.json);
      if (parsed.success) {
        return { ok: true, value: parsed.data };
      }
    }
    return this.#failure(route, sent);
  }

  answer(
    as: SlackUser,
    { questionId, text, timeoutMs }: { questionId: string; text: string; timeoutMs?: number },
  ): Promise<CoordinatorResult<Question>> {
    return this.#expect(Question, {
      route: 'questions.answer',
      method: 'POST',
      path: `v1/questions/${encodeURIComponent(questionId)}/answer`,
      as,
      body: { text },
      ...(timeoutMs === undefined ? {} : { timeoutMs }),
    });
  }

  review(
    as: SlackUser,
    { decisionId, verdict }: { decisionId: string; verdict: Verdict },
  ): Promise<CoordinatorResult<Decision>> {
    return this.#expect(Decision, {
      route: 'decisions.review',
      method: 'POST',
      path: `v1/decisions/${encodeURIComponent(decisionId)}/review`,
      as,
      body: { verdict },
    });
  }

  /** dispatch approves a queued intent for a runner, as the linked user, with the default agent. */
  dispatch(
    as: SlackUser,
    { intentId }: { intentId: string },
  ): Promise<CoordinatorResult<Dispatched>> {
    return this.#expect(Dispatched, {
      route: 'intents.dispatch',
      method: 'POST',
      path: `v1/intents/${encodeURIComponent(intentId)}/dispatch`,
      as,
      body: { agent: 'claude' },
    });
  }

  /** handle returns the Zentri handle of the linked user. */
  async handle(as: SlackUser): Promise<CoordinatorResult<string>> {
    const result = await this.#expect(Me, { route: 'me.read', method: 'GET', path: 'v1/me', as });
    return result.ok ? { ok: true, value: result.value.handle } : result;
  }

  /** addContext adds a document to a project's knowledge base, as the linked user. */
  addContext(
    as: SlackUser,
    { projectId, title, body }: { projectId: string; title: string; body: string },
  ): Promise<CoordinatorResult<ContextDocument>> {
    return this.#expect(ContextDocument, {
      route: 'context.add',
      method: 'POST',
      path: `v1/projects/${encodeURIComponent(projectId)}/context`,
      as,
      body: { title, body },
    });
  }

  async lease({
    max,
    leaseSeconds,
  }: {
    max: number;
    leaseSeconds: number;
  }): Promise<CoordinatorResult<readonly unknown[]>> {
    const result = await this.#expect(Lease, {
      route: 'slack.deliveries.lease',
      method: 'POST',
      path: 'v1/integrations/slack/deliveries/lease',
      body: { max, lease_seconds: leaseSeconds },
    });
    return result.ok ? { ok: true, value: result.value.deliveries } : result;
  }

  async ack({
    deliveryId,
    leaseId,
    outcome,
  }: {
    deliveryId: string;
    leaseId: string;
    outcome: AckOutcome;
  }): Promise<CoordinatorResult<string>> {
    const result = await this.#expect(Acked, {
      route: 'slack.deliveries.ack',
      method: 'POST',
      path: `v1/integrations/slack/deliveries/${encodeURIComponent(deliveryId)}/ack`,
      body: { lease_id: leaseId, ...ackBody(outcome) },
    });
    return result.ok ? { ok: true, value: result.value.status } : result;
  }

  async #expect<T>(schema: z.ZodType<T>, call: Call): Promise<CoordinatorResult<T>> {
    const sent = await this.#send(call);
    if (sent.ok && isSuccess(sent.status)) {
      const parsed = schema.safeParse(sent.json);
      if (parsed.success) {
        return { ok: true, value: parsed.data };
      }
    }
    return this.#failure(call.route, sent);
  }

  #failure(route: string, sent: Sent): { ok: false; error: CoordinatorError } {
    const error = sent.ok ? errorFrom(sent) : sent.error;
    const fields = { route, status: sent.ok ? sent.status : undefined };
    switch (error.kind) {
      case 'unavailable':
        this.#log.warn('coordinator_unavailable', { ...fields, reason: error.reason });
        break;
      case 'refused':
        this.#log.info('coordinator_refused', { ...fields, code: error.code });
        break;
      case 'not_linked':
        this.#log.info('coordinator_refused', { ...fields, code: 'slack_user_not_linked' });
        break;
      case 'rate_limited':
        this.#log.warn('coordinator_rate_limited', {
          ...fields,
          retry_after_seconds: error.retryAfterSeconds,
        });
        break;
    }
    return { ok: false, error };
  }

  async #send({ method, path, as, body, timeoutMs }: Call): Promise<Sent> {
    const headers: Record<string, string> = {
      authorization: `Bearer ${this.#token.reveal()}`,
      accept: 'application/json',
    };
    if (as !== undefined) {
      headers['zentri-slack-user'] = `${as.teamId}:${as.userId}`;
    }
    if (body !== undefined) {
      headers['content-type'] = 'application/json';
    }
    let response: Response;
    try {
      response = await fetch(new URL(path, this.#baseUrl), {
        method,
        headers,
        redirect: 'error',
        signal: AbortSignal.timeout(timeoutMs ?? this.#timeoutMs),
        ...(body === undefined ? {} : { body: JSON.stringify(body) }),
      });
    } catch (error) {
      return unavailable(isTimeout(error) ? 'timeout' : 'network');
    }
    const retryAfter = response.headers.get('retry-after');
    try {
      const text = await response.text();
      const json: unknown = text === '' ? null : JSON.parse(text);
      return { ok: true, status: response.status, json, retryAfter };
    } catch (error) {
      return isTimeout(error)
        ? unavailable('timeout')
        : { ok: true, status: response.status, json: undefined, retryAfter };
    }
  }
}

function isSuccess(status: number): boolean {
  return status >= 200 && status < 300;
}

function isTimeout(error: unknown): boolean {
  return error instanceof Error && (error.name === 'TimeoutError' || error.name === 'AbortError');
}

// MAX_RETRY_AFTER_SECONDS caps the wait the bot shows a person, whatever the
// header says.
const MAX_RETRY_AFTER_SECONDS = 3600;

// retryAfterSeconds reads a Retry-After header in seconds. The coordinator
// sends whole seconds. Anything else, such as an HTTP date, reads as 1.
function retryAfterSeconds(header: string | null): number {
  const seconds = header !== null && /^\d{1,9}$/.test(header.trim()) ? Number(header.trim()) : 1;
  return Math.min(MAX_RETRY_AFTER_SECONDS, Math.max(1, seconds));
}

function errorFrom({ status, json, retryAfter }: Extract<Sent, { ok: true }>): CoordinatorError {
  if (isSuccess(status)) {
    return { kind: 'unavailable', reason: 'bad_response' };
  }
  if (status === 429) {
    return { kind: 'rate_limited', retryAfterSeconds: retryAfterSeconds(retryAfter) };
  }
  if (status >= 500) {
    return { kind: 'unavailable', reason: 'server_error' };
  }
  const parsed = ErrorBody.safeParse(json);
  const { code, message } = parsed.success
    ? 'error' in parsed.data
      ? parsed.data.error
      : parsed.data
    : { code: `http_${status}`, message: undefined };
  if (status === 403 && code === 'slack_user_not_linked') {
    return { kind: 'not_linked' };
  }
  return { kind: 'refused', status, code, message: message ?? '' };
}

function ackBody(outcome: AckOutcome): Record<string, unknown> {
  switch (outcome.outcome) {
    case 'delivered':
      return { outcome: 'delivered' };
    case 'retry':
      return {
        outcome: 'retry',
        error_type: outcome.errorType,
        ...(outcome.retryAfterSeconds === undefined
          ? {}
          : { retry_after_seconds: outcome.retryAfterSeconds }),
      };
    case 'failed':
      return { outcome: 'failed', error_type: outcome.errorType };
  }
}
