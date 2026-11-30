// SPDX-License-Identifier: Apache-2.0
// Every page the built site serves, as a browser asks for it: the page
// registry plus one page per blog post. The accessibility test walks this
// list, and a unit test holds lighthouserc.json to it, so a new page is
// checked by both without anyone remembering to add it.
import { readdirSync } from 'node:fs';
import { pages } from '../src/lib/pages';

const blogDir = new URL('../src/content/blog/', import.meta.url);

export function servedPaths(): string[] {
  const registry = Object.values(pages).map((page) =>
    // Hosts serve 404.html for a missing path; the page has no directory.
    page.path === '/404' ? '/404.html' : page.path,
  );
  const posts = readdirSync(blogDir)
    .filter((name) => name.endsWith('.mdx'))
    .sort()
    .map((name) => `/blog/${name.replace(/\.mdx$/, '')}/`);
  return [...registry, ...posts];
}

// The file in dist that answers a path: "/pricing/" is pricing/index.html.
export function distFile(path: string): string {
  const file = path.endsWith('/') ? `${path}index.html` : path;
  return file.replace(/^\//, '');
}
