#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
#
# Runs the release's security scans (threat T20, docs/plan/SECURITY_REVIEW.md):
#
# 1. gitleaks over every commit of every ref. .gitleaksignore lists the
#    fingerprints of reviewed false positives, such as fake test tokens.
# 2. govulncheck on every Go package, with the build tags make exports. It
#    reports standard-library bugs of the go in PATH, so run it on the
#    toolchain the release builds with (CI uses release.yml's go-version).
# 3. pnpm audit of every pnpm project. It fails on a high or critical
#    advisory unless scripts/pnpm-audit-allow.txt lists its GHSA ID.
#
# Needs Go, pnpm, jq, and network access. Run from anywhere.
set -euo pipefail

cd "$(dirname "$0")/.."

GITLEAKS_VERSION=v8.30.1
GOVULNCHECK_VERSION=v1.10.0
PNPM_PROJECTS=(integrations/slack-bot web/accounts web/site web/docs)
ALLOW=scripts/pnpm-audit-allow.txt
failed=0

echo "--- gitleaks $GITLEAKS_VERSION (whole history)"
go run "github.com/zricethezav/gitleaks/v8@$GITLEAKS_VERSION" git \
  --log-opts=--all --redact --no-banner . || failed=1

echo "--- govulncheck $GOVULNCHECK_VERSION ($(go env GOVERSION))"
go run "golang.org/x/vuln/cmd/govulncheck@$GOVULNCHECK_VERSION" ./... || failed=1

allowed=$(grep -o '^GHSA-[0-9a-z-]*' "$ALLOW" || true)
for dir in "${PNPM_PROJECTS[@]}"; do
  echo "--- pnpm audit $dir"
  # pnpm audit exits 1 when it finds anything, so the JSON decides.
  report=$(cd "$dir" && pnpm audit --json || true)
  if ! jq -e '.advisories' <<<"$report" >/dev/null 2>&1; then
    echo "pnpm audit gave no report for $dir" >&2
    failed=1
    continue
  fi
  jq -r '.advisories[] | "\(.severity)\t\(.github_advisory_id)\t\(.module_name)@\(.findings[0].version)"' <<<"$report"
  while IFS= read -r id; do
    if ! grep -qxF "$id" <<<"$allowed"; then
      echo "$dir: $id is high or critical and not in $ALLOW" >&2
      failed=1
    fi
  done < <(jq -r '.advisories[] | select(.severity == "high" or .severity == "critical") | .github_advisory_id' <<<"$report")
done

if [ "$failed" -ne 0 ]; then
  echo "security scan failed" >&2
  exit 1
fi
echo "security scan ok"
