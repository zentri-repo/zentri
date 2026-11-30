// SPDX-License-Identifier: Apache-2.0
// Every form body is parsed here, at the boundary, before a route reads it.
import { z } from 'zod';
import { AGENT_IDS, Country, TEAM_SIZES } from './domain.ts';
import { TOKEN_PATTERN } from './crypto.ts';
import { TIERS } from './license/sign.ts';

const text = (max: number) => z.string().trim().min(1).max(max);

export const Email = z.string().trim().toLowerCase().max(254).pipe(z.email());

const Agents = z
  .union([z.string(), z.array(z.string())])
  .transform((v) => [...new Set(Array.isArray(v) ? v : [v])])
  .pipe(z.array(z.enum(AGENT_IDS)).min(1));

const Checked = z.literal('on');
const OptIn = z
  .literal('on')
  .optional()
  .transform((v) => v === 'on');

export const TurnstileToken = z.string().min(1).max(2048);

const profileFields = {
  name: text(100),
  role: text(100),
  country: Country,
  agents: Agents,
  marketing: OptIn,
};

const signupFields = {
  ...profileFields,
  company: text(200),
  team_size: z.enum(TEAM_SIZES),
  heard_from: text(200),
  terms: Checked,
  privacy: Checked,
};

export const SignupForm = z.object({
  ...signupFields,
  email: Email,
  'cf-turnstile-response': TurnstileToken,
});
export type SignupForm = z.infer<typeof SignupForm>;

/** A new GitHub user finishes the sign-up form without the email, which GitHub verified. */
export const CompleteForm = z.object(signupFields);
export type CompleteForm = z.infer<typeof CompleteForm>;

export const LoginForm = z.object({ email: Email, 'cf-turnstile-response': TurnstileToken });

export const ProfileForm = z.object(profileFields);
export type ProfileForm = z.infer<typeof ProfileForm>;

export const Token = z.string().regex(TOKEN_PATTERN);
export const TokenForm = z.object({ token: Token });

export const ApproveForm = z.object({
  tier: z.enum(TIERS),
  seats: z.coerce.number().int().min(1).max(10_000),
});

export const DeleteForm = z.object({ confirm: Checked });

/** The names of the fields that failed, for the form to mark. */
export function invalidFields(error: z.ZodError): readonly string[] {
  return [...new Set(error.issues.map((issue) => String(issue.path[0] ?? '')))].filter(
    (name) => name !== '',
  );
}
