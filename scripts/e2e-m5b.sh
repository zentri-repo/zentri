#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
#
# M5 slice B end-to-end test: the Slack bot of ADR-0010 and the model router
# of ADR-0011. Needs `make build` first (the Go binaries and the bot's dist/),
# Node 22.19 or later, and a local Docker engine with Compose v2, git, curl,
# jq and openssl. It runs offline: the hash embedder, no LLM, and a fake Slack
# from integrations/slack-bot/src/fake. The real bot runs on the host in HTTP
# mode between the fake Slack and the coordinator, with its own integration
# token. Each Slack request is signed by the fake sender with a secret made
# for this run. The local-dev launcher runs with a fake tmux and a fake
# claude, as in e2e-m5.
#
# 1. lea (lead) and ben (engineer) mint link codes with zt slack link, and an
#    admin mints pam's (requester), as for someone with no CLI. Each types
#    /zentri link <code>. A forged signature and a stale timestamp are
#    refused, and the code they carried still works. A used code links nobody.
# 2. ben starts ENG-601. pam asks for the same work from Slack, sees that it
#    duplicates work in progress, and chooses to watch it. The outbox tells ben
#    in Slack that she watches it. Her new request is queued. A Slack user
#    with no link is refused. ben, an engineer, cannot start pam's queued
#    work, and lea, a lead, starts it with zt start --queued.
# 3. ben's agent asks him a question. The bot posts it to ben with an Answer
#    button, ben answers in the modal, and the agent reads his answer. A
#    stranger and pam, whose role is below the question's floor, cannot.
# 4. ben's agent proposes a high-risk decision. The fake Slack fails the
#    first post to lea with a 503, and the outbox retries it. A stranger, ben
#    and pam cannot approve it from Slack. lea approves it, and a replay of
#    her click is refused before it reaches the coordinator.
# 5. lea turns on the model router. ben starts two tasks on an API key: the
#    typo fix gets the cheap model and the redesign the frontier one. A task
#    on a subscription gets no model. zt stats counts all three.
# 6. ben unlinks with zt slack unlink, and the bot no longer acts for him.
# 7. The first sweep, a minute after the coordinator starts, deletes a
#    delivery queued 31 days ago and keeps one queued 29 days ago.
#
# Everything is removed at the end.
set -euo pipefail

cd "$(dirname "$0")/.."
root=$PWD

project=zentri-e2e-m5b
image=zentri-server:e2e
export ZENTRI_IMAGE=$image
export ZENTRI_PORT=${E2E_M5B_PORT:-18086}
export POSTGRES_PORT=${E2E_M5B_POSTGRES_PORT:-15438}
bot_port=${E2E_M5B_BOT_PORT:-18087}
POSTGRES_PASSWORD=$(openssl rand -hex 24)
ZENTRI_APP_DB_PASSWORD=$(openssl rand -hex 24)
export POSTGRES_PASSWORD ZENTRI_APP_DB_PASSWORD
# Offline mode, whatever deploy/.env says: no embedding service and no LLM.
export ZENTRI_EMBEDDER=hash ZENTRI_EMBED_BASE_URL='' ZENTRI_EMBED_MODEL='' ZENTRI_LLM_BASE_URL='' ZENTRI_LLM_MODEL='' ZENTRI_DATA_KEY_FILE=''
# A failed Slack delivery waits 1s, then 2s, so the retry happens in the test.
export ZENTRI_SLACK_RETRY_BASE=1s
compose=(docker compose -p "$project" -f deploy/docker-compose.yml)
base="http://127.0.0.1:${ZENTRI_PORT}"
zt="$root/bin/zt"
bot_dir="$root/integrations/slack-bot"
send_js="$bot_dir/dist/fake/send.js"
[[ -x $zt ]] || {
  echo "FAIL: $zt is missing; run make build first" >&2
  exit 1
}
[[ -f $bot_dir/dist/main.js && -f $send_js && -f $bot_dir/dist/fake/serve.js ]] || {
  echo "FAIL: the Slack bot is not built; run make build first" >&2
  exit 1
}
node -e 'const [a, b] = process.versions.node.split(".").map(Number); process.exit(a > 22 || (a === 22 && b >= 19) ? 0 : 1)' 2>/dev/null || {
  echo "FAIL: the Slack bot needs Node 22.19 or later" >&2
  exit 1
}
unset TMUX ZENTRI_PROJECT ZENTRI_AGENT ZENTRI_INVITE ZENTRI_CONFIG ZENTRI_SESSION_TOKEN ZENTRI_CREDENTIAL GIT_CONFIG_COUNT
# The run's tokens go in its throwaway config files, never in this machine's
# OS keychain (ADR-0016).
export ZENTRI_TOKEN_STORE=file

tmp=$(mktemp -d)
fake_pid='' bot_pid=''
cleanup() {
  for pid in "$bot_pid" "$fake_pid"; do
    if [[ -n $pid ]]; then
      kill "$pid" 2>/dev/null || true
      wait "$pid" 2>/dev/null || true
    fi
  done
  "${compose[@]}" down -v --remove-orphans >/dev/null 2>&1 || true
  rm -rf "$tmp"
}
trap cleanup EXIT

fail() {
  echo "FAIL: $*" >&2
  # Tokens in the server log are redacted, except the one bootstrap line.
  "${compose[@]}" logs --no-color server 2>&1 | sed -E 's/zt_([usairb])_[0-9A-Za-z]{43}/zt_\1_[REDACTED]/g' | tail -n 60 >&2 || true
  if [[ -f $tmp/slack/bot.log ]]; then
    echo "--- the bot's log" >&2
    tail -n 40 "$tmp/slack/bot.log" >&2
  fi
  exit 1
}

export GIT_CONFIG_GLOBAL="$tmp/gitconfig" GIT_CONFIG_NOSYSTEM=1
git config --global user.name e2e
git config --global user.email e2e@example.invalid
git config --global init.defaultBranch main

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

# sql QUERY runs QUERY as the database owner and prints the rows.
sql() {
  # shellcheck disable=SC2016 # the container's shell expands its own variables
  printf '%s\n' "$1" | "${compose[@]}" exec -T postgres sh -c 'psql -U "$POSTGRES_USER" -d "$POSTGRES_DB" -v ON_ERROR_STOP=1 -tAq'
}

uuid_re='^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$'
code_re='ZL-[0-9A-HJKMNP-TV-Z]{4}-[0-9A-HJKMNP-TV-Z]{4}-[0-9A-HJKMNP-TV-Z]{4}'

# --- fakes -------------------------------------------------------------------

mkdir -p "$tmp/bin" "$tmp/out" "$tmp/slack"
chmod 0700 "$tmp/slack"
# The fake tmux from e2e-m5: it records each call, keeps a marker file per
# live session, and runs the agent argv with the -e variables.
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
# A fake Claude Code: it answers --version the way 2.1.332 does and records
# its argv, where the router's --model shows.
cat >"$tmp/bin/claude" <<'EOF'
#!/bin/sh
if [ "${1:-}" = --version ]; then
  echo "2.1.332 (Claude Code)"
  exit 0
fi
printf '%s\n' "$@" >"${FAKE_TMUX_STATE:?}/claude.argv"
EOF
chmod 0755 "$tmp/bin/tmux" "$tmp/bin/claude"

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
zt_as() {
  local user=$1 name=$2 code=0
  shift 2
  as "$user" "$zt" "$@" >"$tmp/out/$name.out" 2>"$tmp/out/$name.err" || code=$?
  echo "$code" >"$tmp/out/$name.code"
}
out() { cat "$tmp/out/$1.out" "$tmp/out/$1.err"; }
code() { cat "$tmp/out/$1.code"; }
want_code() {
  [[ $(code "$2") == "$1" ]] || fail "$2: exit $(code "$2"), want $1: $(out "$2")"
}
want_out() {
  grep -qF -- "$2" <<<"$(out "$1")" || fail "$1 does not say $2: $(out "$1")"
}
agent_env() { sed -n "s/^$2=//p" "$tmp/$1/tmux/env"; }

# start USER NAME TASK [FLAGS...] starts a session with the fake agent and
# waits for its argv.
start() {
  local user=$1 name=$2 task=$3
  shift 3
  rm -f "$tmp/$user/tmux/claude.argv"
  zt_as "$user" "$name" start "$task" --agent "$tmp/bin/claude" "$@"
  want_code 0 "$name"
  for _ in $(seq 1 50); do [[ -s $tmp/$user/tmux/claude.argv ]] && break; sleep 0.2; done
  [[ -s $tmp/$user/tmux/claude.argv ]] || fail "$user's agent did not start: $(out "$name")"
}
# model_of USER prints the --model value of USER's last agent, or nothing.
model_of() { grep -A1 -x -- --model "$tmp/$1/tmux/claude.argv" | sed -n 2p; }

# --- Slack helpers --------------------------------------------------------------

team=T0FAKE0000
pam_slack=U0PAM00001 lea_slack=U0LEA00001 ben_slack=U0BEN00001 stranger_slack=U0STRANGER

# slack USER KIND ARGS... signs one request from USER in the fake workspace,
# sends it to the bot, and prints one JSON line per response:
# {status, body, response_url}.
slack() {
  local user=$1 kind=$2
  shift 2
  node "$send_js" "$kind" --bot "$bot_url" --secret-file "$tmp/slack/signing-secret" \
    --team "$team" --user "$user" --slack "$fake" "$@"
}
status_of() { jq -r .status <<<"$1"; }
# calls prints what the fake Slack recorded.
calls() { curl -fsS "$fake/_calls" || fail "the fake Slack does not answer"; }
# await WHAT FILTER waits up to 20 s for FILTER, a jq filter over the
# recorded calls, to print something other than null or [], and prints it.
await() {
  local what=$1 filter=$2 got
  for _ in $(seq 1 100); do
    got=$(calls | jq -c "$filter") || fail "jq: $filter"
    if [[ -n $got && $got != null && $got != '[]' ]]; then
      printf '%s\n' "$got"
      return 0
    fi
    sleep 0.2
  done
  fail "the fake Slack never saw $what: $(calls | jq -c '[.calls[] | {method, id: .args.response_id, channel: .args.channel}]')"
}
# reply_to RESPONSE waits for the bot's post to RESPONSE's response_url and
# prints the last one.
reply_to() {
  local id
  id=$(jq -r '.response_url | split("/") | last' <<<"$1")
  await "a reply to $id" "[.calls[] | select(.method == \"response_url\" and .args.response_id == \"$id\") | .args] | last"
}
# outcomes ACTION prints the outcomes the bot logged for ACTION, in order.
outcomes() {
  jq -Rr --arg a "$1" 'fromjson? | select(.event == "slack_action" and .action == $a) | .outcome' "$tmp/slack/bot.log" | paste -sd, -
}
# rejected prints why the bot refused each unverified request, in order.
rejected() {
  jq -Rr 'fromjson? | select(.event == "slack_request_rejected") | .reason' "$tmp/slack/bot.log" | paste -sd, -
}
# wait_outcomes ACTION WANT waits for the bot to have logged WANT for ACTION.
wait_outcomes() {
  for _ in $(seq 1 100); do
    [[ $(outcomes "$1") == "$2" ]] && return 0
    sleep 0.2
  done
  fail "the bot logged $1 outcomes $(outcomes "$1"), want $2"
}

# --- coordinator, project, people ---------------------------------------------

echo "--- compose up (offline: hash embedder, no LLM; Slack retries start at 1s)"
"${compose[@]}" up --build --wait --wait-timeout 180 postgres server
for _ in $(seq 1 30); do curl -fsS "$base/readyz" >/dev/null 2>&1 && break; sleep 1; done
curl -fsS "$base/readyz" | grep -q '"status":"ready"' || fail "/readyz is not ready"
admin=$("${compose[@]}" logs --no-color server | grep -oE 'zt_a_[0-9A-Za-z]{43}' | head -n1 || true)
[[ -n $admin ]] || fail "the server did not print a bootstrap admin token"

expect 201 POST /v1/projects "$admin" '{"name":"demo"}' >/dev/null

# Two finished deliveries for scenario 7, queued 31 and 29 days ago.
sql "INSERT INTO slack_deliveries (id, org_id, user_id, slack_team_id, slack_user_id, kind, text, payload,
       status, attempts, next_attempt_at, created_at, delivered_at)
     SELECT gen_random_uuid(), u.org_id, u.id, 'T0FAKE0000', 'U0AGED0001', 'e2e_retention', d || ' days old', '{}',
       'delivered', 1, now() - make_interval(days => d), now() - make_interval(days => d), now() - make_interval(days => d)
     FROM (SELECT org_id, id FROM users WHERE role = 'admin' ORDER BY created_at LIMIT 1) AS u, (VALUES (31), (29)) AS ages (d)" >/dev/null
[[ $(sql "SELECT count(*) FROM slack_deliveries WHERE kind = 'e2e_retention'") == 2 ]] || fail "the aged deliveries were not inserted"

git init -q "$tmp/origin"
printf '# app\n\nInstal it with make.\n' >"$tmp/origin/README.md"
git -C "$tmp/origin" add -A
git -C "$tmp/origin" commit -q -m init
# new_user HANDLE ROLE creates a person and prints their ID.
new_user() { expect 201 POST /v1/users "$admin" "{\"handle\":\"$1\",\"role\":\"$2\",\"display_name\":\"$1\"}" | jq -r .id; }
lea_id=$(new_user lea lead)
ben_id=$(new_user ben engineer)
pam_id=$(new_user pam requester)
# pam has no CLI. lea and ben log in.
for person in "lea:$lea_id" "ben:$ben_id"; do
  user=${person%%:*}
  mkdir -p "$tmp/$user"
  git clone -q "$tmp/origin" "$tmp/$user/repo"
  expect 201 POST "/v1/users/${person#*:}/invites" "$admin" | jq -r .code >"$tmp/$user/invite"
  code=0
  (
    cd "$tmp/$user/repo"
    ZENTRI_CONFIG="$tmp/$user/config/zentri/config.json" XDG_STATE_HOME="$tmp/$user/state" \
      "$zt" login --server "$base" --invite - --project demo <"$tmp/$user/invite"
  ) >"$tmp/out/login-$user.out" 2>"$tmp/out/login-$user.err" || code=$?
  [[ $code == 0 ]] || fail "zt login as $user: exit $code: $(out "login-$user")"
done
echo "project demo; lea (lead) and ben (engineer) logged in; pam (requester) has no CLI"

echo "--- the bot, between a fake Slack and the coordinator"
# The bot's credential: an integration token that can only act as a linked
# Slack user (ADR-0010). Every secret is made for this run and kept in 0600
# files, never in an argv or a variable the bot inherits.
umask 077
expect 201 POST /v1/integration-tokens "$admin" '{"label":"slack-bot","scope":"slack:act-as-verified-user"}' |
  jq -r .token >"$tmp/slack/zentri-token"
: >"$tmp/body"
openssl rand -hex 32 >"$tmp/slack/signing-secret"
printf 'xoxb-e2e-%s\n' "$(openssl rand -hex 24)" >"$tmp/slack/bot-token"
umask 022
[[ $(cat "$tmp/slack/zentri-token") =~ ^zt_i_[0-9A-Za-z]{43}$ ]] || fail "the bot's integration token has an unexpected shape"
node "$bot_dir/dist/fake/serve.js" --port 0 >"$tmp/slack/fake.out" 2>&1 &
fake_pid=$!
for _ in $(seq 1 50); do [[ -s $tmp/slack/fake.out ]] && break; sleep 0.1; done
fake=$(jq -r .url "$tmp/slack/fake.out" 2>/dev/null) || fail "the fake Slack did not start: $(cat "$tmp/slack/fake.out")"
bot_url="http://127.0.0.1:$bot_port/slack/events"
# No SLACK_MODE: HTTP mode is the default.
env -i PATH="$PATH" HOME="$HOME" NODE_ENV=production \
  PORT="$bot_port" \
  SLACK_SIGNING_SECRET_FILE="$tmp/slack/signing-secret" \
  SLACK_BOT_TOKEN_FILE="$tmp/slack/bot-token" \
  SLACK_TEAM_ID="$team" SLACK_BOT_ID=B0FAKEBOT0 SLACK_BOT_USER_ID=U0FAKEBOT0 \
  SLACK_API_URL="$fake/api/" \
  ZENTRI_URL="$base" ZENTRI_TOKEN_FILE="$tmp/slack/zentri-token" \
  POLL_INTERVAL_MS=200 \
  node "$bot_dir/dist/main.js" >"$tmp/slack/bot.log" 2>&1 &
bot_pid=$!
for _ in $(seq 1 50); do grep -q '"event":"started"' "$tmp/slack/bot.log" 2>/dev/null && break; sleep 0.2; done
grep -q '"event":"started"' "$tmp/slack/bot.log" || fail "the bot did not start"
grep '"event":"started"' "$tmp/slack/bot.log" | jq -e '.mode == "http"' >/dev/null || fail "the bot did not start in HTTP mode by default"
unsigned=$(curl -sS -o /dev/null -w '%{http_code}' -X POST --data 'payload={}' "$bot_url")
[[ $unsigned == 401 ]] || fail "the bot answered an unsigned request with $unsigned"
echo "the bot runs in HTTP mode, the default, with a slack:act-as-verified-user token and refuses an unsigned request as malformed"

# --- 1. linking ---------------------------------------------------------------

echo "--- 1. lea and ben mint link codes; an admin mints pam's"
zt_as lea link-lea slack link
want_code 0 link-lea
want_out link-lea "/zentri link"
lea_code=$(grep -oE "$code_re" "$tmp/out/link-lea.out" | head -n1 || true)
[[ -n $lea_code ]] || fail "zt slack link printed no code: $(out link-lea)"
zt_as ben link-ben slack link
want_code 0 link-ben
ben_code=$(grep -oE "$code_re" "$tmp/out/link-ben.out" | head -n1 || true)
[[ -n $ben_code ]] || fail "zt slack link printed no code: $(out link-ben)"
pam_code=$(expect 201 POST "/v1/users/$pam_id/slack-link-code" "$admin" | jq -r .code)
: >"$tmp/body"
[[ $pam_code =~ ^$code_re$ ]] || fail "the admin's code for pam has an unexpected shape"

echo "--- 1. a forged signature and a stale timestamp are refused"
res=$(slack "$lea_slack" command --text "link $lea_code" --forge)
[[ $(status_of "$res") == 401 ]] || fail "a forged signature: $res"
res=$(slack "$lea_slack" command --text "link $lea_code" --skew=-400)
[[ $(status_of "$res") == 401 ]] || fail "a stale timestamp: $res"
[[ $(rejected) == "malformed,bad_signature,stale" ]] || fail "the bot's rejections: $(rejected)"
zt_as lea status-lea slack status
want_out status-lea "Not linked to Slack"
echo "the forged and the stale request got 401 and reached nobody; lea is still not linked"

echo "--- 1. each person types /zentri link <code>"
for person in "lea:$lea_slack:$lea_code:lead" "ben:$ben_slack:$ben_code:engineer" "pam:$pam_slack:$pam_code:requester"; do
  IFS=: read -r user slack_id link_code role <<<"$person"
  res=$(slack "$slack_id" command --text "link $link_code")
  [[ $(status_of "$res") == 200 ]] || fail "$user's link: $res"
  reply=$(reply_to "$res")
  jq -e --arg want "Linked. You are @$user ($role) in Zentri." '.text == $want and .response_type == "ephemeral"' <<<"$reply" >/dev/null ||
    fail "$user's link reply: $reply"
done
zt_as lea status-lea slack status
want_out status-lea "Linked to Slack user $lea_slack in workspace $team"
res=$(slack "$stranger_slack" command --text "link $lea_code")
reply=$(reply_to "$res")
jq -e '.text | contains("That link code is not valid")' <<<"$reply" >/dev/null || fail "a used code: $reply"
[[ $(sql "SELECT string_agg(u.handle || '=' || l.slack_user_id, ',' ORDER BY u.handle) FROM slack_links l JOIN users u ON u.id = l.user_id") == \
  "ben=$ben_slack,lea=$lea_slack,pam=$pam_slack" ]] || fail "the links: $(sql 'SELECT user_id, slack_user_id FROM slack_links')"
echo "lea, ben and pam are linked; the code the forged request carried still worked; a used code links nobody"

# --- 2. pam asks for work from Slack -----------------------------------------

task="ENG-601: add CSV export to the reports page"
echo "--- 2. ben starts $task"
start ben start-ben "$task"
ben_session=$(agent_env ben ZENTRI_SESSION_ID)
ben_token=$(cat "$(agent_env ben ZENTRI_SESSION_TOKEN_FILE)")
ben_intent=$(sql "SELECT intent_id FROM sessions WHERE id = '$ben_session'")

echo "--- 2. pam asks for the same work from Slack"
res=$(slack "$pam_slack" command --text "request demo $task")
[[ $(status_of "$res") == 200 ]] || fail "pam's request: $res"
jq -e '.body | fromjson | .text | contains("Checking demo")' <<<"$res" >/dev/null || fail "pam's request ack: $res"
choices=$(reply_to "$res")
jq -e '.text + ([.blocks[]? | .. | strings] | join(" ")) | contains("duplicates work in progress")' <<<"$choices" >/dev/null ||
  fail "pam was not told the work is a duplicate: $choices"
offered=$(jq -c '[.. | objects | select(.action_id? | strings | startswith("zentri_resolve:")) | .action_id] | sort' <<<"$choices")
[[ $offered == '["zentri_resolve:escalate","zentri_resolve:join_as_watcher"]' ]] || fail "pam's choices: $offered"
[[ $(sql "SELECT count(*) FROM intents i JOIN users u ON u.id = i.user_id WHERE u.handle = 'pam'") == 0 ]] ||
  fail "the check registered an intent before pam chose"
key=$(jq -r '.. | objects | select(.action_id? == "zentri_resolve:join_as_watcher") | .value' <<<"$choices")
# The key is base64url and may start with a dash, which parseArgs takes for
# an option unless it is joined with =.
res=$(slack "$pam_slack" action --action-id zentri_resolve:join_as_watcher --value="$key")
[[ $(status_of "$res") == 200 ]] || fail "pam's choice: $res"
reply=$(reply_to "$res")
jq -e '.replace_original == true and (.text | contains("You are watching the matching work"))' <<<"$reply" >/dev/null ||
  fail "pam's choice reply: $reply"
row=$(sql "SELECT i.status || ',' || i.class || ',' || i.resolution || ',' || i.matched_intent_id FROM intents i JOIN users u ON u.id = i.user_id WHERE u.handle = 'pam'")
[[ $row == "watching,active_duplicate,join_as_watcher,$ben_intent" ]] || fail "pam's intent: $row"
pam_intent=$(sql "SELECT i.id FROM intents i JOIN users u ON u.id = i.user_id WHERE u.handle = 'pam'")
watched=$(await "the watcher notice in ben's DM" "[.calls[] | select(.method == \"chat.postMessage\" and .args.channel == \"$ben_slack\")] | last")
jq -e --arg mine "Your intent $ben_intent" --arg theirs "Their request $pam_intent" '
  ([.args.blocks[] | select(.text.type? == "mrkdwn") | .text.text] == ["*Someone is watching your work*"])
  and ([.args.blocks[] | .text? | select(.type? == "plain_text") | .text] | any(startswith("@pam joined your intent as a watcher")))
  and ([.args.blocks[] | select(.type == "context") | .elements[].text] == [$mine, $theirs])' <<<"$watched" >/dev/null ||
  fail "the watcher notice to ben: $watched"
echo "pam saw that it duplicates ben's work in progress, was offered watch or escalate, and now watches it; ben was told in Slack"

echo "--- 2. pam asks for new work; a Slack user with no link asks too"
res=$(slack "$pam_slack" command --text "request demo Add a dark mode toggle to the settings page")
reply=$(reply_to "$res")
jq -e '.text | contains("Your request is queued in *demo*")' <<<"$reply" >/dev/null || fail "pam's new request: $reply"
[[ $(sql "SELECT status || ',' || class FROM intents WHERE normalized_text ILIKE '%dark mode%'") == "queued,new" ]] ||
  fail "pam's new intent: $(sql "SELECT status, class FROM intents WHERE normalized_text ILIKE '%dark mode%'")"
res=$(slack "$stranger_slack" command --text "request demo Add a dark mode toggle to the settings page")
reply_to "$res" >/dev/null
wait_outcomes request "choices_shown,registered:queued,not_linked"
[[ $(sql "SELECT count(*) FROM intents") == 3 ]] || fail "the stranger's request registered an intent"
echo "work asked for from Slack waits in the queue; the unlinked user was refused"

echo "--- 2. ben and lea try to start the work pam asked for"
dark_intent=$(sql "SELECT id FROM intents WHERE normalized_text ILIKE '%dark mode%'")
zt_as ben start-dark-ben start --queued "$dark_intent" --agent "$tmp/bin/claude"
[[ $(code start-dark-ben) != 0 ]] || fail "ben, an engineer, started pam's queued intent: $(out start-dark-ben)"
want_out start-dark-ben "coordinator answered 403 forbidden"
[[ $(sql "SELECT status FROM intents WHERE id = '$dark_intent'") == queued ]] || fail "ben's refused start changed pam's intent"
start lea start-dark "" --queued "$dark_intent"
row=$(sql "SELECT i.status || ',' || u.handle FROM intents i JOIN sessions s ON s.intent_id = i.id JOIN users u ON u.id = s.user_id WHERE i.id = '$dark_intent'")
[[ $row == "active,lea" ]] || fail "lea's start of pam's intent: $row"
grep -qi "dark mode" "$tmp/lea/tmux/claude.argv" || fail "lea's agent did not get pam's task: $(cat "$tmp/lea/tmux/claude.argv")"
echo "an engineer cannot start another person's queued work; lea, a lead, started it, and her agent got pam's task"

# --- 3. ben answers his agent's question from Slack ---------------------------

question="Should the CSV export stream rows or build the whole file in memory?"
echo "--- 3. ben's agent asks: $question"
asked=$(expect 201 POST "/v1/sessions/$ben_session/questions" "$ben_token" "$(jq -cn --arg q "$question" '{kind: "technical", text: $q,
  options: ["Stream rows", "Build it in memory"], blocking: true, context: "Some reports have a million rows."}')")
jq -e '.status == "pending" and .question.recipient.handle == "ben"' <<<"$asked" >/dev/null || fail "the ask: $asked"
question_id=$(jq -r .question.id <<<"$asked")
[[ $question_id =~ $uuid_re ]] || fail "the question ID is not a UUID: $asked"
post=$(await "the question in ben's DM" "[.calls[] | select(.method == \"chat.postMessage\" and .args.channel == \"$ben_slack\" and (.args.blocks | tostring | contains(\"zentri_answer\")))] | last")
jq -e --arg q "$question_id" '.authorized and ([.. | objects | select(.action_id? == "zentri_answer") | .value] == [$q])' <<<"$post" >/dev/null ||
  fail "the question post: $post"
delivered=$(sql "SELECT status || ',' || attempts FROM slack_deliveries WHERE kind = 'question_asked' AND slack_user_id = '$ben_slack'")
for _ in $(seq 1 25); do
  [[ $delivered == delivered,1 ]] && break
  sleep 0.2
  delivered=$(sql "SELECT status || ',' || attempts FROM slack_deliveries WHERE kind = 'question_asked' AND slack_user_id = '$ben_slack'")
done
[[ $delivered == delivered,1 ]] || fail "ben's question delivery: $delivered"

echo "--- 3. ben clicks Answer, and a stranger and pam try to answer it"
res=$(slack "$ben_slack" action --action-id zentri_answer --value "$question_id" --channel D0BEN00001 --ts 1700000000.000200)
[[ $(status_of "$res") == 200 ]] || fail "ben's Answer click: $res"
view=$(await "the answer modal" '[.calls[] | select(.method == "views.open")] | last')
metadata=$(jq -r .args.view.private_metadata <<<"$view")
jq -e --arg q "$question_id" '.question_id == $q and .channel == "D0BEN00001"' <<<"$metadata" >/dev/null || fail "the modal's metadata: $metadata"
res=$(slack "$stranger_slack" view --metadata "$metadata" --value "Build it in memory")
jq -e '.status == 200 and (.body | fromjson | .response_action == "errors" and (.errors.answer | contains("not linked")))' <<<"$res" >/dev/null ||
  fail "the stranger's answer: $res"
res=$(slack "$pam_slack" view --metadata "$metadata" --value "Build it in memory")
jq -e '.status == 200 and (.body | fromjson | .response_action == "errors")' <<<"$res" >/dev/null || fail "pam's answer: $res"
expect 200 GET "/v1/questions/$question_id" "$ben_token" | jq -e '.status == "open"' >/dev/null ||
  fail "a refused answer closed the question: $(cat "$tmp/body")"

echo "--- 3. ben answers in the modal"
res=$(slack "$ben_slack" view --metadata "$metadata" --value "Stream rows")
jq -e '.status == 200 and (.body == "" or (.body | fromjson | .response_action != "errors"))' <<<"$res" >/dev/null || fail "ben's answer: $res"
await "the answered question" '[.calls[] | select(.method == "chat.update" and .args.channel == "D0BEN00001" and .args.ts == "1700000000.000200")] | last' >/dev/null
read_back=$(expect 200 GET "/v1/questions/$question_id" "$ben_token")
jq -e '.status == "answered" and .answer.source == "human" and .answer.text == "Stream rows" and .answer.answered_by.handle == "ben"' \
  <<<"$read_back" >/dev/null || fail "the agent's read of the answer: $read_back"
wait_outcomes answer "not_linked,refused:forbidden,ok"
echo "the outbox posted the question to ben; he answered in the modal; the stranger and pam were refused; the agent reads \"Stream rows\""

# --- 4. a high-risk decision, a failed post, and who may approve ---------------

echo "--- 4. the fake Slack will fail the next chat.postMessage with a 503"
for _ in $(seq 1 50); do
  [[ $(sql "SELECT count(*) FROM slack_deliveries WHERE status = 'pending'") == 0 ]] && break
  sleep 0.2
done
[[ $(sql "SELECT count(*) FROM slack_deliveries WHERE status = 'pending'") == 0 ]] || fail "deliveries are still pending"
curl -fsS -X POST -H 'Content-Type: application/json' --data '{"method":"chat.postMessage","count":1,"status":503,"error":"service_unavailable"}' \
  "$fake/_fail" >/dev/null || fail "the fake Slack refused the failure"

echo "--- 4. ben's agent proposes a decision as low risk"
proposed=$(expect 201 POST "/v1/sessions/$ben_session/decisions" "$ben_token" "$(jq -cn '{
  title: "Store each invoice amount with its ISO 4217 currency code",
  context: "Customers in the EU and the US read the CSV export.",
  decision: "Add a currency column to the invoices table in a schema migration, and write it in the CSV export.",
  consequences: "Every amount names its currency. Old rows get EUR.", risk: "low"}')")
jq -e '.decision.status == "proposed" and .decision.risk == "high"' <<<"$proposed" >/dev/null || fail "the proposal: $proposed"
decision_id=$(jq -r .decision.id <<<"$proposed")
[[ $decision_id =~ $uuid_re ]] || fail "the decision ID is not a UUID: $proposed"
lea_posts=$(await "two posts to lea" "[.calls[] | select(.method == \"chat.postMessage\" and .args.channel == \"$lea_slack\")] | if length >= 2 then . else null end")
jq -e --arg d "$decision_id" 'length == 2 and all(.[]; [.. | objects | select(.action_id? == "zentri_approve") | .value] == [$d])' <<<"$lea_posts" >/dev/null ||
  fail "the decision posts to lea: $lea_posts"
for _ in $(seq 1 25); do
  row=$(sql "SELECT status || ',' || attempts || ',' || last_error_type || ',' || (delivered_at - created_at >= interval '1 second') FROM slack_deliveries WHERE kind = 'decision_pending' AND slack_user_id = '$lea_slack'")
  [[ $row == delivered,* ]] && break
  sleep 0.2
done
[[ $row == "delivered,2,slack_unavailable,true" ]] || fail "lea's delivery: $row"
retries=$(jq -Rr 'fromjson? | select(.event == "delivery" and .kind == "decision_pending") | .outcome + ":" + (.error_type // "")' "$tmp/slack/bot.log" | paste -sd, -)
[[ $retries == "retry:slack_unavailable,delivered:" ]] || fail "the bot's delivery log: $retries"
metrics=$(expect 200 GET /metrics "$admin")
grep -qx 'zentri_slack_deliveries_total{outcome="retried"} 1' <<<"$metrics" || fail "the retried counter: $(grep zentri_slack_deliveries <<<"$metrics")"
grep -qx 'zentri_slack_deliveries_total{outcome="delivered"} 3' <<<"$metrics" || fail "the delivered counter: $(grep zentri_slack_deliveries <<<"$metrics")"
echo "the coordinator raised it to high; the first post to lea got a 503, and the outbox delivered it on attempt 2, a second or more later"

echo "--- 4. a stranger, ben and pam try to review it from Slack"
for try in "$stranger_slack:zentri_approve" "$ben_slack:zentri_approve" "$pam_slack:zentri_reject"; do
  res=$(slack "${try%%:*}" action --action-id "${try#*:}" --value "$decision_id")
  [[ $(status_of "$res") == 200 ]] || fail "a refused review: $res"
  reply=$(reply_to "$res")
  jq -e '.response_type == "ephemeral" and .replace_original == false' <<<"$reply" >/dev/null || fail "a refused review's reply: $reply"
done
wait_outcomes approve "not_linked,refused:forbidden"
wait_outcomes reject "refused:forbidden"
expect 200 GET "/v1/decisions/$decision_id" "$admin" | jq -e '.status == "proposed"' >/dev/null || fail "a refused review decided: $(cat "$tmp/body")"

echo "--- 4. lea approves it, and her click is replayed"
res=$(slack "$lea_slack" action --action-id zentri_approve --value "$decision_id" --replay)
[[ $(jq -sc '[.[].status]' <<<"$res") == "[200,401]" ]] || fail "lea's approval and its replay: $res"
reply=$(reply_to "$(head -n1 <<<"$res")")
jq -e '.replace_original == true' <<<"$reply" >/dev/null || fail "lea's approval reply: $reply"
wait_outcomes approve "not_linked,refused:forbidden,ok"
[[ $(rejected) == "malformed,bad_signature,stale,replayed" ]] || fail "the bot's rejections: $(rejected)"
decided=$(expect 200 GET "/v1/decisions/$decision_id" "$admin")
jq -e '.status == "accepted"' <<<"$decided" >/dev/null || fail "lea's approval: $decided"
[[ $(sql "SELECT count(*) || ',' || string_agg(u.handle, ',') FROM decision_reviews r JOIN users u ON u.id = r.reviewer_id WHERE r.decision_id = '$decision_id'") == "1,lea" ]] ||
  fail "the reviews: $(sql "SELECT * FROM decision_reviews WHERE decision_id = '$decision_id'")"
res=$(slack "$lea_slack" action --action-id zentri_approve --value "$decision_id")
reply=$(reply_to "$res")
jq -e '.text | contains("already reviewed")' <<<"$reply" >/dev/null || fail "a second review: $reply"
trail=$(sql "SELECT string_agg(action || ' by ' || actor_kind, ', ' ORDER BY seq) FROM audit_log WHERE target_kind = 'decision' AND target_id = '$decision_id'")
[[ $trail == "decision.propose by session, decision.review by user" ]] || fail "the decision's audit trail: $trail"
bot_token_id=$(sql "SELECT id FROM tokens WHERE kind = 'integration' AND label = 'slack-bot' AND scopes = ARRAY['slack:act-as-verified-user']")
[[ $bot_token_id =~ $uuid_re ]] || fail "the bot's integration token is not on record with its one scope: $bot_token_id"
"${compose[@]}" logs --no-color server | grep -F '"via":"slack"' | grep -F "\"token_id\":\"$bot_token_id\"" |
  grep -qF '"route":"/v1/decisions/{decision_id}/review"' ||
  fail "the server log does not say the review came through Slack on the bot's token"
echo "the stranger, ben (engineer) and pam (requester) were refused; lea approved; the replay got 401; a second review is refused"

# --- 5. the model router ------------------------------------------------------

echo "--- 5. lea turns on the router"
jq -n '{enabled: true, models: {claude: {cheap: "claude-haiku-4-5", frontier: "claude-opus-4-1"}}}' >"$tmp/router.json"
zt_as ben router-ben router set --file "$tmp/router.json"
[[ $(code router-ben) != 0 ]] || fail "an engineer set the router: $(out router-ben)"
want_out router-ben "only a lead of demo may set its router"
zt_as lea router-lea router set --file "$tmp/router.json"
want_code 0 router-lea

cheap_task="Fix the typo in README.md"
frontier_task="Redesign the session token refresh to remove the race between concurrent refreshes"
echo "--- 5. ben starts on an API key: $cheap_task"
start ben start-cheap "$cheap_task" --credential api-key
[[ $(model_of ben) == claude-haiku-4-5 ]] || fail "the typo fix ran on '$(model_of ben)': $(cat "$tmp/ben/tmux/claude.argv")"
echo "--- 5. ben starts on an API key: $frontier_task"
start ben start-frontier "$frontier_task" --credential api-key
[[ $(model_of ben) == claude-opus-4-1 ]] || fail "the redesign ran on '$(model_of ben)': $(cat "$tmp/ben/tmux/claude.argv")"
echo "--- 5. ben starts on his subscription: Write unit tests for the date parser"
start ben start-subscription "Write unit tests for the date parser"
[[ -z $(model_of ben) ]] || fail "a subscription session got --model $(model_of ben)"
routes=$(sql "SELECT string_agg(coalesce(model, '-') || ':' || auth || ':' || coalesce(skipped, '-'), ',' ORDER BY created_at) FROM session_routes")
[[ $routes == "claude-haiku-4-5:api_key:-,claude-opus-4-1:api_key:-,-:subscription:subscription" ]] || fail "the routes: $routes"
rules=$(sql "SELECT string_agg(tier || ' by ' || rule || ' (' || classifier || ')', ', ' ORDER BY created_at) FROM session_routes")
zt_as lea stats-lea stats --json
want_code 0 stats-lea
jq -e '.routing == {cheap: 1, frontier: 1, skipped: 1}' "$tmp/out/stats-lea.out" >/dev/null || fail "zt stats: $(out stats-lea)"
echo "an engineer cannot set the router; the typo fix got claude-haiku-4-5, the redesign claude-opus-4-1, and the subscription none: $rules"

# --- 6. unlink ----------------------------------------------------------------

echo "--- 6. ben unlinks"
zt_as ben unlink-ben slack unlink
want_code 0 unlink-ben
want_out unlink-ben "Unlinked your Slack account."
res=$(slack "$ben_slack" command --text "request demo Add a dark mode toggle to the settings page")
reply_to "$res" >/dev/null
wait_outcomes request "choices_shown,registered:queued,not_linked,not_linked"
echo "after zt slack unlink the bot no longer acts for ben"

# --- no secret leaks ----------------------------------------------------------

echo "--- 7. the sweep prunes deliveries queued more than 30 days ago"
for _ in $(seq 1 90); do
  [[ $(sql "SELECT count(*) FROM slack_deliveries WHERE kind = 'e2e_retention' AND text = '31 days old'") == 0 ]] && break
  sleep 1
done
aged=$(sql "SELECT string_agg(text, ',') FROM slack_deliveries WHERE kind = 'e2e_retention'")
[[ $aged == "29 days old" ]] || fail "the aged deliveries after the sweep: $aged"
metrics=$(expect 200 GET /metrics "$admin")
grep -qx 'zentri_slack_deliveries_pruned_total 1' <<<"$metrics" || fail "the pruned counter: $(grep zentri_slack_deliveries_pruned <<<"$metrics")"
prunes=$("${compose[@]}" logs --no-color server | grep -F '"msg":"slack: prune deliveries"' || true)
if ! grep -qF '"pruned":1' <<<"$prunes" || grep -qF '"error"' <<<"$prunes"; then
  fail "the server log of the prune: $prunes"
fi
echo "the coordinator, as zentri_app, deleted the 31-day-old delivery through prune_slack_deliveries and kept the 29-day-old one"

echo "--- no secret leaks"
bot_token=$(cat "$tmp/slack/bot-token") signing_secret=$(cat "$tmp/slack/signing-secret") zentri_token=$(cat "$tmp/slack/zentri-token")
for secret in "$bot_token" "$signing_secret" "$zentri_token" "$admin" "$ben_token" "$lea_code" "$ben_code" "$pam_code"; do
  if grep -qF -- "$secret" "$tmp/slack/bot.log"; then fail "a secret reached the bot's log"; fi
  if "${compose[@]}" logs --no-color server | grep -v 'zt_a_' | grep -qF -- "$secret"; then fail "a secret reached the server's log"; fi
  leaks=$(grep -rslF -- "$secret" "$tmp/out" || true)
  # zt slack link prints each code once, to the person who asked for it.
  if [[ $secret == "$lea_code" || $secret == "$ben_code" ]]; then
    leaks=$(grep -vE '/link-(lea|ben)\.out$' <<<"$leaks" || true)
  fi
  [[ -z $leaks ]] || fail "a secret reached the CLI's output: $leaks"
done
if calls | grep -qF -- "$bot_token"; then fail "the bot token reached a Slack call's arguments"; fi
calls | jq -e '[.calls[] | select(.method != "response_url") | .authorized] | all' >/dev/null || fail "the bot called Slack without its token"
[[ $("${compose[@]}" logs --no-color server | grep -cE 'zt_[usairb]_[0-9A-Za-z]{43}') == 1 ]] ||
  fail "the server log holds a token besides the bootstrap line"
echo "no token, signing secret or link code in the bot's log, the server's log, or the CLI's output beyond zt slack link"

echo "PASS: e2e-m5b"
