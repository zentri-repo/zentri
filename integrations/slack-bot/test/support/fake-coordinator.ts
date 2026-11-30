// SPDX-License-Identifier: Apache-2.0
import { createServer, type IncomingMessage } from 'node:http';

export interface CoordinatorRequest {
  readonly method: string;
  readonly path: string;
  readonly authorized: boolean;
  readonly slackUser: string | undefined;
  readonly body: unknown;
}

export interface Reply {
  readonly status: number;
  readonly body?: unknown;
  readonly headers?: Readonly<Record<string, string>>;
}

export type Route = (request: CoordinatorRequest) => Reply;

export interface FakeCoordinator {
  readonly url: URL;
  readonly requests: CoordinatorRequest[];
  route(method: string, path: string, reply: Reply | Route): void;
  close(): Promise<void>;
}

export async function startFakeCoordinator({ token }: { token: string }): Promise<FakeCoordinator> {
  const routes = new Map<string, Route>();
  const requests: CoordinatorRequest[] = [];
  const server = createServer((request, response) => {
    void readJson(request).then((body) => {
      const path = new URL(request.url ?? '/', 'http://fake.invalid').pathname;
      const slackUser = request.headers['zentri-slack-user'];
      const recorded: CoordinatorRequest = {
        method: request.method ?? '',
        path,
        authorized: request.headers.authorization === `Bearer ${token}`,
        slackUser: typeof slackUser === 'string' ? slackUser : undefined,
        body,
      };
      requests.push(recorded);
      const route = routes.get(`${recorded.method} ${path}`);
      const reply: Reply = !recorded.authorized
        ? { status: 401, body: { error: { code: 'unauthorized', message: 'bad token' } } }
        : route === undefined
          ? { status: 404, body: { error: { code: 'not_found', message: 'no route' } } }
          : route(recorded);
      if (reply.body === undefined) {
        response.writeHead(reply.status, { ...reply.headers }).end();
      } else {
        response
          .writeHead(reply.status, { ...reply.headers, 'content-type': 'application/json' })
          .end(JSON.stringify(reply.body));
      }
    });
  });
  await new Promise<void>((resolve) => {
    server.listen(0, '127.0.0.1', resolve);
  });
  const address = server.address();
  if (address === null || typeof address === 'string') {
    throw new Error('fake coordinator has no TCP address');
  }
  return {
    url: new URL(`http://127.0.0.1:${address.port}/`),
    requests,
    route(method, path, reply) {
      routes.set(`${method} ${path}`, typeof reply === 'function' ? reply : () => reply);
    },
    close: () =>
      new Promise((resolve) => {
        server.close(() => {
          resolve();
        });
        server.closeAllConnections();
      }),
  };
}

function readJson(request: IncomingMessage): Promise<unknown> {
  return new Promise((resolve) => {
    const chunks: Buffer[] = [];
    request.on('data', (chunk: Buffer) => chunks.push(chunk));
    request.on('end', () => {
      const text = Buffer.concat(chunks).toString('utf8');
      try {
        resolve(text === '' ? undefined : JSON.parse(text));
      } catch {
        resolve(text);
      }
    });
  });
}
