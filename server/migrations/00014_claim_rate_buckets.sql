-- SPDX-License-Identifier: Apache-2.0
--
-- M8 slice C: count the claim rate limit in Postgres, so every coordinator
-- on one database enforces one limit per session.
-- Design: docs/adr/0005-coordinator-persistence-claims-audit.md
--
-- A row is a session's token bucket: the tokens it held at updated_at. A
-- claim request charges it with one upsert in the claim's own transaction,
-- so concurrent requests on any coordinator queue on the row, and a claim
-- that rolls back costs nothing. updated_at comes from the coordinator's
-- clock, like every other timestamp.
--
-- A bucket left alone for a minute is full again, and a full bucket acts
-- like no row at all. prune_claim_rate_buckets deletes rows idle for an
-- hour, which leaves room for clock skew between the coordinators and the
-- database. As in 00012, zentri_app holds no DELETE on the table, and the
-- prune runs as zentri_retention through a SECURITY DEFINER function that
-- takes no argument and reads the database clock. 00012 made that role and
-- gave it USAGE on the schema.

-- +goose Up

CREATE TABLE claim_rate_buckets (
  session_id uuid PRIMARY KEY REFERENCES sessions (id),
  tokens     double precision NOT NULL,
  updated_at timestamptz NOT NULL,
  CONSTRAINT claim_rate_buckets_tokens_nonnegative CHECK (tokens >= 0)
);

-- The prune scan: the longest idle rows first.
CREATE INDEX claim_rate_buckets_updated_idx ON claim_rate_buckets (updated_at);

GRANT SELECT, INSERT ON claim_rate_buckets TO zentri_app;
GRANT UPDATE (tokens, updated_at) ON claim_rate_buckets TO zentri_app;

GRANT SELECT (updated_at), DELETE ON claim_rate_buckets TO zentri_retention;

-- prune_claim_rate_buckets deletes every bucket last charged more than an
-- hour before the database's now(), and returns how many it deleted.
-- +goose StatementBegin
CREATE FUNCTION public.prune_claim_rate_buckets() RETURNS bigint
LANGUAGE plpgsql
SECURITY DEFINER
SET search_path = pg_catalog, pg_temp
AS $$
DECLARE
  pruned bigint;
BEGIN
  DELETE FROM public.claim_rate_buckets WHERE updated_at < now() - interval '1 hour';
  GET DIAGNOSTICS pruned = ROW_COUNT;
  RETURN pruned;
END
$$;
-- +goose StatementEnd

ALTER FUNCTION public.prune_claim_rate_buckets() OWNER TO zentri_retention;
REVOKE ALL ON FUNCTION public.prune_claim_rate_buckets() FROM PUBLIC;
GRANT EXECUTE ON FUNCTION public.prune_claim_rate_buckets() TO zentri_app;

-- +goose Down
-- Development only. zentri_retention and its USAGE on the schema belong to
-- 00012.

DROP FUNCTION public.prune_claim_rate_buckets();
REVOKE ALL ON claim_rate_buckets FROM zentri_app, zentri_retention;
DROP TABLE claim_rate_buckets;
