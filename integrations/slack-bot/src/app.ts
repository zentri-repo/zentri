// SPDX-License-Identifier: Apache-2.0
import { randomUUID } from 'node:crypto';
import { App, LogLevel, type Logger as BoltLogger, type Receiver } from '@slack/bolt';
import { z } from 'zod';
import type { Config } from './config.js';
import { Resolution, type SlackUser } from './coordinator.js';
import { handleCommand } from './handlers/commands.js';
import { handleContextShortcut, handleContextSubmit } from './handlers/context.js';
import type { Deps } from './handlers/deps.js';
import { handleReview } from './handlers/decisions.js';
import { handleDispatch } from './handlers/dispatch.js';
import { AnswerMetadata, handleAnswerClick, handleAnswerSubmit } from './handlers/questions.js';
import { handleResolve } from './handlers/request.js';
import { parseJson } from './json.js';
import type { Logger } from './log.js';
import {
  ACTION,
  ANSWER_VIEW,
  CONTEXT_SHORTCUT,
  CONTEXT_VIEW,
  questionTextOf,
  RESOLVE_ACTION,
} from './render.js';
import type { Message } from './slack.js';
import { teamIdOf } from './verify.js';

const SLASH_COMMAND = '/zentri';

const RequestContext = z.object({ requestId: z.string().catch(() => randomUUID()) });

const CommandBody = z.object({
  user_id: z.string().min(1),
  text: z.string().default(''),
  response_url: z.string().min(1),
});

const ActionBody = z.object({
  user: z.object({ id: z.string().min(1) }),
  trigger_id: z.string().default(''),
  response_url: z.string().default(''),
  container: z
    .object({ channel_id: z.string().optional(), message_ts: z.string().optional() })
    .optional(),
  message: z.object({ blocks: z.unknown() }).optional(),
  actions: z.array(z.object({ action_id: z.string(), value: z.string().default('') })).min(1),
});

// MessageShortcutBody keeps only the message's text: files, attachments,
// the channel and the timestamps are dropped here (ADR-0024 F3).
const MessageShortcutBody = z.object({
  user: z.object({ id: z.string().min(1) }),
  trigger_id: z.string().min(1),
  response_url: z.string().min(1),
  message: z.object({ text: z.string().default('') }),
});

const InputState = z.object({
  value: z.string().nullish(),
  selected_option: z.object({ value: z.string() }).nullish(),
});

const ViewBody = z.object({
  user: z.object({ id: z.string().min(1) }),
  view: z.object({
    private_metadata: z.string(),
    state: z.object({
      values: z.record(z.string(), z.record(z.string(), InputState)),
    }),
  }),
});

export interface AppOptions {
  readonly config: Pick<Config, 'botToken' | 'botId' | 'botUserId' | 'teamId' | 'slackApiUrl'>;
  readonly deps: Deps;
  readonly receiver: Receiver;
}

export function createApp({ config, deps, receiver }: AppOptions): App {
  const { log } = deps;
  const app = new App({
    token: config.botToken.reveal(),
    botId: config.botId,
    botUserId: config.botUserId,
    receiver,
    logger: boltLogger(log),
    convoStore: false,
    ...(config.slackApiUrl === undefined
      ? {}
      : { clientOptions: { slackApiUrl: config.slackApiUrl } }),
  });

  const userOf = (userId: string): SlackUser => ({ teamId: config.teamId, userId });
  const requestIdOf = (context: unknown): string => {
    const parsed = RequestContext.safeParse(context);
    return parsed.success ? parsed.data.requestId : randomUUID();
  };
  const malformed = (kind: string, requestId: string): void => {
    log.warn('slack_payload_malformed', { request_id: requestId, kind });
  };

  app.use(async ({ body, next }) => {
    if (teamIdOf(body) === config.teamId) {
      await next();
      return;
    }
    log.warn('slack_request_rejected', { reason: 'wrong_team' });
  });

  app.command(SLASH_COMMAND, async ({ body, ack, context }) => {
    const requestId = requestIdOf(context);
    const parsed = CommandBody.safeParse(body);
    if (!parsed.success) {
      await ack();
      malformed('command', requestId);
      return;
    }
    await handleCommand(
      deps,
      {
        user: userOf(parsed.data.user_id),
        requestId,
        text: parsed.data.text,
        responseUrl: parsed.data.response_url,
      },
      (message) => ack(message === undefined ? undefined : ephemeral(message)),
    );
  });

  app.action(RESOLVE_ACTION, async ({ body, ack, context }) => {
    const requestId = requestIdOf(context);
    const parsed = ActionBody.safeParse(body);
    const resolution = Resolution.safeParse(
      RESOLVE_ACTION.exec(parsed.data?.actions[0]?.action_id ?? '')?.[1],
    );
    const action = parsed.data?.actions[0];
    if (!parsed.success || !resolution.success || action === undefined) {
      await ack();
      malformed('resolve', requestId);
      return;
    }
    await handleResolve(
      deps,
      {
        user: userOf(parsed.data.user.id),
        requestId,
        responseUrl: parsed.data.response_url,
        key: action.value,
        resolution: resolution.data,
      },
      () => ack(),
    );
  });

  app.action(ACTION.answer, async ({ body, ack, context }) => {
    const requestId = requestIdOf(context);
    const parsed = ActionBody.safeParse(body);
    const action = parsed.data?.actions[0];
    if (!parsed.success || action === undefined || action.value === '') {
      await ack();
      malformed('answer', requestId);
      return;
    }
    const { channel_id: channel, message_ts: ts } = parsed.data.container ?? {};
    await handleAnswerClick(
      deps,
      {
        user: userOf(parsed.data.user.id),
        requestId,
        questionId: action.value,
        triggerId: parsed.data.trigger_id,
        question: questionTextOf(parsed.data.message?.blocks),
        message: channel === undefined || ts === undefined ? undefined : { channel, ts },
      },
      () => ack(),
    );
  });

  for (const [actionId, verdict] of [
    [ACTION.approve, 'approved'],
    [ACTION.reject, 'rejected'],
  ] as const) {
    app.action(actionId, async ({ body, ack, context }) => {
      const requestId = requestIdOf(context);
      const parsed = ActionBody.safeParse(body);
      const action = parsed.data?.actions[0];
      if (!parsed.success || action === undefined || action.value === '') {
        await ack();
        malformed(verdict, requestId);
        return;
      }
      await handleReview(
        deps,
        {
          user: userOf(parsed.data.user.id),
          requestId,
          decisionId: action.value,
          verdict,
          responseUrl: parsed.data.response_url,
        },
        () => ack(),
      );
    });
  }

  app.action(ACTION.dispatch, async ({ body, ack, context }) => {
    const requestId = requestIdOf(context);
    const parsed = ActionBody.safeParse(body);
    const action = parsed.data?.actions[0];
    if (!parsed.success || action === undefined || action.value === '') {
      await ack();
      malformed('dispatch', requestId);
      return;
    }
    await handleDispatch(
      deps,
      {
        user: userOf(parsed.data.user.id),
        requestId,
        intentId: action.value,
        responseUrl: parsed.data.response_url,
      },
      () => ack(),
    );
  });

  app.view(ANSWER_VIEW.callbackId, async ({ body, ack, context }) => {
    const requestId = requestIdOf(context);
    const parsed = ViewBody.safeParse(body);
    const metadata = AnswerMetadata.safeParse(
      parsed.success ? parseJson(parsed.data.view.private_metadata) : undefined,
    );
    if (!parsed.success || !metadata.success) {
      await ack();
      malformed('answer_view', requestId);
      return;
    }
    const { question_id: questionId, channel, ts } = metadata.data;
    await handleAnswerSubmit(
      deps,
      {
        user: userOf(parsed.data.user.id),
        requestId,
        questionId,
        message: channel === undefined || ts === undefined ? undefined : { channel, ts },
        text:
          parsed.data.view.state.values[ANSWER_VIEW.blockId]?.[ANSWER_VIEW.actionId]?.value ?? '',
      },
      (error) =>
        error === undefined
          ? ack()
          : ack({ response_action: 'errors', errors: { [ANSWER_VIEW.blockId]: error } }),
    );
  });

  app.shortcut(CONTEXT_SHORTCUT, async ({ body, ack, context }) => {
    const requestId = requestIdOf(context);
    const parsed = MessageShortcutBody.safeParse(body);
    if (!parsed.success) {
      await ack();
      malformed('context_shortcut', requestId);
      return;
    }
    await handleContextShortcut(
      deps,
      {
        user: userOf(parsed.data.user.id),
        requestId,
        triggerId: parsed.data.trigger_id,
        responseUrl: parsed.data.response_url,
        text: parsed.data.message.text,
      },
      () => ack(),
    );
  });

  app.view(CONTEXT_VIEW.callbackId, async ({ body, ack, context }) => {
    const requestId = requestIdOf(context);
    const parsed = ViewBody.safeParse(body);
    const values = parsed.data?.view.state.values;
    const projectId =
      values?.[CONTEXT_VIEW.projectBlockId]?.[CONTEXT_VIEW.projectActionId]?.selected_option?.value;
    if (!parsed.success || projectId === undefined || parsed.data.view.private_metadata === '') {
      await ack();
      malformed('context_view', requestId);
      return;
    }
    await handleContextSubmit(
      deps,
      {
        user: userOf(parsed.data.user.id),
        requestId,
        key: parsed.data.view.private_metadata,
        projectId,
        title: values?.[CONTEXT_VIEW.titleBlockId]?.[CONTEXT_VIEW.titleActionId]?.value ?? '',
      },
      (error) =>
        error === undefined
          ? ack()
          : ack({ response_action: 'errors', errors: { [CONTEXT_VIEW.titleBlockId]: error } }),
    );
  });

  app.error((error) => {
    log.error('slack_listener_failed', { error: error.code });
    return Promise.resolve();
  });

  return app;
}

function ephemeral(message: Message) {
  return { response_type: 'ephemeral' as const, text: message.text, blocks: [...message.blocks] };
}

const TOKEN_PATTERN = /\b(?:xox[a-z]|xapp)-[A-Za-z0-9-]+/g;

export function boltLogger(log: Logger): BoltLogger {
  let level = LogLevel.WARN;
  const emit =
    (severity: 'warn' | 'error') =>
    (...messages: unknown[]): void => {
      const text = messages
        .map((part) => (part instanceof Error ? part.name : String(part)))
        .join(' ')
        .replaceAll(TOKEN_PATTERN, '[redacted]')
        .slice(0, 300);
      log[severity]('bolt', { message: text });
    };
  return {
    debug: () => undefined,
    info: () => undefined,
    warn: emit('warn'),
    error: emit('error'),
    setLevel: (next) => {
      level = next;
    },
    getLevel: () => level,
    setName: () => undefined,
  };
}
