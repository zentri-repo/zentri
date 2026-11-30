// SPDX-License-Identifier: Apache-2.0
import type { Environment } from '../config.ts';
import type { Fetch } from '../fetch.ts';

export type EmailPurpose = 'signup_link' | 'login_link' | 'approved';

export interface EmailMessage {
  readonly to: string;
  readonly subject: string;
  readonly text: string;
  readonly purpose: EmailPurpose;
  /** With the purpose, makes the provider's idempotency key, so a retry sends one email. */
  readonly recordId: string;
}

export interface EmailSender {
  send(message: EmailMessage): Promise<void>;
}

const RESEND_URL = 'https://api.resend.com/emails';

export function resendSender(options: { apiKey: string; from: string; fetch: Fetch }): EmailSender {
  return {
    async send(message) {
      const response = await options.fetch(RESEND_URL, {
        method: 'POST',
        headers: {
          authorization: `Bearer ${options.apiKey}`,
          'content-type': 'application/json',
          'idempotency-key': `${message.purpose}/${message.recordId}`,
        },
        body: JSON.stringify({
          from: options.from,
          to: [message.to],
          subject: message.subject,
          text: message.text,
        }),
      });
      if (!response.ok) throw new Error(`Resend answered ${response.status}`);
    },
  };
}

/** Prints the whole message, link included, for local development only. */
export function consoleSender(
  environment: Environment,
  write: (text: string) => void,
): EmailSender {
  if (environment !== 'development') {
    throw new Error('the console email sender runs only when ENVIRONMENT=development');
  }
  return {
    send(message) {
      write(
        [
          `--- email (${message.purpose}) ---`,
          `To: ${message.to}`,
          `Subject: ${message.subject}`,
          '',
          message.text,
          '--- end email ---',
        ].join('\n'),
      );
      return Promise.resolve();
    },
  };
}
