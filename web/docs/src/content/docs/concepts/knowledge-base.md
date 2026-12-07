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

## The context budget

Each session may receive a set number of bytes of search results, 64 KiB by default. A search answers with the best-ranked results that fit what is left, and its reply shows `budget` (`limit_bytes` and `used_bytes`). When the budget holds results back, the reply has a `note` saying so. Once the budget is spent, a search returns that note at once and searches nothing. The bytes counted are the results the agent receives. A search a person runs with `zt context search` is not counted.

```sh
zt context budget                 # this project's budget
zt context budget set 128KiB      # a lead or admin; 0 to 1MiB, 0 turns agent search off
zt status                         # each session's bytes used and the newest items it received
zt status 0192f3c4                # every item that session received
```

A change applies to running sessions at their next search. `zt status` lists, under each session, the bytes it used of the limit and the items it received, each with its kind, short ID, bytes and title. A session lists at most 200 items; later new items count in the totals only. The session's owner, viewers and above, and the session itself can read this. Another session cannot.

### Limits

| Limit | Value |
| --- | --- |
| Document title | One line, 1 to 200 bytes |
| Document body | 64 KiB of text |
| Live documents per project | 1,000, then 409 `too_many_documents` |
| Query | 1 KiB |
| Results | 10 by default, at most 50 |
| Snippet | 300 characters |
| Context budget per session | 64 KiB by default, 0 to 1 MiB |
| Items listed per session | 200 |

## Limitations

- One embedding covers a document's title and its first 8,192 characters. Text past that ranks by words only. Splitting long documents is planned.
- A document can still hold text written to steer an agent. Zentri marks it as data and names its author, but the agent decides what to do with it.
- Answered questions are searchable by every session in the project, not only the one that asked.
- PRD revisions saved before this release have no embedding and rank by text match.
- The budget counts the results, not the few bytes of reply around them. `zentri_search_decisions` is not counted.
- A remainder smaller than the best result still runs a search that serves nothing.

## Related pages

- [Questions and decisions](/concepts/questions-and-decisions/) explains the decisions and answers the search returns.
- [PRDs and ADRs](/concepts/prds-and-adrs/) explains PRD revisions.
- The [MCP tools reference](/reference/mcp-tools/) lists every field of `zentri_search_context`, and the [CLI reference](/reference/cli/) every flag of `zt context`.
