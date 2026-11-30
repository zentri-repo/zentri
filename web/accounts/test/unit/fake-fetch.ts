// SPDX-License-Identifier: Apache-2.0
// A `fetch` that answers from a table by URL and remembers every call, so no test reaches out.
import type { Fetch } from '../../src/fetch.ts';

export interface Call {
  readonly url: string;
  readonly method: string;
  readonly headers: Headers;
  readonly body: RequestInit['body'];
}

export function fakeFetch(routes: Record<string, () => Response>): {
  fetch: Fetch;
  calls: Call[];
} {
  const calls: Call[] = [];
  return {
    calls,
    fetch(input, init) {
      const url = input instanceof Request ? input.url : input.toString();
      calls.push({
        url,
        method: init?.method ?? 'GET',
        headers: new Headers(init?.headers),
        body: init?.body,
      });
      const route = routes[url];
      return Promise.resolve(route === undefined ? new Response(null, { status: 404 }) : route());
    },
  };
}

export function json(value: unknown, status = 200): () => Response {
  return () => Response.json(value, { status });
}

/** The JSON a call sent, or null when it sent no string body. */
export function sentJson(call: Call | undefined): unknown {
  return typeof call?.body === 'string' ? JSON.parse(call.body) : null;
}

/** The form fields a call sent, or null when it sent no form. */
export function sentForm(call: Call | undefined): Record<string, string> | null {
  if (!(call?.body instanceof FormData)) return null;
  const fields: Record<string, string> = {};
  for (const [name, value] of call.body) fields[name] = typeof value === 'string' ? value : '';
  return fields;
}
