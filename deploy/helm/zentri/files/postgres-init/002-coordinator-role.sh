#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
#
# Runs once, when the Postgres data volume is first initialised. Creates the
# login role the coordinator serves with (ADR-0005). It is a member of
# zentri_app, which the migrations grant SELECT, INSERT and UPDATE on, and
# never DELETE. Migrations run separately, as the database owner.
#
# ZENTRI_APP_DB_PASSWORD comes from the Compose environment. psql takes it as
# a variable, so it never appears in a command line or in the logs.
set -euo pipefail

: "${ZENTRI_APP_DB_PASSWORD:?set ZENTRI_APP_DB_PASSWORD for the coordinator role}"

psql -v ON_ERROR_STOP=1 -v app_password="$ZENTRI_APP_DB_PASSWORD" \
  --username "$POSTGRES_USER" --dbname "$POSTGRES_DB" <<'SQL'
SELECT 'CREATE ROLE zentri_app NOLOGIN'
WHERE NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'zentri_app')
\gexec
CREATE ROLE zentri_coordinator LOGIN IN ROLE zentri_app PASSWORD :'app_password';
SQL
