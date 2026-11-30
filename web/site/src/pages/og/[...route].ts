// SPDX-License-Identifier: Apache-2.0
// Draws one Open Graph image per page at build time (ADR-0012). The slug for
// each page comes from ogSlug, the same function the layout uses to link it.
import { OGImageRoute } from 'astro-og-canvas';
import { allPosts, postMeta } from '../../lib/blog';
import { ogSlug, pages, type PageMeta } from '../../lib/pages';

const entries: PageMeta[] = [...Object.values(pages), ...(await allPosts()).map(postMeta)];

// The renderer reads font files relative to the working directory, which is
// web/site for every build script. They sit outside public/ so the built site
// does not ship 400 KB of fonts that no page loads.
const fonts = ['./src/og-fonts/IBMPlexSans-SemiBold.ttf', './src/og-fonts/IBMPlexSans-Regular.ttf'];

export const { getStaticPaths, GET } = await OGImageRoute({
  pages: Object.fromEntries(entries.map((page) => [ogSlug(page.path), page])),
  getSlug: (slug) => `${slug}.png`,
  getImageOptions: (_slug, page: PageMeta) => ({
    title: page.title,
    description: page.description,
    bgGradient: [[15, 15, 15]],
    border: { color: [218, 250, 156], width: 16, side: 'block-start' },
    padding: 80,
    fonts,
    font: {
      title: { families: ['IBM Plex Sans'], weight: 'SemiBold', size: 68, lineHeight: 1.15 },
      description: {
        families: ['IBM Plex Sans'],
        weight: 'Normal',
        size: 36,
        lineHeight: 1.4,
        color: [190, 190, 190],
      },
    },
  }),
});
