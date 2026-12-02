// SPDX-License-Identifier: Apache-2.0

// /.well-known/security.txt (RFC 9116). The contact and the expiry come from
// src/site.config.ts, so the file holds no placeholder of its own.
export interface SecurityTxtInput {
  email: string;
  siteUrl: string;
  expires: string;
}

export function securityTxt({ email, siteUrl, expires }: SecurityTxtInput): string {
  return [
    `Contact: mailto:${email}`,
    `Expires: ${expires}`,
    `Canonical: ${new URL('/.well-known/security.txt', siteUrl).href}`,
    `Policy: ${new URL('/security/', siteUrl).href}`,
    'Preferred-Languages: en',
    '',
  ].join('\n');
}
