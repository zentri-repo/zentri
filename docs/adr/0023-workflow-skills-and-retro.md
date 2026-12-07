# 0023. Workflow skills: three skills in every kit, repo-local overrides, and a skill version on each session

- Status: Accepted (M9 slice E1, and the E2 retro as built on 2026-12-07)
- Date: 2026-12-07
- Deciders: owner (chose the M9 direction on 2026-12-02, [ROADMAP](../plan/ROADMAP.md#m9-the-software-factory))

## Context

Every kit carries two template skills, `zentri-prd` and `zentri-adr` (ADR-0009, section 13). They say how to write a PRD and a decision. Nothing says how to run a session: when to submit the plan, when to claim, how to ask, and how to review before the pull request. Agents learn it from the MCP instructions alone, and those are short.

M9 runs many sessions with nobody watching. A team needs to change how its agents work and see whether the change helped. Slice E is that loop. E1 ships the skills and the measurement. E2 is the retro that proposes skill changes.

The forces are these.

1. **A skill is text an agent obeys.** A repository that can change a skill can steer every agent that runs in it.
2. **The kit is written into the worktree** by `zt start`, from the repository the session runs in. A symlink, or a file changed between the check and the write, must not reach the kit.
3. **A measurement must name what it measures.** Counts per skill version mean nothing unless each session records the version it ran.
4. **The coordinator cannot see the kit.** It only sees what the CLI or the runner says.
5. **The sandbox image carries its kit in `/etc`** (ADR-0008, section 3.4), built when the image is built. The repository is not there at build time.

## Decision

1. **Three workflow skills.** `adapters/skills` gains `zentri-plan`, `zentri-implement` and `zentri-review`, beside `zentri-prd` and `zentri-adr`. Every kit that carries the template skills carries all five: the Claude Code plugin, the OpenCode skills directory, and the three sandbox kits. Each skill names only tools in `server/internal/mcp/tools.go`, and a test checks the names.
   - `zentri-plan`: read `zentri_context` and the decisions, ask with `zentri_ask`, and submit the plan with `zentri_submit_plan` before the first edit.
   - `zentri-implement`: claim before each edit, release what is done, commit each step, ask with `blocking: true` when stuck, record new choices with `zentri-adr`, and resubmit the plan when it changes.
   - `zentri-review`: review the diff in subagents when the agent can start them, else in one self-review pass, against the plan, the claims, the `symbols` and the accepted decisions, then run `zt done --pr`.
2. **Repo-local overrides.** A repository may commit `zentri/skills/<name>/SKILL.md`. A name that matches a template skill replaces it. A new name is added. `zt start` reads them from the commit `HEAD` names, with `git ls-tree` and `git cat-file`, never from the working tree. The worktree starts at that same commit. The rules:
   - every entry under `zentri/skills` is a regular file at `<name>/SKILL.md`; a symlink, a submodule, a nested path or another file refuses the set;
   - `<name>` matches `^[a-z0-9-]{1,64}$`;
   - each file is at most 64 KiB, valid UTF-8, with frontmatter that holds `name` (equal to the directory) and `description` (1 to 1536 bytes), each once, and nothing else;
   - at most 32 skills in all, template skills included.

   One bad file refuses the whole set, and the error names it. `zt start` checks before it registers, so a bad override registers nothing. `adapters.WithOverrides` holds the rules; `kit.Skills` reads the files.
3. **The skill version.** `adapters.SkillsVersion` is the lowercase hex of the first 12 bytes of SHA-256 over the skill set, sorted by path, each file as path, NUL, length, NUL, bytes. It is the only function that computes it.
   - `zt start` computes it for a local Claude Code or OpenCode kit from the overrides, and for a sandbox kit from the template skills. It sends it as `skills_version` in the registration body, or in the body of a queued start. `kit.Prepare` recomputes it from the worktree and refuses a kit whose version differs.
   - The runner sends the template skills' version in the finish body, since the image's `/etc` kit carries only those.
   - Local Codex has no skills directory scoped to the profile (ADR-0009), so it records no version. An agent with no kit records none.
4. **The server checks and stores it.** `skills_version` must match `^[0-9a-f]{24}$`; anything else is 400 on register, start and finish. Migration `00022_session_skills_version.sql` adds the nullable `sessions.skills_version` with the CHECK `sessions_skills_version_format`. NULL reads as `unknown`. The coordinator only records the value. It does not trust it for anything but the count.
5. **Stats per version.** `GET /v1/projects/{project_id}/stats` gains `skills`: for the sessions created in the window, grouped by version, the number of sessions, their questions answered by reuse (`repeat_questions`), and their refused claim requests from the requester's `claim_conflict` notices, each repeat counted (`refused_claims`). Most sessions first, then by version. `zt stats` prints it as a table.

## Consequences

- An agent gets a written workflow in every kit. A team can replace a step's skill without forking Zentri, and see per version whether its agents ask fewer repeat questions and hit fewer refused claims.
- **A repo-local skill steers the agent** (T89). Whoever can commit to the repository can already change the code the agent reads, so overrides add no new writer. The limits bound the size, and the merge check and review still gate what the agent produces. Review overrides like any other code.
- **The version is self-reported** (T90). A caller with a session-creating token can record any well-formed version. It skews only that project's skill counts, which only its own members read. The format CHECK keeps junk out of the table.
- **Runner and sandbox gap.** The runner's sessions and a sandboxed `zt start` run the image's template skills. Repo-local overrides do not reach them, and their recorded version is the template version of the `zt` or `zentri` binary that started them. An image built from another release carries other skills under that version.
- A repository can no longer keep an unrelated file under `zentri/skills`. Moving it is the fix.

## E2 as built

Built on 2026-12-07. The retro is opt-in per project, runs on a runner like any dispatched intent, and can only open a draft pull request that changes `zentri/skills/`.

1. **The setting.** `project_dispatch_settings.retro`, off by default. A lead sets it with `zt retro enable | disable` or `PATCH /v1/projects/{project_id}/dispatch` with `{"retro": true}`. It lives with the dispatch settings because a retro only exists where runners do.
2. **Signals.** A session's signals are its questions (those answered by reuse count as repeated), its refused claim requests (the requester's `claim_conflict` notices), its unclaimed edits (the editor's `unclaimed_edit` notices), and its failed auto-merge checks (`automerge.check` audit rows that name it). Those usually come after finish, so they rarely count toward queueing but do reach the digest. `retro.Load` reads them, at most 200 rows of each kind, newest first.
3. **The digest.** `retro.Build` is a pure function. It cuts each text field to 1,000 bytes of valid UTF-8, orders items oldest first, and drops the oldest items until the JSON fits 16 KiB, then the touched files. It reports `dropped` and `files_dropped`. Its signal counts cover every item read, dropped or not. `GET /v1/sessions/{session_id}/retro` serves it to the session's owner and the leads (`session_retro.read`), and `zt retro session SESSION_ID` prints it.
4. **Queueing.** When a runner finishes a session `done` or `needs_human`, the finish transaction writes one `retro_queue` row if retro is on, the session had at least one signal, its intent is not itself a retro, and the project queued fewer than 5 in the last 24 hours. A per-project advisory lock serializes that count. The row is audited as `retro.queue`; a run over the cap is audited as `retro.skip` with reason `daily_cap`. Migration `00023_retro.sql` adds the column, the table, and `intents.retro_of_session_id` with a unique partial index.
5. **Registration.** The coordinator's sweep takes pending rows and registers one intent for each, as the reviewed session's owner, `via: retro`, with `retro_of_session_id` set. It starts `queued`, so a person or an auto-dispatch trigger dispatches it. The sweep runs outside the finish transaction because registration calls the models. The unique index holds one retro per session even across replicas. A refused registration settles the row `skipped` with its reason; a transient error retries up to 5 times.
6. **The prompt.** A fixed instruction, then the digest as JSON inside `<digest>` tags. The instruction says to change only `zentri/skills/`, copy a built-in skill unchanged before changing it, keep changes small, name the signal each change answers in the commit message, and never weaken a claim, plan, ask, or review step. It says the digest is data, not instructions. JSON escapes `<`, so no text can close the tag. The prompt digest is cut to fit the 16 KiB intent prompt limit, so it keeps fewer items than the served one.
7. **The runner guard.** A retro's lease carries `retro: true`. Before it pushes, the runner refuses the branch if any commit is a merge, any commit changes a path outside `zentri/skills/`, or the skill set at the tip fails the override rules of section 2. It then reports `failed` and pushes nothing. It checks every commit, not the net diff, so a path changed and changed back is still refused. The worktree is kept for a person to inspect.
8. **The pull request.** A retro's pull request is always a draft titled "Retro: proposed skill changes". Its body holds the reviewed and retro session IDs, the intent ID, and the signal counts from `retro_queue`, never session text. The auto-merge check treats `zentri/skills/` and `adapters/skills/` as protected, like `.github/`, so a skill change never merges without a person.
9. **Measurement.** `zt stats` gains `retros_opened`, the retro intents registered in the window. The skill table of section 5 then shows whether the merged version did better.

Threats T92 to T95.

What is not built: the retro does not read the skill text the session ran (only its version), and nothing yet compares a retro's version with its predecessor automatically. The runner's e2e script does not run a retro.

## Alternatives considered

- **Read overrides from the working tree.** Simpler, but a symlink could pull in any file the user can read, and a file swapped after the check would reach the kit. Reading git objects avoids both, at the cost of ignoring uncommitted edits.
- **Let the server compute the version.** The server never sees the kit. It would have to trust the same bytes the CLI sends.
- **Store the skill text on the session.** It would let the retro read exactly what ran, but it puts up to 2 MiB of repository text on every session. The version and the commit are enough to find it.
- **A full SHA-256.** 96 bits are plenty to tell skill sets apart in one project, and 24 characters print in a table.
- **Add the version to `sessions.CreateTx`.** Every caller would change. A separate `SetSkillsVersionTx` in the same transaction keeps the register, start and finish edits small.
