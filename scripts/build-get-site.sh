#!/bin/sh
# SPDX-License-Identifier: Apache-2.0
#
# Assembles the get.zentri.dev Pages site: the two installers from
# deploy/install, and _headers and _redirects from deploy/cloudflare/get.
#
#   scripts/build-get-site.sh [OUT_DIR]   (default deploy/cloudflare/get/dist)
#
# Refuses while the installers still trust the placeholder release key, so
# get.zentri.dev never serves an installer that cannot verify a release.
# ZENTRI_ALLOW_PLACEHOLDER_KEY=1 skips that check for local previews only.

set -eu

root=$(cd "$(dirname "$0")/.." && pwd)
out=${1:-$root/deploy/cloudflare/get/dist}

if grep -q "^release_key=.*REPLACE_WITH_THE_RELEASE_PUBLIC_KEY" "$root/deploy/install/install.sh" ||
	grep -q "^\\\$ReleaseKey = .*REPLACE_WITH_THE_RELEASE_PUBLIC_KEY" "$root/deploy/install/install.ps1"; then
	if [ "${ZENTRI_ALLOW_PLACEHOLDER_KEY:-}" != 1 ]; then
		echo "build-get-site: the installers still trust the placeholder release key; see docs/plan/DEPLOY.md, step 3" >&2
		exit 1
	fi
	echo "build-get-site: warning: placeholder release key; for a local preview only" >&2
fi

rm -rf "$out"
mkdir -p "$out"
cp "$root/deploy/install/install.sh" "$root/deploy/install/install.ps1" "$out/"
cp "$root/deploy/cloudflare/get/_headers" "$root/deploy/cloudflare/get/_redirects" "$out/"
echo "build-get-site: wrote $out"
