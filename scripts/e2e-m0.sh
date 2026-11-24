#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
#
# M0 end-to-end test. Needs `make build` first, and a local Docker engine with
# Compose v2. A remote engine (DOCKER_HOST or a context over ssh) cannot see the
# bind-mounted init scripts or the 127.0.0.1 ports.
# Uses its own Compose project, so it never touches the `make dev` volumes.
set -euo pipefail

cd "$(dirname "$0")/.."

project=zentri-e2e
image=zentri-server:e2e
compose=(docker compose -p "$project" -f deploy/docker-compose.yml)
export ZENTRI_IMAGE=$image

cleanup() {
  "${compose[@]}" down -v --remove-orphans >/dev/null 2>&1 || true
}
trap cleanup EXIT

fail() {
  echo "FAIL: $*" >&2
  "${compose[@]}" logs --no-color >&2 || true
  exit 1
}

echo "--- binaries"
for bin in bin/zentri bin/zt; do
  out=$("$bin" --version) || fail "$bin --version exited non-zero"
  [[ $out == zentri\ * ]] || fail "$bin --version printed: $out"
  echo "$bin: $out"
done

echo "--- compose up"
"${compose[@]}" up --build --wait --wait-timeout 120 postgres server

echo "--- /readyz"
ready=""
for _ in $(seq 1 30); do
  if ready=$(curl -fsS "http://127.0.0.1:${ZENTRI_PORT:-8080}/readyz"); then
    break
  fi
  sleep 1
done
[[ $ready == *'"status":"ready"'* ]] || fail "/readyz returned: ${ready:-nothing}"
echo "/readyz: $ready"

echo "--- pgvector"
# The variables expand inside the container, where Compose set them.
# shellcheck disable=SC2016
extversion=$("${compose[@]}" exec -T postgres sh -c \
  'psql -U "$POSTGRES_USER" -d "$POSTGRES_DB" -tAc "select extversion from pg_extension where extname = '\''vector'\''"')
[[ -n $extversion ]] || fail "vector extension is not installed"
echo "vector extension: $extversion"

echo "--- server image"
out=$(docker run --rm "$image" -version) || fail "$image -version exited non-zero"
[[ $out == zentri-server\ * ]] || fail "$image -version printed: $out"
echo "$image: $out"

echo "PASS: e2e-m0"
