// SPDX-License-Identifier: Apache-2.0
// The home page's collage shows what zt, the agent hooks and the Slack bot
// really print, not copy written for the page. Each line must be made of the
// sources' own strings, with a value from the story only where the source
// fills one in.
import { readFileSync } from 'node:fs';
import { describe, expect, it } from 'vitest';
import { steps, zentri } from '../../src/lib/story';

const repoFile = (path: string) =>
  readFileSync(new URL(`../../../../${path}`, import.meta.url), 'utf8');

// Where a source fills in a value, and where it pads one to a width. Both are
// private-use characters, which no source's text contains.
const VALUE = '';
const PADDED = '';

const escapes: Record<string, string> = { n: '\n', t: '\t' };
const unescape = (raw: string) => raw.replace(/\\(.)/g, (_, c: string) => escapes[c] ?? c);

// Go format verbs become values: %q keeps its quotes, a width pads.
const verbs = (text: string) =>
  text.replace(/%%|%([-+# 0]*)(\d+)?(?:\.\d+)?([a-zA-Z])/g, (verb, _flags, width, kind) => {
    if (verb === '%%') return '%';
    if (kind === 'q') return `"${VALUE}"`;
    return width === undefined ? VALUE : PADDED;
  });

// The string literals of a Go or TypeScript file, in source order. A template
// literal's ${...} is a value.
function literals(src: string, go: boolean): string[] {
  const out: string[] = [];
  let i = 0;
  const quoted = (quote: string) => {
    let raw = '';
    for (i++; i < src.length && src[i] !== quote && src[i] !== '\n'; i++) {
      const step = src[i] === '\\' ? 2 : 1;
      raw += src.slice(i, i + step);
      i += step - 1;
    }
    i++;
    return unescape(raw);
  };
  const template = (): string => {
    let text = '';
    i++;
    while (i < src.length && src[i] !== '`') {
      if (src[i] === '\\') {
        text += unescape(src.slice(i, i + 2));
        i += 2;
      } else if (src.startsWith('${', i)) {
        i += 2;
        expression();
        text += VALUE;
      } else text += src[i++];
    }
    i++;
    return text;
  };
  const expression = () => {
    for (let depth = 1; i < src.length;) {
      const c = src[i];
      if (c === '}' && --depth === 0) {
        i++;
        return;
      }
      if (c === '{') depth++;
      if (c === '`') out.push(template());
      else if (c === "'" || c === '"') out.push(quoted(c));
      else i++;
    }
  };
  while (i < src.length) {
    const c = src[i];
    if (src.startsWith('//', i)) {
      const end = src.indexOf('\n', i);
      i = end === -1 ? src.length : end;
    } else if (src.startsWith('/*', i)) {
      i = src.indexOf('*/', i) + 2;
    } else if (c === '"') {
      out.push(go ? verbs(quoted(c)) : quoted(c));
    } else if (c === "'") {
      // A Go rune is not text the product prints.
      const text = quoted(c);
      if (!go) out.push(text);
    } else if (c === '`') {
      if (go) {
        const end = src.indexOf('`', i + 1);
        out.push(src.slice(i + 1, end));
        i = end + 1;
      } else out.push(template());
    } else i++;
  }
  return out.filter((text) => text !== '');
}

// Every line a source can print: one line of a literal, or the end of one
// literal joined to the starts of up to three that follow it in the code, as
// fmt calls and + build a line.
function lines(fragments: string[]): string[] {
  const parts = fragments.map((text) => text.split('\n'));
  const all = new Set<string>();
  parts.forEach((pieces, j) => {
    pieces.forEach((piece) => all.add(piece));
    // A literal's last line runs on into the next literals until one of them
    // ends a line.
    let line = pieces.at(-1) ?? '';
    for (const next of parts.slice(j + 1, j + 4)) {
      line += next[0];
      all.add(line);
      if (next.length > 1) break;
    }
  });
  return [...all].filter((line) => line.trim() !== '');
}

const sources = [
  ['cli/internal/app/start.go', true],
  ['cli/internal/hook/hook.go', true],
  ['cli/internal/hook/render.go', true],
  ['server/internal/notices/digest.go', true],
  ['integrations/slack-bot/src/render.ts', false],
] as const;

const fragments = sources.flatMap(([path, go]) => literals(repoFile(path), go));
const printable = lines(fragments);

// A value can also be one of the sources' own fixed strings: a choice's help,
// a heading or a status the code picks from a table.
const fixed = [...new Set(fragments)]
  .filter((text) => text.length > 1 && !/[\n]/.test(text))
  .sort((a, b) => b.length - a.length);

const escapeRe = (text: string) => text.replace(/[.*+?^${}()|[\]\\]/g, '\\$&');
const slot = `(?:${VALUE}|${fixed.map(escapeRe).join('|')})?`;

function printed(text: string): boolean {
  const line = text.replace(/\{[^}]*\}/g, VALUE);
  return printable.some((source) => {
    const words = source.split(/[]/).filter((word) => word !== '');
    let at = 0;
    for (const word of words) {
      at = line.indexOf(word, at);
      if (at === -1) return false;
      at += word.length;
    }
    const pattern = source
      .split(/([])/)
      .map((part) => (part === VALUE ? slot : part === PADDED ? ` *${slot} *` : escapeRe(part)))
      .join('');
    return new RegExp(`^${pattern}$`).test(line);
  });
}

const termLines = steps.flatMap((step) =>
  step.window.kind === 'terminal'
    ? step.window.panes.flatMap((pane) =>
        pane.lines.filter((line) => line.kind !== 'command').map((line) => line.text),
      )
    : [],
);
const posts = steps.flatMap((step) => (step.window.kind === 'chat' ? step.window.posts : []));
const botLines = posts.filter((post) => post.by === zentri).flatMap((post) => post.lines);

describe('the collage', () => {
  it('reads the sources it checks against', () => {
    for (const line of [
      'Choices:',
      'Zentri notices:',
      'Zentri: another session holds a file this edit would change.',
      '*Question answered*',
    ]) {
      expect(printable).toContain(line);
    }
  });

  it('prints only what zt and the agent hooks print', () => {
    expect(termLines.filter((line) => !printed(line))).toEqual([]);
  });

  it('posts only what the Slack bot posts', () => {
    expect(botLines.filter((line) => !printed(line))).toEqual([]);
  });

  it('offers only buttons the Slack bot sends', () => {
    const labels = posts.flatMap((post) => post.buttons ?? []).map((button) => button.label);
    expect(labels.length).toBeGreaterThan(0);
    expect(labels.filter((label) => !fragments.includes(label))).toEqual([]);
  });

  it('would catch a line the product does not print', () => {
    expect(printed('Started session {8d918b06} for intent {f4414369}.')).toBe(false);
    expect(printed('Your request is queued. A developer will be in touch.')).toBe(false);
  });
});
