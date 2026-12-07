# 0008. Sandbox launcher, merge check, and M4 enforcement

- Status: Accepted. M4 built it in the slice order under [Slices](#slices), as amended in [As built](#as-built). The Go SDK prototype (3.12) is not built. No vendor agent has run in a sandbox. The stub agent ran in a real sandbox on macOS and on GitHub's `ubuntu-latest`.
- Date: 2026-11-29
- Deciders: owner (approved M4 work on 2026-11-29; `/metrics` token approved 2026-11-24)

## Context

M4 turns the advisory parts of M3 into enforcement. Four things are missing.

1. Agents run on the host. `local-dev` gives no isolation, so an agent can edit its own hooks, read every file the user can, and reach any host.
2. Nothing gates a merge. The pre-commit hook warns and `--no-verify` skips it (ADR-0007, 9.4). ADR-0004 names the GitHub merge check as the real gate.
3. `/metrics` takes no token (ADR-0005, 10). That is safe only while the coordinator listens on loopback.
4. Operators have no single command that says what is wrong with their setup.

ADR-0004 chose OpenShell and drove it through its CLI. ADR-0007 deferred three sandbox parts to M4. These are the token as a file outside the workspace (3.5), kits as managed config (8.2), and `zt upload` into the sandbox (13.1).

### What ran here

On 2026-11-29, OpenShell v0.1.10 ran on this machine. The machine is macOS 15.7.9 on arm64 with Docker Desktop 29.3.0 (`DOCKER_CONTEXT=desktop-linux`). The gateway ran as a host process with the Docker driver in bridge mode, and with TLS off on 127.0.0.1. All of the following is measured.

- A sandbox starts in about 4 s once its images are cached. It runs as uid 1000 (`ubuntu`), with `NoNewPrivs` set and seccomp in filter mode. PID 1 is the OpenShell supervisor.
- The workdir and `HOME` are `/sandbox`, not `/workspace`. ADR-0004 and ADR-0007 13.1 assumed `/workspace`.
- Egress is denied by default. A rule for `host.openshell.internal:18999`, scoped to one binary, reached a server bound to 127.0.0.1 on the host. Another host port and `example.com:443` were denied.
- `filesystem_policy` applies through Landlock with `compatibility: hard_requirement`. A path listed as `read_only` cannot be written, even in a directory the image gave to uid 1000.
- `openshell sandbox upload` runs as the sandbox user, after Landlock applies. An upload into a `read_only` path fails with "Permission denied". An upload into a `read_write` path keeps mode `0600`. Uploading directory `X` to a destination that does not exist creates `<dest>/X`.
- `--env` on `sandbox create` reaches the main process and every `sandbox exec`. A process cannot read another process's `/proc/<pid>/environ`, even under the same uid.
- `--upload` cannot be combined with a trailing command. `sandbox create --detach -- <cmd>` can.
- `openshell policy lint` works offline.
- The default `nvcr.io/nvidia/base/ubuntu:24.04` image has no `curl`.

### Versions targeted

Checked on 2026-11-29.

| Component | Version or shape | Source |
| --- | --- | --- |
| OpenShell CLI and gateway | v0.1.10 (2026-11-24) is the latest release. A `dev` pre-release also exists and is not targeted. Assets exist for `aarch64-apple-darwin`, `x86_64-unknown-linux-musl` (CLI), and `x86_64-unknown-linux-gnu` (gateway), each with a `*-checksums-sha256.txt`. Filesystem and process policy are static. Network policy changes live with `openshell policy update`. Docker mounts need gateway-side `allow_driver_config` or `enable_bind_mounts`. | [releases](https://github.com/NVIDIA/OpenShell/releases/tag/v0.1.10), [docs at v0.1.10](https://github.com/NVIDIA/OpenShell/tree/v0.1.10/docs), local runs above |
| OpenShell images | `quay.io/ai-openshell/supervisor:0.1.10`, `quay.io/ai-openshell/sandbox:0.1.10`, base `nvcr.io/nvidia/base/ubuntu:24.04` | Pulled by the gateway on 2026-11-29 |
| OpenShell Go SDK | Moved to `github.com/ai-openshell/sdk-go`. Tags track the core (v0.1.10). It stays below v1 and its README lists intentional source-incompatible changes. It ships a fake client. | [repo](https://github.com/ai-openshell/sdk-go), README "Migrating from v0.0.101" |
| GitHub webhooks | `X-Hub-Signature-256` is `sha256=` plus the hex HMAC-SHA256 of the raw body under the webhook secret. Compare in constant time. `X-Hub-Signature` (SHA-1) is legacy. | [Validating webhook deliveries](https://docs.github.com/en/webhooks/using-webhooks/validating-webhook-deliveries) |
| GitHub Checks API | "To create a check run, you must use a GitHub App." `name` and `head_sha` are required. `output.summary` and `output.text` hold at most 65535 characters. At most 50 annotations go in one request. | [Check runs](https://docs.github.com/en/rest/checks/runs) |
| GitHub Actions hardening | Avoid `pull_request_target` unless needed, and never check out untrusted code under it. Pass untrusted values through `env:`, never `${{ }}` inside `run:`. Give `GITHUB_TOKEN` read-only by default. Pin actions to full commit SHAs. | [Secure use reference](https://docs.github.com/en/actions/reference/security/secure-use) |
| GitHub OIDC | Issuer `https://token.actions.githubusercontent.com`. Claims include `repository`, `repository_id`, `ref`, `sha`, `event_name`, `job_workflow_ref`, and `aud`. | [OpenID Connect](https://docs.github.com/en/actions/concepts/security/openid-connect) |

## Decision

### 1. `/metrics` needs a token beyond loopback

1. The coordinator decides once, at start-up, from its listen address. A host of `127.0.0.1`, `::1`, or `localhost` is loopback. An empty host, `0.0.0.0`, `::`, or any other address is not.
2. On loopback `/metrics` stays public, as ADR-0005 decided.
3. Beyond loopback it takes a bearer token through the usual `authenticate()`, and the route gets an action, `metrics.read`. An admin user token passes. So does an integration token with the new scope `metrics:read`. Prometheus sends it with `authorization.credentials_file`.
4. Inside the Compose stack the server listens on `:8080`, so Compose deployments now need a metrics token. Compose still publishes the port on 127.0.0.1 only.

### 2. `zt doctor`

`zt doctor [--json]` runs local checks and prints one line per check, with `ok`, `warn`, or `fail` and a hint. It exits 1 when any check fails. Warnings do not fail it. The checks are these.

- The config file parses, and its server URL passes `client.CheckServer`.
- The credential file and session token files are `0600`, in a `0700` directory.
- The coordinator answers `/healthz` and `/readyz`, its version is reported, and the stored user token works on `/v1/me`. The embedder mode is reported when the coordinator exposes it.
- git is present at 2.31 or later, for `GIT_CONFIG_COUNT`.
- tmux is present, for `local-dev`.
- Each agent binary on `PATH` is compared with the version its kit targets. A missing agent is a warning. Claude Code before 2.1.295 is a failure.
- docker answers on the current context, and `openshell --version` is at least v0.1.10. Both are warnings when missing, because only the `openshell` launcher needs them.

No output carries a token. The JSON is `{"checks":[{"name","status","detail","hint"}],"ok":bool}`, and every string passes the CLI's token redactor before it prints.

### 3. The `openshell` launcher

The launcher implements `pkg/launcher.Launcher` and drives the CLI with an argv. It refuses OpenShell before v0.1.10. `zt start --launcher openshell` selects it, then `ZENTRI_LAUNCHER`, then `launcher` in the config file. The default stays `local-dev`, because the sandbox needs a gateway the user runs. `local-dev` keeps its `INSECURE` banner.

1. **Host side.** The launcher creates the same worktree and branch `zentri/<slug>-<id8>` as `local-dev`. It never uploads the worktree itself. A linked worktree's `.git` file points at the host repo. Instead it uploads `git bundle create` of the branch, and the sandbox clones it into `/sandbox/<repo>`.
2. **Sandbox create.** `openshell sandbox create --name zentri-<id8> --from zentri-agent-<agent>:<version> --policy <rendered> --detach --no-tty [--provider <name>]... --env K=V... -- zentri sandbox run --session <id> -- <agent argv>`. `zentri sandbox run` is the main process. It waits up to 60 s for `/tmp/zentri/ready`, which the launcher uploads last. Then it clones the bundle, writes `.zentri/.gitignore`, starts the heartbeat in-process, and starts the agent in a tmux session. It exits when the agent exits.
3. **Session token.** The token goes in a file, uploaded to `/var/lib/zentri/session.token` with mode `0600`. The image creates `/var/lib/zentri` as `0700`, owned by uid 1000, and the policy makes it `read_write`. Only `ZENTRI_SESSION_TOKEN_FILE` goes through `--env`. The launcher refuses any `--env` value that looks like a token. The agent can still read the file, as ADR-0007 3.3 accepts.
4. **Managed kits.** Each image renders its kit at build time from the kits embedded in `zentri` (`zentri kit render --target sandbox`) into root-owned paths under `/etc`. These are `/etc/claude-code/managed-settings.json` with the hooks and `allowManagedHooksOnly`, `/etc/claude-code/managed-mcp.json`, `/etc/codex/requirements.toml`, and `/etc/opencode`. The policy lists `/etc` as `read_only`. Nothing from the kit goes into `/sandbox`.
5. **`edits_fail_open`.** The launcher passes `ZENTRI_EDITS_FAIL_OPEN` with `--env` at create time. The supervisor sets it on the main process, and the agent's harness and its hooks inherit it. In sandbox mode the hook reads only this variable and ignores any state file. Per-project values cannot be baked into an image, and an upload cannot reach a `read_only` path. The agent can set the variable for a new child process, but not for the harness that runs its hooks. That gains nothing a shell write does not already give, and the merge check catches both.
6. **Policies.** `sandbox/openshell/policies/<agent>.yaml` holds one template per agent. The launcher fills in the coordinator host and port and the git remote host, and writes the result to a private temp file. Egress is denied by default. The coordinator endpoint is allowed for `/usr/local/bin/zentri` only, and the vendor endpoints for the agent binary only. The git remote host is allowed for git only, when a remote is configured. `filesystem_policy` makes `/usr`, `/lib`, `/etc`, and `/opt` read-only, and `/sandbox`, `/tmp`, and `/var/lib/zentri` read-write. `scripts/check-openshell-policies.sh` runs in `make lint`. It fails on a network rule without `enforcement: enforce`, and it runs `openshell policy lint` on each rendered template when the CLI is present.
7. **Coordinator URL.** When the host's coordinator URL is loopback, the launcher rewrites the host to `host.openshell.internal` and keeps the port. `client.CheckServer` accepts plain `http` for `host.openshell.internal`, because that traffic stays on the gateway host like loopback. The name is the host's loopback when the gateway's supervisor runs on the host network, OpenShell's default, and when it runs on Docker Desktop's bridge. Deviation 25 has the Linux case.
8. **Lifecycle.** `Alive` reads `openshell sandbox get --output json`. `Attach` runs `openshell sandbox exec` with a TTY into the agent's tmux session. `Stop` first brings the work home. It bundles the branch inside the sandbox, downloads the bundle, and fetches it into the host branch. Then it deletes the sandbox. Pushing from inside the sandbox needs a git credential, through an OpenShell provider the owner creates, so the download path is the default.
9. **`zt upload`.** For an `openshell` session it runs `openshell sandbox upload <name> <file> /sandbox/<repo>/.zentri/uploads/<name>` and prints that path. The limits from ADR-0007 13.1 stay.
10. **Heartbeat.** `zentri sandbox run` runs the existing heartbeat loop inside the sandbox, against the rewritten coordinator URL, through the coordinator policy rule. The host sidecar does not run for sandbox sessions.
11. **Images.** `sandbox/openshell/images/` holds `Dockerfile.<agent>`, built on `nvcr.io/nvidia/base/ubuntu:24.04` with git, tmux, and a Linux `zentri` at `/usr/local/bin/zentri`. A `stub` image with a scripted agent exists for tests. Images are built locally and never published (ADR-0004, 8).
12. **The Go SDK stays a prototype.** It is below v1 and changes its API on purpose. The CLI is the launcher's only path in M4. The switch waits for an SDK v1.
13. **Testing.** Unit tests run the launcher against a fake `openshell` that records argv, env, and uploaded files. `scripts/e2e-openshell.sh` runs a real gateway and real sandboxes, and `make e2e-openshell` runs it. It is not part of `make e2e`, because it needs OpenShell and a working Docker engine. A CI workflow runs it on `ubuntu-latest` with the pinned Linux assets.

### 4. The merge check

1. **Endpoint.** `POST /v1/projects/{project_id}/merge-check` with action `merge_check.run`. An integration token with `checks:read` passes, as does any project viewer. Session tokens are refused, so an agent cannot probe its own gate. The call reads state and writes nothing.
2. **Input is untrusted.** The body is `{"head_ref","head_sha","base_ref","pull_request","files":[path,...]}`. It holds at most 3000 files, which is GitHub's cap on PR files. Each path is relative, valid UTF-8 without control characters, at most 4096 bytes, with no `.` or `..` segment. The coordinator recomputes everything else from its own state.
3. **Session match.** A `head_ref` of `zentri/<slug>-<id8>` maps to the project session whose ID ends in `<id8>`. No match or two matches is a failure.
4. **Rules.** The check fails when any of the following holds.
   - `unclaimed`. A changed file has no claim row of the PR's session. Released and expired claims count, since claim history is never deleted.
   - `held`. Another session holds an active claim on a changed file.
   - `duplicate`. The session's intent was registered as `active_duplicate` with resolution `run_anyway`, and the intent it matched is still active. A `fork` resolution passes.
   A branch that is not a Zentri session branch is checked for `held` only, and the result says so.
5. **Output.** `{"conclusion":"success"|"failure","summary","session_id","findings":[{"rule","path","session_id","intent_id"}]}`. A pure function in `server/internal/mergecheck` computes the verdict from rows the service loads.
6. **The Action** (`integrations/github-check/action.yml`) is a composite action that runs `check.sh`. It works with `GITHUB_TOKEN` and needs no App. The documented trigger is `pull_request_target` with `permissions: pull-requests: read`. The workflow never checks out the PR, so no PR code runs with the secret. The script lists the PR's files through the REST API with `GITHUB_TOKEN`, reads the event through `$GITHUB_EVENT_PATH` with `jq`, and posts to the coordinator with an integration token from a secret. It writes the summary to `$GITHUB_STEP_SUMMARY` and exits 1 on failure. The job is the check. Branch protection must require it.
7. **The App adapter** (`integrations/github-check/app`) sits behind two interfaces, `GitHub` and `Coordinator`, each with a mock. It verifies `X-Hub-Signature-256` over the raw body in constant time before it parses anything, and caps the body at 25 MiB. It handles `pull_request` `opened`, `synchronize`, `reopened`, and `ready_for_review`, plus `ping`. It lists files with an installation token from an RS256 App JWT, calls the coordinator, and creates a check run named `zentri/merge-check`. A static file maps repositories to projects. No App exists, so it runs only against fakes.

### 5. The collision scenario

`scripts/e2e-m4.sh` plays two engineers with overlapping work, through the CLI, the hooks, and the Action's `check.sh` against a fake GitHub API. It runs in `make e2e` and in CI with the `local-dev` launcher, a fake `tmux`, and a stub agent, because the CI e2e job has no OpenShell gateway.

1. ana starts an intent. ben starts a near-duplicate and runs it anyway.
2. ana's pre-edit hook claims `auth/login.go`. ben's is denied and names ana. ben writes the file through the shell and commits.
3. The check passes ana's branch. It fails ben's branch with `unclaimed`, `held`, and `duplicate`. It fails a human branch that touches the file with `held`.
4. ana ends her session. ben's hook now claims the file, and his branch passes.

### Slices

Each slice ends green on `make build test lint`, and on `test-integration` and `e2e` where it touches them.

1. This ADR and the M4 slice order in the ROADMAP.
2. `/metrics` token beyond loopback.
3. `zt doctor`.
4. The merge check endpoint.
5. The Action and `scripts/e2e-m4.sh`.
6. The App adapter.
7. The `openshell` launcher, with policies, images, managed kits, upload, heartbeat, the fake-binary tests, the real e2e script, and its CI workflow.
8. Docs: THREAT_MODEL, CHANGELOG, README, NEEDS, architecture, and the as-built record here.

## As built

Built on 2026-11-29 in the slice order above, and pushed to `main` at `e4e0be8`. The `ci` and `e2e` workflows passed there. The first run of `openshell.yml` failed, and deviation 25 has the fix.

### What M4 built

- **`/metrics` token** (`32ba192`). As decided in section 1, with loopback read as `127.0.0.0/8`, `::1`, or `localhost`. `scripts/e2e-m1.sh` checks 401 without a token, 403 for a session token, and 200 for an admin and for a `metrics:read` integration token.
- **`zt doctor`** (`c6e4b79`, `5d3fc23`, `f49a699`, `9816a90`, `48a017b`). The checks of section 2. `pkg/launcher.RedactTokens` is the one token redactor, and every printed string passes it, then the control-character filter, then a length cap.
- **`GET /v1/server`** (`9816a90`). It reports `{"version","embedder"}` to a user or admin token, for doctor.
- **The merge check** (`b334df9`, `6ae1731`). `server/internal/mergecheck` holds the pure `Decide` and a service that loads its facts in one `REPEATABLE READ`, `READ ONLY` transaction. The route is `POST /v1/projects/{project_id}/merge-check`, action `merge_check.run`. [docs/architecture/merge-check.md](../architecture/merge-check.md) has the flow.
- **The Action** (`84cb87b`). `integrations/github-check/action.yml` and `check.sh`, linted by shellcheck in `make lint`.
- **The collision scenario** (`5fcd80d`). `scripts/e2e-m4.sh`, in `make e2e` and `make demo`.
- **The App adapter** (`2ad8c06`, `83ea166`, `90ec8ac`). `integrations/github-check/app` and the command `zentri-github-check`.
- **Policies** (`eadf720`). `sandbox/openshell/policies/` and `scripts/check-openshell-policies.sh`, which runs in `make lint`. The real `openshell policy lint` of v0.1.10 passes all four templates.
- **Managed kits and the sandbox marker** (`08fbdff`). `zentri kit render --target sandbox` and `/etc/zentri/sandbox`.
- **The `openshell` launcher** (`77b53d7`, `47decb2`). `pkg/launcher.OpenShell`, the `--launcher` flag, and `zt upload` into a sandbox. Its unit tests drive a fake `openshell` that records argv, env, and uploads.
- **`zentri sandbox run` and the images** (`619563b`). `sandbox/openshell/images/` and `make sandbox-image`.
- **The real sandbox test** (`ede9624`, `7cf5aa7`, `d41d394`). `scripts/e2e-openshell.sh`, `make e2e-openshell`, and `.github/workflows/openshell.yml`. It passed on macOS and on Linux, as [Verified](#verified) says.
- **Docs** (`6f4d1ea`, `fb595bc`, `a1d2d29`, `69e9153`, `147b10d`, and the commit that adds this entry). The threat model, the changelog, the README, NEEDS, [docs/architecture/sandbox.md](../architecture/sandbox.md), and the `zt done` text.

### Deviations

1. **Doctor reads the version in the token check.** Section 2 put the version under the coordinator check. The version needs the user token, and an anonymous `/healthz` that names the build helps an attacker fingerprint it. So the coordinator gained `GET /v1/server`, for human tokens only, and doctor reads it after `/v1/me` works. A coordinator without the route is reported as one that does not report its version.
2. **Doctor statuses.** A token or state file others can read, or a directory others can write, is a failure. A directory others can only list is a warning. A check that could not run because an earlier one failed, such as the token check when the config is missing, counts as a failure. tmux missing or older than 3.2 is a failure, since `local-dev` needs it.
3. **A fifth rule, `session`.** Section 4.3 said a branch that names no session, or two, fails. The verdict names that failure `session`, so the summary says why.
4. **Fork branches fail before the coordinator is asked.** A PR from a fork whose branch is under `zentri/` could otherwise borrow a session's claims. The Action and the App both fail it on the spot.
5. **The file list fails closed.** More than 3000 files, or a listing shorter than the PR's `changed_files`, fails the check instead of sending a partial list. A rename sends both its old and new path.
6. **Input limits beyond section 4.2.** Refs are at most 255 bytes, and `refs/heads/` is stripped. The head SHA is 40 or 64 hex characters. The body is at most 1 MiB, the coordinator's cap for every route.
7. **Output caps.** At most 100 findings, with the rest counted in `findings_omitted`. The summary is at most 60000 bytes, under GitHub's 65535-character cap, and every path in it is a code span.
8. **`held` reads only live claims.** A claim of another session that is released or past its expiry does not hold a file. The session's own released and expired claims still cover it, as section 4.4 said.
9. **Who may call the check.** Section 4.1 said any project viewer. Zentri has no per-project membership, so any user of the org with the viewer role or above may call it, along with `checks:read` integration tokens.
10. **The App runs checks in the background.** It answers a delivery at once and runs at most 4 checks at a time. The next delivery gets 503, so GitHub records it as failed. It refuses a second signature header, ignores proxy variables, and follows no redirects. It is not part of `make build` or the release yet.
11. **The collision scenario records the judge's class in SQL.** Section 5 has ben run anyway over a near-duplicate of ana's work. Offline, without the LLM judge, another user's duplicate offers only `join_as_watcher` or `escalate`, and `run_anyway` only when the judge made the match (`intents.Choices`). So ben's prompt names a different ticket, registers as `partial_overlap`, runs anyway, and the script then sets that one row's class to `active_duplicate`, as a judged registration stores it. The script prints this as a deviation. `TestDuplicateRuleFollowsTheMatchedIntent` covers the `duplicate` rule through a real registration of the same user. A fake judge in the e2e would need the coordinator container to reach a host process, which the CI runner was not checked for.
12. **No fixture test for T11.** Which workflow GitHub runs on `pull_request_target` cannot be shown by a local test. The Action never checks out the PR, and the evidence is by construction.
13. **The prompt is a file.** Section 3.2 put the agent argv after `--`. The prompt is uploaded to `/tmp/zentri/prompt` instead, and `zentri sandbox run` appends it as the last argument. The bundle goes to `/tmp/zentri/repo.bundle`. The create argv caps each trailing argument at 32 KiB and each `--env` value at 8 KiB.
14. **No automatic providers.** The launcher passes `--no-auto-providers`, and attaches only the providers named in `ZENTRI_OPENSHELL_PROVIDERS`. Section 3.2 did not say which providers a sandbox gets.
15. **tmux needs a pseudo-terminal.** The policies list `/dev/pts` and `/dev/ptmx` as `read_write`, next to the three paths of section 3.6.
16. **Bringing work home is stricter than section 3.8.** Inside the sandbox the bundle is `/sandbox/.zentri-home.bundle`. Stop downloads it to a private temp directory, requires a regular file, fetches it with `fetch.fsckObjects=true` and `--no-tags`, and fast-forwards the host branch. A branch that does not fast-forward fails. On any failure Stop keeps the sandbox, and `zt done` keeps the local session so a rerun retries.
17. **The git identity is passed in.** The sandbox has no git config, so the launcher passes the host repository's `user.name` and `user.email` as `GIT_AUTHOR_*` and `GIT_COMMITTER_*`.
18. **The clone has no remote.** `zentri sandbox run` removes the bundle remote. The policy's git rule only matters once the agent adds a remote and a provider supplies a credential.
19. **Vendor images fetch the agent in a separate stage.** Each pins the agent's version and its amd64 and arm64 sha256. `curl` stays out of the final image. The stub image keeps `curl`, since the e2e uses it to show denied egress. The image tag comes from the zentri version, so a dirty build gets a `-dirty` tag.
20. **The marker decides sandbox mode.** `/etc/zentri/sandbox` must be a root-owned regular file that others cannot write, with the expected content. A marker that fails any of those still means sandbox mode, and its edits never fail open.
21. **`zt upload` stages a private copy.** For a sandbox session it copies the checked file to a private temp file first, so a symlink swapped in after the checks is not followed.
22. **Doctor follows the launcher.** It reads `launcher.OpenShellMinVersion` and checks `$ZENTRI_OPENSHELL` first. `scripts/check-openshell-policies.sh` and `scripts/e2e-openshell.sh` read `OPENSHELL_BIN` instead. The e2e script exports it to the launcher as `ZENTRI_OPENSHELL`.
23. **The e2e runs its own gateway.** It starts the gateway with `env`, so the cleanup kills the gateway and not a subshell, and it refuses to start when something already listens on the gateway port. An earlier run leaked a gateway that the next run then used, and `7cf5aa7` fixed that. It removes the images it built unless `E2E_OPENSHELL_KEEP_IMAGES=1` is set.
24. **No automated push or pull request.** The M1 roadmap said M4 would add them to `zt done`. M4 does not, because pushing needs a git credential per user (see Alternatives). `zt done` now says Zentri does not push (`147b10d`).
25. **The supervisor's network follows the Docker engine.** Section 3.7 said a native Linux coordinator must listen where the Docker bridge reaches it, and the e2e published it on the bridge gateway there. It also ran the supervisor in bridge mode everywhere. The first Linux run, [46318557741](https://github.com/zentri-repo/zentri/actions/runs/46318557741) at `e4e0be8`, failed before the sandbox started, with `ControlSupervisorStartFailed`. A bridge supervisor cannot reach a native Linux gateway bound only to loopback. OpenShell v0.1.10's Docker driver documents this. Its default `supervisor_network_mode` is `host`, where the supervisor dials the gateway on 127.0.0.1 and `host.openshell.internal` is the host's loopback. In bridge mode on native Linux the name is the Docker bridge gateway, the gateway needs a non-loopback listener, and host services bound only to loopback are out of reach. A gateway with `allow_unauthenticated_users` must not listen there, because every container on the bridge could drive it. Since `d41d394` the e2e keeps the gateway and the coordinator on 127.0.0.1. It runs the supervisor on the host network when `docker info` does not name Docker Desktop, and on the bridge when it does, as the driver tells the two apart. The launcher and doctor did not change. The rewrite of 3.7 is right in both setups, and neither `openshell status` nor `openshell gateway info` reports the gateway's network mode, so doctor cannot check it.

### Known limits

- A verdict is a snapshot. A PR that passed stays green after another session claims one of its files, until the next push or a re-run.
- The `checks:read` token belongs to the org and lives 365 days. Per-project tokens are deferred (T38).
- The App does not deduplicate deliveries by ID. A replay only runs the check again. Since 2026-12-06 it handles `check_run.rerequested`, so the Re-run button runs the check again ([ADR-0022](0022-automerge-eligibility.md#github-app)).
- The merge check is a gate only when branch protection requires it.
- Only commits come home. `zt done` deletes the sandbox, and uncommitted work in it is lost. Since M5 slice A, `zt done` refuses while uncommitted work remains ([ADR-0009](0009-questions-decisions-approvals.md#11-zt-done)).
- `zt done` marks the session done before Stop runs, so the token stops working while the agent may still run. The hook then refuses every edit, even in a project that fails open.
- Stop bundles the branch only in the Provisioning, Starting, and Ready phases. A sandbox in another phase, such as Error, comes home only when `zentri sandbox run` left a bundle. Otherwise Stop keeps it.
- The agent can send data to its vendor's hosts. A policy cannot read the meaning of an API request, so that channel stays open (T3).
- A `rest` endpoint refuses a WebSocket upgrade, so an agent has to use its HTTP transport.
- On native Linux, a coordinator on loopback needs the gateway's supervisor on the host network, OpenShell's default. A gateway in bridge mode there needs the coordinator on the Docker bridge as well, and that setup is untested. Zentri cannot see the gateway's mode, so it cannot warn about it.
- Whether Codex's own `bwrap` sandbox starts inside OpenShell is a guess.

### Not yet verified

- The Action and the App have not run on GitHub. The Action's script ran against a fake GitHub API in `scripts/e2e-m4.sh`, and the App ran against fakes in its tests. No App exists.
- On Linux the sandbox ran only on GitHub's amd64 `ubuntu-latest` runner, with the supervisor on the host network. Linux arm64, rootless Docker, and a Linux gateway in bridge mode have not run.
- No vendor agent has run in a sandbox. The three vendor images built on arm64 and print their pinned versions, and nothing more. The amd64 sums have not been used.

### Verified

Measured on 2026-11-29, on macOS 15.7.9 arm64 with Docker Desktop 29.3.0, with OpenShell v0.1.10. `make e2e-openshell` passed five times. Three runs were in the worktree where the slice was built. The first run on `main` used a gateway that an earlier run had leaked, and the last ran after `7cf5aa7` with its own gateway and left none behind. That last run checked the following in a real sandbox with the stub agent.

- The session token is a `0600` file of uid 1000 and appears in no process environment.
- `/etc` is read-only.
- `curl` reaches neither `example.com` nor the coordinator, and `zentri` cannot reach `example.com`.
- The heartbeat reaches the coordinator, and the pre-edit hook claims a file.
- `zt upload` lands in `/sandbox/<repo>/.zentri/uploads`.
- `zt done` brings both commits home, deletes the sandbox, and revokes the token.

Measured on 2026-11-29 on GitHub's `ubuntu-latest`, the Ubuntu 26.04 image 20261122.9.1 on x86_64. Run [46319718637](https://github.com/zentri-repo/zentri/actions/runs/46319718637) at `d41d394` passed `make e2e-openshell` with the supervisor on the host network. It checked the same list, with the pinned x86_64 Linux CLI and gateway. The heartbeat reached a coordinator published only on 127.0.0.1 through `host.openshell.internal`. `curl` to `example.com` and to the coordinator exited 7. `zentri login` to `example.com` failed with `connect: permission denied`.

## Consequences

- A sandboxed agent cannot remove its hooks or switch fail-open. It cannot reach hosts outside the policy, and it cannot push except to the configured remote.
- The agent can still read its session token. The defense stays its scope and its 8-hour cap (ADR-0003).
- Bundles replace the worktree upload. A large repository costs one bundle per session, and the bundle holds history, which a shallow clone would skip.
- Collecting work by download keeps M4 free of git credentials. It also means work lives only in the sandbox until `zt done` or `zt stop`.
- The Action trusts the workflow file of the base branch. A user who can push to the base branch can weaken it. The App runs outside the repository and is the stronger gate (T11).
- Compose deployments need a metrics token.
- The coordinator still does not record the launcher kind on the session row, which ADR-0004 (1) planned. Neither the check nor `zt ls` needs it yet, so it is deferred.
- The real sandbox path is tested with a stub agent on macOS with Docker Desktop and on Linux in CI. A real agent needs an OpenShell provider the owner creates.

## Alternatives considered

- **Session token through `--env`.** ADR-0004's plan. Rejected. Every command the agent runs inherits it, and the CLI warns about credential-looking keys.
- **Session token through an OpenShell provider.** The proxy would substitute the token only on requests to the coordinator, so the agent would never see it. Rejected for M4. A provider is created on the gateway by the operator, and session tokens are per session. Worth revisiting once the coordinator issues tokens a provider can refresh.
- **Managed config in a read-only Docker volume** through `--driver-config-json`. Per-session values could then live in a file the agent cannot change. Rejected for now. It needs gateway-side `allow_driver_config` and labeled volumes, which a default gateway does not allow.
- **Uploading the worktree.** Rejected. The `.git` file points at the host, and the kit would land where the agent can edit it.
- **Pushing from the sandbox by default.** Rejected for M4. It needs a git credential per user. It stays as an opt-in through a provider.
- **The Go SDK now.** Rejected. It is below v1 and breaks callers on purpose.
- **A check run from the Action.** The job is already a check. Creating a separate check run would need `checks: write` and would add nothing.
- **`pull_request` instead of `pull_request_target`.** It keeps secrets from fork PRs, but a PR can then rewrite the workflow that checks it. `pull_request_target` without a checkout runs the base branch's workflow and no PR code.
- **OIDC from the Action instead of an integration token.** The coordinator would verify GitHub's JWT and map `repository_id` to a project, with no long-lived secret. Deferred. It needs JWKS fetching and a repository mapping on the coordinator.
- **A static metrics token from a file.** Rejected. Integration tokens already have hashing, revocation, and audit.
