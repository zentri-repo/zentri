-- SPDX-License-Identifier: Apache-2.0
-- ADR-0013 section 2. Times are Unix seconds. No table stores an IP, a user agent, or a raw token.

CREATE TABLE users (
  id TEXT PRIMARY KEY,
  email TEXT NOT NULL UNIQUE,
  name TEXT NOT NULL,
  role TEXT NOT NULL,
  country TEXT NOT NULL,
  heard_from TEXT NOT NULL,
  agents TEXT NOT NULL,
  terms_accepted_at INTEGER NOT NULL,
  terms_version TEXT NOT NULL,
  privacy_accepted_at INTEGER NOT NULL,
  privacy_version TEXT NOT NULL,
  marketing_opt_in_at INTEGER,
  github_id INTEGER UNIQUE,
  email_verified_at INTEGER,
  created_at INTEGER NOT NULL
);

CREATE TABLE orgs (
  id TEXT PRIMARY KEY,
  user_id TEXT NOT NULL UNIQUE REFERENCES users (id) ON DELETE CASCADE,
  company TEXT NOT NULL,
  team_size TEXT NOT NULL,
  status TEXT NOT NULL CHECK (status IN ('waitlisted', 'approved')),
  tier TEXT CHECK (tier IN ('team', 'business')),
  seats INTEGER,
  approved_at INTEGER,
  created_at INTEGER NOT NULL,
  CHECK (
    (status = 'waitlisted' AND tier IS NULL AND seats IS NULL AND approved_at IS NULL)
    OR (status = 'approved' AND tier IS NOT NULL AND seats > 0 AND approved_at IS NOT NULL)
  )
);

CREATE TABLE magic_links (
  token_hash TEXT PRIMARY KEY,
  user_id TEXT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
  purpose TEXT NOT NULL CHECK (purpose IN ('signup', 'login')),
  expires_at INTEGER NOT NULL,
  used_at INTEGER
);
CREATE INDEX magic_links_user ON magic_links (user_id);

CREATE TABLE sessions (
  id_hash TEXT PRIMARY KEY,
  user_id TEXT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
  csrf_token TEXT NOT NULL,
  created_at INTEGER NOT NULL,
  expires_at INTEGER NOT NULL
);
CREATE INDEX sessions_user ON sessions (user_id);

CREATE TABLE oauth_pending (
  id_hash TEXT PRIMARY KEY,
  github_id INTEGER NOT NULL,
  email TEXT NOT NULL,
  name TEXT NOT NULL,
  expires_at INTEGER NOT NULL
);

CREATE TABLE licenses (
  id TEXT PRIMARY KEY,
  org_id TEXT NOT NULL REFERENCES orgs (id) ON DELETE CASCADE,
  kid TEXT NOT NULL,
  tier TEXT NOT NULL CHECK (tier IN ('team', 'business')),
  seats INTEGER NOT NULL CHECK (seats > 0),
  features TEXT NOT NULL,
  issued_at INTEGER NOT NULL,
  expires_at INTEGER NOT NULL,
  revoked_at INTEGER,
  file TEXT NOT NULL
);
CREATE INDEX licenses_org ON licenses (org_id);

CREATE TABLE rate_limits (
  key TEXT NOT NULL,
  window_start INTEGER NOT NULL,
  window_end INTEGER NOT NULL,
  count INTEGER NOT NULL,
  PRIMARY KEY (key, window_start)
);

CREATE TABLE billing_events (
  provider TEXT NOT NULL,
  event_id TEXT NOT NULL,
  type TEXT NOT NULL,
  received_at INTEGER NOT NULL,
  PRIMARY KEY (provider, event_id)
);
