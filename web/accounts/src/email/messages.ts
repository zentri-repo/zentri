// SPDX-License-Identifier: Apache-2.0
import type { EmailMessage } from './sender.ts';

export function linkEmail(input: {
  to: string;
  purpose: 'signup' | 'login';
  url: string;
  recordId: string;
}): EmailMessage {
  const action = input.purpose === 'signup' ? 'confirm your email address' : 'sign in';
  return {
    to: input.to,
    purpose: input.purpose === 'signup' ? 'signup_link' : 'login_link',
    recordId: input.recordId,
    subject: input.purpose === 'signup' ? 'Confirm your Zentri sign-up' : 'Sign in to Zentri',
    text: [
      `Open this link within 15 minutes to ${action}:`,
      '',
      input.url,
      '',
      'The link works once. If you did not ask for it, ignore this email.',
    ].join('\n'),
  };
}

export function approvedEmail(input: {
  to: string;
  dashboardUrl: string;
  recordId: string;
}): EmailMessage {
  return {
    to: input.to,
    purpose: 'approved',
    recordId: input.recordId,
    subject: 'Your Zentri early access is approved',
    text: [
      'Your organization has early access to Zentri.',
      '',
      `Sign in to generate a license key: ${input.dashboardUrl}`,
    ].join('\n'),
  };
}
