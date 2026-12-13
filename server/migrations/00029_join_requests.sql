-- SPDX-License-Identifier: Apache-2.0
--
-- zt join: a request from a terminal that a person approves in a browser,
-- and the browser session that person signs in to.
-- Design: docs/adr/0028-zt-join-and-browser-sign-in.md
--
-- A request is made before anyone has signed in, so it names a project only
-- by name, and the approver's org decides which project that is. The table
-- holds only hashes of the device code and the user code. No token is made
-- until the terminal that holds the device code asks for it, so an approved
-- request that nobody collects leaves no token behind.
--
-- As in 00014, zentri_app holds no DELETE on the table, and the prune runs
-- as zentri_retention through a SECURITY DEFINER function that takes no
-- argument and reads the database clock.

-- +goose Up

CREATE TABLE join_requests (
  id               uuid PRIMARY KEY,
  device_code_hash bytea NOT NULL,
  user_code_hash   bytea NOT NULL,
  project_name     text NOT NULL,
  -- What the caller says about itself, shown to the person as plain text.
  computer_name    text NOT NULL,
  computer_system  text NOT NULL,
  -- The address the coordinator saw the request come from.
  address          text NOT NULL,
  poll_seconds     integer NOT NULL,
  created_at       timestamptz NOT NULL,
  expires_at       timestamptz NOT NULL,
  last_polled_at   timestamptz,
  user_id          uuid REFERENCES users (id),
  approved_at      timestamptz,
  denied_at        timestamptz,
  claimed_at       timestamptz,
  CONSTRAINT join_requests_device_code_key UNIQUE (device_code_hash),
  CONSTRAINT join_requests_user_code_key UNIQUE (user_code_hash),
  CONSTRAINT join_requests_project_name_check CHECK (project_name ~ '^[a-z0-9][a-z0-9-]{0,62}$'),
  CONSTRAINT join_requests_computer_name_check CHECK (char_length(computer_name) BETWEEN 1 AND 64),
  CONSTRAINT join_requests_computer_system_check CHECK (char_length(computer_system) BETWEEN 1 AND 64),
  CONSTRAINT join_requests_poll_seconds_check CHECK (poll_seconds BETWEEN 5 AND 60),
  -- A person decides once, one way, and only an approval is collected.
  CONSTRAINT join_requests_decided_check CHECK (
    (user_id IS NULL) = (approved_at IS NULL AND denied_at IS NULL)
    AND (approved_at IS NULL OR denied_at IS NULL)
    AND (claimed_at IS NULL OR approved_at IS NOT NULL))
);

-- The prune scan.
CREATE INDEX join_requests_expires_idx ON join_requests (expires_at);

GRANT SELECT, INSERT ON join_requests TO zentri_app;
GRANT UPDATE (poll_seconds, last_polled_at, user_id, approved_at, denied_at, claimed_at) ON join_requests TO zentri_app;

GRANT SELECT (expires_at), DELETE ON join_requests TO zentri_retention;

-- prune_join_requests deletes every request that expired more than an hour
-- before the database's now(), and returns how many it deleted. The audit
-- log keeps what was decided.
-- +goose StatementBegin
CREATE FUNCTION public.prune_join_requests() RETURNS bigint
LANGUAGE plpgsql
SECURITY DEFINER
SET search_path = pg_catalog, pg_temp
AS $$
DECLARE
  pruned bigint;
BEGIN
  DELETE FROM public.join_requests WHERE expires_at < now() - interval '1 hour';
  GET DIAGNOSTICS pruned = ROW_COUNT;
  RETURN pruned;
END
$$;
-- +goose StatementEnd

ALTER FUNCTION public.prune_join_requests() OWNER TO zentri_retention;
REVOKE ALL ON FUNCTION public.prune_join_requests() FROM PUBLIC;
GRANT EXECUTE ON FUNCTION public.prune_join_requests() TO zentri_app;

-- Browser sessions: zt_b_, owned by a user and sent only as a cookie.
ALTER TABLE tokens DROP CONSTRAINT tokens_kind_check;
ALTER TABLE tokens ADD CONSTRAINT tokens_kind_check CHECK (kind IN ('user', 'session', 'admin', 'integration', 'runner', 'browser'));

-- +goose Down
-- Development only.

DELETE FROM tokens WHERE kind = 'browser';
ALTER TABLE tokens DROP CONSTRAINT tokens_kind_check;
ALTER TABLE tokens ADD CONSTRAINT tokens_kind_check CHECK (kind IN ('user', 'session', 'admin', 'integration', 'runner'));
DROP FUNCTION public.prune_join_requests();
REVOKE ALL ON join_requests FROM zentri_app, zentri_retention;
DROP TABLE join_requests;
