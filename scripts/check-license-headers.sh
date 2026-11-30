#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
#
# Checks that every .go, .ts, .tsx and .sh file carries the SPDX header for
# its side of the open-core boundary (docs/adr/0002-open-core-boundary.md)
# within its first five lines. Run from anywhere; it checks the repo root.
set -euo pipefail

cd "$(dirname "$0")/.."

core='SPDX-License-Identifier: Apache-2.0'
ee='SPDX-License-Identifier: LicenseRef-Zentri-Enterprise'
failed=0

while IFS= read -r -d '' file; do
  file=${file#./}
  case "$file" in
    ee/*) want=$ee ;;
    *) want=$core ;;
  esac
  if ! head -n 5 "$file" | grep -qF "$want"; then
    echo "missing '$want' in first 5 lines: $file" >&2
    failed=1
  fi
done < <(find . \
  \( -name .git -o -name node_modules -o -name vendor -o -name dist -o -name bin -o -name .astro \) -prune -o \
  -type f \( -name '*.go' -o -name '*.ts' -o -name '*.tsx' -o -name '*.sh' \) -print0)

if [ "$failed" -ne 0 ]; then
  exit 1
fi
echo "license headers ok"
