# 0018. The Helm chart: migrations in an init container, secrets by reference, and Postgres you bring

- Status: Accepted. M8 slice E builds it. The chart is not published.
- Date: 2026-12-02
- Deciders: owner (the M8 plan in docs/plan/ROADMAP.md)

## Context

M8 slice E asks for a Helm chart in `deploy/helm/`, so a team can run the coordinator on Kubernetes as easily as with `docker compose up`. `deploy/docker-compose.yml` is the reference for what the coordinator needs.

The forces are these.

1. **Migrations need the owner. Serving must not have it.** The schema owner `zentri` runs `zentri-server migrate up`. Migrations create the `zentri_app` and `zentri_retention` roles, and the coordinator serves as `zentri_coordinator`, a login in `zentri_app` that cannot delete audit rows. Compose runs a one-shot `migrate` service, then `serve --no-migrate`. `migrate up` holds a goose session lock and skips what is applied, so a second run is safe. It does not retry its connection.
2. **The bootstrap token and keys are files.** The server reads `ZENTRI_BOOTSTRAP_ADMIN_TOKEN_FILE`, `ZENTRI_DATA_KEY_FILE`, `ZENTRI_EMBED_API_KEY_FILE` and `ZENTRI_LLM_API_KEY_FILE`. Without the bootstrap file it prints a new admin token to its log once.
3. **The image is distroless.** It runs as UID 65532 with no shell, listens on 8080, and serves `/healthz` (the process is up) and `/readyz` (Postgres answers a ping).
4. **The database is the one thing a team must not lose.** A Postgres in the chart is easy to start and hard to run well: backups, upgrades, failover, and pgvector all fall on the team. Managed Postgres and operators such as CloudNativePG do that work.
5. **One coordinator per database.** Most rate limits live in memory, and two coordinators on one database are untested (`self-hosting/index.md`, Limitations). Only the claim rate limit is shared, in Postgres (M8 slice C).
6. **Nothing is published without the owner.** No image has been pushed to GHCR, so an end-to-end test cannot pull one.

Versions checked on 2026-12-02:

| Tool | Version | Source |
| --- | --- | --- |
| Helm | v4.3.2, chart `apiVersion: v2` | helm.sh version skew policy: Helm 4.3 is tested against Kubernetes 1.34 to 1.37. `apiVersion: v2` charts install with Helm 3 and Helm 4. |
| Kubernetes | 1.37.3, 1.36.7, 1.35.11 | kubernetes.io releases: the three minor versions upstream still patches. |
| kubeconform | v0.8.0 | github.com/yannh/kubeconform releases |
| Kubernetes JSON schemas | yannh/kubernetes-json-schema at `e62c03bd5a52fd34ff6ac28d083e2a300e0ae7c1` | Has `v1.35.0`, `v1.36.0` and `v1.37.0` standalone-strict schemas. |
| kind | v0.33.0, node `kindest/node:v1.37.0@sha256:a1ed56cfb0e7b93589bdf97c8cd566405a265939e3620fc4f5de89adff580ae5` | github.com/kubernetes-sigs/kind release notes |

## Decision

1. **The chart is `deploy/helm/zentri`, `apiVersion: v2`, `type: application`.** It targets Kubernetes 1.35 to 1.37 and is checked with Helm v4.3.2. Its `appVersion` is the server version, and the image tag defaults to it. `image.digest` pins the image instead. `Chart.yaml` sets no `kubeVersion`, so a cluster outside the range is not refused, only untested.
2. **Migrations run in an init container, as in Compose.** The `migrate` init container runs `migrate up` as the owner, and the `coordinator` container runs `serve --no-migrate` as `zentri_coordinator`. Every pod start runs migrations again, which applies nothing when the schema is current. Until Postgres accepts connections, the init container fails and Kubernetes restarts it with backoff. `migrations.enabled=false` drops it for teams that migrate in their own pipeline.
3. **The chart holds no default secret.** Each secret is either a key in a Secret the team made (`existingSecret`) or a value the team passes, which the chart puts in one chart Secret. A value with no source is a render error, not a default. Secrets reach the coordinator as files in a read-only projected volume at `/etc/zentri/secrets`, mode 0440, and the `*_FILE` variables name them. The database URLs are the only secrets passed as environment variables, from `secretKeyRef`, because the server reads them only from the environment.
4. **Postgres is yours by default.** `database.existingSecret` names a Secret with two URLs: `database-url` for `zentri_coordinator` and `migrate-database-url` for the owner. `database.url` and `database.migrateUrl` are the value form. The chart refuses to render with no database. The team creates `zentri_coordinator` as `deploy/postgres/init/002-coordinator-role.sh` does, because migrations create only the group roles. The migration role must be a superuser, or have `CREATEROLE` and be a member of `zentri_retention` (`server/migrations/README.md`).
5. **`postgresql.enabled=true` runs a single Postgres for evaluation only.** It is a one-replica StatefulSet of `pgvector/pgvector:pg16` with one volume, no backups and no TLS. Its init scripts are byte copies of `deploy/postgres/init`, which `make lint-helm` diffs. It runs as UID 999 with a read-only root file system. The chart says so in its values, in an annotation, and in the install notes. The coordinator reaches it with `zentri_coordinator` and the migrations with the owner, so it keeps the least-privilege split.
6. **Ollama is optional and off.** `ollama.enabled=true` runs `ollama/ollama:0.40.19` as UID 65532 with a read-only root file system and its models on a volume, and points the coordinator's embedder at it when `models.embedder=ollama`. The team pulls models into it.
7. **Every pod is locked down.** Non-root, `readOnlyRootFilesystem`, `allowPrivilegeEscalation: false`, every capability dropped, seccomp `RuntimeDefault`, no service-account token, and no service links. Writable paths are `emptyDir` volumes. The chart's ServiceAccount also sets `automountServiceAccountToken: false`, because no pod calls the Kubernetes API.
8. **NetworkPolicy is an option, off by default.** On, the coordinator accepts traffic only on its port, from `networkPolicy.ingressFrom` when set, and sends only DNS, the bundled Postgres and Ollama, and `networkPolicy.extraEgress`. The bundled Postgres accepts only the coordinator and sends nothing. Ollama accepts only the coordinator and sends DNS and HTTPS.
9. **One replica, the `Recreate` strategy.** A rolling update would run two coordinators on one database for a moment.
10. **Tests run without a cluster in the default gate.** `make lint-helm` runs `helm lint --strict` and kubeconform in strict mode on each rendering in `deploy/helm/zentri/ci/` for each of 1.35, 1.36 and 1.37. `make test-helm` renders values the chart must refuse and checks the security settings on every container and pod. helm, kubeconform and kind are built with `go install` at pinned versions into `bin/tools`, so the Go checksum database verifies them and nothing is installed globally.
11. **`make e2e-helm` installs the chart on a throwaway kind cluster.** It builds the image from the checkout and loads it with `kind load`, so nothing is pulled from GHCR. It installs with the evaluation Postgres, Secrets made beforehand and NetworkPolicies on, then checks `/readyz`, the role the coordinator serves as, `zt login` and `zt status`, that Postgres cannot open connections while its policy exists and can once it is deleted, and that `helm upgrade` applies no migration and restores the policy. It deletes the cluster when it ends.
12. **The chart is not published.** Pushing it, for example as an OCI artifact to `ghcr.io/zentri-repo/charts`, waits for the owner, like the image.

## Consequences

- A team runs `helm install` with two Secrets and a database it already has. A team trying Zentri runs it with `postgresql.enabled=true` and two passwords.
- Every pod start runs migrations. That costs one connection and a lock, and means an upgrade needs no separate step. A migration that takes a long time delays the pod, not a separate Job.
- The init container uses the coordinator's image and security settings, with its own `migrations.resources`.
- Changing a value the chart holds restarts the coordinator, because the pod template carries checksums of the ConfigMap and the chart Secret. Changing a team's own Secret does not. The team restarts the Deployment.
- The chart cannot be scaled past one replica. Scaling waits for a tested multi-coordinator setup.
- The bundled Postgres's passwords must be URL-safe, because the chart builds the URLs from them. The chart refuses other characters.
- The `make e2e-helm` run needs Docker, takes several minutes, and is not part of `make e2e`. CI runs it in its own job.
- `deploy/postgres/init` and the chart's copy must change together. `make lint-helm` fails when they differ.

## Alternatives considered

- **A pre-install and pre-upgrade hook Job for migrations.** It runs once per release instead of once per pod. But a pre-install hook runs before the release creates anything, so it cannot reach the chart's Secret or the evaluation Postgres, and the evaluation install would need two steps. GitOps tools that render with `helm template` also map hooks to their own sync phases, each in its own way. The init container works the same everywhere, and `migrate up` is safe to repeat.
- **Migrations at serve start, without `--no-migrate`.** The coordinator would need the owner's credentials while it serves. That breaks the least-privilege split.
- **A Postgres subchart, such as Bitnami's.** It adds a dependency the project does not control, and its images moved behind a paid catalog in 2025. pgvector would need a custom image. A short StatefulSet marked for evaluation is enough, and production belongs on managed Postgres or an operator.
- **Secrets as environment variables.** A plain `value:` shows in the Deployment, in `kubectl describe` and in Helm's release record. Even from `secretKeyRef`, a variable is in the process environment, which child processes and crash reports inherit. The server already reads files. The database URLs are the exception, because the server reads them only from the environment.
- **Defaulting passwords, or generating them with `randAlphaNum`.** A default is a known password. A generated one changes on every `helm upgrade` unless the chart looks it up from the cluster, which `helm template` cannot do.
- **A Helm 3 only toolchain.** Helm 3 still installs `apiVersion: v2` charts, so the chart works with both. Only the checks pin Helm 4.
- **kubeval or a live API server for schema checks.** kubeval is unmaintained. A live server needs a cluster in every lint. kubeconform reads pinned schemas and runs in seconds.
