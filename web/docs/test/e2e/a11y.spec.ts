// SPDX-License-Identifier: Apache-2.0
import AxeBuilder from '@axe-core/playwright';
import { expect, test, type Page } from '@playwright/test';
import { existsSync, readdirSync } from 'node:fs';
import { join, relative, sep } from 'node:path';

// Every page in the built docs, read from dist/ so a new page, including
// each HTTP API operation page the OpenAPI document adds, is checked
// without anyone listing it.
const dist = join(import.meta.dirname, '../../dist');

function builtPages(dir: string): string[] {
  return readdirSync(dir, { withFileTypes: true }).flatMap((entry) => {
    const full = join(dir, entry.name);
    if (entry.isDirectory()) {
      return entry.name === '_astro' || entry.name === 'pagefind' ? [] : builtPages(full);
    }
    if (entry.name !== 'index.html') return [];
    const rel = relative(dist, dir).split(sep).join('/');
    return [rel ? `/${rel}/` : '/'];
  });
}

if (!existsSync(join(dist, 'index.html'))) {
  throw new Error('web/docs/dist has no index.html. Run `pnpm build` first.');
}
const pages = [...builtPages(dist).sort(), '/404.html'];

// WCAG 2.2 AA, which includes 2.0 and 2.1 A and AA.
const tags = ['wcag2a', 'wcag2aa', 'wcag21a', 'wcag21aa', 'wcag22aa'];

// Expressive Code makes a code block that scrolls sideways focusable from an
// idle callback after load, and astro.config.mjs does the same for tables.
// Wait for both, so axe checks the page a reader gets and this also proves
// the scripts ran.
async function scrollersSettled(page: Page) {
  await page.waitForFunction(() =>
    [...document.querySelectorAll('pre, .sl-markdown-content table')].every(
      (box) => box.scrollWidth <= box.clientWidth || box.hasAttribute('tabindex'),
    ),
  );
}

test.describe.configure({ mode: 'parallel' });

// Light and dark on a desktop screen, and light on a phone, where wide
// tables and code blocks scroll.
const runs = [
  { scheme: 'light', width: 1280, height: 720 },
  { scheme: 'dark', width: 1280, height: 720 },
  { scheme: 'light', width: 390, height: 844 },
] as const;

for (const path of pages) {
  for (const { scheme, width, height } of runs) {
    test(`${path} has no WCAG 2.2 AA violations in ${scheme} mode at ${width}px`, async ({
      page,
      baseURL,
    }) => {
      // The docs load nothing from another host: no analytics, fonts, or CDN.
      const elsewhere: string[] = [];
      page.on('request', (req) => {
        const url = new URL(req.url());
        if (url.protocol !== 'data:' && url.host !== new URL(baseURL ?? '').host) {
          elsewhere.push(req.url());
        }
      });
      await page.setViewportSize({ width, height });
      await page.emulateMedia({ colorScheme: scheme, reducedMotion: 'reduce' });
      const res = await page.goto(path);
      expect(res?.status()).toBe(200);
      await scrollersSettled(page);
      const results = await new AxeBuilder({ page }).withTags(tags).analyze();
      expect(results.violations).toEqual([]);
      expect(elsewhere).toEqual([]);
    });
  }
}

test('search finds a page', async ({ page }) => {
  await page.goto('/');
  await page.getByRole('button', { name: 'Search' }).click();
  await page.locator('.pagefind-ui__search-input').fill('quickstart');
  await expect(page.locator('.pagefind-ui__result').first()).toBeVisible();
});
