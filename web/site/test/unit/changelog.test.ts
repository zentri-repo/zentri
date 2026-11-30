// SPDX-License-Identifier: Apache-2.0
import { readFileSync } from 'node:fs';
import { describe, expect, it } from 'vitest';
import { changelogBody, readChangelog, rewriteRepoLinks } from '../../src/lib/changelog';

const repo = 'https://github.com/zentri-repo/zentri';

describe('rewriteRepoLinks', () => {
  it('points a repository path at the file on GitHub', () => {
    expect(rewriteRepoLinks('see [schema](docs/architecture/schema.md#value-metrics)', repo)).toBe(
      `see [schema](${repo}/blob/main/docs/architecture/schema.md#value-metrics)`,
    );
    expect(rewriteRepoLinks('[a](./deploy/.env.example)', repo)).toBe(
      `[a](${repo}/blob/main/deploy/.env.example)`,
    );
  });

  it('leaves absolute links, anchors, and site paths alone', () => {
    const kept = '[a](https://x.dev/y) [b](#unreleased) [c](/security/) [d](mailto:a@b.c)';
    expect(rewriteRepoLinks(kept, repo)).toBe(kept);
  });
});

describe('changelogBody', () => {
  it('drops the title, which the page supplies', () => {
    expect(changelogBody('# Changelog\n\n## Unreleased\n\n- a\n', repo)).toBe(
      '## Unreleased\n\n- a\n',
    );
  });
});

describe('readChangelog', () => {
  it("reads the repository's CHANGELOG.md, with every link absolute", async () => {
    const source = readFileSync(new URL('../../../../CHANGELOG.md', import.meta.url), 'utf8');
    const body = await readChangelog(new URL('../../', import.meta.url), repo);
    expect(body).toBe(changelogBody(source, repo));
    expect(body).toMatch(/^## /m);
    const targets = [...body.matchAll(/\]\(([^)\s]+)\)/g)].map((m) => m[1]);
    expect(targets.filter((t) => !/^(https?:|mailto:|#|\/)/.test(t ?? ''))).toEqual([]);
  });
});
