#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
#
# zt join end-to-end test (ADR-0028): a new engineer joins a project from a
# terminal and a browser.
# Needs `make build` first, and a local Docker engine with Compose v2, git,
# curl, jq, openssl and python3.
#
# zt runs on a real pseudo-terminal, because it asks before it connects. curl
# with a cookie jar stands in for the browser: it signs in with the invite,
# reads the page for the code zt printed, and posts the page's own form.
# Everything is removed when the test ends.
set -euo pipefail

cd "$(dirname "$0")/.."
root=$PWD

project=zentri-e2e-join
export ZENTRI_IMAGE=zentri-server:e2e
export ZENTRI_PORT=${E2E_JOIN_PORT:-18088}
export POSTGRES_PORT=${E2E_JOIN_POSTGRES_PORT:-15439}
POSTGRES_PASSWORD=$(openssl rand -hex 24)
ZENTRI_APP_DB_PASSWORD=$(openssl rand -hex 24)
export POSTGRES_PASSWORD ZENTRI_APP_DB_PASSWORD
# Offline mode, whatever deploy/.env says: no embedding service and no LLM.
export ZENTRI_EMBEDDER=hash ZENTRI_EMBED_BASE_URL='' ZENTRI_EMBED_MODEL='' ZENTRI_LLM_BASE_URL='' ZENTRI_LLM_MODEL='' ZENTRI_DATA_KEY_FILE=''
compose=(docker compose -p "$project" -f deploy/docker-compose.yml)
base="http://127.0.0.1:${ZENTRI_PORT}"
zt="$root/bin/zt"
[[ -x $zt ]] || {
  echo "FAIL: $zt is missing; run make build first" >&2
  exit 1
}
unset ZENTRI_PROJECT ZENTRI_AGENT ZENTRI_INVITE ZENTRI_CONFIG
# The token goes in a throwaway config file, never in this machine's OS
# keychain (ADR-0016).
export ZENTRI_TOKEN_STORE=file

tmp=$(mktemp -d)
join_pid=''
cleanup() {
  [[ -z $join_pid ]] || kill "$join_pid" 2>/dev/null || true
  "${compose[@]}" down -v --remove-orphans >/dev/null 2>&1 || true
  rm -rf "$tmp"
}
trap cleanup EXIT

fail() {
  echo "FAIL: $*" >&2
  # Tokens in the server log are redacted, except the one bootstrap line.
  "${compose[@]}" logs --no-color server 2>&1 | sed -E 's/zt_([usairb])_[0-9A-Za-z]{43}/zt_\1_[REDACTED]/g' >&2 || true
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

# page STATUS PATH [CURL ARGS...] loads a page as ana's browser.
page() {
  local want=$1 path=$2 status
  shift 2
  status=$(curl -sS -L -b "$tmp/cookies" -c "$tmp/cookies" -H "Origin: $base" -o "$tmp/page" -w '%{http_code}' "$@" "$base$path") ||
    fail "curl $path"
  [[ $status == "$want" ]] || fail "$path: status $status, want $want: $(cat "$tmp/page")"
}

# on_terminal ANSWER OUT ARGS... runs zt on a pseudo-terminal, types ANSWER at
# the question and saves what the terminal shows.
cat >"$tmp/terminal.py" <<'EOF2'
import os, pty, sys

answer, out, argv = sys.argv[1], sys.argv[2], sys.argv[3:]
pid, fd = pty.fork()
if pid == 0:
    os.execv(argv[0], argv)
seen, asked = b"", False
with open(out, "wb", buffering=0) as f:
    while True:
        try:
            chunk = os.read(fd, 4096)
        except OSError:  # Linux reports the end of a pty this way.
            break
        if not chunk:
            break
        f.write(chunk)
        seen += chunk
        if not asked and b"[y/N]" in seen:
            asked = True
            os.write(fd, answer.encode() + b"\n")
sys.exit(os.waitstatus_to_exitcode(os.waitpid(pid, 0)[1]))
EOF2
on_terminal() {
  local answer=$1 out=$2
  shift 2
  # SSH_TTY keeps zt from opening a real browser on this machine.
  (cd "$tmp/repo/src" && exec env SSH_TTY=/dev/null ZENTRI_CONFIG="$cfg" XDG_STATE_HOME="$tmp/state" \
    python3 "$tmp/terminal.py" "$answer" "$out" "$zt" "$@")
}

echo "--- compose up (offline: hash embedder, no LLM)"
"${compose[@]}" up --build --wait --wait-timeout 180 postgres server
for _ in $(seq 1 30); do curl -fsS "$base/readyz" >/dev/null 2>&1 && break; sleep 1; done
curl -fsS "$base/readyz" | grep -q '"status":"ready"' || fail "/readyz is not ready"
admin=$("${compose[@]}" logs --no-color server | grep -oE 'zt_a_[0-9A-Za-z]{43}' | head -n1 || true)
[[ -n $admin ]] || fail "the server did not print a bootstrap admin token"

echo "--- project, engineer, a repository that names its coordinator"
expect 201 POST /v1/projects "$admin" '{"name":"demo"}' >/dev/null
user_id=$(expect 201 POST /v1/users "$admin" '{"handle":"ana","role":"engineer","display_name":"Ana"}' | jq -r .id)
expect 201 POST "/v1/users/$user_id/invites" "$admin" | jq -r .code >"$tmp/invite"
git init -q "$tmp/repo"
mkdir -p "$tmp/repo/zentri" "$tmp/repo/src"
jq -n --arg s "$base" '{server: $s, project: "demo"}' >"$tmp/repo/zentri/project.json"
cfg="$tmp/config/zentri/config.json"

echo "--- zt join does nothing without a yes, or without a terminal"
if on_terminal n "$tmp/no.out" join >/dev/null; then fail "zt join went on after a no"; fi
grep -qF "$base" "$tmp/no.out" || fail "the question does not name the server: $(cat "$tmp/no.out")"
if (cd "$tmp/repo" && ZENTRI_CONFIG="$cfg" "$zt" join </dev/null) >"$tmp/notty.out" 2>&1; then
  fail "zt join ran without a terminal"
fi
grep -q 'needs a terminal' "$tmp/notty.out" || fail "zt join without a terminal: $(cat "$tmp/notty.out")"
[[ ! -e $cfg ]] || fail "a refused join wrote a config"

# join_start OUT starts zt join, says yes, and sets code to what it prints.
join_start() {
  : >"$1"
  on_terminal y "$1" join &
  join_pid=$!
  code=''
  for _ in $(seq 1 50); do
    code=$(grep -oE '[A-Z]{4}-[A-Z]{4}' "$1" | head -n1 || true)
    [[ -z $code ]] || return 0
    sleep 0.2
  done
  fail "zt join printed no code: $(cat "$1")"
}
# join_end waits for zt join and sets status to its exit code.
join_end() {
  status=0
  wait "$join_pid" || status=$?
  join_pid=''
}

echo "--- ana signs in with the invite and authorizes"
join_start "$tmp/join.out"
page 200 "/connect?code=$code"
grep -q 'name="invite"' "$tmp/page" || fail "a signed-out browser did not get the sign-in page"
# The invite comes from a file, so it never sits in argv.
page 200 /connect/sign-in --data-urlencode "invite@$tmp/invite" --data-urlencode "code=$code"
for want in "$code" demo @ana engineer "$(hostname)"; do
  grep -qF -- "$want" "$tmp/page" || fail "the page does not show $want: $(cat "$tmp/page")"
done
grep -q '^#HttpOnly_' "$tmp/cookies" || fail "the session cookie is not HttpOnly"
form=$(grep -oE 'name="form" value="[0-9a-f]+"' "$tmp/page" | head -n1 | cut -d'"' -f4)
refused=$(curl -sS -o /dev/null -w '%{http_code}' -b "$tmp/cookies" -H 'Origin: https://evil.example' \
  --data-urlencode "code=$code" --data-urlencode "form=$form" --data decision=authorize "$base/connect/decide")
[[ $refused == 403 ]] || fail "a form from another site got status $refused, want 403"
page 200 /connect/decide --data-urlencode "code=$code" --data-urlencode "form=$form" --data decision=authorize
grep -q 'is connected' "$tmp/page" || fail "the page does not confirm: $(cat "$tmp/page")"
join_end
[[ $status == 0 ]] || fail "zt join: exit $status: $(cat "$tmp/join.out")"
for want in 'This computer is connected.' 'Welcome to demo, ana.' "engineer on 127.0.0.1:$ZENTRI_PORT" 'No agents are working' 'Nothing is waiting for a person' 'zt start "your task"'; do
  grep -qF -- "$want" "$tmp/join.out" || fail "the welcome lacks $want: $(cat "$tmp/join.out")"
done
if grep -qE 'zt_[usairb]_|ztinv_|ztjoin_' "$tmp/join.out"; then fail "zt join printed a secret"; fi
sed 's/^/    | /' "$tmp/join.out"

echo "--- the login works"
jq -e --arg s "$base" '.server == $s and .project == "demo" and .handle == "ana" and (.token | startswith("zt_u_"))' "$cfg" >/dev/null ||
  fail "$cfg does not hold the new login"
(cd "$tmp/repo" && ZENTRI_CONFIG="$cfg" XDG_STATE_HOME="$tmp/state" "$zt" ls --json </dev/null) >/dev/null || fail "zt ls does not work after zt join"

echo "--- a cancelled request gives no token"
before=$(jq -r .token "$cfg" | openssl dgst -sha256)
join_start "$tmp/cancel.out"
page 200 "/connect?code=$code"
form=$(grep -oE 'name="form" value="[0-9a-f]+"' "$tmp/page" | head -n1 | cut -d'"' -f4)
page 200 /connect/decide --data-urlencode "code=$code" --data-urlencode "form=$form" --data decision=cancel
join_end
[[ $status != 0 ]] || fail "zt join succeeded after a cancel"
grep -q 'canceled in the browser' "$tmp/cancel.out" || fail "zt join after a cancel: $(cat "$tmp/cancel.out")"
[[ $(jq -r .token "$cfg" | openssl dgst -sha256) == "$before" ]] || fail "a cancelled join changed the login"

log=$("${compose[@]}" logs --no-color server)
if grep -qE 'zt_[usirb]_|ztinv_|ztjoin_[0-9A-Za-z]' <<<"$log"; then fail "the server log holds a secret"; fi

echo "PASS: zt join end to end"
