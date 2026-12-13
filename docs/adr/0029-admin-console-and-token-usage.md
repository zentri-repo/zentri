# 0029. Admin console and token usage

- Status: Proposed
- Date: 2026-12-13
- Deciders: owner (asked for the design on 2026-12-13, and chose that admins see everyone's token counts, each person sees their own, and no agent conversation is shown)

## Context

An admin wants to see each task from request to merge, who uses how many tokens, and what the system is doing now. The coordinator already records most of this. It has no pages.

The forces are these.

1. **The audit log holds the timeline but no route reads it.** Its `detail` column was written for auditors, not for a page.
2. **Token usage is recorded nowhere.** The documentation says so.
3. **The numbers come from the agent.** An agent holds its session token, so it can report false usage.
4. **Counting people's usage is sensitive.** A team should know before it starts.
5. **Claude Code's telemetry carries more than counts.** It can carry account identifiers.
6. **A team may already send telemetry to its own collector.** Zentri must not redirect it.

Facts checked on 2026-12-13:

- Claude Code exports OpenTelemetry when `CLAUDE_CODE_ENABLE_TELEMETRY=1`. `claude_code.token.usage` has `type` and `model`. `claude_code.cost.usage` is an approximation in USD. Prompt text is off by default. `otelHeadersHelper` supplies headers from a command, over HTTP only.
- Codex exports OpenTelemetry only when `[otel]` is configured, with per-turn token counts by type.

## Decision

### The console

1. The coordinator serves the console at `/console` from its own binary. Pages are rendered on the server, as the accounts dashboard is (ADR-0013). One small script from the same origin refreshes the live page. There is no front-end build and no third-party script.
2. It signs people in through ADR-0028. A new action, `console.read`, is for `admin` only.
3. It has five pages: live overview, one task from request to merge, token usage, people, and the activity log.
4. It is read-only, except for removing a person and changing a role. Both are audited, and both ask for confirmation.
5. Agent and user text is untrusted. It is escaped, never rendered as markdown or HTML, and links only to the project's own repository.
6. The timeline and the activity log read the audit log through a list of known actions. Each action names the fields it may show. An unknown action shows its name and time only, so a new `detail` field cannot leak by accident.
7. **No conversation is shown or stored.** The console shows tasks, files, questions, decisions, pull requests and counts. Task text stays sealed as it is today, and the page shows the summary.
8. A number with no source shows as unavailable, never as zero (ADR-0025).

### Pull requests from developers

9. The GitHub App reports pull request facts for any branch that belongs to a known session, not only a runner's. The coordinator still keeps only branches it knows.

### Token usage

10. Counting is off until an admin turns it on for a project. While it is on, `zt start` tells the person before the agent starts.
11. `zt` configures Claude Code for that session only, to send metrics over OTLP/HTTP to the coordinator. The session token comes from `otelHeadersHelper`, so it never enters the environment (ADR-0003). Logs, traces and content options stay off.
12. If any OpenTelemetry setting already exists, in the environment or in settings, `zt` changes nothing. That session's usage is unavailable.
13. The coordinator accepts only the token counter for the session that owns the token. It keeps the type, the model and the count, and drops every other attribute before storing or logging. Bodies and counts are capped.
14. An admin sees everyone. A person sees only their own row, with `zt stats --me` and on the usage page. The label says that agents report the counts.
15. Cost is an estimate from the agent, shown only for API-key sessions. A subscription session shows no price.
16. Claude Code comes first, then Codex. OpenCode shows as unavailable until it has a source that was tested.

### What this amends when accepted

- **ADR-0002.** The basic console and one organization's usage per project are core. Reports that combine projects stay in `ee/`.
- **ADR-0025.** Pull request facts cover developer sessions.

## Consequences

- An admin can follow any task without asking its owner.
- Usage is good for trends and for finding a runaway session. It is not a bill, and it must not be used to rank people.
- Teams with their own telemetry get no counts in Zentri until a forwarding option exists.
- Three documentation pages that say Zentri records no usage must change in the same release.
- The first build step must prove rules 11 and 12 with a real Claude Code session, since managed settings can override them.

The build adds these rows to the threat model, each with a named test:

| Threat | Control |
| --- | --- |
| Agent text runs script in an admin's browser | Escaping, content security policy, no markdown |
| The activity log shows a secret from `detail` | Fields listed per action, unknown actions show none |
| A session reports usage for another session | The session comes from the token, not the body |
| Telemetry brings in personal data | Only type, model and count are kept |
| Zentri redirects a company's telemetry | No change when any setting exists |
| An engineer reads another person's usage | `authorize()` allows self or admin |

## Alternatives considered

- **Grafana over `/metrics`.** Good for operators, and still possible. It cannot show one task, and per-person labels do not belong in metrics.
- **A separate React app.** Richer pages, but a second build, a second deployment and a larger script surface.
- **Read the agent's transcript files for usage.** It works without telemetry, but Zentri would be reading conversations.
- **Show conversations to admins.** Helpful for debugging, but it would make people careful about what they ask an agent, and transcripts can hold secrets.
- **Let leads see usage too.** Possible later. Starting narrow is easier to widen than to take back.
- **Start and stop agents from the console.** Left out. It would turn a stolen browser session into control of people's machines.
