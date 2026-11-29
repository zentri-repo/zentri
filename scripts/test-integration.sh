#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
#
# Runs the integration tests (go test -tags=integration) against Postgres.
#
# With ZENTRI_TEST_DATABASE_URL set, the tests use that server. The URL's
# role must be able to CREATE DATABASE and CREATE ROLE, because each test
# makes its own database and migrates it. CI sets it to a service container.
#
# Without it, this script starts a throwaway pgvector/pgvector:pg16 container
# on a random 127.0.0.1 port with a random password, runs the tests, and
# removes the container. That needs a local Docker engine.
set -euo pipefail

cd "$(dirname "$0")/.."

# -tags replaces the tags in GOFLAGS, so the grammar tags `make` exports as
# GO_TAGS are added back: the tests build the parser zentri ships.
tags=integration${GO_TAGS:+,$GO_TAGS}

if [[ -n ${ZENTRI_TEST_DATABASE_URL:-} ]]; then
  exec go test -race -tags="$tags" -count=1 ./...
fi

image=pgvector/pgvector:pg16
name="zentri-itest-$$"
password=$(openssl rand -hex 24)

cleanup() {
  docker rm -f -v "$name" >/dev/null 2>&1 || true
}
trap cleanup EXIT

echo "--- ZENTRI_TEST_DATABASE_URL is unset; starting $image as $name"
POSTGRES_PASSWORD=$password docker run -d --rm --name "$name" \
  -e POSTGRES_USER=zentri -e POSTGRES_DB=zentri -e POSTGRES_PASSWORD \
  -p 127.0.0.1::5432 "$image" >/dev/null

ready=""
for _ in $(seq 1 60); do
  if docker exec "$name" pg_isready -U zentri -d zentri >/dev/null 2>&1 &&
    docker exec "$name" psql -U zentri -d zentri -tAc 'select 1' >/dev/null 2>&1; then
    ready=yes
    break
  fi
  sleep 1
done
[[ -n $ready ]] || { docker logs "$name" >&2; echo "FAIL: Postgres did not start" >&2; exit 1; }

port=$(docker port "$name" 5432/tcp | head -n1 | sed 's/.*://')
export ZENTRI_TEST_DATABASE_URL="postgres://zentri:${password}@127.0.0.1:${port}/zentri?sslmode=disable"
go test -race -tags="$tags" -count=1 ./...
