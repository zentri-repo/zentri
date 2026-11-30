# 0014. Distribution and deploy: signed installers, a checked release dry run, and gated Cloudflare deploys

- Status: Accepted. M6 slice C builds it. Nothing is published or deployed.
- Date: 2026-11-30
- Deciders: owner (approved M6 on 2026-11-30)

## Context

Spec section 8.4 asks for a `get.zentri.dev` script that detects the OS and arch, downloads a GitHub release, checks SHA-256 sums and "a cosign/minisign signature", installs `zentri` and the `zt` link, and prints next steps, plus a PowerShell installer. It asks for a GoReleaser pipeline with binaries, checksums, a Syft SBOM, signatures, a Homebrew formula, and multi-arch `zentri-server` images on GHCR, as a dry run until the owner approves. Section 8 puts every web property on `zentri.dev` behind Cloudflare, with deployment as code and a `DEPLOY.md` the owner follows. No deploy, publish, or DNS change happens without the owner.

The forces are these.

1. **An installer cannot verify with a tool it has not yet installed.** minisign is preinstalled nowhere. cosign is a large download, and a keyless check also needs the Sigstore trust root. `ssh-keygen` ships with macOS, in the OpenSSH client package that most Linux hosts already have for `git` over SSH, and as the Windows OpenSSH Client feature. Since OpenSSH 8.1 (2019) it signs and verifies files (`-Y sign`, `-Y verify`, SSHSIG).
2. **`curl | sh` runs whatever arrives.** The script must check before it writes anything, and fail closed on every missing piece: a missing signature, an unknown signer, a missing checksum line, a missing `ssh-keygen`, or the placeholder key.
3. **`releases/latest/download/<name>` needs stable names.** A file name with the version in it cannot be fetched from the `latest` alias.
4. **The repository is private in a free organization.** Release assets of a private repository need a token, so an anonymous install gets 404. GitHub environments with required reviewers work in public repositories on every plan, and in private ones only on Enterprise.
5. **The binaries are not signed by Apple.** Homebrew marks a cask download with `com.apple.quarantine`, and Gatekeeper then blocks an unsigned binary. Apple signing and notarization need a paid Apple Developer account.
6. **Every CI credential is a target.** A workflow that publishes or deploys must not run on a push, a fork, or a branch, and must hold only the permissions its step needs.

## Decision

1. **Signature.** A release signs `checksums.txt` with an Ed25519 SSH key, `ssh-keygen -Y sign -n zentri-release`, into `checksums.txt.sig`. Both installers embed the public key, in `release_key='…'` (`install.sh`) and `$ReleaseKey = '…'` (`install.ps1`), and check the signature with `ssh-keygen -Y verify` against an `allowed_signers` line limited to the namespace `zentri-release`. Then they check the archive's SHA-256 against the signed list. Each check fails closed before the install directory is touched. Until the owner's key ceremony the scripts hold a placeholder, which no signature matches.
2. **Installers.** `install.sh` is POSIX sh, shellcheck clean. It needs curl or wget, tar, and `ssh-keygen` 8.1 or later. It installs `zentri` and the `zt` symlink into `~/.local/bin`, or `ZENTRI_INSTALL_DIR`. `install.ps1` runs on Windows PowerShell 5.1 and PowerShell 7, installs into `%LOCALAPPDATA%\Programs\zentri`, and makes `zt.exe` a hard link, or a copy where links fail. Both take `ZENTRI_VERSION` (default the latest release) and `ZENTRI_DOWNLOAD_URL` (HTTPS only, except `127.0.0.1` and `localhost` for tests). Each replaces the binary by rename, so a running `zentri` is never half written.
3. **Archive names carry no version.** `zentri_<os>_<arch>.tar.gz`, `.zip` on Windows, and the same for `zentri-server`. The release tag in the URL is the version.
4. **GoReleaser builds everything.** Ten archives (each binary for linux and darwin on amd64 and arm64, and windows/amd64), one SPDX JSON SBOM per archive from Syft, `checksums.txt` over archives and SBOMs, its SSH signature, the `zentri-server` image for `linux/amd64` and `linux/arm64` from `server/Dockerfile` target `release`, and a Homebrew cask. On publish, cosign signs each image keyless, and the release is a draft that the owner publishes by hand.
5. **Homebrew is a cask in `zentri-repo/homebrew-tap`.** GoReleaser v2.20.3 deprecates `brews` (formulas) in favor of `homebrew_casks`. The cask installs `zentri` and links `zt` to it. Its postflight step removes `com.apple.quarantine` from the staged binary on macOS, because the binary is not notarized. It uploads only when `HOMEBREW_TAP_TOKEN` is set.
6. **`make release-dry-run` proves the pipeline end to end.** It runs the real `.goreleaser.yaml` as a snapshot with a throwaway key, then checks each archive's contents, each binary's target, `CGO_ENABLED=0`, build tags and stamped version, the checksums, the signature and that a changed file fails it, each SBOM, the cask, each image's platform and `--version`, and `scripts/check-release-key.sh`. It installs from `dist/` with `install.sh` over `127.0.0.1`, both latest and pinned, and runs `zentri` and `zt`. It publishes nothing and removes the images it loaded.
7. **The release workflow is gated three times.** `release.yml` publishes only on a `v*` tag, only when the repository variable `ZENTRI_RELEASE_ENABLED` is `true`, and only after a reviewer approves the `release` environment, which holds the only signing key and tap token. A manual run is the dry run, with no secrets. The job checks the signing key against both installers before GoReleaser runs, writes the key to a `0600` file, and removes it in an `always()` step.
8. **Deploys are code, gated the same way.** `deploy/cloudflare/{site,docs,get}/wrangler.jsonc` name the Pages projects `zentri-site`, `zentri-docs`, and `zentri-get`, each uploading its own `dist/`. Slices A and B own `web/site`, `web/docs`, and `web/accounts`, and each builds to its own `dist`. `deploy-web.yml` runs only by hand on `main`, with `ZENTRI_DEPLOY_ENABLED` set and a reviewer's approval of `cloudflare-pages` or `cloudflare-accounts`. Pages builds run in a job with no secrets and hand an artifact to the deploy job. The accounts job applies D1 migrations, then deploys the Worker. `docs/plan/DEPLOY.md` is the runbook.
9. **`get.zentri.dev` serves the installers as text.** `_redirects` rewrites `/` to `/install.sh` with status 200, so `curl -fsSL https://get.zentri.dev | sh` follows no redirect. `_headers` sends `text/plain; charset=utf-8`, `nosniff`, HSTS, a `sandbox` CSP, and a five-minute cache, so a fixed installer reaches users quickly. `scripts/build-get-site.sh` refuses while the installers hold the placeholder key.
10. **Least privilege in workflows.** Every workflow defaults to `contents: read`. Only the release job gets `contents: write`, `packages: write`, and `id-token: write` (for keyless cosign). Third-party actions in `release.yml` and `deploy-web.yml` are pinned by commit, with the tag in a comment. Checkouts do not persist credentials. `make lint` and CI run actionlint, with shellcheck, on every workflow.

## Consequences

- Anyone with OpenSSH 8.1 or later can check a release by hand with the public key from `install.sh`. No new tool is needed.
- A user on an OpenSSH older than 8.1 cannot install with the script. RHEL 8 ships 8.0p1, and some Windows 10 builds ship an older OpenSSH Client. The script stops with a message and installs nothing. They can use Homebrew, a container, or `go install`.
- Rotating the release key means a new installer. `get.zentri.dev` serves the script with a five-minute cache, so a fresh `curl | sh` picks up the new key, but a saved copy of the old script refuses new releases.
- A release publishes the images and the cask before the owner publishes the draft release. The cask's URLs return 404 until then. The draft is a last review of the notes, not a gate for every channel.
- Keyless cosign writes the workflow identity, which names `zentri-repo/zentri`, to the public Rekor log. That is fine once the repository is public, and is a reason not to publish while it is private.
- The cask removes Apple's quarantine. A user trusts the tap and the checksum in the cask in place of Apple's notarization. Notarization needs an Apple Developer account (NEEDS.md).
- Anonymous installs and environment approvals both need a public repository, or GitHub Enterprise. The owner decides that before the first release (NEEDS.md).
- The deploy workflow assumes `web/site` and `web/docs` build with `pnpm run build` into `dist`, and that `web/accounts/wrangler.jsonc` binds D1 as `DB`. A change there needs a matching change in `deploy-web.yml`.
- Wrangler 4.169.1 refuses the first `wrangler deploy` of a Worker whose `secrets.required` are not set yet. The owner's first accounts deploy is local, with `--secrets-file`, and CI deploys inherit the secrets afterwards.

## Alternatives considered

- **minisign signatures.** Rejected. Every user would need minisign first, which no OS ships, and the install would fetch its verifier over the network it is trying to distrust.
- **cosign `sign-blob`, keyless.** Rejected for the installers. A check needs the cosign binary and the Sigstore trust root, and the identity is a workflow, not a key the owner holds offline. cosign still signs the images, where `cosign verify` is the usual tool.
- **GPG.** Rejected. Keyring handling in a script is fragile, and `gpg` is missing from minimal images and from Windows.
- **Versioned archive names, as GoReleaser's default.** Rejected, by force 3. The installer would need the GitHub API to resolve the latest tag, and that API is rate limited for anonymous callers.
- **A Homebrew formula with `brews`.** Rejected. GoReleaser v2.20.3 marks it deprecated, and a formula of prebuilt binaries is what casks are for.
- **Cloudflare Workers static assets for the site, docs, and get.** Deferred. Cloudflare now steers new projects to Workers, and wrangler 4.169.1 delegates `pages` commands for a new project to Workers when it detects an AI agent. The spec names Pages, Pages serves `_headers` and `_redirects` as files, and moving later changes the three configs and one workflow step.
- **`wrangler.toml`, as the spec says.** Replaced by `wrangler.jsonc`, the format Cloudflare documents first and that slice B's Worker uses. Wrangler reads both.
- **Deploy on every push to `main`.** Rejected for now. The owner approves each deploy until the sites are live and watched.

## Versions targeted

Checked on 2026-11-30.

| Component | Version or shape | Source |
| --- | --- | --- |
| GoReleaser | v2.20.3, run with `go run`, which needs Go 1.27.4 (`GOTOOLCHAIN` fetches it). `dockers_v2`, `homebrew_casks`, `sboms`, `signs`, `docker_signs`. `brews` is deprecated "in favor of [cask.Pipe]". | `make release-dry-run`, and `internal/pipe/brew/brew.go` line 50 at v2.20.3 |
| Syft | v1.57.2, SPDX JSON | `make release-dry-run` |
| OpenSSH | `-Y sign` and `-Y verify` since 8.1. Tested with 9.9p2 (macOS) and the Ubuntu 22.04 package. | `ssh -V`, `deploy/install/test.sh` |
| PowerShell | `install.ps1` tested under PowerShell 7 in `mcr.microsoft.com/powershell:lts-ubuntu-22.04`. Windows PowerShell 5.1 and the Windows-only branches did not run. | `make test-install` in that container |
| Homebrew | 7.0.16 loads the generated cask: `binary zentri -> zt`, `binary zentri`, and one postflight step | `brew ruby` with `Cask::CaskLoader` |
| Docker | Engine 29.3.0, buildx v0.32.1. Both image platforms run `zentri-server --version`. | `make release-dry-run` |
| cosign | v3.1.6 through `sigstore/cosign-installer` v4.1.4. Not run, since it signs only on publish. | `release.yml` |
| Wrangler | 4.169.1. `pages deploy` takes the project name from the config's `name`. `d1 migrations apply` takes the binding name and applies without a prompt in CI. A first `deploy` with unset `secrets.required` fails unless given `--secrets-file`. | wrangler source in the npm cache, and `wrangler pages dev` on the get site |
| `cloudflare/wrangler-action` | v4.1.3 (`953926a`) | `gh api` |
| GitHub actions | `checkout` v7.0.1, `setup-go` v7.1.0, `setup-node` v7.1.0, `upload-artifact` v7.0.2, `download-artifact` v7.0.0, `docker/setup-qemu-action` v4.4.0, `docker/setup-buildx-action` v4.4.1, `docker/login-action` v4.8.0, `anchore/sbom-action` v0.24.4, each pinned by commit | `gh api` |
| actionlint | v1.7.12 | `make lint-workflows` |
| `.dev` | The whole TLD is on the HSTS preload list, so browsers use HTTPS only. curl and PowerShell do not read that list. | Chromium's preload list |

## As built

Built on 2026-11-30 on branch `m6c-distribution` from `a8600d5`.

- **Installers** (`4ec67a4`). `deploy/install/install.sh`, `install.ps1`, and `test.sh`. `make test-install` runs 21 cases for `install.sh` against signed fake releases on `127.0.0.1`, with a release key and a stranger's key made per run. With `pwsh` on PATH it runs `install.ps1` through the same cases, 31 in all, and CI sets `ZENTRI_TEST_REQUIRE_PWSH`. Removing the checksum check or the signature check from a copy of either script fails 1 to 4 cases each.
- **Release** (`144361c`). `.goreleaser.yaml`, `scripts/release-dry-run.sh`, `scripts/check-release-key.sh`, and `release.yml`. `make release-dry-run` passes in 32 s warm. A cold run also builds Syft, which takes a few minutes.
- **Deploy** (`9313afd`). `deploy/cloudflare`, `scripts/build-get-site.sh`, and `deploy-web.yml`. `wrangler pages dev` served the get site, with `/` returning `install.sh` byte for byte as `text/plain`, and HSTS and `nosniff` on each file.

### Deviations

- SSH signatures in place of cosign or minisign (Decision 1).
- `wrangler.jsonc` in place of `wrangler.toml`.
- A Homebrew cask in place of a formula (Decision 5).
- `install.ps1` hands the signed file to `ssh-keygen` through `cmd.exe <` on Windows and `sh -c` elsewhere. PowerShell pipes re-encode text, and in PowerShell 7 `Start-Process -RedirectStandardInput` added a trailing newline in testing, which broke the signature.
- `-trimpath` drops `-ldflags` from `go version -m`, so the dry run finds the stamped version in the binary's bytes.

### Not built or not run

- No release, image, cask, or deploy has been published. `release.yml` and `deploy-web.yml` have never run.
- Keyless cosign has not run, since it needs Actions' OIDC token.
- `install.ps1` has not run on Windows.
