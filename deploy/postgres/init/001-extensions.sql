-- SPDX-License-Identifier: Apache-2.0
-- Runs once, when the Postgres data volume is first initialised.
CREATE EXTENSION IF NOT EXISTS vector;
CREATE EXTENSION IF NOT EXISTS pg_trgm;
