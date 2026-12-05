#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
#
# The Zentri merge check for one pull request, as ADR-0008 section 4 decides
# (docs/adr/0008-sandbox-launcher-and-merge-check.md), or with
# ZENTRI_CHECK=automerge the auto-merge eligibility check of ADR-0022. action.yml runs it on
# pull_request_target. It never checks out or runs code from the pull
# request. It reads the event with jq, lists the pull request's files through
# the REST API, asks the coordinator for a verdict, writes the verdict to
# $GITHUB_STEP_SUMMARY, and exits 1 unless the verdict is success.
#
# Environment:
#   ZENTRI_URL           coordinator base URL: https, or http on a loopback host
#   ZENTRI_PROJECT_ID    the Zentri project ID
#   ZENTRI_TOKEN         integration token with the checks:read scope
#   ZENTRI_CHECK         merge (the default) or automerge, the auto-merge
#                        eligibility check of ADR-0022
#   GITHUB_TOKEN         token that can read the pull request's files
#   GITHUB_EVENT_PATH    the pull_request_target event, set by Actions
#   GITHUB_API_URL       set by Actions; defaults to https://api.github.com
#   GITHUB_STEP_SUMMARY  set by Actions; the summary is skipped when unset
#
# Every value from the event or the coordinator is untrusted. Values reach
# curl and jq as arguments or files, never as code. Tokens reach curl only
# through header files that only this user can read, so they stay out of
# argv, the log, and the summary.
set -euo pipefail
umask 077

# GitHub lists at most 3000 files for a pull request, and the coordinator
# takes at most 3000.
max_files=3000
per_page=100

step_summary=${GITHUB_STEP_SUMMARY:-/dev/null}

# The two checks share everything but the route, the title, and the name of
# the omitted count.
case ${ZENTRI_CHECK:-merge} in
  merge) title='Zentri merge check' route=merge-check omitted_field=findings_omitted ;;
  automerge) title='Zentri auto-merge eligibility' route=automerge-check omitted_field=reasons_omitted ;;
  *)
    printf '::error title=Zentri merge check::ZENTRI_CHECK must be merge or automerge.\n' >&2
    exit 1
    ;;
esac

# fail reports an error that is not a verdict. Its text is the script's own,
# never a value from the event or a response.
fail() {
  printf '::error title=%s::%s\n' "$title" "$1" >&2
  printf '## %s\n\nThe check could not run: %s\n' "$title" "$1" >>"$step_summary"
  exit 1
}

for v in ZENTRI_URL ZENTRI_PROJECT_ID ZENTRI_TOKEN GITHUB_TOKEN GITHUB_EVENT_PATH; do
  if [ -z "${!v:-}" ]; then
    fail "$v is not set."
  fi
done
for tool in curl jq; do
  command -v "$tool" >/dev/null || fail "$tool is not installed."
done

# base_url checks a base URL the way the zt CLI does: https, or plain http
# only on a loopback host. It refuses credentials in the URL and drops a
# trailing slash.
base_url() {
  local name=$1 url=$2 rest host
  case $url in
    https://*) rest=${url#https://} ;;
    http://*) rest=${url#http://} ;;
    *) fail "$name must be an https URL." ;;
  esac
  rest=${rest%%/*}
  case $rest in
    *@*) fail "$name must not hold credentials." ;;
    '') fail "$name has no host." ;;
  esac
  if [[ $url == http://* ]]; then
    if [[ $rest == \[* ]]; then
      host=${rest%%]*}
      host=${host#[}
    else
      host=${rest%%:*}
    fi
    if ! [[ $host == localhost || $host == ::1 || $host =~ ^127\.[0-9]{1,3}\.[0-9]{1,3}\.[0-9]{1,3}$ ]]; then
      fail "$name may use plain http only on a loopback host; use https."
    fi
  fi
  printf '%s' "${url%/}"
}

coordinator_url=$(base_url ZENTRI_URL "$ZENTRI_URL")
api_url=$(base_url GITHUB_API_URL "${GITHUB_API_URL:-https://api.github.com}")

uuid_re='^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$'
[[ $ZENTRI_PROJECT_ID =~ $uuid_re ]] || fail "ZENTRI_PROJECT_ID is not a project ID."

# A token with a line break would add a header of its own.
for v in ZENTRI_TOKEN GITHUB_TOKEN; do
  case ${!v} in
    *[$'\r\n']*) fail "$v holds a line break." ;;
  esac
done

work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

# Header files are written by printf, a builtin, so the tokens never appear
# in a process's argv. umask 077 makes them 0600.
printf 'Authorization: Bearer %s\nAccept: application/vnd.github+json\nX-GitHub-Api-Version: 2022-11-28\n' \
  "$GITHUB_TOKEN" >"$work/github.headers"
printf 'Authorization: Bearer %s\nContent-Type: application/json\nAccept: application/json\n' \
  "$ZENTRI_TOKEN" >"$work/zentri.headers"

# request runs curl without ~/.curlrc and without following redirects, so a
# token is sent only to the host it was meant for. It prints the HTTP status.
request() {
  curl -q -sS --proto '=https,http' --max-time 30 --connect-timeout 10 --retry 2 \
    -o "$work/response" -w '%{http_code}' "$@"
}

event=$GITHUB_EVENT_PATH
[ -r "$event" ] || fail "GITHUB_EVENT_PATH is not readable."
jq -e '.pull_request | type == "object"' "$event" >/dev/null 2>&1 ||
  fail "the event has no pull request; run this on pull_request_target."

field() {
  jq -r "$1" "$event"
}
number=$(field '.pull_request.number // ""')
head_ref=$(field '.pull_request.head.ref // ""')
head_sha=$(field '.pull_request.head.sha // ""')
base_ref=$(field '.pull_request.base.ref // ""')
changed=$(field '.pull_request.changed_files // ""')
repo=$(field '.repository.full_name // ""')
head_repo=$(field '.pull_request.head.repo.full_name // ""')
base_repo=$(field '.pull_request.base.repo.full_name // ""')

[[ $number =~ ^[1-9][0-9]{0,9}$ ]] || fail "the event has no pull request number."
[[ $changed =~ ^[0-9]{1,10}$ ]] || fail "the event does not say how many files changed."
[[ $repo =~ ^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$ ]] || fail "the event has no repository name."
[ -n "$head_ref" ] && [ -n "$base_ref" ] || fail "the event has no head or base branch."
[[ $head_sha =~ ^([0-9a-f]{40}|[0-9a-f]{64})$ ]] || fail "the event has no head commit."

# A session pushes its branch to this repository. A fork could name its
# branch after a session to borrow that session's claims, so a session
# branch from another repository fails before the coordinator is asked.
case $head_ref in
  zentri/* | refs/heads/zentri/*)
    if [ "$head_repo" != "$base_repo" ]; then
      fail "a zentri/ session branch must come from this repository, not a fork."
    fi
    ;;
esac

if [ "$changed" -gt "$max_files" ]; then
  fail "the pull request changes $changed files; the check reads at most $max_files."
fi

# List the files, 100 a page, until a page comes back short. A rename sends
# its old path too, since moving a file away changes it.
page=1
listed=0
while :; do
  if [ $((page * per_page)) -gt $((max_files + per_page)) ]; then
    fail "GitHub listed more than $max_files files."
  fi
  status=$(request -H "@$work/github.headers" \
    "$api_url/repos/$repo/pulls/$number/files?per_page=$per_page&page=$page") ||
    fail "listing the pull request's files failed."
  [ "$status" = 200 ] || fail "listing the pull request's files returned HTTP $status."
  n=$(jq -e 'if type == "array" then length else error("not a list") end' "$work/response" 2>/dev/null) ||
    fail "GitHub's file list is not a JSON array."
  mv "$work/response" "$work/page-$page.json"
  listed=$((listed + n))
  if [ "$n" -lt "$per_page" ]; then
    break
  fi
  page=$((page + 1))
done

# Fewer files than the event counts means the list is cut short, and a file
# the coordinator never sees cannot fail the check.
if [ "$listed" -lt "$changed" ]; then
  fail "GitHub listed $listed of $changed changed files. Push again or re-run the check."
fi

jq -s '
  [.[][] | .filename, (.previous_filename // empty)]
  | if all(type == "string" and length > 0) then unique else error("bad path") end
' "$work"/page-*.json >"$work/files.json" 2>/dev/null ||
  fail "GitHub's file list holds an entry without a path."
unique=$(jq length "$work/files.json")
if [ "$unique" -gt "$max_files" ]; then
  fail "the pull request touches $unique paths with renames; the check reads at most $max_files."
fi

jq -n \
  --arg head_ref "$head_ref" \
  --arg head_sha "$head_sha" \
  --arg base_ref "$base_ref" \
  --argjson pull_request "$number" \
  --slurpfile files "$work/files.json" \
  '{head_ref: $head_ref, head_sha: $head_sha, base_ref: $base_ref, pull_request: $pull_request, files: $files[0]}' \
  >"$work/body.json"

status=$(request -X POST -H "@$work/zentri.headers" --data-binary "@$work/body.json" \
  "$coordinator_url/v1/projects/$ZENTRI_PROJECT_ID/$route") ||
  fail "the coordinator could not be reached."
if [ "$status" != 200 ]; then
  code=$(jq -r '.error.code // ""' "$work/response" 2>/dev/null || true)
  if [[ $code =~ ^[a-z_]{1,64}$ ]]; then
    fail "the coordinator returned HTTP $status ($code)."
  fi
  fail "the coordinator returned HTTP $status."
fi

conclusion=$(jq -r '.conclusion // ""' "$work/response" 2>/dev/null || true)
case $conclusion in
  success | failure) ;;
  *) fail "the coordinator's verdict has no conclusion." ;;
esac
jq -r '.summary // ""' "$work/response" >"$work/summary.md"
omitted=$(jq -r --arg f "$omitted_field" '.[$f] // 0' "$work/response")
[[ $omitted =~ ^[0-9]{1,10}$ ]] || omitted=0

{
  printf '## %s\n\n' "$title"
  cat "$work/summary.md"
  if [ "$omitted" -gt 0 ]; then
    printf '\nThe coordinator returned the first items and left out %s more.\n' "$omitted"
  fi
} >>"$step_summary"

# The summary quotes branch and path names from the pull request. Workflow
# commands stay off while it prints, so a crafted name cannot issue one.
stop=$(od -An -N16 -tx1 /dev/urandom | tr -d ' \n')
printf '::stop-commands::%s\n' "$stop"
cat "$work/summary.md"
printf '::%s::\n' "$stop"

if [ "$conclusion" != success ]; then
  printf '::error title=%s::The check failed. The job summary lists why.\n' "$title" >&2
  exit 1
fi
echo "$title passed."
