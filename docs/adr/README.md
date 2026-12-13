# Architecture decision records

Each ADR records one decision. File names follow `NNNN-title.md`. Every ADR has four sections: Context, Decision, Consequences, and Alternatives considered.

To propose a decision, copy `template.md` to the next free number, set the status to `Proposed`, and open a pull request. A maintainer sets the status to `Accepted` when the pull request merges. To reverse a decision, write a new ADR that supersedes the old one. Do not rewrite an accepted ADR.

| ADR | Title | Status |
| --- | --- | --- |
| [0001](0001-languages-and-monorepo.md) | Languages and monorepo layout | Accepted |
| [0002](0002-open-core-boundary.md) | Open-core boundary | Accepted (license text needs legal review) |
| [0003](0003-auth-model-and-tokens.md) | Auth model and tokens | Accepted |
| [0004](0004-sandbox-strategy-openshell.md) | Sandbox strategy and OpenShell version | Accepted |
| [0005](0005-coordinator-persistence-claims-audit.md) | Coordinator persistence, file claims, and audit chain | Accepted |
| [0006](0006-intent-pipeline.md) | Intent pipeline: extraction, embedding, matching, and registration | Accepted |
| [0007](0007-mcp-and-agent-adapters.md) | MCP server and agent adapters | Accepted (doc text built by ADR-0017) |
| [0008](0008-sandbox-launcher-and-merge-check.md) | Sandbox launcher, merge check, and M4 enforcement | Accepted (Go SDK prototype not built; no vendor agent run in a sandbox) |
| [0009](0009-questions-decisions-approvals.md) | Questions, decisions, approvals, and PRDs | Accepted |
| [0010](0010-slack-bot.md) | The Slack bot: identity links, acting as a linked user, and a delivery outbox | Accepted (built against a fake Slack) |
| [0011](0011-model-router.md) | The model router: cheap or frontier, decided by rules, applied by the kit | Accepted (off by default) |
| [0012](0012-website-and-docs.md) | Website and docs: two static Astro sites, generated references, and quality gates in CI | Accepted (not deployed) |
| [0013](0013-accounts-and-license-keys.md) | Accounts Worker and offline license keys | Accepted (nothing deployed, no signing key yet) |
| [0014](0014-distribution-and-deploy.md) | Distribution and deploy: signed installers, a checked release dry run, and gated Cloudflare deploys | Accepted (nothing published or deployed) |
| [0015](0015-release-candidate-demo-and-notarization.md) | Release candidate versioning, the recorded demo, and Apple notarization | Accepted (nothing tagged; notarization off) |
| [0016](0016-cli-token-storage.md) | CLI token storage: the OS keychain, with the 0600 file as the fallback | Accepted (keychain checked by hand on macOS only) |
| [0017](0017-doc-text-near-duplicate-symbols.md) | Doc text as a second signal for near-duplicate symbols | Accepted (doc thresholds measured for the lexical scorer and two Ollama models) |
| [0018](0018-helm-chart.md) | The Helm chart: migrations in an init container, secrets by reference, and Postgres you bring | Accepted (not published) |
| [0019](0019-factory-runner.md) | The factory runner: queued work runs on a team's runner, with credentials named and never held | Proposed (M9 slice D, not built) |
| [0020](0020-pull-request-report.md) | The pull request report: written from what the coordinator holds, with a risk label that never says less than the facts | Accepted (M9 slice A; no GitHub App renders it yet) |
| [0021](0021-triggers.md) | Triggers: a lead's schedules, webhooks, and Slack channels register queued intents through the duplicate check | Accepted (M9 slice B; the Slack bot does not pass channel messages on yet) |
| [0022](0022-automerge-eligibility.md) | Auto-merge eligibility: a second, fail-closed check that a lead turns on, with budgets CI reports | Accepted (M9 slice C; the GitHub App does not run the eligibility check yet) |
| [0023](0023-workflow-skills-and-retro.md) | Workflow skills: three skills in every kit, repo-local overrides, and a skill version on each session | Accepted (M9 slice E1; the E2 retro is not built) |
| [0024](0024-curated-knowledge-base.md) | Curated knowledge base: one ranked query over four project sources, and documents people add | Accepted (M9 slice F1) |
| [0025](0025-factory-metrics.md) | Factory metrics: run outcomes the coordinator keeps, and pull request facts the GitHub App reports | Accepted (M9 slice G; no real GitHub installation has reported yet) |
| [0026](0026-one-command-start.md) | One-command start: the CLI embeds the Compose stack and the starter projects | Accepted |
| [0027](0027-worktree-setup-step.md) | Worktree setup step: a script the repository commits, run only after a person approves its exact bytes | Accepted (not built) |
| [0028](0028-zt-join-and-browser-sign-in.md) | Joining a project: `zt join`, approval in the browser, and GitHub sign-in | Accepted (first build done: `zt join` with invite codes; GitHub sign-in, superadmin and removal are not built) |
| [0029](0029-admin-console-and-token-usage.md) | Admin console and token usage | Accepted (not built) |
| [0030](0030-phone-app.md) | Phone app: an installable web app for questions, approvals and requests | Accepted (not built) |
