// SPDX-License-Identifier: Apache-2.0
// Rules for the text the site ships, checked over every source file.
import { readdirSync, readFileSync } from 'node:fs';
import { join, relative } from 'node:path';
import { fileURLToPath } from 'node:url';
import { describe, expect, it } from 'vitest';
import { placeholders } from '../../src/site.config';

const siteRoot = fileURLToPath(new URL('../../', import.meta.url));
const binary = /\.(png|jpe?g|gif|webp|avif|ico|woff2?|ttf|otf)$/;

function textFiles(dir: string): { path: string; text: string }[] {
  return readdirSync(join(siteRoot, dir), { recursive: true, withFileTypes: true })
    .filter((entry) => entry.isFile() && !binary.test(entry.name))
    .map((entry) => {
      const file = join(entry.parentPath, entry.name);
      return { path: relative(siteRoot, file), text: readFileSync(file, 'utf8') };
    });
}

const files = [...textFiles('src'), ...textFiles('public')];

// The words before and after an inline element on another line, which
// compressHTML joins with no space: "the\n<code>" renders as "the<code>".
const inline = 'a|code|strong|em|span|time|kbd';
const lostSpace = [
  new RegExp(`[\\w,.;:)]\\n\\s*<(?:${inline})\\b`),
  new RegExp(`</(?:${inline})>\\n\\s*[\\w(]`),
];

describe('site text', () => {
  it('has no em dashes', () => {
    expect(files.filter((f) => f.text.includes('—')).map((f) => f.path)).toEqual([]);
  });

  it('keeps every placeholder in src/site.config.ts', () => {
    for (const value of Object.values(placeholders)) {
      expect(value).toMatch(/^<[A-Z][A-Z0-9_]{2,}>$/);
    }
    const holders = files.filter((f) => /<[A-Z][A-Z0-9_]{2,}>/.test(f.text)).map((f) => f.path);
    expect(holders).toEqual(['src/site.config.ts']);
  });

  it('keeps the space between a word and an inline element across a line break', () => {
    const templates = files.filter((f) => f.path.endsWith('.astro'));
    const broken = templates.flatMap((f) => {
      const markup = f.text.replace(/^---\n[\s\S]*?\n---\n/, '');
      return lostSpace.flatMap((re) => {
        const match = re.exec(markup);
        return match ? [`${f.path}: ${JSON.stringify(match[0])}`] : [];
      });
    });
    expect(broken).toEqual([]);
  });
});
