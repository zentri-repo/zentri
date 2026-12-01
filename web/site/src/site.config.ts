// SPDX-License-Identifier: Apache-2.0
// Values the owner has not supplied stay as placeholders (docs/plan/NEEDS.md).
// The site never invents them.
export const placeholders = {
  legalEntity: '<LEGAL_ENTITY_NAME>',
  address: '<ADDRESS>',
  country: '<COUNTRY_OF_INCORPORATION>',
  securityEmail: '<SECURITY_EMAIL>',
  contactEmail: '<CONTACT_EMAIL>',
} as const;

// The owner chose the GitHub organization zentri-repo (docs/plan/NEEDS.md).
const githubOrg = 'zentri-repo';
const repoUrl = `https://github.com/${githubOrg}/zentri`;
const docsUrl = 'https://docs.zentri.dev';

export const site = {
  name: 'Zentri',
  url: 'https://zentri.dev',
  docsUrl,
  getStartedUrl: `${docsUrl}/getting-started/quickstart/`,
  githubOrg,
  repoUrl,
  repoLabel: `${githubOrg}/zentri`,
  // The home page's title. ADR-0012 lists the first options; the page now
  // leads with a team working toward one goal.
  headline: 'Many people and their AI coding agents, working toward one goal without collisions',
  // When /.well-known/security.txt stops being valid. Renew it before then;
  // RFC 9116 asks for less than a year ahead. A unit test fails once it passes.
  securityTxtExpires: '2027-11-29T00:00:00.000Z',
  // Plain text names only, never logos (ADR-0012).
  trademarks: [
    'Claude Code',
    'Codex',
    'OpenCode',
    'Grok Build',
    'OpenShell',
    'Tailscale',
    'Slack',
    'GitHub',
  ],
} as const;

// The spec writes these labels with a dash. The site uses a colon, because
// its copy has no em dashes (ADR-0012).
export const labels = {
  legalDraft: 'DRAFT: requires legal review',
  earlyAccess: 'Early access: talk to us',
} as const;

export const nav = [
  { href: '/pricing/', label: 'Pricing' },
  { href: '/open-source/', label: 'Open source' },
  { href: '/security/', label: 'Security' },
  { href: '/blog/', label: 'Blog' },
  { href: '/changelog/', label: 'Changelog' },
] as const;
