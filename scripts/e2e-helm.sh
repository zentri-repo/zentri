#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
#
# M8 slice E end to end: the Helm chart on a throwaway kind cluster.
#
# 1. Builds the coordinator image from this checkout and loads it into a new
#    kind cluster, so no unpublished image is pulled from GHCR.
# 2. Installs deploy/helm/zentri with the evaluation Postgres, every secret
#    in a Secret made beforehand, NetworkPolicies on, and the Service on a
#    NodePort that kind maps to 127.0.0.1.
# 3. Checks /readyz, that the chart's secret files reached the coordinator,
#    and that it serves as zentri_coordinator, not a superuser.
# 4. An engineer logs in with zt and runs zt status.
# 5. Checks the evaluation Postgres cannot open connections, and can once
#    its NetworkPolicy is deleted.
# 6. helm upgrade restarts the coordinator and restores the policy. Its
#    migrations apply nothing, and the engineer's token still works.
#
# The cluster is deleted when the test ends, pass or fail. The kubeconfig is
# a throwaway file, so ~/.kube/config is never touched. kubectl runs inside
# the kind node, so the host needs none.
#
# Env: HELM_VERSION and KIND_VERSION (the Makefile pins them), and
# ZENTRI_E2E_HELM_PORT (default 18480). Needs make build-go, Docker, Go, git,
# curl, jq and openssl.
set -euo pipefail

cd "$(dirname "$0")/.."
root=$PWD

cluster=zentri-e2e-helm
node=$cluster-control-plane
# kind v0.33.0's default node, pinned by digest (ADR-0018).
node_image=kindest/node:v1.37.0@sha256:a1ed56cfb0e7b93589bdf97c8cd566405a265939e3620fc4f5de89adff580ae5
image_repo=zentri.local/zentri-server
image_tag=e2e-helm
postgres_image=pgvector/pgvector:pg16
namespace=zentri
release=zentri
port=${ZENTRI_E2E_HELM_PORT:-18480}
base="http://127.0.0.1:$port"
zt="$root/bin/zt"

[[ -x $zt ]] || {
  echo "FAIL: $zt is missing; run make build-go first" >&2
  exit 1
}
PATH=$(scripts/helm-tools.sh helm kind):$PATH
unset TMUX ZENTRI_PROJECT ZENTRI_AGENT ZENTRI_INVITE ZENTRI_CONFIG
# The run's tokens go in its throwaway config file, never in this machine's
# OS keychain (ADR-0016).
export ZENTRI_TOKEN_STORE=file

tmp=$(mktemp -d)
cleanup() {
  kind delete cluster --name "$cluster" >/dev/null 2>&1 || true
  rm -rf "$tmp"
}
trap cleanup EXIT

redact() { sed -E 's/zt_([usairb])_[0-9A-Za-z]{43}/zt_\1_[REDACTED]/g'; }

kube() { docker exec -i "$node" kubectl --kubeconfig=/etc/kubernetes/admin.conf "$@"; }
helm_() { helm --kubeconfig "$tmp/kubeconfig" "$@"; }

fail() {
  echo "FAIL: $*" >&2
  if docker inspect "$node" >/dev/null 2>&1; then
    {
      kube -n "$namespace" get pods,svc,pvc,networkpolicy -o wide
      kube -n "$namespace" get events --sort-by=.lastTimestamp | tail -n 30
      for c in migrate coordinator; do
        echo "--- $c log"
        kube -n "$namespace" logs "deploy/$release" -c "$c" --tail=50
      done
      echo "--- postgresql log"
      kube -n "$namespace" logs "statefulset/$release-postgresql" --tail=30
    } 2>&1 | redact >&2 || true
  fi
  exit 1
}

# expect STATUS METHOD PATH TOKEN [BODY] sends one request, fails unless the
# response has STATUS, and prints the response body.
expect() {
  local want=$1 method=$2 path=$3 token=$4 body=${5:-} status
  local args=(-sS -o "$tmp/body" -w '%{http_code}' -X "$method" "$base$path")
  [[ -n $token ]] && args+=(-H "Authorization: Bearer $token")
  [[ -n $body ]] && args+=(-H 'Content-Type: application/json' --data "$body")
  status=$(curl "${args[@]}") || fail "curl $method $path"
  [[ $status == "$want" ]] || fail "$method $path: status $status, want $want: $(redact <"$tmp/body")"
  cat "$tmp/body"
}

# psql runs one query in the evaluation Postgres as the owner and prints the
# bare result.
psql() {
  kube -n "$namespace" exec -i "$release-postgresql-0" -- \
    psql -v ON_ERROR_STOP=1 -U zentri -d zentri -tAc "$1"
}

# zt_ana runs zt as the engineer, in her clone, with her own config and state.
zt_ana() {
  (
    cd "$tmp/repo"
    ZENTRI_CONFIG="$tmp/config/zentri/config.json" XDG_STATE_HOME="$tmp/state" "$zt" "$@"
  )
}

wait_ready() {
  local ready=
  for _ in $(seq 1 30); do
    ready=$(curl -fsS "$base/readyz" 2>/dev/null) && break
    sleep 1
  done
  [[ $ready == *'"status":"ready"'* ]] || fail "/readyz returned: ${ready:-nothing}"
  echo "/readyz: $ready"
}

echo "--- kind $KIND_VERSION cluster $cluster ($node_image)"
# A cluster left by a killed run would hold the port.
kind delete cluster --name "$cluster" >/dev/null 2>&1 || true
cat >"$tmp/kind.yaml" <<EOF
kind: Cluster
apiVersion: kind.x-k8s.io/v1alpha4
nodes:
  - role: control-plane
    extraPortMappings:
      - containerPort: 30080
        hostPort: $port
        listenAddress: 127.0.0.1
        protocol: TCP
EOF
kind create cluster --name "$cluster" --image "$node_image" --config "$tmp/kind.yaml" \
  --kubeconfig "$tmp/kubeconfig" --wait 3m

echo "--- images: the coordinator from this checkout, and Postgres"
docker build -q -f server/Dockerfile --build-arg VERSION=e2e-helm \
  --build-arg COMMIT="$(git rev-parse --short HEAD 2>/dev/null || echo none)" \
  -t "$image_repo:$image_tag" . >/dev/null
docker image inspect "$postgres_image" >/dev/null 2>&1 || docker pull -q "$postgres_image" >/dev/null
arch=$(docker version -f '{{.Server.Arch}}')
for image in "$image_repo:$image_tag" "$postgres_image"; do
  # A containerd image store saves every platform unless told one.
  docker save --platform "linux/$arch" -o "$tmp/image.tar" "$image" 2>/dev/null ||
    docker save -o "$tmp/image.tar" "$image"
  kind load image-archive "$tmp/image.tar" --name "$cluster"
  rm -f "$tmp/image.tar"
done

echo "--- secrets, made before the chart as a team would"
admin="zt_a_$(openssl rand -base64 96 | tr -dc 'A-Za-z0-9' | cut -c1-43)"
[[ $admin =~ ^zt_a_[0-9A-Za-z]{43}$ ]] || fail "could not make an admin token"
kube create namespace "$namespace" >/dev/null
# stdin carries the values, so none is in a command line.
kube -n "$namespace" apply -f - >/dev/null <<EOF
apiVersion: v1
kind: Secret
metadata:
  name: zentri-postgres
stringData:
  postgres-password: $(openssl rand -hex 24)
  app-password: $(openssl rand -hex 24)
---
apiVersion: v1
kind: Secret
metadata:
  name: zentri-app
stringData:
  bootstrap-admin-token: $admin
  data-key: $(openssl rand -hex 32)
EOF

echo "--- helm install"
helm_ install "$release" deploy/helm/zentri --namespace "$namespace" \
  --set postgresql.enabled=true \
  --set postgresql.auth.existingSecret=zentri-postgres \
  --set postgresql.persistence.size=1Gi \
  --set bootstrapAdminToken.existingSecret=zentri-app \
  --set dataKey.existingSecret=zentri-app \
  --set image.repository="$image_repo" \
  --set image.tag="$image_tag" \
  --set image.pullPolicy=Never \
  --set service.type=NodePort \
  --set service.nodePort=30080 \
  --set networkPolicy.enabled=true \
  --wait --timeout 6m >"$tmp/install.out" 2>&1 || fail "helm install: $(cat "$tmp/install.out")"
grep -q "evaluation only" "$tmp/install.out" || fail "the install notes do not warn about the evaluation Postgres"
wait_ready

echo "--- what the coordinator runs with"
log=$(kube -n "$namespace" logs "deploy/$release" -c coordinator)
if grep -qE 'zt_a_[0-9A-Za-z]{43}' <<<"$log"; then
  fail "the coordinator printed a token; it should have read the bootstrap token file"
fi
if grep -q '"msg":"raw prompts are not stored"' <<<"$log"; then
  fail "the coordinator did not read the data key file"
fi
echo "bootstrap token and data key read from the mounted Secret"
migrate_log=$(kube -n "$namespace" logs "deploy/$release" -c migrate)
applied=$(grep -c '"msg":"applied migration"' <<<"$migrate_log" || true)
want=$(find server/migrations -name '*.sql' | wc -l | tr -d ' ')
[[ $applied == "$want" ]] || fail "the migrate init container applied $applied migrations, want $want: $migrate_log"
echo "migrate init container applied $applied migrations as the owner"
[[ $(psql "SELECT count(*) FROM pg_stat_activity WHERE usename = 'zentri_coordinator'") -gt 0 ]] ||
  fail "the coordinator is not connected as zentri_coordinator"
[[ $(psql "SELECT rolsuper FROM pg_roles WHERE rolname = 'zentri_coordinator'") == f ]] ||
  fail "zentri_coordinator is a superuser"
[[ $(psql "SELECT pg_has_role('zentri_coordinator', 'zentri_app', 'MEMBER')") == t ]] ||
  fail "zentri_coordinator is not a member of zentri_app"
[[ $(psql "SELECT has_table_privilege('zentri_coordinator', 'audit_log', 'DELETE')") == f ]] ||
  fail "zentri_coordinator can delete from audit_log"
echo "the coordinator serves as zentri_coordinator: in zentri_app, not a superuser, no DELETE on audit_log"

echo "--- an engineer logs in with zt"
git init -q "$tmp/origin"
git -C "$tmp/origin" -c user.name=e2e -c user.email=e2e@example.invalid commit -q --allow-empty -m init
git clone -q "$tmp/origin" "$tmp/repo"
expect 201 POST /v1/projects "$admin" '{"name":"demo"}' >/dev/null
user_id=$(expect 201 POST /v1/users "$admin" '{"handle":"ana","role":"engineer","display_name":"Ana"}' | jq -r .id)
expect 201 POST "/v1/users/$user_id/invites" "$admin" | jq -r .code >"$tmp/invite"
# The invite comes from stdin, so it never sits in argv.
zt_ana login --server "$base" --invite - --project demo <"$tmp/invite" >"$tmp/login.out" 2>&1 ||
  fail "zt login: $(redact <"$tmp/login.out")"
grep -qF @ana "$tmp/login.out" || fail "zt login did not name ana: $(redact <"$tmp/login.out")"
zt_ana status >"$tmp/status.out" 2>&1 || fail "zt status: $(redact <"$tmp/status.out")"
grep -qF @ana "$tmp/status.out" || fail "zt status does not name ana: $(redact <"$tmp/status.out")"
echo "zt login and zt status as ana through the NodePort"

echo "--- NetworkPolicy: the evaluation Postgres opens no connections"
coordinator_ip=$(kube -n "$namespace" get svc "$release" -o jsonpath='{.spec.clusterIP}')
reach() {
  kube -n "$namespace" exec "$release-postgresql-0" -- \
    timeout 5 bash -c "exec 3<>/dev/tcp/$1/$2" >/dev/null 2>&1
}
reach 127.0.0.1 5432 || fail "the reachability probe does not work inside the Postgres pod"
if reach "$coordinator_ip" 8080; then
  fail "the Postgres pod reached the coordinator at $coordinator_ip:8080; egress is not blocked"
fi
# Without its policy the same probe gets through, so the policy is what
# blocked it. helm upgrade below puts the policy back.
kube -n "$namespace" delete networkpolicy "$release-postgresql" >/dev/null
opened=
for _ in 1 2 3 4 5 6 7 8 9 10; do
  if reach "$coordinator_ip" 8080; then
    opened=1
    break
  fi
  sleep 1
done
[[ -n $opened ]] || fail "the Postgres pod cannot reach the coordinator even without its NetworkPolicy"
echo "Postgres reaches itself, and the coordinator's Service only without its NetworkPolicy"

echo "--- helm upgrade: a new pod, nothing to migrate, the same data"
before=$(kube -n "$namespace" get pods -l app.kubernetes.io/component=coordinator -o jsonpath='{.items[*].metadata.name}')
helm_ upgrade "$release" deploy/helm/zentri --namespace "$namespace" --reuse-values \
  --set podAnnotations.e2e-upgrade=1 --wait --timeout 4m >"$tmp/upgrade.out" 2>&1 ||
  fail "helm upgrade: $(cat "$tmp/upgrade.out")"
after=$(kube -n "$namespace" get pods -l app.kubernetes.io/component=coordinator -o jsonpath='{.items[*].metadata.name}')
[[ -n $after && $after != "$before" && $after != *" "* ]] || fail "the upgrade did not replace the coordinator pod: before $before, after $after"
kube -n "$namespace" get networkpolicy "$release-postgresql" >/dev/null 2>&1 ||
  fail "the upgrade did not restore the Postgres NetworkPolicy"
blocked=
for _ in 1 2 3 4 5 6 7 8 9 10; do
  if ! reach "$coordinator_ip" 8080; then
    blocked=1
    break
  fi
  sleep 1
done
[[ -n $blocked ]] || fail "the Postgres pod still reaches the coordinator after the upgrade restored its NetworkPolicy"
wait_ready
migrate_log=$(kube -n "$namespace" logs "deploy/$release" -c migrate)
if grep -q '"msg":"applied migration"' <<<"$migrate_log"; then
  fail "the upgrade applied migrations again: $migrate_log"
fi
grep -q '"msg":"migrations up to date"' <<<"$migrate_log" || fail "the upgrade's migrate init container did not finish: $migrate_log"
zt_ana status >"$tmp/status2.out" 2>&1 || fail "zt status after the upgrade: $(redact <"$tmp/status2.out")"
echo "pod $before replaced by $after; NetworkPolicy restored; migrations up to date; ana's token still works"

echo "e2e helm: PASS"
