---
title: The ADR process
description: When to write an architecture decision record, how to propose, accept and supersede one, and the list of accepted ADRs.
sidebar:
  order: 5
---

An architecture decision record (ADR) records one decision that is hard to reverse, with the reasons for it. Zentri's ADRs live in `docs/adr/` in the repository. They are the source for why the code works the way it does.

## When to write one

Write an ADR before you build, when a change:

- adds a dependency to the core;
- changes the data model;
- changes the auth model or the token scopes;
- moves the open-core boundary.

A bug fix or a change that follows an existing ADR needs none.

## Propose a decision

1. Copy `docs/adr/template.md` to the next free number, as `NNNN-title.md`.
2. Set the status to `Proposed`, the date, and the deciders.
3. Fill in the four sections: Context, Decision, Consequences, and Alternatives considered.
4. Add a row for it to the table in `docs/adr/README.md`.
5. Open a pull request. Discussion happens there.
6. A maintainer sets the status to `Accepted` when the pull request merges.

The template:

```markdown wrap
# NNNN. Title

- Status: Proposed
- Date: YYYY-MM-DD
- Deciders: <names or roles>

## Context

What forces are at play. Facts, constraints, and the versions of external tools you checked.

## Decision

What we will do, stated as a rule.

## Consequences

What becomes easier, what becomes harder, and what we must now do.

## Alternatives considered

Each option you rejected, with the reason.
```

## Change a decision

Do not rewrite an accepted ADR. To reverse it, write a new ADR that supersedes it.

Several accepted ADRs end with an "As built" section. It records where the built code differs from the plan, so the ADR stays true without a rewrite. The status line says what is not built yet.

## The ADRs

:::note
The repository is private for now, so these links work only for people with access.
:::

| ADR | Title | Status |
| --- | --- | --- |
| [0001](https://github.com/zentri-repo/zentri/blob/main/docs/adr/0001-languages-and-monorepo.md) | Languages and monorepo layout | Accepted |
| [0002](https://github.com/zentri-repo/zentri/blob/main/docs/adr/0002-open-core-boundary.md) | Open-core boundary | Accepted. The `ee/` license text needs legal review. |
| [0003](https://github.com/zentri-repo/zentri/blob/main/docs/adr/0003-auth-model-and-tokens.md) | Auth model and tokens | Accepted |
| [0004](https://github.com/zentri-repo/zentri/blob/main/docs/adr/0004-sandbox-strategy-openshell.md) | Sandbox strategy and OpenShell version | Accepted |
| [0005](https://github.com/zentri-repo/zentri/blob/main/docs/adr/0005-coordinator-persistence-claims-audit.md) | Coordinator persistence, file claims, and audit chain | Accepted |
| [0006](https://github.com/zentri-repo/zentri/blob/main/docs/adr/0006-intent-pipeline.md) | Intent pipeline: extraction, embedding, matching, and registration | Accepted |
| [0007](https://github.com/zentri-repo/zentri/blob/main/docs/adr/0007-mcp-and-agent-adapters.md) | MCP server and agent adapters | Accepted. M8 built the doc-text signal differently, as ADR-0017 records. |
| [0008](https://github.com/zentri-repo/zentri/blob/main/docs/adr/0008-sandbox-launcher-and-merge-check.md) | Sandbox launcher, merge check, and M4 enforcement | Accepted. The Go SDK prototype is not built. Claude Code has run in a sandbox. Codex and OpenCode have not. |
| [0009](https://github.com/zentri-repo/zentri/blob/main/docs/adr/0009-questions-decisions-approvals.md) | Questions, decisions, approvals, and PRDs | Accepted |
| [0010](https://github.com/zentri-repo/zentri/blob/main/docs/adr/0010-slack-bot.md) | The Slack bot: identity links, acting as a linked user, and a delivery outbox | Accepted. One real workspace has run linking and the message shortcut. |
| [0011](https://github.com/zentri-repo/zentri/blob/main/docs/adr/0011-model-router.md) | The model router: cheap or frontier, decided by rules, applied by the kit | Accepted. Off by default. |
| [0012](https://github.com/zentri-repo/zentri/blob/main/docs/adr/0012-website-and-docs.md) | Website and docs: two static Astro sites, generated references, and quality gates in CI | Accepted. Deployed. |
| [0014](https://github.com/zentri-repo/zentri/blob/main/docs/adr/0014-distribution-and-deploy.md) | Distribution and deploy: signed installers, a checked release dry run, and gated Cloudflare deploys | Accepted. In use since v0.1.0-rc.1. |
| [0017](https://github.com/zentri-repo/zentri/blob/main/docs/adr/0017-doc-text-near-duplicate-symbols.md) | Doc text as a second signal for near-duplicate symbols | Accepted. Doc thresholds are measured for the offline lexical scorer and two Ollama models only. |

The table in `docs/adr/README.md` is the full list.

## Limitations

- No check enforces the four sections or the status line. Reviewers do.
- These docs do not copy the ADRs. Read them in the repository.

## Related

- [Development setup](/contributing/)
- [Architecture tour](/contributing/architecture/)
- [PRDs and ADRs](/concepts/prds-and-adrs/)
