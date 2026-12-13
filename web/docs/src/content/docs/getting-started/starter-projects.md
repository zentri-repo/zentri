---
title: Starter projects and ideas
description: Create a small project with one command, and try tasks that show duplicates, file conflicts and questions.
sidebar:
  order: 3
---

`zt new` creates a small project that is ready for agents. It makes a git repository with one commit, adds a project with the folder's name to the coordinator, and writes `TASKS.md`, a list of tasks to try. Run [`zt quickstart`](/getting-started/quickstart/) first if you have no coordinator.

## Templates

| Command | What you get | Needs |
| --- | --- | --- |
| `zt new hello-world` | One web page. `zt quickstart` creates this one for you. | a browser |
| `zt new python-cli` | A to-do list on the command line, with tests | Python 3 |
| `zt new node-api` | A small HTTP API for notes, with tests | Node 22 or later |

None of them installs a package. `zt new` alone lists them.

```sh
zt new python-cli todo     # into a new folder named todo
cd todo
zt start --project todo "TODO-1: add a done command that marks an item as finished, with a test"
```

Only a lead or an admin can add a project. Anyone else can use one that exists: `zt new python-cli todo --project web`.

## Ideas to try

Each idea shows one thing Zentri does. The tasks are from the `hello-world`, `python-cli` and `node-api` templates.

### Ask for the same ticket twice

```sh
zt start "HELLO-1: add a button that switches the page to dark mode"
zt start "HELLO-1: add a dark mode switch"
```

The second is stopped before an agent starts. See [intents and dedup](/concepts/intents-and-dedup/).

### Let two agents want the same file

```sh
zt start "HELLO-1: add a button that switches the page to dark mode"
zt start "HELLO-2: greet the visitor by name, from a text box"
```

Both need `index.html`. The first agent to edit it holds it. The other is refused and told who has the file. `zt status` shows the notice. See [file claims](/concepts/file-claims/).

### Run work side by side

```sh
zt start "HELLO-1: add a button that switches the page to dark mode"
zt start "HELLO-3: write a short CONTRIBUTING.md for this project"
```

These touch different files, so both run, each on its own branch.

### Give an agent a question to ask

```sh
zt start --project node-api "NOTES-3: refuse a note longer than 1000 characters, and ask me which status code to use"
```

The agent can ask through Zentri. `zt questions` lists what waits for you, and `zt questions answer` replies. See [questions and decisions](/concepts/questions-and-decisions/).

## See it without an agent

```sh
zt demo
```

Two engineers, ana and ben, work against a real coordinator in Docker. Ben asks for work ana already started, then his agent tries to edit a file hers holds. `zt` sends what the agents would send, so the demo needs no agent, account or API key. It deletes everything when it ends.

## Related pages

- [Quickstart](/getting-started/quickstart/) starts a coordinator on your machine.
- [Two sessions](/guides/two-sessions/) follows a refused edit in detail.
- [CLI reference](/reference/cli/) lists every `zt` command and flag.
