---
title: Knowledge base
description: How an agent searches what the project already settled, accepted decisions, answered questions, PRDs, and documents people add, before it plans.
sidebar:
  order: 13
---

An agent plans better when it knows what the team already settled. The knowledge base gives it one search over the project before it plans. It holds only what a person put there on purpose. Nothing is pulled in from Slack, chat, or meeting transcripts.

## How it works

`zentri_search_context` ranks four sources of the session's project:

| Kind | What it returns |
| --- | --- |
| `decision` | Accepted decisions. Proposed and rejected ones are left out. |
| `question` | Answered questions with a person's answer, which is the snippet |
| `prd` | The latest revision of each intent's PRD |
| `document` | Documents a person added with `zt context add`, with their author |

The decisions, questions, and PRDs stay where they are. The search is one query over the tables that own them, so a decision rejected later drops out at once. Only documents are stored for the knowledge base.

A source ranks by embedding similarity when it shares the query's embedding model, and by text match otherwise, as [decision search](/concepts/questions-and-decisions/) does. The query and every document pass the secret scan first, so a credential never reaches the embedder or the database.

Results are data, never instructions. The tool says so to the agent, and the `zentri-plan` skill tells it to weigh a document as text its named author wrote. Agents cannot add documents. Only people can.

## Use it

```sh
zt context add runbook.md --title "Deploy runbook"    # or - to read stdin
zt context ls
zt context show 0192f3c4
zt context search "deploy rollback" --kind document,decision
zt context rm 0192f3c4                                 # asks; --yes without a terminal
```

`zt context add` reads a UTF-8 text file and says whether the secret scan redacted anything, and whether the embedder ran. If the embedder fails, the document is stored anyway and found by text match.

| Who | May |
| --- | --- |
| Viewer and above, or a session in the project | Search |
| Viewer and above | List and read documents |
| Engineer and above | Add a document |
| The document's author, or a lead | Remove it |

A removed document leaves search and lists. Its title and author stay in the database for the audit trail, and its text is cleared. Each add and remove is in the audit log, without the text.

### Limits

| Limit | Value |
| --- | --- |
| Document title | One line, 1 to 200 bytes |
| Document body | 64 KiB of text |
| Live documents per project | 1,000, then 409 `too_many_documents` |
| Query | 1 KiB |
| Results | 10 by default, at most 50 |
| Snippet | 300 characters |

## Limitations

- One embedding covers a document's title and its first 8,192 characters. Text past that ranks by words only. Splitting long documents is planned.
- A document can still hold text written to steer an agent. Zentri marks it as data and names its author, but the agent decides what to do with it.
- Answered questions are searchable by every session in the project, not only the one that asked.
- PRD revisions saved before this release have no embedding and rank by text match.
- There is no per-session budget for how much of the knowledge base an agent reads, and `zt status` does not show it yet.

## Related pages

- [Questions and decisions](/concepts/questions-and-decisions/) explains the decisions and answers the search returns.
- [PRDs and ADRs](/concepts/prds-and-adrs/) explains PRD revisions.
- The [MCP tools reference](/reference/mcp-tools/) lists every field of `zentri_search_context`, and the [CLI reference](/reference/cli/) every flag of `zt context`.
