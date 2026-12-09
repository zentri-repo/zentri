#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
#
# Checks the Helm chart in deploy/helm/zentri without a cluster.
#
#   scripts/helm-chart.sh lint   helm lint, kubeconform on every rendering for
#                                each supported Kubernetes version, and the
#                                Postgres init scripts matching deploy/postgres
#   scripts/helm-chart.sh test   values the chart must refuse, and the
#                                settings every rendering must keep
#
# Each file in deploy/helm/zentri/ci is one set of values to render.
# kubeconform reads Kubernetes schemas from a pinned commit of
# yannh/kubernetes-json-schema and caches them, so the first lint needs
# network.
#
# Env: HELM_VERSION and KUBECONFORM_VERSION (the Makefile pins them). Needs Go.
set -euo pipefail

cd "$(dirname "$0")/.."

chart=deploy/helm/zentri
# The Kubernetes versions the chart supports (ADR-0018). The last is newest.
kube_versions="1.35.0 1.36.0 1.37.0"
latest=1.37.0
schemas=https://raw.githubusercontent.com/yannh/kubernetes-json-schema/e62c03bd5a52fd34ff6ac28d083e2a300e0ae7c1
schema_location="$schemas/{{.NormalizedKubernetesVersion}}-standalone{{.StrictSuffix}}/{{.ResourceKind}}{{.KindSuffix}}.json"

fail() {
  echo "FAIL: $*" >&2
  exit 1
}

render() {
  helm template zentri "$chart" --namespace zentri --kube-version "$latest" "$@"
}

# count prints how many lines of $2 match the extended regex $1.
count() {
  grep -cE -- "$1" <<<"$2" || true
}

lint() {
  PATH=$(scripts/helm-tools.sh helm kubeconform):$PATH
  echo "helm $HELM_VERSION, kubeconform $KUBECONFORM_VERSION"

  echo "--- the chart's Postgres init scripts match deploy/postgres/init"
  diff -r deploy/postgres/init "$chart/files/postgres-init" || fail "copy deploy/postgres/init/* to $chart/files/postgres-init"

  cache=${XDG_CACHE_HOME:-$HOME/.cache}/zentri/kubeconform
  mkdir -p "$cache"
  for values in "$chart"/ci/*.yaml; do
    echo "--- helm lint -f $values"
    helm lint "$chart" --strict --kube-version "$latest" -f "$values"
    for version in $kube_versions; do
      echo "--- kubeconform $values on Kubernetes $version"
      render --kube-version "$version" -f "$values" |
        kubeconform -strict -summary -kubernetes-version "$version" \
          -schema-location "$schema_location" -cache "$cache"
    done
  done
}

# must_fail renders with the given helm args and wants an error naming $1.
must_fail() {
  local want=$1 out
  shift
  if out=$(render "$@" 2>&1); then
    fail "rendering with $* passed, want an error with: $want"
  fi
  grep -qF -- "$want" <<<"$out" || fail "rendering with $* failed without '$want': $out"
  echo "ok   refused: $want"
}

check() {
  local what=$1
  shift
  "$@" || fail "$what"
  echo "ok   $what"
}

test_chart() {
  PATH=$(scripts/helm-tools.sh helm):$PATH
  local app out values containers workloads sa want

  echo "--- values the chart refuses"
  must_fail "no database"
  must_fail "postgresql.auth.appPassword is required" --set postgresql.enabled=true
  must_fail "postgresql.auth.password is required" --set postgresql.enabled=true --set postgresql.auth.appPassword=a
  must_fail "postgresql.auth.password must be URL-safe" --set postgresql.enabled=true \
    --set postgresql.auth.appPassword=a --set 'postgresql.auth.password=p@ss'
  must_fail "set postgresql.enabled or the database section, not both" \
    --set postgresql.enabled=true --set database.existingSecret=db
  must_fail "database.migrateUrl is required" --set database.url=postgres://x@db/zentri
  must_fail "database.url is required" --set database.migrateUrl=postgres://x@db/zentri
  must_fail "set dataKey.existingSecret or dataKey.value, not both" \
    --set database.existingSecret=db --set dataKey.existingSecret=app --set dataKey.value=k
  must_fail "databse" --set database.existingSecret=db --set databse.url=x

  echo "--- settings every rendering keeps"
  for values in "$chart"/ci/*.yaml; do
    echo "  $values"
    out=$(render -f "$values")
    containers=$(count '^ +image: ' "$out")
    workloads=$(count '^kind: (Deployment|StatefulSet)$' "$out")
    [ "$containers" -gt 0 ] && [ "$workloads" -gt 0 ] || fail "$values renders no workload"
    for want in 'readOnlyRootFilesystem: true' 'allowPrivilegeEscalation: false' '- ALL'; do
      check "$want on all $containers containers" [ "$(count "^ +$want\$" "$out")" = "$containers" ]
    done
    for want in 'runAsNonRoot: true' 'type: RuntimeDefault' 'automountServiceAccountToken: false' 'enableServiceLinks: false'; do
      check "$want on all $workloads pods" [ "$(count "^ +$want\$" "$out")" = "$workloads" ]
    done
    sa=$(count '^kind: ServiceAccount$' "$out")
    check "the ServiceAccount, if any, mounts no token" [ "$(count '^automountServiceAccountToken: false$' "$out")" = "$sa" ]
    check "the coordinator serves with --no-migrate" grep -qE -- '^ +- --no-migrate$' <<<"$out"
    check "migrations run in an init container" grep -qF -- 'args: ["migrate", "up"]' <<<"$out"
    check "no image uses :latest" [ "$(count '^ +image: .*:latest"?$' "$out")" = 0 ]
  done

  app=$(awk -F'"' '/^appVersion:/ { print $2 }' "$chart/Chart.yaml")
  out=$(render -f "$chart/ci/existing-secrets-values.yaml")
  check "the image tag defaults to appVersion $app" grep -qF -- "image: ghcr.io/zentri-repo/zentri-server:$app" <<<"$out"
  check "existingSecret values make no Secret" [ "$(count '^kind: Secret$' "$out")" = 0 ]
  check "secret files are mounted read-only from the named Secrets" grep -qF -- 'name: zentri-app' <<<"$out"
  check "annotation numbers and booleans render as strings" grep -qF -- '"prometheus.io/port": "8080"' <<<"$out"
  check "Ingress annotation numbers render as strings" grep -qF -- '"nginx.ingress.kubernetes.io/proxy-read-timeout": "3600"' <<<"$out"

  out=$(render -f "$chart/ci/runner-values.yaml")
  check "ingressFrom lets the runners' subnet in" grep -qF -- 'cidr: 10.30.0.0/24' <<<"$out"

  out=$(render -f "$chart/ci/database-url-values.yaml")
  check "an image digest replaces the tag" grep -qF -- 'image: ghcr.io/zentri-repo/zentri-server@sha256:0000' <<<"$out"
  check "values given as values land in one Secret" [ "$(count '^kind: Secret$' "$out")" = 1 ]
  check "no value appears in plain text" [ "$(count 'ci-owner-password|ci-app-password|ci-data-key' "$out")" = 0 ]

  out=$(render -f "$chart/ci/bundled-values.yaml")
  check "the bundled Ollama is the default embedder URL" grep -qF -- 'ZENTRI_EMBED_BASE_URL: "http://zentri-ollama:11434"' <<<"$out"
  # shellcheck disable=SC2016 # $(DATABASE_PASSWORD) is Kubernetes syntax.
  check "the coordinator connects as zentri_coordinator" grep -qF -- 'postgres://zentri_coordinator:$(DATABASE_PASSWORD)@zentri-postgresql:5432/zentri' <<<"$out"
  # shellcheck disable=SC2016 # $(DATABASE_PASSWORD) is Kubernetes syntax.
  check "migrations connect as the owner" grep -qF -- 'postgres://zentri:$(DATABASE_PASSWORD)@zentri-postgresql:5432/zentri' <<<"$out"
  check "the evaluation Postgres says so" grep -qF -- 'zentri.dev/evaluation-only: "true"' <<<"$out"
  check "NetworkPolicies cover the three pods" [ "$(count '^kind: NetworkPolicy$' "$out")" = 3 ]
  check "no password appears in plain text" [ "$(count 'ci-owner-password|ci-app-password' "$out")" = 0 ]

  out=$(render -f "$chart/ci/existing-secrets-values.yaml" --set migrations.enabled=false)
  check "migrations.enabled=false drops the init container" [ "$(count '^ +initContainers:$' "$out")" = 0 ]

  echo "chart tests ok"
}

case ${1:-} in
lint) lint ;;
test) test_chart ;;
*)
  echo "usage: $0 lint|test" >&2
  exit 2
  ;;
esac
