// SPDX-License-Identifier: Apache-2.0
// The license file format of ADR-0013 section 9, checked against a key made for this run.
import { describe, expect, it } from 'vitest';
import { z } from 'zod';
import {
  base64urlDecode,
  base64urlEncode,
  importSigningKey,
  keyId,
  parseClaims,
  signLicense,
  type LicenseClaims,
} from '../../src/license/sign.ts';

const CLAIMS: LicenseClaims = {
  lid: 'lic_1',
  org: 'org_1',
  org_name: 'Example Ltd',
  tier: 'team',
  seats: 10,
  iat: 1_800_000_000,
  exp: 1_831_536_000,
  features: ['sso', 'audit_export'],
};

const Envelope = z.strictObject({
  v: z.literal(1),
  kid: z.string(),
  claims: z.string(),
  sig: z.string(),
});

async function keyPair(): Promise<{ jwk: JsonWebKey; publicKey: CryptoKey }> {
  const pair = await crypto.subtle.generateKey({ name: 'Ed25519' }, true, ['sign', 'verify']);
  if (!('privateKey' in pair)) throw new Error('expected a key pair');
  const jwk = await crypto.subtle.exportKey('jwk', pair.privateKey);
  if (jwk instanceof ArrayBuffer) throw new Error('expected a JWK');
  return { jwk, publicKey: pair.publicKey };
}

describe('license signing', () => {
  it('signs the prefixed claims so the public key verifies them, and names the key', async () => {
    const { jwk, publicKey } = await keyPair();
    const file = await signLicense(await importSigningKey(jwk), CLAIMS);
    const envelope = Envelope.parse(JSON.parse(file));
    const signed = new TextEncoder().encode(`zentri-license-v1.${envelope.claims}`);

    expect(file.endsWith('}\n')).toBe(true);
    expect(envelope.kid).toBe(await keyId(base64urlDecode(jwk.x ?? '')));
    expect(
      await crypto.subtle.verify('Ed25519', publicKey, base64urlDecode(envelope.sig), signed),
    ).toBe(true);
    expect(JSON.parse(new TextDecoder().decode(base64urlDecode(envelope.claims)))).toEqual(CLAIMS);
  });

  it('makes the key ID from the first 8 bytes of the SHA-256 of the public key', async () => {
    const zeros = new Uint8Array(32);
    const digest = new Uint8Array(await crypto.subtle.digest('SHA-256', zeros));

    expect(await keyId(zeros)).toBe(
      Array.from(digest.subarray(0, 8), (b) => b.toString(16).padStart(2, '0')).join(''),
    );
    expect(await keyId(zeros)).toMatch(/^[0-9a-f]{16}$/);
  });

  it('refuses claims the coordinator would refuse', () => {
    for (const bad of [
      { ...CLAIMS, tier: 'enterprise' },
      { ...CLAIMS, seats: 0 },
      { ...CLAIMS, seats: 1.5 },
      { ...CLAIMS, exp: CLAIMS.iat },
      { ...CLAIMS, features: ['teleport'] },
      { ...CLAIMS, lid: '' },
    ]) {
      expect(() => parseClaims(bad)).toThrow();
    }
    expect(parseClaims({ ...CLAIMS, features: ['sso', 'sso'] }).features).toEqual(['sso']);
  });

  it('refuses a public-only or non-Ed25519 key', async () => {
    const { jwk } = await keyPair();
    const publicOnly: JsonWebKey = { kty: jwk.kty, crv: jwk.crv, x: jwk.x };

    await expect(importSigningKey(publicOnly)).rejects.toThrow(/private Ed25519/);
    await expect(importSigningKey({ ...jwk, crv: 'X25519' })).rejects.toThrow(/private Ed25519/);
  });

  it('writes base64url with no padding and reads it back', () => {
    const bytes = new Uint8Array([251, 255, 191, 0, 1]);

    expect(base64urlEncode(bytes)).toBe('-_-_AAE');
    expect([...base64urlDecode('-_-_AAE')]).toEqual([...bytes]);
    expect(() => base64urlDecode('+/+/AAE=')).toThrow(/base64url/);
  });
});
