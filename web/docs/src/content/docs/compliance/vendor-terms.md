---
title: Vendor terms
description: Links to the official terms of each vendor that Zentri works with, checked by hand on 2026-11-30.
sidebar:
  order: 4
---

This page lists the official terms of the vendors whose products Zentri works with or depends on. Each link was opened by hand on the date in the table.

:::caution[Terms change]
Vendors change their terms without notice to Zentri. The links below go to each vendor's current text. Read that text before you rely on anything on these pages.
:::

:::note[Not legal advice]
These pages describe what Zentri's code does and quote the vendors' own words. They are not legal advice. Ask your own counsel how the terms apply to your team.
:::

## Terms by vendor

| Vendor | Document | URL | Checked |
| --- | --- | --- | --- |
| Anthropic | Claude Code legal and compliance | [code.claude.com/docs/en/legal-and-compliance](https://code.claude.com/docs/en/legal-and-compliance) | 2026-11-30 |
| Anthropic | Consumer Terms | [anthropic.com/legal/consumer-terms](https://www.anthropic.com/legal/consumer-terms) | 2026-11-30 |
| Anthropic | Commercial Terms | [anthropic.com/legal/commercial-terms](https://www.anthropic.com/legal/commercial-terms) | 2026-11-30 |
| Anthropic | Usage Policy | [anthropic.com/legal/aup](https://www.anthropic.com/legal/aup) | 2026-11-30 |
| OpenAI | Terms of Use | [openai.com/policies/terms-of-use](https://openai.com/policies/terms-of-use/) | 2026-11-30 |
| OpenAI | Services Agreement | [openai.com/policies/services-agreement](https://openai.com/policies/services-agreement/) | 2026-11-30 |
| OpenAI | Usage Policies | [openai.com/policies/usage-policies](https://openai.com/policies/usage-policies/) | 2026-11-30 |
| OpenAI | Codex authentication | [learn.chatgpt.com/docs/auth](https://learn.chatgpt.com/docs/auth) | 2026-11-30 |
| OpenCode | Terms of Use | [opencode.ai/legal/terms-of-service](https://opencode.ai/legal/terms-of-service) | 2026-11-30 |
| OpenCode | License (MIT) | [github.com/anomalyco/opencode/blob/dev/LICENSE](https://github.com/anomalyco/opencode/blob/dev/LICENSE) | 2026-11-30 |
| xAI | Terms of Service | [x.ai/legal/terms-of-service](https://x.ai/legal/terms-of-service) | 2026-11-30 |
| xAI | Enterprise Terms of Service | [x.ai/legal/terms-of-service-enterprise](https://x.ai/legal/terms-of-service-enterprise) | 2026-11-30 |
| xAI | Grok Build documentation | [docs.x.ai/build/overview](https://docs.x.ai/build/overview) | 2026-11-30 |
| GitHub | Terms of Service | [docs.github.com/en/site-policy/github-terms/github-terms-of-service](https://docs.github.com/en/site-policy/github-terms/github-terms-of-service) | 2026-11-30 |
| Slack | API Terms of Service | [slack.com/terms-of-service/api](https://slack.com/terms-of-service/api) | 2026-11-30 |
| Tailscale | Terms of Service | [tailscale.com/terms](https://tailscale.com/terms) | 2026-11-30 |
| NVIDIA OpenShell | License (Apache-2.0) | [github.com/ai-openshell/openshell/blob/main/LICENSE](https://github.com/ai-openshell/openshell/blob/main/LICENSE) | 2026-11-30 |

## Why each one matters

| Vendor | Where Zentri meets it |
| --- | --- |
| Anthropic | You run Claude Code with your own Claude plan or API key. See [Claude Code](/agents/claude-code/). |
| OpenAI | You run Codex with your own ChatGPT plan or API key. See [Codex](/agents/codex/). |
| OpenCode | You run OpenCode with your own keys for the model providers you choose. See [OpenCode](/agents/opencode/). |
| xAI | Zentri does not support Grok Build yet. The terms apply if you run it next to Zentri. |
| GitHub | `zt done --pr` opens pull requests with your own login, and the [merge check](/integrations/github-check/) reads pull requests through GitHub's API. |
| Slack | The [Slack bot](/integrations/slack-bot/) uses Slack's API with tokens from your own Slack app. |
| Tailscale | Optional. You may put a self-hosted coordinator on a tailnet. Zentri has no Tailscale code. See [Tailscale](/integrations/tailscale/). |
| NVIDIA OpenShell | The `openshell` launcher drives the OpenShell CLI to run each session in a sandbox. See [Sandboxing](/concepts/sandboxing/). |

The OpenShell repository moved from `NVIDIA/OpenShell` to `ai-openshell/openshell`. The link above is the new location.

Codex authentication's old address, `developers.openai.com/codex/auth`, redirects to the link above.

## Where the quotes are

The pages in this section quote the vendors' words on credentials, with links back to the source:

- [Never share a subscription](/compliance/shared-subscriptions/) quotes the Anthropic Consumer Terms and Claude Code legal and compliance, the OpenAI Terms of Use and Codex authentication, the xAI Terms of Service, and the GitHub Terms of Service.
- [Seats and API keys](/compliance/seats-and-api-keys/) quotes Claude Code legal and compliance, the OpenAI Services Agreement and Codex authentication, and the OpenCode Terms of Use.

Every quote was checked against the vendor's page on 2026-11-30.

## Keep this page current

Whoever changes this page opens each link by hand, checks that the quoted text still reads the same, and updates the dates. CI does not check these links, because third-party sites rate-limit automated requests and change often. ADR-0012 records that choice.

## Related pages

- [Bring your own credentials](/compliance/)
- [Never share a subscription](/compliance/shared-subscriptions/)
- [Seats and API keys](/compliance/seats-and-api-keys/)
