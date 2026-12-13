---
title: Roles and skill levels
description: The five roles and what each may do, the four kinds of Zentri token, and how a person's skill level changes the way agents' questions read.
sidebar:
  order: 9
---

Every person in a Zentri org has one role. The role decides what the person may do, and one table in the coordinator, `Authorize`, makes every such decision. Agents act through session tokens, which carry no role. An agent can claim files, ask questions, and propose decisions, but it can never answer, approve, or administer anything.

Each person also has a skill level, `plain` or `technical`. It decides how an agent's question is phrased for that person.

## How it works

### Roles

The roles, from lowest to highest, are viewer, requester, engineer, lead, and admin. Each role may do everything the roles below it may do.

| Role      | Meant for                                                      |
| --------- | -------------------------------------------------------------- |
| viewer    | Someone who follows the work and reads its records.            |
| requester | Someone who asks for work and answers product questions.       |
| engineer  | Someone who runs agent sessions.                               |
| lead      | Someone who reviews high-risk decisions and sets project policy. |
| admin     | Someone who manages users and tokens.                           |

### Who can do what

This table follows `server/internal/auth/authorize.go`. A person uses these rights with a user or admin token.

| Action                                                                  | viewer | requester   | engineer       | lead             | admin            |
| ----------------------------------------------------------------------- | ------ | ----------- | -------------- | ---------------- | ---------------- |
| Read projects, sessions, claims, intent summaries, questions, decisions, PRDs, and stats | yes    | yes         | yes            | yes              | yes              |
| Run the merge check                                                     | yes    | yes         | yes            | yes              | yes              |
| Set your own skill level, and list or revoke your own tokens            | yes    | yes         | yes            | yes              | yes              |
| Check or register an intent                                             | no     | queued only | yes            | yes              | yes              |
| Answer a `product` question                                             | no     | yes         | yes            | yes              | yes              |
| Answer a `technical` question                                           | no     | no          | yes            | yes              | yes              |
| Start a session                                                         | no     | no          | yes            | yes              | yes              |
| Start a queued intent                                                   | no     | no          | your own       | any              | any              |
| Review a high-risk decision                                             | no     | no          | no             | yes, unless you proposed it | yes, unless you proposed it |
| Create a project, change its settings, dedup thresholds, or model router | no     | no          | no             | yes              | yes              |
| List users                                                              | no     | no          | no             | yes              | yes              |
| Create users, invites, and integration tokens                           | no     | no          | no             | no               | yes              |
| Set another user's skill level, or list or revoke other users' tokens   | no     | no          | no             | no               | yes              |
| Read the full text of another person's intent                           | no     | no          | no             | no               | yes              |
| End another person's session                                            | no     | no          | no             | no               | yes              |
| Read Prometheus metrics                                                 | no     | no          | no             | no               | yes              |

The person who registered an intent always reads its full text. Everyone else below admin gets a summary. The proposer of a decision is the person who owns the session that proposed it, so a lead cannot approve their own agent's decision.

### Tokens

Every token is a prefix followed by 43 base62 characters. The coordinator stores only a hash of each token, and no `zt` command prints one.

| Prefix  | Kind        | Held by                                | Lifetime                                       | Issued by                               |
| ------- | ----------- | -------------------------------------- | ---------------------------------------------- | --------------------------------------- |
| `zt_u_` | user        | A person                               | 90 days                                        | `zt login`, which redeems an invite     |
| `zt_s_` | session     | One agent session                      | 8 hours, refreshed up to 24 hours after issue  | `zt start`                              |
| `zt_a_` | admin       | The bootstrap admin                    | No expiry                                      | The coordinator's first start           |
| `zt_i_` | integration | A service, such as the Slack bot       | 365 days                                       | An admin, with `zt admin integration-token` |

An invite code starts with `ztinv_`, works once, and expires after 15 minutes. A user token's rights follow the user's current role, not the role it was issued under. An admin token always acts as admin.

`zt` keeps the user token in the OS keychain, or in a `0600` config file inside a `0700` directory where no keychain answers. It keeps each session token in a `0600` file inside a `0700` directory. The heartbeat refreshes a session token when less than 2 hours are left. Ending a session revokes its tokens.

These tokens are Zentri's own. They are not model credentials. Every person brings their own agent credentials, and Zentri never collects, proxies, stores, or resells model access or consumer subscription tokens.

### Session token scopes

A session token carries these scopes. None of them lets the agent answer, review, or administer.

| Scope               | What it allows                                                       |
| ------------------- | -------------------------------------------------------------------- |
| `claims:own`        | Claim and release files in its own session.                          |
| `notices:own`       | Read its own notices.                                                |
| `plan:own`          | Submit plans and snapshots.                                          |
| `questions:create`  | Ask questions and read the ones it asked.                            |
| `decisions:propose` | Propose decisions.                                                   |
| `prd:update`        | Save PRD revisions for its intent.                                   |
| `notes:post`        | Post notes to other sessions.                                        |
| `sessions:read`     | See the project's other sessions, claims, and intents as summaries.  |
| `diff:read`         | Read another session's diff.                                         |

A session token can also read its own project and the project's decisions and PRDs.

### Integration token scopes

An admin picks exactly one scope for each integration token.

| Scope                        | Used by                            | What it allows                                                    |
| ---------------------------- | ---------------------------------- | ----------------------------------------------------------------- |
| `checks:read`                | [The GitHub check](/integrations/github-check/) | Run the merge check and the auto-merge eligibility check. |
| `budgets:report`             | [The budget report](/integrations/github-check/#auto-merge-eligibility) in CI | Report metric values for a commit.          |
| `metrics:read`               | A Prometheus scraper               | Read `/metrics`.                                                  |
| `slack:act-as-verified-user` | [The Slack bot](/integrations/slack-bot/) | Act for a person who linked their Slack account.          |

A person acting through the Slack bot keeps their own role, but only for a short list of actions. They can read projects, intents, questions, and decisions, check or register an intent, answer a question, review a decision, and unlink their account. An intent registered through Slack is always queued. A Slack user who has not linked an account gets 403 `slack_user_not_linked`.

### Rate limits

| Caller                                  | Limit                         |
| --------------------------------------- | ----------------------------- |
| A session token                         | 20 per second, burst 60       |
| A user, admin, or integration token     | 10 per second, burst 30       |
| A call with no token, per client IP     | 5 per second, burst 20        |

Each token has its own bucket. Calls through the Slack bot share the bot token's bucket.

### Skill levels

| Level       | Default for                  | What the reader sees                                                                 |
| ----------- | ---------------------------- | ------------------------------------------------------------------------------------ |
| `plain`     | viewer and requester         | "About the task:" and the task summary, then the question, its context, and numbered options. It ends with "Pick a number, or answer in your own words.", or "Answer in your own words." when there are no options. |
| `technical` | engineer, lead, and admin    | "Product question." or "Technical question.", then the question, its context, and numbered options. |

A person's own setting overrides the default. The coordinator always keeps the agent's own words as the record, and `zt questions show` prints both the agent's text and the rewrite.

For a `plain` reader, the coordinator can also run an optional LLM step called `phrase`. It sends the agent's text and the task summary to a chat model and puts the rewrite into the template. The step runs only when the coordinator has `ZENTRI_LLM_BASE_URL` and `ZENTRI_LLM_MODEL` set and `ZENTRI_LLM_STEPS` lists `phrase`. The default for `ZENTRI_LLM_STEPS` is `judge` alone. The model is one the coordinator's operator configures, with an optional key from `ZENTRI_LLM_API_KEY_FILE`. It is never a user's agent credential.

The coordinator discards the rewrite and uses the plain template when the call fails, takes longer than 5 seconds, returns no text or more than 1 KiB, holds something that looks like a credential, or adds a link the agent did not write. The question's `phrased_by` field records `template` or `llm`.

## Use it

An admin adds people with `zt`. The command prints an invite code, which works once, for 15 minutes:

```sh
zt users invite ana --role engineer
```

The person runs `zt join` and pastes the code on the page that opens ([Join a project](/guides/join-a-project/)):

```sh
zt join --server https://zentri.example.com --project demo
```

Without `--role`, a new user is an engineer. For someone who already exists, the command makes a new invite and leaves their role alone. `zt users ls` lists everyone.

A handle is 1 to 63 characters of lowercase letters, digits, `.`, `_`, and `-`, and starts with a letter or digit. Over HTTP, `POST /v1/users` also takes `display_name`, `email`, and `skill_level`.

Set a skill level. `default` clears it, so the role decides again.

```sh
zt users set-skill ana plain
zt users set-skill ana default
```

Create an integration token. `zt` writes it to a new `0600` file and never prints it.

```sh
zt admin integration-token github-check --scope checks:read --out ~/zentri-check-token
```

List tokens with `GET /v1/tokens`, and revoke one with `POST /v1/tokens/{token_id}/revoke`. The [HTTP API reference](/reference/http-api/) has every route, and the [environment reference](/reference/environment/) has every variable.

:::note[The bootstrap admin]
On its first start, the coordinator creates the org `default`, the user `admin`, and an admin token labelled `bootstrap`. It prints the token once, as `zt_a_...`, or reads it from the file that `ZENTRI_BOOTSTRAP_ADMIN_TOKEN_FILE` names. `zt admin bootstrap` uses that token once to create your own admin, then revokes it. Once an admin exists, the coordinator ignores the file.
:::

## Limitations

- Nothing changes a user's role or removes a user after creation.
- Without an OS keychain, as over SSH or in a container, `zt` keeps the user token in a `0600` file. Session tokens are always files, because the agent reads them.
- In an org whose only lead or admin runs the agent, nobody can approve that agent's high-risk decisions.
- A Slack user who has not linked an account gets no rights at all.
- The `phrase` step has run against a fake model only.

## Related pages

- [Questions and decisions](/concepts/questions-and-decisions/) explains how roles route, answer, and review.
- [Approving decisions](/guides/approving-decisions/) walks a lead through a review.
- [The Slack bot](/integrations/slack-bot/) covers linking accounts and acting through Slack.
- [Seats and API keys](/compliance/seats-and-api-keys/) explains whose model credential each agent uses.
- [The quickstart](/getting-started/quickstart/) creates the first users and logs in.
- [Security hardening](/self-hosting/hardening/) covers protecting the coordinator and its tokens.
- The [CLI reference](/reference/cli/) lists `zt users set-skill` and `zt login`.
