-- SPDX-License-Identifier: Apache-2.0
--
-- M6 slice C: prune slack_deliveries rows older than 30 days.
-- Design: docs/adr/0010-slack-bot.md
--
-- zentri_app still has no DELETE on slack_deliveries. A NOLOGIN role,
-- zentri_retention, holds the one DELETE the prune needs and owns a
-- SECURITY DEFINER function that runs it. zentri_app may only execute that
-- function. The function takes no argument and reads the database clock, so
-- no caller can make it delete a row younger than 30 days.

-- +goose Up

-- Roles belong to the cluster, not the database, so this tolerates a role
-- another database already made, as 00001 does for zentri_app.
-- +goose StatementBegin
DO $$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'zentri_retention') THEN
    CREATE ROLE zentri_retention NOLOGIN;
  END IF;
EXCEPTION WHEN duplicate_object OR unique_violation THEN
  NULL;
END
$$;
-- +goose StatementEnd

GRANT USAGE ON SCHEMA public TO zentri_retention;
GRANT SELECT (created_at), DELETE ON slack_deliveries TO zentri_retention;

-- The prune scan: the oldest rows first.
CREATE INDEX slack_deliveries_created_idx ON slack_deliveries (created_at);

-- prune_slack_deliveries deletes every slack_deliveries row, whatever its
-- status, created more than 30 days before the database's now(), and
-- returns how many it deleted.
-- +goose StatementBegin
CREATE FUNCTION public.prune_slack_deliveries() RETURNS bigint
LANGUAGE plpgsql
SECURITY DEFINER
SET search_path = pg_catalog, pg_temp
AS $$
DECLARE
  pruned bigint;
BEGIN
  DELETE FROM public.slack_deliveries WHERE created_at < now() - interval '30 days';
  GET DIAGNOSTICS pruned = ROW_COUNT;
  RETURN pruned;
END
$$;
-- +goose StatementEnd

ALTER FUNCTION public.prune_slack_deliveries() OWNER TO zentri_retention;
REVOKE ALL ON FUNCTION public.prune_slack_deliveries() FROM PUBLIC;
GRANT EXECUTE ON FUNCTION public.prune_slack_deliveries() TO zentri_app;

-- +goose Down
-- Development only. The zentri_retention role is left in place because
-- other databases in the cluster may use it.

DROP FUNCTION public.prune_slack_deliveries();
DROP INDEX slack_deliveries_created_idx;
REVOKE ALL ON slack_deliveries FROM zentri_retention;
REVOKE USAGE ON SCHEMA public FROM zentri_retention;
