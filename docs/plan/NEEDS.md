# What the owner must supply

Zentri never invents these values. Each entry says what it is for and the milestone that first needs it.

## Decisions

| Item | Needed for | Status |
| --- | --- | --- |
| Legal review of the `ee/LICENSE` text, plus `<LEGAL_ENTITY_NAME>` ([ADR-0002](../adr/0002-open-core-boundary.md)) | Before the first release that ships `ee/` code | Owner approved the terms on 2026-11-24. Legal review is open. |
| GitHub organization and repository | CI on GitHub, CODEOWNERS, releases, Homebrew tap | Done. The repository is `zentri-repo/zentri` (private). The `<GITHUB_ORG>` placeholder is replaced everywhere except the historical text of ADR-0001. |
| CodeQL code scanning | Security analysis in CI | Waiting. Code scanning is unavailable for private repositories in a free organization. `codeql.yml` skips itself while the repository is private, and runs once it is public or the organization has GitHub Code Security. |
| Approval to publish packages (GHCR images, Homebrew tap, GitHub Releases) | M6 and M7 | Open. Publishing is built and gated. `release.yml` publishes only for a `v*` tag, with the variable `ZENTRI_RELEASE_ENABLED` set to `true` and an approval of the `release` environment, and makes a draft release ([ADR-0014](../adr/0014-distribution-and-deploy.md), [DEPLOY.md](DEPLOY.md) step 11). |
| Approval to deploy `zentri.dev`, `docs.`, `get.`, and `accounts.` | M6 | Open. `deploy-web.yml` runs only by hand on `main`, with `ZENTRI_DEPLOY_ENABLED` set to `true` and an approval of the `cloudflare-pages` or `cloudflare-accounts` environment ([DEPLOY.md](DEPLOY.md)). Nothing is deployed. |
| Make `zentri-repo/zentri` public, or move the organization to GitHub Enterprise, before the first release | Anonymous installs from GitHub Releases, and required reviewers on the release and deploy environments | Open. While the repository is private, `curl -fsSL https://get.zentri.dev \| sh` gets 404, and an environment secret has no reviewer in front of it, so add none until this is settled ([DEPLOY.md](DEPLOY.md) step 0). |
| Whether a pending Slack delivery may be deleted unsent once it is 30 days old | The outbox prune ([ADR-0010](../adr/0010-slack-bot.md)) | Built that way in M6 slice C. The in-app notice stays. Open for the owner to confirm. |
| Raise the Go floor in `go.mod` from 1.25.7 to 1.26 | Newest goose, client_golang, OpenTelemetry, `x/text`, and `x/time` | Done. Owner approved on 2026-11-24. `go.mod` declares `go 1.26.0` and every direct dependency is on its newest release ([ADR-0005](../adr/0005-coordinator-persistence-claims-audit.md#pinned-dependencies)). |
| Whether the docs may recommend `embeddinggemma:300m` for the LLM judge setup. Its Ollama license is Google's Gemma Terms of Use, not an open-source license. `nomic-embed-text` and `qwen3:4b-instruct` are Apache-2.0 | `deploy/.env.example`, the README, ADR-0006 | Done. Owner decided on 2026-11-28 that the docs keep recommending it, with the note about Google's Gemma terms. Zentri never ships the model, and an operator pulls it. The code default stays `nomic-embed-text`, which caught fewer paraphrases with the judge on the training set ([ADR-0006](../adr/0006-intent-pipeline.md#calibrated-defaults)). |
| Strong database passwords for any shared deployment: `POSTGRES_PASSWORD` and `ZENTRI_APP_DB_PASSWORD` in `deploy/.env` | Running the Compose stack anywhere another person can reach it | Open. The Compose defaults are for local development only. |
| The M3 defaults: edits fail closed when the coordinator is unreachable, with a per-project switch to fail open, a static session-token bearer instead of OAuth, OpenCode V2 only, plans that do not claim files, and no M5 tools | MCP and the agent kits | Done. The owner set them in the M3 slice 1 brief on 2026-11-28 ([ADR-0007](../adr/0007-mcp-and-agent-adapters.md#slice-1-as-built)). M5 slice A added the M5 tools ([ADR-0009](../adr/0009-questions-decisions-approvals.md)). |
| Where a session reads `edits_fail_open`. In local-dev the agent could edit `.zentri/session.json` and flip it | Fail-closed edits in local-dev | Done. Owner decided in the M3 slice 2 brief on 2026-11-28. The launcher writes it into a `0600` state file next to the session token, outside the worktree, and the hooks refuse a state file that others can read or that names another session. In local-dev the agent runs as the same user and can still change that file, so this is defense in depth only. The M4 sandbox keeps the file out of the agent's reach ([ADR-0007](../adr/0007-mcp-and-agent-adapters.md#slice-2-as-built)). |
| What `zt done` does with uncommitted work in a worktree or a sandbox. M4 brought home commits only and deleted the rest with the sandbox | The `local-dev` and `openshell` launchers | Done. Owner decided in the M5 slice A brief on 2026-11-29. `zt done` refuses, lists the files, and changes nothing, and push and pull request are opt-in flags ([ADR-0009](../adr/0009-questions-decisions-approvals.md#11-zt-done)). A sandbox whose agent has exited can only be dropped with its uncommitted work, since nothing can commit there. A flag to keep or discard that work is open. |

| Legal review of the website's Terms, Privacy, and Acceptable Use drafts in `web/site/src/pages/legal/` | Before the site is deployed | Open. Each page says "DRAFT: requires legal review" at the top ([ADR-0012](../adr/0012-website-and-docs.md)). |
| The home page headline. ADR-0012 picked option B and lists options A, C, and D | The marketing site | Open. Change `headline` in `web/site/src/site.config.ts` to pick another. |
| Whether the site uses analytics, and which: Plausible or Cloudflare Web Analytics | The marketing site | Open. Off by default, and the site makes no third-party request. `PUBLIC_ANALYTICS` at build time turns one on ([ADR-0012](../adr/0012-website-and-docs.md) decision 7). |
| Renew `securityTxtExpires` in `web/site/src/site.config.ts` before 2027-11-29 | A valid `/.well-known/security.txt` (RFC 9116) | Open. A unit test fails once the date passes. |

## Placeholders

The website reads all of its placeholders from `web/site/src/site.config.ts`, so each one is filled in there once.

| Placeholder | Used in |
| --- | --- |
| `<CONTACT_EMAIL>` | `CODE_OF_CONDUCT.md`, the website's pricing, legal, and contact links |
| `<SECURITY_EMAIL>` (planned: security@zentri.dev) | `SECURITY.md`, website security page, `security.txt` |
| `<LEGAL_ENTITY_NAME>`, `<ADDRESS>`, `<COUNTRY_OF_INCORPORATION>` | `ee/LICENSE`, the website's legal pages and footer |

## Credentials and accounts

Never paste these into chat or commit them. Each one goes into a CI secret or a local file with mode `0600`.

| Credential | Needed for | Milestone |
| --- | --- | --- |
| A `go-import` meta tag served at `https://zentri.dev/zentri?go-get=1` | `go install zentri.dev/zentri/...`. The marketing site builds the tag (M6 slice A). It needs the site deployed and the repository public | M6 |
| Optional. An OpenAI-compatible endpoint and key for a hosted embedding model or LLM | Calibrating a hosted embedding model, and checking the LLM extractor against a real model. M2 and M2.5 need neither. The offline hash embedder and the heuristic extractor are the defaults, the clients are tested against fake servers, and the local Ollama embedders and the `qwen3:4b-instruct` judge were calibrated without a key ([ADR-0006](../adr/0006-intent-pipeline.md#calibrated-defaults)). OpenAI's `text-embedding-3` models and hosted judges are not measured. Put a key in a `0600` file and set `ZENTRI_EMBED_API_KEY_FILE` or `ZENTRI_LLM_API_KEY_FILE`. | M2 (optional) |
| A push of `main` to GitHub, which runs `.github/workflows/openshell.yml` on `ubuntu-latest` | Done. The first Linux run of `make e2e-openshell` failed at `e4e0be8`, because a bridge supervisor cannot reach a native Linux gateway on loopback. With the supervisor on the host network, OpenShell's default, run 46319718637 passed on 2026-11-29. The sandbox reached a coordinator on 127.0.0.1 through `host.openshell.internal`, and the egress checks held ([ADR-0008](../adr/0008-sandbox-launcher-and-merge-check.md#deviations), 25) | M4 |
| Optional. OpenShell providers on the gateway for Claude Code, Codex, and OpenCode, made from test accounts, never the owner's, and named in `ZENTRI_OPENSHELL_PROVIDERS` | A smoke test of each vendor image with its real agent in a sandbox. The three images built on arm64 on 2026-11-29, and no vendor agent has run in one. Whether Codex's own `bwrap` sandbox starts inside OpenShell is a guess | M4 (optional) |
| Optional. An OpenShell provider with a git credential for a test repository | Pushing from inside the sandbox, which the policy allows for the origin repository only. Without it, `zt done` brings work home through a bundle | M4 (optional) |
| Optional. A machine with Codex CLI 0.172.0 and OpenCode v2.4.2, each signed in to a test account, never the owner's | Running the Codex and OpenCode kits in their agents. Slice 1 checked them against docs, source, and a Node driver only | M3 (optional) |
| Optional. A Claude Code test account, never the owner's | A smoke test that runs a real Claude Code session against the kit. `scripts/e2e-m3.sh` runs only `claude plugin validate --strict` | M3 (optional) |
| A test repository, never a production one, with permission to add a workflow, secrets, variables, and branch protection | Running the merge check on GitHub. `scripts/e2e-m4.sh` runs the Action's script against a fake GitHub API only | M4 |
| A coordinator that GitHub's runners can reach over TLS, such as a public HTTPS URL or a self-hosted runner on the tailnet | The Action and the App call `POST /v1/projects/{id}/merge-check` from GitHub's side | M4 |
| For the Action: an integration token with scope `checks:read` in the secret `ZENTRI_CHECK_TOKEN`, the variables `ZENTRI_URL` and `ZENTRI_PROJECT_ID`, and branch protection that requires `zentri merge check`. While `zentri-repo/zentri` is private, either allow other repositories to use its actions or copy the action into the test repository ([setup](../../integrations/github-check/README.md#setup)) | The Action as a gate | M4 |
| For the App: a GitHub App the owner creates with Checks read and write, Pull requests read, Metadata read, and the `pull_request` event. Its App ID and private key, a webhook secret of at least 16 bytes, a webhook URL over TLS, a host to run `zentri-github-check`, the repository-to-project map, a `checks:read` integration token, and branch protection that requires `zentri/merge-check` ([setup](../../integrations/github-check/app/README.md#what-the-owner-creates)) | The App as a gate. It is tested only against fakes until then | M4 |
| A Slack workspace, the Slack app, its tokens and IDs, and a Zentri integration token, as [Slack](#slack) lists | Running the Slack bot in a real workspace. Its tests use a fake Slack and a fake coordinator, and `scripts/e2e-m5b.sh` runs it between a fake Slack and the real coordinator in HTTP mode. Socket Mode, which is opt-in, has not run | M5 slice B |
| Optional. For each project that turns on the model router, the `cheap` and `frontier` model names for each agent it uses, and an API key test account, never the owner's, for Claude Code, Codex, or OpenCode | A lead sets the names with `zt router set` ([ADR-0011](../adr/0011-model-router.md)). Zentri ships no default model names. A smoke test that a real agent starts on a routed model. `scripts/e2e-m5b.sh` checks the `--model` argv of a fake `claude` only | M5 slice B (optional) |
| Optional. A GitHub test repository, never a production one, with a `gh` login or a token for it | A smoke test of `zt done --push --pr` against real GitHub. The tests push to a local bare repository and open pull requests against a fake GitHub API and a fake `gh` only | M5 (optional) |
| Cloudflare account ID, API token, D1 database ID, Turnstile site key and secret | Accounts Worker, Pages | M6 |
| The accounts Worker's D1 database, Turnstile widget, Resend key, optional GitHub OAuth app, license signing key, and settings, as [Accounts Worker](#accounts-worker) lists | Running `web/accounts` for real. Until then it runs only under `wrangler dev` with a local D1, the console email adapter, and Turnstile's test keys | M6 slice B |
| DNS changes for `zentri.dev` | Site, docs, accounts, install script | M6 (records listed in `DEPLOY.md`) |
| The release signing key, an SSH Ed25519 key the owner makes in the key ceremony ([DEPLOY.md](DEPLOY.md) step 3). Its public key replaces the placeholder in `deploy/install/install.sh` and `install.ps1`, and its private key goes in the `release` environment secret `ZENTRI_RELEASE_SIGNING_KEY` | Signing `checksums.txt` for every release. Until then every install stops at the signature check and `scripts/build-get-site.sh` refuses to build `get.zentri.dev` | M6 |
| The public repository `zentri-repo/homebrew-tap`, and a fine-grained token with Contents read and write on that repository only, in the `release` environment secret `HOMEBREW_TAP_TOKEN` | `brew install --cask zentri-repo/tap/zentri` ([DEPLOY.md](DEPLOY.md) step 2) | M6 |
| The GitHub environments `release`, `cloudflare-pages`, and `cloudflare-accounts`, each with the owner as a required reviewer, a tag ruleset for `v*`, and the variables `ZENTRI_RELEASE_ENABLED` and `ZENTRI_DEPLOY_ENABLED` | The gates on `release.yml` and `deploy-web.yml` ([DEPLOY.md](DEPLOY.md) step 1). GHCR needs no secret: the release job pushes with its own `GITHUB_TOKEN`. After the first push, set the `zentri-server` package to public | M6 |
| Two Cloudflare API tokens limited to the account and the `zentri.dev` zone: Pages Edit, and Workers Scripts Edit, D1 Edit, and Workers Routes Edit. Each goes with `CLOUDFLARE_ACCOUNT_ID` into its environment as `CLOUDFLARE_API_TOKEN` | `deploy-web.yml` ([DEPLOY.md](DEPLOY.md) step 5). The three Pages projects and the accounts Worker's first deploy are made once from the owner's own terminal (steps 6 and 7) | M6 |
| A Postgres role for migrations that is a superuser or a member of `zentri_retention` | Migration `00012` makes `zentri_retention` own `prune_slack_deliveries()`. The Compose owner is a superuser. Helm and managed Postgres need this checked ([server/migrations/README.md](../../server/migrations/README.md)) | M6 |
| Optional. An Apple Developer account, its Developer ID certificate, and an App Store Connect API key | Signing and notarizing the macOS binaries. Until then the cask removes `com.apple.quarantine` after install ([ADR-0014](../adr/0014-distribution-and-deploy.md)) | M7 (optional) |
| Optional. A Windows 10 or 11 machine with Windows PowerShell 5.1 and the OpenSSH Client feature | Running `install.ps1` on Windows. Its tests ran under PowerShell 7 on Linux only | M6 (optional) |

## Slack

The Slack bot ([ADR-0010](../adr/0010-slack-bot.md)) needs these to run in a real workspace. Until then it runs only against the fake Slack in `integrations/slack-bot/src/fake`. Put each secret in its own file with mode `0600`, outside the repository, and name the file in the bot's `_FILE` variable. The IDs are not secret. [The bot's README](../../integrations/slack-bot/README.md#set-up-the-app) has the steps.

| Item | Where it goes |
| --- | --- |
| A test Slack workspace where you may install apps | You create the app there. |
| The Slack app, created from `integrations/slack-bot/manifest.yaml` and installed to the workspace | Slack. First set the request URLs. For Socket Mode, change the lines that the manifest's comments name. |
| The bot token (`xoxb-`) | A `0600` file named in `SLACK_BOT_TOKEN_FILE`. |
| For Socket Mode, opt-in with `SLACK_MODE=socket`: an app-level token (`xapp-`) with the scope `connections:write` | A `0600` file named in `SLACK_APP_TOKEN_FILE`. |
| For HTTP mode, the default: the signing secret, and a public HTTPS URL that reaches the bot's `/slack/events` | The secret goes in a `0600` file named in `SLACK_SIGNING_SECRET_FILE`. The URL goes in the manifest's slash command `url` and `settings.interactivity.request_url`. |
| The team ID, the bot ID, and the bot user ID, which `auth.test` returns for the bot token | `SLACK_TEAM_ID`, `SLACK_BOT_ID`, and `SLACK_BOT_USER_ID`. |
| A Zentri integration token with the single scope `slack:act-as-verified-user`, which an admin issues with `POST /v1/integration-tokens` | A `0600` file named in `ZENTRI_TOKEN_FILE`. The coordinator's URL goes in `ZENTRI_URL`. |

## Accounts Worker

The accounts Worker ([ADR-0013](../adr/0013-accounts-and-license-keys.md)) needs these before it serves real people. The first deploy reads the secrets from a `0600` file outside the repository, and later changes use `wrangler secret put`, as [DEPLOY.md](DEPLOY.md) step 7 says. The variables go in `web/accounts/wrangler.jsonc`. Making these and deploying wait for the owner.

| Item | Where it goes |
| --- | --- |
| The Cloudflare account and the Worker's API token | The `cloudflare-accounts` environment, as [DEPLOY.md](DEPLOY.md) step 5 says. |
| A D1 database named `zentri-accounts`, made with `wrangler d1 create zentri-accounts` | Its ID replaces the all-zero `database_id` in `wrangler.jsonc`. `wrangler d1 migrations apply DB --remote` applies `web/accounts/migrations`. |
| A Turnstile widget for the accounts hostname | The site key is the secret `TURNSTILE_SITE_KEY`, and the secret key is the secret `TURNSTILE_SECRET_KEY`. Production refuses Cloudflare's test secrets. |
| A Resend account, a verified sending domain, and an API key that can only send, limited to that domain | The key is the secret `RESEND_API_KEY`. The sender on that domain goes in `EMAIL_FROM`, now `Zentri <accounts@zentri.dev>`. |
| Optional. A GitHub OAuth app whose callback URL is `<PUBLIC_URL>/auth/github/callback` | The client ID is the secret `GITHUB_CLIENT_ID`, and the client secret is the secret `GITHUB_CLIENT_SECRET`. Without both, the GitHub buttons do not show. |
| The license signing key, made in the key ceremony of [ADR-0013 section 12](../adr/0013-accounts-and-license-keys.md#12-key-ceremony-and-rotation) with `pnpm license:keygen --out <path>` | The private key file is the secret `LICENSE_SIGNING_KEY`. Its public line goes in `pkg/license/keys.go` in a pull request. Until then no license verifies on any coordinator. |
| A random value of at least 16 characters, for example from `openssl rand -base64 32` | The secret `RATE_LIMIT_SECRET`. It keys the HMAC of each IP and email in the rate-limit table. |
| The admin's email address | The secret `ADMIN_EMAIL`. That person signs up and verifies like anyone else. |
| The terms of service and privacy policy, with legal review, and the date of each version | `TERMS_URL`, `TERMS_VERSION`, `PRIVACY_URL`, and `PRIVACY_VERSION`. Each sign-up stores the versions it accepted. |
| How many days a license runs | `LICENSE_VALIDITY_DAYS`, now 365. |
| Later. A Paddle Billing account and its webhook secret | The secret `PADDLE_WEBHOOK_SECRET`. Without it `/webhooks/paddle` answers 404. |
| The hostname `accounts.zentri.dev` | Cloudflare makes its DNS record at the first deploy, from the Worker's custom domain route ([DEPLOY.md](DEPLOY.md) step 7). `PUBLIC_URL` in `wrangler.jsonc` names it. |

## GitHub organization name

The owner chose `zentri-repo`. The Go import path is `zentri.dev/zentri` ([ADR-0001](../adr/0001-languages-and-monorepo.md)), so the organization name never appears in imports and can change later at low cost.
