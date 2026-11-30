// SPDX-License-Identifier: Apache-2.0
// ADR-0013 section 6: what a signed-in user sees and does.
import { Hono } from 'hono';
import { pageContext, refuse, signedIn, type AppEnv, type Deps } from '../context.ts';
import { findOrgByUser } from '../db.ts';
import { dashboardPage } from '../pages/dashboard.ts';

export function dashboardRoutes(deps: Deps): Hono<AppEnv> {
  const app = new Hono<AppEnv>();

  app.get(
    '/dashboard',
    signedIn(deps, async (c, { user }) => {
      const org = await findOrgByUser(c.env.DB, user.id);
      if (org === null) return refuse(c, deps, 404, 'request', 'not_found');
      return c.html(dashboardPage(pageContext(c), { user, org }));
    }),
  );

  return app;
}
