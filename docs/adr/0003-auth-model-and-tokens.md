# 0003. Auth model and tokens

- Status: Accepted
- Date: 2026-11-24

## Context

The coordinator receives requests from five kinds of caller. Each caller has a different trust level:

| Caller | Runs where | Trust |
| --- | --- | --- |
| `zt` CLI | Engineer's host, over Tailscale SSH | Acts for one human |
| Agent inside a sandbox (MCP, hooks, pre-commit hook) | OpenShell sandbox | Untrusted. Can be prompt-injected. |
| Launcher | Host that runs OpenShell | Creates sandboxes and mints session tokens |
| Slack bot | Company infrastructure | Acts for many humans after Slack verifies them |
| GitHub merge check | GitHub App service or GitHub Actions runner | Reads PR facts. Never writes work state. |

Every caller is untrusted until it proves otherwise. A compromised agent must not reach another session's state, claim files for another session, or approve its own decisions.

## Decision

### Token format and storage

1. Every bearer token is `zt_<kind>_<base62 of 32 random bytes>`. The kinds are `u` (user), `s` (session), `a` (admin), `i` (integration). The prefix lets secret scanners and log redaction match tokens.
2. The coordinator stores only `SHA-256(token)` and a short display prefix. A 256-bit random token does not need a slow hash. Lookup is by hash, so there is no timing-sensitive string compare.
3. Every token row records its scopes, its owner, `created_at`, `expires_at`, `last_used_at`, and `revoked_at`. Every issue and revoke writes an audit log row.
4. Tokens never appear in logs. The logger redacts any value that matches `zt_[usair]_`.

### Token kinds

- **User tokens** (`zt_u_`). The CLI holds one per user. The scopes come from the user's role: `viewer`, `requester`, `engineer`, `lead`, or `admin`. The default lifetime is 90 days. The CLI stores the token in the OS keychain when one is available, and otherwise in a `0600` file under the user config directory.
- **Session tokens** (`zt_s_`). The launcher mints one per session and injects it into the sandbox. A session token is bound to one session ID and one project. Its scopes are only `claims:own`, `notices:own`, `plan:own`, `questions:create`, `decisions:propose`, `prd:update`, `notes:post`, `sessions:read`, and `diff:read`. A session token cannot approve, answer, or administer anything. It lives 8 hours and refreshes itself through `POST /v1/session/refresh` while the session heartbeats. The absolute limit is 24 hours. Ending the session revokes it.
- **Admin tokens** (`zt_a_`). These carry all scopes. The first admin token comes from `ZENTRI_BOOTSTRAP_ADMIN_TOKEN_FILE` at first start. The coordinator accepts the bootstrap token only while no admin user exists.
- **Integration tokens** (`zt_i_`). These serve the Slack bot and the GitHub App service. An admin issues them with fixed scopes: `slack:act-as-verified-user` or `checks:read`.

### How each caller authenticates

- **CLI login.** In v0.1 an admin creates a user and a one-time invite code (15-minute lifetime, single use). `zt login --server <url>` exchanges the code for a user token. An OAuth 2.0 device-code flow (RFC 8628) against an external identity provider comes with SSO in `ee/`.
- **Slack bot.** The bot verifies the Slack signing secret (`v0` HMAC-SHA256 over `X-Slack-Request-Timestamp` and the body), and it rejects timestamps older than 5 minutes. It then calls the coordinator with its integration token and the Slack user ID. The coordinator maps the Slack user ID to a Zentri user that an admin has linked. Unlinked Slack users get `requester` rights at most, and only when the admin has enabled that.
- **GitHub App.** The App service verifies `X-Hub-Signature-256` on webhooks. It calls GitHub with its App JWT and installation tokens. It calls the coordinator with an integration token scoped to `checks:read`.
- **GitHub Action fallback.** The Action requests a GitHub OIDC token with audience `zentri`. The coordinator verifies the token against GitHub's JWKS and checks that `repository` matches a configured project. No long-lived secret is stored in the repository.
- **Launcher to coordinator.** A launcher on the same host as the CLI uses the CLI's user token. A standalone launcher daemon (for Slack sessions) signs each request with an Ed25519 key that an admin registered. The signature covers the method, the path, a SHA-256 of the body, and a timestamp, and the coordinator rejects timestamps older than 60 seconds. Transport runs over Tailscale (WireGuard) or TLS.

### Authorization and limits

- One `authorize(principal, action, resource)` function makes every decision, so the rules live in one place.
- A session principal only touches resources whose `session_id` equals its own. Read scopes on other sessions return summaries, never raw prompts.
- Rate limiting uses a token bucket per token hash, in memory. The defaults are 20 requests per second with a burst of 60 for session tokens, and 10 requests per second for user tokens. A self-hosted install runs one coordinator, so in-memory limits are enough for v0.1.

## Consequences

- A stolen session token exposes one session for at most 24 hours. It cannot approve decisions or read other sessions' prompts.
- Admins must link Slack users to Zentri users before those users can approve decisions from Slack.
- Ed25519 request signing avoids running a private CA for mTLS. If we later run several coordinator replicas, rate limits must move to Postgres or Redis.
- The GitHub Action needs `permissions: id-token: write` in the workflow.

## Alternatives considered

- **mTLS between the launcher and the coordinator.** Rejected for v0.1. It needs a CA, certificate rotation, and client certificate distribution. Signed requests give the same proof of key possession with less to operate. Tailscale already encrypts the transport.
- **JWTs for session tokens.** Rejected. Opaque tokens with a database lookup can be revoked at once. Revocation on session end matters more than avoiding one indexed lookup.
- **Tailscale identity headers (`tailscale serve`) as the only CLI auth.** Deferred. This works only when the coordinator sits behind Tailscale. We may add it later as an optional login method.
- **Passwords for CLI login.** Rejected. Passwords add storage, reset flows, and phishing risk for no gain over invite codes and SSO.

## Amended 2026-11-30

Checked against the code at `1892786` before launch. The decision above stands as written in history. Where the code differs, the code is what ships:

- **User tokens.** The CLI stores the token only in a `0600` file under the user config directory (`cli/internal/app/login.go`). OS keychain support is deferred (ADR-0006, Consequences).
- **Session tokens.** The `openshell` launcher uploads the token into the sandbox as a `0600` file and passes only its path in `ZENTRI_SESSION_TOKEN_FILE`. It refuses to put a token in the environment (`pkg/launcher/openshell.go`).
- **Integration tokens.** The scopes are `slack:act-as-verified-user`, `checks:read`, and `metrics:read` (`server/internal/auth/principal.go`).
- **Unlinked Slack users.** They get no rights. The coordinator answers `403 slack_user_not_linked`, and the user links their own account with a one-time code ([ADR-0010](0010-slack-bot.md)).
- **GitHub Action.** There is no OIDC flow and no JWKS check. The Action calls the coordinator with a `ZENTRI_CHECK_TOKEN` integration token scoped to `checks:read`, and reads the pull request with the job's `GITHUB_TOKEN` under `pull-requests: read`. It needs no `id-token: write` (`integrations/github-check/README.md`).
- **Standalone launcher daemon.** Not built. Nothing signs requests with an Ed25519 launcher key, and Slack never starts agents (ADR-0010). Ed25519 appears only in license files ([ADR-0013](0013-accounts-and-license-keys.md)).

## Amended 2026-12-01

- **User tokens.** M8 slice B built the keychain store this ADR prefers, and the 2026-11-30 amendment's "only in a `0600` file" no longer holds. The CLI keeps the user token in the OS keychain under service `zentri` and account `HANDLE@SERVER`, and in the `0600` config file only where no keychain answers or `ZENTRI_TOKEN_STORE=file` says so. [ADR-0016](0016-cli-token-storage.md) records the library, the fallback, and the migration.
- **Rate limits.** The per-token and per-IP buckets above still live in each coordinator's memory. M8 slice C moved the per-session claim request limit to Postgres ([ADR-0005](0005-coordinator-persistence-claims-audit.md), amended 2026-12-01), the first limit that holds across replicas. The rest wait on the threat model's Deferred list.

## Amended 2026-12-13

[ADR-0028](0028-zt-join-and-browser-sign-in.md) adds a way to join from a browser. Its first build changes this ADR as follows:

- **Browser sessions** (`zt_b_`). A person who signs in on the coordinator's pages gets a token of this new kind, stored as a hash and held only in an `HttpOnly` cookie. It ends after 7 idle days or 30 days. Only the routes the pages use accept it, and they accept no other kind. The logger redacts it, and the codes `zt join` uses (`ztjoin_`).
- **Device flow.** The decision above puts a device-code flow in `ee/` with SSO. `zt join` has the shape of RFC 8628 and is core. OIDC, SAML and SCIM stay in `ee/`.
- **Not yet.** GitHub sign-in and the `superadmin` role are accepted in ADR-0028 and not built.
