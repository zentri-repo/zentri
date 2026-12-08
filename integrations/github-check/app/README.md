# Zentri merge check GitHub App

`zentri-github-check` runs the Zentri merge check as a GitHub App (ADR-0008, 4.7). On each pull request it lists the changed files, asks the coordinator for a verdict, and creates a check run named `zentri/merge-check` on the head commit. Branch protection then requires that check.

Given a second token, it also opens the pull requests of factory runner runs (ADR-0019, D3). See [Runner pull requests](#runner-pull-requests).

The App runs outside the repository, so a user who can push to the base branch cannot weaken it. That makes it the stronger gate next to the Action (T11).

No App exists yet. The code is tested only against fakes of GitHub and of the coordinator.

## What the owner creates

Create a GitHub App under the organization that owns the repositories.

- **Webhook URL.** `https://<host>/webhook`, served through a TLS proxy (see below).
- **Webhook secret.** At least 16 bytes. Make one with `openssl rand -hex 32`.
- **Repository permissions.** Checks: read and write. Pull requests: read, or read and write if the App opens runner pull requests. Contents: read, only if the App opens runner pull requests, because GitHub refuses a pull request from a branch the App cannot read. Metadata: read, which GitHub requires. Nothing else.
- **Organization and account permissions.** None.
- **Events.** Pull request and Check run, and Pull request review if the App reports factory metrics. The App answers `ping` and ignores every other event. Check run makes the Re-run button work.
- **Where it can be installed.** Only on this account.

Then do the following.

1. Note the App ID.
2. Generate a private key and download its PEM file.
3. Install the App on the repositories to check.
4. Have a Zentri admin create one integration token with the `checks:read` scope, through `POST /v1/integration-tokens`. The token belongs to the organization, so it serves every project in the repo map. Save it to a file and run `chmod 600` on it.
5. Write the repo map.
6. In each repository's branch protection or ruleset, require the status check `zentri/merge-check` from this App.
7. To post the auto-merge eligibility check ([ADR-0022](../../../docs/adr/0022-automerge-eligibility.md)), pass `-automerge-check true`, turn auto-merge on in the project with `zt automerge enable`, and require `zentri/automerge-eligible` too. Then turn on GitHub's auto-merge for the repository.
8. To open runner pull requests, have the admin create a second integration token with the `runs:pr` scope, save it to its own file with `chmod 600`, and pass it as `-pr-token-file`.

## Configuration

Every setting is a flag or an environment variable. A flag wins over its variable. Secrets come only from files, never from a variable's value.

| Flag | Variable | Default | Meaning |
| --- | --- | --- | --- |
| `-app-id` | `ZENTRI_GITHUB_APP_ID` | none | The App ID. |
| `-private-key-file` | `ZENTRI_GITHUB_APP_PRIVATE_KEY_FILE` | none | The App's PEM private key, RSA of 2048 bits or more. |
| `-webhook-secret-file` | `ZENTRI_GITHUB_WEBHOOK_SECRET_FILE` | none | The webhook secret, on one line. |
| `-server` | `ZENTRI_SERVER` | none | The coordinator URL. |
| `-integration-token-file` | `ZENTRI_INTEGRATION_TOKEN_FILE` | none | A `zt_i_` integration token with `checks:read`. |
| `-repo-map-file` | `ZENTRI_GITHUB_REPO_MAP_FILE` | none | The repo map. |
| `-pr-token-file` | `ZENTRI_GITHUB_PR_TOKEN_FILE` | none | Optional. A `zt_i_` integration token with `runs:pr`. Given, the App opens runner pull requests. |
| `-poll-interval` | `ZENTRI_GITHUB_POLL_INTERVAL` | `20s` | The wait between polls for runner pull requests, from `5s` to `10m`. |
| `-automerge-check` | `ZENTRI_GITHUB_AUTOMERGE_CHECK` | `false` | `true` to also post `zentri/automerge-eligible` ([ADR-0022](../../../docs/adr/0022-automerge-eligibility.md)). |
| `-github-api-url` | `ZENTRI_GITHUB_API_URL` | `https://api.github.com` | The REST API base, such as `https://ghe.example.com/api/v3` for GitHub Enterprise Server. |
| `-addr` | `ZENTRI_GITHUB_CHECK_ADDR` | `127.0.0.1:8090` | The address to listen on. |

The App refuses to start when a setting is missing or wrong, and it names every problem at once.

- The key, the webhook secret, and the tokens must be regular files that others cannot read or write. Run `chmod 600` on each. Group read is allowed.
- The repo map must be a regular file that others cannot write.
- URLs must use `https`. Plain `http` is allowed only to a loopback host. A URL cannot hold a user, a query, or a fragment.
- Proxy variables such as `HTTPS_PROXY` are ignored, so a token reaches only the configured hosts. Redirects are never followed.

### Repo map

The repo map names each repository and its Zentri project ID. Names match without regard to case.

```json
{
  "repositories": {
    "acme/api": "0b5c4f3e-8d0a-4b8e-9a43-2f1f1f6f6c11",
    "acme/web": "1c6d5a4f-9e1b-4c9f-8b54-3a2a2a7a7d22"
  }
}
```

A pull request in a repository the map does not name gets no check run, and the App logs a warning. If branch protection requires the check there, the pull request stays blocked.

## Running it

```sh
go build -o bin/zentri-github-check ./integrations/github-check/app/cmd/zentri-github-check

ZENTRI_GITHUB_APP_ID=123456 \
ZENTRI_GITHUB_APP_PRIVATE_KEY_FILE=/etc/zentri/github-app.pem \
ZENTRI_GITHUB_WEBHOOK_SECRET_FILE=/etc/zentri/github-webhook.secret \
ZENTRI_SERVER=https://zentri.example.com \
ZENTRI_INTEGRATION_TOKEN_FILE=/etc/zentri/integration.token \
ZENTRI_GITHUB_REPO_MAP_FILE=/etc/zentri/repos.json \
bin/zentri-github-check
```

The binary is not part of `make build` or of a release yet.

It listens on `127.0.0.1:8090` and serves two paths.

- `POST /webhook` takes GitHub deliveries.
- `GET /healthz` answers `ok`.

Put a TLS proxy in front of it, such as Caddy or nginx, and expose only `/webhook`. It logs JSON to stderr. It never logs a request body, a token, the JWT, or the webhook secret. `SIGINT` or `SIGTERM` stops new deliveries and polls, and waits for running checks and the pull request in hand.

## How a delivery is handled

1. A body over 25 MiB gets 413.
2. A missing, malformed, or wrong `X-Hub-Signature-256` gets 401. The App checks the signature over the raw body, in constant time, before it parses anything.
3. `ping` gets 200. Any event other than `pull_request`, `pull_request_review`, and `check_run` gets 200 and is ignored.
4. The actions `opened`, `synchronize`, `reopened`, and `ready_for_review` run the check. With `-pr-token-file`, any `pull_request` action on a run pull request is also reported first (see [Factory metrics](#factory-metrics)). Other actions get 200 and are ignored.
5. A payload with a bad repository name, pull request number, ref, commit SHA, or installation ID gets 400.
6. A `check_run` with the action `rerequested` on `zentri/merge-check`, or on `zentri/automerge-eligible` when that check is on, reruns that one check. The check run must come from this App and name a pull request of this repository whose head is still its commit. Otherwise the App answers 200 and does nothing. GitHub names no pull request for a commit on a fork, so Re-run there does nothing; push instead.
7. The App answers 202 and runs the check in the background, because GitHub waits only 10 seconds for an answer. It runs at most 4 checks at once. A delivery past that gets 503, and no check run.

The check itself works as follows.

1. A pull request from a fork whose head branch starts with `zentri/` fails. A fork cannot stand in for a Zentri session.
2. The App asks GitHub for an installation token, narrowed to the one repository and to checks write and pull requests read. It caches the token until 5 minutes before it expires.
3. It lists the changed files, 100 per page. The old path of a renamed file counts too. A pull request that reaches GitHub's cap of 3000 files fails, because the list may be incomplete.
4. It posts the files to `POST /v1/projects/{project_id}/merge-check` and turns the verdict into the check run. Findings appear in a code block, so a file name cannot inject Markdown.
5. With `-automerge-check true`, it posts the same files to `POST /v1/projects/{project_id}/automerge-check` and creates `zentri/automerge-eligible`. The App writes that check run's words itself: a title, the merge-check result and risk, a table of budgets with their limit and worst reported value, and the failed rules in a code block. It never posts the coordinator's summary.

## When the check cannot run

The check run fails when the App cannot list the files, or when the coordinator refuses the call, sends a bad reply, or does not answer after two retries. It never sets `neutral`, because GitHub counts a neutral check as passing a required check.

To run the check again, push a commit, press Re-run on the check, or redeliver the webhook from the App's advanced settings. The eligibility check fails until CI has reported every budget for the head commit, so press Re-run on it once CI is done.

## Runner pull requests

With `-pr-token-file`, the App polls the coordinator every `-poll-interval` for pull requests of runner runs that finished `done` or `needs_human` with their branch. The coordinator never calls the App. For each leased row the App does the following.

1. It checks that the branch is the session's own, `zentri/<slug>-<last 8 characters of the session ID>`. Any other branch fails the row.
2. It looks up the one repository the repo map names for the row's project. A project that no repository or several map to is retried, so a fix to the map takes effect.
3. It finds the App's installation on that repository, and asks for an installation token narrowed to the repository and to pull requests write, contents read, and metadata read.
4. If the branch already has a pull request, open or closed, it reports that one. Otherwise it opens one from the branch onto the default branch, with the coordinator's title and report body, as a draft when the coordinator says so, and with maintainers unable to push to the branch.
5. It acks the row `opened` with the number and URL, `failed` when GitHub refuses with 422, or `retry` for any other error. The coordinator retries after 1 minute, doubling up to 1 hour, and gives up after 12 attempts. The intent's owner gets the link as the notice `run_pr_opened`.

## Factory metrics

With `-pr-token-file`, the App also reports what happens to run pull requests, for the factory section of `zt stats` ([ADR-0025](../../../docs/adr/0025-factory-metrics.md)). It uses the same `runs:pr` token and needs no new permission. Subscribe the App to the **Pull request review** event for review numbers.

1. It reports only a pull request whose head is a run branch (`zentri/<slug>-<8 hex>`) in the same repository, in a repository the map names. A fork's head, any other branch, and an unmapped repository are not reported.
2. After every `pull_request` action it posts the state to `POST /v1/integrations/github/pull-requests/events`: GitHub's `updated_at`, `closed_at`, `merged_at`, whether `auto_merge` is set, whether the merger's account is a `User` or a bot, and the ready time for `opened` (not a draft) and `ready_for_review`.
3. After a `pull_request_review` with the action `submitted` or `dismissed`, by an account of type `User`, it posts the review's ID, state, and `submitted_at`. A pending review, an edit, and a bot's review are not reported.
4. It sends no login, title, body, comment, or label. A payload missing a time or ID gets 400 for a review; for a `pull_request` the event is not reported and the check still runs.
5. The report runs in the background within the in-flight cap, before the check. The coordinator answers 404 for a pull request it did not queue, and the App logs that at info and moves on. Redelivering a webhook is safe: the coordinator applies events in GitHub's order and ignores repeats.
