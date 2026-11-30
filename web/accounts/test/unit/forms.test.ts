// SPDX-License-Identifier: Apache-2.0
import { describe, expect, it } from 'vitest';
import { ApproveForm, DeleteForm, invalidFields, LoginForm, SignupForm } from '../../src/forms.ts';

const SIGNUP = {
  name: ' Ada Example ',
  email: ' Ada@Example.COM ',
  company: 'Example Ltd',
  team_size: '11-50',
  agents: ['codex', 'claude-code', 'codex'],
  role: 'Platform lead',
  country: 'GB',
  heard_from: 'A colleague',
  terms: 'on',
  privacy: 'on',
  'cf-turnstile-response': 'tok',
};

describe('sign-up form', () => {
  it('trims text, lowercases the email, drops repeated agents, and reads a missing opt-in as no', () => {
    const form = SignupForm.parse(SIGNUP);

    expect(form).toMatchObject({
      name: 'Ada Example',
      email: 'ada@example.com',
      agents: ['codex', 'claude-code'],
      marketing: false,
    });
    expect(SignupForm.parse({ ...SIGNUP, agents: 'other', marketing: 'on' })).toMatchObject({
      agents: ['other'],
      marketing: true,
    });
  });

  it('names each field that fails', () => {
    const result = SignupForm.safeParse({
      ...SIGNUP,
      email: 'not-an-email',
      agents: ['emacs'],
      country: 'XX',
      terms: undefined,
      name: 'x'.repeat(101),
    });

    expect(result.success).toBe(false);
    if (!result.success) {
      expect([...invalidFields(result.error)].sort()).toEqual([
        'agents',
        'country',
        'email',
        'name',
        'terms',
      ]);
    }
  });

  it('needs a Turnstile token on sign-up and login', () => {
    expect(SignupForm.safeParse({ ...SIGNUP, 'cf-turnstile-response': '' }).success).toBe(false);
    expect(LoginForm.safeParse({ email: 'ada@example.com' }).success).toBe(false);
  });
});

describe('admin and account forms', () => {
  it('takes a tier and a whole number of seats from 1 to 10000', () => {
    expect(ApproveForm.parse({ tier: 'business', seats: '25' })).toEqual({
      tier: 'business',
      seats: 25,
    });
    for (const bad of [
      { tier: 'enterprise', seats: '5' },
      { tier: 'team', seats: '0' },
      { tier: 'team', seats: '10001' },
      { tier: 'team', seats: '2.5' },
      { tier: 'team', seats: 'ten' },
    ]) {
      expect(ApproveForm.safeParse(bad).success).toBe(false);
    }
  });

  it('deletes only with the box ticked', () => {
    expect(DeleteForm.safeParse({ confirm: 'on' }).success).toBe(true);
    expect(DeleteForm.safeParse({}).success).toBe(false);
  });
});
