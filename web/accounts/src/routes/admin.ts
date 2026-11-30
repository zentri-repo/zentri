// SPDX-License-Identifier: Apache-2.0
// ADR-0013 section 7.3: the admin lists sign-ups, approves orgs, and downloads a CSV.
import { Hono } from 'hono';
import {
  adminOnly,
  deliver,
  pageContext,
  readForm,
  refuse,
  type AppEnv,
  type Deps,
} from '../context.ts';
import { toCsv, type CsvValue } from '../csv.ts';
import { approveOrg, listSignups, type Signup } from '../db.ts';
import { approvedEmail } from '../email/messages.ts';
import { ApproveForm } from '../forms.ts';
import { OrgId } from '../ids.ts';
import { adminPage } from '../pages/admin.ts';

const CSV_HEADER: readonly CsvValue[] = [
  'user_id',
  'email',
  'name',
  'role',
  'country',
  'agents',
  'heard_from',
  'marketing_opt_in_at',
  'signed_up_at',
  'verified_at',
  'org_id',
  'company',
  'team_size',
  'status',
  'tier',
  'seats',
  'approved_at',
];

function isoTime(sec: number | null): string | null {
  return sec === null ? null : new Date(sec * 1000).toISOString();
}

function csvRow({ user, org }: Signup): readonly CsvValue[] {
  return [
    user.id,
    user.email,
    user.name,
    user.role,
    user.country,
    user.agents.join(' '),
    user.heard_from,
    isoTime(user.marketing_opt_in_at),
    isoTime(user.created_at),
    isoTime(user.email_verified_at),
    org.id,
    org.company,
    org.team_size,
    org.status,
    org.tier,
    org.seats,
    isoTime(org.approved_at),
  ];
}

export function adminRoutes(deps: Deps): Hono<AppEnv> {
  const app = new Hono<AppEnv>();

  app.get(
    '/admin',
    adminOnly(deps, async (c) => c.html(adminPage(pageContext(c), await listSignups(c.env.DB)))),
  );

  app.post(
    '/admin/orgs/:id/approve',
    adminOnly(deps, async (c, session) => {
      const sender = deps.email;
      if (sender === null) return refuse(c, deps, 503, 'admin_approve', 'email_unavailable');
      const orgId = OrgId.safeParse(c.req.param('id'));
      const form = ApproveForm.safeParse(await readForm(c));
      if (!form.success) return refuse(c, deps, 400, 'admin_approve', 'invalid_form');
      const result = orgId.success
        ? await approveOrg(c.env.DB, { orgId: orgId.data, ...form.data, nowSec: deps.now() })
        : null;
      if (result === null) return refuse(c, deps, 404, 'admin_approve', 'not_found');
      const { before, user } = result;
      deps.logger.log({
        event: 'admin_approve',
        requestId: c.var.requestId,
        outcome: 'ok',
        user: session.user.id,
        org: before.id,
      });
      if (before.status === 'waitlisted') {
        const message = approvedEmail({
          to: user.email,
          dashboardUrl: `${c.var.config.origin}/dashboard`,
          recordId: before.id,
        });
        deliver(c, deps, sender, message, user.id);
      }
      return c.redirect(`/admin#org-${before.id}`, 303);
    }),
  );

  app.get(
    '/admin/export.csv',
    adminOnly(deps, async (c, session) => {
      const signups = await listSignups(c.env.DB);
      deps.logger.log({
        event: 'admin_export',
        requestId: c.var.requestId,
        outcome: 'ok',
        user: session.user.id,
        count: signups.length,
      });
      const date = new Date(deps.now() * 1000).toISOString().slice(0, 10);
      return c.body(toCsv([CSV_HEADER, ...signups.map(csvRow)]), 200, {
        'content-type': 'text/csv; charset=utf-8',
        'content-disposition': `attachment; filename="zentri-signups-${date}.csv"`,
      });
    }),
  );

  return app;
}
