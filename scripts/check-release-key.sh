#!/bin/sh
# SPDX-License-Identifier: Apache-2.0
#
# Checks that a release signing key is the key both installers trust, so a
# release can never ship a signature its own installers reject. The release
# workflow runs it before GoReleaser; make release-dry-run tests it.
#
#   scripts/check-release-key.sh PRIVATE_KEY_FILE [INSTALLER_DIR]
#
# Compares key type and key data only; comments may differ. Prints public
# keys only.

set -eu

if [ $# -lt 1 ] || [ $# -gt 2 ]; then
	echo "usage: $0 PRIVATE_KEY_FILE [INSTALLER_DIR]" >&2
	exit 2
fi
key=$1
dir=${2:-$(cd "$(dirname "$0")/.." && pwd)/deploy/install}

pub=$(ssh-keygen -y -f "$key") || {
	echo "check-release-key: cannot read a private key from $key" >&2
	exit 1
}
want=$(printf '%s\n' "$pub" | awk '{ print $1, $2 }')
sh_key=$(sed -n "s/^release_key='\(.*\)'\$/\1/p" "$dir/install.sh" | awk '{ print $1, $2 }')
ps_key=$(sed -n "s/^\$ReleaseKey = '\(.*\)'\$/\1/p" "$dir/install.ps1" | awk '{ print $1, $2 }')

status=0
if [ "$sh_key" != "$want" ]; then
	echo "check-release-key: $dir/install.sh trusts \"$sh_key\", but the signing key is \"$want\"" >&2
	status=1
fi
if [ "$ps_key" != "$want" ]; then
	echo "check-release-key: $dir/install.ps1 trusts \"$ps_key\", but the signing key is \"$want\"" >&2
	status=1
fi
if [ "$status" -eq 0 ]; then
	echo "check-release-key: both installers trust $want"
fi
exit "$status"
