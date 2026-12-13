---
title: Join a project
description: Connect a computer to a project with zt join. Approve it in the browser, join over SSH, and let a repository name its coordinator.
sidebar:
  order: 1.7
---

`zt join` connects your computer to a project on your team's coordinator. You run one command, approve it on a page in your browser, and land in the project.

:::note[Version]
`zt join` is newer than v0.2.0. Both the coordinator and `zt` need a version that has it. Until then, use [`zt login`](/guides/engineers-day/#1-log-in) with an invite.
:::

## Before you start

- `zt` on your computer.
- An invite code from an admin, who makes one with `zt users invite HANDLE`. It works once, for 15 minutes.
- The coordinator's address and the project's name, from your team. A repository can hold both. See [Let the repository name them](#let-the-repository-name-them).

## Join

Inside a repository that names its coordinator, run:

```sh
zt join
```

Anywhere else, say which server and project:

```sh
zt join --server https://zentri.example.com --project web
```

`zt` shows the server and the project, and asks before it contacts them:

```text
Server:  https://zentri.example.com
Project: web

This computer has no login for this server. Continue only if your team gave you this address.
Join this project? [y/N]
```

Anyone who can write to a repository can change the address in it, so answer yes only for one you know. `zt` keeps one login. When you are logged in to another server, the question says that joining replaces that login.

Then `zt` opens a page in your browser, and prints a link and a code:

```text
Open https://zentri.example.com/connect
and enter the code KTRW-HBXN

The page should open in your browser. Check that it shows the same code.
Waiting for you to authorize. The code lasts 10 minutes.
```

### Check the page

1. Paste your invite code to sign in.
2. Compare the code on the page with the one in your terminal.
3. Look at the computer, the address and the project.
4. Authorize.

Authorize only when you ran `zt join` yourself, just now. Anyone can send you a link to this page, and authorizing theirs would connect their computer in your name.

The computer's name is what the other side said it was. The address is the one the coordinator saw, so behind a reverse proxy or `tailscale serve` it is the proxy's.

### Back in the terminal

`zt` stores your token, in the OS keychain when there is one, and greets you:

```text
Approved. This computer is connected.

Welcome to web, ana.
engineer on zentri.example.com
```

Below that it lists the agents at work, the items waiting for a person and the last merge, then three commands to try. Run `zt doctor` next to check git, tmux and your agent.

The login lasts 90 days. After that, ask for a new invite and join again.

## Join over SSH

Run the same command. Over SSH `zt` opens no browser, so open the printed link on any device that reaches the coordinator, sign in, and type the code.

With no browser at all, use `zt login --server URL --project NAME --invite -` and paste the invite in the terminal.

## Add another computer

Run `zt join` on it. If your browser is still signed in to the coordinator, you need no new invite. The browser stays signed in for 30 days, or until 7 days pass without use, and the page has a sign-out button. Being signed in there only lets you approve computers.

## Let the repository name them

Commit a file named `zentri/project.json` at the top of the repository:

```json
{
  "server": "https://zentri.example.com",
  "project": "web"
}
```

After that, everyone who clones it joins with `zt join`. The file holds no secret. In a public repository it does tell everyone the coordinator's address, so leave it out there if that matters to you. `--server` and `--project` win over the file.

## What can go wrong

| What you see | Why, and what to do |
| --- | --- |
| `does not support zt join` | The coordinator is v0.2.0 or older. Upgrade it, or use `zt login`. |
| `zt join asks before it connects, so it needs a terminal` | It ran in a script. Use `zt login` with an invite there. |
| The page says the code is not valid | The code ran out, was used, or was mistyped. Run `zt join` again. |
| The page says the form was not sent from this site | A reverse proxy changed the `Host` header. Set it to pass the original host through. |
| The page refuses the invite | An invite lasts 15 minutes and works once. Ask for a new one. |

## Not built yet

- Signing in with GitHub, so nobody has to send invites.
- Renewing a login by signing in again.

Both are designed in [ADR-0028](https://github.com/zentri-repo/zentri/blob/main/docs/adr/0028-zt-join-and-browser-sign-in.md).
