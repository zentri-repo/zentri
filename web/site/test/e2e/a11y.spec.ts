// SPDX-License-Identifier: Apache-2.0
import AxeBuilder from '@axe-core/playwright';
import { expect, test } from '@playwright/test';
import { servedPaths } from '../site-pages';

// Every page the site serves, from the page registry and the blog.
const pages = servedPaths();

// WCAG 2.2 AA, which includes 2.0 and 2.1 A and AA.
const tags = ['wcag2a', 'wcag2aa', 'wcag21a', 'wcag21aa', 'wcag22aa'];

for (const path of pages) {
  for (const scheme of ['light', 'dark'] as const) {
    test(`${path} has no WCAG 2.2 AA violations in ${scheme} mode`, async ({ page }) => {
      await page.emulateMedia({ colorScheme: scheme, reducedMotion: 'reduce' });
      const res = await page.goto(path);
      expect(res?.status()).toBe(200);
      const results = await new AxeBuilder({ page }).withTags(tags).analyze();
      expect(results.violations).toEqual([]);
    });
  }
}
