// SPDX-License-Identifier: Apache-2.0
// Starts the Worker under `wrangler dev` for the E2E run. The signing key, the D1 database,
// and the dev vars are made fresh in a temp dir outside git. Mail goes to wrangler's stdout,
// which is written to a log the tests read links from.
import { spawn, spawnSync, type ChildProcess } from 'node:child_process';
import { generateKeyPairSync, randomBytes } from 'node:crypto';
import { createWriteStream } from 'node:fs';
import { mkdtemp, readFile, rm, writeFile } from 'node:fs/promises';
import { createServer } from 'node:net';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { fileURLToPath } from 'node:url';
import { E2E_ENV } from './env.ts';

const ROOT = fileURLToPath(new URL('..', import.meta.url));
const WRANGLER = join(ROOT, 'node_modules', '.bin', 'wrangler');
const READY_TIMEOUT_MS = 60_000;

/** Cloudflare's Turnstile test keys: the widget always passes and siteverify always agrees. */
const TURNSTILE_TEST_SITE_KEY = '1x00000000000000000000AA';
const TURNSTILE_TEST_SECRET = '1x0000000000000000000000000000000AA';

function freePort(): Promise<number> {
  return new Promise((resolve, reject) => {
    const server = createServer();
    server.once('error', reject);
    server.listen(0, '127.0.0.1', () => {
      const address = server.address();
      server.close(() => {
        if (address === null || typeof address === 'string') reject(new Error('no port'));
        else resolve(address.port);
      });
    });
  });
}

/** One `NAME=value` per line. Single quotes keep the JSON key as one literal value. */
function envFile(vars: Readonly<Record<string, string>>): string {
  return Object.entries(vars)
    .map(([name, value]) => `${name}='${value}'`)
    .join('\n')
    .concat('\n');
}

/** The parent's env, minus anything wrangler would read as one of the Worker's own vars. */
function childEnv(workerVars: readonly string[]): NodeJS.ProcessEnv {
  const env: NodeJS.ProcessEnv = { ...process.env, CI: '1', WRANGLER_SEND_METRICS: 'false' };
  for (const name of workerVars) Reflect.deleteProperty(env, name);
  return env;
}

async function waitUntilReady(url: string, child: ChildProcess, log: string): Promise<void> {
  const deadline = Date.now() + READY_TIMEOUT_MS;
  while (Date.now() < deadline) {
    if (child.exitCode !== null) {
      throw new Error(
        `wrangler dev exited with ${String(child.exitCode)}:\n${await readFile(log, 'utf8')}`,
      );
    }
    const ok = await fetch(`${url}/healthz`).then(
      (response) => response.ok,
      () => false,
    );
    if (ok) return;
    await new Promise((resolve) => setTimeout(resolve, 250));
  }
  throw new Error(`wrangler dev was not ready after ${String(READY_TIMEOUT_MS)} ms`);
}

/** Signals the whole process group, since wrangler runs workerd as its own child. */
function killGroup(pid: number, signal: NodeJS.Signals): void {
  try {
    process.kill(-pid, signal);
  } catch {
    // The group is already gone.
  }
}

function stop(child: ChildProcess): Promise<void> {
  const { pid } = child;
  if (pid === undefined || child.exitCode !== null) return Promise.resolve();
  return new Promise((resolve) => {
    const force = setTimeout(() => {
      killGroup(pid, 'SIGKILL');
    }, 5_000);
    child.once('exit', () => {
      clearTimeout(force);
      killGroup(pid, 'SIGKILL');
      resolve();
    });
    killGroup(pid, 'SIGTERM');
  });
}

export default async function globalSetup(): Promise<() => Promise<void>> {
  const dir = await mkdtemp(join(tmpdir(), 'zentri-accounts-e2e-'));
  const [port, inspectorPort] = [await freePort(), await freePort()];
  const url = `http://localhost:${String(port)}`;
  const { privateKey, publicKey } = generateKeyPairSync('ed25519');

  const vars = {
    ENVIRONMENT: 'development',
    PUBLIC_URL: url,
    ADMIN_EMAIL: 'admin@example.com',
    TURNSTILE_SITE_KEY: TURNSTILE_TEST_SITE_KEY,
    TURNSTILE_SECRET_KEY: TURNSTILE_TEST_SECRET,
    RATE_LIMIT_SECRET: randomBytes(32).toString('hex'),
    // Empty, so the Worker prints mail instead of sending it.
    RESEND_API_KEY: '',
    LICENSE_SIGNING_KEY: JSON.stringify(privateKey.export({ format: 'jwk' })),
  };
  const varsFile = join(dir, 'dev.env');
  await writeFile(varsFile, envFile(vars), { mode: 0o600 });
  const env = childEnv(Object.keys(vars));
  const state = join(dir, 'state');

  const migrate = spawnSync(
    WRANGLER,
    ['d1', 'migrations', 'apply', 'DB', '--local', '--persist-to', state],
    { cwd: ROOT, env, encoding: 'utf8' },
  );
  if (migrate.status !== 0) {
    throw new Error(`migrations failed:\n${migrate.stdout}${migrate.stderr}`);
  }

  const log = join(dir, 'wrangler.log');
  const out = createWriteStream(log);
  const child = spawn(
    WRANGLER,
    [
      'dev',
      '--port',
      String(port),
      '--inspector-port',
      String(inspectorPort),
      '--persist-to',
      state,
      '--env-file',
      varsFile,
      '--show-interactive-dev-session=false',
    ],
    { cwd: ROOT, env, stdio: ['ignore', 'pipe', 'pipe'], detached: true },
  );
  child.stdout.pipe(out);
  child.stderr.pipe(out);

  try {
    await waitUntilReady(url, child, log);
  } catch (error) {
    await stop(child);
    await rm(dir, { recursive: true, force: true });
    throw error;
  }

  process.env[E2E_ENV.url] = url;
  process.env[E2E_ENV.log] = log;
  process.env[E2E_ENV.publicKey] = publicKey.export({ format: 'jwk' }).x ?? '';

  return async () => {
    await stop(child);
    out.end();
    await rm(dir, { recursive: true, force: true });
  };
}
