// SPDX-License-Identifier: Apache-2.0
import type { types } from '@slack/bolt';
import {
  WebAPIHTTPError,
  WebAPIPlatformError,
  WebAPIRateLimitedError,
  WebAPIRequestError,
  type WebClient,
} from '@slack/web-api';

export type Block = types.KnownBlock;
export type ModalView = types.ModalView;

export interface Message {
  readonly text: string;
  readonly blocks: readonly Block[];
}

export interface MessageRef {
  readonly channel: string;
  readonly ts: string;
}

export type Reply =
  | { readonly kind: 'ephemeral'; readonly message: Message }
  | { readonly kind: 'replace'; readonly message: Message };

export type SlackFailure =
  | { readonly kind: 'rate_limited'; readonly retryAfterSeconds: number }
  | { readonly kind: 'unavailable' }
  | { readonly kind: 'timeout' }
  | { readonly kind: 'rejected'; readonly error: string };

export type SlackResult<T> =
  { readonly ok: true; readonly value: T } | { readonly ok: false; readonly failure: SlackFailure };

export interface SlackApi {
  postMessage(args: { channel: string; message: Message }): Promise<SlackResult<MessageRef>>;
  updateMessage(args: { ref: MessageRef; message: Message }): Promise<SlackResult<undefined>>;
  openView(args: { triggerId: string; view: ModalView }): Promise<SlackResult<undefined>>;
  respond(args: { responseUrl: string; reply: Reply }): Promise<SlackResult<undefined>>;
}

const TRANSIENT_PLATFORM_ERRORS = new Set([
  'ratelimited',
  'internal_error',
  'fatal_error',
  'service_unavailable',
  'request_timeout',
]);

const done: SlackResult<undefined> = { ok: true, value: undefined };

export function slackFailure(error: unknown): SlackFailure {
  if (error instanceof WebAPIRateLimitedError) {
    return { kind: 'rate_limited', retryAfterSeconds: Math.max(1, error.retryAfter) };
  }
  if (error instanceof WebAPIPlatformError) {
    const code = error.data.error;
    return TRANSIENT_PLATFORM_ERRORS.has(code)
      ? { kind: 'unavailable' }
      : { kind: 'rejected', error: code };
  }
  if (error instanceof WebAPIHTTPError) {
    return statusFailure(error.statusCode, retryAfter(error.headers['retry-after']));
  }
  if (error instanceof WebAPIRequestError) {
    return isTimeout(error.original) ? { kind: 'timeout' } : { kind: 'unavailable' };
  }
  return isTimeout(error) ? { kind: 'timeout' } : { kind: 'unavailable' };
}

function statusFailure(status: number, retryAfterSeconds: number): SlackFailure {
  if (status === 429) {
    return { kind: 'rate_limited', retryAfterSeconds };
  }
  if (status === 408) {
    return { kind: 'timeout' };
  }
  return status >= 500 ? { kind: 'unavailable' } : { kind: 'rejected', error: `http_${status}` };
}

function retryAfter(header: string | null | undefined): number {
  const seconds = Number(header);
  return Number.isFinite(seconds) && seconds >= 1 ? Math.ceil(seconds) : 1;
}

function isTimeout(error: unknown): boolean {
  return error instanceof Error && (error.name === 'TimeoutError' || error.name === 'AbortError');
}

async function attempt<T>(call: () => Promise<T>): Promise<SlackResult<T>> {
  try {
    return { ok: true, value: await call() };
  } catch (error) {
    return { ok: false, failure: slackFailure(error) };
  }
}

function replyBody(reply: Reply): Record<string, unknown> {
  const { text, blocks } = reply.message;
  switch (reply.kind) {
    case 'ephemeral':
      return { response_type: 'ephemeral', replace_original: false, text, blocks };
    case 'replace':
      return { replace_original: true, text, blocks };
  }
}

export function webSlackApi({
  client,
  responseOrigin,
  timeoutMs = 10_000,
}: {
  client: WebClient;
  responseOrigin: string;
  timeoutMs?: number;
}): SlackApi {
  return {
    postMessage: ({ channel, message }) =>
      attempt(async () => {
        const result = await client.chat.postMessage({
          channel,
          text: message.text,
          blocks: [...message.blocks],
          unfurl_links: false,
          unfurl_media: false,
        });
        return { channel: result.channel ?? channel, ts: result.ts ?? '' };
      }),
    updateMessage: ({ ref, message }) =>
      attempt(async () => {
        await client.chat.update({
          channel: ref.channel,
          ts: ref.ts,
          text: message.text,
          blocks: [...message.blocks],
        });
        return undefined;
      }),
    openView: ({ triggerId, view }) =>
      attempt(async () => {
        await client.views.open({ trigger_id: triggerId, view });
        return undefined;
      }),
    respond: async ({ responseUrl, reply }) => {
      if (URL.parse(responseUrl)?.origin !== responseOrigin) {
        return { ok: false, failure: { kind: 'rejected', error: 'response_url_not_allowed' } };
      }
      let response: Response;
      try {
        response = await fetch(responseUrl, {
          method: 'POST',
          headers: { 'content-type': 'application/json' },
          body: JSON.stringify(replyBody(reply)),
          redirect: 'error',
          signal: AbortSignal.timeout(timeoutMs),
        });
        await response.body?.cancel();
      } catch (error) {
        return { ok: false, failure: slackFailure(error) };
      }
      return response.ok
        ? done
        : {
            ok: false,
            failure: statusFailure(
              response.status,
              retryAfter(response.headers.get('retry-after')),
            ),
          };
    },
  };
}
