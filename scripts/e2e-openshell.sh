#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
#
# OpenShell end-to-end test: one session of the stub agent in a real
# OpenShell sandbox, started by `zt start --launcher openshell`.
# Run it with `make e2e-openshell`. It is not part of `make e2e`. Needs a
# local Docker engine with Compose v2 and BuildKit, Go, git, curl, jq and
# openssl. It needs no model and no vendor key.
#
# The test downloads the OpenShell v0.1.10 CLI and gateway into a cache and
# checks their sha256 against the values pinned below. OPENSHELL_BIN and
# OPENSHELL_GATEWAY_BIN name binaries to use instead. It runs a private
# gateway on 127.0.0.1 with the Docker driver, a coordinator in its own
# Compose project, and the stub image that make sandbox-image AGENT=stub
# builds. Then it checks, inside the sandbox, that:
#   - the session token is a 0600 file of uid 1000 and is in no environment;
#   - /etc is read-only;
#   - egress the policy does not list is denied;
#   - the heartbeat reaches the coordinator;
#   - the pre-edit hook claims the file the agent edits;
#   - `zt upload` lands in the clone's .zentri/uploads;
#   - `zt done` brings the branch home and deletes the sandbox.
# Everything is removed when the test ends, except the cached downloads and
# the images Docker pulled. E2E_OPENSHELL_KEEP_IMAGES=1 also keeps the
# server and stub images it built.
set -euo pipefail

cd "$(dirname "$0")/.."
root=$PWD

project=zentri-e2e-openshell
image=zentri-server:e2e-openshell
export ZENTRI_IMAGE=$image
export ZENTRI_PORT=${E2E_OPENSHELL_PORT:-18085}
export POSTGRES_PORT=${E2E_OPENSHELL_POSTGRES_PORT:-15437}
gateway_addr=127.0.0.1:${E2E_OPENSHELL_GATEWAY_PORT:-18671}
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
unset TMUX ZENTRI_PROJECT ZENTRI_AGENT ZENTRI_INVITE ZENTRI_CONFIG ZENTRI_SESSION_TOKEN ZENTRI_SESSION_ID ZENTRI_LAUNCHER ZENTRI_OPENSHELL_PROVIDERS GIT_CONFIG_COUNT
# The run's tokens go in its throwaway config files, never in this machine's
# OS keychain (ADR-0016).
export ZENTRI_TOKEN_STORE=file

# --- OpenShell v0.1.10 -------------------------------------------------------

# The release assets and their sha256, from the release's
# openshell-checksums-sha256.txt and openshell-gateway-checksums-sha256.txt.
release=https://github.com/ai-openshell/openshell/releases/download/v0.1.10
case "$(uname -s)/$(uname -m)" in
Darwin/arm64)
  cli_asset='openshell-aarch64-apple-darwin.tar.gz'
  cli_sum=52ec0b11a183e69086d048c1dfd921a424e2c23617647d9df3e5938df3bf3caa
  gw_asset='openshell-gateway-aarch64-apple-darwin.tar.gz'
  gw_sum=57b40e9b9cdbf609aa209a0fdc2a5bf8a9c8116437bc1e6a288835b6d435e66b
  ;;
Linux/x86_64)
  cli_asset='openshell-x86_64-unknown-linux-musl.tar.gz'
  cli_sum=2467a09d839bb9af43bf1d649d72e77e596578cbd8e567b6e55a0c504c222f5f
  gw_asset='openshell-gateway-x86_64-unknown-linux-gnu.tar.gz'
  gw_sum=2d609a3fa586aacdd29834f66379bb6ec565549a6dc572285115d2c129d078ac
  ;;
Linux/aarch64 | Linux/arm64)
  cli_asset='openshell-aarch64-unknown-linux-musl.tar.gz'
  cli_sum=a6ad4833ca22a077d844e8405eae4092b32c9ae1e53b1b2151d77374117ff4c0
  gw_asset='openshell-gateway-aarch64-unknown-linux-gnu.tar.gz'
  gw_sum=d8ec5fd2646e482856d64fdac36940c7345314ada1ffd752b67aed3e440b2c5d
  ;;
*)
  cli_asset='' cli_sum='' gw_asset='' gw_sum=''
  ;;
esac
cache=${XDG_CACHE_HOME:-$HOME/.cache}/zentri/openshell/v0.1.10

tmp=$(mktemp -d)
openshell='' sandbox='' gw_pid='' stub_image=''
cleanup() {
  if [[ -n $sandbox ]]; then
    "$openshell" sandbox delete "$sandbox" >/dev/null 2>&1 || true
    for _ in $(seq 1 30); do
      "$openshell" sandbox get "$sandbox" >/dev/null 2>&1 || break
      sleep 1
    done
  fi
  if [[ -n $gw_pid ]]; then
    kill "$gw_pid" 2>/dev/null || true
    wait "$gw_pid" 2>/dev/null || true
  fi
  "${compose[@]}" down -v --remove-orphans >/dev/null 2>&1 || true
  if [[ -z ${E2E_OPENSHELL_KEEP_IMAGES:-} ]]; then
    docker image rm "$image" >/dev/null 2>&1 || true
    [[ -z $stub_image ]] || docker image rm "$stub_image" >/dev/null 2>&1 || true
  fi
  rm -rf "$tmp"
}
trap cleanup EXIT

fail() {
  echo "FAIL: $*" >&2
  # Tokens in the server log are redacted, except the one bootstrap line.
  "${compose[@]}" logs --no-color server 2>&1 | sed -E 's/zt_([usairb])_[0-9A-Za-z]{43}/zt_\1_[REDACTED]/g' | tail -n 60 >&2 || true
  if [[ -f $tmp/gateway/gateway.log ]]; then
    echo "--- gateway log" >&2
    tail -n 40 "$tmp/gateway/gateway.log" >&2 || true
  fi
  if [[ -n $sandbox ]]; then
    echo "--- sandbox log" >&2
    "$openshell" logs "$sandbox" -n 60 2>&1 | sed -E 's/zt_([usairb])_[0-9A-Za-z]{43}/zt_\1_[REDACTED]/g' >&2 || true
  fi
  exit 1
}

sha256() { (sha256sum "$1" 2>/dev/null || shasum -a 256 "$1") | cut -d' ' -f1; }

# fetch ASSET SHA256 BINARY prints the path of BINARY from release asset
# ASSET. It downloads the asset into the cache once, checks its sha256 on
# every run, and extracts only BINARY, into a new empty directory.
fetch() {
  local asset=$1 sum=$2 bin=$3 file="$cache/$1" dir
  if [[ ! -f $file ]]; then
    mkdir -p "$cache"
    curl -fsSL --proto '=https' --tlsv1.2 -o "$file.part" "$release/$asset" || fail "download $release/$asset"
    mv "$file.part" "$file"
  fi
  [[ $(sha256 "$file") == "$sum" ]] || {
    rm -f "$file"
    fail "$asset does not have the pinned sha256 $sum; removed it from the cache"
  }
  dir=$(mktemp -d "$tmp/dl.XXXXXX")
  tar -xzf "$file" --no-same-owner -C "$dir" "$bin" || fail "extract $bin from $asset"
  [[ -f $dir/$bin && ! -L $dir/$bin ]] || fail "$asset holds no regular file $bin"
  chmod 0755 "$dir/$bin"
  echo "$dir/$bin"
}

if [[ -n ${OPENSHELL_BIN:-} ]]; then
  cli_bin=$OPENSHELL_BIN
elif [[ -n $cli_asset ]]; then
  cli_bin=$(fetch "$cli_asset" "$cli_sum" openshell)
else
  fail "no pinned OpenShell CLI for $(uname -s)/$(uname -m); set OPENSHELL_BIN"
fi
if [[ -n ${OPENSHELL_GATEWAY_BIN:-} ]]; then
  gw_bin=$OPENSHELL_GATEWAY_BIN
elif [[ -n $gw_asset ]]; then
  gw_bin=$(fetch "$gw_asset" "$gw_sum" openshell-gateway)
else
  fail "no pinned OpenShell gateway for $(uname -s)/$(uname -m); set OPENSHELL_GATEWAY_BIN"
fi
for b in "$cli_bin" "$gw_bin"; do
  [[ $b == /* && -x $b ]] || fail "$b is not an executable absolute path"
done

# OpenShell keeps its state under HOME and the XDG dirs. Its own scratch
# home keeps it away from the real one.
oshome=$tmp/oshome
mkdir -p "$oshome/.config" "$oshome/.local/state"
os_env() { env HOME="$oshome" XDG_CONFIG_HOME="$oshome/.config" XDG_STATE_HOME="$oshome/.local/state" "$@"; }

# The launcher runs $ZENTRI_OPENSHELL. This wrapper points the CLI at the
# private gateway.
mkdir -p "$tmp/bin"
openshell=$tmp/bin/openshell
{
  echo '#!/bin/sh'
  printf 'export HOME=%q XDG_CONFIG_HOME=%q XDG_STATE_HOME=%q\n' "$oshome" "$oshome/.config" "$oshome/.local/state"
  printf 'export OPENSHELL_GATEWAY_ENDPOINT=%q\n' "http://$gateway_addr"
  printf 'exec %q "$@"\n' "$cli_bin"
} >"$openshell"
chmod 0755 "$openshell"
"$openshell" --version | grep -q ' 0\.1\.10' || fail "the OpenShell CLI is not v0.1.10: $("$openshell" --version 2>&1)"

# --- gateway -------------------------------------------------------------------

docker_host=$(docker context inspect -f '{{.Endpoints.docker.Host}}' 2>/dev/null || true)
case $docker_host in
unix://*) socket=${docker_host#unix://} ;;
*) fail "the Docker engine is at '$docker_host'; the OpenShell Docker driver needs a unix socket" ;;
esac
# The gateway is unauthenticated, so it listens on loopback only. A native
# Linux engine runs the supervisor on the host network, OpenShell's default,
# which reaches that loopback, and host.openshell.internal is the host's
# loopback. Docker Desktop's host network is its VM's, so there the
# supervisor runs on the bridge and reaches the host through
# host.docker.internal.
case $(docker info --format '{{.OperatingSystem}}') in
*'Docker Desktop'*) supervisor_network=bridge ;;
*) supervisor_network=host ;;
esac
echo "--- OpenShell gateway on $gateway_addr, supervisor on the $supervisor_network network"
gw=$tmp/gateway
mkdir -p "$gw"
os_env "$gw_bin" generate-certs --output-dir "$gw/tls" >"$gw/certs.log" 2>&1 || fail "generate the gateway keys: $(cat "$gw/certs.log")"
cat >"$gw/gateway.toml" <<EOF
[openshell]
version = 2

[openshell.gateway]
bind_address   = "$gateway_addr"
log_level      = "info"
compute_driver = "docker"
disable_tls    = true

[openshell.gateway.auth]
allow_unauthenticated_users = true

[openshell.gateway.gateway_jwt]
signing_key_path = "$gw/tls/jwt/signing.pem"
public_key_path  = "$gw/tls/jwt/public.pem"
kid_path         = "$gw/tls/jwt/kid"
gateway_id       = "$project"

[openshell.drivers.docker]
socket_path             = "$socket"
supervisor_network_mode = "$supervisor_network"
default_image           = "nvcr.io/nvidia/base/ubuntu:24.04"
sandbox_runtime_image   = "quay.io/ai-openshell/sandbox:0.1.10"
supervisor_image        = "quay.io/ai-openshell/supervisor:0.1.10"
image_pull_policy       = "if_not_present"
sandbox_label           = "$project"
app_armor_profile       = "Unconfined"
EOF
# A gateway already on the address would answer for ours, so the test
# refuses to start one there. curl exits 7 when nothing listens.
port_rc=0
curl -s -o /dev/null --max-time 2 "http://$gateway_addr/" || port_rc=$?
[[ $port_rc -eq 7 ]] || fail "something already listens on $gateway_addr; stop it or set E2E_OPENSHELL_GATEWAY_PORT"
# env, not os_env: env execs the gateway, so $! is the gateway itself and
# cleanup's kill reaches it. A function would run in a subshell, and the
# kill would leave the gateway running.
env HOME="$oshome" XDG_CONFIG_HOME="$oshome/.config" XDG_STATE_HOME="$oshome/.local/state" \
  OPENSHELL_DB_URL="sqlite:$gw/gateway.db?mode=rwc" "$gw_bin" --config "$gw/gateway.toml" >"$gw/gateway.log" 2>&1 &
gw_pid=$!
for _ in $(seq 1 60); do
  kill -0 "$gw_pid" 2>/dev/null || fail "the gateway exited"
  "$openshell" sandbox list >/dev/null 2>&1 && break
  sleep 1
done
"$openshell" sandbox list >/dev/null 2>&1 || fail "the gateway does not answer on $gateway_addr"
kill -0 "$gw_pid" 2>/dev/null || fail "the gateway exited"
export ZENTRI_OPENSHELL=$openshell

# --- stub image ----------------------------------------------------------------

echo "--- stub image"
stub_image=$("$root/bin/zentri" sandbox image stub)
scripts/build-sandbox-image.sh stub >"$tmp/image.log" 2>&1 || {
  tail -n 40 "$tmp/image.log" >&2
  fail "build $stub_image"
}

# --- coordinator, project, engineer --------------------------------------------

echo "--- compose up (offline: hash embedder, no LLM)"
"${compose[@]}" up --build --wait --wait-timeout 180 postgres server
for _ in $(seq 1 30); do curl -fsS "$base/readyz" >/dev/null 2>&1 && break; sleep 1; done
curl -fsS "$base/readyz" | grep -q '"status":"ready"' || fail "/readyz is not ready"
admin=$("${compose[@]}" logs --no-color server | grep -oE 'zt_a_[0-9A-Za-z]{43}' | head -n1 || true)
[[ -n $admin ]] || fail "the server did not print a bootstrap admin token"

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

expect 201 POST /v1/projects "$admin" '{"name":"demo"}' >/dev/null
git init -q "$tmp/origin"
printf 'package main\n' >"$tmp/origin/main.go"
git -C "$tmp/origin" add -A
git -C "$tmp/origin" -c user.name=e2e -c user.email=e2e@example.invalid commit -q -m init
mkdir -p "$tmp/ana"
git clone -q "$tmp/origin" "$tmp/ana/repo"
# The launcher hands this identity to the agent's commits.
git -C "$tmp/ana/repo" config user.name "Ana E2E"
git -C "$tmp/ana/repo" config user.email ana@example.invalid
user_id=$(expect 201 POST /v1/users "$admin" '{"handle":"ana","role":"engineer","display_name":"ana"}' | jq -r .id)
expect 201 POST "/v1/users/$user_id/invites" "$admin" | jq -r .code >"$tmp/ana/invite"

# as CMD... runs CMD as ana, from her clone, with her config, state and
# worktrees, without a TTY.
as() {
  (
    cd "$tmp/ana/repo"
    ZENTRI_CONFIG="$tmp/ana/config/zentri/config.json" \
      XDG_STATE_HOME="$tmp/ana/state" \
      ZENTRI_WORKTREE_ROOT="$tmp/ana/worktrees" \
      "$@" </dev/null
  )
}
mkdir -p "$tmp/out"
zt_as() {
  local name=$1 code=0
  shift
  as "$zt" "$@" >"$tmp/out/$name.out" 2>"$tmp/out/$name.err" || code=$?
  [[ $code == 0 ]] || fail "zt $1: exit $code: $(cat "$tmp/out/$name.out" "$tmp/out/$name.err")"
}
code=0
(
  cd "$tmp/ana/repo"
  ZENTRI_CONFIG="$tmp/ana/config/zentri/config.json" XDG_STATE_HOME="$tmp/ana/state" \
    "$zt" login --server "$base" --invite - --project demo <"$tmp/ana/invite"
) >"$tmp/out/login.out" 2>&1 || code=$?
[[ $code == 0 ]] || fail "zt login: exit $code: $(cat "$tmp/out/login.out")"
echo "project demo; ana logged in"

# --- session in a sandbox ----------------------------------------------------------

echo "--- zt start --launcher openshell --agent zentri-stub-agent"
zt_as start start "e2e: the stub agent writes stub.txt" --launcher openshell --agent zentri-stub-agent --json
sid=$(jq -r .session.id "$tmp/out/start.out")
[[ $sid =~ ^[0-9a-f-]{36}$ ]] || fail "zt start printed no session: $(cat "$tmp/out/start.out")"
rec=$tmp/ana/state/zentri/sessions/$sid.json
sandbox=$(jq -r .launcher.name "$rec")
workdir=$(jq -r .launcher.workdir "$rec")
worktree=$(jq -r .launcher.worktree "$rec")
branch=$(jq -r .launcher.branch "$rec")
[[ $sandbox == "zentri-${sid: -8}" && $(jq -r .launcher.launcher "$rec") == openshell ]] ||
  fail "the session record names no openshell sandbox: $(cat "$rec")"
token=$(cat "$tmp/ana/state/zentri/sessions/$sid.token")
echo "session ${sid: -8} runs in sandbox $sandbox, clone $workdir, branch $branch"

# in_sandbox CMD... runs CMD in the sandbox, as its agent user, without a TTY.
in_sandbox() { "$openshell" sandbox exec "$sandbox" --no-tty --no-login-shell -- "$@"; }

report=''
for _ in $(seq 1 120); do
  report=$(in_sandbox cat /tmp/zentri-stub/report 2>/dev/null || true)
  grep -qx 'committed=stub.txt' <<<"$report" && break
  sleep 1
done
grep -qx 'committed=stub.txt' <<<"$report" || fail "the stub agent did not commit stub.txt: $report"
grep -qx "pwd=$workdir" <<<"$report" || fail "the stub agent does not run in $workdir: $report"

echo "--- the session token"
out=$(in_sandbox sh -c 'id -u; stat -c "%a %u" /var/lib/zentri/session.token')
[[ $out == $'1000\n600 1000' ]] || fail "want uid 1000 and a 0600 token file of uid 1000, got: $out"
grep -qx 'token_in_env=no' <<<"$report" || fail "the agent has a token in its environment: $report"
# Every process the agent's user can read, the stub agent's among them,
# is checked for the token. Nothing prints the token.
# shellcheck disable=SC2016 # the sandbox's shell expands these
out=$(in_sandbox sh -c '
  f=/var/lib/zentri/session.token
  [ -s "$f" ] || { echo empty; exit 0; }
  n=0 hits=0
  for e in /proc/[0-9]*/environ; do
    [ -r "$e" ] || continue
    n=$((n + 1))
    if grep -qsF -f "$f" "$e"; then hits=$((hits + 1)); fi
  done
  echo "read=$n hits=$hits"')
[[ $out =~ ^read=[1-9][0-9]*\ hits=0$ ]] || fail "the token scan of the sandbox's environments says: $out"
echo "the token is a 0600 file of uid 1000 and in none of $(sed 's/^read=//; s/ .*//' <<<"$out") environments"

echo "--- the filesystem and the network"
# shellcheck disable=SC2016 # the sandbox's shell expands these
out=$(in_sandbox sh -c 'touch /etc/zentri-e2e 2>/dev/null; echo "etc=$?"; touch /sandbox/.zentri-e2e && rm /sandbox/.zentri-e2e; echo "sandbox=$?"')
[[ $out == $'etc=1\nsandbox=0' ]] || fail "want /etc read-only and /sandbox writable, got: $out"
# shellcheck disable=SC2016 # the sandbox's shell expands these
web=$(in_sandbox sh -c 'curl -fsS -m 10 -o /dev/null https://example.com/ 2>/dev/null; echo "$?"')
[[ $web =~ ^[1-9][0-9]*$ ]] || fail "curl reached https://example.com/ from the sandbox: exit $web"
# The coordinator is listed, but only for zentri, so curl cannot reach it.
coord=$(in_sandbox sh -c "curl -fsS -m 10 -o /dev/null http://host.openshell.internal:$ZENTRI_PORT/healthz 2>/dev/null; echo \"\$?\"")
[[ $coord =~ ^[1-9][0-9]*$ ]] || fail "curl reached the coordinator from the sandbox: exit $coord"
# zentri may reach the coordinator and nothing else. The invite is never
# sent: the connection is refused first.
# shellcheck disable=SC2016 # the sandbox's shell expands these
zweb=$(in_sandbox sh -c 'echo ztinv_e2e | ZENTRI_CONFIG=/tmp/zentri-e2e/config.json /usr/local/bin/zentri login --server https://example.com --invite - 2>&1; echo "exit=$?"')
echo "zentri login to example.com in the sandbox: $zweb" | sed 's/^/    | /'
[[ $zweb == *'redeem invite: '* && $zweb != *exit=0 ]] || fail "zentri reached https://example.com/ from the sandbox: $zweb"
echo "/etc is read-only; curl reaches neither example.com (exit $web) nor the coordinator (exit $coord); zentri cannot reach example.com"

echo "--- the heartbeat and the hook"
# The sandbox beats right away, after the coordinator made the session, so
# its last heartbeat is later than its creation.
# shellcheck disable=SC2016
later='def ts: capture("^(?<s>[0-9-]+T[0-9:]+)(?<f>\\.[0-9]+)?Z$") | (.s + "Z" | fromdateiso8601) + ("0" + (.f // "") | tonumber);
  (.last_heartbeat_at | ts) > (.created_at | ts)'
beat=''
for _ in $(seq 1 60); do
  s=$(expect 200 GET "/v1/sessions/$sid" "$token")
  if jq -e "$later" <<<"$s" >/dev/null; then
    beat=1
    break
  fi
  sleep 1
done
[[ -n $beat ]] || fail "no heartbeat from the sandbox reached the coordinator: $s"
jq -e '.status == "running"' <<<"$s" >/dev/null || fail "the session is not running: $s"
grep -qx 'hook=0' <<<"$report" || fail "the pre-edit hook failed in the sandbox: $report $(in_sandbox cat /tmp/zentri-stub/hook.err 2>&1 || true)"
expect 200 GET "/v1/sessions/$sid/claims" "$token" | jq -e '[.claims[].path] | index("stub.txt")' >/dev/null ||
  fail "the hook did not claim stub.txt: $(cat "$tmp/body")"
echo "the heartbeat reached the coordinator; the hook claimed stub.txt"

echo "--- zt upload"
printf 'uploaded by zt from the host\n' >"$tmp/finish"
zt_as upload upload "$tmp/finish" --session "$sid"
# The agent commits the upload and exits within a second, and once it has
# exited the sandbox takes no exec, so the report may be gone before it is
# read. Stop reading when the sandbox leaves Ready: the branch that comes home
# under zt done shows whether the agent saw the upload.
phase=''
for _ in $(seq 1 60); do
  report=$(in_sandbox cat /tmp/zentri-stub/report 2>/dev/null || true)
  grep -qx 'committed=finish.txt' <<<"$report" && break
  grep -qx 'finish=timeout' <<<"$report" && fail "the stub agent did not see the upload: $report"
  phase=$("$openshell" sandbox get "$sandbox" --output json | jq -r .phase)
  case $phase in Provisioning | Starting | Ready) sleep 1 ;; *) break ;; esac
done
# The agent then exits, and zentri sandbox run leaves the branch bundle.
for _ in $(seq 1 60); do
  phase=$("$openshell" sandbox get "$sandbox" --output json | jq -r .phase)
  case $phase in Provisioning | Starting | Ready) sleep 1 ;; *) break ;; esac
done
case $phase in Provisioning | Starting | Ready) fail "the sandbox is still $phase after the upload: $report" ;; esac
if grep -qx 'committed=finish.txt' <<<"$report"; then
  echo "the upload landed in $workdir/.zentri/uploads; the agent committed it and exited (sandbox $phase)"
else
  echo "the agent exited (sandbox $phase) before its report was read; zt done checks its commit"
fi

echo "--- zt done"
zt_as finish "done" "$sid"
grep -q "zt brought the branch home from sandbox $sandbox and deleted the sandbox." "$tmp/out/finish.out" ||
  fail "zt done: $(cat "$tmp/out/finish.out" "$tmp/out/finish.err")"
# OpenShell deletes a sandbox asynchronously: it may linger, deleting, for a
# moment after zt done returns.
gone=''
for _ in $(seq 1 60); do
  if ! "$openshell" sandbox get "$sandbox" >"$tmp/out/get.out" 2>&1; then
    gone=1
    break
  fi
  sleep 1
done
[[ -n $gone ]] || fail "sandbox $sandbox is still there 60s after zt done: $(cat "$tmp/out/get.out")"
grep -q 'not found' "$tmp/out/get.out" || fail "openshell sandbox get: $(cat "$tmp/out/get.out")"
sandbox=''
[[ $(git -C "$worktree" rev-parse --abbrev-ref HEAD) == "$branch" ]] || fail "the worktree is not on $branch"
[[ $(git -C "$worktree" log --format=%s -2) == $'stub: finish\nstub: write stub.txt' ]] ||
  fail "the branch did not come home: $(git -C "$worktree" log --format='%h %s' -3)"
[[ $(git -C "$worktree" log --format='%an <%ae>' -1) == 'Ana E2E <ana@example.invalid>' ]] ||
  fail "the agent's commit does not carry the host's git identity: $(git -C "$worktree" log --format='%an <%ae>' -1)"
cmp -s "$worktree/finish.txt" "$tmp/finish" || fail "finish.txt is not the uploaded file"
[[ -f $worktree/stub.txt && -z $(git -C "$worktree" status --porcelain) ]] ||
  fail "the worktree is not clean: $(git -C "$worktree" status --porcelain)"
[[ ! -e $tmp/ana/state/zentri/sessions/$sid.token ]] || fail "zt done left the session token file"
expect 401 GET "/v1/sessions/$sid" "$token" >/dev/null
echo "the branch came home with both commits; the sandbox is gone; the session token is revoked"

echo "PASS: e2e-openshell"
