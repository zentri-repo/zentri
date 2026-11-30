// SPDX-License-Identifier: Apache-2.0
// ADR-0013 section 7.3: the admin's list of verified sign-ups.
import { html } from 'hono/html';
import type { Signup } from '../db.ts';
import { TIERS } from '../license/sign.ts';
import { csrfField, layout, type Html, type PageContext } from './layout.ts';

function day(sec: number | null): string {
  return sec === null ? '' : new Date(sec * 1000).toISOString().slice(0, 10);
}

function approveForm(csrf: string, { org }: Signup): Html {
  const tier = org.tier ?? 'team';
  return html`<form method="post" action="/admin/orgs/${org.id}/approve">
    ${csrfField(csrf)}
    <select name="tier" aria-label="Tier">
      ${TIERS.map((t) => html`<option value="${t}" ${t === tier ? 'selected' : ''}>${t}</option>`)}
    </select>
    <input
      name="seats"
      type="number"
      min="1"
      max="10000"
      required
      aria-label="Seats"
      value="${org.seats ?? ''}"
    />
    <button type="submit">${org.status === 'approved' ? 'Update' : 'Approve'}</button>
  </form>`;
}

function signupRow(csrf: string, signup: Signup): Html {
  const { user, org } = signup;
  return html`<tr id="org-${org.id}">
    <td>${user.email}</td>
    <td>${user.name}</td>
    <td>${org.company}</td>
    <td>${org.team_size}</td>
    <td>${user.role}</td>
    <td>${user.country}</td>
    <td>${user.agents.join(', ')}</td>
    <td>${user.heard_from}</td>
    <td>${day(user.created_at)}</td>
    <td>${org.status === 'approved' ? `${org.tier}, ${String(org.seats)} seats` : org.status}</td>
    <td>${approveForm(csrf, signup)}</td>
  </tr>`;
}

export function adminPage(ctx: PageContext, signups: readonly Signup[]): Html {
  const csrf = ctx.signedIn?.csrf ?? '';
  return layout(
    ctx,
    'Admin',
    html`<h1>Sign-ups</h1>
      <p>
        ${signups.length} verified. <a href="/admin/export.csv">Download CSV</a>. Approving sends
        the user an email.
      </p>
      <table>
        <tr>
          <th>Email</th>
          <th>Name</th>
          <th>Company</th>
          <th>Team</th>
          <th>Role</th>
          <th>Country</th>
          <th>Agents</th>
          <th>Heard from</th>
          <th>Signed up</th>
          <th>Access</th>
          <th></th>
        </tr>
        ${signups.map((s) => signupRow(csrf, s))}
      </table>`,
  );
}
