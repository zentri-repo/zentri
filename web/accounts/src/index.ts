// SPDX-License-Identifier: Apache-2.0
export default {
  fetch(request) {
    const { pathname } = new URL(request.url);
    return pathname === '/healthz'
      ? new Response('ok\n', { headers: { 'content-type': 'text/plain' } })
      : new Response('not found\n', { status: 404 });
  },
} satisfies ExportedHandler<Env>;
