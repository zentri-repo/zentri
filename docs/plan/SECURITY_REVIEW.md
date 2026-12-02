# Security review for v0.1.0 (M7 slice A)

This review checks the release bar: "no secrets in the repo; threat model mitigations implemented or explicitly deferred with an issue". It walks every row of [THREAT_MODEL.md](THREAT_MODEL.md) (T1 to T68) and every security control in spec Section 9, against the code and the tests, not against the docs.

## Result

- Threats: 68 rows. 54 implemented, 14 partial, 0 deferred outright. Every partial row works for what it claims today, and the missing part has an issue draft below.
- Section 9 controls: 9. 7 implemented, 1 partial (SECURITY.md waits on the owner's contact address), 1 deferred (signed launcher requests).
- Secrets: no secret in any commit of any ref. gitleaks found 8 hits in 251 commits, all reviewed false positives (example UUIDs and fake test tokens).
- Known vulnerabilities: none in Go on the release toolchain. Three advisories in the build-time dependencies of the static sites, one of them high, recorded and deferred.

## Method

1. `scripts/check-threat-model.py -v` listed every test, script, and test title each row names and found where it lives. It found one test that does not exist (`TestWebhookBlocksPrivateAddresses`, T12), and one claim with no code (`zt admin claims release`, T6). Both rows now match the code. The script now runs in `make lint`, so a row that names a missing test fails the build.
2. For each row, the mitigation was read in the code the tests exercise, and the gaps the row itself admits (deferred, never run) were marked partial. Spot checks beyond the named tests:
   - token redaction (`server/internal/telemetry/redact.go`, `pkg/launcher/localdev.go`) matches the base62 token alphabet of `server/internal/auth/token.go`;
   - every outbound HTTP client refuses redirects (`server/internal/modelclient/client.go`, `cli/internal/client/client.go`, `cli/internal/mcpshim/shim.go`, `integrations/github-check/app/github.go`);
   - the API caps request bodies at 1 MiB (`server/internal/api/server.go`);
   - `releaseClaims` in `TestAuthorizationEveryRoute` lets an admin release another session's claims and refuses a peer.
3. The Go unit and integration suites, the TypeScript suites, and the e2e scripts ran in the final gate (`make clean build test test-integration lint e2e`).
4. The scans below ran over the whole tree and history.

## Tool versions

| Tool | Version | Where |
| --- | --- | --- |
| gitleaks | v8.30.1 | `go run`, pinned in `scripts/security-scan.sh` |
| govulncheck | v1.10.0 | `go run`, pinned in `scripts/security-scan.sh` |
| Go | go1.27.4 (release toolchain, `release.yml` uses `1.27.x`), go1.26.11, go1.26.4 (local) | |
| pnpm | 11.1.1 | |
| Node.js | v24.15.0 | |
| actionlint | v1.7.12 | `make lint-workflows` |

## Scans

`make security-scan` runs all three, and the `security` job in `ci.yml` runs it on every push and pull request.

- **gitleaks** `git --log-opts=--all --redact`: 251 commits, 6.66 MB. 8 `generic-api-key` hits, all false positives, now listed by fingerprint in `.gitleaksignore`:
  - example project UUIDs in `web/docs/src/content/docs/integrations/github-check.md`, `integrations/github-check/app/README.md`, `integrations/github-check/app/repomap.go`, and `repomap_test.go`;
  - fake test tokens made of counting or alphabet characters in `pkg/launcher/openshell_test.go`, `pkg/launcher/localdev_test.go` (two lines), and `integrations/github-check/app/coordinator_test.go`.
  No `.env`, `.pem`, or `.key` file was ever committed. `deploy/.env.example` holds labelled dev-only defaults.
- **govulncheck** `./...` with the build tags make exports:
  - go1.27.4 and go1.26.11: no vulnerabilities.
  - go1.26.4: 23 standard-library vulnerabilities, all fixed in go1.26.5 to go1.26.11. Shipped binaries and images build on `1.27.x` (`release.yml`), so they are not affected. The `security` job runs on `1.27.x` for that reason. The `go` CI job and the e2e build use `go.mod`'s `go 1.26.0` floor with the runner's latest 1.26 patch.
- **pnpm audit**, one run per project:

  | Project | Result |
  | --- | --- |
  | `integrations/slack-bot` | no known vulnerabilities |
  | `web/accounts` | no known vulnerabilities |
  | `web/site` | moderate GHSA-g3hv-75wg-m249 (minimatch 10.2.6, through eslint-plugin-jsx-a11y-x and linkinator > glob), moderate GHSA-qxr8-q827-836c (glob 13.0.7, through linkinator) |
  | `web/docs` | high GHSA-hmw2-7cc7-3qxx (form-data 4.0.4, through starlight-openapi > httpsnippet, fixed in 4.0.6), and the same two moderates |

  All three are build or lint tools of static sites. None ships in a binary, an image, or the accounts Worker. The high one is listed in `scripts/pnpm-audit-allow.txt` with its reason, so the scan passes while any new high or critical advisory fails it. Fixing them means changing `web/site` and `web/docs` dependencies, which this slice does not own (issue draft 15).

## Threats

Status: **implemented** means the mitigation the row claims is in the code and its named tests exist and pass. **partial** means part of the row is deferred or has never run on the real service, as the note says. The full test list of each row is in [THREAT_MODEL.md](THREAT_MODEL.md).

| ID | Threat | Status | Code | Tests |
| --- | --- | --- | --- | --- |
| T1 | A compromised agent reads or edits another session's claims, notices, plans,... | implemented | `server/internal/api` | `TestSessionTokenCannotTouchOtherSession`, `TestAuthorizationEveryRoute`, `TestOtherOrgsSeeNothing`, 1 more |
| T2 | A compromised agent approves its own high-risk decision | implemented | `server/internal/auth`, `server/internal/api`, `server/internal/decisions`, `server/internal/mergecheck` | `TestSessionTokenCannotApprove`, `TestOwnerCannotSelfApproveHighRisk`, `TestAuthorizationEveryRoute`, 3 more, `scripts/e2e-m5.sh`, `scripts/e2e-m5b.sh` |
| T3 | An agent exfiltrates code or secrets over the network | implemented | `sandbox/openshell/policies/`, `pkg/launcher` | `TestRenderFillsCoordinatorAndDropsGit`, `TestRenderKeepsGitWhenConfigured`, `TestRenderRefusesBadValues`, `scripts/check-openshell-policies.sh`, `scripts/e2e-openshell.sh` |
| T4 | An agent pushes to an attacker-controlled remote | implemented | `sandbox/openshell/policies`, `pkg/launcher` | `TestRenderKeepsGitWhenConfigured`, `TestRenderRefusesBadValues`, `TestOpenShellLaunchWithoutPromptOrGitRemote`, `scripts/e2e-openshell.sh` |
| T5 | An agent bypasses the pre-commit hook with `--no-verify`, or edits the hook | implemented | `cli/internal/kit`, `cli/internal/app`, `server/internal/mergecheck` | `TestZentriCannotBlockACommit`, `TestACommitOfAHeldFileWarnsAfterTheRepositoryHookAndStillCommits`, `TestCheckFailsOnUnclaimedFile`, 1 more, `scripts/e2e-m4.sh` |
| T6 | Prompt injection through repository content or a ticket makes the agent claim... | partial (`zt admin claims release` deferred; HTTP route works; M8 slice C counts the claim rate in Postgres for every coordinator) | `server/internal/claims`, `server/internal/api`, `server/migrations` | `TestClaimQuotaPerSession`, `TestClaimRateLimitIsShared`, `TestClaimRateBucketsArePruned`, 4 more |
| T7 | Prompt injection through ticket text attacks the intent extractor (for example... | implemented | `server/internal/intents`, `server/internal/modelclient` | `TestPromptInjectionCannotSteerTheExtractor`, `TestMergeLLM`, `TestExtractorRejectsUnknownFields`, 3 more |
| T8 | User or session token theft from logs, the process table, or shell history | implemented (M8 slice B added the OS keychain store, ADR-0016; checked by hand on macOS only) | `cli/internal/forge`, `server/internal/telemetry`, `server/internal/auth`, `cli/internal/app`, `cli/internal/keyring`, `cli/internal/local` and more | `TestOpenWithTheRESTAPINeverPrintsTheToken`, `TestOpenWithGh`, `TestOpenFallsBackToTheTokenWhenGhIsLoggedOut`, 29 more, `scripts/e2e-m2.sh`, `scripts/e2e-m3.sh` |
| T9 | Replay of a launcher request or a Slack request | partial (Slack replay done; signed launcher requests deferred with the launcher daemon) | `integrations/slack-bot/src` | `integrations/slack-bot/test/verify.test.ts`, `scripts/e2e-m5b.sh` |
| T10 | Slack user spoofing, where someone pretends to be a lead to approve a decision | implemented | `server/internal/api`, `server/internal/auth`, `server/internal/slack` | `TestUnlinkedSlackUserCannotApprove`, `TestSlackHeaderRefusedOnUserToken`, `TestDelegatedLeadApprovesDecision`, 7 more, `scripts/e2e-m5b.sh` |
| T11 | A malicious PR edits Zentri config or the GitHub check workflow to pass the... | implemented | `integrations/github-check/check.sh`, `integrations/github-check/action.yml` | `scripts/e2e-m4.sh`, `check.sh` |
| T12 | SSRF through outbound webhooks or a configured model endpoint | partial (model endpoints done; webhook sender not built) | `server/internal/modelclient`, `server/cmd/zentri-server` | `TestConstructorsRejectBadBaseURLs`, `TestModelClientsDoNotFollowRedirects`, `TestModelsFromEnvRejectsBadConfig` |
| T13 | The coordinator is compromised | implemented | `server/internal/audit`, `server/internal/intents` | `TestAuditChainDetectsTampering`, `TestAppRoleCannotRewriteAudit`, `TestRawPromptIsSealedToItsProjectAndIntent`, 1 more, `scripts/e2e-m1.sh` |
| T14 | Audit log tampering by an admin or an attacker with database access | implemented | `server/internal/audit` | `TestAuditChainDetectsTampering`, `TestAppRoleCannotRewriteAudit`, `TestConcurrentAppendsKeepTheChain` |
| T15 | Two simultaneous starts both register as `new` (race) | implemented | `server/internal/intents` | `TestTwentyIdenticalStartsRegisterOneNew` |
| T16 | Resource exhaustion through intent checks, embeddings, or MCP calls | implemented | `server/internal/questions`, `server/internal/decisions`, `server/internal/prd`, `server/internal/api` and more | `TestAskLimitsAndEndedSession`, `TestConcurrentAsksHoldTheLimit`, `TestPendingLimitAndEndedSession`, 17 more |
| T17 | Zentri collects consumer subscription tokens, against vendor terms | implemented | `server/internal/api`, `cli/internal/forge` | `TestSpecHasNoCredentialFields`, `TestOpenWithGh`, `TestOpenWithTheRESTAPINeverPrintsTheToken` |
| T18 | Credential leakage from the sandbox to the coordinator through MCP payloads... | implemented | `server/internal/api`, `server/internal/plans`, `server/internal/secretscan`, `server/internal/questions` and more | `TestSecretScannerRedactsNotes`, `TestPlansAndSnapshotsAreRedacted`, `TestCheckPlanNormalizesAndRedacts`, 6 more |
| T19 | The accounts Worker is abused (sign-up spam, email bombing, license key forgery) | implemented | `web/accounts/src` | See T60 to T68 |
| T20 | A supply-chain compromise of a dependency or a release artifact | implemented | `.github/dependabot.yml`, `.github/workflows/codeql.yml`, `scripts/security-scan.sh` | `make security-scan` (run for this review, see Scans), `make test-install` (`bad-checksums`), `make lint-workflows` |
| T21 | Task prompts leave the host through a configured LLM or embedder (egress to a... | implemented (M8 slice D sends doc comments only to a measured Ollama embedder) | `server/cmd/zentri-server`, `server/internal/modelclient`, `server/internal/decisions`, `server/internal/router` and more | `TestModelsFromEnvDefaultsToOffline`, `TestModelClientsDoNotFollowRedirects`, `TestEmbeddersWithNoTextsSendNothing`, 4 more, `scripts/e2e-m2.sh` |
| T22 | Model API keys leak through logs, errors, the process table, or the environment | implemented | `server/internal/modelclient`, `server/cmd/zentri-server` | `TestModelKeysAreNotLogged`, `TestSecretFormatting`, `TestReadSecretFile`, 3 more |
| T23 | A malicious or broken model server answers with huge, malformed, or wrong-sized... | implemented | `server/internal/modelclient`, `server/cmd/zentri-server`, `server/internal/intents` | `TestEmbeddersRejectBadVectors`, `TestOpenAIEmbedderRejectsBadIndexes`, `TestEmbedResponseCap`, 4 more |
| T24 | Another user or a session reads a raw prompt it does not own | implemented | `server/internal/intents`, `server/internal/api` | `TestRawPromptIsSealedToItsProjectAndIntent`, `TestAuthorizationEveryRoute` |
| T25 | The CLI sends the user token to the wrong host: over plain http, after a... | implemented | `cli/internal/client`, `cli/internal/app` | `TestCheckServerAllowsPlainHTTPOnlyForLoopback`, `TestCheckServerDoesNotEchoUserinfo`, `TestClientDoesNotFollowRedirects`, 1 more, `scripts/e2e-m2.sh` |
| T26 | Another user's task text (a summary, handle, or ticket) carries escape... | implemented | `cli/internal/app` | `TestMatchTextFromTheServerCannotDriveTheTerminal`, `TestQuestionAndDecisionTextCannotDriveTheTerminal` |
| T27 | The `local-dev` launcher runs the agent with no sandbox, so a hostile prompt or... | implemented | `pkg/launcher`, `cli/internal/app` | `TestNewLocalDevDefaults`, `TestLaunchExecsALoneArgumentWithoutAShell`, `TestLaunchEscapesTmuxSyntax`, 2 more, `scripts/e2e-m2.sh`, `scripts/e2e-openshell.sh` |
| T28 | A browser page, a DNS-rebinding page, or a token of the wrong kind calls `/mcp` | implemented | `server/internal/api`, `server/internal/mcp` | `TestMCPRefusesOtherCallers`, `TestMCPOverHTTP`, `TestToolActionsAreInTheAuthorizationTable`, 1 more |
| T29 | A note or notice carries prompt injection into another session's agent | implemented | `server/internal/oneline`, `server/internal/notices`, `server/internal/api`, `server/internal/mcp` | `TestClean`, `TestLine`, `TestDigest`, 2 more |
| T30 | An agent edits a file another session holds without a claim, through the shell,... | implemented | `cli/internal/hook`, `cli/internal/app`, `server/internal/claims`, `adapters` and more | `TestPreEditDeniesAFileAnotherSessionHolds`, `TestPreEditDeniesWhenTheCoordinatorIsUnreachable`, `TestPreEditStillDeniesAHeldFileWhenTheProjectFailsOpen`, 16 more, `scripts/e2e-m3.sh`, `scripts/e2e-m4.sh` |
| T31 | `zt upload` is pointed at a file or a worktree laid out to write outside... | implemented | `cli/internal/app`, `pkg/launcher` | `TestUploadCopiesIntoTheSessionsUploadsAndPrintsTheAbsolutePath`, `TestUploadNamesTheCopySafely`, `TestUploadSourcePathTraversalStaysInUploads`, 5 more, `scripts/e2e-m3.sh`, `scripts/e2e-openshell.sh` |
| T32 | A compromised agent or a hostile repository feeds the symbol index crafted... | implemented | `pkg/symbols`, `pkg/paths`, `server/internal/plans`, `server/internal/api` and more | `TestValidate`, `TestNormalize`, `TestCheckPlanRefusesBadInput`, 16 more |
| T33 | `/metrics` beyond loopback tells anyone who reaches it how busy the coordinator... | implemented | `server/internal/api`, `server/internal/auth` | `TestMetricsNeedTokenBeyondLoopback`, `TestLoopbackAddr`, `TestMetricsReadNeedsTheIntegrationScope`, 1 more, `scripts/e2e-m1.sh` |
| T34 | `zt doctor` prints a token, or a hostile coordinator's text drives the terminal... | implemented | `cli/internal/app`, `server/internal/api` | `TestDoctorNeverPrintsAToken`, `TestDoctorChecks`, `TestServerInfoNeedsAHumanToken`, 1 more |
| T35 | A forged, replayed, or oversized webhook makes the GitHub App post a false... | partial (delivery-ID dedup and `rerequested` deferred) | `integrations/github-check/app` | `TestVerifySignatureGitHubVector`, `TestVerifySignatureRefuses`, `TestSignatureRefused`, 6 more |
| T36 | A pull request passes the merge check it should fail: a fork takes a session's... | implemented | `server/internal/mergecheck`, `integrations/github-check/app`, `server/internal/api` | `TestCheckFailsOnUnclaimedFile`, `TestCheckFailsOnAFileAnotherSessionHolds`, `TestDuplicateRule`, 9 more, `scripts/e2e-m4.sh` |
| T37 | A path or branch name in a pull request injects workflow commands into the... | implemented | `server/internal/mergecheck`, `integrations/github-check/app` | `TestSummaryQuotesPaths`, `TestSummaryStaysInBudgetWithLongPaths`, `TestFindingsAreCappedAndCounted`, 1 more, `scripts/e2e-m4.sh` |
| T38 | The merge check's integration token is stolen from a repository secret or the... | partial (per-project integration tokens deferred) | `server/internal/api` | `TestAuthorizationEveryRoute` |
| T39 | At `zt done`, a sandboxed agent hands the host a hostile git bundle: a corrupt... | partial (saving uncommitted sandbox work deferred; status file not run in a real sandbox) | `pkg/launcher`, `cli/internal/app` | `TestOpenShellStopBringsBranchHome`, `TestOpenShellStopAfterAgentExit`, `TestOpenShellStopKeepsSandboxWhenBringingHomeFails`, 10 more, `scripts/e2e-openshell.sh` |
| T40 | The session token leaks from the sandbox through the environment, the... | partial (token through an OpenShell provider deferred) | `pkg/launcher`, `cli/internal/app` | `TestOpenShellLaunchRejectsSpec`, `TestStartInASandboxHandsOverTheTokenFileAndNoHostHelpers`, `scripts/e2e-openshell.sh` |
| T41 | A tampered download reaches a sandbox image or the e2e: the base image, an... | implemented | `sandbox/openshell/images/`, `scripts/e2e-openshell.sh` | `scripts/e2e-openshell.sh` |
| T42 | The gateway hands a sandbox a credential the user did not mean to give it | implemented | `pkg/launcher` (`--no-auto-providers`) | `TestOpenShellLaunch`, `TestOpenShellRejectsBadProvider` |
| T43 | An agent's question, decision, or PRD carries prompt injection to the people... | implemented | `server/internal/modelclient`, `server/internal/questions`, `server/internal/api`, `server/internal/mergecheck` and more | `TestPhraseNeutralizesDelimiters`, `TestPhraseRejectsMalformedOutput`, `TestPhraseRequestShape`, 6 more |
| T44 | An agent gets a reused answer that was meant for another question, or crafts a... | implemented | `server/internal/questions`, `server/internal/api` | `TestSimilarQuestionReusesAnAnswer`, `TestAskOverMCP`, `scripts/e2e-m5.sh` |
| T45 | An agent understates a decision's risk so it skips review | partial (semantic risk check deferred; keyword floor done) | `server/internal/decisions` | `TestRiskFloor`, `TestLowRiskIsAcceptedAtOnce`, `TestHighRiskWaitsForAnotherPerson`, `scripts/e2e-m5.sh` |
| T46 | `zt done --push` or `--pr` sends work to the wrong place, or overwrites history... | implemented | `cli/internal/app` | `TestDonePushNeverForces`, `TestDoneOpensAPullRequest`, `TestDonePullRequestOnAnUnknownForge` |
| T47 | The model router leaks a task prompt to a third party, reads a credential, or... | implemented | `server/internal/router`, `server/internal/modelclient`, `server/internal/auth`, `server/internal/api` and more | `TestDecide`, `TestDecideTiebreak`, `TestTiebreakOnlyWhenItCanMatter`, 10 more, `scripts/e2e-m5b.sh` |
| T48 | Someone guesses or intercepts a Slack link code and links their own Slack... | implemented | `server/internal/slack`, `server/internal/api`, `cli/internal/app` | `TestNewCodeIsSixtyBitsOfCrockford`, `TestNormalizeCodeReadsWhatAPersonTypes`, `TestLinkCodeSingleUseAndExpiry`, 3 more, `scripts/e2e-m5b.sh` |
| T49 | The bot's integration token leaks, or the bot's host is taken over | implemented | `server/internal/api`, `server/internal/auth` | `TestDelegatedPrincipalTakesOnlyTheAllowlist`, `TestDelegatedRegisterNeverStartsSession`, `TestOutboxStaysInItsOrg`, 3 more, `scripts/e2e-m5b.sh` |
| T50 | The outbox posts a Slack message twice, posts to someone no longer linked, or... | implemented | `server/internal/api`, `server/internal/slack` | `TestOutboxEnqueuedInSameTransaction`, `TestOutboxLeaseExpiryRedelivers`, `TestOutboxAckWithStaleLeaseRefused`, 6 more, `scripts/e2e-m5b.sh` |
| T51 | An installer runs a tampered archive: a swapped release asset, a hijacked... | partial (`install.ps1` not run on Windows; SLSA provenance deferred) | `deploy/install/install.sh`, `deploy/install/install.ps1` | `make test-install` (`bad-archive`, `bad-checksums`, `wrong-key`, `no-sig`, `no-entry`, `placeholder-key`, `plain-http`, and their `ps-` twins), `make release-dry-run` |
| T52 | `get.zentri.dev` serves a hostile `install.sh`, through a stolen Pages token, a... | partial (deploy has never run) | `.github/workflows/deploy-web.yml`, `scripts/build-get-site.sh` | `scripts/build-get-site.sh` |
| T53 | The release signing key is stolen or misused | implemented | `.github/workflows/release.yml`, `scripts/check-release-key.sh` | `make release-dry-run` (throwaway key, placeholder refused), `scripts/check-release-key.sh` |
| T54 | A compromised Action or build tool runs in CI with release or deploy credentials | implemented | `.github/workflows/*.yml`, `Makefile` (pinned `go run` tools) | `make lint-workflows` runs actionlint in `make lint` and CI, and a broken workflow fails it. |
| T55 | A pull request or a branch starts a release or a deploy, or reads their secrets | partial (gates have never run on GitHub) | `.github/workflows/release.yml`, `.github/workflows/deploy-web.yml` | actionlint |
| T56 | Someone swaps the `zentri-server` image or its tag on GHCR | partial (keyless signing needs GitHub OIDC, not run) | `.goreleaser.yaml`, `server/Dockerfile`, `.github/workflows/release.yml` | `make release-dry-run` builds both platforms and runs each image's `--version` |
| T57 | The Homebrew cask installs a tampered binary | partial (Apple signing and notarization deferred) | `.goreleaser.yaml` (cask) | `make release-dry-run` checks that the cask's checksums match `checksums.txt` and that it installs `zentri` and `zt` |
| T58 | The accounts Worker's deploy token leaks, and someone deploys code that reads... | partial (deploy has never run) | `.github/workflows/deploy-web.yml`, `web/accounts/wrangler.jsonc` | The deploy job refuses the placeholder D1 ID |
| T59 | A `zentri.dev` name is taken over or hijacked: a dangling record, a downgrade... | implemented | `deploy/install/`, `docs/plan/DEPLOY.md` step 10 | `plain-http` and `ps-plain-http` in `make test-install` |
| T60 | Someone signs in as another person by guessing, intercepting, or replaying a... | implemented | `web/accounts/src` | `web/accounts/test/auth.test.ts`, `web/accounts/e2e/accounts.spec.ts`, 6 Vitest/Playwright cases |
| T61 | Bots fill the sign-up form, or use it to mail strangers | implemented | `web/accounts/src` | `web/accounts/test/auth.test.ts`, `web/accounts/test/unit/adapters.test.ts`, 6 Vitest/Playwright cases |
| T62 | A third-party page makes a signed-in user's browser change their account, or... | implemented | `web/accounts/src` | `web/accounts/test/auth.test.ts`, 6 Vitest/Playwright cases |
| T63 | GitHub sign-in is forced into someone else's account, or binds an unverified... | implemented | `web/accounts/src` | `web/accounts/test/auth.test.ts`, `web/accounts/test/unit/adapters.test.ts`, 5 Vitest/Playwright cases |
| T64 | A forged license, or a leaked signing key, unlocks `ee/` features | implemented | `pkg/license`, `server/internal/api`, `web/accounts/src` | `TestVerifyRefusesBadFiles`, `TestVerifyTrustsNothingWithoutKeys`, `TestErrorsNeverEchoTheFile`, 3 more, `web/accounts/e2e/accounts.spec.ts` |
| T65 | A bad, expired, or revoked license breaks core features, or keeps `ee/` on for... | implemented | `pkg/license`, `server/internal/license`, `server/internal/api`, `cli/internal/app` | `TestStatusPhases`, `TestPhasesAsTimePasses`, `TestNoLicenseAllowsNothing`, 12 more |
| T66 | Someone other than the owner reaches the accounts admin view, or a sign-up... | implemented | `web/accounts/src` | `web/accounts/test/admin.test.ts`, `web/accounts/test/unit/csv.test.ts`, 4 Vitest/Playwright cases |
| T67 | The accounts Worker leaks or keeps personal data longer than it says | implemented | `web/accounts/src` | `web/accounts/test/account.test.ts`, `web/accounts/test/retention.test.ts`, 5 Vitest/Playwright cases |
| T68 | A forged or replayed billing webhook changes an account | implemented | `web/accounts/src` | `web/accounts/test/webhook.test.ts`, 5 Vitest/Playwright cases |

## Section 9 controls

| Control | Status | Code | Tests |
| --- | --- | --- | --- |
| Per-session tokens with minimal scopes and short TTL | implemented | `server/internal/auth/principal.go` (`SessionScopes`), `server/internal/auth/tokens.go` (8-hour TTL, refreshable to 24 hours, revoked at session end), `server/internal/auth/authorize.go` | `TestTokenLifetimes`, `TestAuthorizationEveryRoute` (column `s`), `TestSessionTokenCannotTouchOtherSession`, `TestClaimConflictOverHTTP` (401 after the session ends) |
| Signed requests (or mTLS) between launcher and coordinator | deferred | No standalone launcher daemon exists. `zt` launches on the user's host with the user's own token, so there is no launcher-to-coordinator request to sign yet (ADR-0003, T9) | Issue draft 2 |
| Secrets via env or secret files only | implemented | `_FILE` variables for the bootstrap admin token, data key, embed and LLM keys, GitHub App key and webhook secret, integration and session tokens, and the Slack bot's secrets (each also accepted as a plain environment variable). No flag takes a secret | `TestReadSecretFile`, `TestModelKeysAreNotLogged`, `TestBootstrapPrintsTheTokenOnce`, `TestStartNewTaskLaunchesWithTokenOnlyInItsFile`, "reads a secret from a _FILE variable and hides it when printed" in `integrations/slack-bot/test/config.test.ts` (T8, T22, T35) |
| Audit log hash chain | implemented | `server/internal/audit` | `TestAuditChainDetectsTampering`, `TestAppRoleCannotRewriteAudit`, `TestConcurrentAppendsKeepTheChain`, the chain check in `scripts/e2e-m1.sh` and `scripts/e2e-m5.sh` |
| Dependency scanning, CodeQL, secret scanning | implemented | `.github/dependabot.yml` (Go, Actions, Docker, Compose, all four pnpm projects), `.github/workflows/codeql.yml` (Go and TypeScript, runs while the repository is public), `scripts/security-scan.sh` and the `security` job (gitleaks, govulncheck, pnpm audit) | `make security-scan` (results above). Before this slice govulncheck, pnpm audit, and secret scanning were not in CI, and Dependabot missed the Slack bot and the accounts Worker |
| Containers run as non-root with a read-only root filesystem | implemented | `server/Dockerfile` (`USER nonroot:nonroot` in both runtime targets), `deploy/docker-compose.yml` (`user: nonroot`, `read_only`, `cap_drop: ALL`, `no-new-privileges`, ports on 127.0.0.1), `deploy/helm/zentri` (non-root, `readOnlyRootFilesystem`, every capability dropped, seccomp `RuntimeDefault`, no service-account token, on every pod; ADR-0018) | The compose hardening check in `scripts/e2e-m1.sh`, the security-context checks in `make test-helm` (`scripts/helm-chart.sh`) |
| SECURITY.md with a disclosure process | partial | `SECURITY.md`: private advisory, timelines, scope, safe harbor. The email line is still `<SECURITY_EMAIL>`, which the owner fills (NEEDS) | None (a document) |
| DCO sign-off checked in CI | implemented | `dco` job in `.github/workflows/ci.yml` (every non-merge commit of a pull request needs `Signed-off-by`) | actionlint (no behaviour test; the job is the check) |
| Telemetry off by default | implemented | Nothing phones home. The only outbound paths are the operator's model endpoints (off unless configured, T21) and OpenTelemetry export (off unless `OTEL_EXPORTER_OTLP_ENDPOINT` is set). The opt-in counters and `zt admin telemetry` are not built | `TestModelsFromEnvDefaultsToOffline`. Issue draft 14 |

## Changes made in this review

- `THREAT_MODEL.md`: T6 now names the HTTP route only, and the CLI command is deferred. T12 drops the webhook sender, which does not exist, and its missing test. T19 points at T60 to T68. T20 names its jobs. T8 and T40 state the 8-hour TTL with its 24-hour cap the same way, and T8 says the Slack bot takes a secret from the environment or a `_FILE` file, as its code does. Four items joined the deferred list.
- `scripts/check-threat-model.py` in `make lint`.
- `scripts/security-scan.sh`, `make security-scan`, the `security` CI job, `.gitleaksignore`, and `scripts/pnpm-audit-allow.txt`.
- Dependabot covers `integrations/slack-bot` and `web/accounts`.
- `SECURITY.md` no longer lists Helm files as shipped.

## Issue drafts for deferred items

Each has a title, labels, and a body ready to paste. Labels assume `security`, `deferred`, and one area label exist.

### 1. mTLS between the launcher and the coordinator

- Labels: `security`, `deferred`, `area/launcher`
- Body: The spec allows mTLS or signed requests between the launcher and the coordinator. ADR-0003 chose signed requests instead of mTLS. This issue records that mTLS is not planned, and tracks the decision in case a deployment needs it. Close it as "won't do" unless an operator asks for mTLS. Threat model: Deferred list.

### 2. Standalone launcher daemon with Ed25519-signed requests

- Labels: `security`, `deferred`, `area/launcher`
- Body: Today a Slack request queues work and a person starts it with `zt` on their own host, so no launcher calls the coordinator on its own. When the launcher daemon lands, each request it sends must carry an Ed25519 signature over the method, path, body hash, and a timestamp, with replay refused inside the window (ADR-0003, T9, spec Section 9). Done when: the daemon signs every request, the coordinator refuses unsigned, stale, and replayed requests, and tests prove each refusal.

### 3. Encryption at rest for raw prompts with an external KMS

- Labels: `security`, `deferred`, `area/coordinator`
- Body: M2 ships an optional column-level key read from `ZENTRI_DATA_KEY_FILE`. An external KMS (envelope keys, rotation) is deferred. Done when: an operator can point the coordinator at a KMS, keys rotate without downtime, and a test proves old rows still decrypt after rotation. Threat model: Deferred list, T13, T24.

### 4. Multi-replica rate limiting

- Labels: `security`, `deferred`, `area/coordinator`
- Body: Most rate limits live in one process, so running more than one coordinator replica multiplies them (T16). M8 slice C moved the claim request limit to Postgres (migration 00014), and `TestClaimRateLimitIsShared` shows two coordinators sharing it (T6). The per-token, per-IP, per-Slack-user, note, plan, and snapshot limits are still per process. Done when: those limits hold across replicas too, and a test with two coordinators shows each shared limit.

### 5. Per-project integration tokens

- Labels: `security`, `deferred`, `area/auth`
- Body: The merge check's integration token belongs to the org and reads verdicts, handles, and session IDs in every project for 365 days (T38). Done when: an admin can mint a token limited to one project, the merge check route refuses other projects, and `TestAuthorizationEveryRoute` covers it.

### 6. Delivery-ID deduplication and `check_run.rerequested` in the GitHub App

- Labels: `security`, `deferred`, `area/github-check`
- Body: The App checks signatures and sizes (T35) but does not remember `X-GitHub-Delivery` IDs, so a replayed valid delivery within its lifetime runs the check again, and it ignores `check_run.rerequested`. Done when: a repeated delivery ID is acknowledged without work, re-request runs the check, and tests cover both.

### 7. Keep an exited sandbox's uncommitted work at `zt done`

- Labels: `deferred`, `area/launcher`
- Body: When a sandboxed agent exits with uncommitted changes, `zt done` brings home only commits, and `zt done --discard` drops the rest (T39). Done when: `zt done` commits the leftover work for the user on the session branch through the same strict bundle checks, and the M5 status file is exercised in a real sandbox in `scripts/e2e-openshell.sh`.

### 8. Semantic check of a decision's risk against its diff

- Labels: `security`, `deferred`, `area/decisions`
- Body: An agent can understate a decision's risk. The keyword floor raises obvious cases to high (T45). Done when: the coordinator compares the stated risk with the session's diff (paths and symbols), raises it when they disagree, and tests show an understated migration raised.

### 9. Session token through an OpenShell provider

- Labels: `security`, `deferred`, `area/launcher`
- Body: The agent runs as the same uid as the session token file and can read it, which ADR-0007 3.3 accepts (T40). Done when: the token reaches the coordinator through an OpenShell provider that injects it on egress, the file no longer exists in the sandbox, and `scripts/e2e-openshell.sh` proves the agent cannot read it.

### 10. Apple signing and notarization of the macOS binaries

- Labels: `security`, `deferred`, `area/release`
- Body: The Homebrew cask checks SHA-256 and removes quarantine from the verified binary, but the binaries are not signed by Apple or notarized (T57). Done when: the release signs and notarizes both macOS archives and the cask no longer touches quarantine. Needs an Apple Developer account (owner).

### 11. SLSA build provenance for release archives

- Labels: `security`, `deferred`, `area/release`
- Body: Images carry a keyless signature and SBOM, and archives an SSH signature, but neither has SLSA provenance (T51, T56). Done when: the release attaches provenance for each archive, and the docs show how to verify it.

### 12. Outbound webhook sender with SSRF range blocking

- Labels: `security`, `deferred`, `area/coordinator`
- Body: No outbound webhook sender exists, so T12 covers only model endpoints. When webhooks are built, the sender must resolve DNS once and block loopback, link-local, private, and metadata addresses unless an admin allows them, never follow redirects, sign bodies with HMAC-SHA256, and only admins may set URLs. Done when: `TestWebhookBlocksPrivateAddresses` (or similar) proves each block, the redirect refusal, and the signature, and T12 names it.

### 13. `zt admin claims release` command

- Labels: `deferred`, `area/cli`
- Body: Admins can release any session's claims through `POST /v1/sessions/{id}/claims/release` (T6), but the CLI has no command for it. Done when: `zt admin claims release <session> [--path ...|--all]` calls the route, a test covers it, and the generated CLI reference in the docs is regenerated (`make docs-gen`).

### 14. Opt-in telemetry counters and `zt admin telemetry`

- Labels: `deferred`, `area/telemetry`
- Body: Spec Section 9 asks for telemetry off by default, opt-in anonymous aggregate counters (active sessions, duplicates caught), a doc of exactly what is sent, and `zt admin telemetry` to view or disable it. Today nothing is sent at all. Done when: counters are opt-in, the docs list every field, `zt admin telemetry` shows and disables them, and a test proves nothing is sent while disabled.

### 15. Update the static sites' dependencies flagged by pnpm audit

- Labels: `security`, `dependencies`, `area/web`
- Body: `pnpm audit` reports in `web/docs` high GHSA-hmw2-7cc7-3qxx (form-data 4.0.4 through starlight-openapi > httpsnippet, fixed in 4.0.6), and in both `web/site` and `web/docs` moderate GHSA-g3hv-75wg-m249 (minimatch 10.2.6) and GHSA-qxr8-q827-836c (glob 13.0.7, through linkinator). All are build-time only. Done when: the dependencies are updated or overridden, `make security-scan` reports none, and the GHSA line is removed from `scripts/pnpm-audit-allow.txt`.
