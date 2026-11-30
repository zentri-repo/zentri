// SPDX-License-Identifier: Apache-2.0
import { describe, expect, it } from 'vitest';
import { LIMITS, windowFor } from '../../src/ratelimit.ts';

describe('rate-limit windows', () => {
  it('starts each window on a multiple of its length, so every hit in it shares one row', () => {
    const hour = { max: 3, windowSec: 3600 };

    expect(windowFor(hour, 7200)).toEqual({ start: 7200, end: 10800 });
    expect(windowFor(hour, 10799)).toEqual({ start: 7200, end: 10800 });
    expect(windowFor(hour, 10800)).toEqual({ start: 10800, end: 14400 });
  });

  it('uses the limits ADR-0013 sets', () => {
    expect(LIMITS).toEqual({
      auth_post: { max: 10, windowSec: 600 },
      link_sent: { max: 3, windowSec: 3600 },
      oauth_or_confirm: { max: 20, windowSec: 600 },
      license_generate: { max: 10, windowSec: 86400 },
    });
  });
});
