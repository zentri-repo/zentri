// SPDX-License-Identifier: Apache-2.0
import type { APIRoute } from 'astro';
import { securityTxt } from '../../lib/security-txt';
import { placeholders, site } from '../../site.config';

export const GET: APIRoute = () =>
  new Response(
    securityTxt({
      email: placeholders.securityEmail,
      siteUrl: site.url,
      expires: site.securityTxtExpires,
    }),
    { headers: { 'Content-Type': 'text/plain; charset=utf-8' } },
  );
