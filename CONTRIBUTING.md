# Contributing to Zentri

Thank you for helping. This guide covers the development setup, the rules every commit follows, and how to propose a design decision.

All participants follow the [Code of Conduct](CODE_OF_CONDUCT.md). Report security issues privately, as [SECURITY.md](SECURITY.md) describes, never in a public issue.

## Development setup

You need:

- Go, at the version in `go.mod` or newer
- Node 22.19 or later and pnpm, for the Slack bot in `integrations/slack-bot`, and Node 22.23.4 or later for the site and docs in `web/site` and `web/docs`. `corepack enable` provides the pnpm version that each `package.json` pins
- Google Chrome, for the web packages' accessibility tests in `make test` and for `make lighthouse`
- Docker with Compose v2, for `make dev`, `make test-integration`, and `make e2e`
- `shellcheck`, for `make lint`
- `make`, `git`, `curl`, `jq`, `openssl`, and `python3`, the last three for `make e2e`

`make lint` and `make release-dry-run` run golangci-lint, actionlint, and GoReleaser through `go run` at pinned versions, and `make release-dry-run` builds its pinned Syft into `bin/tools`, so you do not install them. The Helm checks build their pinned helm, kubeconform and kind into `bin/tools` the same way. `make release-dry-run` also needs Docker, `ssh-keygen` from OpenSSH 8.1 or later, and `python3`.

| Target | What it does |
| --- | --- |
| `make help` | List the targets |
| `make build` | Build `bin/zentri`, `bin/zentri-server`, and the `bin/zt` symlink (static, `CGO_ENABLED=0`), the Slack bot into `integrations/slack-bot/dist`, and the site and docs into `web/*/dist` |
| `make test` | Go unit tests with the race detector, the terminal kit's smoke test, the Slack bot's Vitest suite, the web unit and accessibility tests, the installer tests (`install.ps1` too when `pwsh` is on PATH), and the Helm chart tests |
| `make test-integration` | Tests behind the `integration` build tag. They read `ZENTRI_TEST_DATABASE_URL`, or start a throwaway Postgres container. |
| `make lint` | golangci-lint, shellcheck, the license-header check, the OpenShell policy check, actionlint on the workflows, `helm lint` and kubeconform on the Helm chart, ESLint, `tsc`, and Prettier on the Slack bot, and ESLint, `astro check`, and Prettier on the site and docs |
| `make dev` | Run Postgres (pgvector) and the coordinator with Docker Compose |
| `make e2e` | One end-to-end script per milestone, `scripts/e2e-m0.sh` to `scripts/e2e-m5b.sh`. Each brings up its own Compose project and removes it. Run `make build` first. |
| `make e2e-helm` | Installs the Helm chart on a throwaway kind cluster with an image built from the checkout, logs in with `zt`, and deletes the cluster. Not part of `make e2e`. |
| `make release-dry-run` | A GoReleaser snapshot of every release artifact into `dist/`, signed with a throwaway key, then checked and installed from `127.0.0.1` ([ADR-0014](docs/adr/0014-distribution-and-deploy.md)). Nothing is published. |
| `make docs-gen` | Regenerate the docs reference pages from the code. `go test` fails while one is stale. |
| `make lighthouse` | Lighthouse CI on the built site and docs. Every category must score 95 or more. |
| `make clean` | Remove `bin/`, `dist/`, `integrations/slack-bot/dist/`, and `web/*/dist/` |

To run the stack locally:

```sh
make dev
curl -fsS localhost:8080/readyz
```

`deploy/.env.example` lists the variables Compose reads. Its defaults are for local development only.

Before you open a pull request, run:

```sh
make build test test-integration lint e2e
```

## License headers

Every `.go`, `.ts`, `.tsx`, and `.sh` file starts with an SPDX header in its first five lines:

- outside `ee/`: `SPDX-License-Identifier: Apache-2.0`
- inside `ee/`: `SPDX-License-Identifier: LicenseRef-Zentri-Enterprise`

`scripts/check-license-headers.sh` enforces this in CI.

## Developer Certificate of Origin

Every commit must carry a `Signed-off-by` line. By adding it you certify the [Developer Certificate of Origin 1.1](https://developercertificate.org/): you wrote the change, or you have the right to submit it under the project's license.

```sh
git commit -s -m "feat(cli): add zt claim"
```

The name and email must be real. CI fails a pull request with any commit that lacks the line. To sign off commits you already made, run `git rebase --signoff main` and force-push your branch.

## Commit messages

Commits follow [Conventional Commits 1.0](https://www.conventionalcommits.org/en/v1.0.0/):

```
<type>(<scope>): <subject>
```

- Types: `feat`, `fix`, `docs`, `refactor`, `perf`, `test`, `build`, `ci`, `chore`, `revert`.
- Scope is the area you changed, for example `cli`, `server`, `deploy`, `ci`, or `ee`.
- Mark a breaking change with `!` after the scope, and add a `BREAKING CHANGE:` footer.

The release notes are built from these messages, so write the subject for a user.

## Pull requests

- Keep each pull request to one change. Split unrelated work.
- Add or update tests for any behavior you change.
- Add a line under `Unreleased` in [CHANGELOG.md](CHANGELOG.md) for any change a user can see.
- Say whether new code belongs in the Apache-2.0 core or in `ee/`. The default is the core. [ADR-0002](docs/adr/0002-open-core-boundary.md) sets the boundary.

## Architecture decision records

Decisions that are hard to reverse live in [`docs/adr/`](docs/adr/README.md). Examples are a new dependency in the core, a change to the data model, a change to the auth model, or a change to the open-core boundary.

1. Copy `docs/adr/template.md` to the next free number, `NNNN-title.md`.
2. Set the status to `Proposed`, and fill in Context, Decision, Consequences, and Alternatives considered.
3. Open a pull request. Discussion happens there.
4. A maintainer sets the status to `Accepted` when the pull request merges.

Do not rewrite an accepted ADR. To reverse one, write a new ADR that supersedes it.
