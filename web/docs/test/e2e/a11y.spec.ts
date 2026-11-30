// SPDX-License-Identifier: Apache-2.0
import AxeBuilder from '@axe-core/playwright';
import { expect, test } from '@playwright/test';

// Key pages: the landing page, a page from each hand-written section that
// readers start from, a generated reference page, the HTTP API overview, and
// one HTTP API operation page. lighthouserc.json lists the same pages.
const pages = [
  '/',
  '/getting-started/quickstart/',
  '/concepts/three-catches/',
  '/guides/engineers-day/',
  '/compliance/',
  '/reference/cli/',
  '/reference/http-api/',
  '/reference/http-api/operations/registerintent/',
];

// WCAG 2.2 AA, which includes 2.0 and 2.1 A and AA.
const tags = ['wcag2a', 'wcag2aa', 'wcag21a', 'wcag21aa', 'wcag22aa'];

for (const path of pages) {
  for (const scheme of ['light', 'dark'] as const) {
    test(`${path} has no WCAG 2.2 AA violations in ${scheme} mode`, async ({ page }) => {
      await page.emulateMedia({ colorScheme: scheme, reducedMotion: 'reduce' });
      const res = await page.goto(path);
      expect(res?.status()).toBe(200);
      // Expressive Code makes a code block that scrolls sideways focusable
      // from an idle callback after load. Wait for it, so axe checks the
      // page a reader gets and this also proves the script ran.
      await page.waitForFunction(() =>
        [...document.querySelectorAll('pre')].every(
          (pre) => pre.scrollWidth <= pre.clientWidth || pre.hasAttribute('tabindex'),
        ),
      );
      const results = await new AxeBuilder({ page }).withTags(tags).analyze();
      expect(results.violations).toEqual([]);
    });
  }
}

test('search finds a page', async ({ page }) => {
  await page.goto('/');
  await page.getByRole('button', { name: 'Search' }).click();
  await page.locator('.pagefind-ui__search-input').fill('quickstart');
  await expect(page.locator('.pagefind-ui__result').first()).toBeVisible();
});
