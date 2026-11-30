// SPDX-License-Identifier: Apache-2.0
import { html } from 'hono/html';
import type { Org, User } from '../db.ts';
import { AGENT_LABELS } from '../domain.ts';
import { layout, type Html, type PageContext } from './layout.ts';

function orgStatus(org: Org): Html {
  switch (org.status) {
    case 'waitlisted':
      return html`<p>
        <strong>${org.company}</strong> is on the waitlist. We will email you when early access
        opens for your team.
      </p>`;
    case 'approved':
      return html`<p>
        <strong>${org.company}</strong> has early access: ${org.tier} tier, ${org.seats} seats.
      </p>`;
  }
}

export function dashboardPage(ctx: PageContext, input: { user: User; org: Org }): Html {
  const { user, org } = input;
  return layout(
    ctx,
    'Dashboard',
    html`<h1>Dashboard</h1>
      <section>
        <h2>Access</h2>
        ${orgStatus(org)}
      </section>
      <section>
        <h2>Profile</h2>
        <table>
          <tr>
            <th>Name</th>
            <td>${user.name}</td>
          </tr>
          <tr>
            <th>Email</th>
            <td>${user.email}</td>
          </tr>
          <tr>
            <th>Role</th>
            <td>${user.role}</td>
          </tr>
          <tr>
            <th>Agents</th>
            <td>${user.agents.map((a) => AGENT_LABELS[a]).join(', ')}</td>
          </tr>
        </table>
      </section>`,
  );
}
