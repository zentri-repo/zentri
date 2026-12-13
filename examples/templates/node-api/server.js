import { createServer } from 'node:http';
import { pathToFileURL } from 'node:url';

const MAX_BODY = 64 * 1024;

async function readJSON(req) {
  let body = '';
  for await (const chunk of req) {
    body += chunk;
    if (body.length > MAX_BODY) throw new Error('too large');
  }
  return JSON.parse(body);
}

export function createApp() {
  const notes = [];
  return createServer(async (req, res) => {
    const send = (status, body) => {
      res.writeHead(status, { 'Content-Type': 'application/json' });
      res.end(JSON.stringify(body));
    };
    const { pathname } = new URL(req.url, 'http://localhost');
    if (pathname !== '/notes') return send(404, { error: 'not found' });
    if (req.method === 'GET') return send(200, notes);
    if (req.method !== 'POST') return send(405, { error: 'method not allowed' });
    const input = await readJSON(req).catch(() => null);
    if (typeof input?.text !== 'string' || input.text === '') {
      return send(400, { error: 'send {"text": "..."}' });
    }
    const note = { id: notes.length + 1, text: input.text };
    notes.push(note);
    return send(201, note);
  });
}

if (import.meta.url === pathToFileURL(process.argv[1] ?? '').href) {
  createApp().listen(3000, '127.0.0.1', () => console.log('http://127.0.0.1:3000/notes'));
}
