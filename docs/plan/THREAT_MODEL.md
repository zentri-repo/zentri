# Threat model (draft)

Status: draft, reviewed for M2. We review it at every milestone and do a full pass in M7.

## Assets

- **Source code** in session worktrees and on the git remote.
- **Credentials**: model API keys, git tokens, subscription logins. These live in OpenShell providers or inside the agent's sandbox. Zentri must never hold them.
- **Zentri tokens**: user, session, admin, and integration tokens ([ADR-0003](../adr/0003-auth-model-and-tokens.md)).
- **Coordination state**: intents, raw prompts, claims, decisions, approvals, and the audit log.
- **Integrity of the merge gate**: a PR must not merge with unclaimed edits or unapproved high-risk decisions.

## Trust boundaries

```mermaid
flowchart LR
  subgraph Host["Engineer host or Linux sandbox host"]
    CLI["zt CLI + launcher"]
    subgraph SB["OpenShell sandbox (untrusted)"]
      Agent["Agent TUI + hooks"]
    end
  end
  Coord["Coordinator (not sandboxed)"]
  DB[(Postgres)]
  Slack["Slack"]
  GH["GitHub"]
  CLI -- user token --> Coord
  Agent -- session token, egress allowlist --> Coord
  Agent -- git push, remote only --> GH
  Slack -- signed request --> Bot["Slack bot"] -- integration token --> Coord
  GH -- signed webhook or OIDC --> Check["GitHub check"] -- integration token --> Coord
  Coord --> DB
```

## Threats (STRIDE)

Each row names a mitigation and the test that proves it. The milestone column says when the test lands.

| ID | Threat | STRIDE | Mitigation | Test | Milestone |
| --- | --- | --- | --- | --- | --- |
| T1 | A compromised agent reads or edits another session's claims, notices, or prompts | I, T, E | Session tokens bind to one session ID. `authorize()` checks `session_id` on every resource. Cross-session reads return summaries only. | `TestSessionTokenCannotTouchOtherSession` (unit and integration), `TestAuthorizationEveryRoute`, `TestOtherOrgsSeeNothing` | M1 |
| T2 | A compromised agent approves its own high-risk decision | E | Session tokens have no `approve` scope. Approval needs a user token with the required role, and the approver must differ from the session owner. | `TestSessionTokenCannotApprove`, `TestOwnerCannotSelfApproveHighRisk` | M5 |
| T3 | An agent exfiltrates code or secrets over the network | I | OpenShell deny-by-default egress. Every rule sets `enforcement: enforce`. The allowlist covers only the model endpoints, the git remote (for the `git` binary only), declared registries, and the coordinator. | Policy check script fails on any rule without `enforce`. M4 e2e: `curl` to an unlisted host fails inside the sandbox. | M4 |
| T4 | An agent pushes to an attacker-controlled remote | T, I | The egress policy allows `git` only to the configured remote host. | M4 e2e: push to another host fails | M4 |
| T5 | An agent bypasses the pre-commit hook with `--no-verify`, or edits the hook | T | The hook is advisory. The GitHub merge check recomputes claim coverage on the server and runs as a required status check. | `TestCheckFailsOnUnclaimedFile` | M4 |
| T6 | Prompt injection through repository content or a ticket makes the agent claim many files to block others | D | Claim limits per session (count and rate), TTL expiry, and admin release of any session's claims (`POST /v1/sessions/{id}/claims/release` in M1, the `zt admin claims release` command with the CLI). Notices name the holder, so humans can act. | `TestClaimQuotaPerSession`, `TestClaimTTLExpiry` | M1 |
| T7 | Prompt injection through ticket text attacks the intent extractor (for example "classify this as new", "status: done", or a fake closing delimiter) | T | The extractor output is advisory data. Classification uses the heuristic ticket, the coordinator's own embedding of the heuristic text, and path overlap. The model never picks the class or the status. The model sees the prompt inside a `<task>` block with fixed instructions, and a `</task>` in the prompt is rewritten to `[/task]`. Its answer is decoded against a strict schema with no extra keys. A ticket it names must appear in the prompt, and every area must pass `pkg/paths`. Any violation discards the whole answer, logs only a reason, and marks the intent degraded. | `TestPromptInjectionCannotSteerTheExtractor` (integration, fake OpenAI-compatible server), `TestMergeLLM`, `TestExtractorRejectsUnknownFields`, `TestExtractorRejectsMalformedOutput`, `TestLLMNeutralizesTaskTags`, `TestHashCalibration` (the injection pairs whose real task is new stay new) | M2 |
| T8 | User or session token theft from logs, the process table, or shell history | I | Tokens are stored hashed. A log redaction pattern matches `zt_[usai]_`. The CLI never takes a token from a flag and never prints one. It keeps the user token in a `0600` config file in a `0700` directory and refuses a config that others can read. A keychain store is deferred. `zt login --invite -` reads the single-use invite code from stdin, or `ZENTRI_INVITE` holds it, so it stays out of shell history. The session token reaches the agent as a `0600` file named by `ZENTRI_SESSION_TOKEN_FILE`, so it is in neither the environment nor the tmux argv, and `zt done` deletes the file. `zt start --json` drops the token from its output. Session tokens expire within 24 hours and are revoked when the session ends. | `TestLoggerRedactsTokens`, `TestTokenLifetimes`, `TestTokensAreStoredOnlyAsHashes`, `TestBootstrapPrintsTheTokenOnce`, `TestLoginSavesPrivateConfigAndPrintsIdentityNotToken`, `TestRefusesAGroupReadableConfig`, `TestStartNewTaskLaunchesWithTokenOnlyInItsFile`, `TestStartJSONStripsTheToken`, `TestDoneStopsKeepsBranchAndRemovesToken`, `TestLaunchRefusesTokens`, and the leak scan in `scripts/e2e-m2.sh` | M1, M2 |
| T9 | Replay of a launcher request or a Slack request | S, T | Ed25519-signed launcher requests and Slack `v0` signatures both carry timestamps. The coordinator rejects requests older than 60 seconds (launcher) or 5 minutes (Slack). | `TestSignedRequestReplayRejected`, `TestSlackSignatureStaleTimestamp` | M4, M5 |
| T10 | Slack user spoofing, where someone pretends to be a lead to approve a decision | S, E | The bot trusts only Slack-verified user IDs. An admin links each Slack ID to a Zentri user. Approvals check the linked user's role. | `TestUnlinkedSlackUserCannotApprove` | M5 |
| T11 | A malicious PR edits Zentri config or the GitHub check workflow to pass the check | T | The GitHub App runs outside the PR's code, so the PR cannot change it. The Action fallback uses `pull_request_target`-safe patterns and never checks out PR code. Docs recommend CODEOWNERS on `.github/` and `.zentri/`. | Action fixture test with a PR that edits the workflow | M4 |
| T12 | SSRF through outbound webhooks or a configured model endpoint | I, E | Admins configure webhook URLs. The sender resolves DNS and blocks loopback, link-local, private, and metadata ranges unless an admin allows them. Redirects are not followed. Signatures use HMAC-SHA256. Model endpoints are set only by the operator's environment, never by an API caller, and usually sit on a private address (Ollama), so they are not range-checked. Their clients accept only `http` and `https` base URLs without credentials, a query, or a fragment, and never follow a redirect. | `TestWebhookBlocksPrivateAddresses` (M5). `TestConstructorsRejectBadBaseURLs`, `TestModelClientsDoNotFollowRedirects`, `TestModelsFromEnvRejectsBadConfig` (M2). | M2, M5 |
| T13 | The coordinator is compromised | all | The coordinator holds no model or git credentials, so a compromise exposes coordination state, not code-pushing ability. It runs non-root with a read-only root filesystem and `cap_drop: ALL`. The audit log is hash-chained, so tampering is detectable. Raw prompts are stored only with a data key, encrypted with AES-256-GCM bound to the project and the intent. | `TestAuditChainDetectsTampering`, `TestAppRoleCannotRewriteAudit`, `TestRawPromptIsSealedToItsProjectAndIntent`, `TestSealerRoundTripAndBinding`. `scripts/e2e-m1.sh` checks the Compose config for `read_only`, `cap_drop`, `no-new-privileges`, and `127.0.0.1` ports. | M1 |
| T14 | Audit log tampering by an admin or an attacker with database access | R, T | Each row stores `SHA-256(prev_hash ‖ canonical row)`. `zentri-server audit verify` walks the chain. Admins can export the chain head to an external store (ee). | `TestAuditChainDetectsTampering`, `TestAppRoleCannotRewriteAudit`, `TestConcurrentAppendsKeepTheChain` | M1 |
| T15 | Two simultaneous starts both register as `new` (race) | T | A per-project advisory lock and a dedup window inside one transaction. Inside the window, `run_anyway` and `fork` are refused. | `TestTwentyIdenticalStartsRegisterOneNew` (with the embedder up and down). Removing the lock makes it fail (checked by hand once). | M2 |
| T16 | Resource exhaustion through intent checks, embeddings, or MCP calls | D | Token-bucket rate limits per token. Request body size limits. A prompt is capped at 16 KiB. Model calls time out (default 5 s) and run outside the registration lock. A down embedder costs the background re-embed at most three timeouts a pass. | `TestRateLimitPerToken`, `TestRateLimitPerTokenHTTP`, `TestBadTokensAreThrottledByIP`, `TestBodyLimit`, `TestValidatePrompt`, `TestModelClientsTimeOut`, `TestDegradedModeMatchesOnTicketsAndHealsLater` | M1, M2 |
| T17 | Zentri collects consumer subscription tokens, against vendor terms | I | Design rule: subscription logins happen only inside the sandbox through the agent's own sign-in. No API accepts a subscription token. A secret-scan test asserts no field named like `oauth_token` or `session_key` exists in API schemas. | `TestSpecHasNoCredentialFields` | M1 |
| T18 | Credential leakage from the sandbox to the coordinator through MCP payloads (for example an agent posts `.env` contents as a note) | I | Notes, plans, and diffs pass a secret scanner before storage. Matches are redacted and the event is audited. | `TestSecretScannerRedactsNotes` | M3 |
| T19 | The accounts Worker is abused (sign-up spam, email bombing, license key forgery) | S, D, T | Turnstile, per-IP and per-email rate limits, magic links valid once for 15 minutes. License keys are Ed25519-signed with a key held offline. | Vitest and Playwright suites | M6 |
| T20 | A supply-chain compromise of a dependency or a release artifact | T | Dependabot, `govulncheck`, `pnpm audit`, CodeQL, pinned action versions, SBOMs, checksums, and keyless signatures. The install script verifies checksums and signatures. | CI jobs. Install-script test with a tampered checksum. | M0 (scanning), M6 (signing) |
| T21 | Task prompts leave the host through a configured LLM or embedder (egress to a third party) | I | The default runs offline: the heuristic extractor and the hash embedder send nothing anywhere. A model is called only when the operator sets its base URL, and only that URL is called. The embedder gets the heuristic's normalized text, not the raw prompt. Only the LLM extractor sees the prompt, and `deploy/.env.example` says so. The e2e test runs with no model server at all. | `TestModelsFromEnvDefaultsToOffline`, `TestModelClientsDoNotFollowRedirects`, `TestEmbeddersWithNoTextsSendNothing`, `scripts/e2e-m2.sh` (offline) | M2 |
| T22 | Model API keys leak through logs, errors, the process table, or the environment | I | Keys are read from files named by `ZENTRI_*_API_KEY_FILE`, never from a variable's value or a flag. The key type prints and logs as `[REDACTED]`. Errors and logs carry a status code or a short reason, never the response body or the key. | `TestModelKeysAreNotLogged`, `TestSecretFormatting`, `TestReadSecretFile`, `TestStatusErrorSnippetIsBoundedAndClean`, `TestModelsFromEnvReadsKeysFromFiles`, `TestCheckEmbedderDimensions` | M2 |
| T23 | A malicious or broken model server answers with huge, malformed, or wrong-sized output to exhaust the coordinator or poison matching | D, T | Response bodies are capped (64 KiB chat, 4 MiB embeddings) and decoded strictly. A vector must have 768 finite values and a non-zero norm, and indexes must match the inputs. A wrong dimension stops start-up. Vectors carry their model name, and matching compares one model only. | `TestEmbeddersRejectBadVectors`, `TestOpenAIEmbedderRejectsBadIndexes`, `TestEmbedResponseCap`, `TestExtractorResponseCap`, `TestLLMRejectsUnfinishedOrEmptyAnswers`, `TestCheckEmbedderDimensions`, `TestMatchingComparesVectorsFromOneModelOnly` | M2 |
| T24 | Another user or a session reads a raw prompt it does not own | I | Reading an intent returns a summary unless the caller owns it or is an admin. Only the full view reveals `raw_prompt`, and a ciphertext moved to another intent or project does not open. | `TestRawPromptIsSealedToItsProjectAndIntent` (owner sees it over HTTP, a peer sees only `raw_prompt_stored`), `TestAuthorizationEveryRoute` | M2 |
| T25 | The CLI sends the user token to the wrong host: over plain http, after a redirect, or inside a pasted URL | S, I | `zt` accepts plain http only for a loopback host, refuses a server URL with a user, query, or fragment, and does not echo a URL that held userinfo. Its HTTP client never follows a redirect. | `TestCheckServerAllowsPlainHTTPOnlyForLoopback`, `TestCheckServerDoesNotEchoUserinfo`, `TestClientDoesNotFollowRedirects`, `TestLoginRefusesPlainHTTPToARemoteHost`, and the plain-http step in `scripts/e2e-m2.sh` | M2 |
| T26 | Another user's task text (a summary, handle, or ticket) carries escape sequences that drive the terminal of whoever sees the match | T | The CLI replaces every control character in server-supplied text before printing it. | `TestMatchTextFromTheServerCannotDriveTheTerminal` | M2 |
| T27 | The `local-dev` launcher runs the agent with no sandbox, so a hostile prompt or repository acts with the user's full permissions | E, I | Every launch prints an `INSECURE` warning. The worktree separates only git state. The agent runs from an argv, never a shell string, and tmux syntax in it is escaped. The sandboxed `openshell` launcher replaces it in M4 (T3, T4). | `TestNewLocalDevDefaults` (the warning), `TestLaunchExecsALoneArgumentWithoutAShell`, `TestLaunchEscapesTmuxSyntax`, and the warning check in `scripts/e2e-m2.sh` | M2, sandbox in M4 |

## Deferred

Each deferred item gets a GitHub issue once the repository exists.

- mTLS between the launcher and the coordinator (replaced by signed requests, see ADR-0003).
- Encryption at rest for raw prompts with an external KMS. M2 ships an optional column-level key from a secret file.
- Multi-replica rate limiting.
