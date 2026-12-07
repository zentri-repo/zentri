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

### F2, sketched and not built

- A per-session context budget: how much knowledge-base text a session may pull, and `zt status` showing what went in.
- An explicit Slack action that adds a message as a document, as its author.
- Chunking long documents so each part has its own vector, and bulk ingestion of larger sources through the same redaction, author and audit path. Bulk ingestion of Slack, Teams or transcripts stays out, as the owner decided.
- A sweep that re-embeds rows of an old model after the project changes models.

## Consequences

- An agent has one search before it plans. The `zentri-plan` skill calls it after `zentri_search_decisions`.
- Answered questions become searchable by every session in the project, not only the asker. A person answered them for the project, and the asker's peers could already reach them through reuse. Threat T98 covers it.
- PRD saves now call the embedder. A failure is logged and the revision is stored without a vector, as a decision is.
- Each search embeds the query once and scans four tables. `word_similarity` over 8,192 runes per row is the costly part, so the trigram path grows with the project's rows. At the 1,000-document cap and today's decision counts this stays well under the search latency of decisions. A trigram index on a generated column would bound it if it does not.
- A removed document's title stays in the database. A title that leaked something must be fixed by an operator, as with any audited row.
- Migration 00025 follows 00023. Another slice holds 00024. goose does not apply an out-of-order migration without `AllowMissing`, so 00024 must merge before 00025, or 00025 must be renumbered.

## Alternatives considered

- **A `knowledge` table that copies each source.** One table with one index is simpler to rank. It needs a writer on every path that accepts, rejects, answers or revises, and a sweep to repair what those writers miss. A copy that drifts would show an agent a decision that was rejected. The union reads the truth. Rejected.
- **A separate search per source, merged in Go.** Four queries with four limits cannot rank across sources without fetching each source's full limit, and it moves the order out of the database. Rejected for the single query.
- **Letting agents add documents.** An agent could record what it learned. It could also plant instructions for the next agent, and nobody would have written them. Documents stay human-written in F1. An agent can still propose a decision, which a person reviews.
- **Hard delete on remove.** It frees the space, but `zentri_app` has no `DELETE` on any table that the audit trail points at, and the audit row would name a document that is gone. Blanking the body removes the text and keeps the record.
- **Chunking now.** Better recall on long documents, at the cost of a second table, chunk boundaries and per-chunk scores. One vector over the first 8,192 runes covers the runbooks and notes F1 targets. Deferred to F2.
- **Including reused answers.** They repeat a human answer word for word, so they would fill the result list with duplicates. Left out.
