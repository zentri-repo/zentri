// SPDX-License-Identifier: Apache-2.0
// The home page demo shows real zt output, not copy written for the page.
import { readFileSync } from 'node:fs';
import { describe, expect, it } from 'vitest';
import { panes, shown } from '../../src/lib/demo';

const repoFile = (path: string) =>
  readFileSync(new URL(`../../../../${path}`, import.meta.url), 'utf8');

const readmeLines = new Set(repoFile('README.md').split('\n'));
const lines = panes.flatMap((pane) => pane.lines);

describe('the terminal demo', () => {
  it('copies every line but the prompt from the README', () => {
    const missing = lines
      .filter((line) => line.kind !== 'prompt')
      .map(shown)
      .filter((text) => !readmeLines.has(text));
    expect(missing).toEqual([]);
  });

  it('asks the question zt start asks on a terminal', () => {
    const format = /"(Choose 1-%d or a name \[%s\]: )"/.exec(
      repoFile('cli/internal/app/start.go'),
    )?.[1];
    expect(format).toBeDefined();
    const choices = lines.filter((line) => /^ {2}\d\) /.test(line.text));
    const fallback = /^ {2}\d\) (\S+) .*\(default\)$/.exec(
      choices.find((line) => line.text.endsWith('(default)'))?.text ?? '',
    )?.[1];
    const prompts = lines.filter((line) => line.kind === 'prompt').map((line) => line.text);
    expect(prompts).toEqual([
      format?.replace('%d', String(choices.length)).replace('%s', fallback ?? ''),
    ]);
  });
});
