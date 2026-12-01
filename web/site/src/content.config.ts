// SPDX-License-Identifier: Apache-2.0
import { defineCollection } from 'astro:content';
import { glob } from 'astro/loaders';
import { z } from 'astro/zod';
import { readChangelog } from './lib/changelog';
import { site } from './site.config';

// A draft post has its page, marked Draft, but stays out of the RSS feed and
// the sitemap, and is served with X-Robots-Tag: noindex (astro.config.mjs).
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
      const body = await readChangelog(config.root, site.repoUrl);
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
