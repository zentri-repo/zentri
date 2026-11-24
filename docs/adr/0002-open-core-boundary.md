# 0002. Open-core boundary

- Status: Accepted (owner approved the boundary and the `ee/LICENSE` terms on 2026-11-24). The license text still needs legal review and the licensor's legal entity name before it takes effect.
- Date: 2026-11-24

## Context

Zentri must be useful and trustworthy as open source. A team that self-hosts the Apache-2.0 core must be able to stop duplicate work, claim files, sandbox sessions, and block bad merges without paying. The paid tiers (Team and Business) need features that a company buys, not features that a single team needs to be safe.

## Decision

1. **Apache-2.0 core.** Everything outside `ee/` is Apache-2.0. The core includes:
   - the intent registry and dedup,
   - file claims and live overlap detection,
   - questions, decisions (ADRs), PRDs, and single-approver approvals,
   - the MCP server, all agent adapters, and the git pre-commit hook,
   - the sandbox launchers (OpenShell and local-dev),
   - the CLI, the GitHub merge check, and the basic Slack bot (`/zentri request`, question answers, approve and reject),
   - the model router, metrics, `zt stats`, and the audit log with its hash chain.
2. **Source-available `ee/`.** Code under `ee/` uses the Zentri Enterprise License. It covers:
   - SSO (OIDC and SAML) and SCIM provisioning,
   - audit log export and streaming to a SIEM,
   - multiple organizations in one install,
   - approval policy rules (multi-approver, per-path rules, separation of duties),
   - advanced Slack flows (channel intake, triage queues, digests),
   - dashboard analytics and cost reports across projects.
3. **Dependency direction.** Core code never imports `ee/`. `ee/` packages register themselves through interfaces that the core defines. CI builds and tests the core with `ee/` removed, so the core can never depend on it.
4. **License keys gate `ee/` at runtime.** The coordinator verifies an Ed25519-signed key offline with an embedded public key. It never phones home. When a key expires, the coordinator logs a warning every day, and `ee/` features stop after a 30-day grace period. **Core features never change behavior because of license state.**
5. **Release builds** include `ee/` code, gated by the license key. The `-tags oss` build excludes `ee/` entirely for people who want a pure Apache-2.0 binary.

## Consequences

- A security fix in the core never depends on an `ee/` change.
- Contributors must say which side of the line a new feature sits on. The default is core.
- Mixed-license release binaries need a clear notice in the README and in `zentri-server -version` output.
- The `ee/LICENSE` text in this repository is a placeholder and is not in force.

## Alternatives considered

- **Everything Apache-2.0, paid support only.** Rejected for now. It leaves no product reason to buy, beyond the setup package.
- **BSL or another delayed-open license for the whole repo.** Rejected. It weakens the "self-host with confidence" promise and complicates contributions.
- **Separate private `ee` repository.** Rejected. Source-available code in the same repo is easier to audit, and auditability is part of the security story.
- **Gate approvals behind `ee/`.** Rejected. A single-approver gate for high-risk ADRs is a safety feature, so it stays in the core. Only multi-approver policy rules are `ee/`.
