// SPDX-License-Identifier: Apache-2.0
// ADR-0013 section 8.3: the entry type has no field that can hold an email, a name, an IP,
// a token, a cookie, or a license file.
import type { LicenseId, OrgId, RequestId, UserId } from './ids.ts';

export type LogEvent =
  | 'signup'
  | 'login'
  | 'verify'
  | 'oauth_start'
  | 'oauth_callback'
  | 'signup_complete'
  | 'logout'
  | 'profile_update'
  | 'license_generate'
  | 'license_revoke'
  | 'license_download'
  | 'account_export'
  | 'account_delete'
  | 'admin_approve'
  | 'admin_export'
  | 'webhook'
  | 'email_send'
  | 'retention'
  | 'request';

export type Outcome = 'ok' | 'rejected' | 'limited' | 'failed';

export type ErrorCode =
  | 'bad_origin'
  | 'bad_csrf'
  | 'no_session'
  | 'invalid_form'
  | 'turnstile_failed'
  | 'rate_limited'
  | 'invalid_token'
  | 'state_mismatch'
  | 'github_failed'
  | 'pending_expired'
  | 'email_unavailable'
  | 'email_failed'
  | 'not_approved'
  | 'license_cap'
  | 'not_found'
  | 'bad_signature'
  | 'stale_signature'
  | 'invalid_body'
  | 'duplicate'
  | 'internal';

export type RetentionTable =
  'users' | 'magic_links' | 'sessions' | 'oauth_pending' | 'rate_limits' | 'billing_events';

export interface LogEntry {
  readonly event: LogEvent;
  readonly requestId: RequestId;
  readonly outcome: Outcome;
  readonly code?: ErrorCode;
  readonly user?: UserId;
  readonly org?: OrgId;
  readonly license?: LicenseId;
  readonly table?: RetentionTable;
  readonly count?: number;
}

export interface Logger {
  log(entry: LogEntry): void;
}

export function jsonLogger(write: (line: string) => void): Logger {
  return {
    log(entry) {
      write(JSON.stringify(entry));
    },
  };
}
