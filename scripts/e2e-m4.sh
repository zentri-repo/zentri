#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
#
# M4 end-to-end test: the collision scenario of ADR-0008, section 5, through
# the real CLI, the real hooks, and the merge check Action's check.sh against
# a fake GitHub API.
# Needs `make build` first, and a local Docker engine with Compose v2, git,
# curl, jq, openssl and python3. It needs neither tmux, nor a model, nor an
# agent: it uses the local-dev launcher with a fake tmux and a fake claude,
# since CI has no OpenShell gateway.
#
# 1. ana starts an intent. ben starts a near-duplicate and runs it anyway.
# 2. ana's pre-edit hook claims auth/login.go. ben's is denied and names ana.
#    ben writes the file from the shell and commits.
# 3. The check passes ana's branch, fails ben's with unclaimed, held and
#    duplicate, and fails a person's branch that touches the file with held.
# 4. ana ends her session. ben's hook now claims the file, and his branch
#    passes.
#
# One step cannot happen as written offline. ben's prompt is another user's
# near-duplicate of ana's, and without the LLM judge the coordinator offers
# him only join_as_watcher or escalate for an active duplicate. So ben's
# prompt names a different ticket, which registers as partial_overlap and
# may run anyway, and the test then records in SQL the class a judged
# registration stores: active_duplicate. Everything is removed at the end.
set -euo pipefail

cd "$(dirname "$0")/.."
root=$PWD

# scripts/demo-record.sh runs this under its own project, image and ports.
project=${E2E_M4_PROJECT:-zentri-e2e-m4}
image=${E2E_M4_IMAGE:-zentri-server:e2e}
export ZENTRI_IMAGE=$image
export ZENTRI_PORT=${E2E_M4_PORT:-18084}
export POSTGRES_PORT=${E2E_M4_POSTGRES_PORT:-15436}
POSTGRES_PASSWORD=$(openssl rand -hex 24)
ZENTRI_APP_DB_PASSWORD=$(openssl rand -hex 24)
export POSTGRES_PASSWORD ZENTRI_APP_DB_PASSWORD
# Offline mode, whatever deploy/.env says: no embedding service and no LLM.
export ZENTRI_EMBEDDER=hash ZENTRI_EMBED_BASE_URL='' ZENTRI_EMBED_MODEL='' ZENTRI_LLM_BASE_URL='' ZENTRI_LLM_MODEL='' ZENTRI_DATA_KEY_FILE=''
compose=(docker compose -p "$project" -f deploy/docker-compose.yml)
base="http://127.0.0.1:${ZENTRI_PORT}"
zt="$root/bin/zt"
check_sh="$root/integrations/github-check/check.sh"
[[ -x $zt ]] || {
  echo "FAIL: $zt is missing; run make build first" >&2
  exit 1
}
command -v python3 >/dev/null || {
  echo "FAIL: python3 runs the fake GitHub API; install it" >&2
  exit 1
}
unset TMUX ZENTRI_PROJECT ZENTRI_AGENT ZENTRI_INVITE ZENTRI_CONFIG ZENTRI_SESSION_TOKEN GIT_CONFIG_COUNT
# The run's tokens go in its throwaway config files, never in this machine's
# OS keychain (ADR-0016).
export ZENTRI_TOKEN_STORE=file

tmp=$(mktemp -d)
gh_pid=''
cleanup() {
  if [[ -n $gh_pid ]]; then
    kill "$gh_pid" 2>/dev/null || true
    wait "$gh_pid" 2>/dev/null || true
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
# A curl that records its argv before it runs the real one. check.sh runs
# with it first on PATH, so the test sees every argv the Action passes.
real_curl=$(command -v curl)
mkdir -p "$tmp/spy"
cat >"$tmp/spy/curl" <<EOF
#!/bin/sh
printf '%s\n' "\$*" >>"$tmp/out/check-curl.argv"
exec "$real_curl" "\$@"
EOF
chmod 0755 "$tmp/bin/tmux" "$tmp/bin/claude" "$tmp/spy/curl"

# The fake GitHub API serves GET /repos/acme/app/pulls/N/files from
# gh/pulls/N.json, paginated the way GitHub does it. It answers 401 unless
# the request carries the token in gh/token, and logs each request without
# its headers.
mkdir -p "$tmp/gh/pulls"
cat >"$tmp/gh/fake.py" <<'EOF'
import http.server, json, os, sys, urllib.parse

root = sys.argv[1]
with open(os.path.join(root, "token")) as f:
    token = f.read().strip()


class Handler(http.server.BaseHTTPRequestHandler):
    def log_message(self, *args):
        pass

    def reply(self, status, body):
        data = json.dumps(body).encode()
        self.send_response(status)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(data)))
        self.end_headers()
        self.wfile.write(data)

    def do_GET(self):
        url = urllib.parse.urlsplit(self.path)
        query = urllib.parse.parse_qs(url.query)
        authorized = self.headers.get("Authorization") == "Bearer " + token
        versioned = self.headers.get("X-GitHub-Api-Version") == "2022-11-28"
        with open(os.path.join(root, "requests.log"), "a") as log:
            log.write("%s %s auth=%s version=%s\n" % (url.path, url.query, authorized, versioned))
        if not authorized:
            return self.reply(401, {"message": "Bad credentials"})
        parts = url.path.split("/")
        if len(parts) != 7 or parts[1:5] != ["repos", "acme", "app", "pulls"] or parts[6] != "files" or not parts[5].isdigit():
            return self.reply(404, {"message": "Not Found"})
        listing = os.path.join(root, "pulls", parts[5] + ".json")
        if not os.path.exists(listing):
            return self.reply(404, {"message": "Not Found"})
        with open(listing) as f:
            files = json.load(f)
        per_page = min(int(query.get("per_page", ["30"])[0]), 100)
        page = int(query.get("page", ["1"])[0])
        self.reply(200, files[(page - 1) * per_page:page * per_page])


server = http.server.ThreadingHTTPServer(("127.0.0.1", 0), Handler)
with open(os.path.join(root, "port.tmp"), "w") as f:
    f.write(str(server.server_address[1]))
os.rename(os.path.join(root, "port.tmp"), os.path.join(root, "port"))
server.serve_forever()
EOF
gh_token="ghs_$(openssl rand -hex 18)"
(umask 077 && printf '%s\n' "$gh_token" >"$tmp/gh/token")
python3 -I "$tmp/gh/fake.py" "$tmp/gh" 2>"$tmp/out/fake-github.err" &
gh_pid=$!
for _ in $(seq 1 50); do [[ -s $tmp/gh/port ]] && break; sleep 0.1; done
[[ -s $tmp/gh/port ]] || fail "the fake GitHub API did not start: $(cat "$tmp/out/fake-github.err")"
gh_base="http://127.0.0.1:$(cat "$tmp/gh/port")"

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
# its stdout, stderr and exit code in $tmp/out/NAME.*.
hook() {
  local user=$1 name=$2 event=$3 tool=$4 json=$5 code=0
  in_agent "$user" run_hook "$event" "$tool" <<<"$json" >"$tmp/out/$name.out" 2>"$tmp/out/$name.err" || code=$?
  echo "$code" >"$tmp/out/$name.code"
}

# pre_edit_json USER PATH prints Claude Code's PreToolUse input for an Edit.
pre_edit_json() {
  local wt
  wt=$(worktree "$1")
  jq -cn --arg cwd "$wt" --arg file "$wt/$2" '{session_id: "e2e", cwd: $cwd, hook_event_name: "PreToolUse",
    permission_mode: "default", tool_name: "Edit", tool_use_id: "toolu_e2e",
    tool_input: {file_path: $file, old_string: "a", new_string: "b", replace_all: false}}'
}

# decision and reason NAME print what a hook printed. A hook that allows
# prints nothing, which is no decision.
decision() {
  local d
  d=$(jq -r '.hookSpecificOutput.permissionDecision // "none"' "$tmp/out/$1.out" 2>/dev/null || true)
  echo "${d:-none}"
}
reason() { jq -r '.hookSpecificOutput.permissionDecisionReason // ""' "$tmp/out/$1.out" 2>/dev/null || true; }

# claims SESSION TOKEN prints the paths the session holds.
claims() { expect 200 GET "/v1/sessions/$1/claims" "$2" | jq -c '[.claims[].path]'; }

# --- the pull requests and the Action -------------------------------------------

# pull N DIR BASE writes what the fake GitHub API lists for pull request N:
# the files DIR's HEAD changes since it left BASE.
pull() {
  git -C "$2" diff --name-only -z "$3...HEAD" | jq -Rs 'split("\u0000") | map(select(length > 0) | {filename: ., status: "modified"})' \
    >"$tmp/gh/pulls/$1.json"
}

# check NAME N HEAD_REF DIR [HEAD_REPO] runs the Action's check.sh as a
# pull_request_target job for pull request N would, with DIR's HEAD as the
# head commit. It saves the job's output, summary and exit code under NAME.
check() {
  local name=$1 n=$2 ref=$3 dir=$4 head_repo=${5:-acme/app} code=0 sha files
  sha=$(git -C "$dir" rev-parse HEAD)
  files=$(jq length "$tmp/gh/pulls/$n.json")
  jq -n --argjson n "$n" --argjson files "$files" --arg ref "$ref" --arg sha "$sha" --arg head_repo "$head_repo" '{
      action: "synchronize", number: $n,
      pull_request: {number: $n, changed_files: $files, draft: false,
        head: {ref: $ref, sha: $sha, repo: {full_name: $head_repo}},
        base: {ref: "main", repo: {full_name: "acme/app"}}},
      repository: {full_name: "acme/app"}}' >"$tmp/gh/event-$name.json"
  : >"$tmp/out/$name.summary"
  (
    # Tokens reach check.sh through the environment, as action.yml passes
    # them, never through argv.
    export ZENTRI_URL=$base ZENTRI_PROJECT_ID=$project_id ZENTRI_TOKEN=$check_token GITHUB_TOKEN=$gh_token
    export GITHUB_API_URL=$gh_base GITHUB_EVENT_PATH="$tmp/gh/event-$name.json" GITHUB_STEP_SUMMARY="$tmp/out/$name.summary"
    export PATH="$tmp/spy:$PATH"
    bash "$check_sh"
  ) >"$tmp/out/$name.out" 2>"$tmp/out/$name.err" </dev/null || code=$?
  echo "$code" >"$tmp/out/$name.code"
}
summary() { cat "$tmp/out/$1.summary"; }
show_summary() { sed -n '3,$p' "$tmp/out/$1.summary" | grep -v '^$' | sed 's/^/    | /'; }
want_in_summary() {
  grep -qF -- "$2" "$tmp/out/$1.summary" || fail "$1: the summary does not say $2: $(summary "$1") $(out "$1")"
}

# --- coordinator, project, engineers ------------------------------------------

echo "--- compose up (offline: hash embedder, no LLM)"
"${compose[@]}" up --build --wait --wait-timeout 180 postgres server
for _ in $(seq 1 30); do curl -fsS "$base/readyz" >/dev/null 2>&1 && break; sleep 1; done
curl -fsS "$base/readyz" | grep -q '"status":"ready"' || fail "/readyz is not ready"
admin=$("${compose[@]}" logs --no-color server | grep -oE 'zt_a_[0-9A-Za-z]{43}' | head -n1 || true)
[[ -n $admin ]] || fail "the server did not print a bootstrap admin token"

project_id=$(expect 201 POST /v1/projects "$admin" '{"name":"demo"}' | jq -r .id)
# The 5 s dedup window refuses run_anyway for a near copy registered moments
# earlier. Turn it off, so ben may run anyway however fast this script runs.
expect 200 PUT "/v1/projects/$project_id/intent-thresholds" "$admin" '{"dedup_window_ms":0}' |
  jq -e '.effective.dedup_window_ms == 0' >/dev/null || fail "could not turn the dedup window off"
check_token=$(expect 201 POST /v1/integration-tokens "$admin" '{"label":"e2e-merge-check","scope":"checks:read"}' | jq -r .token)
[[ $check_token =~ ^zt_i_[0-9A-Za-z]{43}$ ]] || fail "the integration token has an unexpected shape"

git init -q "$tmp/origin"
mkdir -p "$tmp/origin/auth" "$tmp/origin/docs"
printf 'package auth\n\n// Login checks a password.\nfunc Login() {}\n' >"$tmp/origin/auth/login.go"
printf 'package auth\n' >"$tmp/origin/auth/session.go"
printf '# app\n' >"$tmp/origin/docs/README.md"
git -C "$tmp/origin" add -A
git -C "$tmp/origin" commit -q -m init
for user in ana ben; do
  mkdir -p "$tmp/$user"
  git clone -q "$tmp/origin" "$tmp/$user/repo"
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
echo "project demo, an integration token with checks:read, a fake GitHub API on $gh_base, and ana and ben logged in"

# --- 1. intents -------------------------------------------------------------------

task_a="ENG-401: fix the login session timeout in auth/login.go"
task_b="ENG-402: login sessions time out too soon in auth/login.go"

echo "--- 1. ana starts $task_a"
zt_as ana start-ana start "$task_a" --agent "$tmp/bin/claude"
want_code 0 start-ana
for _ in $(seq 1 50); do [[ -s $tmp/ana/tmux/claude.argv ]] && break; sleep 0.2; done
[[ -s $tmp/ana/tmux/claude.argv ]] || fail "ana's agent did not start: $(out start-ana)"
ana_session=$(agent_env ana ZENTRI_SESSION_ID)
ana_intent=$(agent_env ana ZENTRI_INTENT_ID)
ana_token=$(cat "$(agent_env ana ZENTRI_SESSION_TOKEN_FILE)")
expect 200 GET "/v1/intents/$ana_intent" "$admin" | jq -e '.class == "new" and .status == "active"' >/dev/null ||
  fail "ana's intent: $(cat "$tmp/body")"

echo "--- 1. ben starts a near-duplicate: $task_b"
zt_as ben overlap-ben start "$task_b" --agent "$tmp/bin/claude"
want_code 2 overlap-ben
for word in partial_overlap ana run_anyway; do
  grep -q -- "$word" <<<"$(out overlap-ben)" || fail "ben's start does not mention $word: $(out overlap-ben)"
done
zt_as ben start-ben start "$task_b" --resolution run_anyway --agent "$tmp/bin/claude"
want_code 0 start-ben
for _ in $(seq 1 50); do [[ -s $tmp/ben/tmux/claude.argv ]] && break; sleep 0.2; done
[[ -s $tmp/ben/tmux/claude.argv ]] || fail "ben's agent did not start: $(out start-ben)"
ben_session=$(agent_env ben ZENTRI_SESSION_ID)
ben_intent=$(agent_env ben ZENTRI_INTENT_ID)
ben_token=$(cat "$(agent_env ben ZENTRI_SESSION_TOKEN_FILE)")
[[ $ben_intent =~ $uuid_re && $ana_intent =~ $uuid_re ]] || fail "the intent IDs are not UUIDs"
expect 200 GET "/v1/intents/$ben_intent" "$admin" |
  jq -e --arg a "$ana_intent" '.class == "partial_overlap" and .resolution == "run_anyway" and .matched_intent_id == $a and .status == "active"' >/dev/null ||
  fail "ben's intent: $(cat "$tmp/body")"
echo "ben is offered run_anyway against ana's intent and runs anyway"

# Deviation from ADR-0008, section 5. With the LLM judge, this pair reads as
# a duplicate, and a judged duplicate may run anyway. Offline, the judge
# never runs, so the test records the judge's class on ben's registration.
# Nothing else in the row changes: the resolution and the match stay as the
# coordinator stored them.
# shellcheck disable=SC2016 # the container's shell expands its own variables
updated=$(printf "UPDATE intents SET class = 'active_duplicate' WHERE id = '%s' AND class = 'partial_overlap' AND resolution = 'run_anyway' AND matched_intent_id = '%s' RETURNING id;\n" "$ben_intent" "$ana_intent" |
  "${compose[@]}" exec -T postgres sh -c 'psql -U "$POSTGRES_USER" -d "$POSTGRES_DB" -v ON_ERROR_STOP=1 -tAq')
[[ $updated == "$ben_intent" ]] || fail "could not record the judge's class on ben's intent: $updated"
expect 200 GET "/v1/intents/$ben_intent" "$admin" | jq -e '.class == "active_duplicate" and .resolution == "run_anyway"' >/dev/null ||
  fail "ben's intent after the update: $(cat "$tmp/body")"
echo "deviation: offline there is no LLM judge, so SQL sets ben's intent to active_duplicate, as a judged registration stores it"

# --- 2. claims --------------------------------------------------------------------

echo "--- 2. ana's pre-edit hook claims auth/login.go"
hook ana pre-ana PreToolUse Edit "$(pre_edit_json ana auth/login.go)"
want_code 0 pre-ana
[[ $(decision pre-ana) == none ]] || fail "ana's edit got a permission decision: $(out pre-ana)"
[[ $(claims "$ana_session" "$ana_token") == '["auth/login.go"]' ]] || fail "ana does not hold auth/login.go: $(cat "$tmp/body")"
in_agent ana sh -c 'printf "package auth\n\n// Login checks a password and renews the session.\nfunc Login() {}\n" >auth/login.go'
in_agent ana git -c user.name=ana -c user.email=ana@example.invalid commit -qam "ana fixes the session timeout" \
  >"$tmp/out/commit-ana.out" 2>"$tmp/out/commit-ana.err" || fail "ana's commit failed: $(cat "$tmp/out/commit-ana.err")"

echo "--- 2. ben's pre-edit hook on auth/login.go"
hook ben pre-ben PreToolUse Edit "$(pre_edit_json ben auth/login.go)"
want_code 0 pre-ben
[[ $(decision pre-ben) == deny ]] || fail "ben's edit of ana's file was not denied: $(out pre-ben)"
grep -q ana <<<"$(reason pre-ben)" || fail "the denial does not name ana: $(reason pre-ben)"
reason pre-ben | sed 's/^/    | /'
[[ $(claims "$ben_session" "$ben_token") == '[]' ]] || fail "ben holds a claim after the denial: $(cat "$tmp/body")"

echo "--- 2. ben writes it from the shell and commits"
in_agent ben sh -c 'printf "package auth\n\n// Login checks a password; sessions last longer.\nfunc Login() {}\n" >auth/login.go'
code=0
in_agent ben git -c user.name=ben -c user.email=ben@example.invalid commit -qam "ben extends the session" \
  >"$tmp/out/commit-ben.out" 2>"$tmp/out/commit-ben.err" || code=$?
[[ $code == 0 ]] || fail "ben's commit was blocked: $(cat "$tmp/out/commit-ben.err")"
grep -q ana "$tmp/out/commit-ben.err" || fail "ben's pre-commit hook did not warn that ana holds the file: $(cat "$tmp/out/commit-ben.err")"
echo "the hook denies ben and names ana; the shell write and the commit go through with a warning"

# --- 3. the merge check ---------------------------------------------------------------

ana_wt=$(worktree ana)
ben_wt=$(worktree ben)
ana_branch=$(git -C "$ana_wt" rev-parse --abbrev-ref HEAD)
ben_branch=$(git -C "$ben_wt" rev-parse --abbrev-ref HEAD)
[[ $ana_branch == zentri/*-"${ana_session: -8}" ]] || fail "ana's branch $ana_branch does not end in her session ID"
[[ $ben_branch == zentri/*-"${ben_session: -8}" ]] || fail "ben's branch $ben_branch does not end in his session ID"

# A person's branch, with no session: it touches auth/login.go and adds 120
# notes, so GitHub lists its 121 files on two pages.
git clone -q "$tmp/origin" "$tmp/human"
git -C "$tmp/human" checkout -q -b fix/login-comment
printf 'package auth\n\n// Login checks a password. See docs/notes.\nfunc Login() {}\n' >"$tmp/human/auth/login.go"
mkdir -p "$tmp/human/docs/notes"
for i in $(seq -w 1 120); do printf 'note %s\n' "$i" >"$tmp/human/docs/notes/$i.md"; done
git -C "$tmp/human" add -A
git -C "$tmp/human" commit -q -m "document the login flow"

pull 1 "$ana_wt" main
pull 2 "$ben_wt" main
pull 3 "$tmp/human" main
pull 4 "$ben_wt" main
[[ $(jq -c '[.[].filename]' "$tmp/gh/pulls/2.json") == '["auth/login.go"]' ]] || fail "ben's branch changes $(cat "$tmp/gh/pulls/2.json")"
[[ $(jq length "$tmp/gh/pulls/3.json") == 121 ]] || fail "the person's branch changes $(jq length "$tmp/gh/pulls/3.json") files, want 121"

echo "--- 3. the check on ana's branch $ana_branch"
check check-ana 1 "$ana_branch" "$ana_wt"
want_code 0 check-ana
want_in_summary check-ana "Zentri merge check passed."
want_in_summary check-ana "is session \`$ana_session\` of ana"
show_summary check-ana

# The auto-merge eligibility check (ADR-0022) shares check.sh. It is off
# until a lead turns it on, so it fails even where the merge check passes.
echo "--- 3. the auto-merge eligibility check on ana's branch"
ZENTRI_CHECK=automerge check check-ana-automerge 1 "$ana_branch" "$ana_wt"
want_code 1 check-ana-automerge
want_in_summary check-ana-automerge "## Zentri auto-merge eligibility"
want_in_summary check-ana-automerge "Zentri: not eligible for auto-merge."
want_in_summary check-ana-automerge "**disabled**"

echo "--- 3. the check on ben's branch $ben_branch"
check check-ben 2 "$ben_branch" "$ben_wt"
want_code 1 check-ben
want_in_summary check-ben "Zentri merge check failed."
# shellcheck disable=SC2016 # the backquotes are Markdown
want_in_summary check-ben '**unclaimed** `auth/login.go`: the session never claimed it.'
want_in_summary check-ben "**held** \`auth/login.go\`: session \`$ana_session\` of ana holds it."
want_in_summary check-ben "**duplicate**: intent \`$ben_intent\` ran anyway against intent \`$ana_intent\`, which is still active."
show_summary check-ben
# The verdict as the endpoint returns it, for the exact rules.
body=$(jq -n --arg ref "$ben_branch" --arg sha "$(git -C "$ben_wt" rev-parse HEAD)" \
  '{head_ref: $ref, head_sha: $sha, base_ref: "main", pull_request: 2, files: ["auth/login.go"]}')
expect 200 POST "/v1/projects/$project_id/merge-check" "$check_token" "$body" |
  jq -e --arg a "$ana_session" --arg b "$ben_session" '.conclusion == "failure" and .session_id == $b and
    ([.findings[].rule] | sort) == ["duplicate", "held", "unclaimed"] and
    ([.findings[] | select(.rule == "held" or .rule == "duplicate") | .session_id] | unique) == [$a]' >/dev/null ||
  fail "the endpoint's verdict on ben's branch: $(cat "$tmp/body")"
# Session tokens are refused, so an agent cannot probe its own gate.
expect 403 POST "/v1/projects/$project_id/merge-check" "$ben_token" "$body" >/dev/null

echo "--- 3. the check on a person's branch fix/login-comment"
check check-human 3 fix/login-comment "$tmp/human"
want_code 1 check-human
want_in_summary check-human "is not a Zentri session branch"
want_in_summary check-human "**held** \`auth/login.go\`: session \`$ana_session\` of ana holds it."
want_in_summary check-human "Checked 121 files."
if grep -qF '**unclaimed**' "$tmp/out/check-human.summary"; then fail "a person's branch was checked for claims: $(summary check-human)"; fi
show_summary check-human
pages=$(grep -c '^/repos/acme/app/pulls/3/files ' "$tmp/gh/requests.log" || true)
[[ $pages == 2 ]] || fail "check.sh read $pages pages of 121 files, want 2: $(cat "$tmp/gh/requests.log")"
grep -q '^/repos/acme/app/pulls/3/files per_page=100&page=2 auth=True version=True$' "$tmp/gh/requests.log" ||
  fail "check.sh did not ask for page 2 with the token: $(cat "$tmp/gh/requests.log")"

echo "--- 3. the check on ben's branch pushed from a fork"
check check-fork 4 "$ben_branch" "$ben_wt" mallory/app
want_code 1 check-fork
want_in_summary check-fork "must come from this repository, not a fork"
if grep -q '/pulls/4/' "$tmp/gh/requests.log"; then fail "check.sh listed a fork's session branch before refusing it"; fi
echo "ana's branch passes; ben's fails with unclaimed, held and duplicate; the person's fails with held after two pages; a fork may not use a session branch"

# --- 4. ana ends her session ------------------------------------------------------------

echo "--- 4. ana ends her session"
zt_as ana done-ana "done" "$ana_session"
want_code 0 done-ana
expect 200 GET "/v1/intents/$ana_intent" "$admin" | jq -e '.status == "done"' >/dev/null || fail "ana's intent after done: $(cat "$tmp/body")"
hook ben pre-ben-again PreToolUse Edit "$(pre_edit_json ben auth/login.go)"
want_code 0 pre-ben-again
[[ $(decision pre-ben-again) == none ]] || fail "ben's edit is still denied after ana ended: $(out pre-ben-again)"
[[ $(claims "$ben_session" "$ben_token") == '["auth/login.go"]' ]] || fail "ben does not hold auth/login.go: $(cat "$tmp/body")"

echo "--- 4. the check runs again on ben's branch"
check check-ben-again 2 "$ben_branch" "$ben_wt"
want_code 0 check-ben-again
want_in_summary check-ben-again "Zentri merge check passed."
show_summary check-ben-again
check check-human-again 3 fix/login-comment "$tmp/human"
want_code 1 check-human-again
want_in_summary check-human-again "**held** \`auth/login.go\`: session \`$ben_session\` of ben holds it."
echo "ben's hook claims the file, his branch passes, and the person's branch is now held by ben"

# --- the Action keeps its tokens out of argv and the log ---------------------------------

echo "--- no token leaks"
[[ -s $tmp/out/check-curl.argv ]] || fail "check.sh did not run curl through the spy"
if grep -qvE ' -H @' "$tmp/out/check-curl.argv"; then fail "a curl call from check.sh sends no header file: $(cat "$tmp/out/check-curl.argv")"; fi
grep -q '^::stop-commands::[0-9a-f]\{32\}$' "$tmp/out/check-ben.out" || fail "check.sh printed the summary with workflow commands on"
for secret in "$check_token" "$gh_token" "$admin" "$ana_token" "$ben_token"; do
  leaks=$(grep -rslF -- "$secret" "$tmp/out" "$tmp/gh/requests.log" "$tmp/ana/tmux" "$tmp/ben/tmux" || true)
  [[ -z $leaks ]] || fail "a token reached curl's argv, check.sh's output or summary, or the agent's files: $leaks"
done
leaks=$(grep -rslE 'zt_[usairb]_[0-9A-Za-z]{20,}|ztinv_|ghs_[0-9a-f]{36}' "$tmp/out" "$tmp/gh/requests.log" || true)
[[ -z $leaks ]] || fail "a token reached the output: $leaks"
[[ $("${compose[@]}" logs --no-color server | grep -cE 'zt_[usairb]_[0-9A-Za-z]{43}') == 1 ]] ||
  fail "the server log holds a token besides the bootstrap line"
echo "check.sh passes tokens to curl only in header files; no token in curl's argv, the job output, the summary, or the server log"

echo "PASS: e2e-m4"
