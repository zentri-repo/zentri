// SPDX-License-Identifier: Apache-2.0
import { readdirSync, readFileSync } from 'node:fs';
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

// The Go vanity page is for the Go tools, not for search (ADR-0012).
const unlisted = new Set(['/zentri/', '/404/', ...draftPostPaths()]);

export default defineConfig({
  site: 'https://zentri.dev',
  integrations: [mdx(), sitemap({ filter: (page) => !unlisted.has(new URL(page).pathname) })],
  vite: { plugins: [tailwindcss()] },
});
