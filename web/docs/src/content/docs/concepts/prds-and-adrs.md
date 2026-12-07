---
title: PRDs and ADRs
description: How an agent writes a product requirements document for its intent and records design decisions as ADRs, following the zentri-prd and zentri-adr skills.
sidebar:
  order: 8
---

Zentri does not draft documents. The agent writes them, and two template skills in its kit tell it when and how. The `zentri-prd` skill covers a product requirements document (PRD), which says what to build and why. The `zentri-adr` skill covers an architecture decision record (ADR), which writes down a design choice that other code and other sessions must follow.

The coordinator stores both. A PRD is a series of numbered revisions on the session's intent, saved with `zentri_update_prd`. An ADR is a decision record, saved with `zentri_propose_decision`. Neither one is written to your repository.

## How it works

### The PRD

A PRD belongs to an intent, not to a session. Every session on the same intent writes to the same PRD. Anyone in the org with role viewer or above can read it over HTTP.

`zentri_update_prd` takes three fields.

| Field           | What it holds                                                          |
| --------------- | ---------------------------------------------------------------------- |
| `title`         | The feature name, at most 200 bytes.                                    |
| `body`          | The whole PRD in Markdown, at most 32 KiB.                              |
| `base_revision` | The revision you edited. Send `0` for the first one.                   |

Each save stores a new revision, numbered one past the latest. Nothing is overwritten. The coordinator takes a per-intent lock for the write, so two sessions on one intent save one at a time. If another writer saved first, your `base_revision` is stale and the save fails with 409 `stale_revision`.

```text
the PRD is at revision 3, not 2; read revision 3, merge your change into it, and send base_revision 3
```

The coordinator records the session's owner as the author, redacts text that looks like a credential, and writes a `prd.update` audit entry. A session with no intent gets 422, and an ended session gets 409 `session_ended`.

The reply carries `intent_id`, `revision`, `title`, `redacted`, `created_at`, and a `next` line such as "Send base_revision 1 with the next revision."

### The zentri-prd skill

The skill tells the agent to write a PRD before it writes code for feature-size work. That means behavior a person can see, work that spans several packages or sessions, or a task whose scope it would otherwise guess. A bug fix, a refactor that changes no behavior, or a one-file change needs no PRD. The PRD says what and why. The plan the agent sends with `zentri_submit_plan` says how.

The template has these sections. The agent writes "None." in a section that has nothing.

```text
# <Feature name>
## Problem
## Users
## Goals
## Non-goals
## Requirements
## Acceptance criteria
## Open questions
1. <The question.> Asked as <question_id>. Pending.
```

Each open question that a person must settle becomes one `zentri_ask` call with `kind: "product"`. The agent writes the `question_id` into the Open questions section and saves the PRD. It does not stop to wait. When the answer arrives, it folds the answer into the sections it changes and saves a new revision. When a question expires, it writes its assumption next to the question. [Questions and decisions](/concepts/questions-and-decisions/) covers asking, routing, and expiry.

### The zentri-adr skill

The skill tells the agent to record a decision when it chooses something hard to undo or that others build on. That includes a data shape, a wire format, a dependency, a module boundary, how errors or retries work, and anything on the high-risk list. A choice that stays inside one function needs no ADR.

1. The agent searches first with `zentri_search_decisions`.
2. An accepted decision on the subject is the rule. The agent follows it and names it in its plan.
3. If an accepted decision no longer fits, the agent proposes a new one with `supersedes` set to the old one's ID, instead of working around it.
4. A proposed decision is still waiting for review, so the agent does not build on it.
5. Otherwise the agent proposes a decision. When in doubt it sets `risk` to `high`.

The fields of `zentri_propose_decision` map to the sections of an ADR.

| Field          | ADR section                       |
| -------------- | --------------------------------- |
| `title`        | `# <Title>`                       |
| `context`      | `## Context`                      |
| `decision`     | `## Decision`                     |
| `consequences` | `## Consequences`                 |
| `alternatives` | `## Alternatives considered`      |

### How decisions relate to ADRs

Each decision is one ADR. Its status is `proposed`, `accepted`, `rejected`, or `superseded`, and `supersedes` links it to the decision it replaces. A low-risk decision is accepted at once. A high-risk one waits for a lead, and the merge check fails the session's branch until a lead approves it. [Questions and decisions](/concepts/questions-and-decisions/#proposing-a-decision) has the risk rules and the review flow.

An answer to a question does not create a decision. The coordinator keeps questions and decisions as separate records.

### Which kits carry the skills

The MCP server tells every agent to ask with `zentri_ask` instead of guessing and to record design choices with `zentri_propose_decision`. It adds "If your agent has the zentri-prd and zentri-adr skills, follow them." The skills reach each agent as follows. Every kit also carries the workflow skills `zentri-plan`, `zentri-implement` and `zentri-review` ([ADR-0023](https://github.com/zentri-repo/zentri/blob/main/docs/adr/0023-workflow-skills-and-retro.md)), the same way.

| Agent                     | Where the skills are                                                     |
| ------------------------- | ------------------------------------------------------------------------ |
| Claude Code               | The kit's plugin at `.zentri/claude-code`, with `zentri`, `zentri-prd`, and `zentri-adr` |
| OpenCode                  | The kit's `.zentri/opencode/skills`                                       |
| Codex with `openshell`    | `/etc/codex/skills/` in the sandbox                                       |
| Codex with `local-dev`    | None. Copy them yourself.                                                 |
| Another MCP client        | None. Copy the skill folders, or paste each `SKILL.md` without its `---` header. |

### Retros propose skill changes

A lead can turn on the retro loop for a project with `zt retro enable`. After a runner session ends `done` or `needs_human` with at least one signal, Zentri queues a retro intent. A signal is a question, a refused claim, an unclaimed edit, or a failed auto-merge check. The retro run reads a digest of the session and may change only `zentri/skills/`. The runner pushes nothing if it touches any other path or leaves a skill that fails the check. Its pull request is a draft, and the auto-merge check never passes a change to `zentri/skills/` or `adapters/skills/`, so a person reviews every skill change. A project queues at most 5 retros a day, and a retro never queues another ([ADR-0023](https://github.com/zentri-repo/zentri/blob/main/docs/adr/0023-workflow-skills-and-retro.md#e2-as-built)).

```sh
zt retro enable --project web     # leads only
zt retro session 0b6f3c1e-8d2a-4e5f-9a7b-1c2d3e4f5a6b   # the digest, for its owner or a lead
zt stats                          # "Retros opened", and the per-version skill table
```

## Use it

The agent saves a first revision with a call like this.

```json
{
  "title": "Invoice currency",
  "body": "# Invoice currency\n\n## Problem\n\nInvoices show no currency.\n\n## Users\n\nNone.\n",
  "base_revision": 0
}
```

Read a PRD over HTTP with your user token. Leave out `revision` to get the latest one.

```sh
curl -s -H "Authorization: Bearer $TOKEN" "$API/v1/intents/$INTENT_ID/prd?revision=2" | jq
```

Read the decisions with `zt`.

```sh
zt decisions                                # accepted and proposed decisions
zt decisions --status superseded,rejected
zt decisions show 0192f3b7                  # the full record and its review
```

Give a local Codex the template skills from a Zentri checkout.

```sh
mkdir -p ~/.agents/skills && cp -R adapters/skills/zentri-* ~/.agents/skills/
```

## Limitations

- No `zt` command and no MCP tool reads a PRD. `zentri_context` does not include it. After a 409, the skill tells the agent to read the latest revision, but only `GET /v1/intents/{intent_id}/prd` can.
- Zentri writes no PRD or ADR file to your repository. The records live in the coordinator's database.
- The skills are guidance. The coordinator does not check that a PRD follows the template, or that feature work has a PRD at all.
- A local Codex kit carries no skills, and neither does a generic MCP client.
- The `zentri-adr` skill asks for a search query of at most 500 bytes and says search returns up to 10 results. The tool accepts 1 KiB and a `limit` of up to 20.

## Related pages

- [Questions and decisions](/concepts/questions-and-decisions/) explains asking, answer reuse, risk, review, and the merge check.
- [Intents and dedup](/concepts/intents-and-dedup/) explains the intent a PRD belongs to.
- [Sessions and forks](/concepts/sessions-and-forks/) explains the session that writes a PRD.
- [Approving decisions](/guides/approving-decisions/) walks a lead through a review.
- The agent pages for [Claude Code](/agents/claude-code/), [Codex](/agents/codex/), [OpenCode](/agents/opencode/), and [generic MCP clients](/agents/generic-mcp/) cover each kit.
- The [MCP tools reference](/reference/mcp-tools/) lists every field of `zentri_update_prd` and `zentri_propose_decision`.
- The [HTTP API reference](/reference/http-api/) documents the PRD routes.
