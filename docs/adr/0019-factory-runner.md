# 0019. The factory runner: queued work runs on a team's runner, with credentials named and never held

- Status: Accepted. Slices D1 (the coordinator, API, and CLI), D2 (the runner process), and D3 (the GitHub App's pull requests) are built ([ROADMAP](../plan/ROADMAP.md#m9-the-software-factory), [D1 as built](#d1-as-built), [D2 as built](#d2-as-built), [D3 as built](#d3-as-built)).
- Date: 2026-12-02
- Deciders: owner (chose the direction on 2026-12-02: service providers allowed with a lead's opt-in, a human start gate by default, auto-start only for triggers a lead defines)

## Context

Today an agent runs only when a person types `zt start` on a machine they control. The Slack bot takes requests from people who never open a terminal, but a delegated registration "never starts an agent" ([ADR-0010](0010-slack-bot.md), section 3.5). It waits as `queued` until a lead runs `zt start --queued` on their own machine. The coordinator cannot start the work itself, because it cannot reach anyone's machine ([ADR-0007](0007-mcp-and-agent-adapters.md)). So a product manager can ask for work in Slack, but an engineer still has to run it.

Teams that call this setup a "software factory" want more than that. Anyone can ask for work, a sandbox runs the task unattended, and the result is a pull request that people review. M9 adds triggers (slice B) that register work on a schedule or from a webhook, and those need something to run them too.

The forces are these.

1. **Zentri never reads, stores, or proxies a credential value** ([ADR-0004](0004-sandbox-strategy-openshell.md), section 5). An unattended run still needs a model credential and a git credential.
2. **OpenShell already separates naming a credential from holding it.** A provider is created on the gateway host. Zentri passes only its name to `--provider`, and the OpenShell proxy puts in the real value only for endpoints the policy allows. ADR-0004, section 6, already plans for non-interactive sessions with `--no-keep`.
3. **Subscriptions are not API keys** ([ADR-0011](0011-model-router.md), force 4). A personal Claude.ai or ChatGPT login is made for one person at a keyboard. Running it from a shared host would blur who is accountable and may break the vendor's terms.
4. **The coordinator is not sandboxed** (ADR-0004, section 10). It holds shared state for every session, so it must not also run agents.
5. **The coordinator cannot open connections into a team's network.** Whatever runs the work has to call out to the coordinator, not the other way round.
6. **Nobody watches an unattended agent.** A hostile ticket, Slack message, or webhook body can steer it (T7). The sandbox policy, the file claims, and the merge check stay the defences. Cost and runtime need hard limits as well.
7. **Two runners must never take the same work.** The rest of the coordinator uses guarded `UPDATE`s for this, as with claims and question sweeps.
8. **The open-core boundary** ([ADR-0002](0002-open-core-boundary.md)) puts the sandbox launchers in core.

## Decision

### 1. The runner

1. A **runner** is a long-running process, `zentri runner`, on a host the team operates. It drives an OpenShell gateway through the existing `openshell` launcher (`pkg/launcher`). The coordinator never runs agents.
2. The runner **pulls work**. It calls `POST /v1/runners/{runner_id}/lease` as a long poll of at most 25 s, under the 30 s write timeout (ADR-0008). The coordinator never connects to a runner.
3. An admin registers a runner with `POST /v1/runners`. The call names the projects the runner serves, the agent kinds it can run, and the names of the providers on its gateway. It mints a token of a new kind, `zt_r_...` (ADR-0003 gains the kind `r`). A runner token can do four things: lease work, heartbeat, report results, and update its own provider list. It cannot read intents, answers, or decisions beyond what a lease returns.
4. A runner always uses the `openshell` launcher. The `local-dev` launcher is refused, because unattended work never runs without a sandbox.

### 2. What may run, and who starts it

1. An intent can run on a runner only after it is **dispatched**. A new column, `intents.dispatch`, moves from `none` to `approved`, then `leased`, then `started`. Every step is a guarded `UPDATE`.
2. **The default is a human gate.** The new action `intents.dispatch` approves a queued intent for a runner. It uses the same rule as `intents.start` (ADR-0010, deviation 9): a lead may dispatch any queued intent, and an engineer only one they own. A requester cannot dispatch. The CLI has `zt dispatch <intent>`, and the Slack bot shows a Dispatch button to people allowed to press it.
3. **Auto-dispatch is opt-in, applies to named triggers only, and expires.** A lead may list triggers (M9 slice B) in the project setting `auto_dispatch`. The setting carries an `expires_at`, at most 90 days ahead. After that date a lead must renew it. An intent from a listed trigger is dispatched without a person only when all four of these hold:
   - Its dedup resolution is `new`.
   - The project is under its daily run cap (section 4).
   - A provider resolves for it (section 3).
   - The trigger passed its own signature or secret check.

   An intent from Slack, the API, or any trigger not on the list never auto-dispatches.
4. An approval lasts 24 hours. If no runner leases the intent in that time, it goes back to `queued`, and its owner gets the notice `dispatch_expired`.

### 3. Credentials: provider names only

1. **Zentri stores provider names, never values.** The runner reports the provider names on its gateway. A user maps their own provider with `zt runner provider set <runner> <agent> <provider-name>`. The coordinator stores the name and checks that the runner reported it.
2. **Resolution order, fixed at dispatch time and recorded with the session.**
   1. The provider of the intent's owner, for that agent kind, on a runner that serves the project.
   2. Otherwise, the project's **service provider**, if a lead enabled one with `PUT /v1/projects/{project_id}/service-provider`. It takes a provider name per agent kind, a daily run cap, and an `expires_at` of at most 90 days. It is off by default.
   3. Otherwise, dispatch is refused with `no_provider`, and the intent stays `queued`.
3. **Subscriptions never run on a runner.** A dispatched session is always `credential: api_key` (ADR-0011). A runner refuses a lease whose route says `subscription`, and the router still applies to runner sessions.
4. **Git uses a provider too.** A project names one git provider for its runners. Through it, the sandbox policy (ADR-0004, section 4) lets the `git` binary push to the configured remote host, and only to branches under `zentri/`. Protected branches stay GitHub's job.
5. Each session row records `provider_name` and `provider_kind` (`user` or `service`). The audit log records the dispatch, the lease, and the provider the session used.

### 4. The run

1. A lease creates the session in the same transaction that moves the intent to `leased`, and mints its session token. The token goes to the runner once, in the lease response. The runner writes it to `/var/lib/zentri/session.token` inside the sandbox, as ADR-0008 does, never through `--env`.
2. The runner starts the sandbox with `--no-keep` and runs the agent headless: `claude -p`, `codex exec`, or `opencode run`. The kit is the same managed kit as for interactive sessions, so claims, the pre-commit hook, plans, and questions all work unchanged. These flags must be checked against each CLI's current docs before the build, as M3 did for the kits.
3. **Hard limits, per project.**

   | Limit | Default | Where it is enforced |
   | --- | --- | --- |
   | Wall-clock time per run | 2 hours | Runner (stops the sandbox), and the coordinator (expires the lease) |
   | Concurrent runs per project | 3 | Coordinator, at lease time |
   | Runs per day per project | 20 | Coordinator, at dispatch and at lease time |
   | Service-provider runs per day | The cap the lead set | Coordinator, at dispatch time |

4. **Questions.** A runner session asks questions as any session does (ADR-0009). A blocking question keeps the sandbox alive until it is answered or the wall-clock limit is reached. On the limit, the run ends as `needs_human`. Its work is pushed and the pull request is opened as a draft (section 5).
5. The runner heartbeats every 60 s, which also renews the lease and the session's claims. If no heartbeat arrives for 3 minutes, the abandoned-session sweeper (M1) ends the session and releases its claims. The intent becomes `queued` again, with the notice `run_lost`.

### 5. The result

1. The agent commits inside the sandbox, and the runner pushes the branch through the git provider.
2. The coordinator writes the notice `run_finished`. The GitHub App adapter (`integrations/github-check/app`) opens the pull request, with the structured report from M9 slice A as its body. That gives the App one more permission, `pull_requests: write`.
3. The pull request is a draft when the run ended `needs_human`, when any question expired, or when the session has a high-risk decision.
4. The merge check (ADR-0008, ADR-0009) is unchanged. A runner session is checked exactly like an interactive one. This ADR merges nothing. Whether a pull request may merge without a person is decided by M9 slice C, in its own ADR.
5. The requester gets the link in Slack or the CLI. `zt stats` counts runs by origin, outcome, provider kind, and wall-clock time.

### 6. Licensing

The runner, dispatch, auto-dispatch, and service providers are in core, as the sandbox launchers are (ADR-0002). Cost reports across projects and runner pools shared by several organizations are `ee/`, as ADR-0002 already lists for analytics and multi-org.

### 7. Threat model

Slice D1 added these threats to [THREAT_MODEL.md](../plan/THREAT_MODEL.md) as T81 to T86, with the tests that cover them. This ADR first proposed them as T69 to T74, numbers that slices B and C used meanwhile.

| ID | Threat |
| --- | --- |
| T81 | The runner host is compromised |
| T82 | A stolen runner token leases work and reads prompts |
| T83 | A requester spends the organization's money through the service provider |
| T84 | A hostile trigger payload steers an unattended agent |
| T85 | A runaway agent or a dispatch loop burns cost |
| T86 | Two runners take one intent, or a run reports a branch outside its own |
| T87 | The App opens a pull request it should not, or a stolen `runs:pr` token rewrites where one points (added in D3) |
| T88 | A compromised Slack bot dispatches queued work as a linked user (added with the Slack Dispatch button) |

## D1 as built

Built on 2026-12-05. Migration `00019` adds runners, their mappings, the project dispatch settings, and the run columns on sessions and intents. The coordinator leases, heartbeats, and finishes runs; the sweeper ends a lost run or one past its deadline and requeues its intent. The CLI has `zt dispatch` and `zt runner register|ls|retire|map|settings`.

### Deviations

1. **One settings route.** `PATCH /v1/projects/{project_id}/dispatch` sets the git provider, the service provider, and `auto_dispatch` together, and a `null` part turns it off. Section 3.2's `PUT .../service-provider` does not exist.
2. **`zt runner map`**, not `zt runner provider set`, names a user's own provider for an agent on a runner.
3. **The CLI never prints the runner token.** `zt runner register` takes `--token-file` and writes the token to a new file with mode `0600`. It refuses an existing file, and removes the file when registration fails.
4. **One lease call per runner.** A second lease call while one waits gets 409 `lease_in_progress` (T82).
5. **No Slack Dispatch button yet.** The bot does not show one; dispatch is by CLI or API. [Slack Dispatch as built](#slack-dispatch-as-built) adds it.
6. **Not built in D1.** The `zentri runner` process, which runs the leased intent in OpenShell with a headless agent and pushes the branch (D2), and the GitHub App opening the pull request with slice A's report (D3). Until D2, the sandbox egress and push limits of sections 3.4 and T84 to T86 are not in place on any runner, and the finish call only checks that the reported branch is under `zentri/`. [D2 as built](#d2-as-built) adds both.

## D2 as built

Built on 2026-12-06. `zentri runner run --config FILE` is the runner process. Its JSON config names the coordinator, the runner ID, a `token_file` that only its owner may read, a local clone per project, and the provider names on the host's OpenShell gateway, which it reports at start. It leases one run at a time, heartbeats every 60 s, and stops the agent at the lease's `deadline_at`. It reports `done` with the pushed branch; `needs_human` when the agent committed nothing, the run reached its deadline, or the project has no git provider; and `failed` when it refuses the lease, the branch cannot come home, the push fails, or the runner shuts down mid-run. A run the coordinator no longer knows (404 on a heartbeat) is stopped and not reported; its worktree stays. After a reported push the runner removes the run's worktree and branch. Before it deletes the sandbox of an agent that exited, it keeps the agent's terminal (`tmux capture-pane` of a pane kept by `remain-on-exit`, at most 5,000 lines) as `run-<id>.log`, mode 0600, under `$XDG_STATE_HOME/zentri/runs`, so a run that ends without work can be explained.

### Deviations

1. **`--detach`, not `--no-keep`** (section 4.2). The runner starts the agent's sandbox as interactive sessions do, and always deletes it once the branch is home; it keeps it only when that fails, for a person to look at.
2. **A separate push sandbox** (sections 3.4 and 5.1). The agent's sandbox gets the run's model provider and a policy that lets `git` fetch from origin but never push (`git-receive-pack` is dropped). After the agent exits, the runner bundles only `refs/heads/<the session's branch>` and pushes it from a second sandbox, `<name>-p` (OpenShell caps sandbox names at 19 characters), that has only the project's git provider and a policy (`policies/push/push.yaml`) allowing nothing but `git-receive-pack` to origin. The agent never holds the git credential and never picks what is pushed. `zentri sandbox push` refuses a force push and any remote but an `https` origin with no user part. The push sandbox is always deleted. OpenShell gives the push sandbox only a placeholder in `GITHUB_TOKEN` and swaps in the token only in a header git sends, so `zentri sandbox push` sets a git credential helper that answers with HTTP Basic `x-access-token:<placeholder>`, as OpenShell documents for GitHub. Checked on 2026-12-10 against v0.1.10: without the helper git stops at the 401, and a Bearer `http.extraHeader` still gets a 401.
3. **Headless flags**, checked against each CLI on 2026-12-06: `claude -p --permission-mode bypassPermissions`, `codex exec --dangerously-bypass-approvals-and-sandbox`, `opencode run --standalone --auto`. The route's model is passed as for interactive sessions, and the prompt goes in as a file, never in argv. The runner puts a fixed brief before the intent's prompt: the run is unattended, only commits leave the sandbox, so commit with `git commit -s`, and do not push or open a pull request. Without it, the first real run (2026-12-10) wrote the file, asked whether to commit, and exited, and the runner discarded the change. The bypass flags are safe only because OpenShell is the boundary.
4. **Providers come from the config file**, not from asking the gateway.
5. **Finish takes only the session's own branch** (T86): `zentri/<slug>-<last 8 characters of the session ID>`, lower case. Any other branch gets 400.
6. **Not built in D2.** D3's pull request, and a runner guide and Helm option for the runner host ([Runner guide as built](#runner-guide-as-built) adds them). The runner has run only against the fake `openshell` and CI's stub gateway, not a real runner host.

## D3 as built

Built on 2026-12-06. Migration `00020` adds `run_pull_requests`. When a run finishes `done` or `needs_human` with its branch, the finish transaction queues a row for it; a `failed` run, or one with no branch, queues none. The GitHub App (`integrations/github-check/app`), given a second integration token with the new scope `runs:pr`, polls `POST /v1/integrations/github/pull-requests/lease` every 20 s (`-poll-interval`, 5 s to 10 min) for up to 10 rows at a time, leased for 300 s. Each row carries the title, the body (the session's report, ADR-0020), and the draft flag. The App maps the project to its one repository in the repo map, finds the App's installation on it, and opens the pull request from the session's branch onto the default branch with an installation token that has only `pull_requests: write`, `contents: read`, and `metadata: read`. The first live run (2026-12-07) showed that GitHub answers 422 without `contents: read`, because the token cannot see the head branch. If the branch already has a pull request, open or closed, the App reports that one and opens none. It acks each row `opened` with the number and URL, `retry`, or `failed` (`POST .../pull-requests/{session_id}/ack`). On `opened` the coordinator writes the notice `run_pr_opened` to the intent's owner and audits `run.pull_request`.

### Deviations

1. **The App polls; the coordinator calls nothing** (section 5.2). The coordinator makes no outbound call, so instead of reacting to `run_finished` the App leases rows as the Slack bot leases deliveries (ADR-0021): a stale lease's ack gets 409 `lease_lost`, a `retry` waits 1 minute doubling to 1 hour, and the twelfth lease without `opened` makes the row `dead`.
2. **A second token.** An integration token holds one scope, so the merge check's `checks:read` token cannot also lease pull requests. The App reads a second one from `-pr-token-file`; without it, the App opens no pull requests and behaves as before.
3. **The draft rule is the report's.** A pull request is a draft when the run ended `needs_human` or the report's `attention` list is not empty: a high-risk decision still proposed or rejected, or a question open or expired (ADR-0020). A high-risk decision that was accepted does not make it a draft (section 5.3 said any high-risk decision).
4. **The title** is the intent's summary on one line, at most 120 characters, as `zt done --pr` writes it, or the branch when the intent has no summary.

   *Note, 2026-12-09.* Only the optional LLM extractor writes a summary, so without one every title was the branch. The title is now the first text it finds, in this order: the intent's summary, then the first line of the session's latest plan summary, which the agent sends with `zentri_submit_plan`. With neither, it is still the branch. The intent's ticket goes in front (`LED-512: add retry`) unless the text already names it, and counts toward the 120 characters. Both summaries pass the secret scan: a plan's when it is submitted, and the LLM's summary now before it is stored, which also covers the `intent_queued` notice. The title is redacted again when it is built, for summaries stored before this change (T113). No migration and no new model call.

   *Note, 2026-12-10.* The first real run had neither: the heuristic extractor writes no summary, and the agent submitted no plan. When the coordinator sends no title, the App now opens the pull request under the branch name and, if the pull request has exactly one commit, retitles it with that commit's subject, as GitHub itself titles a one-commit pull request. It lists the pull request's commits (`per_page=2`) and edits the title with the token it already has. A pull request of several commits keeps the branch. The subject is already public on the pushed branch, so the title adds nothing. A failed retitle leaves the pull request open under the branch name.

   *Note, 2026-12-12.* The first run with that change kept the branch as its title: the coordinator sends the branch name, not an empty title, for a run it has no title for, and the App only looked for an empty one. The App now takes a title equal to the branch as no title too.
5. **What fails a row.** A branch that is not the session's own (T86), or GitHub's 422, acks `failed`. A project that no repository or several map to, an installation not found, and any other GitHub error ack `retry`, so a repo map fix or an App install takes effect within the retry budget.
6. **Not built in D3.** The Slack Dispatch button, the requester's link in Slack (the notice reaches the CLI and the digest), and a runner guide and Helm option. No real runner host or GitHub installation has run D3 end to end. [Slack Dispatch as built](#slack-dispatch-as-built) adds the first two, and [Runner guide as built](#runner-guide-as-built) the third.

## Slack Dispatch as built

Built on 2026-12-06. `intents.dispatch` joins the actions a linked Slack user may take through the bot (ADR-0010, section 3.4), and keeps its rule: a lead dispatches any queued intent, an engineer only one they own, and a requester none. Migration `00028` adds the notice kind `intent_queued`. When a linked Slack user's request is stored `queued`, with no resolution or `run_anyway`, in a project that a runner which is not retired serves, the registration transaction writes `intent_queued` to every lead of the org (to the admins when it has no lead, at most 50, as an escalation does), except the requester. Its payload is the intent, the project, the requester's handle, and the summary. Like every user notice, it reaches Slack through the outbox and the digest.

The bot shows `intent_queued` with a Dispatch button that carries the intent ID. A press calls `POST /v1/intents/{intent_id}/dispatch` as the person who pressed it, with the agent `claude`, and replaces the message with "Dispatched" on success. A refusal is a private reply that says why: not allowed, no longer queued, already dispatched, no provider, no prompt, or the daily run cap. A second press finds the intent already dispatched.

The requester's link: the bot shows `run_pr_opened` with a link to the pull request, only for an `https` URL with no user part and none of the characters that would break a Slack link; anything else falls back to the notice's text. `run_finished` gets a heading that says its outcome in plain words.

### Deviations

1. **Who sees the button.** Section 2 said the bot shows it to people allowed to press it. The bot cannot ask the coordinator who may dispatch before it posts, so the button goes to the leads, who may always press it. An engineer who owns a queued intent dispatches it with `zt dispatch`. A lead's own Slack request tells the other leads, not the lead.
2. **Only when a runner serves the project.** Without one, the button could only fail, so no `intent_queued` is written. A runner mapped later does not bring back the notices that were skipped.
3. **The agent is always `claude`**, the CLI's default. There is no project default agent yet.
4. **No end-to-end Slack run.** The integration test drives the coordinator through the bot's token, and the bot's tests drive the handler against a fake coordinator and a fake Slack. No real Slack workspace has pressed the button.

## Runner guide as built

Written on 2026-12-08. The guide [Running a factory runner](../../web/docs/src/content/docs/guides/factory-runner.md) sets up one runner on a Linux VM: the host, building `zt` and the sandbox image, the providers on the gateway, `zt runner register`, `map` and `settings set`, the config, a systemd unit, the first dispatch, the network paths, and operating it. `examples/runner/` holds the config and the unit; a test loads the config with `LoadConfig` and checks that the unit runs it and may write to its clones. The Helm chart gains no runner. `networkPolicy.ingressFrom` lets a runner subnet reach the coordinator, `ci/runner-values.yaml` renders and lints that, and `make test-helm` checks the rule.

### Deviations

1. **No runner pod** (Consequences said a Helm values option for the runner). The runner starts containers through its OpenShell gateway, which in a pod needs privileged mode or Docker in Docker and gives the agent's sandbox a path to the node. Each runner gets a VM of its own; the chart only lets it in.
2. **The runner does not refresh its clones.** Each run starts from the clone's `HEAD`, so the guide has the operator keep the clone current.
3. **No real host has run it.** The unit and the guide's steps have not run on a VM with a vendor agent.

## Consequences

- A product manager or designer can ask for work in Slack and get a pull request back, with no engineer at a terminal. A lead's one click, or a listed trigger, replaces a local `zt start`.
- The promise holds as written. Zentri knows provider names, and OpenShell holds the values.
- A team must run a runner host with an OpenShell gateway, and must create providers on it. That is more operating work than the CLI alone. The [runner guide](#runner-guide-as-built) covers it; the Helm chart ([ADR-0018](0018-helm-chart.md)) runs no runner and only lets one in.
- Service providers move model cost from each person to the organization. The caps, the expiry, and `zt stats` make that cost visible, but a lead still has to watch it.
- The GitHub App gains `pull_requests: write`. Teams that would rather not grant it can still push the branch and open the pull request by hand.
- The GitHub App does not exist yet (ROADMAP, known limitations). Slice D needs one on a test repository before it can run end to end.
- New owner needs, for [NEEDS.md](../plan/NEEDS.md): a runner host with OpenShell, a test API key provider (never the owner's own), and the test GitHub App with `pull_requests: write`.

## Alternatives considered

- **The coordinator starts sandboxes itself.** Rejected. The coordinator holds shared state and is not sandboxed (ADR-0004, section 10). Putting agents on the same host widens the damage a compromise can do.
- **The coordinator pushes work to runners.** Rejected. It would need connections into each team's network, and a reachable runner endpoint. Pulling needs neither.
- **Zentri stores API keys in a vault and injects them.** Rejected. It breaks the promise that Zentri never holds credentials, and makes the coordinator a target worth attacking.
- **Running subscription logins on the runner.** Rejected for the reasons in force 3.
- **Auto-dispatch for every request.** Rejected. A Slack message or an API call from any requester would spend money and run an agent with no human look. Listed triggers, the expiry, and the caps keep auto-start narrow and owned by a lead.
- **GitHub Actions as the runner.** Not chosen for now. Actions has no OpenShell egress policy, and the keys would live in repository secrets. It may come later as a separate launcher with its own ADR.
- **Putting the runner in `ee/`.** Rejected. The sandbox launchers are core under ADR-0002, and the Slack request flow is only half a feature without it.
- **A hosted runner run by Zentri.** Out of scope. Zentri is self-hosted, and a hosted runner would put Zentri between teams and their models.
