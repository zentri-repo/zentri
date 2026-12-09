// SPDX-License-Identifier: Apache-2.0
import { randomBytes } from 'node:crypto';
import { WebClient } from '@slack/web-api';
import { boltLogger } from '../../src/app.js';
import { Secret } from '../../src/config.js';
import { Coordinator, type SlackUser } from '../../src/coordinator.js';
import { startFakeSlack, type FakeSlack } from '../../src/fake/server.js';
import type { Deps } from '../../src/handlers/deps.js';
import { jsonLogger } from '../../src/log.js';
import { Pending } from '../../src/pending.js';
import { webSlackApi } from '../../src/slack.js';
import { startFakeCoordinator, type FakeCoordinator } from './fake-coordinator.js';

export const TEAM = 'T0TEAM0001';
export const ALICE: SlackUser = { teamId: TEAM, userId: 'U0ALICE001' };
export const BOB: SlackUser = { teamId: TEAM, userId: 'U0BOB00001' };

export interface Harness {
  readonly deps: Deps;
  readonly coordinator: FakeCoordinator;
  readonly slack: FakeSlack;
  readonly logs: string[];
  readonly secrets: readonly string[];
  readonly botToken: Secret;
  readonly zentriToken: Secret;
  close(): Promise<void>;
}

export function randomSecret(prefix = ''): string {
  return `${prefix}${randomBytes(24).toString('hex')}`;
}

export function slackClient(slack: FakeSlack, token: string): WebClient {
  return new WebClient(token, {
    slackApiUrl: `${slack.url}/api/`,
    rejectRateLimitedCalls: true,
    retryConfig: { retries: 0 },
    timeout: 2000,
    allowAbsoluteUrls: false,
    logger: boltLogger(jsonLogger({ write: () => undefined })),
  });
}

export async function startHarness(): Promise<Harness> {
  const zentriToken = randomSecret();
  const botToken = randomSecret('xoxb-');
  const coordinator = await startFakeCoordinator({ token: zentriToken });
  const slack = await startFakeSlack();
  const logs: string[] = [];
  const log = jsonLogger({ write: (line) => logs.push(line) });
  return {
    deps: {
      coordinator: new Coordinator({
        baseUrl: coordinator.url,
        token: new Secret(zentriToken),
        log,
        timeoutMs: 2000,
      }),
      slack: webSlackApi({
        client: slackClient(slack, botToken),
        responseOrigin: new URL(slack.url).origin,
        timeoutMs: 2000,
      }),
      pending: new Pending(),
      drafts: new Pending(),
      log,
    },
    coordinator,
    slack,
    logs,
    secrets: [zentriToken, botToken],
    botToken: new Secret(botToken),
    zentriToken: new Secret(zentriToken),
    close: async () => {
      await Promise.all([coordinator.close(), slack.close()]);
    },
  };
}

export const noAck = (): Promise<void> => Promise.resolve();
