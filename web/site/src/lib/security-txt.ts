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
    '# Owner: set placeholders.securityEmail in web/site/src/site.config.ts to',
    '# the real address, and move securityTxtExpires forward before it passes.',
    '# RFC 9116 asks for an Expires less than a year away.',
    `Contact: mailto:${email}`,
    `Expires: ${expires}`,
    `Canonical: ${new URL('/.well-known/security.txt', siteUrl).href}`,
    `Policy: ${new URL('/security/', siteUrl).href}`,
    'Preferred-Languages: en',
    '',
  ].join('\n');
}
