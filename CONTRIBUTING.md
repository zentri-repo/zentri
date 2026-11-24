# Contributing to Zentri

Thank you for helping. This guide covers the development setup, the rules every commit follows, and how to propose a design decision.

All participants follow the [Code of Conduct](CODE_OF_CONDUCT.md). Report security issues privately, as [SECURITY.md](SECURITY.md) describes, never in a public issue.

## Development setup

You need:

- Go, at the version in `go.mod` or newer
- Docker with Compose v2, for `make dev` and `make e2e`
- `shellcheck`, for `make lint` when the repository has shell scripts
- `make`, `git`, and `curl`

`make lint` and `make release-dry-run` run golangci-lint and GoReleaser through `go run` at pinned versions, so you do not install them.

| Target | What it does |
| --- | --- |
| `make help` | List the targets |
| `make build` | Build `bin/zentri`, `bin/zentri-server`, and the `bin/zt` symlink (static, `CGO_ENABLED=0`) |
| `make test` | Unit tests with the race detector |
| `make test-integration` | Tests behind the `integration` build tag. They read `ZENTRI_TEST_DATABASE_URL`. |
| `make lint` | golangci-lint, shellcheck, and the license-header check |
| `make dev` | Run Postgres (pgvector) and the coordinator with Docker Compose |
| `make e2e` | Bring the stack up, check it, and tear it down (`scripts/e2e-m0.sh`) |
| `make release-dry-run` | A GoReleaser snapshot build into `dist/`. Nothing is published. |
| `make clean` | Remove `bin/` and `dist/` |

To run the stack locally:

```sh
make dev
curl -fsS localhost:8080/readyz
```

`deploy/.env.example` lists the variables Compose reads. Its defaults are for local development only.

Before you open a pull request, run:

```sh
make lint test build e2e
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
