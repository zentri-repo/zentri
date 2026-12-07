---
title: Concepts
description: A map of the ideas behind Zentri, how they connect, and the order to read them in.
sidebar:
  order: 1
---

These pages explain how Zentri works and why. Each one covers one idea, how the code does it, how you use it, and what is not built yet. For step-by-step tasks, see [guides](/guides/). For every command and flag, see the [reference](/reference/).

## How the ideas connect

```text
 task --> intent --> session --> claims --> branch --> pull request
          (dedup)    (one run)   (per file)            (merge check)
                       |
                       +-- plan and symbols --> live overlap notices
                       +-- questions ---------> people answer
                       +-- decisions ---------> leads approve risky ones
                       +-- PRD and ADRs
```

A task becomes an **intent**. An intent that passes dedup starts a **session**, one agent run on its own branch. The session **claims** each file before it edits it. Along the way it submits a plan, asks questions, and records decisions. Its branch ends in a pull request, which the **merge check** tests against all of that.

## The pages

| Page | What it covers |
| --- | --- |
| [The three catches](/concepts/three-catches/) | The intent gateway, file claims, and the merge check, and what each one misses |
| [Intents and dedup](/concepts/intents-and-dedup/) | How a task becomes an intent, how matching works, and each choice on a match |
| [File claims](/concepts/file-claims/) | How a session claims a file before an edit, and what happens on a conflict |
| [Live overlap](/concepts/live-overlap/) | How two running sessions hear that their plans, files, or symbols overlap |
| [Sessions and forks](/concepts/sessions-and-forks/) | What a session is, its states, how it ends, and when a fork happens |
| [Questions and decisions](/concepts/questions-and-decisions/) | How an agent asks a person instead of guessing, and how decisions are reviewed |
| [PRDs and ADRs](/concepts/prds-and-adrs/) | How an agent keeps the task's requirements and records its design choices |
| [Knowledge base](/concepts/knowledge-base/) | How an agent searches what the project already settled before it plans |
| [Roles and skill levels](/concepts/roles-and-skill-levels/) | Who may do what, and how a skill level changes how questions read |
| [Sandboxing](/concepts/sandboxing/) | The `local-dev` and `openshell` launchers, and what a sandbox lets an agent reach |
| [Model routing](/concepts/model-routing/) | How a project that pays per token sends each task to a cheap or a frontier model |
| [Why the coordinator is not sandboxed](/concepts/coordinator-not-sandboxed/) | The trust boundary between the coordinator and the agents |

## Where to start

1. Read [the three catches](/concepts/three-catches/) for the whole picture.
2. Read [intents and dedup](/concepts/intents-and-dedup/), [file claims](/concepts/file-claims/), and [sessions and forks](/concepts/sessions-and-forks/) for the core objects.
3. Read [sandboxing](/concepts/sandboxing/) and [why the coordinator is not sandboxed](/concepts/coordinator-not-sandboxed/) before you run Zentri for a team.
4. Read the rest as you need them.

## Words used on these pages

| Word | Meaning |
| --- | --- |
| Coordinator | The server, `zentri-server`. It holds the shared state for every session. |
| `zt` | The CLI. It is also installed as `zentri`. |
| Intent | A task registered with the coordinator, with its class and status |
| Session | One agent run for one intent, on its own branch and worktree |
| Claim | A session's exclusive right to edit one file for a while |
| Notice | A message the coordinator sends to a session or a person |
| Kit | Per-agent config that `zt start` writes into the worktree, with the MCP server and the hooks |
| Launcher | Where the agent runs: `local-dev` on your machine, or `openshell` in a sandbox |
| Lead, admin, engineer | Roles. See [roles and skill levels](/concepts/roles-and-skill-levels/). |

## Limitations

Zentri is pre-alpha. Each concept page has its own limitations section. The ones that cut across them:

- The `local-dev` launcher is not sandboxed.
- Offline matching catches no paraphrase.
- The merge check supports GitHub only.

## Related pages

- [What Zentri is](/getting-started/) gives the short version.
- [Quickstart](/getting-started/quickstart/) shows the first catch on one machine.
- [Guides](/guides/) cover everyday tasks.
- [Architecture](/contributing/architecture/) covers the code layout, for contributors.
