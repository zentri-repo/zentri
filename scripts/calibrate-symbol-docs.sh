#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
#
# Picks the doc-text threshold for near-duplicate symbols from
# examples/symbols/docs/pairs.jsonl, and scores the frozen held-out set at it
# (ADR-0017). The doc scorer follows the embedder in ZENTRI_EMBEDDER and its
# variables: unset or hash means the offline lexical scorer, and any other
# embedder reads the docs itself, so a model can be measured before the
# coordinator uses it. Name similarity is Postgres pg_trgm similarity(), so the
# script starts a throwaway pgvector/pgvector:pg16 container on a random
# 127.0.0.1 port and removes it when done. Set ZENTRI_DATABASE_URL to use a
# database you already have; it needs pg_trgm installed and runs only SELECT.
#
# Other arguments go to `zentri-server overlap calibrate-docs`, such as
# --json or --cache DIR.
set -euo pipefail

cd "$(dirname "$0")/.."

# Keep in step with deploy/docker-compose.yml.
image=pgvector/pgvector:pg16

bin=$(mktemp -d)
name=""
cleanup() {
  rm -rf "$bin"
  [[ -z $name ]] || docker rm -f -v "$name" >/dev/null 2>&1 || true
}
trap cleanup EXIT

go build -o "$bin/zentri-server" ./server/cmd/zentri-server

if [[ -z ${ZENTRI_DATABASE_URL:-} ]]; then
  name="zentri-calibrate-symbol-docs-$$"
  password=$(openssl rand -hex 24)
  POSTGRES_PASSWORD=$password docker run -d --rm --name "$name" -e POSTGRES_PASSWORD \
    -p 127.0.0.1::5432 "$image" >/dev/null
  # Over TCP, so the server the image runs only while it initializes, which
  # listens on the socket alone, does not count as ready.
  ready=""
  for _ in $(seq 1 60); do
    if docker exec "$name" psql -h 127.0.0.1 -U postgres -tAc 'select 1' >/dev/null 2>&1; then
      ready=yes
      break
    fi
    sleep 1
  done
  [[ -n $ready ]] || { docker logs "$name" >&2; echo "FAIL: Postgres did not start" >&2; exit 1; }
  docker exec "$name" psql -h 127.0.0.1 -qU postgres -c 'CREATE EXTENSION IF NOT EXISTS pg_trgm' >/dev/null
  port=$(docker port "$name" 5432/tcp | head -n1 | sed 's/.*://')
  export ZENTRI_DATABASE_URL="postgres://postgres:$password@127.0.0.1:$port/postgres?sslmode=disable"
fi

"$bin/zentri-server" overlap calibrate-docs \
  --dataset examples/symbols/docs/pairs.jsonl \
  --heldout examples/symbols/docs/heldout/pairs.jsonl \
  "$@"
