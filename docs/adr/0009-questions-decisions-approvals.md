# 0009. Questions, decisions, approvals, and PRDs

- Status: Accepted. M5 slice A builds it. Slice B (the Slack bot and the model router) is not part of it.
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

`zt stats` and `GET /v1/projects/{project_id}/stats?days=N` (default 30, at most 365) compute value metrics from rows that already exist. Each counts events whose time falls in the last N days.

- **Duplicates prevented**: intents registered with class `active_duplicate` or `already_done` and a resolution of `merge`, `queue`, `join_as_watcher`, or `escalate`. A `run_anyway` or `fork` is not counted. A person who drops a duplicate at the prompt without registering it is not counted either, so the number is a floor.
- **Conflicts avoided**: claim requests refused because another session held the file, as recorded by `claim_conflict` notices. A repeat that folded into one notice counts each time.
- **Answers reused**: answers with `source` `reuse`.
- **Time to answer**: for questions a person answered, the median and the 90th percentile of the time from asking to answering, in seconds, with the count.
- **Questions** by status, and **decisions** pending review, approved, and rejected.

### 13. Template skills

The PRD and ADR templates live once in the kits package and reach each kit in the form that kit supports. Claude Code gets them as plugin skills next to `zentri`. The other kits get them in their native form where one exists, and otherwise through the MCP instructions and the generic docs. Section "Versions targeted" records what each agent supports.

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
