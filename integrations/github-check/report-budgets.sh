#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
#
# Reports metric values for one commit to the coordinator, for the auto-merge
# eligibility check of ADR-0022 (docs/adr/0022-automerge-eligibility.md).
# budgets/action.yml runs it. The coordinator keeps every value, and the
# check reads the worst one of each metric, so a second report can only make
# the verdict stricter.
#
# Environment:
#   ZENTRI_URL           coordinator base URL: https, or http on a loopback host
#   ZENTRI_PROJECT_ID    the Zentri project ID
#   ZENTRI_TOKEN         integration token with the budgets:report scope
#   ZENTRI_METRICS_FILE  a JSON object of metric names and finite numbers
#   ZENTRI_HEAD_SHA      optional: the commit; else the pull request's head
#                        commit from GITHUB_EVENT_PATH, else GITHUB_SHA
#
# The token reaches curl only through a header file only this user can
# read, so it stays out of argv and the log.
set -euo pipefail
umask 077

fail() {
  printf '::error title=Zentri budget report::%s\n' "$1" >&2
  exit 1
}

for v in ZENTRI_URL ZENTRI_PROJECT_ID ZENTRI_TOKEN ZENTRI_METRICS_FILE; do
  if [ -z "${!v:-}" ]; then
    fail "$v is not set."
  fi
done
for tool in curl jq; do
  command -v "$tool" >/dev/null || fail "$tool is not installed."
done

url=$ZENTRI_URL
case $url in
  https://*) rest=${url#https://} ;;
  http://*) rest=${url#http://} ;;
  *) fail "ZENTRI_URL must be an https URL." ;;
esac
rest=${rest%%/*}
case $rest in
  *@*) fail "ZENTRI_URL must not hold credentials." ;;
  '') fail "ZENTRI_URL has no host." ;;
esac
if [[ $url == http://* ]]; then
  if [[ $rest == \[* ]]; then
    host=${rest%%]*}
    host=${host#[}
  else
    host=${rest%%:*}
  fi
  if ! [[ $host == localhost || $host == ::1 || $host =~ ^127\.[0-9]{1,3}\.[0-9]{1,3}\.[0-9]{1,3}$ ]]; then
    fail "ZENTRI_URL may use plain http only on a loopback host; use https."
  fi
fi
url=${url%/}

uuid_re='^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$'
[[ $ZENTRI_PROJECT_ID =~ $uuid_re ]] || fail "ZENTRI_PROJECT_ID is not a project ID."
case $ZENTRI_TOKEN in
  *[$'\r\n']*) fail "ZENTRI_TOKEN holds a line break." ;;
esac

sha=${ZENTRI_HEAD_SHA:-}
if [ -z "$sha" ] && [ -r "${GITHUB_EVENT_PATH:-}" ]; then
  sha=$(jq -r '.pull_request.head.sha // ""' "$GITHUB_EVENT_PATH" 2>/dev/null || true)
fi
sha=${sha:-${GITHUB_SHA:-}}
[[ $sha =~ ^([0-9a-f]{40}|[0-9a-f]{64})$ ]] || fail "no head commit: set head-sha."

[ -r "$ZENTRI_METRICS_FILE" ] || fail "the metrics file is not readable."

work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
printf 'Authorization: Bearer %s\nContent-Type: application/json\nAccept: application/json\n' \
  "$ZENTRI_TOKEN" >"$work/zentri.headers"

jq --arg sha "$sha" '
  if type == "object" and length > 0 and all(.[]; type == "number")
  then {head_sha: $sha, metrics: (to_entries | map({name: .key, value: .value}))}
  else error("not an object of numbers") end
' "$ZENTRI_METRICS_FILE" >"$work/body.json" 2>/dev/null ||
  fail "the metrics file must be a JSON object of metric names and numbers."

status=$(curl -q -sS --proto '=https,http' --max-time 30 --connect-timeout 10 --retry 2 \
  -o "$work/response" -w '%{http_code}' -X POST -H "@$work/zentri.headers" \
  --data-binary "@$work/body.json" \
  "$url/v1/projects/$ZENTRI_PROJECT_ID/budget-results") ||
  fail "the coordinator could not be reached."
if [ "$status" != 202 ]; then
  code=$(jq -r '.error.code // ""' "$work/response" 2>/dev/null || true)
  if [[ $code =~ ^[a-z_]{1,64}$ ]]; then
    fail "the coordinator returned HTTP $status ($code)."
  fi
  fail "the coordinator returned HTTP $status."
fi
n=$(jq -r '.accepted // 0' "$work/response")
[[ $n =~ ^[0-9]{1,4}$ ]] || n=0
echo "Reported $n metric values for $sha."
