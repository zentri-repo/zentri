# Accounts Worker

`accounts.zentri.dev` is a Cloudflare Worker with a D1 database. People join the early-access waitlist here. Once the admin approves their organization, they generate offline license keys for the self-hosted coordinator. [ADR-0013](../../docs/adr/0013-accounts-and-license-keys.md) is the design.

It serves:

- Sign-up and sign-in by emailed magic link, or by GitHub when it is configured. Turnstile guards both forms.
- A dashboard with the early-access status, licenses (generate, download, revoke, at most 5 active), downloads, the profile, a data export, and account deletion.
- An admin page for `ADMIN_EMAIL` that lists verified sign-ups, approves an org with a tier and seats, and exports CSV.
- `POST /webhooks/paddle`, which records signed Paddle events.
- A daily cron at 03:17 UTC that deletes expired rows.

The license file is an Ed25519-signed JSON envelope (ADR-0013 §9). The coordinator checks it offline against the public keys in `pkg/license/keys.go`.

## Local development

You need Node 22.18 or later and pnpm 11.

```sh
cd web/accounts
pnpm install --frozen-lockfile
cp .dev.vars.example .dev.vars
pnpm license:keygen --out /tmp/zentri-dev.jwk
```

In `.dev.vars`, set `LICENSE_SIGNING_KEY` to the one line in `/tmp/zentri-dev.jwk`, and `RATE_LIMIT_SECRET` to the output of `openssl rand -hex 32`. This key is a throwaway. Never use it for real licenses.

```sh
pnpm db:migrate:local
pnpm dev
```

Open <http://localhost:8787>. With `ENVIRONMENT=development` and an empty `RESEND_API_KEY`, mail is printed in the `pnpm dev` terminal, so copy the link from there. Sign up as `admin@example.com` to see the admin page. The Turnstile test keys in `.dev.vars.example` always pass. To run the cron once, open `http://localhost:8787/cdn-cgi/local/scheduled`.

## Commands

| Command | What it does |
| --- | --- |
| `pnpm dev` | Runs the Worker locally with `wrangler dev` and a local D1. |
| `pnpm db:migrate:local` | Applies `migrations/` to the local D1. |
| `pnpm test` | Runs the unit and integration tests in workerd with Vitest. |
| `pnpm e2e` | Runs the Playwright journey in Chromium against `wrangler dev`. |
| `pnpm lint` | ESLint, `tsc` for the Worker, the tests, and the Node scripts, then Prettier. |
| `pnpm format` | Rewrites files with Prettier. |
| `pnpm build` | Bundles the Worker into `dist/` with `wrangler deploy --dry-run`. It deploys nothing. |
| `pnpm types` | Regenerates `worker-configuration.d.ts` after a change to `wrangler.jsonc`. |
| `pnpm types:check` | Fails if `worker-configuration.d.ts` is out of date. |
| `pnpm license:keygen --out <path>` | Makes a signing key (ADR-0013 §12). |

`node scripts/issue-license.ts --key <private.jwk> < claims.json` signs one license with the Worker's own code. The Go interop test runs it.

## Tests

`pnpm test` runs every test inside workerd with `@cloudflare/vitest-plugin`, against a fresh local D1 that has the migrations applied. The Vitest config makes the signing key and the other secrets at the start of each run. Integration tests send requests to the app with fake Turnstile, email, GitHub, and clock adapters. Unit tests cover the pure modules and the adapters over a fake `fetch`. No test touches the network.

`pnpm e2e` starts the real Worker. Global setup makes a signing key, migrates a fresh D1, and writes dev vars to a temp dir outside git. It then starts `wrangler dev` on a free port with the console mail adapter and the Turnstile test keys. The test signs a user up, follows the emailed link, signs the admin in by link, approves the org, and downloads a license. It then checks the signature and the claims with `node:crypto`. Teardown stops wrangler and deletes the temp dir.

The E2E needs:

- Chromium for Playwright. Run `pnpm exec playwright install chromium`, or `pnpm exec playwright install --with-deps chromium` on a fresh Linux runner.
- Outbound HTTPS to `challenges.cloudflare.com`, because the browser loads the Turnstile widget. It is the only network the tests use.
- Two free local TCP ports, one for the Worker and one for its inspector.

## Vars and secrets

`wrangler.jsonc` holds the vars. Secrets are set per deploy and never committed. `secrets.required` in `wrangler.jsonc` lists the ones a deploy needs.

| Name | Kind | Value |
| --- | --- | --- |
| `PUBLIC_URL` | var | `https://accounts.zentri.dev`. Forms must post from this origin. |
| `ENVIRONMENT` | var | `production`. `development` allows the console mail adapter and the Turnstile test keys. |
| `EMAIL_FROM` | var | The sender of every email. |
| `TERMS_URL`, `TERMS_VERSION` | var | The terms link and the version a sign-up accepts. |
| `PRIVACY_URL`, `PRIVACY_VERSION` | var | The privacy notice link and its version. |
| `DOCS_URL` | var | The docs link on the dashboard. |
| `LICENSE_VALIDITY_DAYS` | var | How long a new license lasts. 365 by default. |
| `LICENSE_SIGNING_KEY` | required secret | The private Ed25519 JWK from `pnpm license:keygen` (ADR-0013 §12). |
| `TURNSTILE_SITE_KEY` | required secret | The widget's site key. It is public but differs per site, so it is set with the secrets. |
| `TURNSTILE_SECRET_KEY` | required secret | The widget's secret key. In the Cloudflare dashboard, open Turnstile, add a widget for `accounts.zentri.dev` in Managed mode, and copy both keys. |
| `RATE_LIMIT_SECRET` | required secret | The HMAC key for rate-limit rows. Use `openssl rand -hex 32`. |
| `ADMIN_EMAIL` | required secret | The admin's address. The admin signs up like anyone else, then signs in by link. |
| `RESEND_API_KEY` | required secret | A Resend sending key for `zentri.dev`. If it is empty in production, sign-up, sign-in, and approval answer 503. |
| `GITHUB_CLIENT_ID`, `GITHUB_CLIENT_SECRET` | optional secrets | A GitHub OAuth app with callback `https://accounts.zentri.dev/auth/github/callback`. Set both to turn on GitHub sign-in. |
| `PADDLE_WEBHOOK_SECRET` | optional secret | The Paddle notification secret for `https://accounts.zentri.dev/webhooks/paddle`. Without it the route answers 404. |

The first deploy runs from your machine, as in step 7 of `docs/plan/DEPLOY.md`. Wrangler refuses a first deploy without the required secrets, and secrets cannot be set before the Worker exists. Write them all to a `0600` file outside the repository, one `NAME=value` a line, deploy with it, and delete it.

```sh
install -m 600 /dev/null ~/zentri-accounts.env
printf 'LICENSE_SIGNING_KEY=%s\n' "$(cat <path to the private JWK>)" >> ~/zentri-accounts.env
# Add one NAME=value line for each other secret in secrets.required, and for the optional ones you use.
npx wrangler@4.169.1 deploy --secrets-file ~/zentri-accounts.env
rm ~/zentri-accounts.env
```

Later deploys from CI keep the secrets. Change one with `npx wrangler@4.169.1 secret put NAME` in `web/accounts`. To change the signing key, run `npx wrangler@4.169.1 secret put LICENSE_SIGNING_KEY < <path to the private JWK>`.

## Retention

The daily cron deletes these rows (ADR-0013 §2). Each run logs a count per table.

| Table | Deleted |
| --- | --- |
| `users` | 7 days after sign-up if the email was never verified, with their org and links. The email can then sign up again. |
| `magic_links` | 1 day after expiry. |
| `sessions` | At expiry, 7 days after sign-in. |
| `oauth_pending` | At expiry, after 30 minutes. |
| `rate_limits` | 1 day after the window ends. |
| `billing_events` | 90 days after receipt. |
| `orgs`, `licenses` | Kept until the account is deleted. Deleting the account removes every row for it. |

## The license signing key

ADR-0013 §12 is the key ceremony. It covers how to make the key, where to keep the offline copy, how to load it into the Worker, how to publish the public key in `pkg/license/keys.go`, and what to do on rotation or a leak. Never commit a private key or paste it anywhere.

## What is stubbed

- Paddle. The webhook checks the signature and records each event ID once. It takes no business action, so approval, tier, and seats are set by hand on the admin page.
- Email in development. With `ENVIRONMENT=development` and no `RESEND_API_KEY`, mail goes to the terminal. Production refuses the console adapter.
- Revocation. Revoking stops downloads, but an installed coordinator keeps working until the license expires. The coordinator is offline by design.
