// SPDX-License-Identifier: Apache-2.0
// D1 access. Rows are parsed with zod on the way out, so a route never sees an unchecked row.
import { z } from 'zod';
import { AGENT_IDS, TEAM_SIZES } from './domain.ts';
import type { CompleteForm, ProfileForm } from './forms.ts';
import { LicenseId, OrgId, UserId } from './ids.ts';
import { TIERS, type Feature, type Tier } from './license/sign.ts';
import type { BillingEvent } from './merchant.ts';

const Agents = z
  .string()
  .transform((s): unknown => JSON.parse(s))
  .pipe(z.array(z.enum(AGENT_IDS)));

export const User = z.object({
  id: UserId,
  email: z.string(),
  name: z.string(),
  role: z.string(),
  country: z.string(),
  heard_from: z.string(),
  agents: Agents,
  terms_accepted_at: z.number(),
  terms_version: z.string(),
  privacy_accepted_at: z.number(),
  privacy_version: z.string(),
  marketing_opt_in_at: z.number().nullable(),
  github_id: z.number().nullable(),
  email_verified_at: z.number().nullable(),
  created_at: z.number(),
});
export type User = z.infer<typeof User>;

const orgBase = {
  id: OrgId,
  user_id: UserId,
  company: z.string(),
  team_size: z.enum(TEAM_SIZES),
  created_at: z.number(),
};

export const Org = z.discriminatedUnion('status', [
  z.object({
    ...orgBase,
    status: z.literal('waitlisted'),
    tier: z.null(),
    seats: z.null(),
    approved_at: z.null(),
  }),
  z.object({
    ...orgBase,
    status: z.literal('approved'),
    tier: z.enum(TIERS),
    seats: z.number().int().positive(),
    approved_at: z.number(),
  }),
]);
export type Org = z.infer<typeof Org>;

export interface Consent {
  readonly termsVersion: string;
  readonly privacyVersion: string;
}

function parseRow<T>(schema: z.ZodType<T>, row: unknown): T | null {
  return row === null ? null : schema.parse(row);
}

// Users and orgs

export async function findUserByEmail(db: D1Database, email: string): Promise<User | null> {
  return parseRow(
    User,
    await db.prepare('SELECT * FROM users WHERE email = ?').bind(email).first(),
  );
}

export async function findUserByGithubId(db: D1Database, githubId: number): Promise<User | null> {
  return parseRow(
    User,
    await db.prepare('SELECT * FROM users WHERE github_id = ?').bind(githubId).first(),
  );
}

export async function findUserById(db: D1Database, id: UserId): Promise<User | null> {
  return parseRow(User, await db.prepare('SELECT * FROM users WHERE id = ?').bind(id).first());
}

export async function findOrgByUser(db: D1Database, userId: UserId): Promise<Org | null> {
  return parseRow(
    Org,
    await db.prepare('SELECT * FROM orgs WHERE user_id = ?').bind(userId).first(),
  );
}

/** Creates the user and the org in one batch, so neither exists without the other. */
export async function createAccount(
  db: D1Database,
  input: {
    userId: UserId;
    orgId: OrgId;
    email: string;
    details: CompleteForm;
    consent: Consent;
    githubId: number | null;
    verifiedAt: number | null;
    nowSec: number;
  },
): Promise<void> {
  const { details: d, nowSec } = input;
  await db.batch([
    db
      .prepare(
        `INSERT INTO users (id, email, name, role, country, heard_from, agents,
           terms_accepted_at, terms_version, privacy_accepted_at, privacy_version,
           marketing_opt_in_at, github_id, email_verified_at, created_at)
         VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
      )
      .bind(
        input.userId,
        input.email,
        d.name,
        d.role,
        d.country,
        d.heard_from,
        JSON.stringify(d.agents),
        nowSec,
        input.consent.termsVersion,
        nowSec,
        input.consent.privacyVersion,
        d.marketing ? nowSec : null,
        input.githubId,
        input.verifiedAt,
        nowSec,
      ),
    db
      .prepare(
        `INSERT INTO orgs (id, user_id, company, team_size, status, created_at)
         VALUES (?, ?, ?, ?, 'waitlisted', ?)`,
      )
      .bind(input.orgId, input.userId, d.company, d.team_size, nowSec),
  ]);
}

/** A repeat sign-up for an email nobody verified replaces what the first one entered. */
export async function replaceUnverifiedSignup(
  db: D1Database,
  input: { userId: UserId; details: CompleteForm; consent: Consent; nowSec: number },
): Promise<void> {
  const { details: d, nowSec } = input;
  await db.batch([
    db
      .prepare(
        `UPDATE users SET name = ?, role = ?, country = ?, heard_from = ?, agents = ?,
           terms_accepted_at = ?, terms_version = ?, privacy_accepted_at = ?, privacy_version = ?,
           marketing_opt_in_at = ?
         WHERE id = ? AND email_verified_at IS NULL`,
      )
      .bind(
        d.name,
        d.role,
        d.country,
        d.heard_from,
        JSON.stringify(d.agents),
        nowSec,
        input.consent.termsVersion,
        nowSec,
        input.consent.privacyVersion,
        d.marketing ? nowSec : null,
        input.userId,
      ),
    db
      .prepare(
        `UPDATE orgs SET company = ?, team_size = ?
         WHERE user_id = ? AND status = 'waitlisted'
           AND user_id IN (SELECT id FROM users WHERE email_verified_at IS NULL)`,
      )
      .bind(d.company, d.team_size, input.userId),
  ]);
}

export async function markVerified(db: D1Database, userId: UserId, nowSec: number): Promise<void> {
  await db
    .prepare('UPDATE users SET email_verified_at = COALESCE(email_verified_at, ?) WHERE id = ?')
    .bind(nowSec, userId)
    .run();
}

/** GitHub verified the email, so linking also verifies it. An existing link is kept. */
export async function linkGithub(
  db: D1Database,
  userId: UserId,
  githubId: number,
  nowSec: number,
): Promise<void> {
  await db
    .prepare(
      `UPDATE users SET github_id = COALESCE(github_id, ?),
         email_verified_at = COALESCE(email_verified_at, ?)
       WHERE id = ?`,
    )
    .bind(githubId, nowSec, userId)
    .run();
}

export async function updateProfile(
  db: D1Database,
  userId: UserId,
  profile: ProfileForm,
  nowSec: number,
): Promise<void> {
  await db
    .prepare(
      `UPDATE users SET name = ?, role = ?, country = ?, agents = ?,
         marketing_opt_in_at = CASE WHEN ? THEN COALESCE(marketing_opt_in_at, ?) ELSE NULL END
       WHERE id = ?`,
    )
    .bind(
      profile.name,
      profile.role,
      profile.country,
      JSON.stringify(profile.agents),
      profile.marketing ? 1 : 0,
      nowSec,
      userId,
    )
    .run();
}

// Magic links

export type LinkPurpose = 'signup' | 'login';

export async function createMagicLink(
  db: D1Database,
  input: { tokenHash: string; userId: UserId; purpose: LinkPurpose; expiresAt: number },
): Promise<void> {
  await db
    .prepare(
      'INSERT INTO magic_links (token_hash, user_id, purpose, expires_at) VALUES (?, ?, ?, ?)',
    )
    .bind(input.tokenHash, input.userId, input.purpose, input.expiresAt)
    .run();
}

export async function isMagicLinkUsable(
  db: D1Database,
  tokenHash: string,
  nowSec: number,
): Promise<boolean> {
  const row = await db
    .prepare(
      'SELECT 1 AS ok FROM magic_links WHERE token_hash = ? AND used_at IS NULL AND expires_at > ?',
    )
    .bind(tokenHash, nowSec)
    .first();
  return row !== null;
}

/** Uses the link up in the same statement that checks it, so two clicks cannot both win. */
export async function consumeMagicLink(
  db: D1Database,
  tokenHash: string,
  nowSec: number,
): Promise<UserId | null> {
  const row = await db
    .prepare(
      `UPDATE magic_links SET used_at = ?
       WHERE token_hash = ? AND used_at IS NULL AND expires_at > ?
       RETURNING user_id`,
    )
    .bind(nowSec, tokenHash, nowSec)
    .first();
  return parseRow(z.object({ user_id: UserId }), row)?.user_id ?? null;
}

// Sessions

export interface Session {
  readonly idHash: string;
  readonly csrf: string;
  readonly user: User;
}

const SessionColumns = z.object({ session_hash: z.string(), session_csrf: z.string() });

export async function createSession(
  db: D1Database,
  input: { idHash: string; userId: UserId; csrf: string; nowSec: number; expiresAt: number },
): Promise<void> {
  await db
    .prepare(
      `INSERT INTO sessions (id_hash, user_id, csrf_token, created_at, expires_at)
       VALUES (?, ?, ?, ?, ?)`,
    )
    .bind(input.idHash, input.userId, input.csrf, input.nowSec, input.expiresAt)
    .run();
}

export async function findSession(
  db: D1Database,
  idHash: string,
  nowSec: number,
): Promise<Session | null> {
  const row = await db
    .prepare(
      `SELECT s.id_hash AS session_hash, s.csrf_token AS session_csrf, u.*
       FROM sessions s JOIN users u ON u.id = s.user_id
       WHERE s.id_hash = ? AND s.expires_at > ?`,
    )
    .bind(idHash, nowSec)
    .first();
  if (row === null) return null;
  const columns = SessionColumns.parse(row);
  return { idHash: columns.session_hash, csrf: columns.session_csrf, user: User.parse(row) };
}

export async function deleteSession(db: D1Database, idHash: string): Promise<void> {
  await db.prepare('DELETE FROM sessions WHERE id_hash = ?').bind(idHash).run();
}

// GitHub sign-ups that have not finished the form

export const OAuthPending = z.object({
  id_hash: z.string(),
  github_id: z.number(),
  email: z.string(),
  name: z.string(),
  expires_at: z.number(),
});
export type OAuthPending = z.infer<typeof OAuthPending>;

export async function createOAuthPending(db: D1Database, row: OAuthPending): Promise<void> {
  await db
    .prepare(
      'INSERT INTO oauth_pending (id_hash, github_id, email, name, expires_at) VALUES (?, ?, ?, ?, ?)',
    )
    .bind(row.id_hash, row.github_id, row.email, row.name, row.expires_at)
    .run();
}

export async function findOAuthPending(
  db: D1Database,
  idHash: string,
  nowSec: number,
): Promise<OAuthPending | null> {
  return parseRow(
    OAuthPending,
    await db
      .prepare('SELECT * FROM oauth_pending WHERE id_hash = ? AND expires_at > ?')
      .bind(idHash, nowSec)
      .first(),
  );
}

export async function deleteOAuthPending(db: D1Database, idHash: string): Promise<void> {
  await db.prepare('DELETE FROM oauth_pending WHERE id_hash = ?').bind(idHash).run();
}

// Licenses

export const LicenseRow = z.object({
  id: LicenseId,
  tier: z.enum(TIERS),
  seats: z.number().int().positive(),
  issued_at: z.number(),
  expires_at: z.number(),
  revoked_at: z.number().nullable(),
});
export type LicenseRow = z.infer<typeof LicenseRow>;

export async function listLicenses(db: D1Database, orgId: OrgId): Promise<LicenseRow[]> {
  const { results } = await db
    .prepare(
      `SELECT id, tier, seats, issued_at, expires_at, revoked_at FROM licenses
       WHERE org_id = ? ORDER BY issued_at DESC, id`,
    )
    .bind(orgId)
    .all();
  return z.array(LicenseRow).parse(results);
}

/**
 * Stores a signed license unless the org already holds `cap` active ones. The count and the
 * insert are one statement, so two requests at once cannot both pass the cap.
 */
export async function insertLicenseWithinCap(
  db: D1Database,
  input: {
    id: LicenseId;
    orgId: OrgId;
    kid: string;
    tier: Tier;
    seats: number;
    features: readonly Feature[];
    issuedAt: number;
    expiresAt: number;
    file: string;
  },
  cap: number,
): Promise<boolean> {
  const result = await db
    .prepare(
      `INSERT INTO licenses (id, org_id, kid, tier, seats, features, issued_at, expires_at, file)
       SELECT ?, ?, ?, ?, ?, ?, ?, ?, ?
       WHERE (SELECT COUNT(*) FROM licenses
              WHERE org_id = ? AND revoked_at IS NULL AND expires_at > ?) < ?`,
    )
    .bind(
      input.id,
      input.orgId,
      input.kid,
      input.tier,
      input.seats,
      JSON.stringify(input.features),
      input.issuedAt,
      input.expiresAt,
      input.file,
      input.orgId,
      input.issuedAt,
      cap,
    )
    .run();
  return result.meta.changes === 1;
}

export async function revokeLicense(
  db: D1Database,
  orgId: OrgId,
  id: LicenseId,
  nowSec: number,
): Promise<boolean> {
  const result = await db
    .prepare(
      'UPDATE licenses SET revoked_at = ? WHERE id = ? AND org_id = ? AND revoked_at IS NULL',
    )
    .bind(nowSec, id, orgId)
    .run();
  return result.meta.changes === 1;
}

/** The stored bytes of a license the org has not revoked. */
export async function findLicenseFile(
  db: D1Database,
  orgId: OrgId,
  id: LicenseId,
): Promise<string | null> {
  return db
    .prepare('SELECT file FROM licenses WHERE id = ? AND org_id = ? AND revoked_at IS NULL')
    .bind(id, orgId)
    .first<string>('file');
}

// Admin

export interface Signup {
  readonly user: User;
  readonly org: Org;
}

/** Every verified user with their org, oldest first. */
export async function listSignups(db: D1Database): Promise<Signup[]> {
  const verified = 'SELECT id FROM users WHERE email_verified_at IS NOT NULL';
  const [users, orgs] = await db.batch([
    db.prepare(`SELECT * FROM users WHERE id IN (${verified}) ORDER BY created_at, id`),
    db.prepare(`SELECT * FROM orgs WHERE user_id IN (${verified})`),
  ]);
  const orgByUser = new Map(
    z
      .array(Org)
      .parse(orgs?.results ?? [])
      .map((org) => [org.user_id, org]),
  );
  return z
    .array(User)
    .parse(users?.results ?? [])
    .flatMap((user) => {
      const org = orgByUser.get(user.id);
      return org === undefined ? [] : [{ user, org }];
    });
}

/**
 * Approves a verified user's org, or changes its tier and seats. Returns the org as it was, so
 * the caller knows whether this was the first approval, or null if there is no such org.
 */
export async function approveOrg(
  db: D1Database,
  input: { orgId: OrgId; tier: Tier; seats: number; nowSec: number },
): Promise<{ before: Org; user: User } | null> {
  const before = parseRow(
    Org,
    await db
      .prepare(
        `SELECT * FROM orgs WHERE id = ?
           AND user_id IN (SELECT id FROM users WHERE email_verified_at IS NOT NULL)`,
      )
      .bind(input.orgId)
      .first(),
  );
  if (before === null) return null;
  const user = await findUserById(db, before.user_id);
  if (user === null) return null;
  await db
    .prepare(
      `UPDATE orgs SET status = 'approved', tier = ?, seats = ?,
         approved_at = COALESCE(approved_at, ?)
       WHERE id = ?`,
    )
    .bind(input.tier, input.seats, input.nowSec, input.orgId)
    .run();
  return { before, user };
}

// Privacy

const ExportedLicense = z.object({
  id: LicenseId,
  kid: z.string(),
  tier: z.enum(TIERS),
  seats: z.number(),
  features: z
    .string()
    .transform((s): unknown => JSON.parse(s))
    .pipe(z.array(z.string())),
  issued_at: z.number(),
  expires_at: z.number(),
  revoked_at: z.number().nullable(),
  file: z.string(),
});

const ExportedSession = z.object({ created_at: z.number(), expires_at: z.number() });

const ExportedLink = z.object({
  purpose: z.enum(['signup', 'login']),
  expires_at: z.number(),
  used_at: z.number().nullable(),
});

export interface AccountExport {
  readonly user: User;
  readonly org: Org | null;
  readonly licenses: z.infer<typeof ExportedLicense>[];
  readonly sessions: z.infer<typeof ExportedSession>[];
  readonly magic_links: z.infer<typeof ExportedLink>[];
}

/**
 * Everything stored about a user. Session and link rows leave out their hashes, which mean
 * nothing to the user. Rate-limit rows are keyed by an HMAC and cannot be tied to anyone.
 */
export async function exportAccount(db: D1Database, user: User): Promise<AccountExport> {
  const [org, licenses, sessions, links] = await db.batch([
    db.prepare('SELECT * FROM orgs WHERE user_id = ?').bind(user.id),
    db
      .prepare(
        `SELECT id, kid, tier, seats, features, issued_at, expires_at, revoked_at, file
         FROM licenses WHERE org_id IN (SELECT id FROM orgs WHERE user_id = ?)
         ORDER BY issued_at, id`,
      )
      .bind(user.id),
    db
      .prepare('SELECT created_at, expires_at FROM sessions WHERE user_id = ? ORDER BY created_at')
      .bind(user.id),
    db
      .prepare(
        'SELECT purpose, expires_at, used_at FROM magic_links WHERE user_id = ? ORDER BY expires_at',
      )
      .bind(user.id),
  ]);
  return {
    user,
    org: parseRow(Org, org?.results[0] ?? null),
    licenses: z.array(ExportedLicense).parse(licenses?.results ?? []),
    sessions: z.array(ExportedSession).parse(sessions?.results ?? []),
    magic_links: z.array(ExportedLink).parse(links?.results ?? []),
  };
}

// Billing

/** Records a webhook event once. Returns false when the event was already recorded. */
export async function recordBillingEvent(
  db: D1Database,
  event: BillingEvent,
  nowSec: number,
): Promise<boolean> {
  const result = await db
    .prepare(
      `INSERT INTO billing_events (provider, event_id, type, received_at) VALUES (?, ?, ?, ?)
       ON CONFLICT (provider, event_id) DO NOTHING`,
    )
    .bind(event.provider, event.eventId, event.type, nowSec)
    .run();
  return result.meta.changes === 1;
}

/** Deletes the user and everything tied to them in one batch, which D1 runs as a transaction. */
export async function deleteAccount(db: D1Database, user: User): Promise<void> {
  await db.batch([
    db
      .prepare('DELETE FROM licenses WHERE org_id IN (SELECT id FROM orgs WHERE user_id = ?)')
      .bind(user.id),
    db.prepare('DELETE FROM sessions WHERE user_id = ?').bind(user.id),
    db.prepare('DELETE FROM magic_links WHERE user_id = ?').bind(user.id),
    db.prepare('DELETE FROM oauth_pending WHERE email = ?').bind(user.email),
    db.prepare('DELETE FROM orgs WHERE user_id = ?').bind(user.id),
    db.prepare('DELETE FROM users WHERE id = ?').bind(user.id),
  ]);
}
