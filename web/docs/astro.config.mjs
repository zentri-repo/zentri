// SPDX-License-Identifier: Apache-2.0
import starlight from '@astrojs/starlight';
import { writeFileSync } from 'node:fs';
import { URL } from 'node:url';
import { defineConfig } from 'astro/config';
import starlightLinksValidator from 'starlight-links-validator';
import starlightOpenAPI, { createOpenAPISidebarGroup } from 'starlight-openapi';
import { securityHeadersFor } from '../csp.mjs';

// The HTTP API reference renders the coordinator's OpenAPI document at build
// time, so it cannot drift from server/internal/api/openapi.yaml.
const httpAPI = createOpenAPISidebarGroup();

// Starlight lets a wide table scroll sideways, but a keyboard can only scroll
// a box it can focus (WCAG 2.1.1, axe scrollable-region-focusable). Like
// Expressive Code does for code blocks, make a table focusable while, and
// only while, it scrolls.
const focusScrollingTables = `addEventListener('DOMContentLoaded', () => {
  const observer = new ResizeObserver((entries) => {
    for (const { target } of entries) {
      if (target.scrollWidth > target.clientWidth) target.tabIndex = 0;
      else target.removeAttribute('tabindex');
    }
  });
  for (const table of document.querySelectorAll('.sl-markdown-content table')) observer.observe(table);
});`;

// Cloudflare Pages reads dist/_headers (../csp.mjs). Pagefind search compiles
// WebAssembly, so the policy allows that.
const headers = {
  name: 'zentri-headers',
  hooks: {
    'astro:build:done': ({ dir }) => {
      writeFileSync(new URL('_headers', dir), securityHeadersFor(dir, { wasm: true }));
    },
  },
};

export default defineConfig({
  site: 'https://docs.zentri.dev',
  integrations: [
    starlight({
      title: 'Zentri docs',
      description: 'Run AI coding agents in parallel without duplicate work or edit collisions.',
      lastUpdated: false,
      customCss: ['./src/styles/custom.css'],
      head: [{ tag: 'script', content: focusScrollingTables }],
      plugins: [
        // The validator sees only content pages, not the routes
        // starlight-openapi injects, so it cannot check links to them.
        // linkinator checks them in the built site instead (pnpm build).
        starlightLinksValidator({
          exclude: ['/reference/http-api/', '/reference/http-api/**'],
        }),
        starlightOpenAPI([
          {
            base: 'reference/http-api',
            schema: '../../server/internal/api/openapi.yaml',
            sidebar: { label: 'HTTP API', group: httpAPI, operations: { badges: true } },
          },
        ]),
      ],
      sidebar: [
        { label: 'Getting started', items: [{ autogenerate: { directory: 'getting-started' } }] },
        { label: 'Concepts', items: [{ autogenerate: { directory: 'concepts' } }] },
        { label: 'Guides', items: [{ autogenerate: { directory: 'guides' } }] },
        { label: 'Agents', items: [{ autogenerate: { directory: 'agents' } }] },
        { label: 'Integrations', items: [{ autogenerate: { directory: 'integrations' } }] },
        {
          label: 'Reference',
          items: [{ autogenerate: { directory: 'reference' } }, httpAPI],
        },
        {
          label: 'Self-hosting and operations',
          items: [{ autogenerate: { directory: 'self-hosting' } }],
        },
        {
          label: 'Compliance and credentials',
          items: [{ autogenerate: { directory: 'compliance' } }],
        },
        { label: 'Contributing', items: [{ autogenerate: { directory: 'contributing' } }] },
      ],
    }),
    headers,
  ],
});
