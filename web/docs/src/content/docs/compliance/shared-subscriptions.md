---
title: Never share a subscription
description: One subscription belongs to one person. What the vendors' terms say, which Zentri setups follow them, and which do not.
sidebar:
  order: 2
---

A subscription, such as a Claude Pro or Max plan or a ChatGPT plan, belongs to the one person who bought it or was given the seat. Do not sign in to an agent with someone else's account. Do not let several people, or several people's work, run on one login.

Zentri makes it easy to run many agents. It does not change who may use a login. Every agent that Zentri starts runs on the sign-in of the person who started it.

:::note
This page is not legal advice. It quotes vendor terms as they read on 2026-11-30. Terms change, so read the current text, linked from [Vendor terms](/compliance/vendor-terms/).
:::

## What the vendors say

### Anthropic

From the [Consumer Terms](https://www.anthropic.com/legal/consumer-terms), section 2:

> You may not share your Account login information, Anthropic API key, or Account credentials with anyone else. You also may not make your Account available to anyone else.

From [Claude Code legal and compliance](https://code.claude.com/docs/en/legal-and-compliance):

> OAuth authentication is intended exclusively for purchasers of Claude Free, Pro, Max, Ultra, Team, and Enterprise subscription plans and is designed to support ordinary use of Claude Code and other native Anthropic applications.

> Anthropic does not permit third-party developers to offer Claude.ai login into their own applications, or to route requests through Free, Pro, Max, or Ultra plan credentials on behalf of their users. Moreover, developers may not collect, store, or intermediate Claude.ai credentials or session tokens [...]

The same page requires that sign-in complete through Anthropic's own flow. It also says:

> Advertised usage limits for Pro, Max, and Ultra plans assume ordinary, individual usage of Claude Code and the Agent SDK.

### OpenAI

From the [Terms of Use](https://openai.com/policies/terms-of-use/):

> You may not share your account credentials or make your account available to anyone else and are responsible for all activities that occur under your account.

From [Codex authentication](https://learn.chatgpt.com/docs/auth):

> Treat ~/.codex/auth.json like a password: it contains access tokens. Don’t commit it, paste it into tickets, or share it in chat.

### xAI

From the [Terms of Service](https://x.ai/legal/terms-of-service):

> You may not share your account credentials or make your account available to anyone else, and are responsible for all activities that occur under your account.

Zentri does not support Grok Build yet. The rule applies if you run it next to Zentri.

### GitHub

The [Terms of Service](https://docs.github.com/en/site-policy/github-terms/github-terms-of-service) say: "Your login may only be used by one person". Several people may not share one login. A machine account for automation is allowed, and the person who owns it is responsible for what it does.

This matters for `zt done --pr`, which opens pull requests with your own `gh` login or token.

## Setups that follow the rule

| Setup | Fine? | Why |
| --- | --- | --- |
| Each engineer runs `zt` on their own machine and signs in to their agent with their own plan. | Yes | One person, one login. |
| A shared Linux host where each engineer has their own Unix account, runs `zt login`, and signs in to their own agent. | Yes | Each sign-in stays in its owner's home directory. See [Tailscale](/integrations/tailscale/). |
| You run several Zentri sessions at once on your own plan. | Yes, within your plan's limits | The vendor sets the limits. The Anthropic quote above says they assume ordinary, individual use. |
| A shared Unix account on a host, signed in to an agent once, used by several engineers. | No | Several people use one login. |
| A copy of your agent's sign-in files in a sandbox image, a CI job, a repository, or someone else's home directory. | No | You make your account available to others. For Codex, the quote above says to treat `~/.codex/auth.json` like a password. |
| A CI job or an unattended service that runs an agent on a person's subscription. | No | Use an API key. See [Seats and API keys](/compliance/seats-and-api-keys/). |
| A service that signs people in to an agent with someone else's plan, or that holds their sign-in for them. | No | This is what the Anthropic quote above forbids. Zentri does not do it. |

## Work that others ask for

People who never open a terminal can ask for work from Slack. That work waits in the queue. It runs only when an engineer starts it with `zt start --queued <intent-id>`, on that engineer's own sign-in. The coordinator never starts an agent itself, and the Slack bot holds no model credential.

If one person starts agents for many other people's requests, check that this is still ordinary, individual use of that person's plan. If it is not, use API keys.

## How Zentri keeps its side of the rule

- Zentri never asks for, stores, or forwards a subscription sign-in. No API field can carry one. See [Bring your own credentials](/compliance/).
- Each person logs in to Zentri with their own `zt login`. Sessions, claims, and decisions are recorded under that person.
- In a sandbox, you sign in inside the sandbox through the agent's own sign-in flow. Zentri does not copy a sign-in into a sandbox.
- The Slack bot acts as each linked Slack user, one person at a time, with that user's own Zentri role. It has no shared model account.

## Limitations

- **Zentri cannot detect a shared login.** It never sees your agent's credential, so it cannot tell whose account an agent runs on. Your team keeps this rule.
- **Zentri does not count model usage.** It does not track tokens or plan limits. Your vendor's dashboard does.

## Related pages

- [Bring your own credentials](/compliance/)
- [Seats and API keys](/compliance/seats-and-api-keys/)
- [Vendor terms](/compliance/vendor-terms/)
- [Slack bot](/integrations/slack-bot/) and [Asking for work from Slack](/guides/slack-requests/)
