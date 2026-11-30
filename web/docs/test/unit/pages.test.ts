// SPDX-License-Identifier: Apache-2.0
import { readdirSync, readFileSync } from 'node:fs';
import { join, relative } from 'node:path';
import { describe, expect, it } from 'vitest';

const root = join(import.meta.dirname, '../../src/content/docs');

function pages(dir: string): string[] {
  return readdirSync(dir, { withFileTypes: true }).flatMap((e) => {
    const p = join(dir, e.name);
    if (e.isDirectory()) return pages(p);
    return /\.mdx?$/.test(e.name) ? [p] : [];
  });
}

function frontmatter(text: string): string {
  const m = /^---\n([\s\S]*?)\n---\n/.exec(text);
  return m?.[1] ?? '';
}

describe('docs pages', () => {
  const all = pages(root);

  it('exist', () => {
    expect(all.length).toBeGreaterThan(0);
  });

  for (const p of all) {
    const name = relative(root, p);
    const text = readFileSync(p, 'utf8');
    const fm = frontmatter(text);

    it(`${name} has a title and a description`, () => {
      expect(fm).toMatch(/^title: \S/m);
      expect(fm).toMatch(/^description: \S/m);
    });

    it(`${name} uses no em dash`, () => {
      expect(text).not.toContain('—');
    });
  }
});
