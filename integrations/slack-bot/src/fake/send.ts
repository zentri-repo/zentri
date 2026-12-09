// SPDX-License-Identifier: Apache-2.0
import { randomUUID } from 'node:crypto';
import { readFileSync } from 'node:fs';
import { pathToFileURL } from 'node:url';
import { parseArgs } from 'node:util';
import { sign } from '../verify.js';

export interface Actor {
  readonly team: string;
  readonly user: string;
  readonly responseUrl: string;
}

export function commandBody({
  team,
  user,
  responseUrl,
  command = '/zentri',
  text,
}: Actor & { command?: string; text: string }): string {
  return new URLSearchParams({
    token: 'unused',
    team_id: team,
    user_id: user,
    command,
    text,
    response_url: responseUrl,
    trigger_id: `trigger-${randomUUID()}`,
    channel_id: 'C0FAKE0000',
  }).toString();
}

export function actionBody({
  team,
  user,
  responseUrl,
  actionId,
  value,
  channel = 'D0FAKE0000',
  ts = '1700000000.000100',
  blocks = [],
}: Actor & {
  actionId: string;
  value: string;
  channel?: string;
  ts?: string;
  blocks?: readonly unknown[];
}): string {
  return payloadBody({
    type: 'block_actions',
    team: { id: team },
    user: { id: user, team_id: team },
    api_app_id: 'A0FAKE0000',
    trigger_id: `trigger-${randomUUID()}`,
    response_url: responseUrl,
    container: { type: 'message', channel_id: channel, message_ts: ts },
    channel: { id: channel },
    message: { type: 'message', ts, blocks },
    actions: [{ type: 'button', action_id: actionId, value, block_id: 'b', action_ts: ts }],
  });
}

/** shortcutBody is a message shortcut on a message with text, as Slack sends it. */
export function shortcutBody({
  team,
  user,
  responseUrl,
  callbackId = 'zentri_add_context',
  text,
  channel = 'C0FAKE0000',
  ts = '1700000000.000200',
}: Actor & { callbackId?: string; text: string; channel?: string; ts?: string }): string {
  return payloadBody({
    type: 'message_action',
    team: { id: team },
    user: { id: user, team_id: team },
    api_app_id: 'A0FAKE0000',
    callback_id: callbackId,
    trigger_id: `trigger-${randomUUID()}`,
    response_url: responseUrl,
    action_ts: ts,
    message_ts: ts,
    channel: { id: channel },
    message: { type: 'message', user: 'U0AUTHOR00', ts, text },
  });
}

export type ViewValues = Readonly<Record<string, Readonly<Record<string, unknown>>>>;

export function viewBody({
  team,
  user,
  callbackId = 'zentri_answer_view',
  metadata,
  value = '',
  values = { answer: { text: { type: 'plain_text_input', value } } },
}: Omit<Actor, 'responseUrl'> & {
  callbackId?: string;
  metadata: string;
  value?: string;
  values?: ViewValues;
}): string {
  return payloadBody({
    type: 'view_submission',
    team: { id: team },
    user: { id: user, team_id: team },
    api_app_id: 'A0FAKE0000',
    trigger_id: `trigger-${randomUUID()}`,
    view: {
      id: 'V0FAKE0000',
      type: 'modal',
      callback_id: callbackId,
      private_metadata: metadata,
      state: { values },
    },
  });
}

function payloadBody(payload: unknown): string {
  return new URLSearchParams({ payload: JSON.stringify(payload) }).toString();
}

export interface SendOptions {
  readonly bot: string;
  readonly secret: string;
  readonly body: string;
  readonly forge?: boolean;
  readonly skewSeconds?: number;
  readonly replay?: boolean;
  readonly now?: () => number;
}

export interface Sent {
  readonly status: number;
  readonly body: string;
}

export async function send({
  bot,
  secret,
  body,
  forge = false,
  skewSeconds = 0,
  replay = false,
  now = Date.now,
}: SendOptions): Promise<readonly Sent[]> {
  const timestamp = Math.floor(now() / 1000) + skewSeconds;
  const signature = sign({ secret: forge ? `${secret}-forged` : secret, timestamp, body });
  const post = async (): Promise<Sent> => {
    const response = await fetch(bot, {
      method: 'POST',
      headers: {
        'content-type': 'application/x-www-form-urlencoded',
        'x-slack-request-timestamp': String(timestamp),
        'x-slack-signature': signature,
      },
      body,
      redirect: 'error',
    });
    return { status: response.status, body: await response.text() };
  };
  const first = await post();
  return replay ? [first, await post()] : [first];
}

const USAGE = `usage: send.js <command|action|view> --bot URL --secret-file PATH --team T.. --user U..
  command: --text TEXT [--command /zentri]
  action:  --action-id ID --value VALUE [--channel D..] [--ts TS]
  view:    --metadata JSON --value TEXT
  common:  --slack URL | --response-url URL, --forge, --skew SECONDS, --replay`;

async function cli(argv: readonly string[]): Promise<number> {
  const { values, positionals } = parseArgs({
    args: [...argv],
    allowPositionals: true,
    strict: true,
    options: {
      bot: { type: 'string' },
      'secret-file': { type: 'string' },
      team: { type: 'string' },
      user: { type: 'string' },
      slack: { type: 'string' },
      'response-url': { type: 'string' },
      text: { type: 'string', default: 'help' },
      command: { type: 'string', default: '/zentri' },
      'action-id': { type: 'string' },
      value: { type: 'string', default: '' },
      channel: { type: 'string' },
      ts: { type: 'string' },
      metadata: { type: 'string', default: '{}' },
      forge: { type: 'boolean', default: false },
      skew: { type: 'string', default: '0' },
      replay: { type: 'boolean', default: false },
    },
  });
  const [kind] = positionals;
  const { bot, team, user } = values;
  const secretFile = values['secret-file'];
  if (bot === undefined || secretFile === undefined || team === undefined || user === undefined) {
    process.stderr.write(`${USAGE}\n`);
    return 2;
  }
  const secret = readFileSync(secretFile, 'utf8').trim();
  const responseUrl =
    values['response-url'] ??
    (values.slack === undefined
      ? 'https://hooks.slack.com/commands/unused'
      : `${values.slack.replace(/\/$/, '')}/response/${randomUUID()}`);
  const actor = { team, user, responseUrl };
  let body: string;
  switch (kind ?? '') {
    case 'command':
      body = commandBody({ ...actor, command: values.command, text: values.text });
      break;
    case 'action': {
      const actionId = values['action-id'];
      if (actionId === undefined) {
        process.stderr.write(`${USAGE}\n`);
        return 2;
      }
      body = actionBody({
        ...actor,
        actionId,
        value: values.value,
        ...(values.channel === undefined ? {} : { channel: values.channel }),
        ...(values.ts === undefined ? {} : { ts: values.ts }),
      });
      break;
    }
    case 'view':
      body = viewBody({ team, user, metadata: values.metadata, value: values.value });
      break;
    default:
      process.stderr.write(`${USAGE}\n`);
      return 2;
  }
  const skewSeconds = Number.parseInt(values.skew, 10);
  const results = await send({
    bot,
    secret,
    body,
    forge: values.forge,
    skewSeconds: Number.isSafeInteger(skewSeconds) ? skewSeconds : 0,
    replay: values.replay,
  });
  for (const result of results) {
    process.stdout.write(`${JSON.stringify({ ...result, response_url: responseUrl })}\n`);
  }
  return 0;
}

const entry = process.argv[1];
if (entry !== undefined && import.meta.url === pathToFileURL(entry).href) {
  process.exitCode = await cli(process.argv.slice(2));
}
