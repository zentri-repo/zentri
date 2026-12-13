---
title: Add Zentri to an existing project
description: Connect a repository you already work in, give each session its dependencies, run a first safe task, and bring in your team.
sidebar:
  order: 1.5
---

Zentri needs nothing in your repository, so you can try it on a project you already have and stop at any time. This guide connects one repository, runs a first task in it, and covers what surprises people when the project is not a fresh one.

## Before you start

- A running coordinator and a logged-in `zt`. `zt quickstart` gives you both on your own machine. See the [quickstart](/getting-started/quickstart/).
- Role lead or admin, to create the project. `zt quickstart` makes you an admin.
- git, tmux, and your coding agent. `zt doctor` checks them.

`zt start` runs the agent on your machine with your permissions, with no sandbox. Use a repository and an agent you trust.

## 1. Check the repository

Each session starts from a commit, so the project needs to be a git repository with at least one. In the project's folder, run:

```sh
git log --oneline -1
```

If that prints a commit, go to step 2. If it fails, make the first commit. Read what git would add before you commit it:

```sh
git init -b main        # only if the folder is not a repository yet
git add --all --dry-run
```

Look for dependencies, build output, large files, keys and `.env` files in that list. Add each one to `.gitignore` and run the dry run again. When the list holds only your source:

```sh
git add --all
git commit -m "Start tracking my-app"
```

## 2. Create the project

A project is one repository's shared space for tasks, claims and decisions. Make one per repository:

```sh
zt projects create my-app
export ZENTRI_PROJECT=my-app
```

The variable tells `zt` which project to use in this terminal. Without it, `zt` uses the project you logged in with. After `zt quickstart` that is `hello-world`, and your task would be registered in the wrong project. You can pass `--project my-app` to a command instead.

## 3. Know what a session gets

`zt start` makes a new branch and a new git worktree, which is a second folder with its own checkout. The agent works there, and your own folder stays as it is.

| In your folder | In the session's worktree |
| --- | --- |
| The commit you have checked out | Yes. The new branch starts there, whatever branch that is. |
| Newer commits on the remote | No. `zt` does not fetch or pull. |
| Changes you have not committed | No. |
| Files git ignores, such as `node_modules` and `.env` | No. |
| Your git hooks | Yes. Your `pre-commit` hook runs when the agent commits, and can still stop the commit. |

So before you start a task, pull, and commit anything the agent needs.

## 4. Tell the agent how to set up

A new worktree has no installed dependencies, so tests fail until someone installs them. Zentri does not do this for you yet. Write it in the instructions file your agent reads, such as `CLAUDE.md` for Claude Code or `AGENTS.md` for Codex and OpenCode, and commit it:

```md
## Set up a new worktree

Run `npm ci` before you run or test anything. Run `npm test` before each commit.
```

Choose an install command that changes no tracked file. `npm install` can rewrite `package-lock.json`, and `zt done` then refuses to finish the session until you commit or undo that change. `npm ci` leaves the file alone.

If the project needs an ignored file such as `.env`, copy it after the session starts. `zt start` prints the worktree's path:

```sh
cp .env <worktree>/
```

The agent can read everything in that file. Use development values, never production keys.

## 5. Run a first safe task

Pick something small that touches one or two files and is easy to check, such as a missing test or a wrong label. Name your ticket if you have one, because the ticket is the surest way for Zentri to spot a duplicate:

```sh
zt start "APP-1: fix the typo on the settings page"
```

```text
Started session 9f89850f for intent a720c56c (new).
  branch    zentri/app-1-9f89850f
  worktree  /home/ana/.local/share/zentri/worktrees/my-app/app-1-9f89850f
Attach with: zt attach 9f89850f
```

Open a second terminal in the same folder, set `ZENTRI_PROJECT` again, and ask for the same thing:

```sh
zt start "APP-1: correct the settings page typo"
```

`zt` shows the first session and asks what to do. That is Zentri working on your project. Press Ctrl+C to leave it there.

When the agent has committed its work:

```sh
zt done 9f89850f
git merge zentri/app-1-9f89850f
git worktree remove <worktree>
```

`zt done` pushes nothing. To open a pull request on github.com instead of merging yourself, run `zt done --pr 9f89850f`.

## 6. Bring in work that has already started

Zentri knows only the tasks that start through it. It cannot see a branch a teammate opened last week, or an agent someone started without `zt`, so it will not catch a duplicate of that work.

- **Finish it outside Zentri.** This suits work that is nearly done. Tell the team which files it touches.
- **Continue it in a session.** Check out the branch, then start a task. The session's branch starts from that branch's last commit:

  ```sh
  git switch feature/sound
  zt start "APP-5: finish the sound effects"
  ```

Decisions and conventions that live in people's heads or in a wiki can go in the project's [knowledge base](/concepts/knowledge-base/), which agents search before they plan:

```sh
zt context add docs/how-we-test.md --title "How we test"
```

Add the few documents an agent would get wrong without. Never add one that holds a secret.

## 7. Bring in your team

Zentri catches more as more of the team's work goes through it. Add people in small steps:

1. Use it alone for a few days, with two sessions at a time. [One engineer with two sessions](/guides/two-sessions/) shows what to expect.
2. Move to a coordinator your team can reach. The one `zt quickstart` starts answers only on your machine. Follow [production setup](/getting-started/production/), which also covers invites. Projects and history do not move with you, so create the project again there.
3. Commit a `zentri/project.json` that names the coordinator and the project, so a teammate joins with `zt join`. See [Join a project](/guides/join-a-project/).
4. Add one teammate, and agree that every agent task in this repository starts with `zt start`.
5. Add the [GitHub merge check](/integrations/github-check/) without requiring it. Watch what it reports on real pull requests, then require it in branch protection once the reports are right.

## Stop using Zentri

Finish each session with `zt done`, then remove what it left in your clone:

```sh
git worktree list                 # sessions' worktrees are under zentri/worktrees
git worktree remove <worktree>
git branch --list 'zentri/*'
git branch -d <branch>            # refuses when the branch is not merged
```

Zentri changes no file and no git setting in your repository, so there is nothing else to undo there. If you added the merge check, remove its workflow or app and its branch protection rule. `zt quickstart delete --yes` deletes a coordinator that `zt quickstart` started, with its data.

## What can go wrong

| What you see | Why, and what to do |
| --- | --- |
| `not inside a git repository` | You are outside the project's folder, or it is not a repository yet. See step 1. |
| `the repository has no commits`, or `invalid reference: HEAD` in v0.2.0 | Make a first commit. See step 1. |
| Tests fail in the worktree and pass in your folder | Dependencies or an ignored file are missing. See step 4. |
| The agent does not see your latest change | It is not committed, or not pulled. See step 3. |
| `has work that no commit holds` from `zt done` | The worktree has uncommitted files, and the message lists them. Commit them, or undo them. |
| `This task matches existing work (already_done)` for a task you gave up on | `zt done` records a task as done even when nothing was merged. Choose `run_anyway`. |

## Limitations

- Each new worktree needs its own install. Zentri has no setup step that runs it for you.
- Work that started outside Zentri is invisible to it, except when the merge check compares a pull request's files with live claims.
- These steps ran on a copy of one existing JavaScript project on macOS, with a shell in place of the coding agent. The team steps and `zt done --pr` were not part of that run.

## Related pages

- [An engineer's day](/guides/engineers-day/) is the daily routine after this setup.
- [The three catches](/concepts/three-catches/) explains what Zentri stops, and when.
- [Claude Code](/agents/claude-code/) lists what the kit adds to a session.
- [Troubleshooting](/self-hosting/troubleshooting/) covers more errors.
