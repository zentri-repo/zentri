---
title: Quickstart
description: Install Zentri, start it with one command, and watch it catch a duplicate task in a hello world project.
sidebar:
  order: 2
---

Two commands take you from nothing to a hello world project with a coordinator running behind it.

## 1. Install zt

On macOS or Linux, or on Windows inside WSL:

```sh
curl -fsSL https://get.zentri.dev | sh
```

On macOS, `brew install --cask zentri-repo/tap/zentri` works too.

You also need [Docker](https://docs.docker.com/get-started/get-docker/) with Compose v2, and `git`. To run an agent, you need tmux 3.2 or later and [Claude Code](https://code.claude.com/docs/en/setup) 2.1.295 or later, logged in with your own account.

:::tip[Only want to look?]
Run `zt demo`. It plays two engineers against a real coordinator, shows a duplicate task and an edit being refused, and deletes itself. It needs Docker, and no agent, account or API key.
:::

## 2. Start Zentri

```sh
zt quickstart
```

```text
1. Starting a coordinator from ghcr.io/zentri-repo/zentri-server:0.2.0. The first run downloads it.
   It runs at http://127.0.0.1:8080, for this machine only.
2. Logged you in as @ana, its admin.
3. Created the hello-world project in ~/src/hello-world.
```

It lists anything you still need, such as tmux. If port 8080 is taken, it picks another. Run it again whenever you like: it keeps your data and your files.

## 3. Start your first agent

```sh
cd hello-world
zt start "HELLO-1: add a button that switches the page to dark mode"
```

`zt` makes a branch and a worktree for the task, starts Claude Code there, and opens it. Claude Code asks whether you trust the folder, because each worktree is a new one. Answer it yourself, and the agent starts to work. Press `Ctrl-b`, then `d`, to leave the agent running and get your terminal back. `zt attach` takes you back to it.

## 4. Ask for the same thing again

In a second terminal, in the same folder, ask in other words:

```sh
zt start "HELLO-1: add a dark mode switch"
```

```text
This task matches existing work (active_duplicate).
Choices:
  1) merge            join the matching work instead of starting new work
  2) queue            wait until the matching work ends
  3) run_anyway       start a separate session anyway
  4) fork             start a competing attempt next to it
```

That is Zentri's first catch. No second agent started. A teammate who asks for the same ticket is stopped the same way, and can watch your work or ask a lead.

## 5. Finish

`zt status` shows your sessions. When the agent is done and its work is committed, end the session with the ID that `zt status` shows:

```sh
zt done 8d918b06
```

The branch stays, for you to merge. `TASKS.md` in the project has more to try, such as two agents that want the same file.

When you are finished with Zentri itself:

```sh
zt quickstart stop           # keeps your data
zt quickstart delete --yes   # deletes the coordinator, its data and your login to it
```

Neither touches your project folders.

## Use your own repository

Add a project for it, then start a task in any git repository that has a commit:

```sh
zt projects create my-app
cd ~/src/my-app
zt start --project my-app "APP-1: describe the work here"
```

The agent works in a fresh copy of your last commit, without your installed dependencies or your `.env`. [Add Zentri to an existing project](/guides/existing-project/) covers that, work already in progress, and bringing in your team.

## Limitations

- **Agents are not sandboxed here.** They run on your machine with your permissions, and can read, change and reach anything you can. Use repositories and agents you trust. [Production setup](/getting-started/production/) covers sandboxes.
- Matching runs offline by default. It catches the same ticket and near-identical wording, but no paraphrase, so name the ticket. [Intents and dedup](/concepts/intents-and-dedup/) covers the optional LLM judge, which catches some rewording.
- The coordinator listens on this machine only. To share one with a team, follow [production setup](/getting-started/production/).

## Next

- [Starter projects and ideas](/getting-started/starter-projects/) has more templates and things to try.
- [Two people, step by step](/getting-started/walkthrough/) adds a second person and runs each part by hand.
- [The three catches](/concepts/three-catches/) explains what Zentri stops, and when.
- [Troubleshooting](/self-hosting/troubleshooting/) helps when a step fails. `zt doctor` checks your setup.
