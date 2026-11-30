// SPDX-License-Identifier: Apache-2.0
// ADR-0013 section 7.1: profile, org, early-access status, licenses, and downloads.
import { html } from 'hono/html';
import type { LicenseRow, Org, User } from '../db.ts';
import { ACTIVE_LICENSE_CAP, DOWNLOADS, licenseState } from '../domain.ts';
import {
  agentChoices,
  countrySelect,
  fieldList,
  fieldText,
  invalidNotice,
  type FormValues,
} from './auth.ts';
import { csrfField, layout, type Html, type PageContext } from './layout.ts';

/** What failed in the last post, so the page can mark it. */
export interface DashboardProblem {
  /** A profile edit that failed to parse, to echo what was typed. */
  readonly profile?: { readonly values: FormValues; readonly invalid: readonly string[] };
  /** A delete posted without the confirmation box ticked. */
  readonly deleteUnconfirmed?: boolean;
}

export interface DashboardView extends DashboardProblem {
  readonly user: User;
  readonly org: Org;
  readonly licenses: readonly LicenseRow[];
  readonly nowSec: number;
  readonly docsUrl: string;
}

function day(sec: number): string {
  return new Date(sec * 1000).toISOString().slice(0, 10);
}

function access(org: Org): Html {
  switch (org.status) {
    case 'waitlisted':
      return html`<p>
        <strong>${org.company}</strong> is on the waitlist. We will email you when early access
        opens for your team.
      </p>`;
    case 'approved':
      return html`<p>
        <strong>${org.company}</strong> has early access on the ${org.tier} tier with ${org.seats}
        seats.
      </p>`;
  }
}

function licenseRow(ctx: PageContext, license: LicenseRow, nowSec: number): Html {
  const state = licenseState(license, nowSec);
  const csrf = ctx.signedIn?.csrf ?? '';
  const actions =
    state === 'revoked'
      ? ''
      : html`<a href="/licenses/${license.id}/download">Download</a>
          <form method="post" action="/licenses/${license.id}/revoke" class="inline">
            ${csrfField(csrf)}<button class="link">Revoke</button>
          </form>`;
  return html`<tr>
    <td><code>${license.id}</code></td>
    <td>${license.tier}</td>
    <td>${license.seats}</td>
    <td>${day(license.issued_at)}</td>
    <td>${day(license.expires_at)}</td>
    <td>${state}</td>
    <td>${actions}</td>
  </tr>`;
}

function licenses(ctx: PageContext, view: DashboardView): Html {
  if (view.org.status === 'waitlisted') {
    return html`<p>You can generate license keys once your organization has early access.</p>`;
  }
  const active = view.licenses.filter((l) => licenseState(l, view.nowSec) === 'active').length;
  const generate =
    active < ACTIVE_LICENSE_CAP
      ? html`<form method="post" action="/licenses">
          ${csrfField(ctx.signedIn?.csrf ?? '')}<button type="submit">Generate a license</button>
        </form>`
      : html`<p>Revoke a license to generate another.</p>`;
  const table =
    view.licenses.length === 0
      ? ''
      : html`<table>
          <tr>
            <th>ID</th>
            <th>Tier</th>
            <th>Seats</th>
            <th>Issued</th>
            <th>Expires</th>
            <th>State</th>
            <th></th>
          </tr>
          ${view.licenses.map((l) => licenseRow(ctx, l, view.nowSec))}
        </table>`;
  return html`<p>
      ${active} of ${ACTIVE_LICENSE_CAP} active licenses. Install one with
      <code>zt admin license install &lt;file&gt;</code>. Revoking stops downloads, but an installed
      copy works until it expires.
    </p>
    ${generate} ${table}`;
}

function profileForm(ctx: PageContext, view: DashboardView): Html {
  const { user } = view;
  const values: FormValues = view.profile?.values ?? {
    name: user.name,
    role: user.role,
    country: user.country,
    agents: user.agents,
    ...(user.marketing_opt_in_at === null ? {} : { marketing: 'on' }),
  };
  return html`${invalidNotice(view.profile?.invalid ?? [])}
    <form method="post" action="/account/profile">
      ${csrfField(ctx.signedIn?.csrf ?? '')}
      <p>Email: <strong>${user.email}</strong></p>
      <label
        >Name
        <input
          name="name"
          required
          maxlength="100"
          autocomplete="name"
          value="${fieldText(values, 'name')}"
      /></label>
      <label
        >Role <input name="role" required maxlength="100" value="${fieldText(values, 'role')}"
      /></label>
      ${countrySelect(fieldText(values, 'country'))} ${agentChoices(fieldList(values, 'agents'))}
      <label class="check"
        ><input
          type="checkbox"
          name="marketing"
          ${fieldText(values, 'marketing') === 'on' ? 'checked' : ''}
        />
        <span>Send me occasional product news.</span></label
      >
      <button type="submit">Save profile</button>
    </form>`;
}

function yourData(ctx: PageContext, view: DashboardView): Html {
  return html`<p><a href="/account/export">Download everything we store about you</a> as JSON.</p>
    ${invalidNotice(view.deleteUnconfirmed === true ? ['confirm'] : [])}
    <form method="post" action="/account/delete">
      ${csrfField(ctx.signedIn?.csrf ?? '')}
      <label class="check"
        ><input type="checkbox" name="confirm" required />
        <span
          >Delete my account, my organization, and its licenses. Installed licenses keep working
          until they expire.</span
        ></label
      >
      <button type="submit">Delete account</button>
    </form>`;
}

export function accountDeletedPage(ctx: PageContext): Html {
  return layout(
    ctx,
    'Account deleted',
    html`<h1>Account deleted</h1>
      <p>We deleted your account, your organization, and its licenses.</p>`,
  );
}

export function dashboardPage(ctx: PageContext, view: DashboardView): Html {
  return layout(
    ctx,
    'Dashboard',
    html`<h1>Dashboard</h1>
      <section id="access">
        <h2>Early access</h2>
        ${access(view.org)}
      </section>
      <section id="licenses">
        <h2>Licenses</h2>
        ${licenses(ctx, view)}
      </section>
      <section id="downloads">
        <h2>Downloads</h2>
        <p>Install Zentri on macOS or Linux:</p>
        <pre><code>${DOWNLOADS.shell}</code></pre>
        <p>On Windows, in PowerShell:</p>
        <pre><code>${DOWNLOADS.powershell}</code></pre>
        <p>With Homebrew:</p>
        <pre><code>${DOWNLOADS.homebrew}</code></pre>
        <p>
          Read the <a href="${view.docsUrl}">documentation</a>, or get a build from the
          <a href="${DOWNLOADS.releases}">releases</a>.
        </p>
      </section>
      <section id="profile">
        <h2>Profile</h2>
        ${profileForm(ctx, view)}
      </section>
      <section id="data">
        <h2>Your data</h2>
        ${yourData(ctx, view)}
      </section>`,
  );
}
