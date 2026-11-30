// SPDX-License-Identifier: Apache-2.0
// ADR-0013 sections 7.1, 7.2, and 9: the dashboard, the profile, and licenses.
import { Hono } from 'hono';
import type { Config } from '../config.ts';
import {
  clearHostCookie,
  pageContext,
  readForm,
  refuse,
  SESSION_COOKIE,
  signedIn,
  withinLimit,
  type AppContext,
  type AppEnv,
  type Deps,
} from '../context.ts';
import { newHexId } from '../crypto.ts';
import {
  deleteAccount,
  exportAccount,
  findLicenseFile,
  findOrgByUser,
  insertLicenseWithinCap,
  listLicenses,
  revokeLicense,
  updateProfile,
  type Org,
  type User,
} from '../db.ts';
import { ACTIVE_LICENSE_CAP, DAY_SEC, TIER_FEATURES } from '../domain.ts';
import { DeleteForm, invalidFields, ProfileForm } from '../forms.ts';
import { LicenseId } from '../ids.ts';
import { importSigningKey, signLicense, type SigningKey } from '../license/sign.ts';
import { formValues } from '../pages/auth.ts';
import { accountDeletedPage, dashboardPage, type DashboardProblem } from '../pages/dashboard.ts';

const signers = new WeakMap<Config, Promise<SigningKey>>();

/** Imports the key once per isolate, as non-extractable. */
function signerFor(config: Config): Promise<SigningKey> {
  let signer = signers.get(config);
  if (signer === undefined) {
    signer = importSigningKey(config.licenseSigningKey);
    signers.set(config, signer);
  }
  return signer;
}

export function dashboardRoutes(deps: Deps): Hono<AppEnv> {
  const app = new Hono<AppEnv>();

  /** The dashboard, or with `problem` set, the dashboard marking the form that failed. */
  async function render(
    c: AppContext,
    user: User,
    org: Org,
    problem?: DashboardProblem,
  ): Promise<Response> {
    const page = dashboardPage(pageContext(c), {
      user,
      org,
      licenses: await listLicenses(c.env.DB, org.id),
      nowSec: deps.now(),
      docsUrl: c.var.config.docsUrl,
      ...problem,
    });
    return c.html(page, problem === undefined ? 200 : 400);
  }

  app.get(
    '/dashboard',
    signedIn(deps, async (c, { user }) => {
      const org = await findOrgByUser(c.env.DB, user.id);
      if (org === null) return refuse(c, deps, 404, 'request', 'not_found');
      return render(c, user, org);
    }),
  );

  app.post(
    '/account/profile',
    signedIn(deps, async (c, { user }) => {
      const body = await readForm(c);
      const form = ProfileForm.safeParse(body);
      const org = await findOrgByUser(c.env.DB, user.id);
      if (org === null) return refuse(c, deps, 404, 'profile_update', 'not_found');
      if (!form.success) {
        deps.logger.log({
          event: 'profile_update',
          requestId: c.var.requestId,
          outcome: 'rejected',
          code: 'invalid_form',
          user: user.id,
        });
        return render(c, user, org, {
          profile: { values: formValues(body), invalid: invalidFields(form.error) },
        });
      }
      await updateProfile(c.env.DB, user.id, form.data, deps.now());
      deps.logger.log({
        event: 'profile_update',
        requestId: c.var.requestId,
        outcome: 'ok',
        user: user.id,
      });
      return c.redirect('/dashboard', 303);
    }),
  );

  app.post(
    '/licenses',
    signedIn(deps, async (c, { user }) => {
      const org = await findOrgByUser(c.env.DB, user.id);
      if (org?.status !== 'approved') {
        return refuse(c, deps, 403, 'license_generate', 'not_approved');
      }
      if (!(await withinLimit(c, deps, 'license_generate', org.id))) {
        return refuse(c, deps, 429, 'license_generate', 'rate_limited');
      }
      const { config } = c.var;
      const nowSec = deps.now();
      const id = LicenseId.parse(`lic_${newHexId(deps.random)}`);
      const features = TIER_FEATURES[org.tier];
      const expiresAt = nowSec + config.licenseValidityDays * DAY_SEC;
      const signer = await signerFor(config);
      const file = await signLicense(signer, {
        lid: id,
        org: org.id,
        org_name: org.company,
        tier: org.tier,
        seats: org.seats,
        iat: nowSec,
        exp: expiresAt,
        features,
      });
      const stored = await insertLicenseWithinCap(
        c.env.DB,
        {
          id,
          orgId: org.id,
          kid: signer.kid,
          tier: org.tier,
          seats: org.seats,
          features,
          issuedAt: nowSec,
          expiresAt,
          file,
        },
        ACTIVE_LICENSE_CAP,
      );
      if (!stored) return refuse(c, deps, 429, 'license_generate', 'license_cap');
      deps.logger.log({
        event: 'license_generate',
        requestId: c.var.requestId,
        outcome: 'ok',
        user: user.id,
        org: org.id,
        license: id,
      });
      return c.redirect('/dashboard', 303);
    }),
  );

  app.post(
    '/licenses/:id/revoke',
    signedIn(deps, async (c, { user }) => {
      const id = LicenseId.safeParse(c.req.param('id'));
      const org = await findOrgByUser(c.env.DB, user.id);
      if (
        !id.success ||
        org === null ||
        !(await revokeLicense(c.env.DB, org.id, id.data, deps.now()))
      ) {
        return refuse(c, deps, 404, 'license_revoke', 'not_found');
      }
      deps.logger.log({
        event: 'license_revoke',
        requestId: c.var.requestId,
        outcome: 'ok',
        user: user.id,
        org: org.id,
        license: id.data,
      });
      return c.redirect('/dashboard', 303);
    }),
  );

  app.get(
    '/licenses/:id/download',
    signedIn(deps, async (c, { user }) => {
      const id = LicenseId.safeParse(c.req.param('id'));
      const org = await findOrgByUser(c.env.DB, user.id);
      const file =
        id.success && org !== null ? await findLicenseFile(c.env.DB, org.id, id.data) : null;
      if (!id.success || org === null || file === null) {
        return refuse(c, deps, 404, 'license_download', 'not_found');
      }
      deps.logger.log({
        event: 'license_download',
        requestId: c.var.requestId,
        outcome: 'ok',
        user: user.id,
        org: org.id,
        license: id.data,
      });
      return c.body(file, 200, {
        'content-type': 'application/json; charset=utf-8',
        'content-disposition': `attachment; filename="zentri-license-${id.data}.json"`,
      });
    }),
  );

  app.get(
    '/account/export',
    signedIn(deps, async (c, { user }) => {
      const data = await exportAccount(c.env.DB, user);
      deps.logger.log({
        event: 'account_export',
        requestId: c.var.requestId,
        outcome: 'ok',
        user: user.id,
      });
      return c.body(JSON.stringify(data, null, 2), 200, {
        'content-type': 'application/json; charset=utf-8',
        'content-disposition': 'attachment; filename="zentri-account.json"',
      });
    }),
  );

  app.post(
    '/account/delete',
    signedIn(deps, async (c, { user }) => {
      if (!DeleteForm.safeParse(await readForm(c)).success) {
        const org = await findOrgByUser(c.env.DB, user.id);
        if (org === null) return refuse(c, deps, 404, 'account_delete', 'not_found');
        deps.logger.log({
          event: 'account_delete',
          requestId: c.var.requestId,
          outcome: 'rejected',
          code: 'invalid_form',
          user: user.id,
        });
        return render(c, user, org, { deleteUnconfirmed: true });
      }
      await deleteAccount(c.env.DB, user);
      deps.logger.log({
        event: 'account_delete',
        requestId: c.var.requestId,
        outcome: 'ok',
        user: user.id,
      });
      clearHostCookie(c, SESSION_COOKIE);
      return c.html(accountDeletedPage({ nonce: c.var.secureHeadersNonce ?? '', signedIn: null }));
    }),
  );

  return app;
}
