// SPDX-License-Identifier: Apache-2.0
// ADR-0013 section 3.4. The access token lives only inside `identify`.
import { z } from 'zod';
import type { Fetch } from './fetch.ts';

export interface GitHubIdentity {
  readonly id: number;
  readonly name: string;
  /** The primary email that GitHub marks verified, in lower case. */
  readonly email: string;
}

export interface GitHubClient {
  authorizeUrl(input: { state: string; challenge: string; redirectUri: string }): string;
  identify(input: {
    code: string;
    verifier: string;
    redirectUri: string;
  }): Promise<GitHubIdentity | null>;
}

const API_VERSION = '2026-03-10';
const SCOPES = 'read:user user:email';

const TokenResponse = z.object({ access_token: z.string().min(1) });
const UserResponse = z.object({
  id: z.number().int().positive(),
  login: z.string(),
  name: z.string().nullable(),
});
const EmailsResponse = z.array(
  z.object({ email: z.string(), primary: z.boolean(), verified: z.boolean() }),
);

export function githubClient(options: {
  clientId: string;
  clientSecret: string;
  fetch: Fetch;
}): GitHubClient {
  async function api(token: string, path: string): Promise<unknown> {
    const response = await options.fetch(`https://api.github.com${path}`, {
      headers: {
        accept: 'application/vnd.github+json',
        authorization: `Bearer ${token}`,
        'user-agent': 'zentri-accounts',
        'x-github-api-version': API_VERSION,
      },
    });
    return response.ok ? response.json().catch(() => null) : null;
  }

  return {
    authorizeUrl({ state, challenge, redirectUri }) {
      const url = new URL('https://github.com/login/oauth/authorize');
      url.searchParams.set('client_id', options.clientId);
      url.searchParams.set('redirect_uri', redirectUri);
      url.searchParams.set('scope', SCOPES);
      url.searchParams.set('state', state);
      url.searchParams.set('code_challenge', challenge);
      url.searchParams.set('code_challenge_method', 'S256');
      return url.toString();
    },

    async identify({ code, verifier, redirectUri }) {
      const tokenResponse = await options.fetch('https://github.com/login/oauth/access_token', {
        method: 'POST',
        headers: { accept: 'application/json', 'content-type': 'application/json' },
        body: JSON.stringify({
          client_id: options.clientId,
          client_secret: options.clientSecret,
          code,
          redirect_uri: redirectUri,
          code_verifier: verifier,
        }),
      });
      if (!tokenResponse.ok) return null;
      const token = TokenResponse.safeParse(await tokenResponse.json().catch(() => null));
      if (!token.success) return null;
      const user = UserResponse.safeParse(await api(token.data.access_token, '/user'));
      const emails = EmailsResponse.safeParse(await api(token.data.access_token, '/user/emails'));
      if (!user.success || !emails.success) return null;
      const primary = emails.data.find((e) => e.primary && e.verified);
      if (primary === undefined) return null;
      const name = (user.data.name ?? '').trim() || user.data.login;
      return { id: user.data.id, name: name.slice(0, 100), email: primary.email.toLowerCase() };
    },
  };
}
