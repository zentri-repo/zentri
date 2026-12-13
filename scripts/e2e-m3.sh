#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
#
# M3 end-to-end test: two agent sessions, one file, through the real MCP shim,
# the real hook handler, and the coordinator's /mcp endpoint.
# Needs `make build` first, and a local Docker engine with Compose v2, git,
# curl, jq and openssl. It needs neither tmux, nor a model, nor an agent.
#
# ana and ben each start a session with a fake `claude`. The launcher writes
# the Claude Code kit into each worktree, and the fake records the argv it was
# given. The test then plays the agent: it starts the MCP server that the
# kit's .mcp.json names, with only the environment the kit passes, and it runs
# the hooks that the kit's hooks.json names, with Claude Code's JSON on stdin.
# ana claims a file over MCP. ben's pre-edit hook is denied on that file and
# names ana. ben's shell write and his commit follow. Then both submit plans
# that overlap, each commits a func ParseInvoice in a different file, and both
# are told, with a near-duplicate type pair; ana uploads a file, queues more
# work behind her session, ends it, and starts the queued intent. An outage
# comes last. Everything is removed when the test ends.
set -euo pipefail

cd "$(dirname "$0")/.."
root=$PWD

project=zentri-e2e-m3
image=zentri-server:e2e
export ZENTRI_IMAGE=$image
export ZENTRI_PORT=${E2E_M3_PORT:-18083}
export POSTGRES_PORT=${E2E_M3_POSTGRES_PORT:-15435}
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
unset TMUX ZENTRI_PROJECT ZENTRI_AGENT ZENTRI_INVITE ZENTRI_CONFIG ZENTRI_SESSION_TOKEN GIT_CONFIG_COUNT
# The run's tokens go in its throwaway config files, never in this machine's
# OS keychain (ADR-0016).
export ZENTRI_TOKEN_STORE=file

tmp=$(mktemp -d)
shim_pid=''
cleanup() {
  [[ -n $shim_pid ]] && kill "$shim_pid" 2>/dev/null || true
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

mode() { stat -c %a "$1" 2>/dev/null || stat -f %Lp "$1"; }

# --- fakes -------------------------------------------------------------------

mkdir -p "$tmp/bin"
# The fake tmux from e2e-m2. It logs each call, keeps one marker file per live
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
# launcher's version gate passes, and otherwise records its argv, one
# argument per line, and exits. The test plays the agent with the kit.
cat >"$tmp/bin/claude" <<'EOF'
#!/bin/sh
if [ "${1:-}" = --version ]; then
  echo "2.1.332 (Claude Code)"
  exit 0
fi
printf '%s\n' "$@" >"${FAKE_TMUX_STATE:?}/claude.argv"
echo "pwd=$PWD"
EOF
chmod 0755 "$tmp/bin/tmux" "$tmp/bin/claude"

# as USER CMD... runs CMD as one engineer, from that engineer's clone, with
# that engineer's config, state, worktrees and fake tmux, without a TTY.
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

mkdir -p "$tmp/out"
zt_as() {
  local user=$1 name=$2 code=0
  shift 2
  as "$user" "$zt" "$@" >"$tmp/out/$name.out" 2>"$tmp/out/$name.err" || code=$?
  echo "$code" >"$tmp/out/$name.code"
}
out() { cat "$tmp/out/$1.out" "$tmp/out/$1.err"; }
show() { out "$1" | sed 's/^/    | /'; }
code() { cat "$tmp/out/$1.code"; }
want_code() {
  [[ $(code "$2") == "$1" ]] || fail "$2: exit $(code "$2"), want $1: $(out "$2")"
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

# worktree USER prints the session's worktree.
worktree() { sed -n 's/^ZENTRI_WORKTREE=//p' "$tmp/$1/tmux/env"; }

# run_hook EVENT TOOL runs, inside in_agent, every command hook in the kit's
# hooks.json for EVENT whose matcher matches TOOL, with stdin passed through.
# It sets and expands ${CLAUDE_PLUGIN_ROOT} the way Claude Code does.
run_hook() {
  local event=$1 tool=$2 plugin="${ZENTRI_WORKTREE:?}/.zentri/claude-code" n=0 input
  local kit="$plugin/hooks/hooks.json"
  input=$(cat)
  while IFS= read -r h; do
    n=$((n + 1))
    local cmd args=()
    cmd=$(jq -r .command <<<"$h")
    cmd=${cmd//\$\{CLAUDE_PLUGIN_ROOT\}/$plugin}
    while IFS= read -r a; do
      args+=("${a//\$\{CLAUDE_PLUGIN_ROOT\}/$plugin}")
    done < <(jq -r '.args // [] | .[]' <<<"$h")
    if ((${#args[@]})); then
      CLAUDE_PLUGIN_ROOT=$plugin "$cmd" "${args[@]}" <<<"$input"
    else
      CLAUDE_PLUGIN_ROOT=$plugin sh -c "$cmd" <<<"$input"
    fi
  done < <(jq -c --arg ev "$event" --arg tool "$tool" '
      .hooks[$ev] // [] | .[] |
      select((.matcher // "") as $m | $m == "" or $m == "*" or ($tool | test("^(" + $m + ")$"))) |
      .hooks[] | select(.type == "command")' "$kit")
  ((n > 0)) || {
    echo "no $event hook matches $tool in $kit" >&2
    return 99
  }
}

# hook USER NAME EVENT TOOL JSON runs the kit's hook as USER's agent and saves
# its stdout, stderr, exit code and seconds taken in $tmp/out/NAME.*.
hook() {
  local user=$1 name=$2 event=$3 tool=$4 json=$5 code=0 start
  start=$(date +%s)
  in_agent "$user" run_hook "$event" "$tool" <<<"$json" >"$tmp/out/$name.out" 2>"$tmp/out/$name.err" || code=$?
  echo "$code" >"$tmp/out/$name.code"
  echo $(($(date +%s) - start)) >"$tmp/out/$name.secs"
}

# pre_edit_json USER PATH prints Claude Code's PreToolUse input for an Edit.
pre_edit_json() {
  local wt
  wt=$(worktree "$1")
  jq -cn --arg cwd "$wt" --arg file "$wt/$2" '{session_id: "e2e", cwd: $cwd, hook_event_name: "PreToolUse",
    permission_mode: "default", tool_name: "Edit", tool_use_id: "toolu_e2e",
    tool_input: {file_path: $file, old_string: "a", new_string: "b", replace_all: false}}'
}

# post_bash_json USER COMMAND prints Claude Code's PostToolUse input for Bash.
post_bash_json() {
  jq -cn --arg cwd "$(worktree "$1")" --arg cmd "$2" '{session_id: "e2e", cwd: $cwd, hook_event_name: "PostToolUse",
    tool_name: "Bash", tool_use_id: "toolu_e2e", tool_input: {command: $cmd}, tool_response: {stdout: "", stderr: "", interrupted: false}}'
}

# decision, reason and context NAME print what a hook printed.
# A hook that allows prints nothing, which is no decision.
decision() {
  local d
  d=$(jq -r '.hookSpecificOutput.permissionDecision // "none"' "$tmp/out/$1.out" 2>/dev/null || true)
  echo "${d:-none}"
}
reason() { jq -r '.hookSpecificOutput.permissionDecisionReason // ""' "$tmp/out/$1.out" 2>/dev/null || true; }
context() { jq -r '.hookSpecificOutput.additionalContext // ""' "$tmp/out/$1.out" 2>/dev/null || true; }

# --- MCP over the kit's stdio server --------------------------------------------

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

# call ID TOOL ARGS calls one tool and prints the result.
call() {
  local res
  res=$(rpc "$1" tools/call "$(jq -cn --arg n "$2" --argjson a "$3" '{name: $n, arguments: $a}')")
  jq -e '.result' <<<"$res" >/dev/null || fail "tools/call $2: $res"
  jq -c .result <<<"$res"
}

# --- coordinator, project, engineers ------------------------------------------

echo "--- compose up (offline: hash embedder, no LLM)"
"${compose[@]}" up --build --wait --wait-timeout 180 postgres server
for _ in $(seq 1 30); do curl -fsS "$base/readyz" >/dev/null 2>&1 && break; sleep 1; done
curl -fsS "$base/readyz" | grep -q '"status":"ready"' || fail "/readyz is not ready"
admin=$("${compose[@]}" logs --no-color server | grep -oE 'zt_a_[0-9A-Za-z]{43}' | head -n1 || true)
[[ -n $admin ]] || fail "the server did not print a bootstrap admin token"

project_id=$(expect 201 POST /v1/projects "$admin" '{"name":"demo"}' | jq -r .id)
expect 200 GET "/v1/projects/$project_id" "$admin" | jq -e '.edits_fail_open == false' >/dev/null ||
  fail "a new project does not fail closed"

# The repo has three source files and its own pre-commit hook in a tracked
# directory, which each clone selects with core.hooksPath.
git init -q "$tmp/origin"
mkdir -p "$tmp/origin/src" "$tmp/origin/.githooks"
for f in report other third; do printf 'package src\n' >"$tmp/origin/src/$f.go"; done
cat >"$tmp/origin/.githooks/pre-commit" <<'EOF'
#!/bin/sh
# The repo's own hook: it records that it ran.
echo ran >>"${E2E_REPO_HOOK_LOG:?}"
EOF
chmod 0755 "$tmp/origin/.githooks/pre-commit"
git -C "$tmp/origin" add -A
git -C "$tmp/origin" -c user.name=e2e -c user.email=e2e@example.invalid commit -q -m init
for user in ana ben; do
  mkdir -p "$tmp/$user"
  git clone -q "$tmp/origin" "$tmp/$user/repo"
  git -C "$tmp/$user/repo" config core.hooksPath .githooks
  user_id=$(expect 201 POST /v1/users "$admin" "{\"handle\":\"$user\",\"role\":\"engineer\",\"display_name\":\"$user\"}" | jq -r .id)
  expect 201 POST "/v1/users/$user_id/invites" "$admin" | jq -r .code >"$tmp/$user/invite"
  code=0
  (
    cd "$tmp/$user/repo"
    ZENTRI_CONFIG="$tmp/$user/config/zentri/config.json" XDG_STATE_HOME="$tmp/$user/state" \
      "$zt" login --server "$base" --invite - --project demo <"$tmp/$user/invite"
  ) >"$tmp/out/login-$user.out" 2>"$tmp/out/login-$user.err" || code=$?
  [[ $code == 0 ]] || fail "zt login as $user: exit $code: $(out "login-$user")"
done
echo "project demo fails closed; ana and ben logged in, each with a clone whose core.hooksPath is .githooks"

# --- sessions and kits ---------------------------------------------------------

echo "--- ana and ben start sessions with claude"
zt_as ana start-ana start "ENG-301: add CSV export to the reports page" --agent "$tmp/bin/claude"
want_code 0 start-ana
zt_as ben start-ben start "ENG-302: fix the session timeout on the login form" --agent "$tmp/bin/claude"
want_code 0 start-ben
for user in ana ben; do
  for _ in $(seq 1 50); do [[ -s $tmp/$user/tmux/claude.argv ]] && break; sleep 0.2; done
  [[ -s $tmp/$user/tmux/claude.argv ]] || fail "$user's agent did not start: $(cat "$tmp/$user/tmux/agent.out" 2>/dev/null)"
done
ana_session=$(sed -n 's/^ZENTRI_SESSION_ID=//p' "$tmp/ana/tmux/env")
ben_session=$(sed -n 's/^ZENTRI_SESSION_ID=//p' "$tmp/ben/tmux/env")
ana_token=$(cat "$(sed -n 's/^ZENTRI_SESSION_TOKEN_FILE=//p' "$tmp/ana/tmux/env")")
ben_token=$(cat "$(sed -n 's/^ZENTRI_SESSION_TOKEN_FILE=//p' "$tmp/ben/tmux/env")")

for user in ana ben; do
  wt=$(worktree "$user")
  z="$wt/.zentri"
  argv=$(cat "$tmp/$user/tmux/claude.argv")
  grep -qx -- --plugin-dir <<<"$argv" || fail "$user's claude has no --plugin-dir: $argv"
  grep -qx -- --settings <<<"$argv" || fail "$user's claude has no --settings: $argv"
  plugin=$(grep -A1 -x -- --plugin-dir <<<"$argv" | tail -n1)
  settings=$(grep -A1 -x -- --settings <<<"$argv" | tail -n1)
  [[ $plugin == "$z/claude-code" || $plugin == ".zentri/claude-code" ]] || fail "$user's --plugin-dir is $plugin"
  [[ $(cat "$z/.gitignore") == '*' ]] || fail "$z/.gitignore does not ignore the directory"
  [[ -z $(git -C "$wt" status --porcelain) ]] || fail "the kit shows up in git status: $(git -C "$wt" status --porcelain)"
  [[ $(mode "$z/session.json") == 600 ]] || fail "$z/session.json has mode $(mode "$z/session.json")"
  jq -e 'has("edits_fail_open") | not' "$z/session.json" >/dev/null || fail "$user's session.json still holds edits_fail_open"
  jq -e '.hooks.PreToolUse[] | select(.matcher | test("Edit")) | .hooks[] | select(.onFailure == "block" and .timeout == 30)' \
    "$z/claude-code/hooks/hooks.json" >/dev/null || fail "$user's PreToolUse hook does not block on failure with a 30 s timeout"
  (cd "$wt" && jq -e '.permissions.allow | index("mcp__plugin_zentri_zentri__*")' "$settings" >/dev/null) ||
    fail "$user's settings do not allow the zentri MCP tools"
  env_file="$tmp/$user/tmux/env"
  # The hooks read edits_fail_open from the 0600 state file next to the
  # token, outside the worktree the agent can write.
  token_file=$(sed -n 's/^ZENTRI_SESSION_TOKEN_FILE=//p' "$env_file")
  state=${token_file%.token}.state
  [[ $(mode "$state") == 600 ]] || fail "$state has mode $(mode "$state")"
  jq -e --arg s "$(jq -r .session_id "$z/session.json")" '.session_id == $s and .edits_fail_open == false' "$state" >/dev/null ||
    fail "$user's state file: $(cat "$state")"
  if ! grep -qx 'GIT_CONFIG_COUNT=1' "$env_file" || ! grep -qx 'GIT_CONFIG_KEY_0=core.hooksPath' "$env_file" ||
    ! grep -qx "GIT_CONFIG_VALUE_0=$z/git-hooks" "$env_file"; then
    fail "$user's agent env does not point core.hooksPath at the kit: $(cat "$env_file")"
  fi
done
echo "each worktree has .zentri/ (ignored by itself, session.json 0600), fail closed is in the 0600 state file, claude gets --plugin-dir and --settings,"
echo "PreToolUse blocks on failure with a 30 s timeout, the MCP tools are allowed, and git hooks point at the kit"

if command -v claude >/dev/null 2>&1; then
  # The real binary checks the kit the launcher wrote, offline, with an empty
  # home, so it never sees the owner's credentials.
  mkdir -p "$tmp/claude-home"
  HOME="$tmp/claude-home" CLAUDE_CONFIG_DIR="$tmp/claude-home" claude plugin validate --strict "$(worktree ben)/.zentri/claude-code" \
    >"$tmp/out/validate.out" 2>&1 || fail "claude plugin validate --strict rejects the kit: $(cat "$tmp/out/validate.out")"
  echo "claude $(claude --version 2>/dev/null | head -n1) validates the written kit with --strict"
else
  echo "claude is not installed; skipped claude plugin validate"
fi

# --- ana claims a file over MCP ------------------------------------------------------

echo "--- ana claims src/report.go through the kit's MCP server"
shim_start ana
init=$(rpc 1 initialize '{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"e2e","version":"0"}}')
jq -e '.result.serverInfo.name and (.result.instructions | length) > 0 and (.result.instructions | length) < 512' <<<"$init" >/dev/null ||
  fail "initialize through the shim: $init"
notify notifications/initialized
tools=$(rpc 2 tools/list '{}')
names=$(jq -r '[.result.tools[].name] | sort | join(" ")' <<<"$tools")
want="zentri_ask zentri_check_inbox zentri_claim_file zentri_context zentri_get_session_diff zentri_heartbeat zentri_list_active_sessions zentri_post_note zentri_propose_decision zentri_release_file zentri_search_context zentri_search_decisions zentri_submit_plan zentri_update_prd"
[[ $names == "$want" ]] || fail "tools/list through the shim: $names, want $want"
# The schemas ride in every session's context (ADR-0007, Consequences).
tools_bytes=$(jq -c '.result.tools' <<<"$tools" | wc -c | tr -d ' ')
claim=$(call 3 zentri_claim_file '{"paths":["src/report.go"]}')
jq -e '.isError != true' <<<"$claim" >/dev/null || fail "ana's claim failed: $claim"
expect 200 GET "/v1/sessions/$ana_session/claims" "$ana_token" | jq -e '[.claims[].path] | index("src/report.go")' >/dev/null ||
  fail "ana does not hold src/report.go after zentri_claim_file"
echo "initialize and tools/list pass through the shim (14 tools, $tools_bytes bytes of tool JSON); ana holds src/report.go"

# --- ben's pre-edit hook --------------------------------------------------------

echo "--- ben's pre-edit hook on src/report.go"
hook ben pre-held PreToolUse Edit "$(pre_edit_json ben src/report.go)"
want_code 0 pre-held
[[ $(decision pre-held) == deny ]] || fail "ben's edit of ana's file was not denied: $(out pre-held)"
grep -q ana <<<"$(reason pre-held)" || fail "the denial does not name ana: $(reason pre-held)"
grep -qi 'another way' <<<"$(reason pre-held)" || fail "the denial does not forbid writing the file another way: $(reason pre-held)"
reason pre-held | sed 's/^/    | /'
hook ben pre-free PreToolUse Edit "$(pre_edit_json ben src/other.go)"
want_code 0 pre-free
[[ $(decision pre-free) == none ]] || fail "ben's edit of a free file got a permission decision: $(out pre-free)"
expect 200 GET "/v1/sessions/$ben_session/claims" "$ben_token" | jq -e '[.claims[].path] | index("src/other.go")' >/dev/null ||
  fail "the pre-edit hook did not claim src/other.go for ben"
hook ben pre-outside PreToolUse Write "$(pre_edit_json ben ../outside.txt)"
want_code 0 pre-outside
[[ $(decision pre-outside) == none ]] || fail "a path outside the worktree got a decision: $(out pre-outside)"
echo "denied on ana's file and names ana; a free file is claimed with no permission decision; a path outside the worktree passes"

echo "--- ana hears about it in the digest"
beat=$(call 4 zentri_heartbeat '{"activity":"writing the CSV encoder"}')
jq -e '(.content | length) == 2 and (.content[1].text | test("ben"))' <<<"$beat" >/dev/null ||
  fail "ana's next result has no digest naming ben: $beat"
jq -e '.content[1].text | startswith("Zentri notices:")' <<<"$beat" >/dev/null || fail "the digest has no header line: $beat"
echo "    | $(jq -r '.content[1].text' <<<"$beat" | sed -n 2p)"
inbox=$(call 5 zentri_check_inbox '{}')
jq -e 'tostring | test("claim_conflict")' <<<"$inbox" >/dev/null || fail "check_inbox has no claim_conflict: $inbox"
quiet=$(call 6 zentri_heartbeat '{}')
jq -e '(.content | length) == 1' <<<"$quiet" >/dev/null || fail "the digest repeats after check_inbox: $quiet"
expect 200 GET "/v1/sessions/$ana_session" "$admin" | jq -e '.activity == "writing the CSV encoder"' >/dev/null ||
  fail "ana's activity was not stored"
echo "the digest rides on ana's next result, check_inbox acks it, and the activity is stored"

# --- shell writes and commits --------------------------------------------------------

echo "--- ben writes ana's file from the shell"
in_agent ben sh -c 'printf "package src // ben\n" >src/report.go'
hook ben post-shell PostToolUse Bash "$(post_bash_json ben 'printf ... >src/report.go')"
want_code 0 post-shell
if ! grep -q ana <<<"$(context post-shell)" || ! grep -qi revert <<<"$(context post-shell)"; then
  fail "the post-shell hook does not tell ben to revert ana's file: $(out post-shell)"
fi
expect 200 GET "/v1/sessions/$ben_session/notices?unacked=true" "$ben_token" |
  jq -e '[.notices[].kind] | index("unclaimed_edit")' >/dev/null || fail "ben has no unclaimed_edit notice"
inbox=$(call 7 zentri_check_inbox '{}')
jq -e 'tostring | test("unclaimed_edit")' <<<"$inbox" >/dev/null || fail "ana has no unclaimed_edit notice: $inbox"
shim_stop
context post-shell | sed 's/^/    | /'
echo "detected after the fact, ben is told to revert, and both sessions get unclaimed_edit"

echo "--- ben commits it"
hook_log="$tmp/repo-hook.log"
code=0
in_agent ben env E2E_REPO_HOOK_LOG="$hook_log" git -c user.name=ben -c user.email=ben@example.invalid commit -qam "ben edits the report" \
  >"$tmp/out/commit.out" 2>"$tmp/out/commit.err" || code=$?
[[ $code == 0 ]] || fail "the commit was blocked: $(cat "$tmp/out/commit.err")"
[[ $(cat "$hook_log" 2>/dev/null) == ran ]] || fail "the repo's own pre-commit hook did not run once"
grep -q ana "$tmp/out/commit.err" || fail "the pre-commit hook did not warn that ana holds a staged path: $(cat "$tmp/out/commit.err")"
sed 's/^/    | /' "$tmp/out/commit.err"
echo "the repo's own hook runs first, the commit goes through, and the hook warns that ana holds src/report.go"

# --- plans, symbols, and queued work ---------------------------------------------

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

if grep -q 'snapshot not sent' "$tmp/out/commit.err"; then fail "ben's first commit sent no snapshot: $(cat "$tmp/out/commit.err")"; fi

echo "--- ana and ben submit plans that overlap"
mcp_open ana
plan=$(call 2 zentri_submit_plan '{"summary":"Parse invoices for the CSV export","steps":["add ParseInvoice in api/invoice.go","call it from the exporter"],"files":["api/invoice.go"],"symbols":[{"kind":"func","name":"ParseInvoice"}]}')
jq -e '.isError != true' <<<"$plan" >/dev/null || fail "ana's plan: $plan"
ctx=$(call 3 zentri_context '{}')
jq -e 'tostring | test("Parse invoices for the CSV export")' <<<"$ctx" >/dev/null || fail "zentri_context does not show ana's plan: $ctx"
shim_stop
mcp_open ben
plan=$(call 2 zentri_submit_plan '{"summary":"Parse invoices in the billing module","steps":["add ParseInvoice in billing/parse.go"],"files":["billing/","api/invoice.go"],"symbols":[{"kind":"func","name":"ParseInvoice"}]}')
jq -e '.isError != true' <<<"$plan" >/dev/null || fail "ben's plan: $plan"
res=$(result_json "$plan") || fail "ben's plan result is not JSON: $plan"
jq -e --arg a "$ana_session" '[.overlaps[] | select(.session_id == $a and .user_handle == "ana") | .reason] |
    index("file") != null and index("symbol") != null' <<<"$res" >/dev/null ||
  fail "ben's plan does not overlap ana's on a file and a symbol: $res"
shim_stop
kinds "$ana_session" "$ana_token" | jq -e 'index("overlap_plan")' >/dev/null || fail "ana has no overlap_plan notice: $(kinds "$ana_session" "$ana_token")"
jq -r '.overlaps[] | "    | \(.reason) \(.path // (.symbol | values | "\(.kind) \(.name)") // "") (\(.source // "")) with @\(.user_handle)"' <<<"$res"
echo "ben's result names ana's plan on api/invoice.go and ParseInvoice, ana gets overlap_plan, and zentri_context shows her plan"

echo "--- ana and ben each add func ParseInvoice, in different files, and near-duplicate types"
in_agent ana sh -c 'mkdir -p api && printf "package api\n\n// ParseInvoice reads one invoice.\nfunc ParseInvoice(b []byte) error { return nil }\n\n// InvoiceTotal sums an invoice.\ntype InvoiceTotal struct{}\n" >api/invoice.go && git add api/invoice.go'
code=0
in_agent ana env E2E_REPO_HOOK_LOG="$hook_log" git -c user.name=ana -c user.email=ana@example.invalid commit -qm "ana parses invoices" \
  >"$tmp/out/commit-ana.out" 2>"$tmp/out/commit-ana.err" || code=$?
[[ $code == 0 ]] || fail "ana's commit failed: $(cat "$tmp/out/commit-ana.err")"
if grep -q 'snapshot not sent' "$tmp/out/commit-ana.err"; then fail "ana's commit sent no snapshot: $(cat "$tmp/out/commit-ana.err")"; fi
in_agent ben sh -c 'mkdir -p billing && printf "package billing\n\n// ParseInvoice reads one invoice.\nfunc ParseInvoice(b []byte) error { return nil }\n\n// InvoiceTotals sums invoices.\ntype InvoiceTotals struct{}\n" >billing/parse.go && git add billing/parse.go'
code=0
in_agent ben env E2E_REPO_HOOK_LOG="$hook_log" git -c user.name=ben -c user.email=ben@example.invalid commit -qm "ben parses invoices" \
  >"$tmp/out/commit-ben.out" 2>"$tmp/out/commit-ben.err" || code=$?
[[ $code == 0 ]] || fail "ben's commit failed: $(cat "$tmp/out/commit-ben.err")"
grep -q 'overlap_symbol: your func ParseInvoice in billing/parse.go; @ana (session [0-9a-f]*) has func ParseInvoice in api/invoice.go' "$tmp/out/commit-ben.err" ||
  fail "ben's commit does not name ana's ParseInvoice: $(cat "$tmp/out/commit-ben.err")"
sed 's/^/    | /' "$tmp/out/commit-ben.err"
kinds "$ana_session" "$ana_token" | jq -e 'index("overlap_symbol")' >/dev/null || fail "ana has no overlap_symbol notice: $(kinds "$ana_session" "$ana_token")"
kinds "$ben_session" "$ben_token" | jq -e 'index("overlap_symbol")' >/dev/null || fail "ben has no overlap_symbol notice: $(kinds "$ben_session" "$ben_token")"
for s in "$ana_session:$ana_token" "$ben_session:$ben_token"; do
  kinds "${s%%:*}" "${s#*:}" | jq -e 'index("symbol_near_duplicate")' >/dev/null ||
    fail "a session has no symbol_near_duplicate for InvoiceTotal and InvoiceTotals: $(kinds "${s%%:*}" "${s#*:}")"
done
mcp_open ana
diff=$(call 2 zentri_get_session_diff "$(jq -cn --arg s "$ben_session" '{session_id: $s}')")
jq -e '.isError != true and (.content[0].text | test("billing/parse.go") and test("\\+func ParseInvoice"))' <<<"$diff" >/dev/null ||
  fail "zentri_get_session_diff does not show ben's ParseInvoice: $diff"
shim_stop
echo "each commit sends a snapshot, ben's names ana's ParseInvoice, both sessions get overlap_symbol and symbol_near_duplicate, and ana reads ben's diff"

echo "--- ana uploads a screenshot into her worktree"
printf 'not really a png\n' >"$tmp/shot.png"
zt_as ana upload upload "$tmp/shot.png" --session "$ana_session"
want_code 0 upload
uploaded=$(tail -n1 "$tmp/out/upload.out")
[[ $uploaded == "$(worktree ana)/.zentri/uploads/"* && -f $uploaded ]] || fail "zt upload did not copy into .zentri/uploads: $(out upload)"
cmp -s "$tmp/shot.png" "$uploaded" || fail "the upload differs from the file"
[[ -z $(in_agent ana git status --porcelain -- .zentri) ]] || fail "git sees the upload: $(in_agent ana git status --porcelain -- .zentri)"
echo "    | $uploaded"
echo "zt upload copies the file into the worktree's .zentri/uploads, and git does not see it"

echo "--- ana queues more work behind her session, and it unblocks"
task_a="ENG-301: add CSV export to the reports page"
zt_as ana queue-ana start "$task_a" --resolution queue --agent "$tmp/bin/claude"
want_code 0 queue-ana
zt_as ana ls-queue ls --json --mine
want_code 0 ls-queue
queued_id=$(jq -r '[.intents[] | select(.status == "queued")] | if length == 1 then .[0].id else empty end' "$tmp/out/ls-queue.out")
[[ -n $queued_id ]] || fail "ana has not exactly one queued intent: $(out ls-queue)"
ana_state=$(sed -n 's/^ZENTRI_SESSION_TOKEN_FILE=//p' "$tmp/ana/tmux/env")
ana_state=${ana_state%.token}.state
zt_as ana done-ana "done" "$ana_session"
want_code 0 done-ana
[[ ! -e $ana_state ]] || fail "zt done left the session state file $ana_state"
zt_as ana ls-ready ls
want_code 0 ls-ready
grep -q 'Queued work you can start now:' "$tmp/out/ls-ready.out" || fail "zt ls does not offer the queued intent: $(out ls-ready)"
grep -qF "zt start --queued $queued_id" "$tmp/out/ls-ready.out" || fail "zt ls does not give the start command: $(out ls-ready)"
sed -n '/Queued work/,$p' "$tmp/out/ls-ready.out" | sed 's/^/    | /'
rm -f "$tmp/ana/tmux/claude.argv"
zt_as ana start-queued start --queued "$queued_id" --agent "$tmp/bin/claude"
want_code 0 start-queued
for _ in $(seq 1 50); do [[ -s $tmp/ana/tmux/claude.argv ]] && break; sleep 0.2; done
[[ -s $tmp/ana/tmux/claude.argv ]] || fail "the queued intent's agent did not start: $(out start-queued)"
new_session=$(sed -n 's/^ZENTRI_SESSION_ID=//p' "$tmp/ana/tmux/env")
[[ -n $new_session && $new_session != "$ana_session" ]] || fail "zt start --queued started no new session"
expect 200 GET "/v1/intents/$queued_id" "$admin" | jq -e --arg s "$new_session" '.status == "active" and .session_id == $s' >/dev/null ||
  fail "the queued intent is not active in the new session: $(cat "$tmp/body")"
echo "queue launches nothing, zt done on ana's session unblocks it, zt ls names it, and zt start --queued launches it"

# --- coordinator down --------------------------------------------------------------

echo "--- the coordinator goes away"
"${compose[@]}" stop server >/dev/null 2>&1
hook ben pre-down PreToolUse Edit "$(pre_edit_json ben src/third.go)"
want_code 0 pre-down
[[ $(decision pre-down) == deny ]] || fail "an edit went through with the coordinator down: $(out pre-down)"
grep -qi unreachable <<<"$(reason pre-down)" || fail "the outage denial does not say unreachable: $(reason pre-down)"
secs=$(cat "$tmp/out/pre-down.secs")
((secs >= 7 && secs <= 11)) || fail "the outage denial took ${secs}s, want about 8 and at most 10"
echo "    | $(reason pre-down) (${secs}s)"
in_agent ben sh -c 'printf "package src // down\n" >src/third.go'
start=$(date +%s)
code=0
in_agent ben env E2E_REPO_HOOK_LOG="$hook_log" git -c user.name=ben -c user.email=ben@example.invalid commit -qam "offline commit" \
  >"$tmp/out/commit-down.out" 2>"$tmp/out/commit-down.err" || code=$?
secs=$(($(date +%s) - start))
[[ $code == 0 ]] || fail "the commit failed with the coordinator down: $(cat "$tmp/out/commit-down.err")"
((secs <= 8)) || fail "the offline commit took ${secs}s, want the 5 s deadline"
echo "edits fail closed after about 8 s; the pre-commit hook fails open in ${secs}s"

# --- no token leaks ----------------------------------------------------------------

echo "--- no token leaks"
leaks=$(grep -rslE 'zt_[usairb]_[0-9A-Za-z]{20,}|ztinv_' "$tmp/out" "$tmp/ana/tmux" "$tmp/ben/tmux" "$(worktree ana)/.zentri" "$(worktree ben)/.zentri" || true)
[[ -z $leaks ]] || fail "a token reached zt output, hook output, the agent argv or env, or a kit file: $leaks"
[[ $("${compose[@]}" logs --no-color server | grep -cE 'zt_[usairb]_[0-9A-Za-z]{43}') == 1 ]] ||
  fail "the server log holds a token besides the bootstrap line"
echo "no token in any output, agent argv, agent environment, kit file, or server log line"

echo "PASS: e2e-m3"
