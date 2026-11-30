-- SPDX-License-Identifier: Apache-2.0
--
-- M6 slice B: the installed license file.
-- Design: docs/adr/0013-accounts-and-license-keys.md
--
-- One row at most, so every replica reads the same license. The coordinator
-- stores the signed file as installed and verifies it again on every load,
-- so a row edited by hand unlocks nothing. Installing replaces the row in
-- place. zentri_app never deletes it. The audit log records who installed
-- what.

-- +goose Up

CREATE TABLE license (
  id           boolean NOT NULL,
  file         bytea NOT NULL,
  installed_at timestamptz NOT NULL,
  CONSTRAINT license_pkey PRIMARY KEY (id),
  CONSTRAINT license_singleton CHECK (id),
  CONSTRAINT license_file_size CHECK (octet_length(file) BETWEEN 1 AND 16384)
);

GRANT SELECT, INSERT ON license TO zentri_app;
GRANT UPDATE (file, installed_at) ON license TO zentri_app;

-- +goose Down
-- Development only.

REVOKE ALL ON license FROM zentri_app;
DROP TABLE license;
