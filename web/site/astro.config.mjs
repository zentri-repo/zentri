// SPDX-License-Identifier: Apache-2.0
import { readdirSync, readFileSync, writeFileSync } from 'node:fs';
import { URL } from 'node:url';
import mdx from '@astrojs/mdx';
import sitemap from '@astrojs/sitemap';
import tailwindcss from '@tailwindcss/vite';
import { defineConfig } from 'astro/config';

// Draft posts have pages, but stay out of the sitemap as they stay out of
// the RSS feed. The config loads before the content layer, so it reads the
// frontmatter itself.
function draftPostPaths() {
  const dir = new URL('./src/content/blog/', import.meta.url);
  return readdirSync(dir)
    .filter((name) => name.endsWith('.mdx'))
    .filter((name) => {
      const frontmatter = readFileSync(new URL(name, dir), 'utf8').split(/^---$/m)[1] ?? '';
      return /^draft:\s*true\s*$/m.test(frontmatter);
    })
    .map((name) => `/blog/${name.replace(/\.mdx$/, '')}/`);
}

const drafts = draftPostPaths();

// The Go vanity page is for the Go tools, not for search (ADR-0012).
const unlisted = new Set(['/zentri/', '/404/', ...drafts]);

// Cloudflare Pages reads dist/_headers. A draft post is served with
// X-Robots-Tag: noindex, a header and not a meta tag, so Lighthouse's SEO
// audit of the built page still scores the page as it will be once published.
const draftNoindex = {
  name: 'zentri-draft-noindex',
  hooks: {
    'astro:build:done': ({ dir }) => {
      const rules = drafts.map((path) => `${path}\n  X-Robots-Tag: noindex\n`).join('');
      writeFileSync(new URL('_headers', dir), rules);
    },
  },
};

export default defineConfig({
  site: 'https://zentri.dev',
  integrations: [
    mdx(),
    sitemap({ filter: (page) => !unlisted.has(new URL(page).pathname) }),
    draftNoindex,
  ],
  vite: { plugins: [tailwindcss()] },
});
