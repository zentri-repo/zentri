// SPDX-License-Identifier: Apache-2.0
// Reads the mail the Worker printed to wrangler's log under ENVIRONMENT=development.
import { readFile } from 'node:fs/promises';

export type MailPurpose = 'signup_link' | 'login_link' | 'approved';

export interface Mail {
  readonly purpose: string;
  readonly to: string;
  readonly text: string;
}

const MAIL = /--- email \((\w+)\) ---\nTo: (\S+)\n([\s\S]*?)\n--- end email ---/g;
const POLL_MS = 100;
const TIMEOUT_MS = 10_000;

function parseMail(log: string): Mail[] {
  return [...log.matchAll(MAIL)].map(([, purpose = '', to = '', text = '']) => ({
    purpose,
    to,
    text,
  }));
}

/** Waits for the first mail of this purpose to this address. */
export async function waitForMail(log: string, to: string, purpose: MailPurpose): Promise<Mail> {
  const deadline = Date.now() + TIMEOUT_MS;
  for (;;) {
    const mail = parseMail(await readFile(log, 'utf8')).find(
      (m) => m.to === to && m.purpose === purpose,
    );
    if (mail !== undefined) return mail;
    if (Date.now() > deadline) throw new Error(`no ${purpose} mail to ${to}`);
    await new Promise((resolve) => setTimeout(resolve, POLL_MS));
  }
}

/** The one sign-in link in a mail. */
export function linkIn(mail: Mail): string {
  const link = /https?:\/\/\S+\/auth\/verify\?token=[\w-]+/.exec(mail.text)?.[0];
  if (link === undefined) throw new Error(`no link in the ${mail.purpose} mail`);
  return link;
}
