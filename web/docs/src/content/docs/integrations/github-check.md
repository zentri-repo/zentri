---
title: GitHub merge check
description: Block a pull request whose files its Zentri session never claimed, that another session holds, or that skips a required decision.
sidebar:
  order: 2
---

The merge check is the last of Zentri's [three catches](/concepts/three-catches/). It asks the coordinator whether a pull request may merge, and fails when the pull request breaks the coordination rules. It is the only catch that a shell write, a skipped commit hook, or an agent without hooks cannot get past, provided branch protection requires it.

The check comes in two forms. Both send the same request and read the same verdict.

| Form | Where it runs | Status name | State |
| --- | --- | --- | --- |
| The Action | A job in the repository's own workflow | `zentri merge check` | Tested end to end against a local coordinator and a fake GitHub API. |
| The GitHub App | A server you run outside the repository | `zentri/merge-check` | Run on one private test repository. Tested against fakes. |

The design is in ADR-0008, section 4. The `decision` rule comes from ADR-0009. The repository's `docs/architecture/merge-check.md` describes the internals.

## How it works

1. GitHub tells the check about a pull request.
2. The check lists the pull request's changed files through the GitHub API.
3. It sends the branch and the files to `POST /v1/projects/{project_id}/merge-check`.
4. The coordinator reads its own state in one read-only snapshot and returns a verdict: `success` or `failure`, a Markdown summary, and the findings.
5. The Action fails its job, or the App sets its check run to `failure`, when any rule holds.

The coordinator decides from its own records. The caller sends only the branch, the base, the head commit, the pull request number, and the paths. A rename sends both its old and its new path.

### Rules

A session branch is named `zentri/<slug>-<id8>`, where `<id8>` is the end of the session ID. `zt start` creates it.

| Rule | Fails when | Applies to |
| --- | --- | --- |
| `session` | A `zentri/` branch names no session of the project, or more than one, or does not have that shape. | Session branches |
| `unclaimed` | The session never claimed a changed file. Released and expired claims count as claimed. | Session branches |
| `held` | Another session holds a live claim on a changed file. | Every branch |
| `duplicate` | The session's intent was registered as a duplicate, ran anyway, and the intent it matched is still active. | Session branches |
| `decision` | The session has a high-risk decision that is still proposed, or was rejected and no accepted decision of the same session supersedes it. | Session branches |

A branch outside `zentri/`, such as one a person pushed, is checked for `held` only, and the summary says so. A coordinator error fails the check. It never passes it.

### Who can call it

- Any user of the organization, or an integration token with the `checks:read` scope.
- A session token gets 403. An agent cannot probe its own gate.
- The call writes nothing in Zentri.

## Set up the Action

1. Have a Zentri admin create an integration token with the `checks:read` scope. It is the only scope the check needs. The token belongs to the organization, so one token serves every project.

   ```sh
   zt admin integration-token github-merge-check --scope checks:read --out check-token
   ```

   `zt` writes the token to the file with mode `0600` and never prints it.

2. In the repository's settings, under Secrets and variables, then Actions, add these:

   | Kind | Name | Value |
   | --- | --- | --- |
   | Secret | `ZENTRI_CHECK_TOKEN` | The `zt_i_` token from step 1. |
   | Variable | `ZENTRI_URL` | The coordinator's base URL, such as `https://zentri.example.com`. |
   | Variable | `ZENTRI_PROJECT_ID` | The project's ID, from `GET /v1/projects`. |

3. Add the workflow below to the default branch.
4. In the branch protection rule or ruleset for each protected branch, require the status check `zentri merge check`.

:::caution
Without step 4 the check is only advice. A failing job does not block a merge until branch protection requires it.
:::

### The workflow

Save this as `.github/workflows/zentri-merge-check.yml`. Pin the action to a full commit SHA.

```yaml
name: zentri merge check

on:
  pull_request_target:
    types: [opened, synchronize, reopened, ready_for_review]

# The job reads the pull request's file list and nothing else.
permissions:
  pull-requests: read

concurrency:
  group: zentri-merge-check-${{ github.event.pull_request.number }}
  cancel-in-progress: true

jobs:
  check:
    name: zentri merge check
    runs-on: ubuntu-latest
    timeout-minutes: 5
    steps:
      - uses: zentri-repo/zentri/integrations/github-check@<full commit sha>
        with:
          url: ${{ vars.ZENTRI_URL }}
          project-id: ${{ vars.ZENTRI_PROJECT_ID }}
          token: ${{ secrets.ZENTRI_CHECK_TOKEN }}
```

The job's `name` is the status you require in step 4.

| Input | Required | Meaning |
| --- | --- | --- |
| `url` | Yes | The coordinator's base URL. It must be https, or http on a loopback host. |
| `project-id` | Yes | The Zentri project ID. |
| `token` | Yes | The `checks:read` integration token. Pass it from a secret. |
| `check` | No | `merge` (the default) or `automerge`. See [auto-merge eligibility](#auto-merge-eligibility). |
| `github-token` | No | A token that can read the pull request's files. Defaults to the job's `GITHUB_TOKEN`, which is enough with `pull-requests: read`. |

The action is a composite step that runs `check.sh`. The inputs reach the script as `ZENTRI_URL`, `ZENTRI_PROJECT_ID`, `ZENTRI_TOKEN`, and `GITHUB_TOKEN` in its environment, never in the script text.

While the Zentri repository is private, a workflow in another repository can use the action only after the owner allows access in the repository's Actions settings. You can instead copy `action.yml` and `check.sh` into your repository, check out the base branch with `actions/checkout`, add `contents: read`, and use the local path.

### What you see

The verdict goes to the job summary. On success the log ends with:

```text
Zentri merge check passed.
```

On failure the job exits 1 and logs this annotation, and the summary lists each finding:

```text
The merge check failed. The job summary lists why.
```

The job also exits 1 when the check cannot run, for example when the coordinator does not answer.

The Action fails without asking the coordinator in three cases: the pull request comes from a fork but its branch is under `zentri/`, it changes more than 3000 files, or GitHub lists fewer files than the pull request counts.

### Why `pull_request_target`

The job needs the secret. GitHub gives secrets to `pull_request_target` runs, even for forks, and such a run uses the workflow and the action from the base branch, not from the pull request. So a pull request cannot change the check that judges it.

That holds only while the workflow never runs code from the pull request. Do not add `actions/checkout` with the pull request's ref, and do not run its scripts. The action reads the event and calls two APIs. It never checks out the pull request.

The trust ends at the base branch. Anyone who can push to it, or merge a pull request that edits the workflow, can weaken the check. Protect the workflow file with CODEOWNERS, or use the App, which lives outside the repository.

## Auto-merge eligibility

A second check, `zentri/automerge-eligible`, says whether a pull request may merge without a person ([ADR-0022](https://github.com/zentri-repo/zentri/blob/main/docs/adr/0022-automerge-eligibility.md)). Zentri never merges. You make the check required and turn on GitHub's native auto-merge, and GitHub merges once every required check passes.

The check is off by default. Off, it still computes its verdict and always fails, so you can watch what it would say first. It never answers neutral, because GitHub counts a neutral check as passing. A lead turns it on:

```sh
zt automerge enable --project web
zt automerge budgets zentri.budgets.yml --project web
zt automerge show --project web
```

It passes only when every rule holds. One failing rule fails it, and no other rule can outvote it:

| Rule | Fails when |
| --- | --- |
| `disabled` | No lead has turned the check on. |
| `merge_check` | The merge check fails. |
| `session` | The branch has no Zentri session. |
| `risk` | The pull request report says `risk: high`. |
| `decision` | The session has a high-risk decision, in any status. |
| `overlap` | The session has any overlap notice. |
| `attention` | The report lists anything to settle, such as a session that is not `done` or an open question. |
| `protected_path` | The pull request changes `zentri.budgets.yml` or anything under `.github/`. |
| `budget_missing` | CI reported no value for a budget's metric on the head commit. |
| `budget_exceeded` | The worst reported value breaks a budget. |

### Budgets

`zentri.budgets.yml` names a metric and exactly one of `max` or `min`:

```yaml
budgets:
  - metric: bundle_kb
    max: 250
  - metric: coverage_pct
    min: 80
```

The coordinator keeps the budgets a lead set. It never reads them from the pull request, so a pull request cannot loosen its own limits, and one that edits the file is not eligible.

CI reports what it measured for the head commit with a `budgets:report` integration token, through the `budgets` action:

```yaml
      - uses: zentri-repo/zentri/integrations/github-check/budgets@<full commit sha>
        with:
          url: ${{ vars.ZENTRI_URL }}
          project-id: ${{ vars.ZENTRI_PROJECT_ID }}
          token: ${{ secrets.ZENTRI_BUDGETS_TOKEN }}
          metrics-file: metrics.json   # {"bundle_kb": 240.5, "coverage_pct": 81}
```

Every value is kept, and the check reads the worst one for each metric, so a second, better report cannot hide a worse one. A commit holds at most 1000 values, and one report at most 100.

### The workflow

Add a second job to the merge check workflow, with `check: automerge` and its own name, and make that name a required status too:

```yaml
  automerge:
    name: zentri automerge eligible
    runs-on: ubuntu-latest
    timeout-minutes: 5
    steps:
      - uses: zentri-repo/zentri/integrations/github-check@<full commit sha>
        with:
          check: automerge
          url: ${{ vars.ZENTRI_URL }}
          project-id: ${{ vars.ZENTRI_PROJECT_ID }}
          token: ${{ secrets.ZENTRI_CHECK_TOKEN }}
```

Run it after CI has reported, for example on `workflow_run` of your CI workflow, or re-run it once CI finishes. Every verdict is audited as `automerge.check`, and every report as `budget.report`.

A budget catches an accidental regression, not a hostile author: the CI that measures runs the pull request's code, and that code could report any number. Keep high-risk paths behind the `risk` rule and human review.

## The GitHub App

The App, `zentri-github-check`, is a webhook server that runs outside the repository. It is the stronger gate: a person who can push to the base branch can edit a workflow, but not the App. It creates a check run named `zentri/merge-check`.

:::note[You register and run it yourself]
There is no public App to install. The binary is not part of `make build` or a release. Build it yourself:

```sh
go build -o bin/zentri-github-check ./integrations/github-check/app/cmd/zentri-github-check
```

:::

Register the App under the organization that owns the repositories with these settings:

- **Webhook URL.** `https://<host>/webhook`, served through a TLS proxy.
- **Webhook secret.** At least 16 bytes. Make one with `openssl rand -hex 32`.
- **Repository permissions.** Checks: read and write. Pull requests: read. Metadata: read. Nothing else, unless the App also opens the pull requests of [factory runner](/guides/factory-runner/) runs. Then it needs Pull requests: read and write, and Contents: read.
- **Events.** Pull request and Check run. Check run makes the Re-run button work. Add Pull request review if the App reports factory metrics.

Install it on the repositories to check, have an admin create one `checks:read` integration token, and require the status check `zentri/merge-check` in branch protection.

Every setting is a flag or an environment variable. A flag wins. Secrets come only from files that others cannot read, never from a variable's value.

| Variable | Default | Meaning |
| --- | --- | --- |
| `ZENTRI_GITHUB_APP_ID` | none | The App ID. |
| `ZENTRI_GITHUB_APP_PRIVATE_KEY_FILE` | none | The App's PEM private key, RSA of 2048 bits or more. |
| `ZENTRI_GITHUB_WEBHOOK_SECRET_FILE` | none | The webhook secret, on one line. |
| `ZENTRI_SERVER` | none | The coordinator URL. |
| `ZENTRI_INTEGRATION_TOKEN_FILE` | none | The `zt_i_` integration token with `checks:read`. |
| `ZENTRI_GITHUB_REPO_MAP_FILE` | none | The repo map. |
| `ZENTRI_GITHUB_API_URL` | `https://api.github.com` | The REST API base. Use `https://<host>/api/v3` for GitHub Enterprise Server. |
| `ZENTRI_GITHUB_CHECK_ADDR` | `127.0.0.1:8090` | The address to listen on. |
| `ZENTRI_GITHUB_AUTOMERGE_CHECK` | `false` | `true` to also post `zentri/automerge-eligible`. |

The repo map names each repository and its Zentri project:

```json
{
  "repositories": {
    "acme/api": "0b5c4f3e-8d0a-4b8e-9a43-2f1f1f6f6c11"
  }
}
```

A pull request in a repository the map does not name gets no check run. If branch protection requires the check there, the pull request stays blocked.

The App serves `POST /webhook` and `GET /healthz`. It checks the webhook signature before it parses the body, answers 202, and runs the check in the background. It runs at most 4 checks at once and answers 503 past that. It never sets the check to `neutral`, because GitHub counts a neutral check as passing.

## Limitations

- **A verdict is a snapshot.** A pull request that passed stays green after another session claims one of its files, until the next push or a re-run. A pull request that failed because another session held a file passes only after that session ends and the check runs again. Push a commit or re-run the job.
- **Re-run does nothing for a fork.** GitHub names no pull request for a commit on a fork, so the App cannot tell which one to check. Push a commit instead.
- **The base branch is trusted.** Whoever can change the workflow on the base branch can weaken the Action.
- **At most 3000 changed paths**, 100 findings in the reply (the rest are counted), and a 60000-byte summary.
- **Little real GitHub.** The App has checked and opened pull requests on one private test repository. The Action has run only in `scripts/e2e-m4.sh`, against a fake GitHub API.

## Related pages

- [The three catches](/concepts/three-catches/) and [File claims](/concepts/file-claims/)
- [Questions and decisions](/concepts/questions-and-decisions/) for the `decision` rule
- The [HTTP API reference](/reference/http-api/), for `POST /v1/projects/{project_id}/merge-check`, `/automerge-check`, `/budget-results` and `POST /v1/integration-tokens`
- [Agents](/agents/) for what each agent kit can and cannot enforce
- [Hardening](/self-hosting/hardening/)
