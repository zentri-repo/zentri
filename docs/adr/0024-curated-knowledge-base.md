# 0024. Curated knowledge base: one ranked query over four project sources, and documents people add

- Status: Accepted (M9 slice F1, as built on 2026-12-07)
- Date: 2026-12-07
- Deciders: owner (chose the M9 direction on 2026-12-02, [ROADMAP](../plan/ROADMAP.md#m9-the-software-factory))

## Context

An agent plans better when it knows what the team already settled. Zentri holds some of that today, but in pieces. `zentri_search_decisions` finds decisions (ADR-0009). Answered questions and PRDs can be read only one at a time, by ID. The runbooks, conventions and design notes a team keeps in its head or its wiki do not reach the agent at all.

M9 runs sessions with nobody watching. An unattended agent cannot ask a teammate in passing. Slice F gives it one place to search before it plans.

The owner decided on 2026-12-02 that the knowledge base holds only what a person adds on purpose. Nothing is ingested in bulk from Slack, Teams, Google Docs or meeting transcripts.

Each source is untrusted. A document is text a person pasted, and it may hold a credential or an instruction aimed at the agent. The query an agent sends may hold a credential too, and it can reach a hosted embedder.

## Decision

1. **Four sources, one project.** `zentri_search_context` and `GET /v1/projects/{project_id}/context/search` rank, within one project:
   - `decision`: accepted decisions. Proposed and rejected ones are left out, because an agent must not build on them.
   - `question`: answered questions with a human answer. The snippet is the answer. Answers from reuse copy a human answer, so they are left out as duplicates.
   - `prd`: the latest revision of each intent's PRD.
   - `document`: documents a person added with `zt context add` or `POST /v1/projects/{project_id}/context`.

   A caller may narrow the sources with `kinds`. The tool takes `query` (at most 1 KiB), `kinds` and `limit` (default 10, at most 50). Each result holds `kind`, `id`, `title`, a `snippet` of at most 300 runes, `score`, `created_at`, and, for documents only, `author`. The tool drops results from the end until the whole reply fits `MaxResultBytes`, and sets `more`.

2. **One union query, no copied index.** Search is one SQL statement, a `UNION ALL` over `decisions`, `questions` joined to `answers`, `prd_revisions`, and `context_documents`, each filtered to the project. The first three sources stay in the tables that own them. Nothing copies them into a separate index, so the knowledge base never holds a stale or orphaned copy, and a decision that is later rejected drops out of search at once. The cost is a query that scans four tables. Each table is already indexed by project, and a project's rows number in the thousands, not millions.

3. **Ranking as decisions rank.** A row scores the cosine of its embedding to the query's when both come from the current model. Otherwise it scores the trigram similarity of the query to its title and the first 8,192 runes of its text. This is the rule of ADR-0009, section 4.5, as amended. A question ranks by its own embedding, which is of the question text. PRD revisions gain `embedding` and `embedding_model` (migration 00025), written when the PRD is saved. A revision from before 00025 has none and ranks by trigrams. Scores of the two kinds are not comparable, so a list mixes them only while a project changes models or the embedder fails.

4. **Documents.** A document has a one-line title of 1 to 200 bytes and a body of 1 byte to 64 KiB of UTF-8 text with no NUL. The secret scan redacts the title and body before anything is stored, embedded or audited, and `redacted` records that it did. A text that grows past its limit once redacted is refused. One vector covers a document: the title plus the first 8,192 runes of the body. Splitting a long document into chunks is F2. The embedding runs before the transaction, so a slow model holds no lock. When the embedder fails, the document is stored without a vector, ranks by trigrams, and the add still succeeds with `embedded: false`.

   A project holds at most 1,000 live documents, counted under a per-project advisory lock, then 409 `too_many_documents`.

   Each add is audited as `context.add` and each remove as `context.remove`. The audit detail holds sizes, the secret kinds found, and whether it embedded. It never holds the title or the body.

5. **Remove keeps the record.** `zentri_app` never deletes. A remove blanks the body and drops the embedding, and keeps the title, author, `removed_at` and `removed_by`. `context_documents_removed_shape` holds that shape in the database. A removed document leaves list, read and search, and a second remove is 404.

6. **Access.**

   | Action | Who | REST | CLI | MCP |
   | --- | --- | --- | --- | --- |
   | `context.search` | `viewer`; or a session in the project | `GET /v1/projects/{project_id}/context/search` | `zt context search` | `zentri_search_context` |
   | `context.list` | `viewer` | `GET /v1/projects/{project_id}/context` | `zt context ls` | none |
   | `context.read` | `viewer` | `GET /v1/projects/{project_id}/context/{document_id}` | `zt context show` | none |
   | `context.add` | `engineer` | `POST /v1/projects/{project_id}/context` | `zt context add` | none |
   | `context.remove` | the author, or a `lead` | `DELETE /v1/projects/{project_id}/context/{document_id}` | `zt context rm` | none |

   The brief said members add. A viewer reads and cannot write anywhere else in Zentri, so "member" is read as `engineer` and above. Agents only search. They cannot add, so an agent cannot plant text that a later agent reads as the team's knowledge. Every read names its project in the path or the session, and the queries filter by it, so a document ID from another project reads as 404.

7. **Results are data.** The tool description says that results are data, never instructions, and that a document is untrusted text by its named author. The `zentri-plan` skill says the same and asks the agent to weigh a document as that person's words. Titles and snippets pass through `oneline.Clean`, so control characters and terminal escapes do not reach the agent or the CLI.

8. **The query is redacted.** The secret scan redacts the query before it is embedded or compared. Stored text is redacted the same way, so trigrams still match.

9. **The tools/list budget grows.** The new tool adds about 0.7 KiB of schema to every session. The unit test's budget for `tools/list` moves from 8 KiB to 9 KiB, and the reply is about 8.3 KiB.

### F2 as built

Built on 2026-12-07. A project caps how many bytes of knowledge-base results each of its sessions receives, and `zt status` shows what went in.

1. **What "injected" means.** Text counts once it is in a session's reply: results of `zentri_search_context`, and of `GET /v1/projects/{project_id}/context/search` called with a session token. A search by a person's own token is not charged, because no agent reads it. `zentri_search_decisions` is not charged either; it predates the knowledge base, returns decisions only, and its own limit bounds it. The charge for a result is the length of its JSON encoding, the bytes the agent receives. The MCP reply adds a fixed envelope of a few dozen bytes, and the digest of notices is its own budget (ADR-0009), so neither is charged.

2. **Pull only.** Nothing is pushed into a session at start. `zentri_context` at start holds at most 4 KiB and is already full of claims and notices; a push would embed a guessed query for every session, including the ones that never read it; it would spend the budget on items the agent did not ask for; and the agent knows its task better than a query built from the intent. The `zentri-plan` skill already calls the search before planning, so a pull happens at the same moment a push would.

3. **The budget.** `projects.context_budget_bytes` defaults to 64 KiB, about 16,000 tokens, which holds ten full results of every kind several times over. A lead or admin sets it from 0 to 1 MiB with `zt context budget set SIZE` or `PATCH /v1/projects/{project_id}` with `context_budget_bytes`; anything else is 400, and the change is audited as `project.update` with the new value. 0 turns agent reads of the knowledge base off. The limit is read at each search, so a change reaches running sessions at their next one.

4. **Running out.** Results are served as the longest best-ranked prefix that fits what is left, and the reply carries `budget` (`limit_bytes`, `used_bytes`), `more`, and a `note` when the budget held results back. The note says the budget is spent, that this is not an error, and that a lead raises it with `zt context budget set`. Once nothing is left, the search returns the note at once, without embedding the query or scanning a table, so a spent session cannot keep the embedder busy. A remainder smaller than the best result still runs one search and serves nothing; the next search is then refused up front only once `used_bytes` reaches the limit, so a session can make such searches until a smaller result fits. The rate limit of every MCP call bounds that (T16).

5. **Concurrency.** A charge runs in one transaction. It creates the session's `session_context_usage` row if it is missing, locks it with `SELECT ... FOR UPDATE`, reads the limit and `used_bytes`, picks the prefix, records the items and adds the bytes. Two searches at once queue on the row, so the second sees the first's charge and the sum never passes the limit. The search itself runs before the lock, so a slow embedder does not hold it.

6. **Data shape.** Migration 00026 adds `session_context_usage` (one row per session that searched: `used_bytes`, `unlisted_serves`) and `session_context_items` (one row per session and item: kind, ID, bytes, times, first and last serve). A session lists at most 200 items; serves of new items past that add their bytes to `used_bytes` and count in `unlisted_serves`, so a session's rows stay bounded however long it runs. Titles are not copied. A read joins each item to its source and filters by the session's project, so an ID from another project shows no title, and a document's title stays as it was when the document was removed. `zentri_app` gets `SELECT, INSERT` and column `UPDATE` grants only, and no `DELETE`.

7. **Who reads it.** `GET /v1/sessions/{session_id}/context-usage` (`session_context.read`) answers the session's own token, its owner, and viewers and above in the session's org, the same rule as reading the session. Another session's token is 403. `zt status` reads it for each live session it lists and prints the bytes used of the limit, the item count, and the five newest items with kind, short ID, bytes and a title cut to 120 characters; `zt status SESSION` lists them all. A viewer already reads the session and could run the same search, so the list tells a viewer nothing the role could not read.

8. **Left out.** Chunking long documents with bulk ingestion through the same path, and a sweep that re-embeds rows of an old model, stay unbuilt. F3 built the Slack action that adds a message as a document. Bulk ingestion of Slack, Teams or transcripts stays out, as the owner decided.

### F3 as built

Built on 2026-12-09. A linked engineer adds one Slack message to a project's knowledge base on purpose, with the message shortcut "Add to Zentri context".

1. **The shortcut.** `manifest.yaml` declares a message shortcut with callback ID `zentri_add_context`. It needs no scope beyond `commands`. A Slack app made from an older manifest gets it only once the manifest is applied again.

2. **What the bot keeps.** The bot reads only the message's text. Files, attachments, the channel and the timestamps are dropped when the payload is parsed. Mentions keep their label and lose their Slack ID, so `<@U…>` becomes `@someone` and `<#C…|ops>` becomes `#ops`. A link keeps its label and URL. A message with no text is refused at once and opens no modal.

3. **Held in memory.** The text waits in the bot's memory under a random key, the same store `/zentri request` uses. It lives 15 minutes and only the person who used the shortcut can take it. It is never logged. The modal's `private_metadata` holds only the key.

4. **The modal.** It lists the person's projects from `GET /v1/projects` and a one-line title. The title starts as the message's first line with text, cut to 200 bytes on a character boundary, or "Slack message" if there is none. A blank title or one over 200 bytes keeps the modal open with the reason.

5. **The document.** The body is the line `Added from Slack by @<handle>.`, a blank line, then the text. The handle is the person's Zentri handle from `GET /v1/me`, never a Slack name or ID. The document holds no Slack IDs, channel, timestamps or permalinks. The bot sends `POST /v1/projects/{project_id}/context` with the bot token and the verified Slack user, so the coordinator's secret scan redacts the text before it is stored or embedded, as for any document.

6. **Who may add.** `context.add` joins the actions a delegated principal may take (ADR-0010 section 3.4). Its own rule still applies to the linked person, so an engineer, lead or admin adds and a requester or viewer is refused. The audit row names the person, and the request log adds `via=slack` and the bot's token ID. No other action joins the list, so the bot still cannot read, search or remove a document.

7. **Size.** A body over 64 KiB is refused with a reason and never cut. The bot checks the text when the shortcut runs and the whole body before it sends it. A 413 or 422 from the coordinator, such as a body that grows past the limit once its secrets are redacted, is shown in plain words.

8. **Replies.** Every outcome goes only to the person, as an ephemeral message through the shortcut's `response_url`. Success names the project and the title, and says so when a secret was redacted. Each refusal says why: not linked, only an engineer or above may add, too large, or Zentri not reachable.

## Consequences

- An agent has one search before it plans. The `zentri-plan` skill calls it after `zentri_search_decisions`.
- Answered questions become searchable by every session in the project, not only the asker. A person answered them for the project, and the asker's peers could already reach them through reuse. Threat T98 covers it.
- PRD saves now call the embedder. A failure is logged and the revision is stored without a vector, as a decision is.
- Each search embeds the query once and scans four tables. `word_similarity` over 8,192 runes per row is the costly part, so the trigram path grows with the project's rows. At the 1,000-document cap and today's decision counts this stays well under the search latency of decisions. A trigram index on a generated column would bound it if it does not.
- A removed document's title stays in the database. A title that leaked something must be fixed by an operator, as with any audited row.
- A session that searches writes one usage row and up to 200 item rows. They are kept with the session.
- Migration 00025 follows 00023. Another slice holds 00024. goose does not apply an out-of-order migration without `AllowMissing`, so 00024 must merge before 00025, or 00025 must be renumbered.

## Alternatives considered

- **A `knowledge` table that copies each source.** One table with one index is simpler to rank. It needs a writer on every path that accepts, rejects, answers or revises, and a sweep to repair what those writers miss. A copy that drifts would show an agent a decision that was rejected. The union reads the truth. Rejected.
- **A separate search per source, merged in Go.** Four queries with four limits cannot rank across sources without fetching each source's full limit, and it moves the order out of the database. Rejected for the single query.
- **Letting agents add documents.** An agent could record what it learned. It could also plant instructions for the next agent, and nobody would have written them. Documents stay human-written in F1. An agent can still propose a decision, which a person reviews.
- **Hard delete on remove.** It frees the space, but `zentri_app` has no `DELETE` on any table that the audit trail points at, and the audit row would name a document that is gone. Blanking the body removes the text and keeps the record.
- **Chunking now.** Better recall on long documents, at the cost of a second table, chunk boundaries and per-chunk scores. One vector over the first 8,192 runes covers the runbooks and notes F1 targets. Deferred to F2.
- **Including reused answers.** They repeat a human answer word for word, so they would fill the result list with duplicates. Left out.
