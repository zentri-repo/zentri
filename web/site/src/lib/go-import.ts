// SPDX-License-Identifier: Apache-2.0

// The meta tags the Go tools read on https://zentri.dev/zentri/. The module
// path matches the module line in the repository's go.mod.
export const modulePath = 'zentri.dev/zentri';

export function goImport(repoUrl: string): string {
  return `${modulePath} git ${repoUrl}`;
}

export function goSource(repoUrl: string): string {
  return `${modulePath} ${repoUrl} ${repoUrl}/tree/main{/dir} ${repoUrl}/blob/main{/dir}/{file}#L{line}`;
}
