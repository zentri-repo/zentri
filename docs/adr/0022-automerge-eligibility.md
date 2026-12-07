# 0022. Auto-merge eligibility: a second, fail-closed check that a lead turns on, with budgets CI reports

- Status: Accepted (M9 slice C; the GitHub App runs it behind `-automerge-check` since 2026-12-06)
- Date: 2026-12-04
- Deciders: owner (chose the M9 direction on 2026-12-02, [ROADMAP](../plan/ROADMAP.md#m9-the-software-factory))

## Context

The merge check (ADR-0008) says whether a pull request may merge at all: every changed file was claimed, nobody else holds one, no intent ran against live work. It says nothing about whether a person needs to look. M9's factory produces many small, low-risk pull requests. If every one waits for a reviewer, review becomes the bottleneck. Slice A's report (ADR-0020) already labels a session's risk, and teams already measure bundle size, latency, and coverage in CI. This slice joins those signals into one answer: may this pull request merge without a person?

The forces are these.

1. **Zentri must never hold merge rights.** The coordinator holds no credential that acts outside Zentri (ADR-0003). Merging stays with GitHub.
2. **One signal saying high risk must beat every signal saying low.** A green budget must not outvote a high-risk decision.
3. **GitHub counts a `neutral` check as passing.** A check that is off must not look green.
4. **The pull request under review must not set its own bar.** A budget file read from the pull request's branch could be loosened by that pull request.
5. **CI runs the pull request's code.** Metrics come from that run, so the pull request's code can influence what is reported.
6. **The check's summary is public** on a public repository, so it must not carry agent or user text.
7. **Teams need to see what the check would say** before they rely on it.

## Decision

1. **A second check.** `POST /v1/projects/{project_id}/automerge-check` takes the merge check's request (head ref and SHA, base ref, pull request number, changed files) and answers a verdict: `success` or `failure`, the failed rules, the budget table, and a markdown summary. It runs the merge check itself, in its own transaction. The Action runs it with `check: automerge` as its own job, which the team makes a required status, and the team turns on GitHub's native auto-merge. GitHub merges. Zentri never does.
2. **Every rule must pass, and any one fails the check.** The rules are:
   - `disabled`: no lead has turned the check on;
   - `merge_check`: the merge check fails;
   - `session`: the branch has no Zentri session;
   - `risk`: the report's label is `high`;
   - `decision`: the session has a high-risk decision in any status, proposed, accepted, or rejected;
   - `overlap`: the session has any overlap notice. Notices have no resolved state, so any notice fails closed;
   - `attention`: the report's attention list is not empty, which covers a session that is not `done` and an open or expired question;
   - `protected_path`: a changed path is `zentri.budgets.yml` at the root or anything under `.github/`, compared case-insensitively, with `\` read as `/`;
   - `budget_missing`: a budget's metric has no value for the head commit;
   - `budget_exceeded`: the worst value breaks a budget.
3. **Off by default, and off means failure.** A project with no settings row is off. Off, the check still computes everything, audits the verdict, and fails with `disabled`, so a team can watch it before relying on it. It never answers `neutral`.
4. **Budgets live in the coordinator.** `PATCH /v1/projects/{project_id}/automerge` sets `enabled` and `budgets` and needs a lead (`automerge.update`). `GET` needs a viewer. A budget is a metric name (`^[a-z0-9][a-z0-9_.-]{0,63}$`) and exactly one finite `max` or `min`, at most 50 per project. `zt automerge budgets [FILE]` reads `zentri.budgets.yml` (strict YAML, at most 1 MiB) and sends it. The coordinator never reads the file from a pull request. A change is serialized per project and audited as `automerge.update` with the metric names.
5. **CI reports values with its own scope.** `POST /v1/projects/{project_id}/budget-results` takes `{head_sha, metrics: [{name, value}]}` from an integration token with the new scope `budgets:report` (`budgets.report`), which no user or session token holds. `checks:read` cannot report, and `budgets:report` cannot check. A report holds at most 100 values, a commit at most 1000 (then 429 `budget_results_full`). Every value is kept. The verdict reads the worst value per metric: the highest for a `max`, the lowest for a `min`. Each report is audited as `budget.report` with its metric names. `integrations/github-check/budgets` is a composite action that sends a JSON file of values.
6. **Who may check.** `automerge.check` is allowed to `checks:read` integration tokens and to project viewers and above, as the merge check is. Session tokens get 403.
7. **Every verdict is audited** as `automerge.check` on the pull request, with the conclusion, the rules, the head SHA, the merge check's conclusion, whether the check was on, and the session.
8. **The summary carries only the coordinator's words.** Rules and reasons are fixed text. Paths and metric names are printed as code spans that cannot break out, and `@` cannot mention anyone. At most 100 reasons are listed, the rest counted, and the summary fits the merge check's 60,000-byte limit.
9. **CLI.** `zt automerge show | enable | disable | budgets [FILE] [--clear]`.

## Consequences

- A team can let low-risk work merge on its own, behind a check that fails closed on every unknown.
- The merge check and the eligibility check read separate snapshots. A claim can change between them. The next push or re-run sees it.
- The check must run after CI has reported. Until then it fails with `budget_missing`, and the team re-runs it or runs it on `workflow_run`.
- **Budgets guard against accidental regressions, not a hostile author.** The CI job that measures runs the pull request's code, which could report any number with the CI token. A pull request that touches `.github/` is not eligible, but code that runs in CI can still lie. The `risk` and `decision` rules and human review remain the defence against a hostile change.
- `budget_results` has no retention sweep yet. Its rows are small and capped per commit.
- Deferred:
  - The GitHub App runs the eligibility check only on `pull_request` events and on Re-run. It does not run it on `workflow_run`, which would need Actions read; a team that wants a run after CI uses the Action with `check: automerge` there.
  - In `ee/`: per-path rules and budgets, several agent reviewers, separation of duties.
- `make docs-gen` adds the routes to the API reference and `zt automerge` to the CLI reference.

## GitHub App

Added on 2026-12-06. With `-automerge-check true` (off by default) the App posts `zentri/automerge-eligible` next to `zentri/merge-check`.

1. It lists the pull request's files once and sends the same body to both routes, with the same `checks:read` token. A fork with a `zentri/` branch, a file list it cannot read, or one at GitHub's cap fails both check runs.
2. It never posts the coordinator's `summary`. The title, the text around the risk and merge-check result, and the budget table are the App's own. A metric name appears only when it matches `^[a-z0-9][a-z0-9_.-]{0,63}$`, and numbers are formatted by the App. Reasons go into a code block fenced past any backtick run.
3. A verdict other than success or failure, or a success that lists reasons, is a bad reply. Any coordinator error fails the check run, never neutral.
4. The App handles `check_run` `rerequested` for its two check names. It reruns only the check that was pressed, for the pull request whose head is still the check run's commit and whose base is this repository. It ignores a check run from another App when `-app-id` is set, which it always is, and ignores the eligibility check when the setting is off. GitHub lists no pull requests for a check run on a fork's commit, so Re-run on a fork does nothing; a push does.

## Alternatives considered

- **Let Zentri merge.** That needs a credential with write access to the repository, which ADR-0003 rules out, and it would duplicate what GitHub's auto-merge already does safely.
- **Read `zentri.budgets.yml` from the pull request.** The pull request could loosen its own budgets. Reading it from the base branch would be safer, but would need repository access the coordinator does not have.
- **Answer `neutral` when off.** GitHub counts neutral as passing, so a required check that is off would let everything through.
- **Score the signals and pass above a threshold.** A score lets several green signals outvote one red one, which force 2 forbids.
- **Keep only the latest report per metric.** A second run could replace a failing value with a passing one. Keeping every value and reading the worst makes a re-run only stricter.
- **Reuse `checks:read` for reporting.** One leaked token would then both report numbers and read verdicts. Separate scopes keep the reporting token useless for anything else.
