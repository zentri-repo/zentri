// SPDX-License-Identifier: Apache-2.0
// Signs one license offline: node scripts/issue-license.ts --key <private.jwk> < claims.json
// The Go interop test runs this file to sign with the Worker's own code.
import { readFileSync } from 'node:fs';
import { parseArgs } from 'node:util';
import { importSigningKey, parseClaims, signLicense } from '../src/license/sign.ts';

const { values } = parseArgs({ options: { key: { type: 'string' } } });
if (values.key === undefined) {
  process.stderr.write('usage: issue-license.ts --key <private.jwk> < claims.json\n');
  process.exit(2);
}
const jwk: unknown = JSON.parse(readFileSync(values.key, 'utf8'));
if (typeof jwk !== 'object' || jwk === null) throw new Error('the key file is not a JWK');
const claims = parseClaims(JSON.parse(readFileSync(0, 'utf8')));
process.stdout.write(await signLicense(await importSigningKey(jwk), claims));
