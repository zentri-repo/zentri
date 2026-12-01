#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
#
# Records `make demo`, the M4 collision scenario (scripts/e2e-m4.sh), as an
# asciinema cast and a GIF for the README and the docs. Run it with
# `make demo-record` after a change to the scenario or to zt's output, and
# commit both files. ADR-0015 records the tools and why.
#
# Needs what `make demo` needs, plus asciinema 3 and agg (brew install
# asciinema agg). Docker build output is filtered out of the recording, and
# the image is built before it starts, so the cast shows only the scenario.
#
# It runs the scenario under its own Compose project, image tag and ports, so
# it does not collide with `make e2e`. Env: DEMO_OUT (default
# web/docs/public/demo), DEMO_PORT, DEMO_POSTGRES_PORT.
set -euo pipefail

cd "$(dirname "$0")/.."

# What runs inside the recording: the scenario, without BuildKit progress
# (#N lines), Compose's resource lines, or blank lines.
if [[ ${1:-} == --play ]]; then
  scripts/e2e-m4.sh 2>&1 | grep --line-buffered -v -E '^(#|[[:space:]]*$|[[:space:]]*(Image|Container|Network|Volume) )'
  exit
fi

out=${DEMO_OUT:-web/docs/public/demo}
for tool in asciinema agg docker; do
  command -v "$tool" >/dev/null || {
    echo "FAIL: $tool is not on PATH; brew install asciinema agg" >&2
    exit 1
  }
done
[[ -x bin/zt ]] || {
  echo "FAIL: bin/zt is missing; run make build-go first" >&2
  exit 1
}

export E2E_M4_PROJECT=zentri-demo
export E2E_M4_IMAGE=zentri-server:demo
export E2E_M4_PORT=${DEMO_PORT:-18094}
export E2E_M4_POSTGRES_PORT=${DEMO_POSTGRES_PORT:-15446}

echo "--- building $E2E_M4_IMAGE outside the recording"
ZENTRI_IMAGE=$E2E_M4_IMAGE docker compose -p "$E2E_M4_PROJECT" -f deploy/docker-compose.yml build -q server

mkdir -p "$out"
raw=$(mktemp)
trap 'rm -f "$raw"' EXIT
echo "--- recording the scenario"
asciinema rec --headless --quiet --overwrite --return \
  --output-format asciicast-v2 \
  --window-size 110x32 \
  --title "Zentri: two engineers, one task" \
  --command "scripts/demo-record.sh --play" \
  "$raw"

# The scenario prints in a few bursts over about ten seconds, too fast to
# read. Re-time the cast so each output event stays on screen for a time that
# grows with its line count. Only timing changes, never the text.
echo "--- pacing $out/collision.cast"
python3 - "$raw" "$out/collision.cast" <<'PY'
import json, sys
src, dst = sys.argv[1], sys.argv[2]
with open(src) as f:
    header, *events = f.read().splitlines()
t = 0.0
with open(dst, "w") as f:
    f.write(header + "\n")
    for line in events:
        _, kind, data = json.loads(line)
        if kind == "o":
            t += 0.5 + 0.35 * data.count("\n")
        f.write(json.dumps([round(t, 3), kind, data]) + "\n")
PY

echo "--- rendering $out/collision.gif"
agg --font-size 14 --last-frame-duration 8 "$out/collision.cast" "$out/collision.gif"
ls -l "$out/collision.cast" "$out/collision.gif"
