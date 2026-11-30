// SPDX-License-Identifier: Apache-2.0
import { randomBytes } from 'node:crypto';
import { describe, expect, it } from 'vitest';
import { RequestVerifier, sign, teamIdOf } from '../src/verify.js';

const NOW_SECONDS = 1_800_000_000;

function setup() {
  const secret = randomBytes(32).toString('hex');
  const verifier = new RequestVerifier({ secret, now: () => NOW_SECONDS * 1000 });
  const signed = (body: string, timestamp = NOW_SECONDS, key = secret) => ({
    signature: sign({ secret: key, timestamp, body }),
    timestamp: String(timestamp),
    body: Buffer.from(body),
  });
  return { secret, verifier, signed };
}

describe('RequestVerifier', () => {
  it('accepts a request signed with the signing secret', () => {
    const { verifier, signed } = setup();
    expect(verifier.verify(signed('team_id=T1&text=help'))).toEqual({ ok: true });
  });

  it('rejects a forged signature', () => {
    const { verifier, signed } = setup();
    const forged = signed('team_id=T1', NOW_SECONDS, randomBytes(32).toString('hex'));
    expect(verifier.verify(forged)).toEqual({ ok: false, reason: 'bad_signature' });
  });

  it('rejects a body changed after signing', () => {
    const { verifier, signed } = setup();
    const request = { ...signed('text=help'), body: Buffer.from('text=unlink') };
    expect(verifier.verify(request)).toEqual({ ok: false, reason: 'bad_signature' });
  });

  it('rejects a timestamp more than five minutes old', () => {
    const { verifier, signed } = setup();
    expect(verifier.verify(signed('a=1', NOW_SECONDS - 301))).toEqual({
      ok: false,
      reason: 'stale',
    });
    expect(verifier.verify(signed('a=2', NOW_SECONDS - 300))).toEqual({ ok: true });
  });

  it('rejects a timestamp more than five minutes ahead', () => {
    const { verifier, signed } = setup();
    expect(verifier.verify(signed('a=1', NOW_SECONDS + 301))).toEqual({
      ok: false,
      reason: 'future',
    });
  });

  it('rejects a replay of a signature it already accepted', () => {
    const { verifier, signed } = setup();
    const request = signed('team_id=T1&text=help');
    expect(verifier.verify(request)).toEqual({ ok: true });
    expect(verifier.verify(request)).toEqual({ ok: false, reason: 'replayed' });
  });

  it('rejects missing or malformed headers', () => {
    const { verifier, signed } = setup();
    const request = signed('a=1');
    expect(verifier.verify({ ...request, signature: undefined })).toEqual({
      ok: false,
      reason: 'malformed',
    });
    expect(verifier.verify({ ...request, timestamp: 'soon' })).toEqual({
      ok: false,
      reason: 'malformed',
    });
    expect(verifier.verify({ ...request, signature: 'v0=zz' })).toEqual({
      ok: false,
      reason: 'malformed',
    });
  });
});

describe('teamIdOf', () => {
  it('reads the team from a slash command, an interaction, or a user', () => {
    expect(teamIdOf({ team_id: 'T1' })).toBe('T1');
    expect(teamIdOf({ team: { id: 'T2' }, user: { team_id: 'T9' } })).toBe('T2');
    expect(teamIdOf({ team: null, user: { id: 'U1', team_id: 'T3' } })).toBe('T3');
  });

  it('finds no team in a body without one', () => {
    expect(teamIdOf({ user: { id: 'U1' } })).toBeUndefined();
    expect(teamIdOf('team_id=T1')).toBeUndefined();
  });
});
