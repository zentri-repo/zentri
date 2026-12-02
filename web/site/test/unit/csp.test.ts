// SPDX-License-Identifier: Apache-2.0
import { createHash } from 'node:crypto';
import { describe, expect, it } from 'vitest';
import { securityHeaders } from '../../../csp.mjs';

const sha = (body: string) => `'sha256-${createHash('sha256').update(body).digest('base64')}'`;
const csp = (rules: string) => /Content-Security-Policy: (.*)/.exec(rules)?.[1] ?? '';

describe('securityHeaders', () => {
  it('allows each distinct inline script by hash, and no external script', () => {
    const pages = [
      '<script>a()</script><script type="module">b()</script><script src="/x.js"></script>',
      '<script>a()</script>',
    ];
    const policy = csp(securityHeaders(pages));
    expect(policy).toContain(`script-src 'self' ${[sha('a()'), sha('b()')].sort().join(' ')};`);
    expect(policy).not.toMatch(/script-src[^;]*unsafe-inline/);
    expect(policy).toContain("frame-ancestors 'none'");
    expect(policy).toContain("object-src 'none'");
  });

  it('allows WebAssembly only when asked', () => {
    expect(csp(securityHeaders([]))).not.toContain('wasm-unsafe-eval');
    expect(csp(securityHeaders([], { wasm: true }))).toContain("'wasm-unsafe-eval'");
  });

  it('applies to every path', () => {
    expect(securityHeaders([]).split('\n')[0]).toBe('/*');
  });
});
