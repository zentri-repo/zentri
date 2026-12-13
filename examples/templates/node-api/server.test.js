import assert from 'node:assert/strict';
import { once } from 'node:events';
import { test } from 'node:test';

import { createApp } from './server.js';

async function start(t) {
  const app = createApp().listen(0, '127.0.0.1');
  await once(app, 'listening');
  t.after(() => app.close());
  return `http://127.0.0.1:${app.address().port}/notes`;
}

const post = (url, body) => fetch(url, { method: 'POST', body: JSON.stringify(body) });

test('a posted note is listed', async (t) => {
  const url = await start(t);
  assert.equal((await post(url, { text: 'hello' })).status, 201);
  assert.deepEqual(await (await fetch(url)).json(), [{ id: 1, text: 'hello' }]);
});

test('a note without text is refused', async (t) => {
  assert.equal((await post(await start(t), {})).status, 400);
});
