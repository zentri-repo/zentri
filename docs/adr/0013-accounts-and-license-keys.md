# 0013. Accounts Worker and offline license keys

- Status: Accepted. M6 slice B builds it. Nothing is deployed, and no real email, OAuth app, or signing key exists yet.
- Date: 2026-11-30
- Deciders: owner (approved M6 on 2026-11-30), M6 lead

## Context

Zentri needs three things on the web before launch. People must be able to join the waitlist for Zentri Cloud and ask for Team or Business early access. Approved organizations need license keys that unlock `ee/` features in self-hosted installs. The owner needs a single view to approve people and export the list. Spec section 8.3 asks for this in `web/accounts`, a Cloudflare Worker with D1, in TypeScript. ADR-0001 put it there. ADR-0002 fixed the license rules. The coordinator verifies an Ed25519-signed key offline with an embedded public key and never phones home. Core features never change because of license state. `ee/` features stop 30 days after expiry.

The forces are these.

1. **Self-hosted installs may never reach the internet.** The coordinator cannot ask anyone whether a license is valid or revoked. Everything it needs is in the file and in the binary.
2. **The signing key is the whole trust root.** Whoever holds it can unlock `ee/` features in every install. It must never touch the repository, a log, or a test fixture.
3. **Sign-up is a public form.** Bots will fill it, and attackers will use it to send mail to strangers or to learn who has an account.
4. **We collect personal data.** GDPR applies to anyone in the EU who signs up. Store the minimum, say how long we keep it, and let people take it and delete it.
5. **No payments yet.** A merchant of record comes later. The code must have a place for it without building billing now.
6. **The owner has no Cloudflare resources, email provider, OAuth app, or signing key yet.** Everything must run locally against Miniflare, Cloudflare's documented Turnstile test keys, and a console email adapter.

## Decision

### 1. Shape

1. One Worker serves `accounts.zentri.dev`. It renders plain HTML pages on the server and needs no client JavaScript except the Turnstile widget. Hono routes the requests. zod parses every form and webhook body at the boundary.
2. Configuration lives in `web/accounts/wrangler.jsonc`, because Cloudflare now recommends JSON config for new projects. The spec named `wrangler.toml`. The `database_id` there is a placeholder until the owner creates the database. Secrets are listed under `secrets.required`, so Wrangler refuses to deploy without them. The Turnstile site key and the GitHub client ID are secrets too, though neither is secret, so `wrangler.jsonc` holds no per-deploy value and the same file serves every environment.
3. `createApp(deps)` builds the app. `deps` holds the clock, the random source, the email sender, the Turnstile verifier, the GitHub client, the merchant of record, and the logger. The Worker's `fetch` builds real ones from `env`. Tests pass fakes and the real D1.
4. The package stands alone like `integrations/slack-bot`. It has its own `pnpm-lock.yaml` and a `pnpm-workspace.yaml` with `engineStrict: true`.

### 2. Data

D1 holds eight tables. `web/accounts/migrations` holds the migrations, and Wrangler records them in `d1_migrations`.

| Table | Holds | Kept until |
| --- | --- | --- |
| `users` | email (lower case, unique), name, role, country, how they heard, agents used, consent times and versions, marketing opt-in and its time, GitHub user ID, `email_verified_at` | account deletion, or 7 days if never verified |
| `orgs` | one per user: company name, team size bucket, early-access status (`waitlisted`, `approved`), tier and seats once approved | account deletion |
| `magic_links` | SHA-256 of the token, user, purpose, expiry, use time | 1 day after expiry |
| `sessions` | SHA-256 of the session ID, user, CSRF token, expiry | expiry |
| `oauth_pending` | SHA-256 of an ID, GitHub user ID, verified email, name, for a new GitHub user who has not finished the form | expiry (30 minutes) |
| `licenses` | license ID, org, key ID, tier, seats, features, issue and expiry times, revocation time, the signed file | account deletion |
| `rate_limits` | HMAC of the IP or email, window start, count | 1 day after the window |
| `billing_events` | provider event ID, type, receipt time | 90 days |

A daily cron trigger deletes expired rows. No table stores an IP address, a user agent, or a raw token.

### 3. Sign-up and sign-in

1. **The form has exactly the spec's fields.** These are name, work email, company, team size (`1`, `2-10`, `11-50`, `51-200`, `201-1000`, `1000+`), agents used (multi-select, text names only), role, country (ISO 3166-1 alpha-2), and how they heard about us. Terms and privacy are separate required checkboxes. Marketing opt-in is a separate checkbox, unchecked by default. The Worker stores the time and the document version of each consent.
2. **Email is passwordless.** Sign-up and sign-in send a magic link. The token is 32 random bytes, stored as SHA-256, valid for 15 minutes, used once. Opening the link shows a page with one button. The button's POST consumes the token, so a mail scanner that fetches the link does not use it up. The first use marks the email verified and starts a session. No session exists before that.
3. **Responses never reveal an account.** Sign-up and sign-in answer the same page whether or not the email exists. A sign-up for a verified email sends a sign-in link instead. A sign-up for an unverified email replaces its fields and sends a new link.
4. **GitHub OAuth is optional.** The button appears only when `GITHUB_CLIENT_ID` and `GITHUB_CLIENT_SECRET` are both set. The flow uses `state` and PKCE (`S256`), both in a short-lived `__Host-` cookie. It asks only for `read:user user:email`. The Worker takes the primary email that GitHub marks verified and counts it as verified. A known GitHub ID or verified email signs in. A new person finishes the same form, without the email field, before the account exists. The GitHub access token is used for two calls and dropped. It is never stored.

### 4. Sessions, CSRF, and headers

1. The session cookie is `__Host-zentri_session` with `Secure`, `HttpOnly`, `SameSite=Lax`, and `Path=/`. Its value is 32 random bytes. D1 stores its SHA-256. A session lasts 7 days. Sign-in issues a new ID. Sign-out and account deletion delete the row.
2. Every change is a POST. Each POST must carry an `Origin` equal to the Worker's own origin. Every form behind a session also carries the session's CSRF token, compared in constant time. Only the billing webhook skips both, and it verifies a signature instead.
3. Every page sends a CSP that allows scripts and frames only from itself and `challenges.cloudflare.com`, plus HSTS, `X-Content-Type-Options: nosniff`, `Referrer-Policy: no-referrer`, and `frame-ancestors 'none'`.

### 5. Bots and rate limits

1. Sign-up and sign-in need a Turnstile token. The Worker checks it with `siteverify` and sends the visitor's IP and an idempotency key. It checks the action and, outside Cloudflare's test secrets, the hostname. Tests use Cloudflare's documented test keys. Production refuses a test secret.
2. Rate limits are fixed windows counted in D1, keyed by HMAC-SHA256 of the IP or the email with the `RATE_LIMIT_SECRET`.

   | Limit | Key | Window |
   | --- | --- | --- |
   | 10 sign-up or sign-in posts | IP | 10 minutes |
   | 3 magic links sent | email | 1 hour |
   | 20 OAuth starts or link confirmations | IP | 10 minutes |
   | 10 licenses generated | org | 1 day |

   An org also holds at most 5 licenses that are neither revoked nor expired. Over a limit the Worker answers 429 with a generic page.

### 6. Email

An `EmailSender` interface has one method, `send`. The Resend adapter posts to `https://api.resend.com/emails` with the `RESEND_API_KEY` and an `Idempotency-Key` built from the message's purpose and record ID. The console adapter prints the whole message, link included, for local development. It throws unless `ENVIRONMENT` is `development`, so it cannot run in production. Production with no API key answers 503 rather than drop mail.

### 7. Dashboard and admin

1. The dashboard shows the profile (editable), the org, early-access status, licenses, and downloads. Downloads are the install command and links to the docs and releases.
2. An approved org can generate a license, download it again, and revoke it. A waitlisted org sees that it is on the waitlist, and no button.
3. The admin is the one verified user whose email equals the `ADMIN_EMAIL` secret. Anyone else gets 404 from `/admin`. The admin lists verified sign-ups, approves an org with a tier and a seat count, and downloads a CSV. Approval sends an email. The CSV quotes fields per RFC 4180. A field that starts with `=`, `+`, `-`, `@`, a tab, or a carriage return gets a leading `'`, so a spreadsheet does not run it as a formula.

### 8. Privacy

1. `GET /account/export` returns everything stored about the user as JSON. `POST /account/delete` deletes the user, the org, sessions, links, and licenses at once. An installed license keeps working until it expires, because the coordinator is offline.
2. `web/accounts/README.md` publishes the retention table in section 2.
3. Logs are JSON lines with an event name, a request ID, record IDs, and an outcome. The logger's type accepts no other field, so it cannot take an email, a name, an IP, a token, a cookie, or a license file.

### 9. License file

A license is a small JSON envelope. The signature covers the exact bytes of the claims, so neither side has to canonicalize JSON.

```json
{"v": 1, "kid": "<16 hex>", "claims": "<base64url of the claims JSON>", "sig": "<base64url Ed25519 signature>"}
```

1. The signed message is the ASCII string `zentri-license-v1.` followed by the `claims` string. The prefix keeps the key from signing anything else by accident.
2. `kid` is the first 8 bytes of SHA-256 of the raw 32-byte public key, in hex. Both sides derive it, so a wrong `kid` cannot sit next to a key.
3. The claims are `lid` (license ID), `org` (org ID), `org_name`, `tier` (`team` or `business`), `seats` (a positive integer), `iat` and `exp` (Unix seconds), and `features` (strings). A verifier ignores claims it does not know. A claim that changes what the license allows needs `v: 2`.
4. The features are those named in ADR-0002: `sso`, `scim`, `audit_export`, `multi_org`, `approval_policies`, `slack_advanced`, and `analytics`. The coordinator ignores a name it does not know.
5. The Worker maps tier to features in one table. Team gets `slack_advanced`, `approval_policies`, and `analytics`. Business gets all seven. Licenses last `LICENSE_VALIDITY_DAYS`, 365 by default.

### 10. Signing in the Worker

The `LICENSE_SIGNING_KEY` secret holds the private key as an Ed25519 JWK. The Worker imports it with WebCrypto as non-extractable and signs with it. The signing module uses only WebCrypto and erasable TypeScript, so Node runs the same file. The Go interop test uses that to sign with the Worker's code. The Worker stores each signed file, so a download returns the same bytes.

### 11. Verifying in the coordinator

1. `pkg/license` is pure Go under Apache-2.0, so `ee/` can import it. It parses and verifies a file against a set of trusted keys, and it computes a status for a given time.
2. The trusted public keys sit in `pkg/license/keys.go` as a table from `kid` to key. A test checks that each `kid` matches its key. The table was empty until the owner's key ceremony on 2026-12-03, which added `kid` `97cae0f56b5d160e`.
3. A status has one phase.

   | Phase | When | `ee/` features | Coordinator logs |
   | --- | --- | --- | --- |
   | `none` | no license installed | off | nothing |
   | `active` | more than 30 days before `exp` | on | nothing |
   | `expiring` | 30 days or fewer before `exp` | on | a warning once a day |
   | `grace` | up to 30 days after `exp` | on | a warning once a day |
   | `lapsed` | more than 30 days after `exp` | off | a warning once a day |

4. `Status.Allows(feature)` is true when the feature is in the license and the phase is `active`, `expiring`, or `grace`. This is the only gate `ee/` gets. No core code path reads license state except the two routes below and the warning loop.
5. Seats are shown, not enforced. When active human users outnumber seats, the status carries a warning. Nothing is blocked.
6. The license lives in a one-row Postgres table, so every replica sees it. The coordinator loads it at start, swaps it on install, and reads it again every hour.
7. `PUT /v1/admin/license` takes the file as the body, at most 16 KiB, and returns the status. It needs `license.install`, rule `admin`. It refuses a bad file with 422 `license_invalid` and a file past its grace with 422 `license_expired`, and the old license stays. The audit chain records `license.installed` with the license ID, org, tier, and expiry. `GET /v1/admin/license` returns the status and needs `license.read`, rule `admin`.
8. `zt admin license install <file>` reads the file, sends it, and prints the status and any warning. `zt admin license show` prints the current status.

### 12. Key ceremony and rotation

**Generating the key.** The owner does this once, on their own machine.

1. Run `pnpm license:keygen --out <path>` in `web/accounts`. It writes the private JWK to `<path>` with mode 0600. It prints only the `kid`, the public key, and the Go line for `pkg/license/keys.go`. It never prints the private key.
2. Keep an offline copy of the file in a password manager or on an encrypted drive.
3. Store it as the Worker secret `LICENSE_SIGNING_KEY`, as [DEPLOY.md](../plan/DEPLOY.md) step 7 says. This is a deploy step, so it waits for the owner.
4. Commit the public line in a pull request. Delete the working copy of the private file.

**Rotating.** Rotate yearly or at once on any suspicion.

1. Generate a new key. Add its line to `keys.go` next to the old one, and release.
2. Once installs have that release, switch the Worker secret to the new key. New licenses carry the new `kid`.
3. Keep the old `kid` until every license it signed is past its grace, which is at most 395 days with the default validity. Then remove it.

**After a leak.** Remove the leaked `kid` in a patch release. Switch the Worker to a new key, and re-sign each active license for its org to download. A coordinator that never upgrades keeps trusting the leaked key. That only unlocks `ee/` features on that one install. Core features never depend on a license, so this is an accepted risk.

**Revocation.** Revoking in the dashboard stops downloads and marks the license. An installed copy keeps working until it expires. The coordinator is offline by design, so it cannot learn of a revocation.

### 13. Merchant of record

A `MerchantOfRecord` interface turns a verified webhook into a `BillingEvent`. The first adapter is a stub for Paddle Billing at `POST /webhooks/paddle`. It reads `Paddle-Signature: ts=<unix>;h1=<hex>`, computes HMAC-SHA256 of `<ts>:<raw body>` with `PADDLE_WEBHOOK_SECRET`, and accepts any `h1` that matches in constant time, because Paddle sends two during a secret rotation. It refuses a timestamp more than 5 minutes off. It records the `event_id`, so a retry changes nothing, and answers 200 at once. It takes no business action yet. A bad or stale signature, or a body that is not a Paddle event, gets 400. Without the secret the route answers 404.

### 14. Tests

1. Vitest unit tests cover the pure modules. These are forms, CSV, rate-limit windows, license signing, the Turnstile, Resend, and GitHub adapters over a fake `fetch`, and the Paddle signature.
2. Workers integration tests run in workerd through `@cloudflare/vitest-plugin`. They use a real local D1 with the migrations applied, and fakes for email, Turnstile, and GitHub.
3. A Playwright test runs `wrangler dev` with local D1, the console email adapter, and Turnstile test keys. It signs up, reads the link from the Worker's output, verifies, has the admin approve, generates a license, and checks its signature.
4. `pkg/license` has unit tests over 80 percent coverage. A Go integration test generates an Ed25519 pair at test time and signs a license with the Worker's own signing module under Node. It installs the license through the coordinator API against Postgres and checks the status. It skips when Node is missing locally and fails in CI.
5. `make build test lint` runs the Worker's build, unit and integration tests, and lint. `make test-accounts-e2e` runs Playwright. CI runs both.

## Consequences

- People can join the waitlist and get early access as soon as the owner deploys. Self-hosted installs unlock `ee/` features without phoning home.
- The owner now holds a signing key that no one can replace without a release. Losing it means a rotation. Leaking it means a patch release.
- A revoked or deleted license keeps working until it expires. Validity is the only lever on that, so 365 days is a business choice, not a technical one.
- Seat counts are advisory until the owner decides to enforce them. Enforcing them would need ADR-0002's rule that core never changes to hold.
- The Worker has one admin, chosen by email. More admins need roles in D1.
- The Go interop test needs Node 22.18 or later in CI, for type stripping.
- `ee/` has a gate to call but no features yet. The interface for registering `ee/` packages lands with the first one.

## Alternatives considered

- **A signed JWT (EdDSA).** Rejected. JWT libraries differ on `alg` handling, and a header that picks its own algorithm is a known trap. Our envelope has one algorithm and one prefix, and both sides verify the same bytes.
- **Signing canonical JSON.** Rejected. Go and JavaScript serialize differently. Signing the exact base64url bytes avoids that class of bug.
- **Online license checks.** Rejected by ADR-0002. Self-hosted installs may be air-gapped.
- **Passwords.** Rejected. They add storage, reset flows, and a breach target. Email links and GitHub cover sign-in.
- **The Workers Rate Limiting binding.** Rejected for now. Its windows are only 10 or 60 seconds, it counts per Cloudflare location, and its counts are eventually consistent. A per-email limit needs an hour. A zone WAF rule can add per-IP limits at deploy time.
- **Postmark.** It would work as well. Resend has a plain JSON API with idempotency keys, and the interface keeps a switch to one file.
- **Lemon Squeezy.** Rejected. It no longer accepts new sign-ups and shuts down on 2027-03-31.
- **A React or Astro dashboard.** Rejected. Server-rendered forms need no build step, no client state, and no CORS. The pages are few.
- **Storing the license in a file on the coordinator host.** Rejected. A one-row table works across replicas and lets `zt admin license install` work remotely.

## Versions targeted

Checked on 2026-11-30.

| Component | Version or shape | Source |
| --- | --- | --- |
| Wrangler | 4.169.1, Node 22.12 or later. `wrangler.jsonc` recommended for new projects. `secrets.required`, `triggers.crons`, `d1_databases[].migrations_dir`. | npm, developers.cloudflare.com/workers/wrangler/configuration |
| D1 migrations | `wrangler d1 migrations apply <DB> --local [--persist-to <dir>]`. Default folder `migrations/`, table `d1_migrations`. | developers.cloudflare.com/d1/reference/migrations, /workers/wrangler/commands/d1 |
| Workers test runner | `@cloudflare/vitest-plugin` 1.10.1 with vitest 5.1.2. It replaces `@cloudflare/vitest-pool-workers`, which is deprecated at 0.23.0. `cloudflareTest()`, `readD1Migrations()`, `applyD1Migrations()`. | npm, package types |
| Workers Web Crypto | Ed25519 sign and verify, JWK import. `crypto.subtle.timingSafeEqual`. | developers.cloudflare.com/workers/runtime-apis/web-crypto |
| Rate Limiting binding | Periods of 10 or 60 seconds. Per location, eventually consistent. | developers.cloudflare.com/workers/runtime-apis/bindings/rate-limit |
| Turnstile | `POST https://challenges.cloudflare.com/turnstile/v0/siteverify` with `secret`, `response`, `remoteip`, `idempotency_key`. Tokens last 300 seconds, are single use, and are at most 2048 characters. Test site keys `1x00000000000000000000AA` (pass) and `2x00000000000000000000AB` (fail). Test secrets `1x0000000000000000000000000000000AA` (pass) and `2x0000000000000000000000000000000AA` (fail). | developers.cloudflare.com/turnstile |
| Hono | 4.13.23: `hono/csrf`, `hono/secure-headers`, `hono/cookie`, `hono/html`. | npm |
| Resend | `POST https://api.resend.com/emails`, `Authorization: Bearer`, `Idempotency-Key` up to 256 characters, kept 24 hours. | resend.com/docs/api-reference/emails/send-email |
| GitHub OAuth | `https://github.com/login/oauth/authorize` with `state` and `code_challenge` (`S256` only). `POST https://github.com/login/oauth/access_token` with `code_verifier` and `Accept: application/json`. Codes last 10 minutes. `GET /user/emails` needs `user:email`. `X-GitHub-Api-Version: 2026-03-10`. | docs.github.com |
| Paddle Billing webhooks | `Paddle-Signature: ts=…;h1=…`, HMAC-SHA256 of `ts:body`, several `h1` during rotation. Answer 200 within 5 seconds. Deduplicate by `event_id`. | developer.paddle.com/webhooks |
| Lemon Squeezy | No new sign-ups. Shuts down 2027-03-31. | docs.lemonsqueezy.com |
| Playwright | `@playwright/test` 1.65.1. | npm |
| Go | 1.26, `crypto/ed25519` from the standard library. | go.mod |
