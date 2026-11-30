// SPDX-License-Identifier: Apache-2.0
// The key ceremony of ADR-0013 section 12: node scripts/license-keygen.ts --out <path>
// Writes the private JWK to <path> with mode 0600 and prints only public values.
import { writeFileSync } from 'node:fs';
import { parseArgs } from 'node:util';
import { base64urlEncode, keyId } from '../src/license/sign.ts';

const { values } = parseArgs({ options: { out: { type: 'string' } } });
if (values.out === undefined) {
  process.stderr.write('usage: license-keygen.ts --out <path for the private key>\n');
  process.exit(2);
}
const pair = await crypto.subtle.generateKey({ name: 'Ed25519' }, true, ['sign', 'verify']);
if (!('privateKey' in pair)) throw new Error('Ed25519 key generation returned no key pair');
const priv = await crypto.subtle.exportKey('jwk', pair.privateKey);
const pub = new Uint8Array(await crypto.subtle.exportKey('raw', pair.publicKey));
const kid = await keyId(pub);
const x = base64urlEncode(pub);
writeFileSync(values.out, `${JSON.stringify({ kty: 'OKP', crv: 'Ed25519', x, d: priv.d })}\n`, {
  mode: 0o600,
  flag: 'wx',
});
process.stdout.write(
  [
    `Wrote the private key to ${values.out} (mode 0600). Never commit it or paste it anywhere.`,
    `kid:        ${kid}`,
    `public key: ${x}`,
    '',
    'Add this line to the trusted keys in pkg/license/keys.go:',
    `\t"${kid}": "${x}",`,
    '',
  ].join('\n'),
);
