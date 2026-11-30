// SPDX-License-Identifier: Apache-2.0
// A static file server for dist/, for the Playwright tests. `astro preview`
// detaches a child that outlives Playwright, so the tests use this instead.
// Usage: node test/e2e/serve.mjs PORT
import { createReadStream, existsSync, statSync } from 'node:fs';
import { createServer } from 'node:http';
import { extname, join, normalize, resolve } from 'node:path';
import process from 'node:process';
import { URL } from 'node:url';

const root = resolve(import.meta.dirname, '../../dist');
const port = Number(process.argv[2] ?? '4400');

const types = {
  '.html': 'text/html; charset=utf-8',
  '.css': 'text/css; charset=utf-8',
  '.js': 'text/javascript; charset=utf-8',
  '.mjs': 'text/javascript; charset=utf-8',
  '.json': 'application/json',
  '.xml': 'application/xml',
  '.txt': 'text/plain; charset=utf-8',
  '.svg': 'image/svg+xml',
  '.png': 'image/png',
  '.jpg': 'image/jpeg',
  '.webp': 'image/webp',
  '.avif': 'image/avif',
  '.woff2': 'font/woff2',
  '.wasm': 'application/wasm',
  '.pf_meta': 'application/octet-stream',
  '.pf_fragment': 'application/octet-stream',
  '.pf_index': 'application/octet-stream',
};

function file(urlPath) {
  const rel = normalize(decodeURIComponent(urlPath)).replace(/^(\.\.[/\\])+/, '');
  const p = join(root, rel);
  if (!p.startsWith(root)) return null;
  if (existsSync(p) && statSync(p).isFile()) return p;
  const index = join(p, 'index.html');
  if (existsSync(index)) return index;
  if (existsSync(`${p}.html`)) return `${p}.html`;
  return null;
}

createServer((req, res) => {
  const path = new URL(req.url ?? '/', 'http://localhost').pathname;
  const found = file(path);
  const status = found ? 200 : 404;
  const body = found ?? join(root, '404.html');
  if (!existsSync(body)) {
    res.writeHead(404).end('not found');
    return;
  }
  res.writeHead(status, {
    'content-type': types[extname(body)] ?? 'application/octet-stream',
  });
  createReadStream(body).pipe(res);
}).listen(port, '127.0.0.1');
