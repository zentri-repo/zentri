#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
#
# Builds the OpenShell image for one kit: claude-code, codex, opencode or
# stub. It cross-builds a Linux zentri for the Docker engine's architecture
# into a fresh build context, adds the kit's Dockerfile, and tags the image
# with the name that `bin/zentri sandbox image KIT` prints, which is the
# image the openshell launcher starts. The image stays local; nothing is
# pushed (ADR-0004, 8).
#
# Run it through `make sandbox-image AGENT=KIT`, which builds bin/zentri
# first and passes LDFLAGS. Needs Go and a Docker engine with BuildKit. The
# vendor kits download their agent from its vendor and check its sha256;
# see sandbox/openshell/images/README.md.
set -euo pipefail

kit=${1:-}
cd "$(dirname "$0")/.."
images=sandbox/openshell/images
case $kit in
claude-code | codex | opencode | stub) ;;
*)
  echo "usage: scripts/build-sandbox-image.sh claude-code|codex|opencode|stub" >&2
  exit 2
  ;;
esac
if [ ! -x bin/zentri ]; then
  echo "bin/zentri is missing; run make build, or make sandbox-image AGENT=$kit" >&2
  exit 1
fi
image=$(bin/zentri sandbox image "$kit")

arch=$(docker version --format '{{.Server.Arch}}')
case $arch in
amd64 | arm64) ;;
*)
  echo "the Docker engine runs on $arch; the images support amd64 and arm64" >&2
  exit 1
  ;;
esac

# A go command given its own -tags ignores the ones in GOFLAGS, so pass the
# Makefile's GO_TAGS here.
tags=${GO_TAGS:-$(sed -nE 's/^(export )?GO_TAGS := //p' Makefile)}

ctx=$(mktemp -d)
trap 'rm -rf "$ctx"' EXIT
CGO_ENABLED=0 GOOS=linux GOARCH=$arch go build -tags "$tags" -trimpath \
  -ldflags "${LDFLAGS:--s -w}" -o "$ctx/zentri" ./cli/cmd/zentri
cp "$images/Dockerfile.$kit" "$ctx/Dockerfile"
if [ "$kit" = stub ]; then
  cp "$images/zentri-stub-agent.sh" "$ctx/zentri-stub-agent"
fi

DOCKER_BUILDKIT=1 docker build --platform "linux/$arch" -t "$image" "$ctx"
echo "built $image"
