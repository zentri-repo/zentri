# 0015. Release candidate versioning, the recorded demo, and Apple notarization

- Status: Accepted. M7 slice B builds it. Nothing is tagged, published, or notarized.
- Date: 2026-11-30
- Deciders: owner (the M7 plan in docs/plan/ROADMAP.md)

## Context

M0 to M6 are built, and CI passes on `main` at `758e347`. Before the first public release three things are open.

1. **What the first tag is called.** Nothing has run the release pipeline against GitHub yet: the release environment, the signing key, cosign against Rekor, the GHCR push, the tap. A final `v0.1.0` would be the first thing installers serve as `latest`, so a failure in any of those steps would reach users.
2. **How people see a collision without running anything.** The README and the docs describe the three catches in prose. `make demo` (`scripts/e2e-m4.sh`) runs the whole collision offline in under a minute, and CI runs it in `make e2e`.
3. **macOS binaries are not signed by Apple.** ADR-0014 clears the quarantine attribute in the Homebrew cask. `install.sh` downloads with `curl`, which sets no quarantine attribute. A binary someone downloads with a browser is blocked by Gatekeeper.

Versions checked on 2026-11-30:

| Tool | Version | What was checked | Where |
| --- | --- | --- | --- |
| GoReleaser | v2.20.3 | `notarize.macos` keys `enabled`, `ids`, `sign.certificate`, `sign.password`, `notarize.issuer_id`, `key_id`, `key`, `wait`, `timeout` (at most 20m). Signs with quill, so it runs on Linux. Not for App Bundles. `.Prerelease` template field, `release.prerelease: auto`. `goreleaser check` passes. | goreleaser.com/customization/notarize, the `check` and snapshot runs |
| asciinema | 3.2.1 (GPL-3.0-only) | `rec --headless --quiet --overwrite --return --output-format asciicast-v2 --window-size --title --command` | `asciinema rec --help` |
| agg | 1.9.0 (GPL-3.0-or-later) | `--font-size`, `--last-frame-duration`, reads asciicast v2 | `agg --help` |
| Apple notary service | App Store Connect API key (issuer ID, key ID, `.p8`) and a Developer ID Application certificate | A bare Mach-O binary cannot be stapled, so Gatekeeper checks the ticket online the first time it runs | Apple's notarization documentation |

asciinema and agg are tools the maintainer runs. Neither is linked into or shipped with Zentri, so their GPL licenses do not reach the Apache-2.0 code. The recording they produce is Zentri's own output.

## Decision

1. **The first tag is `v0.1.0-rc.1`.** Later candidates are `-rc.2` and so on, and the first final release is `v0.1.0`. GoReleaser marks a tag with a suffix as a GitHub prerelease (`release.prerelease: auto`). A prerelease is not served by `releases/latest`, does not update the Homebrew tap, and does not move the image's `latest` tag. A candidate is installed only by name: `ZENTRI_VERSION=v0.1.0-rc.1` for the installers, or the image tag `0.1.0-rc.1`. The release is still a draft until the owner publishes it (ADR-0014).
2. **The demo is a recording of `make demo`, made by a script.** `make demo-record` runs `scripts/demo-record.sh`. It records `scripts/e2e-m4.sh` with asciinema in headless mode under its own Compose project (`zentri-demo`), image tag, and ports, so it never touches a running `make dev` or `make e2e`. It hides Compose's progress lines, then rewrites only the event times so each line stays on screen long enough to read: half a second per output chunk plus 0.35 s per line. The text is never changed. agg renders the GIF. The outputs are `web/docs/public/demo/collision.cast` and `collision.gif`, committed to the repository. Rerun the target after any change to what `scripts/e2e-m4.sh` prints. The recording is offline and shows the script's own deviation line: without the LLM judge, it sets ben's intent to `active_duplicate` in SQL.
3. **Apple notarization is wired in, and stays off until the owner turns it on.** `.goreleaser.yaml` has a `notarize.macos` entry for the `zentri` and `zentri-server` darwin binaries, enabled only when `MACOS_SIGN_P12` is set. `release.yml` passes the five `MACOS_*` secrets only when the repository variable `ZENTRI_NOTARIZE_ENABLED` is `true`, so with no variable or no secrets the step is skipped. `make release-dry-run` passes `--skip=notarize`. The cask keeps clearing the quarantine attribute, which does no harm once binaries are notarized.

## Consequences

- The release pipeline can fail on `v0.1.0-rc.1` without any user getting a broken `latest`. A user who runs `curl -fsSL https://get.zentri.dev | sh` before `v0.1.0` exists gets an error, because there is no latest release. The release notes and `docs/plan/LAUNCH.md` say to set `ZENTRI_VERSION`.
- The GIF (about 0.7 MB, 944 by 647) is on the README, and, loaded lazily, on one docs guide that Lighthouse does not test. The cast is the same run as text.
- The recording carries a random fake-GitHub port and fresh UUIDs, so each rerun changes both files even when nothing else changed. Rerun it only when the output changed.
- Recording needs asciinema 3 and agg on the maintainer's machine, plus Docker. CI does not record.
- Notarization needs a paid Apple Developer Program membership, a Developer ID Application certificate, and an App Store Connect API key. [NEEDS.md](../plan/NEEDS.md) lists them. Until they exist, a macOS binary downloaded with a browser is blocked by Gatekeeper, and the docs say to install with the script or Homebrew.
- With `wait: true` and a 20 minute timeout, a slow notary service can fail the release job. Rerunning the tag's workflow retries it.

## Alternatives considered

- **Tag `v0.1.0` directly.** Rejected. The first run of the publishing steps would go straight to users.
- **`v0.1.0-beta.1` or `v0.0.x`.** Rejected. A release candidate says the code is what `v0.1.0` will be unless the run finds a problem, which is the case.
- **Record a screen video (MP4) of a real Claude Code session.** Rejected for now. It needs a model, a login, and network, it cannot be rerun to the same result, and a video file is larger. A real-agent recording can come later.
- **Record the docs quickstart instead of `make demo`.** Rejected. It shows only the duplicate catch, and it needs a real agent in tmux. `make demo` shows all three catches.
- **vhs or a hand-made GIF.** Rejected. vhs needs a headless browser stack, and a hand-made GIF cannot be regenerated.
- **Notarize on a macOS runner with `codesign` and `notarytool`.** Rejected. GoReleaser's quill path does the same on the Linux runner the release already uses, with no second job.
- **Package a signed `.pkg` or an App Bundle so the ticket can be stapled.** Rejected for now. Installers and the cask unpack a bare binary, and Gatekeeper's online check covers it.
