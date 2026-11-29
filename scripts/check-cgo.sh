#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
#
# Checks that zentri and zentri-server stay pure Go. Every release binary is
# built with CGO_ENABLED=0, and a dependency that wants cgo then either fails
# to build or, as mattn/go-sqlite3 does, builds a stub that fails at run
# time. `make build` runs this after building bin/zentri and bin/zentri-server.
# It fails when:
#   - a non-standard dependency of either binary has cgo files on a release
#     target, other than those in cgo_allowed;
#   - bin/zentri or bin/zentri-server was not built with CGO_ENABLED=0;
#   - a build in .goreleaser.yaml does not set CGO_ENABLED=0, or its zentri
#     build does not have the tags in TAGS;
#   - .golangci.yml's build tags are not integration plus the tags in TAGS,
#     so lint would read a build zentri does not ship;
#   - a go build in server/Dockerfile does not set CGO_ENABLED=0;
#   - zentri-server links the tree-sitter symbol parser, which only the CLI
#     runs (at git pre-commit).
#
# TAGS defaults to GO_TAGS in the Makefile. Run from anywhere; it checks the
# repo root.
set -euo pipefail

cd "$(dirname "$0")/.."

TAGS=${TAGS:-$(sed -nE 's/^(export )?GO_TAGS := //p' Makefile)}

# The targets .goreleaser.yaml builds.
targets='linux/amd64 linux/arm64 darwin/amd64 darwin/arm64 windows/amd64'

# Dependencies whose cgo files have a pure Go fallback that CGO_ENABLED=0
# selects. client_golang reads a process's memory through cgo on macOS, and
# without cgo leaves the memory metrics out there; the server runs on Linux.
cgo_allowed=' github.com/prometheus/client_golang/prometheus '

# The symbol parser and its parsing library, which the server must not link.
parser_pkgs='^(github\.com/odvcencio/gotreesitter|zentri\.dev/zentri/pkg/symbols/parse)(/.*)?$'

failed=0
fail() {
  echo "check-cgo: $*" >&2
  failed=1
}

for target in $targets; do
  deps=$(CGO_ENABLED=1 GOOS=${target%/*} GOARCH=${target#*/} go list -deps -tags "$TAGS" \
    -f '{{if and (not .Standard) .CgoFiles}}{{.ImportPath}}{{end}}' \
    ./cli/cmd/zentri ./server/cmd/zentri-server)
  for dep in $deps; do
    case $cgo_allowed in
      *" $dep "*) ;;
      *) fail "$dep has cgo files on $target, and the release builds with CGO_ENABLED=0" ;;
    esac
  done
done

for bin in bin/zentri bin/zentri-server; do
  if ! go version -m "$bin" | grep -qx $'\tbuild\tCGO_ENABLED=0'; then
    fail "$bin was not built with CGO_ENABLED=0"
  fi
done

goreleaser=$(awk -v want="$TAGS" '
  /^[[:space:]]*#/ { next }
  /^builds:/ { inbuilds = 1; next }
  /^[^[:space:]]/ { inbuilds = 0 }
  !inbuilds { next }
  /^  - id:/ { n++; id[n] = $3; intags = 0; next }
  /^    tags:/ { intags = 1; next }
  intags && /^      - / { if (id[n] == "zentri") tags = tags (tags == "" ? "" : ",") $2; next }
  { intags = 0 }
  /CGO_ENABLED=0/ { cgo[n] = 1 }
  END {
    if (n == 0) print "it has no builds"
    for (i = 1; i <= n; i++) if (!cgo[i]) print "build " id[i] " does not set CGO_ENABLED=0"
    if (tags != want) print "build zentri has tags \"" tags "\", want \"" want "\" from GO_TAGS in the Makefile"
  }' .goreleaser.yaml)
while IFS= read -r problem; do
  if [ -n "$problem" ]; then
    fail ".goreleaser.yaml: $problem"
  fi
done <<<"$goreleaser"

lint_tags=$(awk '
  /^[[:space:]]*#/ { next }
  /^run:/ { inrun = 1; next }
  /^[^[:space:]]/ { inrun = 0 }
  inrun && /^  build-tags:/ { intags = 1; next }
  intags && /^    - / { tags = tags (tags == "" ? "" : ",") $2; next }
  { intags = 0 }
  END { print tags }' .golangci.yml)
if [ "$lint_tags" != "integration,$TAGS" ]; then
  fail ".golangci.yml has build tags \"$lint_tags\", want \"integration,$TAGS\" from GO_TAGS in the Makefile"
fi

if ! awk '
  /^[[:space:]]*#/ { next }
  /go build/ { builds++; if (/CGO_ENABLED=0/) ok++ }
  END { exit !(builds > 0 && ok == builds) }' server/Dockerfile; then
  fail "server/Dockerfile has a go build without CGO_ENABLED=0"
fi

server_deps=$(go list -deps -tags "$TAGS" -f '{{.ImportPath}}' ./server/cmd/zentri-server)
linked=$(sed -nE "s#$parser_pkgs#\\1#p" <<<"$server_deps" | sort -u)
while IFS= read -r pkg; do
  if [ -n "$pkg" ]; then
    fail "zentri-server links $pkg, which only the CLI needs"
  fi
done <<<"$linked"

if [ "$failed" -ne 0 ]; then
  exit 1
fi
echo "cgo checks ok"
