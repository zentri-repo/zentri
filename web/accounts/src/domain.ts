// SPDX-License-Identifier: Apache-2.0
import { z } from 'zod';
import { FEATURES, type Feature, type Tier } from './license/sign.ts';

export const TEAM_SIZES = ['1', '2-10', '11-50', '51-200', '201-1000', '1000+'] as const;
export type TeamSize = (typeof TEAM_SIZES)[number];

/** The agents Zentri has adapters for (`adapters/`), plus a catch-all. */
export const AGENT_IDS = ['claude-code', 'codex', 'opencode', 'generic-mcp', 'other'] as const;
export type Agent = (typeof AGENT_IDS)[number];
export const AGENT_LABELS: Readonly<Record<Agent, string>> = {
  'claude-code': 'Claude Code',
  codex: 'Codex',
  opencode: 'OpenCode',
  'generic-mcp': 'Generic MCP',
  other: 'Other',
};

/** ISO 3166-1 alpha-2, all 249 assigned codes. */
export const COUNTRY_CODES: readonly string[] = [
  'AD AE AF AG AI AL AM AO AQ AR AS AT AU AW AX AZ BA BB BD BE BF BG BH BI BJ BL BM BN BO BQ BR',
  'BS BT BV BW BY BZ CA CC CD CF CG CH CI CK CL CM CN CO CR CU CV CW CX CY CZ DE DJ DK DM DO DZ',
  'EC EE EG EH ER ES ET FI FJ FK FM FO FR GA GB GD GE GF GG GH GI GL GM GN GP GQ GR GS GT GU GW',
  'GY HK HM HN HR HT HU ID IE IL IM IN IO IQ IR IS IT JE JM JO JP KE KG KH KI KM KN KP KR KW KY',
  'KZ LA LB LC LI LK LR LS LT LU LV LY MA MC MD ME MF MG MH MK ML MM MN MO MP MQ MR MS MT MU MV',
  'MW MX MY MZ NA NC NE NF NG NI NL NO NP NR NU NZ OM PA PE PF PG PH PK PL PM PN PR PS PT PW PY',
  'QA RE RO RS RU RW SA SB SC SD SE SG SH SI SJ SK SL SM SN SO SR SS ST SV SX SY SZ TC TD TF TG',
  'TH TJ TK TL TM TN TO TR TT TV TW TZ UA UG UM US UY UZ VA VC VE VG VI VN VU WF WS YE YT ZA ZM',
  'ZW',
]
  .join(' ')
  .split(' ');

const countrySet = new Set(COUNTRY_CODES);
export const Country = z
  .string()
  .refine((code) => countrySet.has(code))
  .brand<'Country'>();
export type Country = z.infer<typeof Country>;

/** ADR-0013 section 9.5: the one place a tier becomes features. */
export const TIER_FEATURES: Readonly<Record<Tier, readonly Feature[]>> = {
  team: ['approval_policies', 'slack_advanced', 'analytics'],
  business: FEATURES,
};

/** ADR-0013 section 5.2: an org holds at most this many licenses that are neither revoked nor expired. */
export const ACTIVE_LICENSE_CAP = 5;

export type LicenseState = 'active' | 'expired' | 'revoked';

/** Only `active` licenses count toward the cap. `insertLicenseWithinCap` counts the same way. */
export function licenseState(
  license: { readonly expires_at: number; readonly revoked_at: number | null },
  nowSec: number,
): LicenseState {
  if (license.revoked_at !== null) return 'revoked';
  return license.expires_at > nowSec ? 'active' : 'expired';
}

/** What the dashboard offers for installing Zentri itself. */
export const DOWNLOADS = {
  shell: 'curl -fsSL https://get.zentri.dev | sh',
  powershell: 'irm https://get.zentri.dev/install.ps1 | iex',
  homebrew: 'brew install --cask zentri-repo/tap/zentri',
  releases: 'https://github.com/zentri-repo/zentri/releases',
} as const;

export const DAY_SEC = 24 * 60 * 60;
export const MAGIC_LINK_TTL_SEC = 15 * 60;
export const SESSION_TTL_SEC = 7 * 24 * 60 * 60;
export const OAUTH_STATE_TTL_SEC = 10 * 60;
export const OAUTH_PENDING_TTL_SEC = 30 * 60;
