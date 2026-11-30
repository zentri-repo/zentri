// SPDX-License-Identifier: Apache-2.0
// ADR-0013 section 13: the Paddle Billing webhook. It records events and does nothing else yet.
import { Hono } from 'hono';
import { refuse, type AppEnv, type Deps } from '../context.ts';
import { recordBillingEvent } from '../db.ts';

export function webhookRoutes(deps: Deps): Hono<AppEnv> {
  const app = new Hono<AppEnv>();

  app.post('/webhooks/paddle', async (c) => {
    const merchant = deps.merchant;
    if (merchant === null) return refuse(c, deps, 404, 'webhook', 'not_found');
    const result = await merchant.verify({
      headers: c.req.raw.headers,
      body: await c.req.text(),
      nowSec: deps.now(),
    });
    if (!result.ok) return refuse(c, deps, 400, 'webhook', result.code);
    const recorded = await recordBillingEvent(c.env.DB, result.event, deps.now());
    deps.logger.log({
      event: 'webhook',
      requestId: c.var.requestId,
      outcome: 'ok',
      ...(recorded ? {} : { code: 'duplicate' }),
    });
    return c.body(null, 200);
  });

  return app;
}
