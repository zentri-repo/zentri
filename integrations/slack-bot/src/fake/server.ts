// SPDX-License-Identifier: Apache-2.0
import { randomBytes } from 'node:crypto';
import { createServer, type IncomingMessage, type ServerResponse } from 'node:http';
import { z } from 'zod';
import { parseJson } from '../json.js';

export interface RecordedCall {
  readonly method: string;
  readonly args: Readonly<Record<string, unknown>>;
  readonly authorized: boolean;
}

export const FailureRequest = z.object({
  method: z.string().min(1),
  count: z.number().int().min(1).max(100).default(1),
  status: z.number().int().min(200).max(599).default(200),
  retry_after: z.number().int().min(0).max(3600).optional(),
  error: z.string().min(1).default('internal_error'),
});
type Failure = z.infer<typeof FailureRequest>;

export interface FakeSlack {
  readonly url: string;
  readonly calls: () => readonly RecordedCall[];
  readonly reset: () => void;
  readonly fail: (failure: z.input<typeof FailureRequest>) => void;
  readonly close: () => Promise<void>;
}

const JSON_FIELDS = new Set(['blocks', 'view', 'attachments', 'metadata']);
const FakeTeam = { team_id: 'T0FAKE0000', user_id: 'U0FAKEBOT0', bot_id: 'B0FAKEBOT0' };
const Args = z.record(z.string(), z.unknown());

export async function startFakeSlack({
  port = 0,
  host = '127.0.0.1',
}: { port?: number; host?: string } = {}): Promise<FakeSlack> {
  const calls: RecordedCall[] = [];
  let failures: Failure[] = [];
  let sequence = 0;

  const nextTs = (): string => {
    sequence += 1;
    return `${Math.floor(Date.now() / 1000)}.${String(sequence).padStart(6, '0')}`;
  };

  const answer = (method: string, args: Readonly<Record<string, unknown>>): unknown => {
    const channel = typeof args['channel'] === 'string' ? args['channel'] : '';
    switch (method) {
      case 'chat.postMessage':
        return { ok: true, channel: channel.replace(/^[UW]/, 'D'), ts: nextTs() };
      case 'chat.update':
        return { ok: true, channel, ts: args['ts'] };
      case 'views.open':
        return { ok: true, view: { id: `V${randomBytes(4).toString('hex').toUpperCase()}` } };
      case 'auth.test':
        return { ok: true, ...FakeTeam };
      default:
        return { ok: false, error: 'unknown_method' };
    }
  };

  const takeFailure = (method: string): Failure | undefined => {
    const failure = failures.find((candidate) => candidate.method === method);
    if (failure === undefined) {
      return undefined;
    }
    failures = failures
      .map((candidate) =>
        candidate === failure ? { ...candidate, count: candidate.count - 1 } : candidate,
      )
      .filter((candidate) => candidate.count > 0);
    return failure;
  };

  const fail = (request: z.input<typeof FailureRequest>): void => {
    failures.push(FailureRequest.parse(request));
  };

  const handle = async (request: IncomingMessage, response: ServerResponse): Promise<void> => {
    const url = new URL(request.url ?? '/', 'http://fake.invalid');
    const body = await readBody(request);
    if (request.method === 'GET' && url.pathname === '/_calls') {
      sendJson(response, 200, { calls });
      return;
    }
    if (request.method === 'POST' && url.pathname === '/_reset') {
      calls.length = 0;
      failures = [];
      sendJson(response, 200, { ok: true });
      return;
    }
    if (request.method === 'POST' && url.pathname === '/_fail') {
      const parsed = FailureRequest.safeParse(parseJson(body));
      if (!parsed.success) {
        sendJson(response, 400, { ok: false, error: 'invalid_failure' });
        return;
      }
      failures.push(parsed.data);
      sendJson(response, 200, { ok: true });
      return;
    }
    const responseId = /^\/response\/([A-Za-z0-9_-]{1,64})$/.exec(url.pathname)?.[1];
    if (request.method === 'POST' && responseId !== undefined) {
      const args = Args.safeParse(parseJson(body));
      calls.push({
        method: 'response_url',
        args: { response_id: responseId, ...(args.success ? args.data : {}) },
        authorized: false,
      });
      response.writeHead(200, { 'content-type': 'text/plain' }).end('ok');
      return;
    }
    const method = /^\/api\/([a-zA-Z.]{1,64})$/.exec(url.pathname)?.[1];
    if (request.method !== 'POST' || method === undefined) {
      sendJson(response, 404, { ok: false, error: 'not_found' });
      return;
    }
    const args = parseArgs(request.headers['content-type'] ?? '', body);
    calls.push({
      method,
      args,
      authorized: /^Bearer \S+$/.test(request.headers.authorization ?? ''),
    });
    const failure = takeFailure(method);
    if (failure === undefined) {
      sendJson(response, 200, answer(method, args));
    } else if (failure.status === 200) {
      sendJson(response, 200, { ok: false, error: failure.error });
    } else {
      response.writeHead(failure.status, {
        'content-type': 'application/json',
        ...(failure.retry_after === undefined
          ? {}
          : { 'retry-after': String(failure.retry_after) }),
      });
      response.end(JSON.stringify({ ok: false, error: failure.error }));
    }
  };

  const server = createServer((request, response) => {
    void handle(request, response);
  });
  await new Promise<void>((resolve, reject) => {
    server.once('error', reject);
    server.listen(port, host, () => {
      server.off('error', reject);
      resolve();
    });
  });
  const address = server.address();
  if (address === null || typeof address === 'string') {
    throw new Error('fake Slack has no TCP address');
  }
  return {
    url: `http://${host}:${address.port}`,
    calls: () => [...calls],
    reset: () => {
      calls.length = 0;
      failures = [];
    },
    fail,
    close: () =>
      new Promise((resolve) => {
        server.close(() => {
          resolve();
        });
        server.closeAllConnections();
      }),
  };
}

function parseArgs(contentType: string, body: string): Record<string, unknown> {
  if (contentType.startsWith('application/json')) {
    const parsed = Args.safeParse(parseJson(body));
    return withoutToken(parsed.success ? parsed.data : {});
  }
  const args: Record<string, unknown> = {};
  for (const [key, value] of new URLSearchParams(body)) {
    args[key] = JSON_FIELDS.has(key) ? parseJson(value) : value;
  }
  return withoutToken(args);
}

function withoutToken(args: Record<string, unknown>): Record<string, unknown> {
  return Object.fromEntries(Object.entries(args).filter(([key]) => key !== 'token'));
}

function readBody(request: IncomingMessage): Promise<string> {
  return new Promise((resolve, reject) => {
    const chunks: Buffer[] = [];
    request.on('data', (chunk: Buffer) => chunks.push(chunk));
    request.on('end', () => {
      resolve(Buffer.concat(chunks).toString('utf8'));
    });
    request.on('error', reject);
  });
}

function sendJson(response: ServerResponse, status: number, body: unknown): void {
  response.writeHead(status, { 'content-type': 'application/json' }).end(JSON.stringify(body));
}
