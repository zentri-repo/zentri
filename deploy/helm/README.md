# Helm chart

`zentri/` is a Helm chart for the coordinator. It runs what `deploy/docker-compose.yml` runs: migrations as the database owner, then `zentri-server serve --no-migrate` as `zentri_coordinator`. ADR-0018 (`docs/adr/0018-helm-chart.md`) records why it is built this way. The install guide is the Kubernetes page of the docs site (`web/docs/src/content/docs/self-hosting/kubernetes.md`).

Neither the chart nor the `ghcr.io/zentri-repo/zentri-server` image is published. Install from this checkout, with an image you built and pushed. Publishing waits for the owner (`docs/plan/NEEDS.md`).

## Supported versions

| | Version |
| --- | --- |
| Chart | `apiVersion: v2`, so Helm 3 and Helm 4 install it |
| Kubernetes | 1.35, 1.36 and 1.37 |
| Checked with | Helm v4.3.2, kubeconform v0.8.0, kind v0.33.0 with Kubernetes 1.37.0 |

The Makefile pins these versions. `scripts/helm-tools.sh` builds each one with `go install` into `bin/tools`, so nothing is installed globally.

## Quick start

With the evaluation Postgres, which is not for production:

```sh
docker build -f server/Dockerfile -t registry.example.com/zentri-server:0.1.0 .
docker push registry.example.com/zentri-server:0.1.0

kubectl create namespace zentri
kubectl -n zentri create secret generic zentri-postgres \
  --from-literal=postgres-password="$(openssl rand -hex 24)" \
  --from-literal=app-password="$(openssl rand -hex 24)"

helm install zentri deploy/helm/zentri --namespace zentri \
  --set postgresql.enabled=true \
  --set postgresql.auth.existingSecret=zentri-postgres \
  --set image.repository=registry.example.com/zentri-server \
  --set image.tag=0.1.0 \
  --wait
```

With your own Postgres, make the roles and a Secret first. The docs page has the SQL and the commands.

## Values

`zentri/values.yaml` comments every setting, and `zentri/values.schema.json` refuses unknown or misspelled ones. The sections:

| Section | What it sets |
| --- | --- |
| `image` | The coordinator image. The tag defaults to the chart's `appVersion`. `digest` replaces the tag. |
| `database` | Your own Postgres. `existingSecret` names a Secret with `database-url` (as `zentri_coordinator`) and `migrate-database-url` (as the owner). `url` and `migrateUrl` are the value form. |
| `migrations` | The `migrate` init container. `enabled: false` drops it, for teams that migrate in their own pipeline. |
| `bootstrapAdminToken`, `dataKey` | The first admin token and the data key, each from `existingSecret` or `value`. Both are optional. |
| `models` | The embedder, the LLM, their API keys and the per-call timeout. The defaults run offline with the hash embedder. |
| `otlpEndpoint`, `slackRetryBase`, `extraEnv`, `extraArgs` | More coordinator settings. |
| `service`, `ingress` | How the coordinator is reached. |
| `resources`, `strategy` | One replica with `Recreate`. Do not change the strategy to `RollingUpdate`. |
| `podSecurityContext`, `securityContext` | Non-root, read-only root file system, every capability dropped, seccomp `RuntimeDefault`. |
| `networkPolicy` | One NetworkPolicy per pod. Add your database and model hosts to `extraEgress`, and factory runners that reach the Service directly to `ingressFrom`. |
| `postgresql` | The evaluation Postgres, a one-pod StatefulSet. Not for production. |
| `ollama` | Ollama for local models. Off by default. |

The chart has no default for any secret. A value given as `value` lands in one Secret the chart makes, and in Helm's release record. Prefer `existingSecret`.

## Factory runners

The chart runs no factory runner (ADR-0019). A runner starts Docker containers through its OpenShell gateway, which in a pod needs privileged mode or Docker in Docker and gives the agent's sandbox a path to the node. Run each runner on a VM of its own; the [runner guide](../../web/docs/src/content/docs/guides/factory-runner.md) sets one up. With `networkPolicy.enabled`, runners that come through the ingress controller are let in by its `ingressFrom` entry; runners that reach a `LoadBalancer` Service with `externalTrafficPolicy: Local` need their subnet as an `ipBlock` in `ingressFrom`. `zentri/ci/runner-values.yaml` is that setup.

## Pull Ollama models

With `ollama.enabled=true`, pull the models once the pod runs:

```sh
kubectl -n zentri exec deploy/zentri-ollama -- ollama pull nomic-embed-text
```

For the LLM steps on the same Ollama, set `models.llmBaseURL` to `http://zentri-ollama:11434/v1` and pull the model `models.llmModel` names the same way.

## Layout

| Path | What it is |
| --- | --- |
| `zentri/Chart.yaml` | The chart's name, version and `appVersion` |
| `zentri/values.yaml`, `zentri/values.schema.json` | The settings and their schema |
| `zentri/templates/` | The objects, `_helpers.tpl` and the checks that refuse bad values, and `NOTES.txt` |
| `zentri/files/postgres-init/` | Byte copies of `deploy/postgres/init`, which the evaluation Postgres runs on its first start |
| `zentri/ci/` | Four sets of values that the checks render: your own Postgres from Secrets, your own Postgres from values, the evaluation Postgres with Ollama and an Ingress, and a NetworkPolicy that lets factory runners in |

When you change `deploy/postgres/init`, copy the change to `zentri/files/postgres-init`. `make lint-helm` fails until they match.

## Checks

| Command | What it does | Needs |
| --- | --- | --- |
| `make lint-helm` | `helm lint --strict` and kubeconform in strict mode, on each file in `zentri/ci/` for Kubernetes 1.35, 1.36 and 1.37, and the init script diff. Part of `make lint`. | Go. Network the first time, to fetch the tools and schemas. |
| `make test-helm` | Renders values the chart must refuse, and checks the security settings on every container and pod of every rendering. Part of `make test`. | Go |
| `make e2e-helm` | Makes a kind cluster, loads an image built from the checkout, installs with the evaluation Postgres and NetworkPolicies, checks `/readyz`, the coordinator's role, `zt login` and `zt status`, the Postgres policy, and an upgrade, then deletes the cluster. Not part of `make e2e`. | Docker, about 2 GB free, and a few minutes |

`make e2e-helm` never pulls the coordinator image from a registry. It uses the cluster name `zentri-e2e-helm` and port 18480 on 127.0.0.1, which `ZENTRI_E2E_HELM_PORT` changes. It deletes that cluster when it starts and when it ends.
