// SPDX-License-Identifier: Apache-2.0
import { describe, expect, it } from 'vitest';
import { analyticsFrom } from '../../src/lib/analytics';

describe('analyticsFrom', () => {
  it('is off by default', () => {
    expect(analyticsFrom({})).toBeNull();
    expect(analyticsFrom({ PUBLIC_ANALYTICS: 'off' })).toBeNull();
  });

  it('needs a domain for Plausible', () => {
    expect(() => analyticsFrom({ PUBLIC_ANALYTICS: 'plausible' })).toThrow(
      /PUBLIC_PLAUSIBLE_DOMAIN/,
    );
    expect(
      analyticsFrom({ PUBLIC_ANALYTICS: 'plausible', PUBLIC_PLAUSIBLE_DOMAIN: 'zentri.dev' }),
    ).toEqual({
      kind: 'plausible',
      src: 'https://plausible.io/js/script.js',
      domain: 'zentri.dev',
    });
  });

  it('needs a beacon token for Cloudflare', () => {
    expect(() => analyticsFrom({ PUBLIC_ANALYTICS: 'cloudflare' })).toThrow(
      /PUBLIC_CF_BEACON_TOKEN/,
    );
  });

  it('rejects an unknown provider', () => {
    expect(() => analyticsFrom({ PUBLIC_ANALYTICS: 'ga' })).toThrow(
      /off, plausible, or cloudflare/,
    );
  });
});
