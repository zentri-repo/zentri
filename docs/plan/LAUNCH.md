# Launch checklist

The owner's ordered list of what is left before `v0.1.0-rc.1` and the public launch. Written 2026-11-30, at the end of M7 slice B. Nothing on this list has been done by an agent: no push, no secret, no DNS record, no publish.

Do the steps in order. A later step needs the ones before it. Each step names the runbook section in [DEPLOY.md](DEPLOY.md) or the row in [NEEDS.md](NEEDS.md) that has the details. Tick a box when its check passes.

Before you start: CI is green on `main`, M7 slices A and B are merged, and `make clean build test test-integration lint e2e release-dry-run` passes on your machine.

## 1. GitHub organization

- [x] The organization is `zentri-repo` and the repository is `zentri-repo/zentri` ([NEEDS.md, GitHub organization name](NEEDS.md#github-organization-name)).
- [ ] You are an owner of `zentri-repo`, and `gh auth status` shows that account.

## 2. Public repository, or a paid plan

- [ ] Decide: make `zentri-repo/zentri` public, or move the organization to GitHub Enterprise ([DEPLOY.md step 0](DEPLOY.md#0-decide-first), [NEEDS.md, Decisions](NEEDS.md#decisions)). While the repository is private on the free plan, anonymous installs get 404 from GitHub Releases, environments have no required reviewers, and CodeQL's `analyze` job skips itself.
- [ ] Add no secret in step 3 until this is settled.
- [ ] After it is public: CodeQL's `analyze` job runs on the next push to `main`. Check that it passes.
- [ ] Approve filing the 15 deferred security issues drafted in [SECURITY_REVIEW.md](SECURITY_REVIEW.md). The lead files them once the repository's final home is settled.
- [x] Set the security contact in `SECURITY.md` (security@zentri.dev, 2026-12-02). Email Routing forwards it and `rcfrias@zentri.dev` to the owner's inbox (2026-12-02, [NEEDS.md](NEEDS.md#placeholders)).

## 3. Secrets and environments

- [ ] The environments `release`, `cloudflare-pages`, and `cloudflare-accounts`, each with you as a required reviewer, and the `v*` tag ruleset ([DEPLOY.md step 1](DEPLOY.md#1-github-repository-settings)).
- [ ] The public repository `zentri-repo/homebrew-tap` and the `HOMEBREW_TAP_TOKEN` secret ([DEPLOY.md step 2](DEPLOY.md#2-homebrew-tap)).
- [ ] The two Cloudflare API tokens and `CLOUDFLARE_ACCOUNT_ID` in their environments ([DEPLOY.md step 5](DEPLOY.md#5-cloudflare-api-tokens)). They need the Cloudflare account from section 5 of this list, so make that account first.
- [ ] Optional. Apple notarization: a paid Apple Developer Program membership, the five `MACOS_*` secrets, and the variable `ZENTRI_NOTARIZE_ENABLED` ([DEPLOY.md step 12](DEPLOY.md#12-apple-notarization-optional), [NEEDS.md, Credentials and accounts](NEEDS.md#credentials-and-accounts)). Skip it for the release candidate if you like. Without it, the cask and `install.sh` still work, and a browser download is blocked by Gatekeeper.

## 4. Key ceremonies

- [ ] The release signing key: make it, put its public key in `install.sh` and `install.ps1` in a pull request, and store the private key as `ZENTRI_RELEASE_SIGNING_KEY` ([DEPLOY.md step 3](DEPLOY.md#3-release-key-ceremony)). Made 2026-12-03 (`SHA256:P6hCpaIWg17NMhsbXb7UCoGSk2yeJuL3RrmMWYYFxB4`), and both installers trust it. The secret waits until the repository is public ([DEPLOY.md step 0](DEPLOY.md#0-decide-first)).
- [x] The license signing key (made 2026-12-03, `kid` `97cae0f56b5d160e`; the Worker secret is set at the first deploy): make it with `pnpm license:keygen`, put its public line in `pkg/license/keys.go` in a pull request, and keep the private key for the Worker's `LICENSE_SIGNING_KEY` secret ([NEEDS.md, Accounts Worker](NEEDS.md#accounts-worker), [ADR-0013 section 12](../adr/0013-accounts-and-license-keys.md#12-key-ceremony-and-rotation)). Until then no license verifies.

## 5. DNS and Cloudflare

- [x] The Cloudflare account and the `zentri.dev` zone. Both exist, and the zone's SSL and HSTS settings are applied (2026-12-02) ([DEPLOY.md step 4](DEPLOY.md#4-cloudflare-account-and-the-zentridev-zone)).
- [ ] The three Pages projects. `zentri-site` and `zentri-docs` exist (2026-12-02); `zentri-get` waits on the release key ([DEPLOY.md step 6](DEPLOY.md#6-pages-projects)).
- [ ] The accounts Worker: its D1 database, Turnstile widget, Resend domain and key, optional GitHub OAuth app, and the other secrets ([DEPLOY.md step 7](DEPLOY.md#7-the-accounts-worker), [NEEDS.md, Accounts Worker](NEEDS.md#accounts-worker)). Its sign-up records the terms and privacy versions, so set `TERMS_VERSION` and `PRIVACY_VERSION` after step 7 of this list, or redeploy when they change. As of 2026-12-03, the D1 database, Turnstile widget, Resend domain and key, license key, and all six required secrets are ready in the owner's local secrets file. The migrations and the first deploy wait for the legal review.
- [ ] Deploy `site`, `docs`, and `get`. `site` and `docs` are done (2026-12-02, from `cab6225`, with the CSP from `web/csp.mjs`); `get` waits on the release key ([DEPLOY.md step 8](DEPLOY.md#8-deploy-the-pages-sites)). The launch post stays a draft: it is served with `X-Robots-Tag: noindex` and is out of the sitemap and the RSS feed until `draft: true` is removed from its frontmatter.
- [ ] Custom domains and DNS records. `zentri.dev`, `docs.zentri.dev`, and the `www` redirect are done (2026-12-02, Active with SSL) ([DEPLOY.md step 9](DEPLOY.md#9-custom-domains-and-dns-records)), then the checks ([DEPLOY.md step 10](DEPLOY.md#10-check)).

## 6. Slack app

Optional for the release candidate. The bot is tested against a fake Slack only.

- [ ] A test workspace, the app from `integrations/slack-bot/manifest.yaml`, its tokens and IDs, and a Zentri integration token ([NEEDS.md, Slack](NEEDS.md#slack)). HTTP mode is the default and needs a public HTTPS URL for the bot.
- [ ] Run the bot against a real coordinator in that workspace, and record the result in [ROADMAP.md](ROADMAP.md).

## 7. Legal review

- [x] Fill the placeholders in `web/site/src/site.config.ts`, `CODE_OF_CONDUCT.md`, `SECURITY.md`, `NOTICE`, and `ee/LICENSE` (2026-12-02, [NEEDS.md, Placeholders](NEEDS.md#placeholders)).
- [x] Legal review of the Terms, Privacy, and Acceptable Use drafts, including the privacy page's new `accounts.zentri.dev` section, then remove the draft notices ([NEEDS.md, Decisions](NEEDS.md#decisions)). Approved 2026-12-03.
- [ ] Legal review of `ee/LICENSE` before a release that ships `ee/` code. `v0.1.0-rc.1` ships none.

## 8. Approve publishing

- [ ] Approve publishing packages and deploying the sites ([NEEDS.md, Decisions](NEEDS.md#decisions)).
- [ ] Decide whether to publish the Helm chart, for example as an OCI artifact to `ghcr.io/zentri-repo/charts` ([ADR-0018](../adr/0018-helm-chart.md)). Nothing publishes it today, and its default image is the `zentri-server` image above.
- [ ] Read the [`v0.1.0-rc.1` release notes](../release/v0.1.0-rc.1.md) and decide whether they go on the GitHub release as written.
- [ ] Decide the launch post: keep it a draft, edit it, or publish it by removing `draft: true`. Its numbers come from ADR-0006 and must stay the measured ones.

## 9. Tag

- [ ] Run the release workflow's dry run on `main`, then set `ZENTRI_RELEASE_ENABLED`, tag `v0.1.0-rc.1`, approve the `release` environment, check the draft, and publish it ([DEPLOY.md step 11](DEPLOY.md#11-first-release)).
- [ ] Install it by name, as a user would: `curl -fsSL https://get.zentri.dev | ZENTRI_VERSION=v0.1.0-rc.1 sh`, and `docker run --rm ghcr.io/zentri-repo/zentri-server:0.1.0-rc.1 --version`. A candidate does not update the Homebrew tap.
- [ ] When the candidate holds up, tag `v0.1.0` on the same commit and run [DEPLOY.md step 11](DEPLOY.md#11-first-release) as written. That release updates the tap and the image's `latest`.
