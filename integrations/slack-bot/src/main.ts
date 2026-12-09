// SPDX-License-Identifier: Apache-2.0
import { randomUUID } from 'node:crypto';
import { readFileSync } from 'node:fs';
import { SocketModeReceiver, type Receiver } from '@slack/bolt';
import { WebClient } from '@slack/web-api';
import { boltLogger, createApp } from './app.js';
import { type Config, ConfigError, loadConfig } from './config.js';
import { Coordinator } from './coordinator.js';
import { jsonLogger, type Logger } from './log.js';
import { runOutbox } from './outbox.js';
import { Pending } from './pending.js';
import { HttpReceiver } from './receiver.js';
import { webSlackApi } from './slack.js';
import { RequestVerifier } from './verify.js';

const SLACK_TIMEOUT_MS = 10_000;

function receiverFor(config: Config, log: Logger): Receiver {
  const { transport } = config;
  switch (transport.mode) {
    case 'http':
      return new HttpReceiver({
        verifier: new RequestVerifier({ secret: transport.signingSecret.reveal() }),
        teamId: config.teamId,
        port: transport.port,
        log,
      });
    case 'socket':
      return new SocketModeReceiver({
        appToken: transport.appToken.reveal(),
        logger: boltLogger(log),
        customPropertiesExtractor: () => ({ requestId: randomUUID() }),
      });
  }
}

async function main(): Promise<void> {
  const log = jsonLogger({ write: (line) => process.stdout.write(line) });
  let config: Config;
  try {
    config = loadConfig({ env: process.env, readFile: (path) => readFileSync(path, 'utf8') });
  } catch (error) {
    if (error instanceof ConfigError) {
      log.error('config_invalid', { message: error.message });
      process.exitCode = 2;
      return;
    }
    throw error;
  }

  const client = new WebClient(config.botToken.reveal(), {
    ...(config.slackApiUrl === undefined ? {} : { slackApiUrl: config.slackApiUrl }),
    rejectRateLimitedCalls: true,
    retryConfig: { retries: 0 },
    timeout: SLACK_TIMEOUT_MS,
    allowAbsoluteUrls: false,
    logger: boltLogger(log),
  });
  const slack = webSlackApi({ client, responseOrigin: config.responseOrigin });
  const coordinator = new Coordinator({
    baseUrl: config.zentriUrl,
    token: config.zentriToken,
    log,
  });
  const app = createApp({
    config,
    deps: { coordinator, slack, pending: new Pending(), drafts: new Pending(), log },
    receiver: receiverFor(config, log),
  });

  await app.start();
  log.info('started', { mode: config.transport.mode });

  const stopping = new AbortController();
  const outbox = runOutbox(
    { coordinator, slack, log, teamId: config.teamId, intervalMs: config.pollIntervalMs },
    stopping.signal,
  );
  const shutdown = (signal: string): void => {
    if (stopping.signal.aborted) {
      return;
    }
    log.info('stopping', { signal });
    stopping.abort();
  };
  process.once('SIGTERM', () => {
    shutdown('SIGTERM');
  });
  process.once('SIGINT', () => {
    shutdown('SIGINT');
  });

  await outbox;
  await app.stop();
  log.info('stopped');
}

await main();
