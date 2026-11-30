---
title: Release process
description: How a release build is configured and checked today, and why nothing is published yet.
sidebar:
  order: 4
---

Zentri builds its release artifacts with GoReleaser. Publishing is off: no release, image or Homebrew cask has been published. This page describes the files as they are today. It will be updated when the release pipeline lands.

## The files

| File | What it does |
| --- | --- |
| `.goreleaser.yaml` | Builds `zentri` and `zentri-server` for Linux, macOS and Windows on amd64 and arm64, with no Windows arm64. Makes archives, `checksums.txt` and an SBOM for each archive. |
| `.github/workflows/release.yml` | Runs GoReleaser in CI |
| `scripts/check-cgo.sh` | Checks that both binaries stay pure Go, and that the release config matches the `Makefile` |

Every build sets `CGO_ENABLED=0` and `-trimpath`, and stamps the version, commit and date into `pkg/version`. The `zentri` build uses the same tree-sitter tags as the `Makefile`.

## Build a snapshot

```sh
make release-dry-run
```

This runs the GoReleaser version pinned in the `Makefile` with `release --snapshot --clean`. It writes everything to `dist/` and publishes nothing. The SBOM step needs `syft` on your `PATH`.

:::note
GoReleaser v2.20.3 needs Go 1.27.4 or later, so the dry run needs a newer Go than the rest of the build. The release workflow installs Go 1.27 for it.
:::

## The release workflow

| Trigger | Job | Result |
| --- | --- | --- |
| Run by hand (`workflow_dispatch`) | `snapshot` | `make release-dry-run`, and `dist/` uploaded as a workflow artifact for 7 days |
| A `v*` tag | `release` | Waits for a reviewer to approve the `release` environment, then runs GoReleaser and creates a draft GitHub release |

## What stays off

Each switch below is marked `OWNER APPROVAL` in `.goreleaser.yaml`, and stays off until the owner approves publishing:

- The GitHub release is a draft. The owner publishes it by hand.
- Container images for `ghcr.io/zentri-repo/zentri-server` build for snapshots only.
- The Homebrew cask skips its upload until the tap repository exists.
- Keyless cosign signing of the checksums and the images is commented out.

The roadmap records the same state: release publishing is configured but disabled until the owner approves it.

## The cgo check

`make build-go` runs `scripts/check-cgo.sh` after it builds the binaries. It fails when:

- a dependency of either binary has cgo files on a release target, unless the script allows it;
- `bin/zentri` or `bin/zentri-server` was not built with `CGO_ENABLED=0`;
- a build in `.goreleaser.yaml` does not set `CGO_ENABLED=0`, or the `zentri` build's tags differ from the `Makefile`'s;
- the build tags in `.golangci.yml` differ, so lint would read a build Zentri does not ship;
- a `go build` in `server/Dockerfile` does not set `CGO_ENABLED=0`;
- `zentri-server` links the tree-sitter parser, which only the CLI uses.

## Not built yet

- No release has been tagged or published.
- No signed artifacts, no published images and no Homebrew tap.
- No install scripts. `deploy/install` holds a placeholder.

## Related

- [Development setup](/contributing/)
- [Upgrades and migrations](/self-hosting/upgrades/)
