// SPDX-License-Identifier: Apache-2.0
import rss from '@astrojs/rss';
import type { APIRoute } from 'astro';
import { postPath, publishedPosts } from '../lib/blog';
import { pages } from '../lib/pages';
import { site } from '../site.config';

// Published posts only. A draft has a page but no feed item.
export const GET: APIRoute = async () => {
  const posts = await publishedPosts();
  return rss({
    title: `${site.name} blog`,
    description: pages.blog.description,
    site: site.url,
    items: posts.map((post) => ({
      title: post.data.title,
      description: post.data.description,
      pubDate: post.data.pubDate,
      link: postPath(post),
    })),
  });
};
