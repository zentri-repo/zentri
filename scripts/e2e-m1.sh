#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
#
# M1 end-to-end test: the coordinator core over HTTP, with curl and jq.
# Needs a local Docker engine with Compose v2, curl, jq and openssl.
#
# It starts its own Compose project on its own ports, with random database
# passwords, and removes everything when it ends. It checks the Compose
# hardening, the one-time bootstrap token, invites, sessions, a claim
# conflict and its notices, least-privilege database grants, and
# `zentri-server audit verify`, including that it catches a tampered row.
set -euo pipefail

cd "$(dirname "$0")/.."

project=zentri-e2e-m1
image=zentri-server:e2e
export ZENTRI_IMAGE=$image
export ZENTRI_PORT=${E2E_M1_PORT:-18080}
export POSTGRES_PORT=${E2E_M1_POSTGRES_PORT:-15432}
POSTGRES_PASSWORD=$(openssl rand -hex 24)
ZENTRI_APP_DB_PASSWORD=$(openssl rand -hex 24)
export POSTGRES_PASSWORD ZENTRI_APP_DB_PASSWORD
compose=(docker compose -p "$project" -f deploy/docker-compose.yml)
base="http://127.0.0.1:${ZENTRI_PORT}"

cleanup() {
  "${compose[@]}" down -v --remove-orphans >/dev/null 2>&1 || true
}
trap cleanup EXIT

fail() {
  echo "FAIL: $*" >&2
  # Tokens in the server log are redacted, except the one bootstrap line.
  "${compose[@]}" logs --no-color 2>&1 | sed -E 's/zt_([usairb])_[0-9A-Za-z]{43}/zt_\1_[REDACTED]/g' >&2 || true
  exit 1
}

# expect STATUS METHOD PATH TOKEN [BODY] sends one request, fails unless the
# response has STATUS, and prints the response body.
expect() {
  local want=$1 method=$2 path=$3 token=$4 body=${5:-} status
  local args=(-sS -o "$tmp/body" -w '%{http_code}' -X "$method" "$base$path")
  [[ -n $token ]] && args+=(-H "Authorization: Bearer $token")
  [[ -n $body ]] && args+=(-H 'Content-Type: application/json' --data "$body")
  status=$(curl "${args[@]}") || fail "curl $method $path"
  [[ $status == "$want" ]] || fail "$method $path: status $status, want $want: $(cat "$tmp/body")"
  cat "$tmp/body"
}

tmp=$(mktemp -d)
trap 'cleanup; rm -rf "$tmp"' EXIT

echo "--- compose hardening"
config=$("${compose[@]}" --profile ollama config --format json)
for svc in migrate server; do
  jq -e --arg s "$svc" '.services[$s] |
      .read_only == true and
      (.cap_drop | index("ALL")) != null and
      (.security_opt | index("no-new-privileges:true")) != null and
      .user == "nonroot"' <<<"$config" >/dev/null || fail "$svc is not hardened"
done
jq -e '[.services[] | .ports[]? | .host_ip] | length > 0 and all(. == "127.0.0.1")' <<<"$config" >/dev/null ||
  fail "a published port is not bound to 127.0.0.1"
jq -e '.services.server.environment.ZENTRI_DATABASE_URL | startswith("postgres://zentri_coordinator:")' <<<"$config" >/dev/null ||
  fail "the server does not connect as zentri_coordinator"
jq -e '.services.server.command == ["serve", "--no-migrate"]' <<<"$config" >/dev/null ||
  fail "the server applies migrations itself"
echo "migrate and server: read-only, no capabilities, no-new-privileges, nonroot. Ports: 127.0.0.1 only."

echo "--- compose up"
"${compose[@]}" up --build --wait --wait-timeout 180 postgres server

ready=""
for _ in $(seq 1 30); do
  if ready=$(curl -fsS "$base/readyz"); then
    break
  fi
  sleep 1
done
[[ $ready == *'"status":"ready"'* ]] || fail "/readyz returned: ${ready:-nothing}"
echo "/readyz: $ready"

echo "--- bootstrap token"
count_tokens() {
  "${compose[@]}" logs --no-color server | grep -cE 'zt_[usairb]_[0-9A-Za-z]{43}' || true
}
admin=$("${compose[@]}" logs --no-color server | grep -oE 'zt_a_[0-9A-Za-z]{43}' | head -n1 || true)
[[ -n $admin ]] || fail "the server did not print a bootstrap admin token"
[[ $(count_tokens) == 1 ]] || fail "the server log holds $(count_tokens) token lines, want 1"
"${compose[@]}" restart server >/dev/null
for _ in $(seq 1 30); do curl -fsS "$base/readyz" >/dev/null 2>&1 && break; sleep 1; done
[[ $(count_tokens) == 1 ]] || fail "a restart printed another token"
me=$(expect 200 GET /v1/me "$admin")
[[ $(jq -r .role <<<"$me") == admin ]] || fail "/v1/me as admin: $me"
echo "printed once, survives a restart without reprinting, authenticates as admin"

echo "--- project, users, invites"
project_id=$(expect 201 POST /v1/projects "$admin" '{"name":"demo"}' | jq -r .id)
redeem_user() {
  local handle=$1 user_id code
  user_id=$(expect 201 POST /v1/users "$admin" "{\"handle\":\"$handle\",\"role\":\"engineer\",\"display_name\":\"$handle\"}" | jq -r .id)
  code=$(expect 201 POST "/v1/users/$user_id/invites" "$admin" | jq -r .code)
  expect 201 POST /v1/auth/redeem "" "{\"code\":\"$code\",\"label\":\"e2e\"}" | jq -r .token
  expect 401 POST /v1/auth/redeem "" "{\"code\":\"$code\"}" >/dev/null
}
ana=$(redeem_user ana)
ben=$(redeem_user ben)
[[ $ana == zt_u_* && $ben == zt_u_* ]] || fail "redeemed tokens are not user tokens"
echo "created project demo and engineers ana and ben. Invites redeem once."

echo "--- sessions"
start_session() {
  local out
  out=$(expect 201 POST "/v1/projects/$project_id/sessions" "$1")
  jq -r '.session.id + " " + .token' <<<"$out"
}
read -r sess_a tok_a < <(start_session "$ana")
read -r sess_b tok_b < <(start_session "$ben")
[[ $tok_a == zt_s_* && $tok_b == zt_s_* ]] || fail "session tokens are not session tokens"
expect 200 POST "/v1/sessions/$sess_a/status" "$tok_a" '{"status":"running"}' >/dev/null
expect 200 POST "/v1/sessions/$sess_b/status" "$tok_b" '{"status":"running"}' >/dev/null
echo "ana: $sess_a  ben: $sess_b"

echo "--- claim conflict"
out=$(expect 200 POST "/v1/sessions/$sess_a/claims" "$tok_a" '{"paths":["cmd/main.go","./README.md"]}')
[[ $(jq '.granted | length' <<<"$out") == 2 ]] || fail "ana's claim: $out"
out=$(expect 200 POST "/v1/sessions/$sess_b/claims" "$tok_b" '{"paths":["README.md","go.mod"]}')
jq -e --arg a "$sess_a" '(.granted | map(.path)) == ["go.mod"] and
    (.denied | length) == 1 and .denied[0].path == "README.md" and
    .denied[0].holder.session_id == $a and .denied[0].holder.user_handle == "ana"' <<<"$out" >/dev/null ||
  fail "ben's claim: $out"
echo "ben got go.mod and was denied README.md, held by ana"

for pair in "$sess_a:$tok_a:holder" "$sess_b:$tok_b:requester"; do
  IFS=: read -r sid tok role <<<"$pair"
  out=$(expect 200 GET "/v1/sessions/$sid/notices?unacked=true" "$tok")
  jq -e --arg r "$role" '.notices | length == 1 and .[0].kind == "claim_conflict" and .[0].payload.role == $r' <<<"$out" >/dev/null ||
    fail "$role notices: $out"
  id=$(jq -r '.notices[0].id' <<<"$out")
  expect 200 POST "/v1/sessions/$sid/notices/ack" "$tok" "{\"ids\":[\"$id\"]}" >/dev/null
done
echo "both sessions got a claim_conflict notice and acked it"

expect 403 POST "/v1/sessions/$sess_a/claims" "$tok_b" '{"paths":["x.go"]}' >/dev/null
expect 403 POST "/v1/sessions/$sess_a/claims/release" "$tok_b" '{"all":true}' >/dev/null
expect 403 GET "/v1/sessions/$sess_a/notices" "$tok_b" >/dev/null
echo "ben's session token cannot touch ana's session"

expect 200 POST "/v1/sessions/$sess_a/status" "$tok_a" '{"status":"done"}' >/dev/null
expect 401 GET /v1/me "$tok_a" >/dev/null
out=$(expect 200 POST "/v1/sessions/$sess_b/claims" "$tok_b" '{"paths":["README.md"]}')
[[ $(jq '.granted | length' <<<"$out") == 1 ]] || fail "README.md after ana ended: $out"
echo "ending ana's session revoked its token and released README.md to ben"

echo "--- metrics"
# The server listens on :8080 inside its container, beyond loopback, so
# /metrics wants an admin or a metrics:read integration token (ADR-0008).
expect 401 GET /metrics "" >/dev/null
expect 403 GET /metrics "$tok_b" >/dev/null
scraper=$(expect 201 POST /v1/integration-tokens "$admin" '{"label":"prometheus","scope":"metrics:read"}' | jq -r .token)
expect 200 GET /metrics "$admin" >/dev/null
metrics=$(expect 200 GET /metrics "$scraper")
for m in zentri_http_requests_total zentri_claims_total; do
  grep -q "^$m" <<<"$metrics" || fail "/metrics has no $m"
done
if grep -qE '/v1/sessions/[0-9a-f]{8}-' <<<"$metrics"; then fail "/metrics labels hold raw IDs"; fi
echo "/metrics wants a token beyond loopback and counts requests by route pattern"

echo "--- database grants"
psql_as() {
  local user=$1 password=$2 sql=$3
  "${compose[@]}" exec -T -e PGPASSWORD="$password" postgres \
    psql -h 127.0.0.1 -U "$user" -d zentri -v ON_ERROR_STOP=1 -tAc "$sql" 2>&1
}
for sql in "DELETE FROM audit_log" "UPDATE audit_log SET action = 'forged'" "DELETE FROM file_claims" "TRUNCATE tokens"; do
  if out=$(psql_as zentri_coordinator "$ZENTRI_APP_DB_PASSWORD" "$sql"); then
    fail "zentri_coordinator ran: $sql"
  fi
  [[ $out == *"permission denied"* ]] || fail "$sql: $out"
done
echo "zentri_coordinator cannot DELETE, TRUNCATE, or change audit_log"

echo "--- audit verify"
out=$("${compose[@]}" run --rm --no-deps -T server audit verify) || fail "audit verify: $out"
[[ $out == "audit chain ok: "* ]] || fail "audit verify printed: $out"
echo "$out"
psql_as zentri "$POSTGRES_PASSWORD" "UPDATE audit_log SET detail = '{\"forged\": true}' WHERE seq = 3" >/dev/null ||
  fail "could not tamper as the superuser"
if out=$("${compose[@]}" run --rm --no-deps -T server audit verify); then
  fail "audit verify passed a tampered chain: $out"
fi
[[ $out == "audit chain BROKEN at seq 3:"* ]] || fail "audit verify on a tampered chain printed: $out"
echo "$out"

echo "--- server image"
for args in "-version" "version"; do
  # shellcheck disable=SC2086 # args is one flag or one word
  out=$(docker run --rm "$image" $args) || fail "$image $args exited non-zero"
  [[ $out == zentri-server\ * ]] || fail "$image $args printed: $out"
done
echo "$image: $out"

echo "PASS: e2e-m1"
