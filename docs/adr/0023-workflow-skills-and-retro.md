# 0023. Workflow skills: three skills in every kit, repo-local overrides, and a skill version on each session

- Status: Accepted (M9 slice E1; the E2 retro is planned, not built)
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

## E2: retro (planned)

Not built. After a run, an opt-in retro step reads the session's snapshots, questions, refused claims and failed checks. It drafts a change to the repo-local skills and opens a pull request with it. Nothing changes a skill without a person's review: the retro writes only to a branch, and the pull request goes through the merge check like any other. `zt stats` then shows whether the new version did better. The retro needs the runner's pull request path (ADR-0019, D3) and a new ADR section before it is built.

## Alternatives considered

- **Read overrides from the working tree.** Simpler, but a symlink could pull in any file the user can read, and a file swapped after the check would reach the kit. Reading git objects avoids both, at the cost of ignoring uncommitted edits.
- **Let the server compute the version.** The server never sees the kit. It would have to trust the same bytes the CLI sends.
- **Store the skill text on the session.** It would let the retro read exactly what ran, but it puts up to 2 MiB of repository text on every session. The version and the commit are enough to find it.
- **A full SHA-256.** 96 bits are plenty to tell skill sets apart in one project, and 24 characters print in a table.
- **Add the version to `sessions.CreateTx`.** Every caller would change. A separate `SetSkillsVersionTx` in the same transaction keeps the register, start and finish edits small.
