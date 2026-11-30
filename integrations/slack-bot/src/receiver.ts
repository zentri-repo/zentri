// SPDX-License-Identifier: Apache-2.0
import { randomUUID } from 'node:crypto';
import { createServer, type IncomingMessage, type Server, type ServerResponse } from 'node:http';
import type { AddressInfo } from 'node:net';
import type { App, Receiver } from '@slack/bolt';
import { z } from 'zod';
import { parseJson } from './json.js';
import type { Logger } from './log.js';
import { type RequestVerifier, teamIdOf } from './verify.js';

export const BODY_LIMIT_BYTES = 256 * 1024;
export const ACK_TIMEOUT_MS = 2900;

const Payload = z.record(z.string(), z.unknown());

export interface HttpReceiverOptions {
  readonly verifier: RequestVerifier;
  readonly teamId: string;
  readonly port: number;
  readonly host?: string;
  readonly path?: string;
  readonly log: Logger;
  readonly ackTimeoutMs?: number;
}

type Parsed =
  | { readonly kind: 'ssl_check' }
  | { readonly kind: 'event'; readonly body: Record<string, unknown> }
  | { readonly kind: 'invalid' };

export class HttpReceiver implements Receiver {
  readonly #options: HttpReceiverOptions;
  readonly #server: Server;
  #app: App | undefined;

  constructor(options: HttpReceiverOptions) {
    this.#options = options;
    this.#server = createServer((request, response) => {
      void this.#handle(request, response);
    });
  }

  init(app: App): void {
    this.#app = app;
  }

  start(): Promise<AddressInfo> {
    const { port, host = '0.0.0.0' } = this.#options;
    return new Promise((resolve, reject) => {
      this.#server.once('error', reject);
      this.#server.listen(port, host, () => {
        this.#server.off('error', reject);
        const address = this.#server.address();
        if (address === null || typeof address === 'string') {
          reject(new Error('server has no TCP address'));
          return;
        }
        resolve(address);
      });
    });
  }

  stop(): Promise<void> {
    return new Promise((resolve, reject) => {
      this.#server.close((error) => {
        if (error === undefined) {
          resolve();
        } else {
          reject(error);
        }
      });
      this.#server.closeIdleConnections();
    });
  }

  async #handle(request: IncomingMessage, response: ServerResponse): Promise<void> {
    const { path = '/slack/events', log } = this.#options;
    const requestId = randomUUID();
    if (request.method !== 'POST' || request.url !== path) {
      finish(response, 404);
      return;
    }
    const raw = await readBody(request, BODY_LIMIT_BYTES);
    if (raw === undefined) {
      log.warn('slack_request_rejected', { request_id: requestId, reason: 'too_large' });
      finish(response, 413);
      return;
    }
    const parsed = parseBody(raw);
    if (parsed.kind === 'ssl_check') {
      finish(response, 200);
      return;
    }
    const verdict = this.#options.verifier.verify({
      signature: header(request, 'x-slack-signature'),
      timestamp: header(request, 'x-slack-request-timestamp'),
      body: raw,
    });
    if (!verdict.ok) {
      log.warn('slack_request_rejected', { request_id: requestId, reason: verdict.reason });
      finish(response, 401);
      return;
    }
    if (parsed.kind === 'invalid') {
      log.warn('slack_request_rejected', { request_id: requestId, reason: 'unparseable' });
      finish(response, 400);
      return;
    }
    if (teamIdOf(parsed.body) !== this.#options.teamId) {
      log.warn('slack_request_rejected', { request_id: requestId, reason: 'wrong_team' });
      finish(response, 401);
      return;
    }
    await this.#dispatch({ requestId, request, response, body: parsed.body });
  }

  async #dispatch({
    requestId,
    request,
    response,
    body,
  }: {
    requestId: string;
    request: IncomingMessage;
    response: ServerResponse;
    body: Record<string, unknown>;
  }): Promise<void> {
    const { log, ackTimeoutMs = ACK_TIMEOUT_MS } = this.#options;
    const app = this.#app;
    if (app === undefined) {
      finish(response, 503);
      return;
    }
    let settled = false;
    const settle = (write: () => void): boolean => {
      if (settled) {
        return false;
      }
      settled = true;
      clearTimeout(timer);
      write();
      return true;
    };
    const timer = setTimeout(() => {
      if (
        settle(() => {
          finish(response, 404);
        })
      ) {
        log.warn('slack_request_unacked', { request_id: requestId });
      }
    }, ackTimeoutMs);
    const ack = (reply?: unknown): Promise<void> => {
      if (
        !settle(() => {
          respond(response, reply);
        })
      ) {
        log.warn('slack_ack_ignored', { request_id: requestId });
      }
      return Promise.resolve();
    };
    const retryNum = Number.parseInt(header(request, 'x-slack-retry-num'), 10);
    const retryReason = header(request, 'x-slack-retry-reason');
    try {
      await app.processEvent({
        body,
        ack,
        ...(Number.isSafeInteger(retryNum) ? { retryNum } : {}),
        ...(retryReason === '' ? {} : { retryReason }),
        customProperties: { requestId },
      });
    } catch (error) {
      log.error('slack_dispatch_failed', { request_id: requestId, error: errorName(error) });
      settle(() => {
        finish(response, 500);
      });
    }
  }
}

function parseBody(raw: Buffer): Parsed {
  const form = new URLSearchParams(raw.toString('utf8'));
  if (form.get('ssl_check') === '1') {
    return { kind: 'ssl_check' };
  }
  const payload = form.get('payload');
  const candidate = payload === null ? Object.fromEntries(form) : parseJson(payload);
  const body = Payload.safeParse(candidate);
  return body.success ? { kind: 'event', body: body.data } : { kind: 'invalid' };
}

function readBody(request: IncomingMessage, limit: number): Promise<Buffer | undefined> {
  return new Promise((resolve) => {
    const chunks: Buffer[] = [];
    let size = 0;
    let done = false;
    request.on('data', (chunk: Buffer) => {
      if (done) {
        return;
      }
      size += chunk.length;
      if (size > limit) {
        done = true;
        resolve(undefined);
        request.resume();
        return;
      }
      chunks.push(chunk);
    });
    request.on('end', () => {
      if (!done) {
        done = true;
        resolve(Buffer.concat(chunks));
      }
    });
    request.on('error', () => {
      if (!done) {
        done = true;
        resolve(undefined);
      }
    });
  });
}

function header(request: IncomingMessage, name: string): string {
  const value = request.headers[name];
  return typeof value === 'string' ? value : '';
}

function respond(response: ServerResponse, reply: unknown): void {
  if (reply === undefined || reply === '') {
    finish(response, 200);
  } else if (typeof reply === 'string') {
    response.writeHead(200, { 'content-type': 'text/plain; charset=utf-8' }).end(reply);
  } else {
    response
      .writeHead(200, { 'content-type': 'application/json; charset=utf-8' })
      .end(JSON.stringify(reply));
  }
}

function finish(response: ServerResponse, status: number): void {
  response.writeHead(status, { 'content-length': '0' }).end();
}

export function errorName(error: unknown): string {
  return error instanceof Error ? error.name : typeof error;
}
