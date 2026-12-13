#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
#
# M2 end-to-end test: intent dedup through the `zt` CLI.
# Needs `make build` first, and a local Docker engine with Compose v2, git,
# curl, jq and openssl. It needs neither tmux nor a model.
#
# The coordinator runs offline (the hash embedder, no LLM) in its own Compose
# project on its own ports. Two engineers, ana and ben, each get their own
# config, state and worktree directories. A fake tmux stands in for the
# local-dev launcher's tmux: it records every call and runs the agent
# command, which is a fake agent that reports what it was given. Everything
# is removed when the test ends.
set -euo pipefail

cd "$(dirname "$0")/.."
root=$PWD

project=zentri-e2e-m2
image=zentri-server:e2e
export ZENTRI_IMAGE=$image
export ZENTRI_PORT=${E2E_M2_PORT:-18082}
export POSTGRES_PORT=${E2E_M2_POSTGRES_PORT:-15434}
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
# The launcher picks switch-client inside tmux. The fake does not care, but
# keep the argv the same everywhere.
unset TMUX ZENTRI_PROJECT ZENTRI_AGENT ZENTRI_INVITE ZENTRI_CONFIG
# The run's tokens go in its throwaway config files, never in this machine's
# OS keychain (ADR-0016).
export ZENTRI_TOKEN_STORE=file

tmp=$(mktemp -d)
cleanup() {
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

# mode FILE prints the permission bits of FILE, on Linux and macOS.
mode() { stat -c %a "$1" 2>/dev/null || stat -f %Lp "$1"; }

# --- fakes -------------------------------------------------------------------

mkdir -p "$tmp/bin"
# A fake tmux. It logs each call, keeps one marker file per live session, and
# for new-session runs the agent argv in the background with the -e
# variables, the way tmux would. It never runs the heartbeat sidecar, which
# loops for the life of the session.
cat >"$tmp/bin/tmux" <<'EOF'
#!/bin/sh
set -eu
state=${FAKE_TMUX_STATE:?}
mkdir -p "$state/alive"
printf '%s\n' "$*" >>"$state/calls.log"
sub=$1
shift
name_of() { echo "$1" | sed 's/^=//; s/:$//'; }
case $sub in
new-session)
  name='' dir=''
  : >"$state/env"
  while [ $# -gt 0 ]; do
    case $1 in
    -d) shift ;;
    -s) name=$2; shift 2 ;;
    -c) dir=$2; shift 2 ;;
    -e) printf '%s\n' "$2" >>"$state/env"; shift 2 ;;
    --) shift; break ;;
    *) echo "fake tmux: unexpected new-session argument $1" >&2; exit 1 ;;
    esac
  done
  [ ! -e "$state/alive/$name" ] || { echo "duplicate session: $name" >&2; exit 1; }
  : >"$state/alive/$name"
  (
    cd "$dir"
    while IFS= read -r kv; do export "$kv"; done <"$state/env"
    exec "$@"
  ) >"$state/agent.out" 2>&1 </dev/null &
  ;;
new-window)
  [ "$1" = -d ] && [ "$2" = -t ] || { echo "fake tmux: unexpected new-window argv" >&2; exit 1; }
  [ -e "$state/alive/$(name_of "$3")" ]
  ;;
has-session | attach-session | switch-client)
  [ "$1" = -t ] && [ -e "$state/alive/$(name_of "$2")" ]
  ;;
kill-session)
  [ "$1" = -t ] && rm "$state/alive/$(name_of "$2")"
  ;;
*)
  echo "fake tmux: unknown command $sub" >&2
  exit 1
  ;;
esac
EOF
# A fake agent. It reports where it runs and what it was given, and proves the
# session token in the token file works, without putting it in argv.
cat >"$tmp/bin/fake-agent" <<'EOF'
#!/bin/sh
echo "pwd=$PWD"
echo "session=$ZENTRI_SESSION_ID"
echo "intent=$ZENTRI_INTENT_ID"
if env | grep -qE 'zt_[usairb]_|ztinv_'; then echo "token_in_env=yes"; else echo "token_in_env=no"; fi
hdr=$(mktemp)
printf 'Authorization: Bearer %s\n' "$(cat "$ZENTRI_SESSION_TOKEN_FILE")" >"$hdr"
code=$(curl -s -o /dev/null -w '%{http_code}' -X POST -H @"$hdr" "$ZENTRI_SERVER/v1/sessions/$ZENTRI_SESSION_ID/heartbeat")
rm -f "$hdr"
echo "heartbeat=$code"
EOF
chmod 0755 "$tmp/bin/tmux" "$tmp/bin/fake-agent"

# as USER CMD... runs CMD as one engineer, with that engineer's config, state,
# worktrees and fake tmux, from that engineer's clone, without a TTY.
as() {
  local user=$1
  shift
  (
    cd "$tmp/$user/repo"
    ZENTRI_CONFIG="$tmp/$user/config/zentri/config.json" \
      XDG_STATE_HOME="$tmp/$user/state" \
      ZENTRI_WORKTREE_ROOT="$tmp/$user/worktrees" \
      ZENTRI_TMUX="$tmp/bin/tmux" \
      FAKE_TMUX_STATE="$tmp/$user/tmux" \
      "$@" </dev/null
  )
}

# zt_as USER NAME ARGS... runs zt as USER and saves its stdout, stderr and exit
# code in $tmp/out/NAME.{out,err,code}. It never fails by itself.
mkdir -p "$tmp/out"
zt_as() {
  local user=$1 name=$2 code=0
  shift 2
  as "$user" "$zt" "$@" >"$tmp/out/$name.out" 2>"$tmp/out/$name.err" || code=$?
  echo "$code" >"$tmp/out/$name.code"
}
out() { cat "$tmp/out/$1.out" "$tmp/out/$1.err"; }
# show prints what a person would see from a zt run, indented.
show() { out "$1" | sed 's/^/    | /'; }
code() { cat "$tmp/out/$1.code"; }
want_code() {
  [[ $(code "$2") == "$1" ]] || fail "$2: exit $(code "$2"), want $1: $(out "$2")"
}

echo "--- compose up (offline: hash embedder, no LLM)"
"${compose[@]}" up --build --wait --wait-timeout 180 postgres server
for _ in $(seq 1 30); do curl -fsS "$base/readyz" >/dev/null 2>&1 && break; sleep 1; done
curl -fsS "$base/readyz" | grep -q '"status":"ready"' || fail "/readyz is not ready"

log=$("${compose[@]}" logs --no-color server)
grep '"msg":"embedder ready"' <<<"$log" | grep -q '"embedding_model":"hash-v1"' || fail "the server did not start the hash embedder"
grep -q 'near-identical wording only' <<<"$log" || fail "the server did not warn about the hash embedder"
grep '"msg":"listening"' <<<"$log" | grep -q '"llm":false' || fail "the server runs an LLM extractor"
grep -q '"msg":"raw prompts are not stored"' <<<"$log" || fail "the server stores raw prompts without a data key"
echo "embedder hash-v1, no LLM, no data key; the server warns that hash misses paraphrases"

admin=$(grep -oE 'zt_a_[0-9A-Za-z]{43}' <<<"$log" | head -n1 || true)
[[ -n $admin ]] || fail "the server did not print a bootstrap admin token"

echo "--- project, engineers, clones"
project_id=$(expect 201 POST /v1/projects "$admin" '{"name":"demo"}' | jq -r .id)
# The 5 s dedup window blocks run_anyway and fork for a copy registered moments
# earlier. Turn it off, so the same-user step below sees all four choices
# however fast this script runs. Integration tests cover the window.
expect 200 PUT "/v1/projects/$project_id/intent-thresholds" "$admin" '{"dedup_window_ms":0}' |
  jq -e '.effective.dedup_window_ms == 0 and .embedding_model == "hash-v1"' >/dev/null ||
  fail "could not turn the dedup window off"

git init -q "$tmp/origin"
git -C "$tmp/origin" -c user.name=e2e -c user.email=e2e@example.invalid commit -q --allow-empty -m init
for user in ana ben; do
  mkdir -p "$tmp/$user"
  git clone -q "$tmp/origin" "$tmp/$user/repo"
  user_id=$(expect 201 POST /v1/users "$admin" "{\"handle\":\"$user\",\"role\":\"engineer\",\"display_name\":\"$user\"}" | jq -r .id)
  expect 201 POST "/v1/users/$user_id/invites" "$admin" | jq -r .code >"$tmp/$user/invite"
done
echo "project demo, engineers ana and ben, one clone each"

echo "--- zt login"
for user in ana ben; do
  # The invite comes from stdin, so it never sits in argv or shell history.
  code=0
  (
    cd "$tmp/$user/repo"
    ZENTRI_CONFIG="$tmp/$user/config/zentri/config.json" XDG_STATE_HOME="$tmp/$user/state" \
      "$zt" login --server "$base" --invite - --project demo <"$tmp/$user/invite"
  ) >"$tmp/out/login-$user.out" 2>"$tmp/out/login-$user.err" || code=$?
  [[ $code == 0 ]] || fail "zt login as $user: exit $code: $(out "login-$user")"
  grep -q "$user" "$tmp/out/login-$user.out" || fail "zt login did not name $user: $(out "login-$user")"
  cfg="$tmp/$user/config/zentri/config.json"
  [[ $(mode "$cfg") == 600 ]] || fail "$cfg has mode $(mode "$cfg"), want 600"
  [[ $(mode "$(dirname "$cfg")") == 700 ]] || fail "$(dirname "$cfg") has mode $(mode "$(dirname "$cfg")"), want 700"
  zt_as "$user" "relogin-$user" ls --json
  want_code 0 "relogin-$user"
  # ZENTRI_TOKEN_STORE=file: the token is in the config file, and status says so.
  jq -e '.token_store == "file" and (.token | startswith("zt_u_"))' "$cfg" >/dev/null || fail "$cfg does not hold the token"
  zt_as "$user" "status-$user" status
  want_code 0 "status-$user"
  grep -qF "Token in $cfg (mode 0600)." "$tmp/out/status-$user.out" || fail "zt status does not say where the token is: $(out "status-$user")"
done
# 192.0.2.1 is TEST-NET-1: nothing answers there, so only the refusal passes.
if refused=$(cd "$tmp/ana/repo" && ZENTRI_CONFIG="$tmp/ana/plain-http.json" "$zt" login --server "http://192.0.2.1:8080" --invite - <<<"not-an-invite" 2>&1); then
  fail "zt login accepted plain http to a non-loopback host: $refused"
fi
grep -qiE 'https|loopback' <<<"$refused" || fail "zt login to plain http failed for another reason: $refused"
[[ ! -e $tmp/ana/plain-http.json ]] || fail "zt login wrote a config for a refused server"
echo "both logged in; token in a 0600 config in a 0700 directory, as zt status says; plain http off loopback refused"

task="ENG-101: add CSV export to the reports page"

echo "--- ana starts $task"
zt_as ana start-ana start "$task" --agent "$tmp/bin/fake-agent"
want_code 0 start-ana
grep -qi 'insecure' "$tmp/out/start-ana.err" || fail "zt start did not warn that local-dev is insecure: $(out start-ana)"
for _ in $(seq 1 50); do grep -q '^heartbeat=' "$tmp/ana/tmux/agent.out" 2>/dev/null && break; sleep 0.2; done
agent=$(cat "$tmp/ana/tmux/agent.out" 2>/dev/null || true)
grep -qx 'heartbeat=200' <<<"$agent" || fail "the agent could not heartbeat with its token file: $agent"
grep -qx 'token_in_env=no' <<<"$agent" || fail "a token reached the agent's environment: $agent"
grep -q "^pwd=$tmp/ana/worktrees/" <<<"$agent" || grep -q "^pwd=/private$tmp/ana/worktrees/" <<<"$agent" ||
  fail "the agent did not run in a worktree: $agent"
calls=$(cat "$tmp/ana/tmux/calls.log")
grep -q '^new-session ' <<<"$calls" || fail "no tmux session: $calls"
grep '^new-window ' <<<"$calls" | grep -Eq -- "-- [^ ]*/bin/(zt|zentri) heartbeat --session " || fail "no heartbeat sidecar: $calls"
ana_session=$(sed -n 's/^session=//p' <<<"$agent")
ana_intent=$(sed -n 's/^intent=//p' <<<"$agent")
token_file=$(grep '^ZENTRI_SESSION_TOKEN_FILE=' "$tmp/ana/tmux/env" | cut -d= -f2-)
[[ -f $token_file && $(mode "$token_file") == 600 ]] || fail "the session token file is missing or not 0600: $token_file"
intent=$(expect 200 GET "/v1/intents/$ana_intent" "$admin")
jq -e --arg s "$ana_session" '.status == "active" and .class == "new" and .ticket_ref == "ENG-101" and .session_id == $s' <<<"$intent" >/dev/null ||
  fail "ana's intent: $intent"
session=$(expect 200 GET "/v1/sessions/$ana_session" "$admin")
jq -e '.status == "running"' <<<"$session" >/dev/null || fail "ana's session is not running: $session"
show start-ana
echo "class new; agent runs in a worktree with only a 0600 token file; session running; heartbeat sidecar set up"

echo "--- ben starts the same ticket"
zt_as ben dup-ben start "$task"
want_code 2 dup-ben
for word in active_duplicate ana join_as_watcher escalate --resolution; do
  grep -q -- "$word" <<<"$(out dup-ben)" || fail "ben's duplicate does not mention $word: $(out dup-ben)"
done
if grep -q 'Choose' <<<"$(out dup-ben)"; then fail "zt start prompted with stdin from /dev/null: $(out dup-ben)"; fi
show dup-ben
echo "without a TTY or a flag, zt start does not prompt, stops with exit 2, and offers join_as_watcher (default) or escalate"

zt_as ben watch-ben start "$task" --yes
want_code 0 watch-ben
show watch-ben
grep -q 'ana' "$tmp/out/watch-ben.out" || fail "ben's output does not say whose work he watches: $(out watch-ben)"
[[ ! -e $tmp/ben/tmux/calls.log ]] || fail "joining as watcher launched an agent: $(cat "$tmp/ben/tmux/calls.log")"
zt_as ben ls-ben ls --json
want_code 0 ls-ben
jq -e --arg a "$ana_intent" '[.intents[] | select(.user_handle == "ben")] |
    length == 1 and .[0].status == "watching" and .[0].class == "active_duplicate" and
    .[0].resolution == "join_as_watcher" and .[0].matched_intent_id == $a' "$tmp/out/ls-ben.out" >/dev/null ||
  fail "zt ls --json as ben: $(out ls-ben)"
zt_as ana status-ana status --json
want_code 0 status-ana
jq -e '[.notices[] | select(.kind == "intent_watcher")] | length == 1' "$tmp/out/status-ana.out" >/dev/null ||
  fail "ana has no intent_watcher notice: $(out status-ana)"
echo "--yes joins as watcher, launches nothing, and ana is told ben is watching"

echo "--- ana starts it again"
zt_as ana dup-ana start "$task"
want_code 2 dup-ana
for word in active_duplicate merge queue run_anyway fork; do
  grep -qw -- "$word" <<<"$(out dup-ana)" || fail "ana's own duplicate does not offer $word: $(out dup-ana)"
done
if grep -qw join_as_watcher <<<"$(out dup-ana)"; then fail "ana's own duplicate offers join_as_watcher"; fi
if grep -q 'Choose' <<<"$(out dup-ana)"; then fail "zt start prompted with stdin from /dev/null: $(out dup-ana)"; fi
show dup-ana
zt_as ana dup-ana-yes start "$task" --yes
want_code 2 dup-ana-yes
zt_as ana merge-ana start "$task" --resolution merge
want_code 0 merge-ana
[[ $(grep -c '^new-session ' "$tmp/ana/tmux/calls.log") == 1 ]] || fail "merge launched another agent"
echo "a same-user duplicate offers merge, queue, run_anyway and fork, has no default for --yes, and merge launches nothing"

echo "--- zt attach, zt done"
zt_as ana attach-ana attach
want_code 0 attach-ana
grep -q "^attach-session -t =" "$tmp/ana/tmux/calls.log" || fail "zt attach did not attach: $(cat "$tmp/ana/tmux/calls.log")"
ana_wt=$(sed -n 's/^pwd=//p' <<<"$agent")
printf 'notes\n' >"$ana_wt/left over.txt"
zt_as ana done-dirty "done"
want_code 3 done-dirty
show done-dirty
grep -qx '  ?? left over.txt' "$tmp/out/done-dirty.err" || fail "zt done did not list the untracked file: $(out done-dirty)"
if grep -q '^kill-session ' "$tmp/ana/tmux/calls.log"; then fail "zt done stopped tmux though it refused"; fi
[[ -f $token_file ]] || fail "zt done deleted the session token though it refused"
rm "$ana_wt/left over.txt"
echo "done refuses with exit 3, and changes nothing, while the worktree holds an untracked file"
zt_as ana done-ana "done"
want_code 0 done-ana
show done-ana
grep -q 'zt pushed nothing' "$tmp/out/done-ana.out" || fail "zt done does not say that it pushed nothing: $(out done-ana)"
grep -q '^kill-session -t =' "$tmp/ana/tmux/calls.log" || fail "zt done did not stop the tmux session"
[[ ! -e $token_file ]] || fail "zt done left the session token file"
ls -d "$tmp/ana/worktrees"/*/* >/dev/null 2>&1 || fail "zt done removed the worktree"
intent=$(expect 200 GET "/v1/intents/$ana_intent" "$admin")
jq -e '.status == "done" and .ended_at != null and .session_id == null' <<<"$intent" >/dev/null || fail "ana's intent after done: $intent"
session=$(expect 200 GET "/v1/sessions/$ana_session" "$admin")
jq -e '.status == "done"' <<<"$session" >/dev/null || fail "ana's session after done: $session"
echo "done ends the session and the intent, stops tmux, keeps the worktree, and pushes nothing without --push"

echo "--- ben starts it once more"
zt_as ben again-ben start "$task"
want_code 2 again-ben
for word in already_done run_anyway escalate; do
  grep -qw -- "$word" <<<"$(out again-ben)" || fail "the finished ticket does not mention $word: $(out again-ben)"
done
echo "finished work is already_done"

echo "--- offline"
list=$(expect 200 GET "/v1/projects/$project_id/intents" "$admin")
jq -e '(.intents | length) == 3 and all(.intents[];
    .extractor == "heuristic" and .embedding_model == "hash-v1" and .degraded_steps == [] and .raw_prompt_stored == false)' <<<"$list" >/dev/null ||
  fail "intents are not all heuristic, hash-v1, undegraded, and unsealed: $list"
echo "every intent: heuristic extractor, hash-v1 vector, no degraded step, no stored raw prompt"

echo "--- no token leaks"
leaks=$(grep -rslE 'zt_[usairb]_[0-9A-Za-z]{20,}|ztinv_' "$tmp/out" "$tmp/ana/tmux" "$tmp/ben/tmux" || true)
[[ -z $leaks ]] || fail "a token reached zt output or the tmux argv: $leaks"
[[ $("${compose[@]}" logs --no-color server | grep -cE 'zt_[usairb]_[0-9A-Za-z]{43}') == 1 ]] ||
  fail "the server log holds a token besides the bootstrap line"
echo "no token in any zt output, tmux argv, tmux environment, or server log line"

echo "PASS: e2e-m2"
