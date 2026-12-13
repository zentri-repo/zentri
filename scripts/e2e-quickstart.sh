#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
#
# End-to-end test of zt demo, zt quickstart and zt new, the way a new user
# runs them. Needs `make build` first, and a local Docker engine with Compose
# v2, git, python3 and Node 22 or later. It needs neither tmux nor a model.
#
# zt writes its own Compose files and picks its own ports, so this also checks
# that the embedded files work outside the repository. zt names its Compose
# projects zentri-demo and zentri-quickstart, so the test stops first if this
# machine already has a quickstart. It removes everything when it ends.
set -euo pipefail

cd "$(dirname "$0")/.."
zt=$PWD/bin/zt
image=${E2E_QUICKSTART_IMAGE:-zentri-server:e2e}

fail() {
  echo "FAIL: $*" >&2
  exit 1
}

[[ -x $zt ]] || fail "$zt is missing; run make build first"
for name in zentri-demo zentri-quickstart; do
  [[ -z $(docker volume ls -q --filter "name=${name}_") ]] || fail "this machine already has $name; delete it with zt first"
done

tmp=$(mktemp -d)
# Nothing of this machine's own config, state or keychain is read or written.
unset ZENTRI_PROJECT ZENTRI_AGENT ZENTRI_INVITE ZENTRI_SERVER ZENTRI_WORKTREE
export ZENTRI_CONFIG=$tmp/config.json XDG_STATE_HOME=$tmp/state XDG_DATA_HOME=$tmp/data ZENTRI_TOKEN_STORE=file
cleanup() {
  "$zt" quickstart delete --yes >/dev/null 2>&1 || true
  rm -rf "$tmp"
}
trap cleanup EXIT

# has TEXT WANT fails unless TEXT holds WANT.
has() { [[ $1 == *"$2"* ]] || fail "no \"$2\" in: $1"; }

if [[ -z ${E2E_QUICKSTART_IMAGE:-} ]]; then
  echo "--- image"
  ZENTRI_IMAGE=$image docker compose -p zentri-e2e-quickstart -f deploy/docker-compose.yml build server
fi
mkdir "$tmp/work"
cd "$tmp/work"

echo "--- zt demo"
out=$("$zt" demo --image "$image") || fail "zt demo: $out"
has "$out" "Stopped: active_duplicate of @ana's"
has "$out" "ben's agent edits settings.html: refused"
has "$out" "settings.html is held by @ana"
no_demo() {
  [[ -z $(docker ps -aq --filter label=com.docker.compose.project=zentri-demo) ]] || fail "zt demo left containers $1"
  [[ -z $(docker volume ls -q --filter name=zentri-demo_) ]] || fail "zt demo left its database $1"
}
[[ ! -e $ZENTRI_CONFIG ]] || fail "zt demo wrote the person's config"
no_demo "at its end"
echo "caught the duplicate and the file conflict, and left nothing"
# A background job of a script ignores SIGINT, so python3 sends it.
python3 - "$zt" "$image" <<'EOF' || fail "zt demo did not end cleanly after an interrupt"
import signal, subprocess, sys, time
demo = subprocess.Popen([sys.argv[1], "demo", "--image", sys.argv[2]], stdout=subprocess.DEVNULL, stderr=subprocess.PIPE, text=True)
time.sleep(2)
demo.send_signal(signal.SIGINT)
_, err = demo.communicate(timeout=90)
sys.exit(0 if demo.returncode == 1 and "interrupted" in err else err)
EOF
no_demo "after an interrupt"
echo "an interrupt leaves nothing either"

echo "--- zt quickstart"
out=$("$zt" quickstart --image "$image" --handle ana) || fail "zt quickstart: $out"
has "$out" "Logged you in as @ana"
has "$out" 'zt start "HELLO-1: '
[[ -f hello-world/index.html ]] || fail "no hello-world project"
out=$("$zt" quickstart --image "$image") || fail "a second zt quickstart: $out"
has "$out" "You are logged in as @ana"
has "$out" "Keeping "
echo "logged in, made the project, and a second run kept both"

echo "--- every template"
"$zt" new node-api >/dev/null || fail "zt new node-api"
"$zt" new python-cli >/dev/null || fail "zt new python-cli"
(cd node-api && npm test) >"$tmp/node.log" 2>&1 || fail "node-api tests: $(cat "$tmp/node.log")"
(cd python-cli && python3 -m unittest discover -s tests -t .) >"$tmp/python.log" 2>&1 || fail "python-cli tests: $(cat "$tmp/python.log")"
for dir in hello-world node-api python-cli; do
  [[ -z $(git -C "$dir" status --porcelain) ]] || fail "$dir has uncommitted files: $(git -C "$dir" status --porcelain)"
done
projects=$("$zt" projects ls)
for name in hello-world node-api python-cli; do has "$projects" "$name"; done
echo "node-api and python-cli pass their own tests, and their folders stay clean"

echo "--- stop, start, delete"
"$zt" quickstart stop >/dev/null || fail "zt quickstart stop"
"$zt" quickstart --image "$image" >/dev/null || fail "zt quickstart after a stop"
[[ $("$zt" projects ls) == "$projects" ]] || fail "a stop lost the projects"
"$zt" quickstart delete --yes >/dev/null || fail "zt quickstart delete"
[[ -z $(docker volume ls -q --filter name=zentri-quickstart_) ]] || fail "zt quickstart delete left the database"
"$zt" projects ls >/dev/null 2>&1 && fail "zt is still logged in after the delete"
[[ -f hello-world/index.html ]] || fail "zt quickstart delete removed a project folder"
echo "a stop keeps the data, and a delete removes it with the login"

echo "PASS"
