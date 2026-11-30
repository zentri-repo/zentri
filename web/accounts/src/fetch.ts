// SPDX-License-Identifier: Apache-2.0
/** The slice of `fetch` the adapters use, so tests can pass a fake. */
export type Fetch = (input: RequestInfo | URL, init?: RequestInit) => Promise<Response>;
