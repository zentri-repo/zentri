// SPDX-License-Identifier: Apache-2.0

// Analytics are off unless a build sets PUBLIC_ANALYTICS. With it off, the
// site loads no script from any other origin (ADR-0012).
export type Analytics =
  | { kind: 'plausible'; src: string; domain: string }
  | { kind: 'cloudflare'; src: string; token: string };

export function analyticsFrom(env: Record<string, string | undefined>): Analytics | null {
  const kind = env['PUBLIC_ANALYTICS'] ?? 'off';
  switch (kind) {
    case 'off':
    case '':
      return null;
    case 'plausible': {
      const domain = required(env, 'PUBLIC_PLAUSIBLE_DOMAIN');
      const src = env['PUBLIC_PLAUSIBLE_SRC'] ?? 'https://plausible.io/js/script.js';
      return { kind, src, domain };
    }
    case 'cloudflare': {
      const token = required(env, 'PUBLIC_CF_BEACON_TOKEN');
      return { kind, src: 'https://static.cloudflareinsights.com/beacon.min.js', token };
    }
    default:
      throw new Error(`PUBLIC_ANALYTICS must be off, plausible, or cloudflare, not ${kind}`);
  }
}

function required(env: Record<string, string | undefined>, name: string): string {
  const v = env[name];
  if (!v) throw new Error(`${name} is required when PUBLIC_ANALYTICS is set`);
  return v;
}
