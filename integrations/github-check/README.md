# GitHub merge check

The merge check fails a pull request that breaks Zentri's coordination (ADR-0008, section 4). It comes in two forms.

- **The Action** in this directory runs as a job in the repository's own workflow, with the job's `GITHUB_TOKEN`. It needs no App. This page covers it.
- **The GitHub App** in [`app/`](app/README.md) runs outside the repository. It is the stronger gate, since a user who can push to the base branch can edit a workflow but not the App.

## What the check decides

The Action lists the pull request's files and sends them to `POST /v1/projects/{project_id}/merge-check`. The coordinator answers from its own state. The check fails on any of these.

- **session.** The branch is under `zentri/` but does not name exactly one session of the project. A session branch is `zentri/<slug>-<id8>`, where `<id8>` is the end of the session ID.
- **unclaimed.** The session never claimed a changed file. Released and expired claims count.
- **held.** Another session holds a live claim on a changed file.
- **duplicate.** The session's intent was registered as a duplicate and ran anyway, and the intent it matched is still active.

A branch outside `zentri/`, such as one a person pushed, is checked for `held` only. A rename sends both its old and its new path.

The Action also fails, without asking the coordinator, when the pull request comes from a fork but its branch is under `zentri/`, when it changes more than 3000 files, or when GitHub lists fewer files than the pull request counts.

The verdict goes to the job summary. The job exits 1 when the check fails or cannot run.

## Setup

1. Have a Zentri admin create an integration token with the `checks:read` scope. It is the only scope the check needs. The token belongs to the organization, so one token serves every project.

   ```sh
   umask 077
   printf 'Authorization: Bearer %s\n' "$(cat ~/zentri-admin-token)" >admin.headers
   curl -sS -H @admin.headers -H 'Content-Type: application/json' \
     -d '{"label":"github-merge-check","scope":"checks:read"}' \
     https://zentri.example.com/v1/integration-tokens | jq -r .token >check-token
   rm admin.headers
   ```

2. In the repository settings, add these under Secrets and variables, then Actions.

   | Kind | Name | Value |
   | --- | --- | --- |
   | Secret | `ZENTRI_CHECK_TOKEN` | The `zt_i_` token from step 1. |
   | Variable | `ZENTRI_URL` | The coordinator's base URL, such as `https://zentri.example.com`. |
   | Variable | `ZENTRI_PROJECT_ID` | The project's ID, from `GET /v1/projects`. |

3. Add the workflow below to the default branch.
4. In the branch protection rule or ruleset for each protected branch, require the status check `zentri merge check`. Without this the job is only advice: a failing check does not block a merge.

## The workflow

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

While `zentri-repo/zentri` is private, a workflow in another repository can use the action only after the owner allows access under the repository's Actions settings. The other way is to copy `action.yml` and `check.sh` into the repository, check out the base branch with `actions/checkout`, add `contents: read`, and use the local path.

## Why `pull_request_target`

The job needs the secret, and GitHub gives secrets to `pull_request_target` runs even for forks. Such a run uses the workflow and the action from the base branch, not from the pull request. So a pull request cannot change the check that judges it.

That holds only while the workflow never runs code from the pull request. Do not add `actions/checkout` with the pull request's ref, and do not run its scripts. The action reads the event and calls two APIs. It never checks out the pull request.

The trust ends at the base branch. Anyone who can push to it, or merge a pull request that edits the workflow, can weaken the check. Protect the workflow file with CODEOWNERS, or use the App, which lives outside the repository.

## When claims change

The check reads claims when it runs. A pull request that failed because another session held a file passes once that session ends, but only after the check runs again. Push a commit or re-run the job.

## Security notes

- Every value from the event and from the coordinator travels through the environment and files, never through the script text.
- Tokens reach `curl` through header files that only the runner user can read. They never appear in argv, the log, or the summary. `curl` follows no redirects and reads no `~/.curlrc`.
- The summary quotes branch and path names from the pull request. The script turns workflow commands off while it prints them, and the coordinator renders them as code spans.
- The coordinator URL must be https. Plain http is allowed only on a loopback host, as with `zt`.
- The check writes nothing in Zentri. A session token cannot call it, so an agent cannot probe its own gate.

## Testing

`scripts/e2e-m4.sh` runs `check.sh` against a local coordinator and a fake GitHub API, through the collision scenario of ADR-0008, section 5.
