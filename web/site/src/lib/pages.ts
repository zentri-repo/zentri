// SPDX-License-Identifier: Apache-2.0
import { site } from '../site.config';

// One entry per page the site serves, except blog posts, which come from the
// blog collection. The layout reads its title and description here, and the
// OG route draws one image per entry, so the two cannot drift apart.
export interface PageMeta {
  path: string;
  title: string;
  description: string;
}

export const pages = {
  home: {
    path: '/',
    title: site.headline,
    description:
      'Zentri is a self-hosted, open-source coordinator for teams whose engineers run many AI coding agents. It is built so everyone works toward one goal without repeating a task or overwriting a teammate. It is pre-alpha.',
  },
  pricing: {
    path: '/pricing/',
    title: 'Pricing',
    description:
      'Community is free and self-hosted under Apache-2.0. Team and Business are in early access. Every plan runs on your own agent credentials.',
  },
  openSource: {
    path: '/open-source/',
    title: 'Open source',
    description:
      'The Zentri core is Apache-2.0. The ee directory is source-available under a draft license that still needs legal review.',
  },
  security: {
    path: '/security/',
    title: 'Security',
    description:
      'How Zentri is built to be self-hosted safely: the threat model, sandboxing, data handling, and how to report a vulnerability.',
  },
  blog: {
    path: '/blog/',
    title: 'Blog',
    description: 'Posts from the people who build Zentri.',
  },
  changelog: {
    path: '/changelog/',
    title: 'Changelog',
    description:
      'Every notable change to Zentri, built from CHANGELOG.md in the repository at the time of the build.',
  },
  terms: {
    path: '/legal/terms/',
    title: 'Terms of service',
    description: 'Draft terms of service for the Zentri website. They require legal review.',
  },
  privacy: {
    path: '/legal/privacy/',
    title: 'Privacy policy',
    description: 'Draft privacy policy for the Zentri website. It requires legal review.',
  },
  acceptableUse: {
    path: '/legal/acceptable-use/',
    title: 'Acceptable use policy',
    description: 'Draft acceptable use policy for Zentri. It requires legal review.',
  },
  goImport: {
    path: '/zentri/',
    title: 'Go module zentri.dev/zentri',
    description: `The Go import path zentri.dev/zentri resolves to ${site.repoLabel} on GitHub.`,
  },
  notFound: {
    path: '/404',
    title: 'Page not found',
    description: 'This page does not exist on zentri.dev.',
  },
} as const satisfies Record<string, PageMeta>;

// The OG image for a page path: "/" is og/index.png, "/legal/terms/" is
// og/legal/terms.png.
export function ogSlug(path: string): string {
  const trimmed = path.replace(/^\/+|\/+$/g, '');
  return trimmed === '' ? 'index' : trimmed;
}

export function ogImagePath(path: string): string {
  return `/og/${ogSlug(path)}.png`;
}

// The document title. The home page leads with the product name.
export function documentTitle(page: PageMeta): string {
  return page.path === '/' ? `${site.name} | ${page.title}` : `${page.title} | ${site.name}`;
}
