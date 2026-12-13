---
title: Guides
description: Step-by-step guides for engineers, leads, and operators, from a working day with zt to policies, routing, and backups.
sidebar:
  order: 1
---

Each guide walks through one task with the exact commands, the output to expect, what can go wrong, and what is not built yet. Read them in order, or jump to the one you need.

:::note[Your own credentials]
Every user brings their own agent credentials. Zentri never collects, proxies, stores, or resells model access or consumer subscription tokens.
:::

## For engineers

| Guide | What it covers |
| --- | --- |
| [Add Zentri to an existing project](/guides/existing-project/) | Connect a repository you already work in, set up its dependencies, run a first safe task, and bring in your team. |
| [Join a project](/guides/join-a-project/) | Connect a computer with `zt join`, approve it in the browser, and let a repository name its coordinator. |
| [An engineer's day](/guides/engineers-day/) | Log in, check your setup, start a task, detach and resume, answer questions, and ship the branch. |
| [Two engineers on the same task](/guides/two-engineers-same-task/) | The duplicate check, the choices it offers, and what each choice does. |
| [One engineer with two sessions](/guides/two-sessions/) | Run two sessions in parallel, with file claims and overlap notices keeping them apart. |
| [Image paste and clipboard](/guides/image-paste/) | Get a screenshot into a session with `zt upload` and the terminal kit, including over SSH. |
| [Connecting your editor](/guides/connecting-your-editor/) | Reach Zentri's MCP tools through `zt mcp` from an MCP client. |

## For leads and requesters

| Guide | What it covers |
| --- | --- |
| [Requests from Slack](/guides/slack-requests/) | Link a Slack account, ask for work, answer questions, and review decisions in Slack. |
| [Approving decisions](/guides/approving-decisions/) | Review high-risk decisions from the CLI or Slack, and how a verdict changes the merge check. |
| [Configuring model routing](/guides/model-routing/) | Send each task to a cheap or a frontier model with per-project rules. |

## For operators

| Guide | What it covers |
| --- | --- |
| [Calibrating dedup thresholds](/guides/calibrating-dedup/) | Measure and set the thresholds that decide when two tasks are duplicates. |
| [Writing OpenShell policies](/guides/openshell-policies/) | Change and check the sandbox policy that limits what an agent can reach. |
| [Backups](/guides/backups/) | Back up and restore the coordinator's Postgres, its secrets, and the audit chain. |
| [Running a factory runner](/guides/factory-runner/) | Set up a Linux VM that runs dispatched intents in OpenShell and pushes the branch. |

## Before any guide

Most guides assume a running coordinator and a logged-in `zt`. Start with the [quickstart](/getting-started/quickstart/) if you have neither.

The [CLI reference](/reference/cli/) lists every command and flag the guides use.
