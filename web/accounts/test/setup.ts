// SPDX-License-Identifier: Apache-2.0
import { applyD1Migrations } from 'cloudflare:test';
import { env } from 'cloudflare:workers';
import { beforeEach } from 'vitest';

await applyD1Migrations(env.DB, env.TEST_MIGRATIONS);

const TABLES = [
  'licenses',
  'sessions',
  'magic_links',
  'orgs',
  'users',
  'oauth_pending',
  'rate_limits',
  'billing_events',
];

beforeEach(async () => {
  await env.DB.batch(TABLES.map((table) => env.DB.prepare(`DELETE FROM ${table}`)));
});
