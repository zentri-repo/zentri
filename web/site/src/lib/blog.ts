// SPDX-License-Identifier: Apache-2.0
import { getCollection, type CollectionEntry } from 'astro:content';
import type { PageMeta } from './pages';

export type Post = CollectionEntry<'blog'>;

// Every post, newest first. Drafts are included: they have pages.
export async function allPosts(): Promise<Post[]> {
  const posts = await getCollection('blog');
  return posts.sort(
    (a, b) => b.data.pubDate.getTime() - a.data.pubDate.getTime() || a.id.localeCompare(b.id),
  );
}

// Posts for the RSS feed: no drafts.
export async function publishedPosts(): Promise<Post[]> {
  return (await allPosts()).filter((post) => !post.data.draft);
}

export function postPath(post: Post): string {
  return `/blog/${post.id}/`;
}

export function postMeta(post: Post): PageMeta {
  return { path: postPath(post), title: post.data.title, description: post.data.description };
}

export function formatDate(date: Date): string {
  return date.toLocaleDateString('en-GB', {
    day: 'numeric',
    month: 'long',
    year: 'numeric',
    timeZone: 'UTC',
  });
}
