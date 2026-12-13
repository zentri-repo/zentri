# Launch checklist

The owner's ordered list of what is left before `v0.1.0-rc.1` and the public launch. Written 2026-11-30, at the end of M7 slice B. Agents act only on the owner's approval in chat. The owner makes every secret, environment approval, and Cloudflare project. State as of 2026-12-13: `v0.2.0` is the latest release (section 9). The open boxes are optional or wait on the owner.

Do the steps in order. A later step needs the ones before it. Each step names the runbook section in [DEPLOY.md](DEPLOY.md) or the row in [NEEDS.md](NEEDS.md) that has the details. Tick a box when its check passes.

Before you start: CI is green on `main`, M7 slices A and B are merged, and `make clean build test test-integration lint e2e release-dry-run` passes on your machine.

## 1. GitHub organization

- [x] The organization is `zentri-repo` and the repository is `zentri-repo/zentri` ([NEEDS.md, GitHub organization name](NEEDS.md#github-organization-name)).
- [x] You are an owner of `zentri-repo`, and `gh auth status` shows that account.

## 2. Public repository, or a paid plan

- [x] Decide: make `zentri-repo/zentri` public. Public since 2026-12-04, with rewritten history, or move the organization to GitHub Enterprise ([DEPLOY.md step 0](DEPLOY.md#0-decide-first), [NEEDS.md, Decisions](NEEDS.md#decisions)). While the repository is private on the free plan, anonymous installs get 404 from GitHub Releases, environments have no required reviewers, and CodeQL's `analyze` job skips itself.
- [x] Add no secret in step 3 until this is settled.
- [x] After it is public: CodeQL's `analyze` job runs on the next push to `main`. Check that it passes. It passes on `f355b71`, and opened 5 high `go/allocation-size-overflow` alerts in `pkg/launcher`. Fixed in `ef80716`, and all 5 are closed (2026-12-05).
- [ ] Approve filing the 15 deferred security issues drafted in [SECURITY_REVIEW.md](SECURITY_REVIEW.md). The lead files them once the repository's final home is settled.
- [x] Set the security contact in `SECURITY.md` (security@zentri.dev, 2026-12-02). Email Routing forwards it and `rcfrias@zentri.dev` to the owner's inbox (2026-12-02, [NEEDS.md](NEEDS.md#placeholders)).

## 3. Secrets and environments

- [x] The environments `release`, `cloudflare-pages`, and `cloudflare-accounts`, each with you as a required reviewer, and the `v*` tag ruleset ([DEPLOY.md step 1](DEPLOY.md#1-github-repository-settings)).
- [x] The public repository `zentri-repo/homebrew-tap` and the `HOMEBREW_TAP_TOKEN` secret ([DEPLOY.md step 2](DEPLOY.md#2-homebrew-tap)). The repository exists (2026-12-04). The token is stored (2026-12-05): fine-grained, Contents read and write on the tap only, and it expires on 2027-03-05. Renew it before then, or releases fail at the cask push.
- [x] The two Cloudflare API tokens and `CLOUDFLARE_ACCOUNT_ID` in their environments ([DEPLOY.md step 5](DEPLOY.md#5-cloudflare-api-tokens)). They need the Cloudflare account from section 5 of this list, so make that account first.
- [ ] Optional. Apple notarization: a paid Apple Developer Program membership, the five `MACOS_*` secrets, and the variable `ZENTRI_NOTARIZE_ENABLED` ([DEPLOY.md step 12](DEPLOY.md#12-apple-notarization-optional), [NEEDS.md, Credentials and accounts](NEEDS.md#credentials-and-accounts)). Skip it for the release candidate if you like. Without it, the cask and `install.sh` still work, and a browser download is blocked by Gatekeeper.

## 4. Key ceremonies

- [x] The release signing key: make it, put its public key in `install.sh` and `install.ps1` in a pull request, and store the private key as `ZENTRI_RELEASE_SIGNING_KEY` ([DEPLOY.md step 3](DEPLOY.md#3-release-key-ceremony)). Made 2026-12-03 (`SHA256:P6hCpaIWg17NMhsbXb7UCoGSk2yeJuL3RrmMWYYFxB4`), and both installers trust it. The secret is stored (2026-12-04).
- [x] The license signing key (made 2026-12-03, `kid` `97cae0f56b5d160e`; the Worker secret is set at the first deploy): make it with `pnpm license:keygen`, put its public line in `pkg/license/keys.go` in a pull request, and keep the private key for the Worker's `LICENSE_SIGNING_KEY` secret ([NEEDS.md, Accounts Worker](NEEDS.md#accounts-worker), [ADR-0013 section 12](../adr/0013-accounts-and-license-keys.md#12-key-ceremony-and-rotation)). Until then no license verifies.

## 5. DNS and Cloudflare

- [x] The Cloudflare account and the `zentri.dev` zone. Both exist, and the zone's SSL and HSTS settings are applied (2026-12-02) ([DEPLOY.md step 4](DEPLOY.md#4-cloudflare-account-and-the-zentridev-zone)).
- [x] The three Pages projects. `zentri-site` and `zentri-docs` exist (2026-12-02), and `zentri-get` (2026-12-04) ([DEPLOY.md step 6](DEPLOY.md#6-pages-projects)).
- [x] The accounts Worker: its D1 database, Turnstile widget, Resend domain and key, optional GitHub OAuth app, and the other secrets ([DEPLOY.md step 7](DEPLOY.md#7-the-accounts-worker), [NEEDS.md, Accounts Worker](NEEDS.md#accounts-worker)). Its sign-up records the terms and privacy versions, so set `TERMS_VERSION` and `PRIVACY_VERSION` after step 7 of this list, or redeploy when they change. As of 2026-12-03, the D1 database, Turnstile widget, Resend domain and key, license key, and all six required secrets are ready in the owner's local secrets file. Deployed from CI on 2026-12-04, and `accounts.zentri.dev` serves it.
- [x] Deploy `site`, `docs`, and `get`. All three were deployed from CI at `f355b71` on 2026-12-04, with the CSP from `web/csp.mjs` ([DEPLOY.md step 8](DEPLOY.md#8-deploy-the-pages-sites)). The launch post stays a draft: it is served with `X-Robots-Tag: noindex` and is out of the sitemap and the RSS feed until `draft: true` is removed from its frontmatter.
- [ ] Custom domains and DNS records. `zentri.dev`, `docs.zentri.dev`, and the `www` redirect are done (2026-12-02, Active with SSL), and `get.zentri.dev` (2026-12-04, a proxied CNAME to `zentri-get.pages.dev`, serving the installers byte for byte). The checks in [DEPLOY.md step 10](DEPLOY.md#10-check) pass (2026-12-05). Left: DNSSEC is off. The zone has no DNSKEY and the registry shows no DS. The registrar is Cloudflare, so turning it on in DNS > Settings adds the DS record.

## 6. Slack app

Optional. The automated tests use a fake Slack.

- [x] A test workspace, the app from `integrations/slack-bot/manifest.yaml`, its tokens and IDs, and a Zentri integration token ([NEEDS.md, Slack](NEEDS.md#slack)). HTTP mode is the default and needs a public HTTPS URL for the bot. Done in Socket Mode (2026-12-09).
- [x] Run the bot against a real coordinator in that workspace, and record the result in [ROADMAP.md](ROADMAP.md). Linking and the "Add to Zentri context" shortcut ran (2026-12-09).
- [ ] Run the rest there: HTTP mode, a request, a question, a decision, and the Dispatch button.

## 7. Legal review

- [x] Fill the placeholders in `web/site/src/site.config.ts`, `CODE_OF_CONDUCT.md`, `SECURITY.md`, `NOTICE`, and `ee/LICENSE` (2026-12-02, [NEEDS.md, Placeholders](NEEDS.md#placeholders)).
- [x] Legal review of the Terms, Privacy, and Acceptable Use drafts, including the privacy page's new `accounts.zentri.dev` section, then remove the draft notices ([NEEDS.md, Decisions](NEEDS.md#decisions)). Approved 2026-12-03.
- [ ] Legal review of `ee/LICENSE` before a release that ships `ee/` code. `v0.1.0-rc.1` ships none.

## 8. Approve publishing

- [x] Approve publishing packages and deploying the sites. Approved for `v0.1.0-rc.1` and all four sites on 2026-12-04 ([NEEDS.md, Decisions](NEEDS.md#decisions)).
- [ ] Decide whether to publish the Helm chart, for example as an OCI artifact to `ghcr.io/zentri-repo/charts` ([ADR-0018](../adr/0018-helm-chart.md)). Nothing publishes it today, and its default image is the `zentri-server` image above.
- [ ] Read the [`v0.1.2` release notes](../release/v0.1.2.md) and decide whether they replace the generated changelog on the GitHub release.
- [ ] Decide the launch post: keep it a draft, edit it, or publish it by removing `draft: true`. Its numbers come from ADR-0006 and must stay the measured ones.

## 9. Tag

- [x] Run the release workflow's dry run on `main`, then set `ZENTRI_RELEASE_ENABLED`, tag `v0.1.0-rc.1`, approve the `release` environment, check the draft, and publish it ([DEPLOY.md step 11](DEPLOY.md#11-first-release)).
- [x] Install it by name, as a user would: `curl -fsSL https://get.zentri.dev | ZENTRI_VERSION=v0.1.0-rc.1 sh`, and `docker run --rm ghcr.io/zentri-repo/zentri-server:0.1.0-rc.1 --version`. A candidate does not update the Homebrew tap. Both passed on 2026-12-04, after the checksum signature and `cosign verify` passed on the draft.
- [x] Tag the first stable release and run [DEPLOY.md step 11](DEPLOY.md#11-first-release). Done as `v0.1.2` on `71151bd` (2026-12-05). `v0.1.0` on `f355b71` released the candidate by mistake and has no GitHub release. `v0.1.1` on `b20dc40` is published without a cask. Both tags stay, because the Go module proxy has cached them. Checked on the `v0.1.2` draft: the checksum signature, every checksum, `cosign verify`, no personal email in any archive, and the cask's checksums. Then `curl -fsSL https://get.zentri.dev | sh`, `brew install --cask zentri-repo/tap/zentri`, and `docker run --rm ghcr.io/zentri-repo/zentri-server:latest --version` each gave `0.1.2`.
- [x] Tag `v0.2.0`. Done on `5435056` (2026-12-12) and published on 2026-12-13 with [its notes](../release/v0.2.0.md) above the generated commit list. Checked on the draft: the checksum signature, every checksum, `cosign verify`, no personal email in any archive, the cask's checksums, and `zt demo` and `zt quickstart` from the darwin/arm64 archive with the published image. Then `curl -fsSL https://get.zentri.dev | sh` gave `0.2.0` on macOS, and its `zt quickstart` started a coordinator. The Homebrew cask was downloaded and dry-run, not installed. `docs` and `site` are deployed.
- [ ] Deploy `get` after the installer names the right shell file for `PATH` ([DEPLOY.md step 8](DEPLOY.md#8-deploy-the-pages-sites)).
- [ ] Follow the published [quickstart](https://docs.zentri.dev/getting-started/quickstart/) with a real Claude Code session.
