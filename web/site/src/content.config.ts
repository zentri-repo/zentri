// SPDX-License-Identifier: Apache-2.0
import { readFile } from 'node:fs/promises';
import { defineCollection } from 'astro:content';
import { glob } from 'astro/loaders';
import { z } from 'astro/zod';
import { changelogBody } from './lib/changelog';
import { site } from './site.config';

// A draft post has its page, marked Draft, but stays out of the RSS feed and
// the sitemap.
const blog = defineCollection({
  loader: glob({ pattern: '**/*.mdx', base: './src/content/blog' }),
  schema: z.object({
    title: z.string(),
    description: z.string(),
    pubDate: z.coerce.date(),
    draft: z.boolean().default(false),
  }),
});

// One entry: the repository's CHANGELOG.md, read at build time.
const changelog = defineCollection({
  loader: {
    name: 'changelog',
    load: async ({ store, config, renderMarkdown, generateDigest }) => {
      const source = await readFile(new URL('../../CHANGELOG.md', config.root), 'utf8');
      const body = changelogBody(source, site.repoUrl);
      store.clear();
      store.set({
        id: 'changelog',
        data: {},
        body,
        rendered: await renderMarkdown(body),
        digest: generateDigest(body),
      });
    },
  },
  schema: z.object({}),
});

export const collections = { blog, changelog };
