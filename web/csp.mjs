// SPDX-License-Identifier: Apache-2.0
// Security headers for the Cloudflare Pages sites (zentri.dev, docs.zentri.dev).
// Astro and Starlight inline a few scripts in every page, so the policy allows
// each one by its SHA-256 hash instead of 'unsafe-inline'. The hashes are read
// from the built pages, so the policy cannot drift from what is served.
import { createHash } from 'node:crypto';
import { readdirSync, readFileSync } from 'node:fs';
import { join } from 'node:path';
import { fileURLToPath } from 'node:url';

const INLINE_SCRIPT = /<script(?![^>]*\ssrc=)[^>]*>([\s\S]*?)<\/script>/g;

/** The sorted, de-duplicated 'sha256-…' sources of every inline script in the pages. */
export function inlineScriptHashes(pages) {
  const hashes = new Set();
  for (const html of pages) {
    for (const [, body] of html.matchAll(INLINE_SCRIPT)) {
      if (body.trim() === '') continue;
      hashes.add(`'sha256-${createHash('sha256').update(body).digest('base64')}'`);
    }
  }
  return [...hashes].sort();
}

/**
 * The `/*` rule for Pages' _headers file.
 * wasm: allow WebAssembly compilation (Pagefind search in the docs).
 */
export function securityHeaders(pages, { wasm = false } = {}) {
  const script = ["'self'", ...(wasm ? ["'wasm-unsafe-eval'"] : []), ...inlineScriptHashes(pages)];
  const csp = [
    "default-src 'self'",
    `script-src ${script.join(' ')}`,
    // Astro islands and Expressive Code set style attributes, which hashes cannot cover.
    "style-src 'self' 'unsafe-inline'",
    "img-src 'self' data:",
    "font-src 'self'",
    "connect-src 'self'",
    "object-src 'none'",
    "base-uri 'self'",
    "form-action 'self'",
    "frame-ancestors 'none'",
    'upgrade-insecure-requests',
  ].join('; ');
  return [
    '/*',
    `  Content-Security-Policy: ${csp}`,
    '  X-Content-Type-Options: nosniff',
    '  X-Frame-Options: DENY',
    '  Referrer-Policy: strict-origin-when-cross-origin',
    '  Permissions-Policy: camera=(), microphone=(), geolocation=(), payment=()',
    '',
  ].join('\n');
}

function htmlFiles(dir) {
  return readdirSync(dir, { recursive: true })
    .filter((name) => String(name).endsWith('.html'))
    .map((name) => readFileSync(join(dir, String(name)), 'utf8'));
}

/** The security header rules for a built site in `dir` (a file URL, as astro:build:done gives). */
export function securityHeadersFor(dir, options) {
  return securityHeaders(htmlFiles(fileURLToPath(dir)), options);
}
