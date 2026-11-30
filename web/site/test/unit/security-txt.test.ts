// SPDX-License-Identifier: Apache-2.0
import { describe, expect, it } from 'vitest';
import { securityTxt } from '../../src/lib/security-txt';
import { placeholders, site } from '../../src/site.config';

const text = securityTxt({
  email: placeholders.securityEmail,
  siteUrl: site.url,
  expires: site.securityTxtExpires,
});

// Field name to every value it has, comments skipped (RFC 9116, section 2.4).
function fields(file: string): Map<string, string[]> {
  const out = new Map<string, string[]>();
  for (const line of file.split('\n')) {
    const match = /^([A-Za-z-]+): (.+)$/.exec(line);
    if (match?.[1] && match[2]) out.set(match[1], [...(out.get(match[1]) ?? []), match[2]]);
  }
  return out;
}

describe('security.txt', () => {
  const f = fields(text);

  it('has the fields RFC 9116 requires, once where it says once', () => {
    expect(f.get('Contact')).toEqual([`mailto:${placeholders.securityEmail}`]);
    expect(f.get('Expires')).toHaveLength(1);
    expect(f.get('Preferred-Languages')).toEqual(['en']);
  });

  it('points at itself and at the security page', () => {
    expect(f.get('Canonical')).toEqual(['https://zentri.dev/.well-known/security.txt']);
    expect(f.get('Policy')).toEqual(['https://zentri.dev/security/']);
  });

  it('has only comment and field lines', () => {
    const other = text.split('\n').filter((line) => line && !line.startsWith('# '));
    expect(other.every((line) => /^[A-Za-z-]+: \S/.test(line))).toBe(true);
  });

  // This fails once the date passes. Move securityTxtExpires forward in
  // src/site.config.ts, less than a year ahead.
  it('expires in the future, less than a year from now', () => {
    const expires = new Date(site.securityTxtExpires);
    expect(expires.toISOString()).toBe(site.securityTxtExpires);
    const days = (expires.getTime() - Date.now()) / 86_400_000;
    expect(days).toBeGreaterThan(0);
    expect(days).toBeLessThan(366);
  });
});
