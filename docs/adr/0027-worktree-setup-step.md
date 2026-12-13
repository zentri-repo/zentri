# 0027. Worktree setup step: a script the repository commits, run only after a person approves its exact bytes

- Status: Accepted (not built)
- Date: 2026-12-13
- Deciders: owner (asked for the design on 2026-12-13, and the same day chose approval per person and a failed setup that stops the session)

## Context

`zt start` gives each session a new git worktree. A worktree holds only what git tracks, so it has no `node_modules`, no virtual environment and no `.env`. On a copy of a real JavaScript project, `npm test` failed in a new worktree with `ERR_MODULE_NOT_FOUND` and passed after an install. Each agent has to find that out, or be told in `CLAUDE.md`.

The forces are these.

1. **The step runs code from the repository, before the agent and outside its permission prompts.** With `local-dev` it runs as the person, with no sandbox. A person who checks out a stranger's branch and runs `zt start` must not run that stranger's code without knowing.
2. **The commit is the safe source.** ADR-0023 reads `zentri/skills` from `HEAD`, never from the working tree, so a file cannot change between the check and the use.
3. **Nothing sends a heartbeat during setup.** The heartbeat starts with the agent's tmux session, and the coordinator abandons a session after 10 silent minutes (`sessions.AbandonAfter`).
4. **An install can change a tracked file.** `npm install` rewrote `package-lock.json` on that same project, and `zt done` then refused to finish.
5. **An approval covers what a person read.** An install runs scripts from the repository and from its dependencies that nobody reads.

## Decision

1. **The file.** A repository may commit `zentri/setup.sh`: a regular file, at most 64 KiB of valid UTF-8 with no NUL. `zt start` reads it from `HEAD` with `git ls-tree` and `git cat-file`. A symlink, a submodule or a larger file refuses the start before anything is registered. No file means no step.
2. **Approval.** On a terminal, `zt start` prints the script with control characters made visible, says that it runs with the person's permissions, and asks. The default answer is no. An approval is the SHA-256 of the script's bytes for one clone, named by its absolute git common directory. It is kept in a `0600` file in `zt`'s state directory. Changed bytes ask again. The coordinator, the repository and the project's settings cannot approve a script.
3. **No terminal.** An unapproved script refuses the start before registration, and the error says to run `zt start` once on a terminal. `--yes` does not approve it, because that flag answers the duplicate check.
4. **Opting out.** `zt start --no-setup` skips the step for one session.
5. **Running it.** The step runs after the worktree exists and before the kit is written. `zt` writes the approved bytes to a `0600` file outside the worktree and runs `sh <file>` in the worktree, in its own process group, with no stdin. Output goes to stderr, so `--json` stays clean, and to a `0600` log in the state directory. `zt start` sends the session's heartbeat itself while the step runs, so a slow install does not get the session abandoned.
6. **The environment.** The script gets the person's environment without any `ZENTRI_*` variable, so it is never handed the session token or its path. `zt` adds one variable, `ZENTRI_SOURCE_DIR`, the folder of the clone.
7. **Ignored files.** `zt` copies none by itself. A script that needs one says so, as in `cp "$ZENTRI_SOURCE_DIR/.env" .env`, and the approver reads that line.
8. **Failure.** A non-zero exit, Ctrl+C or the 10-minute limit kills the process group, removes the worktree and the branch, and marks the session failed. The agent never starts. The error names the log.
9. **Changed files.** When the step leaves modified or untracked files, `zt` lists them and starts the agent. It warns that `zt done` will refuse until they are committed or undone.
10. **Sandboxes and runners.** For `--launcher openshell` and for factory runners the step never runs on the host. `zt start` says it was skipped. Running it inside the sandbox is later work, because the default egress policy has to allow the package registry first.

## Consequences

- A team writes the install once, and each local session starts ready to run tests.
- `zt start` takes as long as the install. The person sees the output while they wait.
- **Approval covers the script, not what it calls.** `npm ci` runs install scripts that a later commit can change without a new question. The prompt and the docs must say so. `npm ci --ignore-scripts` narrows this where a project can use it.
- **The approval file is not a boundary against a local agent.** An agent that runs as the person can write it, and can already run anything the person can.
- A copied `.env` is readable by the agent. The docs say to use development values.
- An install can change the clone's shared git config. Husky sets `core.hooksPath`, for example. An install by hand does the same.

The build adds these rows to the threat model, each with a named test:

| Threat | Control |
| --- | --- |
| A branch brings a setup script the person never read | Read from `HEAD`, approval by SHA-256, default no, refused with no terminal |
| The script changes between approval and run | The approved bytes run, not the worktree's file |
| The script's text hides a line on the terminal | Control and bidirectional characters printed visibly |
| The script reads the session token | No `ZENTRI_*` variable passed on. The token file is still readable by anything that runs as the person |
| A sandboxed session's setup runs on the host | Never run for `openshell` or a runner |

## Alternatives considered

- **Leave it to the agent through `CLAUDE.md`.** This works today, needs no code, and is what the guide recommends. The agent's own permission prompts cover it. It costs tokens in each session, and an agent can skip it. It stays the answer for sandboxes.
- **A command in `zt`'s config on each machine.** No repository code decides what runs, but each person sets it up by hand and it drifts from the project.
- **One command line in a JSON file.** Real setups need two or three steps, so the line would call a script, and the approval would no longer cover what runs.
- **Run it in the agent's tmux window.** The existing heartbeat would cover it and `zt start` would return at once. A failure would then need its own state, and the person would find it later. Worth another look if 10 minutes is too short.
- **Share `node_modules` or copy all ignored files.** Two sessions would write one folder, or every secret in the clone would reach the agent without anyone choosing it.
- **Ask on every start.** People stop reading a question they always answer yes.
- **A lead approves a script for everyone.** One approval would serve the team, but it would let the coordinator decide what runs on people's laptops.
- **Start the agent after a failed setup, so that it can repair it.** The agent would spend tokens in a broken folder, and a person would learn of the failure late.
