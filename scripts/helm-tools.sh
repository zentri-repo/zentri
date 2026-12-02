#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
#
# Builds the pinned helm, kubeconform and kind into bin/tools, and prints that
# directory for the caller to put first on PATH. go install checks each
# module against the Go checksum database, so nothing is installed globally
# and nothing unverified runs. A tool is rebuilt only when its pin changes.
#
#   PATH=$(scripts/helm-tools.sh helm kubeconform):$PATH
#
# Env: HELM_VERSION, KUBECONFORM_VERSION and KIND_VERSION (the Makefile pins
# them). Only the named tools need their version set. Needs Go.
set -euo pipefail

root=$(cd "$(dirname "$0")/.." && pwd)
tools=$root/bin/tools

[ $# -gt 0 ] || {
  echo "usage: $0 helm|kubeconform|kind..." >&2
  exit 2
}

for tool in "$@"; do
  case $tool in
  helm)
    version=${HELM_VERSION:?the Makefile sets HELM_VERSION}
    module=helm.sh/helm/v4/cmd/helm
    ;;
  kubeconform)
    version=${KUBECONFORM_VERSION:?the Makefile sets KUBECONFORM_VERSION}
    module=github.com/yannh/kubeconform/cmd/kubeconform
    ;;
  kind)
    version=${KIND_VERSION:?the Makefile sets KIND_VERSION}
    module=sigs.k8s.io/kind
    ;;
  *)
    echo "$0: unknown tool $tool" >&2
    exit 2
    ;;
  esac
  if [ "$(cat "$tools/$tool.version" 2>/dev/null || true)" != "$version" ] || [ ! -x "$tools/$tool" ]; then
    mkdir -p "$tools"
    echo "building $tool $version into $tools" >&2
    CGO_ENABLED=0 GOBIN=$tools go install "$module@$version" >&2
    printf '%s\n' "$version" >"$tools/$tool.version"
  fi
done

echo "$tools"
