#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
#
# M5 end-to-end test: the questions, decisions and approvals of ADR-0009,
# through the kit's MCP server, the real CLI, and the merge check endpoint.
# Needs `make build` first, and a local Docker engine with Compose v2, git,
# curl, jq, openssl and python3. Like e2e-m4 it uses the local-dev launcher
# with a fake tmux and a fake claude, and the test plays each agent through
# the MCP server its kit names. It runs offline, with the hash embedder and
# no LLM, so the template phrases every question.
#
# 1. ana, a lead, starts a session. Her agent asks a product question over
#    MCP and gets a pending handle at once. ana answers it with zt questions
#    answer, and the agent's next check reads her answer.
# 2. ben, an engineer, starts a session. His agent asks the same question in
#    other words and gets ana's answer from reuse, with nobody asked. His
#    agent finds ana's runbook in the knowledge base. ana sets a 2 KiB
#    context budget; his agent searches until it is told the budget is
#    spent, and zt status names what went into his session.
# 3. ana's agent proposes a decision as low risk. The coordinator raises it
#    to high, and the merge check fails her branch. Her session token, ana as
#    the proposer, and ben as an engineer cannot approve it. lea, a lead,
#    approves it with zt decisions approve, and the branch passes. Both steps
#    are in the audit chain, and the coordinator's role cannot rewrite or
#    delete the rows.
# 4. ana's agent leaves work uncommitted. zt done refuses with exit 3, lists
#    the files, and changes nothing. After a commit, zt done ends the session.
#
# Everything is removed at the end.
set -euo pipefail

cd "$(dirname "$0")/.."
root=$PWD

project=zentri-e2e-m5
image=zentri-server:e2e
export ZENTRI_IMAGE=$image
export ZENTRI_PORT=${E2E_M5_PORT:-18085}
export POSTGRES_PORT=${E2E_M5_POSTGRES_PORT:-15437}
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
command -v python3 >/dev/null || {
  echo "FAIL: python3 times the MCP calls; install it" >&2
  exit 1
}
unset TMUX ZENTRI_PROJECT ZENTRI_AGENT ZENTRI_INVITE ZENTRI_CONFIG ZENTRI_SESSION_TOKEN GIT_CONFIG_COUNT
# The run's tokens go in its throwaway config files, never in this machine's
# OS keychain (ADR-0016).
export ZENTRI_TOKEN_STORE=file

tmp=$(mktemp -d)
shim_pid=''
cleanup() {
  if [[ -n $shim_pid ]]; then
    kill "$shim_pid" 2>/dev/null || true
    wait "$shim_pid" 2>/dev/null || true
  fi
  "${compose[@]}" down -v --remove-orphans >/dev/null 2>&1 || true
  rm -rf "$tmp"
}
trap cleanup EXIT

fail() {
  echo "FAIL: $*" >&2
  # Tokens in the server log are redacted, except the one bootstrap line.
  "${compose[@]}" logs --no-color server 2>&1 | sed -E 's/zt_([usairb])_[0-9A-Za-z]{43}/zt_\1_[REDACTED]/g' | tail -n 80 >&2 || true
  exit 1
}

# Git reads only this file, so the owner's settings, such as commit signing,
# do not change what the test does.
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

# psql_as USER PASSWORD SQL runs SQL as USER over TCP and prints what psql said.
psql_as() {
  local user=$1 password=$2 query=$3
  "${compose[@]}" exec -T -e PGPASSWORD="$password" postgres \
    psql -h 127.0.0.1 -U "$user" -d zentri -v ON_ERROR_STOP=1 -tAc "$query" 2>&1
}

now_ms() { python3 -I -c 'import time; print(int(time.time() * 1000))'; }

uuid_re='^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$'

# --- fakes -------------------------------------------------------------------

mkdir -p "$tmp/bin" "$tmp/out"
# The fake tmux from e2e-m3. It logs each call, keeps one marker file per live
# session, and for new-session runs the agent argv in the background with the
# -e variables. It never runs the heartbeat sidecar.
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
# A fake Claude Code. It answers --version the way 2.1.332 does, so the
# launcher's version gate passes, and otherwise records its argv and exits.
# The test plays the agent with the kit the launcher wrote.
cat >"$tmp/bin/claude" <<'EOF'
#!/bin/sh
if [ "${1:-}" = --version ]; then
  echo "2.1.332 (Claude Code)"
  exit 0
fi
printf '%s\n' "$@" >"${FAKE_TMUX_STATE:?}/claude.argv"
EOF
chmod 0755 "$tmp/bin/tmux" "$tmp/bin/claude"

# as USER CMD... runs CMD as one person, from that person's clone, with that
# person's config, state, worktrees and fake tmux, without a TTY.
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

# in_agent USER CMD... runs CMD the way the agent's own processes run: in the
# session's worktree, with the environment the launcher gave the agent.
in_agent() {
  local user=$1
  shift
  (
    while IFS= read -r kv; do export "${kv?}"; done <"$tmp/$user/tmux/env"
    cd "${ZENTRI_WORKTREE:?}"
    export FAKE_TMUX_STATE="$tmp/$user/tmux"
    "$@"
  )
}

# worktree USER prints the session's worktree; agent_env USER KEY prints one
# variable the launcher gave the agent.
worktree() { sed -n 's/^ZENTRI_WORKTREE=//p' "$tmp/$1/tmux/env"; }
agent_env() { sed -n "s/^$2=//p" "$tmp/$1/tmux/env"; }

# --- MCP over the kit's stdio server, as in e2e-m3 -------------------------------

# shim_start USER starts the MCP server named in USER's kit .mcp.json, with
# only PATH, HOME and the environment the kit passes, behind two fifos.
shim_start() {
  local user=$1 kit envs=() cmd args=()
  kit="$(worktree "$user")/.zentri/claude-code/.mcp.json"
  [[ -f $kit ]] || fail "$user's kit has no .mcp.json"
  cmd=$(jq -r '.mcpServers.zentri.command' "$kit")
  while IFS= read -r a; do args+=("$a"); done < <(jq -r '.mcpServers.zentri.args // [] | .[]' "$kit")
  while IFS=$'\t' read -r k v; do
    if [[ $v =~ ^\$\{([A-Za-z_][A-Za-z0-9_]*)\}$ ]]; then
      v=$(in_agent "$user" printenv "${BASH_REMATCH[1]}" || true)
    fi
    envs+=("$k=$v")
  done < <(jq -r '.mcpServers.zentri.env // {} | to_entries[] | "\(.key)\t\(.value)"' "$kit")
  mkfifo "$tmp/mcp.in" "$tmp/mcp.out"
  (cd "$(worktree "$user")" && exec env -i PATH="$PATH" HOME="$HOME" ${envs[@]+"${envs[@]}"} "$cmd" ${args[@]+"${args[@]}"}) \
    <"$tmp/mcp.in" >"$tmp/mcp.out" 2>"$tmp/out/shim-$user.err" &
  shim_pid=$!
  exec 3>"$tmp/mcp.in" 4<"$tmp/mcp.out"
}

shim_stop() {
  exec 3>&- 4<&-
  wait "$shim_pid" 2>/dev/null || true
  shim_pid=''
  rm -f "$tmp/mcp.in" "$tmp/mcp.out"
}

# rpc ID METHOD PARAMS sends one JSON-RPC request and prints its response.
# Lines for other IDs, such as notifications, are skipped.
rpc() {
  local id=$1 method=$2 params=$3 line
  jq -cn --argjson id "$id" --arg m "$method" --argjson p "$params" '{jsonrpc: "2.0", id: $id, method: $m, params: $p}' >&3
  while IFS= read -r -t 20 line <&4; do
    if jq -e --argjson id "$id" '.id == $id' <<<"$line" >/dev/null 2>&1; then
      printf '%s\n' "$line"
      return 0
    fi
  done
  fail "no response to $method from the shim: $(cat "$tmp/out/shim-"*.err 2>/dev/null)"
}
notify() { jq -cn --arg m "$1" '{jsonrpc: "2.0", method: $m}' >&3; }

# call ID TOOL ARGS calls one tool and prints the result. A tool error is a
# result too; ok ID TOOL ARGS also fails on one.
call() {
  local res
  res=$(rpc "$1" tools/call "$(jq -cn --arg n "$2" --argjson a "$3" '{name: $n, arguments: $a}')")
  jq -e '.result' <<<"$res" >/dev/null || fail "tools/call $2: $res"
  jq -c .result <<<"$res"
}
ok() {
  local res
  res=$(call "$@")
  jq -e '.isError != true' <<<"$res" >/dev/null || fail "$2 failed: $res"
  printf '%s\n' "$res"
}

# mcp_open USER starts USER's shim and initializes it.
mcp_open() {
  shim_start "$1"
  rpc 1 initialize '{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"e2e","version":"0"}}' >/dev/null
  notify notifications/initialized
}
# result_json RESULT prints the JSON object a tool returned as its text.
result_json() { jq -c '.content[0].text | fromjson' <<<"$1"; }
# kinds SESSION TOKEN prints the kinds of the session's unacked notices.
kinds() { expect 200 GET "/v1/sessions/$1/notices?unacked=true" "$2" | jq -c '[.notices[].kind]'; }

# --- coordinator, project, people ---------------------------------------------

echo "--- compose up (offline: hash embedder, no LLM)"
"${compose[@]}" up --build --wait --wait-timeout 180 postgres server
for _ in $(seq 1 30); do curl -fsS "$base/readyz" >/dev/null 2>&1 && break; sleep 1; done
curl -fsS "$base/readyz" | grep -q '"status":"ready"' || fail "/readyz is not ready"
admin=$("${compose[@]}" logs --no-color server | grep -oE 'zt_a_[0-9A-Za-z]{43}' | head -n1 || true)
[[ -n $admin ]] || fail "the server did not print a bootstrap admin token"

project_id=$(expect 201 POST /v1/projects "$admin" '{"name":"demo"}' | jq -r .id)
check_token=$(expect 201 POST /v1/integration-tokens "$admin" '{"label":"e2e-merge-check","scope":"checks:read"}' | jq -r .token)
[[ $check_token =~ ^zt_i_[0-9A-Za-z]{43}$ ]] || fail "the integration token has an unexpected shape"

git init -q "$tmp/origin"
mkdir -p "$tmp/origin/billing"
printf 'package billing\n\n// Export writes invoices as CSV.\nfunc Export() {}\n' >"$tmp/origin/billing/export.go"
printf '# app\n' >"$tmp/origin/README.md"
git -C "$tmp/origin" add -A
git -C "$tmp/origin" commit -q -m init
for person in ana:lead ben:engineer lea:lead; do
  user=${person%%:*} role=${person#*:}
  mkdir -p "$tmp/$user"
  git clone -q "$tmp/origin" "$tmp/$user/repo"
  user_id=$(expect 201 POST /v1/users "$admin" "{\"handle\":\"$user\",\"role\":\"$role\",\"display_name\":\"$user\"}" | jq -r .id)
  expect 201 POST "/v1/users/$user_id/invites" "$admin" | jq -r .code >"$tmp/$user/invite"
  code=0
  (
    cd "$tmp/$user/repo"
    ZENTRI_CONFIG="$tmp/$user/config/zentri/config.json" XDG_STATE_HOME="$tmp/$user/state" \
      "$zt" login --server "$base" --invite - --project demo <"$tmp/$user/invite"
  ) >"$tmp/out/login-$user.out" 2>"$tmp/out/login-$user.err" || code=$?
  [[ $code == 0 ]] || fail "zt login as $user: exit $code: $(out "login-$user")"
done
echo "project demo, an integration token with checks:read, and ana (lead), ben (engineer) and lea (lead) logged in"

# start USER TASK starts USER's session with the fake agent and waits for it.
start() {
  local user=$1 task=$2
  zt_as "$user" "start-$user" start "$task" --agent "$tmp/bin/claude"
  want_code 0 "start-$user"
  for _ in $(seq 1 50); do [[ -s $tmp/$user/tmux/claude.argv ]] && break; sleep 0.2; done
  [[ -s $tmp/$user/tmux/claude.argv ]] || fail "$user's agent did not start: $(out "start-$user")"
}

# --- 1. ana's agent asks, ana answers ----------------------------------------------

q1="Should the invoice export show amounts in EUR or in USD?"
q2="Should the invoice export show the amounts in EUR or in USD?"

echo "--- 1. ana starts ENG-501 and her agent asks: $q1"
start ana "ENG-501: add a currency column to the invoice CSV export"
ana_session=$(agent_env ana ZENTRI_SESSION_ID)
ana_token=$(cat "$(agent_env ana ZENTRI_SESSION_TOKEN_FILE)")
mcp_open ana
tools=$(rpc 2 tools/list '{}')
names=$(jq -r '[.result.tools[].name] | sort | join(" ")' <<<"$tools")
for t in zentri_ask zentri_search_decisions zentri_search_context zentri_propose_decision zentri_update_prd; do
  grep -qw -- "$t" <<<"$names" || fail "tools/list has no $t: $names"
done
if grep -qiE 'approve|review' <<<"$names"; then fail "an agent has a tool that reviews decisions: $names"; fi
tools_bytes=$(jq -c '.result.tools' <<<"$tools" | wc -c | tr -d ' ')
ask_args=$(jq -cn --arg q "$q1" '{kind: "product", text: $q, options: ["EUR", "USD"], blocking: true,
  context: "The CSV export has no currency column yet. Customers in the EU and the US read it."}')
t0=$(now_ms)
asked=$(result_json "$(ok 3 zentri_ask "$ask_args")")
ask_ms=$(($(now_ms) - t0))
jq -e '.status == "pending" and .recipient == "ana" and (.next | test("question_id"))' <<<"$asked" >/dev/null ||
  fail "ana's ask: $asked"
q1_id=$(jq -r .question_id <<<"$asked")
[[ $q1_id =~ $uuid_re ]] || fail "the question ID is not a UUID: $asked"
# A blocking ask returns a handle, never waits for the person (ADR-0009, 2.3).
((ask_ms < 5000)) || fail "zentri_ask took $ask_ms ms to return a pending handle"
again=$(result_json "$(ok 4 zentri_ask "{\"question_id\":\"$q1_id\"}")")
jq -e --arg id "$q1_id" '.status == "pending" and .question_id == $id' <<<"$again" >/dev/null || fail "the check before an answer: $again"
shim_stop
echo "14 tools, $tools_bytes bytes of tool JSON, none reviews; zentri_ask returned pending to ana in $ask_ms ms"

echo "--- 1. ana lists and answers it with the CLI"
zt_as ana list-ana questions --json
want_code 0 list-ana
jq -e --arg id "$q1_id" '[.questions[] | select(.id == $id and .status == "open" and .kind == "product" and .blocking
    and .recipient.handle == "ana" and .phrased_by == "template" and (.phrased_text | length) > 0)] | length == 1' \
  "$tmp/out/list-ana.out" >/dev/null || fail "ana's open questions: $(out list-ana)"
zt_as ana list-ana-text questions
want_code 0 list-ana-text
want_out list-ana-text "${q1_id: -8}"
sed 's/^/    | /' "$tmp/out/list-ana-text.out"
# Without a TTY, zt asks nothing and wants a flag.
zt_as ana answer-notty questions answer "${q1_id: -8}"
want_code 2 answer-notty
want_out answer-notty "--option N or --text TEXT"
zt_as ana answer-ana questions answer "${q1_id: -8}" --option 1
want_code 0 answer-ana
want_out answer-ana "Answered question ${q1_id: -8}: EUR"

echo "--- 1. ana's agent checks its question"
mcp_open ana
res=$(ok 2 zentri_ask "{\"question_id\":\"$q1_id\"}")
checked=$(result_json "$res")
jq -e '.status == "answered" and .answer.source == "human" and .answer.text == "EUR" and .answer.option == 1
    and .answer.answered_by.handle == "ana"' <<<"$checked" >/dev/null || fail "the check after the answer: $checked"
jq -e '[.content[].text] | join("\n") | contains("@ana answered question")' <<<"$res" >/dev/null ||
  fail "the result carries no question_answered digest: $res"
shim_stop
echo "the question was phrased by the template; without a TTY zt answer wants --option or --text; the agent reads EUR"

# --- 2. ben's agent gets the answer from reuse ---------------------------------------

echo "--- 2. ben starts ENG-502 and his agent asks: $q2"
start ben "ENG-502: show monthly totals on the billing dashboard"
ben_session=$(agent_env ben ZENTRI_SESSION_ID)
ben_token=$(cat "$(agent_env ben ZENTRI_SESSION_TOKEN_FILE)")
mcp_open ben
reused=$(result_json "$(ok 2 zentri_ask "$(jq -cn --arg q "$q2" '{kind: "product", text: $q, options: ["EUR", "USD"]}')")")
jq -e --arg q1 "$q1_id" '.status == "answered" and .recipient == "ben" and .answer.source == "reuse" and .answer.text == "EUR"
    and .answer.reused_from.question_id == $q1 and .answer.reused_from.similarity >= 0.79 and (.next | test("fresh: true"))' \
  <<<"$reused" >/dev/null || fail "ben's ask was not answered from reuse: $reused"
similarity=$(jq -r '.answer.reused_from.similarity * 1000 | round / 1000' <<<"$reused")
shim_stop
zt_as ben list-ben questions --mine --json
want_code 0 list-ben
jq -e '.questions == []' "$tmp/out/list-ben.out" >/dev/null || fail "ben was asked anyway: $(out list-ben)"
echo "ben's agent got ana's answer from reuse at similarity $similarity, and ben has no open question"

# --- 2b. the knowledge base (ADR-0024) -----------------------------------------------

echo "--- 2b. ana adds a runbook with zt context add; ben's agent finds it and her answer"
printf '# Invoice exports\n\nExports run nightly. Rerun one with make invoice-export.\n' >"$tmp/runbook.md"
zt_as ana ctx-add context add "$tmp/runbook.md" --title "Invoice export runbook" --json
want_code 0 ctx-add
doc_id=$(jq -r .id "$tmp/out/ctx-add.out")
[[ $doc_id =~ $uuid_re ]] || fail "zt context add: $(out ctx-add)"
jq -e '.author.handle == "ana" and .redacted == false and .embedded' "$tmp/out/ctx-add.out" >/dev/null ||
  fail "the added document: $(out ctx-add)"
mcp_open ben
kb=$(result_json "$(ok 3 zentri_search_context '{"query":"invoice export","limit":10}')")
jq -e --arg d "$doc_id" --arg q "$q1_id" '
    ([.results[] | select(.kind == "document" and .id == $d and .author.handle == "ana")] | length == 1) and
    ([.results[] | select(.kind == "question" and .id == $q and .snippet == "EUR" and .author == null)] | length == 1)' \
  <<<"$kb" >/dev/null || fail "ben's knowledge base search: $kb"
shim_stop
zt_as ben ctx-rm-ben context rm "${doc_id: -8}" --yes
want_code 1 ctx-rm-ben
want_out ctx-rm-ben "author or a lead"
zt_as ana ctx-search context search "invoice export" --kind document
want_code 0 ctx-search
want_out ctx-search "by @ana"
echo "ben's agent found ana's runbook, with her as its author, and her answered question; ben cannot remove her runbook"

echo "--- 2c. ana sets a small context budget; ben's agent searches until it is spent, and zt status shows what went in"
zt_as ben budget-ben context budget set 2KiB
want_code 1 budget-ben
want_out budget-ben "lead or admin"
zt_as ana budget-set context budget set 2KiB
want_code 0 budget-set
want_out budget-set "may receive 2 KiB"
mcp_open ben
spent=""
for i in $(seq 1 12); do
  kb=$(result_json "$(ok $((i + 1)) zentri_search_context '{"query":"invoice export","limit":10}')")
  jq -e '.budget.limit_bytes == 2048 and (.results | type) == "array"' <<<"$kb" >/dev/null || fail "search $i has no budget: $kb"
  if jq -e '.results == [] and ((.note // "") | contains("budget is spent"))' <<<"$kb" >/dev/null; then
    spent=$i
    break
  fi
done
shim_stop
[[ -n $spent ]] || fail "ben's agent searched 12 times without spending a 2 KiB budget: $kb"
jq -e '.budget.used_bytes <= 2048 and (.note | contains("zt context budget set"))' <<<"$kb" >/dev/null || fail "the spent search: $kb"
zt_as ben status-ben status "$ben_session" --json
want_code 0 status-ben
jq -e --arg d "$doc_id" '.sessions[0].context as $c | $c.limit_bytes == 2048 and $c.used_bytes > 0 and
    ([$c.items[] | select(.kind == "document" and .id == $d and .title == "Invoice export runbook" and .times >= 1)] | length == 1)' \
  "$tmp/out/status-ben.out" >/dev/null || fail "zt status --json: $(out status-ben)"
zt_as ben status-ben-text status "$ben_session"
want_code 0 status-ben-text
want_out status-ben-text "of 2048 bytes used"
want_out status-ben-text "Invoice export runbook"
zt_as ana budget-reset context budget set 64KiB
want_code 0 budget-reset
echo "ben cannot set the budget; his agent spent ana's 2 KiB budget in $spent searches and was told so; zt status names the runbook"

# --- 3. a high-risk decision waits for a lead ------------------------------------------

echo "--- 3. ana's agent proposes a decision as low risk"
mcp_open ana
found=$(result_json "$(ok 2 zentri_search_decisions '{"query":"invoice currency"}')")
jq -e '.decisions == []' <<<"$found" >/dev/null || fail "the project already has decisions: $found"
proposal=$(jq -cn '{title: "Store each invoice amount with its ISO 4217 currency code",
  context: "Customers in the EU and the US read the CSV export, and product chose EUR as the default.",
  decision: "Add a currency column to the invoices table in a schema migration, and write it in the CSV export.",
  consequences: "Every amount names its currency. Old rows get EUR.",
  alternatives: "One currency per project: it breaks for customers who bill in both.",
  risk: "low"}')
proposed=$(result_json "$(ok 3 zentri_propose_decision "$proposal")")
jq -e '.status == "proposed" and .risk == "high" and .risk_stated == "low" and (.risk_reason | length) > 0
    and (.next | test("must approve"))' <<<"$proposed" >/dev/null || fail "ana's proposal: $proposed"
decision_id=$(jq -r .decision_id <<<"$proposed")
[[ $decision_id =~ $uuid_re ]] || fail "the decision ID is not a UUID: $proposed"
ok 4 zentri_claim_file '{"paths":["billing/export.go"]}' >/dev/null
found=$(result_json "$(ok 5 zentri_search_decisions '{"query":"invoice currency code"}')")
jq -e --arg d "$decision_id" '.decisions[0].id == $d and .decisions[0].status == "proposed"' <<<"$found" >/dev/null ||
  fail "the search does not find the proposal: $found"
shim_stop
echo "risk raised from low to high: $(jq -r .risk_reason <<<"$proposed")"

in_agent ana sh -c 'printf "package billing\n\n// Export writes invoices as CSV, each amount with its currency.\nfunc Export() {}\n" >billing/export.go'
in_agent ana git -c user.name=ana -c user.email=ana@example.invalid commit -qam "billing: write the currency in the CSV export" \
  >"$tmp/out/commit-ana.out" 2>"$tmp/out/commit-ana.err" || fail "ana's commit failed: $(cat "$tmp/out/commit-ana.err")"
ana_wt=$(worktree ana)
ana_branch=$(git -C "$ana_wt" rev-parse --abbrev-ref HEAD)

# merge_check prints the verdict on ana's branch.
merge_check() {
  local body
  body=$(jq -n --arg ref "$ana_branch" --arg sha "$(git -C "$ana_wt" rev-parse HEAD)" \
    '{head_ref: $ref, head_sha: $sha, base_ref: "main", pull_request: 1, files: ["billing/export.go"]}')
  expect 200 POST "/v1/projects/$project_id/merge-check" "$check_token" "$body"
}

echo "--- 3. the merge check on ana's branch $ana_branch"
verdict=$(merge_check)
jq -e --arg d "$decision_id" --arg s "$ana_session" '.conclusion == "failure" and .session_id == $s
    and ([.findings[].rule] == ["decision"]) and .findings[0].decision_id == $d
    and (.summary | contains("waits for a lead"))' <<<"$verdict" >/dev/null || fail "the check before review: $verdict"
jq -r '.summary' <<<"$verdict" | grep -F '**decision**' | sed 's/^/    | /'

echo "--- 3. the agent, the proposer and an engineer cannot approve it"
expect 403 POST "/v1/decisions/$decision_id/review" "$ana_token" '{"verdict":"approved"}' >/dev/null
zt_as ana approve-notty decisions approve "${decision_id: -8}"
want_code 2 approve-notty
want_out approve-notty "rerun with --yes"
zt_as ana approve-ana decisions approve "${decision_id: -8}" --yes
want_code 1 approve-ana
want_out approve-ana "403 forbidden"
zt_as ben approve-ben decisions approve "${decision_id: -8}" --yes
want_code 1 approve-ben
want_out approve-ben "403 forbidden"
merge_check | jq -e '.conclusion == "failure"' >/dev/null || fail "the refused reviews changed the check: $(cat "$tmp/body")"
echo "the session token gets 403; ana, who proposed it, and ben, an engineer, get 403 from zt decisions approve"

echo "--- 3. lea approves it"
zt_as lea list-lea decisions --status proposed --json
want_code 0 list-lea
jq -e --arg d "$decision_id" '[.decisions[] | select(.id == $d and .risk == "high" and .proposed_by.handle == "ana")] | length == 1' \
  "$tmp/out/list-lea.out" >/dev/null || fail "lea's proposed decisions: $(out list-lea)"
zt_as lea approve-lea decisions approve "${decision_id: -8}" --yes --comment "One migration, ISO codes. Approved."
want_code 0 approve-lea
want_out approve-lea "Decision ${decision_id: -8} is accepted"
verdict=$(merge_check)
jq -e '.conclusion == "success" and .findings == []' <<<"$verdict" >/dev/null || fail "the check after approval: $verdict"
kinds "$ana_session" "$ana_token" | jq -e 'index("decision_decided")' >/dev/null ||
  fail "ana's session has no decision_decided notice: $(kinds "$ana_session" "$ana_token")"
zt_as lea approve-again decisions approve "${decision_id: -8}" --yes
want_code 1 approve-again
want_out approve-again "not proposed"
echo "lea approves; the branch passes; ana's session gets decision_decided; a second review is refused"

echo "--- 3. the audit chain and the grants"
trail=$(sql "SELECT string_agg(action || ' by ' || actor_kind, ', ' ORDER BY seq) FROM audit_log WHERE target_kind = 'decision' AND target_id = '$decision_id'")
[[ $trail == "decision.propose by session, decision.review by user" ]] || fail "the decision's audit trail: $trail"
trail=$(sql "SELECT string_agg(action || ' by ' || actor_kind, ', ' ORDER BY seq) FROM audit_log WHERE action LIKE 'question.%'")
[[ $trail == "question.ask by session, question.answer by user, question.ask by session" ]] || fail "the questions' audit trail: $trail"
verified=$("${compose[@]}" run --rm --no-deps -T server audit verify) || fail "audit verify: $verified"
[[ $verified == "audit chain ok: "* ]] || fail "audit verify printed: $verified"
for query in "DELETE FROM decisions" "DELETE FROM decision_reviews" "DELETE FROM questions" "DELETE FROM answers" \
  "DELETE FROM prd_revisions" "UPDATE decisions SET title = 'forged'" "UPDATE decision_reviews SET verdict = 'rejected'" \
  "UPDATE answers SET text = 'forged'" "UPDATE questions SET text = 'forged'"; do
  if said=$(psql_as zentri_coordinator "$ZENTRI_APP_DB_PASSWORD" "$query"); then
    fail "zentri_coordinator ran: $query"
  fi
  [[ $said == *"permission denied"* ]] || fail "$query: $said"
done
echo "$verified; zentri_coordinator cannot delete M5 rows or rewrite what a person or an agent wrote"

zt_as lea stats-lea stats --json
want_code 0 stats-lea
jq -e '.answers_reused == 1 and .time_to_answer.count == 1 and .questions == {open: 0, answered: 2, expired: 0}
    and .decisions.approved == 1 and .decisions.pending == 0' "$tmp/out/stats-lea.out" >/dev/null ||
  fail "zt stats: $(out stats-lea)"
# No runner ran and no GitHub App reported: the factory counts are zero, and
# the GitHub numbers are null, never zero (ADR-0025).
jq -e '.factory.runs.total == 0 and .factory.lead_time.request_to_pr.count == 0
    and .factory.merges == null and .factory.human_review == null
    and .factory.lead_time.pr_to_merge == null and .factory.lead_time.request_to_merge == null' \
  "$tmp/out/stats-lea.out" >/dev/null || fail "zt stats factory: $(out stats-lea)"
zt_as lea stats-text stats
want_code 0 stats-text
grep -q '^Merges: unavailable: the GitHub App has reported no pull request event' "$tmp/out/stats-text.out" ||
  fail "zt stats factory text: $(out stats-text)"
sed 's/^/    | /' "$tmp/out/stats-text.out"

# --- 4. zt done refuses uncommitted work -------------------------------------------------

echo "--- 4. ana's agent leaves work uncommitted, and ana runs zt done"
in_agent ana sh -c 'printf "# Currency\n\nOld rows get EUR.\n" >billing/NOTES.md && printf "\n// Currency names the ISO 4217 code.\n" >>billing/export.go'
zt_as ana done-dirty "done" "$ana_session"
want_code 3 done-dirty
want_out done-dirty "zt done changed nothing"
want_out done-dirty "?? billing/NOTES.md"
want_out done-dirty "M billing/export.go"
sed 's/^/    | /' "$tmp/out/done-dirty.err"
# With no heartbeat sidecar, the session may have gone idle, never done.
expect 200 GET "/v1/sessions/$ana_session" "$admin" | jq -e '.status == "running" or .status == "idle"' >/dev/null ||
  fail "the refused zt done changed ana's session: $(cat "$tmp/body")"
[[ -n $(ls "$tmp/ana/tmux/alive") ]] || fail "the refused zt done stopped ana's agent"
in_agent ana git add billing
in_agent ana git -c user.name=ana -c user.email=ana@example.invalid commit -qm "billing: note the currency default" \
  >"$tmp/out/commit-ana2.out" 2>"$tmp/out/commit-ana2.err" || fail "ana's second commit failed: $(cat "$tmp/out/commit-ana2.err")"
zt_as ana done-ana "done" "$ana_session"
want_code 0 done-ana
expect 200 GET "/v1/sessions/$ana_session" "$admin" | jq -e '.status == "done"' >/dev/null ||
  fail "ana's session after zt done: $(cat "$tmp/body")"
echo "zt done exits 3, lists both files, and leaves the session running; after a commit it ends the session"

# --- no token leaks -------------------------------------------------------------

echo "--- no token leaks"
for secret in "$check_token" "$admin" "$ana_token" "$ben_token"; do
  leaks=$(grep -rslF -- "$secret" "$tmp/out" "$tmp/ana/tmux" "$tmp/ben/tmux" || true)
  [[ -z $leaks ]] || fail "a token reached the CLI's output or the agent's files: $leaks"
done
leaks=$(grep -rslE 'zt_[usairb]_[0-9A-Za-z]{20,}|ztinv_' "$tmp/out" || true)
[[ -z $leaks ]] || fail "a token reached the output: $leaks"
[[ $("${compose[@]}" logs --no-color server | grep -cE 'zt_[usairb]_[0-9A-Za-z]{43}') == 1 ]] ||
  fail "the server log holds a token besides the bootstrap line"
[[ $ben_session =~ $uuid_re ]] || fail "ben's session ID is not a UUID"
echo "no token in the CLI's output, the agents' files, or the server log"

echo "PASS: e2e-m5"
