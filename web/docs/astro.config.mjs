// SPDX-License-Identifier: Apache-2.0
import starlight from '@astrojs/starlight';
import { defineConfig } from 'astro/config';
import starlightLinksValidator from 'starlight-links-validator';
import starlightOpenAPI, { createOpenAPISidebarGroup } from 'starlight-openapi';

// The HTTP API reference renders the coordinator's OpenAPI document at build
// time, so it cannot drift from server/internal/api/openapi.yaml.
const httpAPI = createOpenAPISidebarGroup();

export default defineConfig({
  site: 'https://docs.zentri.dev',
  integrations: [
    starlight({
      title: 'Zentri docs',
      description: 'Run AI coding agents in parallel without duplicate work or edit collisions.',
      lastUpdated: false,
      customCss: ['./src/styles/custom.css'],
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
  ],
});
