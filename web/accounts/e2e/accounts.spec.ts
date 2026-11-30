// SPDX-License-Identifier: Apache-2.0
// ADR-0013's main path in a real browser against `wrangler dev`: sign up, confirm the email,
// get approved by the admin, then generate a license and check its signature offline.
import { createHash, createPublicKey, verify } from 'node:crypto';
import { readFile } from 'node:fs/promises';
import { expect, test, type Page } from '@playwright/test';
import { z } from 'zod';
import { e2eEnv } from './env.ts';
import { linkIn, waitForMail } from './mail.ts';

const ENV = e2eEnv();

interface Person {
  readonly name: string;
  readonly email: string;
  readonly company: string;
}

const USER: Person = { name: 'Ada Lovelace', email: 'ada@example.com', company: 'Analytical' };
const ADMIN: Person = { name: 'Zentri Admin', email: 'admin@example.com', company: 'Zentri' };

const Envelope = z.strictObject({
  v: z.literal(1),
  kid: z.string(),
  claims: z.string(),
  sig: z.string(),
});

const Claims = z.strictObject({
  lid: z.string(),
  org: z.string(),
  org_name: z.string(),
  tier: z.string(),
  seats: z.number(),
  iat: z.number(),
  exp: z.number(),
  features: z.array(z.string()),
});

/** The test site key's widget passes by itself, then fills in its token. */
async function passTurnstile(page: Page): Promise<void> {
  await expect(page.locator('input[name="cf-turnstile-response"]')).toHaveValue(/.+/, {
    timeout: 20_000,
  });
}

async function signUp(page: Page, person: Person): Promise<void> {
  await page.goto(`${ENV.url}/signup`);
  await page.getByLabel('Name', { exact: true }).fill(person.name);
  await page.getByLabel('Work email').fill(person.email);
  await page.getByLabel('Company').fill(person.company);
  await page.getByLabel('Team size').selectOption('2-10');
  await page.getByRole('checkbox', { name: 'Claude Code' }).check();
  await page.getByLabel('Role').fill('Engineer');
  await page.getByLabel('Country').selectOption('GB');
  await page.getByLabel('How did you hear about Zentri?').fill('A colleague');
  await page.getByRole('checkbox', { name: /terms of service/ }).check();
  await page.getByRole('checkbox', { name: /privacy notice/ }).check();
  await passTurnstile(page);
  await page.getByRole('button', { name: 'Sign up' }).click();
  await expect(page.getByRole('heading', { name: 'Check your email' })).toBeVisible();
}

async function signInWithLink(page: Page, link: string): Promise<void> {
  await page.goto(link);
  await expect(page.getByRole('heading', { name: 'Continue to Zentri' })).toBeVisible();
  await page.getByRole('button', { name: 'Continue' }).click();
  await expect(page).toHaveURL(`${ENV.url}/dashboard`);
}

test('a sign-up is approved by the admin and downloads a license that verifies', async ({
  browser,
}) => {
  const user = await browser.newPage();
  const admin = await browser.newPage();

  await test.step('the user signs up, confirms the email, and is on the waitlist', async () => {
    await signUp(user, USER);
    await signInWithLink(user, linkIn(await waitForMail(ENV.log, USER.email, 'signup_link')));
    await expect(user.getByText(`${USER.company} is on the waitlist`)).toBeVisible();
    const [session] = (await user.context().cookies()).filter((c) => c.name.endsWith('session'));
    expect(session).toMatchObject({
      name: '__Host-zentri_session',
      path: '/',
      secure: true,
      httpOnly: true,
      sameSite: 'Lax',
    });
  });

  await test.step('the admin signs in by link and approves the org', async () => {
    await signUp(admin, ADMIN);
    await waitForMail(ENV.log, ADMIN.email, 'signup_link');

    await admin.goto(`${ENV.url}/login`);
    await admin.getByLabel('Work email').fill(ADMIN.email);
    await passTurnstile(admin);
    await admin.getByRole('button', { name: 'Email me a sign-in link' }).click();
    await expect(admin.getByRole('heading', { name: 'Check your email' })).toBeVisible();
    await signInWithLink(admin, linkIn(await waitForMail(ENV.log, ADMIN.email, 'login_link')));

    await admin.getByRole('link', { name: 'Admin' }).click();
    await expect(admin.getByRole('heading', { name: 'Sign-ups' })).toBeVisible();
    const row = admin.getByRole('row').filter({ hasText: USER.email });
    await row.getByLabel('Tier').selectOption('team');
    await row.getByLabel('Seats').fill('10');
    await row.getByRole('button', { name: 'Approve' }).click();
    await expect(admin.getByRole('row').filter({ hasText: USER.email })).toContainText(
      'team, 10 seats',
    );
    expect((await waitForMail(ENV.log, USER.email, 'approved')).text).toContain(ENV.url);
  });

  const file = await test.step('the user generates a license and downloads it', async () => {
    await user.reload();
    await expect(
      user.getByText(`${USER.company} has early access on the team tier with 10 seats`),
    ).toBeVisible();
    await user.getByRole('button', { name: 'Generate a license' }).click();
    const row = user.getByRole('row').filter({ hasText: 'active' });
    await expect(row).toHaveCount(1);
    const download = user.waitForEvent('download');
    await row.getByRole('link', { name: 'Download' }).click();
    const saved = await download;
    expect(saved.suggestedFilename()).toMatch(/^zentri-license-lic_\w+\.json$/);
    return readFile(await saved.path(), 'utf8');
  });

  await test.step('the file verifies with the public key and carries the approved terms', () => {
    const envelope = Envelope.parse(JSON.parse(file));
    const publicKey = createPublicKey({
      key: { kty: 'OKP', crv: 'Ed25519', x: ENV.publicKey },
      format: 'jwk',
    });
    const signed = (claims: string) => Buffer.from(`zentri-license-v1.${claims}`);
    const signature = Buffer.from(envelope.sig, 'base64url');

    expect(verify(null, signed(envelope.claims), publicKey, signature)).toBe(true);
    expect(verify(null, signed(`${envelope.claims}A`), publicKey, signature)).toBe(false);
    expect(envelope.kid).toBe(
      createHash('sha256')
        .update(Buffer.from(ENV.publicKey, 'base64url'))
        .digest('hex')
        .slice(0, 16),
    );

    const claims = Claims.parse(
      JSON.parse(Buffer.from(envelope.claims, 'base64url').toString('utf8')),
    );
    expect(claims).toMatchObject({
      org_name: USER.company,
      tier: 'team',
      seats: 10,
      features: ['approval_policies', 'slack_advanced', 'analytics'],
    });
    expect(claims.exp - claims.iat).toBe(365 * 86_400);
  });
});
