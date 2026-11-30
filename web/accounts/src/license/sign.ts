// SPDX-License-Identifier: Apache-2.0
// The license file format of ADR-0013 section 9. The coordinator's pkg/license verifies it.
// This module uses only WebCrypto and erasable TypeScript, so Node runs it as is.

export const TIERS = ['team', 'business'] as const;
export type Tier = (typeof TIERS)[number];

export const FEATURES = [
  'sso',
  'scim',
  'audit_export',
  'multi_org',
  'approval_policies',
  'slack_advanced',
  'analytics',
] as const;
export type Feature = (typeof FEATURES)[number];

export interface LicenseClaims {
  readonly lid: string;
  readonly org: string;
  readonly org_name: string;
  readonly tier: Tier;
  readonly seats: number;
  readonly iat: number;
  readonly exp: number;
  readonly features: readonly Feature[];
}

export interface SigningKey {
  readonly kid: string;
  readonly key: CryptoKey;
}

const SIGNED_PREFIX = 'zentri-license-v1.';

export async function importSigningKey(jwk: JsonWebKey): Promise<SigningKey> {
  if (jwk.kty !== 'OKP' || jwk.crv !== 'Ed25519' || jwk.d === undefined || jwk.x === undefined) {
    throw new Error('the license signing key must be a private Ed25519 JWK');
  }
  const key = await crypto.subtle.importKey(
    'jwk',
    { kty: 'OKP', crv: 'Ed25519', d: jwk.d, x: jwk.x },
    { name: 'Ed25519' },
    false,
    ['sign'],
  );
  return { kid: await keyId(base64urlDecode(jwk.x)), key };
}

export async function keyId(publicKey: Uint8Array<ArrayBuffer>): Promise<string> {
  const digest = new Uint8Array(await crypto.subtle.digest('SHA-256', publicKey));
  return Array.from(digest.subarray(0, 8), (b) => b.toString(16).padStart(2, '0')).join('');
}

export async function signLicense(signer: SigningKey, claims: LicenseClaims): Promise<string> {
  const encoded = base64urlEncode(new TextEncoder().encode(JSON.stringify(parseClaims(claims))));
  const message = new TextEncoder().encode(SIGNED_PREFIX + encoded);
  const sig = new Uint8Array(await crypto.subtle.sign('Ed25519', signer.key, message));
  return `${JSON.stringify({ v: 1, kid: signer.kid, claims: encoded, sig: base64urlEncode(sig) })}\n`;
}

export function parseClaims(value: unknown): LicenseClaims {
  if (typeof value !== 'object' || value === null) throw new Error('claims must be an object');
  const v: Record<string, unknown> = { ...value };
  const { lid, org, org_name, tier, seats, iat, exp, features } = v;
  if (typeof lid !== 'string' || lid === '') throw new Error('claims.lid must be a string');
  if (typeof org !== 'string' || org === '') throw new Error('claims.org must be a string');
  if (typeof org_name !== 'string') throw new Error('claims.org_name must be a string');
  if (!isTier(tier)) throw new Error('claims.tier must be team or business');
  if (!isPositiveInt(seats)) throw new Error('claims.seats must be a positive integer');
  if (!isPositiveInt(iat) || !isPositiveInt(exp) || exp <= iat) {
    throw new Error('claims.iat and claims.exp must be Unix seconds with exp after iat');
  }
  if (!Array.isArray(features) || !features.every(isFeature)) {
    throw new Error('claims.features must list known features');
  }
  return { lid, org, org_name, tier, seats, iat, exp, features: [...new Set(features)] };
}

function isTier(value: unknown): value is Tier {
  return TIERS.some((t) => t === value);
}

function isFeature(value: unknown): value is Feature {
  return FEATURES.some((f) => f === value);
}

function isPositiveInt(value: unknown): value is number {
  return typeof value === 'number' && Number.isSafeInteger(value) && value > 0;
}

export function base64urlEncode(bytes: Uint8Array): string {
  let binary = '';
  for (const b of bytes) binary += String.fromCharCode(b);
  return btoa(binary).replaceAll('+', '-').replaceAll('/', '_').replace(/=+$/, '');
}

export function base64urlDecode(text: string): Uint8Array<ArrayBuffer> {
  if (!/^[A-Za-z0-9_-]*$/.test(text)) throw new Error('not base64url');
  const b64 = text.replaceAll('-', '+').replaceAll('_', '/');
  const binary = atob(b64 + '='.repeat((4 - (b64.length % 4)) % 4));
  return Uint8Array.from(binary, (c) => c.charCodeAt(0));
}
