<!-- SPDX-License-Identifier: Apache-2.0 -->

# Merge check

How a pull request is checked against Zentri's coordination state, as of M5 slice A. The design is in [ADR-0008](../adr/0008-sandbox-launcher-and-merge-check.md), section 4, and the `decision` rule in [ADR-0009](../adr/0009-questions-decisions-approvals.md), section 4, item 4. Setup is in [`integrations/github-check`](../../integrations/github-check/README.md).

## Parts

- **`server/internal/mergecheck`.** `Decide` is a pure function from facts to a verdict. The service loads those facts in one `REPEATABLE READ`, `READ ONLY` transaction: the session the branch names, its intent and the intent it matched, every claim row of the session, the session's high-risk decisions that are proposed or rejected, and the active claims of other sessions on the changed paths.
- **`POST /v1/projects/{project_id}/merge-check`.** Action `merge_check.run`. Any user of the org, or an integration token with `checks:read`. Session tokens get 403. It writes nothing and audits nothing.
- **The Action** (`integrations/github-check/action.yml` and `check.sh`). A job in the repository's workflow on `pull_request_target`. The job is the check.
- **The App** (`integrations/github-check/app`, command `zentri-github-check`). A webhook server outside the repository. It creates a check run named `zentri/merge-check`.

The Action and the App send the same request and read the same verdict.

## A check through the Action

```mermaid
sequenceDiagram
  participant GH as GitHub
  participant A as check.sh (base-branch workflow)
  participant C as Coordinator
  participant DB as Postgres
  GH->>A: pull_request_target event file
  A->>A: validate fields, refuse a fork branch under zentri/
  A->>GH: GET /pulls/{n}/files, 100 per page, at most 3000 files
  A->>A: fail closed on a short listing
  A->>C: POST merge-check with the checks:read token
  C->>C: validate refs, SHA, paths
  C->>DB: one read-only snapshot
  C->>C: Decide(facts)
  C-->>A: conclusion, summary, findings
  A->>GH: job summary, exit 0 or 1
```

The App runs the same steps from a signed `pull_request` webhook. It checks the signature before it parses the body, and it reports through the Checks API with an installation token narrowed to one repository.

## Rules

| Rule | Fails when | Applies to |
| --- | --- | --- |
| `session` | A `zentri/` branch names no session of the project, or more than one | Session branches |
| `unclaimed` | The session has no claim row, live, released, or expired, on a changed path | Session branches |
| `held` | Another session holds a live claim on a changed path | Every branch |
| `duplicate` | The session's intent ran anyway over an `active_duplicate` match that is still active | Session branches |
| `decision` | The session has a high-risk decision that is `proposed`, or `rejected` with no accepted decision of the same session superseding it. The finding names the decision by ID only, since its title is agent text | Session branches |

A branch outside `zentri/` is checked for `held` only, and the summary says so. A coordinator error fails the check. It never passes it.

## Auto-merge eligibility

`POST /v1/projects/{project_id}/automerge-check` takes the same request, runs this check, and adds the rules of [ADR-0022](../adr/0022-automerge-eligibility.md): the check is on, the session's report says `risk: low` with no high-risk decision, no overlap notice, and nothing needing attention, the pull request leaves `zentri.budgets.yml` and `.github/` alone, and every budget holds on the worst value CI reported. Any one failing rule fails it. Off, it fails with `disabled`. The Action runs it with `check: automerge` as a separate required check.

## Limits

- At most 3000 paths, each relative, at most 4096 bytes, with no `.` or `..` segment. Refs are at most 255 bytes. The head SHA is 40 or 64 hex characters. The body is at most 1 MiB.
- At most 100 findings, with the rest counted in `findings_omitted`. The summary is at most 60000 bytes, under GitHub's 65535-character cap.
- A verdict is a snapshot. A PR that passed stays green after another session claims one of its files, until the next push or a re-run (T36 in the [threat model](../plan/THREAT_MODEL.md)).
