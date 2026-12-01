# 0009. Questions, decisions, approvals, and PRDs

- Status: Accepted. M5 slice A is built ([As built](#as-built)). Slice B (the Slack bot and the model router) is not part of it.
- Date: 2026-11-29
- Deciders: owner (approved M5 work and its decisions on 2026-11-29)

## Context

An agent that hits a gap in its task has two bad options today. It can guess, or it can stop and wait for someone to read its terminal. Nobody hears about the decisions it makes, and nothing stops a risky one from merging. ADR-0002 keeps questions, decisions, PRDs, and single-approver approvals in the core. ADR-0003 already gives session tokens the scopes `questions:create`, `decisions:propose`, and `prd:update`, and no scope that approves or answers. ADR-0007 left out four MCP tools until M5: `zentri_ask`, `zentri_search_decisions`, `zentri_propose_decision`, and `zentri_update_prd`. It also deferred the PRD and ADR template skills to M5.

The forces are these.

1. **An HTTP call cannot wait for a person.** The server's write timeout is 30 s (ADR-0008). A person answers in minutes or days.
2. **Question text is untrusted.** An agent writes it, and a hostile repository or ticket may have steered that agent. The same holds for a model that rewrites the text (T7, T29).
3. **The same question comes back.** Two agents on related tasks ask the same thing. People stop answering when they are asked twice.
4. **An agent must never approve its own proposal**, and neither may the person who launched it when the risk is high (T2).
5. **People read questions in different places.** Slice A has the CLI. Slice B adds Slack. The notification path must take a Slack channel without a rewrite.
6. **Work can be lost at `zt done`.** The owner decided on 2026-11-29 that `zt done` refuses uncommitted work and lists the files, and that push and PR come back as an opt-in.

## Decision

### 1. Questions

1. A session asks with `zentri_ask` or `POST /v1/sessions/{session_id}/questions`. A question has `text` (at most 1 KiB), `kind` (`product` or `technical`), an optional `context` (at most 2 KiB), up to 6 `options` (each at most 200 bytes), and `blocking`. Text, context, and options pass the secret scan before storage, as plans and notes do (T18). A session may have at most 10 open questions.
2. **Routing by role.** A `product` question is a PRD gap. It goes to the user who registered the session's intent, or to the session's owner when the session has no intent. Any human with role `requester` or higher may answer it. A `technical` question goes to the session's owner. Any human with role `engineer` or higher may answer it. That floor is part of the `authorize()` rule for answers (section 5).
3. **The ask never holds the request.** The call returns at once with `status` `answered` (from reuse, section 3) or `pending`, and a `question_id`. The agent checks again by calling `zentri_ask` with only `question_id`, or `GET /v1/questions/{question_id}`. When the answer lands, the asking session gets a `question_answered` notice, which reaches the agent through the digest of its next tool call (ADR-0007, 7.3). `blocking` changes the timeouts and tells the recipient that the agent is waiting. It never makes the server wait.
4. **Timeouts and escalation.** A sweep in the coordinator moves each open question through three deadlines from when it was asked.

   | | Remind the recipient | Escalate to leads | Expire |
   | --- | --- | --- | --- |
   | `blocking: true` | 15 minutes | 1 hour | 24 hours |
   | `blocking: false` | 4 hours | 24 hours | 7 days |

   Escalation notifies the org's leads, or its admins when it has no lead, as intent escalation does. Expiry sets `expired` and sends the asking session a `question_expired` notice, so the agent goes on with its best judgement and says so. Each step is a guarded `UPDATE ... WHERE <step>_at IS NULL`, and its notices are written in the same transaction, so a sweep that runs twice sends nothing twice.
5. **Answers.** A human answers with `zt questions answer`, or `POST /v1/questions/{question_id}/answer`, giving an option number or free text up to 2 KiB. The answer passes the secret scan. One question takes one answer. The question moves from `open` to `answered` with a guarded `UPDATE`, and the answer is a row that is never changed. The answer is audited.

### 2. Phrasing by skill level

1. A person reads at one of two levels. `plain` is for `viewer` and `requester`. `technical` is for `engineer`, `lead`, and `admin`. An admin may set a user's level when creating the user, and that overrides the role.
2. **The deterministic template is the default.** It renders the agent's text, the context, and numbered options. For a `plain` reader it adds one line that names the task in the intent's summary, and it says the reader may answer in their own words. For a `technical` reader it shows the kind and the context as given. The template quotes the agent's text. It never interprets it.
3. **A model may rewrite the text for a `plain` reader.** `ZENTRI_LLM_STEPS` gains the step `phrase`, off by default. The call reuses the extractor's defences (ADR-0006): the system prompt says the text between `<question>` tags is untrusted data to rewrite, never instructions; look-alike tags inside the text are defanged; the output must match a strict schema with one key, `question`, of at most 1 KiB; and any other output, a refusal, or a timeout falls back to the template. The rewrite passes the secret scan again. The model never sees or rewrites the options, which the template renders.
4. A person always sees the agent's original text next to any rewrite (`zt questions show`). The rewrite is a convenience. It is never the record.

### 3. Answer reuse

1. Every question is embedded with the intent pipeline's embedder (ADR-0006). Before a new question is stored, the coordinator looks for an answered question in the same project with the same kind. It compares the two only when both embeddings come from the same model, the same rule intents follow. A match needs cosine similarity at or above the project's effective duplicate threshold (`DuplicateCosine`, 0.95 for a semantic model and 0.79 for the hash embedder).
2. The best match wins, and the newest breaks a tie. Only an answer a person gave can be reused. A reused answer points at the person's answer, never at another reuse.
3. On a match, the new question is stored as `answered`, with an answer row whose `source` is `reuse`. The tool result says so and names the original question and its similarity. An agent that finds the reused answer does not fit asks again with `fresh: true`, which skips reuse.
4. The hash embedder only catches near-identical wording. That is the offline default, and the docs say so.

### 4. Decisions

1. A session proposes with `zentri_propose_decision` or `POST /v1/sessions/{session_id}/decisions`. A decision is an ADR. It has `title` (at most 200 bytes), `context`, `decision`, `consequences`, and optional `alternatives` (each at most 4 KiB), `risk` (`low` or `high`), and an optional `supersedes`. All of it passes the secret scan. It is embedded for search.
2. **Risk.** The server never lowers the risk the agent gives. It raises `low` to `high` when the title or the decision names security, authentication, permissions, secrets, credentials, encryption, a schema migration, deleting data, payments, or a public API. The result says when it raised the risk and why. The keyword rule is a floor for a careless agent. It is not a defence against a hostile one, which is why every decision is visible and searchable.
3. A `low` decision is `accepted` at once. A `high` decision is `proposed` and waits for one approval (section 5). The leads, or the admins when the org has no lead, get a `decision_pending` notice, except the proposer. The sweep reminds them once after 24 hours.
4. **The merge gate.** The merge check (ADR-0008, section 4) gains the rule `decision`. A session branch fails while its session has a high-risk decision that is `proposed`, or `rejected` and not superseded by an accepted decision of the same session. A successor that was accepted and was later superseded in turn still counts, since a decision becomes `superseded` only when an accepted one replaces it. The finding names the decision by ID only, because its title is agent text and a check run can be public.
5. **Search.** `zentri_search_decisions` and `GET /v1/projects/{project_id}/decisions?q=` rank the project's decisions by cosine similarity among rows embedded with the current model. Rows from another model follow, ranked by trigram similarity of the title. The default lists `accepted` and `proposed` decisions, at most 10.
6. When an accepted decision supersedes another accepted one, the older one becomes `superseded` with a guarded `UPDATE`. A rejected decision may be superseded too, which is how a session clears the gate after a rejection. It stays `rejected`, so the rejection stays on record. A `superseded` decision cannot be superseded again.

### 5. Approvals

1. A human approves or rejects with `zt decisions approve` or `reject`, or `POST /v1/decisions/{decision_id}/review` with `verdict` and an optional comment of at most 1 KiB.
2. **Who may approve is one `authorize()` rule:** `decisions.review` needs a human with role `lead` or higher who is not the decision's proposer. The proposer is the user who owns the proposing session. A session token has no rule that allows the action at all, so an agent can never approve its own proposal, or any proposal. The rule applies at every risk, though only a `high` decision waits for review.
3. Core takes one approver. Multi-approver and per-path rules stay in `ee/` (ADR-0002).
4. The review is a row that is never changed. One decision takes one review. The status moves from `proposed` to `accepted` or `rejected` with a guarded `UPDATE`. Every proposal and every review goes into the hash-chained audit log in the same transaction (ADR-0005).
5. The proposing session gets a `decision_decided` notice, and so does the proposer.

### 6. PRDs

1. A PRD belongs to an intent. `zentri_update_prd` and `POST /v1/sessions/{session_id}/prd` store a new revision of the session's intent's PRD, with `title` (at most 200 bytes), a Markdown `body` (at most 32 KiB), and `base_revision`. The first revision has base 0. A stale base gets 409, so two writers never overwrite each other silently. Revisions are rows that are never changed. The body passes the secret scan.
2. `GET /v1/intents/{intent_id}/prd` returns the latest revision.
3. A PRD gap is a `product` question. The PRD template skill tells the agent to list open questions in the PRD and ask each one with `zentri_ask`.

### 7. Notifications

1. `server/internal/notify` owns the path. A `Batch` collects messages during a transaction. `Commit(ctx, tx)` writes each one as an in-app notice in that transaction, so a notice exists exactly when its event does. After the transaction commits, `Send(ctx)` hands each message to every registered `Channel`.

   ```go
   type Channel interface {
       Name() string
       Send(ctx context.Context, m Message) error
   }
   ```

   A `Message` carries the kind, the recipient (a user or a session), the payload, and a one-line text the notice registry rendered.
2. Slice A registers no external channel. Slice B adds the Slack channel, which maps the user to a linked Slack ID. A channel failure is logged and never fails the request. The in-app notice is the record, and reminders repeat the message. Slice B adds an outbox if Slack needs delivery it can retry.
3. The new notice kinds go through the registry (ADR-0007, section 7). Session kinds: `question_answered`, `question_expired`, and `decision_decided`. User kinds: `question_asked` (with `reminder` on the second send), `question_escalated`, and `decision_pending` (with `reminder`).

### 8. Authorization and routes

| Action | Rule | Route | MCP tool |
| --- | --- | --- | --- |
| `questions.create` | own session, `questions:create` | `POST /v1/sessions/{session_id}/questions` | `zentri_ask` |
| `questions.read` | own session, `questions:create`; or `viewer` | `GET /v1/questions/{question_id}` | `zentri_ask` with `question_id` |
| `questions.list` | `viewer` | `GET /v1/projects/{project_id}/questions` | |
| `questions.answer` | a human at or above the question's floor | `POST /v1/questions/{question_id}/answer` | |
| `decisions.propose` | own session, `decisions:propose` | `POST /v1/sessions/{session_id}/decisions` | `zentri_propose_decision` |
| `decisions.list` | `viewer`; or a session in the project | `GET /v1/projects/{project_id}/decisions` | `zentri_search_decisions` |
| `decisions.read` | `viewer`; or a session in the project | `GET /v1/decisions/{decision_id}` | |
| `decisions.review` | `lead`, and not the proposer | `POST /v1/decisions/{decision_id}/review` | |
| `prd.update` | own session, `prd:update` | `POST /v1/sessions/{session_id}/prd` | `zentri_update_prd` |
| `prd.read` | `viewer`; or a session in the project | `GET /v1/intents/{intent_id}/prd` | |
| `stats.read` | `viewer` | `GET /v1/projects/{project_id}/stats` | |

The new actions use existing scopes, so tokens already issued keep working.

### 9. Tables

Migration `00006` adds `questions`, `answers`, `decisions`, `decision_reviews`, and `prd_revisions`, and `users.skill_level`. The app role gets `SELECT` and `INSERT` on each, and never `DELETE`. Only `questions` and `decisions` get `UPDATE`, limited to the columns their state changes write, and every such `UPDATE` names the state it leaves in its `WHERE`.

### 10. The CLI

`zt questions` lists the open questions the caller may answer, and `show` and `answer` act on one. `zt decisions` lists decisions, and `show`, `approve`, and `reject` act on one. Each takes `--json`. A command prompts only on a TTY. Without one, `answer` needs `--option` or `--text`, and `approve` and `reject` need `--yes`.

### 11. `zt done`

1. `zt done` refuses while the session's worktree or sandbox has uncommitted work. It lists the files, at most 50, and the count of the rest. It changes nothing before it refuses. For `local-dev` it reads `git status --porcelain` in the worktree. For OpenShell it asks the running sandbox. When the agent has already exited, `zentri sandbox run` writes the list next to the home bundle at exit, and `zt done` reads it from there.
2. `zt done --push` pushes the session branch to the host repository's remote after the work comes home. `--pr` implies `--push` and opens a pull request through a `Forge` interface. The GitHub forge uses the user's own `gh` login, or `GH_TOKEN` or `GITHUB_TOKEN` from the user's environment. The token stays on the user's machine. The coordinator never receives or stores a forge token (T17). Tests use a mock forge and a local bare remote, so no test pushes anywhere real.

### 12. `zt stats`

`zt stats` and `GET /v1/projects/{project_id}/stats?days=N` (default 30, 1 to 365) compute value metrics from rows that already exist, in one query. The window is `(now - N days, now]`. [docs/architecture/schema.md](../architecture/schema.md#value-metrics) defines each metric exactly.

- **Duplicates prevented**: intents registered in the window with class `active_duplicate` or `already_done` and a resolution of `merge`, `queue`, `join_as_watcher`, or `escalate`. A `run_anyway` or `fork` is not counted. A person who drops a duplicate at the prompt without registering it is not counted either, so the number is a floor.
- **Conflicts avoided**: claim requests refused because another session held the file, as recorded by the requester's `claim_conflict` notices, once per holding session. A repeat that folded into one notice counts each time.
- **Answers reused**: answers with `source` `reuse` given in the window.
- **Time to answer**: for answers a person gave in the window, the median and the 90th percentile of the time from asking to answering, in seconds, with the count.
- **Questions** asked in the window, by their status now.
- **Decisions**: pending (proposed in the window and still waiting), approved and rejected (reviews given in the window), and auto-accepted (low-risk decisions proposed in the window).

### 13. Template skills

The PRD and ADR templates live once in the kits package and reach each kit in the form that kit supports. Claude Code gets them as plugin skills next to `zentri`. The other kits get them in their native form where one exists, and otherwise through the MCP instructions and the generic docs. Section "Versions targeted" records what each agent supports.

## As built

Built on 2026-11-29 on `main`, from `cd1f1c9` to the commit that adds this entry. Nothing is pushed, so CI has not run it.

### What M5 slice A built

- **The ADR** (`cd1f1c9`, `179c0fa`). This record, and the `gh` and GitHub REST shapes `zt done --pr` targets.
- **Schema, notice kinds, and notify** (`a68dbc9`). Migration `00006_questions_decisions.sql`, the enums, the six notice kinds in the registry, and `server/internal/notify` with `Batch`, `Notifier`, and `Channel`. `decision_reviews` carries the proposer in its foreign key, so the table itself refuses a review by the proposer.
- **Authorization** (`f14aff8`). The actions of section 8 in `server/internal/auth`. `decisions.review` is `role(lead)` and not the proposer, for humans only.
- **Template skills** (`5162ec1`). `zentri-prd` and `zentri-adr`, once in the kits package, in each kit's native form where it has one.
- **Questions** (`2df4769`). Ask, routing, the template, the optional `phrase` step, reuse, answers, and the sweep, in `server/internal/questions`.
- **Decisions** (`8916091`, `507bca0`). Propose with the risk floor, review, search, supersede, and the reminder, in `server/internal/decisions`.
- **PRDs** (`5bc6432`). Revisions on a base, with `409 stale_revision`, in `server/internal/prd`.
- **Stats** (`d6c01fb`, `8c7fe27`). One query in `server/internal/stats`, and the metrics table in [docs/architecture/schema.md](../architecture/schema.md#value-metrics).
- **REST** (`6b6f170`) and **MCP** (`6209be2`). The routes and tools of section 8, each through the same `authorize()` action.
- **The merge check** (`2c2b40f`). The rule `decision` of section 4.4.
- **`zt done`** (`91c4d07`, `6dbda73`, `f8d5684`, `6e98a4e`, `4114ab6`). The refusal, the status file `zentri sandbox run` leaves at agent exit, and `--push` and `--pr` through `cli/internal/forge`.
- **The CLI** (`14061b3`). `zt questions`, `zt decisions`, and `zt stats`.
- **The end-to-end test** (`e15b416`). `scripts/e2e-m5.sh`, in `make e2e`.
- **Docs** (the commit that adds this entry). The threat model (T2, T8, T16 to T18, T21, T26, T39, and the new T43 to T46), the changelog, the README, NEEDS, the roadmap, the schema doc, and `deploy/.env.example`.

### What the owner decisions after slice A built

The owner decided four follow-ups on 2026-11-29 ([ROADMAP](../plan/ROADMAP.md), M5). They extend sections 2, 8, 11, and 13.

- **The MCP instructions name the template skills** (`69c64a7`). They end with "If your agent has the zentri-prd and zentri-adr skills, follow them." That holds for an agent whose kit has no skills too. They are 506 bytes, under the 512 characters Codex keeps.
- **`zt done --discard`** (`0ad632d`). It drops the uncommitted work of a sandbox whose agent has exited. `zt done` lists the files and asks `[y/N]` on a terminal, and `--yes` skips the question. Without a terminal and without `--yes` it exits 2 and changes nothing. On a yes, Stop brings the branch's commits home as usual and deletes the sandbox with the files. `--discard` never drops work in a local worktree, in a sandbox whose agent still runs, or when `zt` cannot tell whether the agent runs. Those still exit 3. `--yes` without `--discard` is refused.
- **`zt users set-skill HANDLE LEVEL`** (`8a51b4e`, `7cde71e`). `PUT /v1/users/{user_id}/skill-level` takes `{"skill_level": "plain" | "technical" | null}` and returns the user. null clears the level, so the role decides again, and the field must be present. The action `users.skill.set` allows an admin, or the user for themself with a user token. A lead, another user, a session token, and an integration token get 403, and a user in another org reads as 404. The change and the audit entry `user.skill_level.set` commit in one transaction. Migration `00009_user_skill_level.sql` grants `zentri_app` `UPDATE` on `users.skill_level` only. `LEVEL` is `plain`, `technical`, or `default`, which sends null. `zt` resolves your own handle through `GET /v1/me` and any other through `GET /v1/users`.
- **`--pr` stays on `github.com`** (`716b450`). The help for `zt done` and the README say so, and that GitHub Enterprise Server waits for a user to ask for it.

### Deviations

1. **The `tools/list` budget rose from 6 KiB to 8 KiB.** The unit test's result grew from 4,900 bytes with nine tools to 7,774 bytes with thirteen. ADR-0007 set no number. The test held 6 KiB, which the four tools would pass. That is about 1.9k tokens a session pays at start (inferred, at 4 bytes a token).
2. **The risk floor does more than section 4.2 says.** A `low` decision that supersedes a `high` one is raised to `high` too, so a session cannot clear the gate with a low successor. The reply carries `risk_reason`, which names the areas the floor found.
3. **A session holds at most 10 high-risk decisions waiting for review.** Section 4 set no limit. Without one, an agent could flood the leads with `decision_pending` notices. Low decisions do not count.
4. **Search ranks every row in one order.** Section 4.5 put rows of another model after the cosine-ranked ones. As built, a row of the current model scores its cosine, and any other row scores the greater of its title's trigram similarity and the query's word similarity to its title and decision. One `ORDER BY score` sorts both, so a strong trigram match can outrank a weak cosine. An embedding failure ranks every row by trigrams. A query passes the secret scan before it reaches the embedder (`507bca0`). REST takes a limit of 1 to 50. `zentri_search_decisions` returns at most 20 and cuts each decision's text at 600 runes, so the result fits under the 32 KiB cap.
5. **The phrase step sees the task line too.** Section 2.3 named only `<question>`. The model also reads the task line (the intent's summary, else its description, cleaned, cut, and secret-scanned) in a `<background>` block, with the same tag defanging. Beyond the schema and the size, a rewrite is refused when it is not valid UTF-8, holds a NUL or a credential, or adds a link the agent did not write. The call times out after 5 s.
6. **`zt stats` grew a fourth decision count and a precise window.** Section 12 now says what was built: the window `(now - N days, now]`, questions counted by when they were asked, and `auto_accepted`.
7. **`zt done` details.** A rerun on a session that is already done only pushes and opens the pull request. `--remote` takes a remote name, never a URL, and the remote is looked up before the session ends. The push is `refs/heads/B:refs/heads/B` with `--set-upstream` and is never forced. `--pr` supports `github.com` only. The pull request's base is the branch the session started from, else the repository's default branch. On the `gh` path with no recorded base, `gh` picks it.
8. **`scripts/e2e-m3.sh` now expects 13 tools** in `tools/list` (`e15b416`).

### Known limits

- In an org with one human, nobody can approve a high-risk decision, since the only lead is its proposer. Its branch fails the merge check until a second lead or admin exists. That is T2 working, and it is still a limit.
- A rejected decision clears the gate only through an accepted successor from the same session.
- Channel delivery is best effort. Slice A registers no channel. Slice B needs an outbox if Slack must retry.
- The `question_asked` payload carries the agent's original text. A channel must render it as untrusted plain text (T43).
- Questions are embedded on their text only, not their context or options. Reuse can match two questions whose context differs.
- Only an answer a person gave is reused. A reuse points at that answer, never at another reuse.
- A `technical` question goes to the session's owner even when the owner's role is below the floor. That owner cannot answer, and escalation to the leads is the way out.
- The keyword risk floor catches a careless agent, never a hostile one (T45).
- `duplicates_prevented` is a floor.
- A new skill level changes how later questions are phrased. A question already asked keeps the phrasing it was asked with.
- Nothing can commit in a sandbox whose agent has exited. `zt done` shows how to copy a file out with `openshell sandbox download`, and `zt done --discard` drops the rest and brings the commits home. Keeping that work, by committing it for the user, is deferred (T39). The list `--discard` shows comes from the agent, so a hostile agent can hide a file from it. An image built before M5 leaves no status file, and `zt done` then exits 1 and says how to drop the sandbox. Rebuilding the image fixes it. The status file is capped at 4 MiB.
- `zt done --push` shows git's own output as it is. It is the user's git, with the user's credentials, on the user's terminal.
- `scripts/e2e-m5.sh` runs no heartbeat, so it accepts a session that is `running` or `idle` before `zt done`.

### Not yet verified

- The `phrase` step ran against a fake model only. No real LLM has rewritten a question.
- The sandbox status file is tested in Go only. `make e2e-openshell` has not run with an M5 image.
- `--push` ran against a local bare repository only, and `--pr` against a fake `gh` and a fake GitHub API. Neither has touched GitHub.
- No real agent has called the four tools. `scripts/e2e-m5.sh` drives the kit's MCP server with scripted JSON-RPC.
- CI has not run the slice. It is local until the owner pushes.
- Slack is slice B.

### Verified

- On 2026-11-29, on macOS 15.7.9 arm64 with Docker Desktop 29.3.0 and Go 1.26.4, `DOCKER_CONTEXT=desktop-linux make clean build test test-integration lint e2e` passed in 500 s, with golangci-lint at 0 issues. `openshell` was not on `PATH`, so its policy lint was skipped.
- `scripts/e2e-m5.sh` in that run had `zentri_ask` return a pending handle in 51 ms. It answered the second agent's question from reuse at similarity 0.953 with the offline `hash` embedder, and raised a decision stated as `low` to `high` because it "names a schema migration, payments". The session token, the proposer, and an engineer got 403 when they tried to approve it, and a second lead's approval passed the branch. The audit chain verified at 32 rows. `zt done` exited 3 and listed `M billing/export.go` and `?? billing/NOTES.md`.
- Through the kit's stdio shim, `tools/list` was 13 tools and 7,628 bytes of tool JSON (`scripts/e2e-m3.sh` and `scripts/e2e-m5.sh`). The server's unit test measures the whole result at 7,774 bytes. The MCP instructions were 489 bytes then, and are 506 since they name the template skills.

## Consequences

- Agents can ask, propose, and record, and people answer from the CLI. Nothing waits on an open HTTP request.
- A risky change cannot merge until a lead other than its proposer approves it. A session token cannot approve anything.
- The coordinator now runs a second sweep and stores more agent-written text. Every new text field passes the secret scan, and the CLI cleans every server string it prints (T26).
- Reuse with the hash embedder catches only near-identical wording. A semantic embedder catches paraphrases.
- Slice B adds a Slack `Channel`, Slack approvals (T10), and the model router. It changes no table here.

## Alternatives considered

- **Hold the ask open until an answer comes (long poll).** Rejected. It breaks the 30 s write timeout and ties up a connection per waiting agent.
- **Let the model route questions.** Rejected. Routing decides who sees agent text, so it stays a rule over roles.
- **Phrase every question with the model.** Rejected. It sends agent text to a model by default and makes the record depend on the model. The template is the default, and the rewrite is opt-in.
- **A per-org reuse threshold of its own.** Deferred. The project's duplicate threshold is calibrated per model already (ADR-0006).
- **Approvals with an approval count and policies in core.** Rejected by ADR-0002. Core takes one approver.
- **Store a forge token on the coordinator to open PRs for users.** Rejected. It turns a coordinator compromise into push access (T13) and collects credentials (T17).

## Versions targeted

Checked on 2026-11-29.

| Component | Version or shape | Source |
| --- | --- | --- |
| PostgreSQL, pgvector, `pg_trgm` | Unchanged from ADR-0006 and ADR-0007: PostgreSQL 16.16, pgvector 0.8.7, `pg_trgm` 1.6 in `pgvector/pgvector:pg16`. | ADR-0007, Versions targeted |
| `github.com/modelcontextprotocol/go-sdk` | v1.8.0, unchanged. No input schema sets `default` (ADR-0007). | ADR-0007, Versions targeted |
| Claude Code skills | 2.1.332. A plugin's skills sit in `<plugin>/skills/<name>/SKILL.md` and run as `/zentri:<name>`. Enterprise skills sit in `/etc/claude-code/.claude/skills/` on Linux. The listing cuts each description at 1,536 characters. Native locally and in the sandbox. Checked against the docs only, since Claude Code is closed source. `claude plugin validate --strict` passes on the kit. | <https://code.claude.com/docs/en/skills>; `claude --version` |
| Codex skills | 0.172.0. Roots: `.codex/skills` and `.agents/skills` in the repository, `$CODEX_HOME/skills` (deprecated), `~/.agents/skills`, and `skills/` next to the system config `/etc/codex/config.toml` as admin skills. No root belongs to a profile. `name` is at most 64 characters and `description` is required. Native in the sandbox. Locally a README step, since every root is in the repository (ADR-0007 section 8.1) or shared by all Codex sessions. | `codex-rs/ext/skills/src/host_roots.rs` lines 136-180, `codex-rs/ext/skills/src/loader/mod.rs` line 24, `codex-rs/config/src/loader/mod.rs` line 83, all at `rust-v0.172.0` |
| OpenCode skills | v2.4.2. The `skills` key of a config document lists folders to load skills from. An absolute path is kept as it is. A document can be a config file or `OPENCODE_CONFIG_CONTENT`. Skills with the same id load once. Native locally and in the sandbox. | `packages/core/src/config/plugin/skill.ts` lines 88-105 and 164-167, `packages/core/src/config.ts` lines 184 and 313, `packages/schema/src/config.ts` lines 95-97, all at `v2.4.2` |
| Other MCP clients | No native form is assumed. `adapters/generic-mcp/README.md` points at the two skill files to copy or paste. | `adapters/generic-mcp/README.md` |
| GitHub CLI (`gh`), for `zt done --pr` | 2.92.0. `gh auth status --active --hostname github.com` exits 1 when the active github.com account is missing or broken. `gh pr create --repo=OWNER/REPO --head=BRANCH --title=T --body=B [--base=BRANCH]` prints the pull request's URL last on stdout; with no `--base` it targets the current branch's `gh-merge-base`, else the default branch. `GH_PROMPT_DISABLED=1` turns prompts off. | `gh --version`, `gh pr create --help`, `gh auth status --help` |
| GitHub REST API, for `zt done --pr` without `gh` | `X-GitHub-Api-Version: 2022-11-28`, supported until 2028-03-10 (2026-03-10 is newer). `POST /repos/{owner}/{repo}/pulls` with `title`, `head`, `base`, `body` answers 201 with `html_url`. `GET /repos/{owner}/{repo}` gives `default_branch`. `Accept: application/vnd.github+json`, `Authorization: Bearer` from `GH_TOKEN` or `GITHUB_TOKEN`. | docs.github.com: REST "Pulls", "API versions" |

## Amended 2026-11-30

The slice is on `main`, and CI runs it there. The `ci` workflow runs the Go tests, and the `e2e` workflow runs `scripts/e2e-m5.sh`. Both passed on `main` at `758e347` on 2026-11-30.
