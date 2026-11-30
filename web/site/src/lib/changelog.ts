// SPDX-License-Identifier: Apache-2.0
import { readFile } from 'node:fs/promises';

// The changelog page renders the repository's CHANGELOG.md at build time.
// The file's links are relative to the repository root, which the site does
// not serve, so they point at the file on GitHub instead.
export function changelogBody(markdown: string, repoUrl: string): string {
  // The page has its own h1, so the file's title goes.
  const body = markdown.replace(/^# .*\n+/, '');
  return rewriteRepoLinks(body, repoUrl);
}

// The body of the repository's CHANGELOG.md. The site lives in web/site, so
// the repository root is two levels above siteRoot.
export async function readChangelog(siteRoot: URL, repoUrl: string): Promise<string> {
  return changelogBody(await readFile(new URL('../../CHANGELOG.md', siteRoot), 'utf8'), repoUrl);
}

// Rewrites inline links whose target has no scheme and is not an anchor or a
// site path, such as (docs/architecture/schema.md#value-metrics).
export function rewriteRepoLinks(markdown: string, repoUrl: string): string {
  return markdown.replace(
    /\]\((?![a-z][a-z0-9+.-]*:|#|\/)(?:\.\/)?([^)\s]+)\)/gi,
    (_match, target: string) => `](${repoUrl}/blob/main/${target})`,
  );
}
