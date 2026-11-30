// SPDX-License-Identifier: Apache-2.0
import { readFileSync } from 'node:fs';
import { describe, expect, it } from 'vitest';
import { ogSlug } from '../../src/lib/pages';
import { distFile, servedPaths } from '../site-pages';

describe('every page', () => {
  it('is audited by Lighthouse', () => {
    const config = JSON.parse(
      readFileSync(new URL('../../lighthouserc.json', import.meta.url), 'utf8'),
    ) as {
      ci: { collect: { url: string[] } };
    };
    const expected = servedPaths().map((path) => `http://localhost/${distFile(path)}`);
    expect([...config.ci.collect.url].sort()).toEqual([...expected].sort());
  });

  it('gets its own Open Graph image', () => {
    const slugs = servedPaths().map((path) => ogSlug(path.replace(/\.html$/, '')));
    expect(new Set(slugs).size).toBe(slugs.length);
  });
});
