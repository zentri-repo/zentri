#!/bin/sh
# SPDX-License-Identifier: Apache-2.0
#
# zentri-stub-agent is the scripted agent of the stub image, which
# scripts/e2e-openshell.sh runs. It needs no model and no vendor key.
# `zentri sandbox run` starts it in the agent's clone, as it starts any agent.
# It:
#   1. writes a report to /tmp/zentri-stub/report: where it runs, its
#      arguments, and whether a session token is in its environment;
#   2. sends the pre-edit hook a Claude Code Edit of stub.txt, which claims
#      the file, then writes and commits the file;
#   3. waits up to ZENTRI_STUB_WAIT seconds (default 600) for
#      .zentri/uploads/finish, which `zt upload` puts there, then commits a
#      copy of it and exits.
set -eu

out=/tmp/zentri-stub
mkdir -p "$out"
chmod 0700 "$out"
report=$out/report
: >"$report"
log() { printf '%s\n' "$*" >>"$report"; }

# The launcher passes the host's git identity; a host without one gets this.
: "${GIT_AUTHOR_NAME:=zentri-stub-agent}" "${GIT_AUTHOR_EMAIL:=stub@zentri.invalid}"
: "${GIT_COMMITTER_NAME:=$GIT_AUTHOR_NAME}" "${GIT_COMMITTER_EMAIL:=$GIT_AUTHOR_EMAIL}"
export GIT_AUTHOR_NAME GIT_AUTHOR_EMAIL GIT_COMMITTER_NAME GIT_COMMITTER_EMAIL

log "pwd=$PWD"
log "args=$*"
if env | grep -qE '(zt_[usairb]_|ztinv_)[A-Za-z0-9_-]{8}'; then log token_in_env=yes; else log token_in_env=no; fi

# The clone's path is /sandbox/<name> with no character that JSON escapes.
file=$PWD/stub.txt
code=0
printf '{"session_id":"stub","cwd":"%s","hook_event_name":"PreToolUse","tool_name":"Edit","tool_input":{"file_path":"%s"}}\n' "$PWD" "$file" |
  /usr/local/bin/zentri hook claude-code pre-edit >"$out/hook.out" 2>"$out/hook.err" || code=$?
log "hook=$code"
echo "written by zentri-stub-agent" >"$file"
git add stub.txt
git commit -q -m "stub: write stub.txt"
log committed=stub.txt

wait=${ZENTRI_STUB_WAIT:-600}
i=0
while [ ! -f .zentri/uploads/finish ]; do
  i=$((i + 1))
  if [ "$i" -gt "$wait" ]; then
    log finish=timeout
    exit 1
  fi
  sleep 1
done
cp .zentri/uploads/finish finish.txt
git add finish.txt
git commit -q -m "stub: finish"
log committed=finish.txt
