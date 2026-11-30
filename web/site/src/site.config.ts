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

export const site = {
  name: 'Zentri',
  url: 'https://zentri.dev',
  docsUrl: 'https://docs.zentri.dev',
  githubOrg,
  repoUrl: `https://github.com/${githubOrg}/zentri`,
} as const;
