# Deploying zentri.dev and releasing Zentri

The owner's runbook. Nothing here has been done. No DNS record exists, no Cloudflare project exists, and nothing is published. Follow the steps in order. Each one says where to do it and how to check it. [ADR-0014](../adr/0014-distribution-and-deploy.md) records why it works this way.

| Host | What | Served by | Built from |
| --- | --- | --- | --- |
| `zentri.dev` | Marketing site | Pages project `zentri-site` | `web/site` |
| `docs.zentri.dev` | Documentation | Pages project `zentri-docs` | `web/docs` |
| `get.zentri.dev` | `install.sh` at `/`, and `install.ps1` | Pages project `zentri-get` | `deploy/install`, by `scripts/build-get-site.sh` |
| `accounts.zentri.dev` | Registration and licenses | Worker `zentri-accounts`, with D1 `zentri-accounts` | `web/accounts` |
| `cloud.zentri.dev`, `status.zentri.dev` | Reserved | Nothing | Nothing |

Run every `wrangler` and `gh` command below in your own terminal, from the repository root unless a step says otherwise. Do not run them through an AI coding agent. Wrangler 4.169.1 detects agent sessions and, for a Pages project that does not exist yet, deploys a Worker in its place.

## 0. Decide first

- **Make `zentri-repo/zentri` public before the first release.** While it is private, GitHub serves release assets only with a token, so `curl -fsSL https://get.zentri.dev | sh` gets 404. Environments with required reviewers, which hold the release and deploy secrets, need a public repository or GitHub Enterprise. Keyless cosign also writes the repository's name to the public Rekor log on every release.
- **Do not add any secret below while the repository is private on the free plan.** Without environment protection, an environment secret is open to any workflow run that names the environment.
- **Legal review of `ee/LICENSE`** before a release that ships `ee/` code ([NEEDS.md](NEEDS.md)).

You need `gh` signed in as an owner of `zentri-repo`, Node 22 with `npx`, and OpenSSH 8.1 or later (`ssh -V`).

## 1. GitHub repository settings

In `zentri-repo/zentri`, Settings:

1. **Environments.** Create three. For each, tick **Required reviewers** and add yourself. Leave **Prevent self-review** off, so you can approve runs you start. Under **Deployment branches and tags**, pick **Selected branches and tags** and add one rule.

   | Environment | Rule | Secrets (steps 2, 3, 5) |
   | --- | --- | --- |
   | `release` | Tag `v*` | `ZENTRI_RELEASE_SIGNING_KEY`, `HOMEBREW_TAP_TOKEN`, and the five `MACOS_*` secrets of step 12 if you notarize |
   | `cloudflare-pages` | Branch `main` | `CLOUDFLARE_API_TOKEN` (the Pages token), `CLOUDFLARE_ACCOUNT_ID` |
   | `cloudflare-accounts` | Branch `main` | `CLOUDFLARE_API_TOKEN` (the Worker token), `CLOUDFLARE_ACCOUNT_ID` |

2. **Rules > Rulesets > New tag ruleset.** Name it `release tags`, set enforcement **Active**, target tags matching `v*`, and tick **Restrict creations**, **Restrict updates**, and **Restrict deletions**. Add **Repository admin** to the bypass list. Only admins can then make a release tag.
3. **Actions > General.** Keep **Workflow permissions** at **Read repository contents and packages permissions**. Every workflow asks for what it needs.
4. Do not set the variables `ZENTRI_RELEASE_ENABLED` or `ZENTRI_DEPLOY_ENABLED` yet. Steps 8 and 11 set them.

Check: `gh api repos/zentri-repo/zentri/environments --jq '.environments[].name'` prints the three names.

## 2. Homebrew tap

1. Create the public repository `zentri-repo/homebrew-tap` with a README. Users install with `brew install --cask zentri-repo/tap/zentri`.
2. Create a fine-grained personal access token. Resource owner `zentri-repo`, **Only select repositories** with `homebrew-tap`, permission **Contents: Read and write**, and an expiry of at most one year. If the organization does not allow fine-grained tokens, allow them in the organization's settings first.
3. Store it. `gh secret set` asks for the value and does not echo it.

   ```sh
   gh secret set HOMEBREW_TAP_TOKEN --env release --repo zentri-repo/zentri
   ```

## 3. Release key ceremony

The installers trust one SSH Ed25519 key. Until this step they trust a placeholder, so every install stops at the signature check, and `scripts/build-get-site.sh` refuses to build `get.zentri.dev`.

1. On a machine you trust, make the key. It has no passphrase, because the release job signs without a prompt. Your password manager keeps the only other copy.

   ```sh
   umask 077
   mkdir -p ~/zentri-release-key
   ssh-keygen -t ed25519 -N '' -C release@zentri.dev -f ~/zentri-release-key/zentri-release
   cat ~/zentri-release-key/zentri-release.pub
   ```

2. Put the public key into both installers, on a branch.

   ```sh
   key=$(cat ~/zentri-release-key/zentri-release.pub)
   sed -i.bak "s|^release_key=.*|release_key='$key'|" deploy/install/install.sh
   sed -i.bak "s|^\$ReleaseKey = .*|\$ReleaseKey = '$key'|" deploy/install/install.ps1
   rm deploy/install/install.sh.bak deploy/install/install.ps1.bak
   scripts/check-release-key.sh ~/zentri-release-key/zentri-release
   make test-install
   ```

   `check-release-key.sh` prints only public keys and exits 0 when both installers match the private key. Open a pull request with the two changed lines and merge it.

3. Save the private key file in your password manager. Then store it for the release job and delete the local copy. Keep `zentri-release.pub`.

   ```sh
   gh secret set ZENTRI_RELEASE_SIGNING_KEY --env release --repo zentri-repo/zentri < ~/zentri-release-key/zentri-release
   rm ~/zentri-release-key/zentri-release
   ```

To rotate the key, repeat this step and deploy `get` again (step 8). Installers saved before the rotation refuse new releases. If the key leaks, delete the secret at once, rotate, and publish a security advisory.

## 4. Cloudflare account and the zentri.dev zone

1. In the Cloudflare dashboard, **Add a domain**: `zentri.dev`, Free plan. If the domain is registered elsewhere, set the two nameservers Cloudflare shows at your registrar, and wait until the zone is **Active**.
2. **DNS > Settings > DNSSEC > Enable.** With Cloudflare Registrar this is complete. With another registrar, copy the DS record Cloudflare shows into the registrar.
3. **SSL/TLS.**
   - Overview: encryption mode **Full (strict)**.
   - Edge Certificates: **Always Use HTTPS** on, **Minimum TLS Version** 1.2, **TLS 1.3** on, **Automatic HTTPS Rewrites** on.
   - Edge Certificates > **HTTP Strict Transport Security**: enable, max-age 6 months, include subdomains, no-sniff. Leave **Preload** off: the whole `.dev` TLD is already on the preload list, so the flag adds nothing and is slow to undo.
   - Applied to `zentri.dev` on 2026-12-02.
4. Do not add CAA records. Cloudflare picks the certificate authority for its edge certificates.
5. Note the **Account ID** from the zone's overview page.

## 5. Cloudflare API tokens

My Profile > API Tokens > Create Token > **Create Custom Token**. Make two, each limited to your account, and to the `zentri.dev` zone where a zone permission appears.

| Token | Permissions | Goes to |
| --- | --- | --- |
| `zentri pages deploy` | Account: Cloudflare Pages: Edit | `cloudflare-pages` |
| `zentri accounts deploy` | Account: Workers Scripts: Edit. Account: D1: Edit. Zone: Workers Routes: Edit. | `cloudflare-accounts` |

```sh
gh secret set CLOUDFLARE_API_TOKEN  --env cloudflare-pages    --repo zentri-repo/zentri
gh secret set CLOUDFLARE_ACCOUNT_ID --env cloudflare-pages    --repo zentri-repo/zentri
gh secret set CLOUDFLARE_API_TOKEN  --env cloudflare-accounts --repo zentri-repo/zentri
gh secret set CLOUDFLARE_ACCOUNT_ID --env cloudflare-accounts --repo zentri-repo/zentri
```

Paste the matching token at each prompt. If a CI deploy of the Worker fails on the custom domain, add Zone: DNS: Edit to the Worker token.

## 6. Pages projects

Sign wrangler in with your own account, then make the three projects once.

```sh
npx wrangler@4.169.1 login
npx wrangler@4.169.1 pages project create zentri-site --production-branch main --force
npx wrangler@4.169.1 pages project create zentri-docs --production-branch main --force
npx wrangler@4.169.1 pages project create zentri-get  --production-branch main --force
```

`--force` keeps each project on Cloudflare Pages. Without it, wrangler 4.169 tries to turn the command into a Workers deploy and fails. Later `pages deploy` commands need no flag once the project exists.

Each project gets `<name>.pages.dev`. If Cloudflare adds a suffix because the name is taken, use the name it shows in step 9.

## 7. The accounts Worker

`web/accounts` is slice B's Worker ([ADR-0013](../adr/0013-accounts-and-license-keys.md)). Its README lists each secret and how to make the license signing key.

1. Make the database. Copy the `database_id` it prints.

   ```sh
   npx wrangler@4.169.1 d1 create zentri-accounts
   ```

2. On a branch, edit `web/accounts/wrangler.jsonc`. Replace the placeholder `database_id` (`00000000-…`) with the real one. Make sure it has this route, which makes `accounts.zentri.dev` a Workers custom domain. Merge the pull request.

   ```jsonc
   "routes": [{ "pattern": "accounts.zentri.dev", "custom_domain": true }],
   ```

3. Apply the migrations.

   ```sh
   cd web/accounts
   pnpm install --frozen-lockfile
   npx wrangler@4.169.1 d1 migrations apply DB --remote
   ```

4. Deploy the first time from your machine. Wrangler refuses a first deploy whose required secrets are not set, and secrets cannot be set before the Worker exists. Put them in a `0600` file outside the repository, one `NAME=value` a line, deploy with it, and delete it.

   ```sh
   install -m 600 /dev/null ~/zentri-accounts.env
   # Edit ~/zentri-accounts.env: one line per secret in web/accounts/wrangler.jsonc secrets.required,
   # and the optional ones you use.
   npx wrangler@4.169.1 deploy --secrets-file ~/zentri-accounts.env
   rm ~/zentri-accounts.env
   ```

   Later deploys from CI keep these secrets. Change one with `npx wrangler@4.169.1 secret put NAME` in `web/accounts`.

Cloudflare creates the DNS record and certificate for `accounts.zentri.dev` during the deploy. It fails if a DNS record for `accounts` already exists, so do not make one by hand.

## 8. Deploy the Pages sites

1. Turn deploys on.

   ```sh
   gh variable set ZENTRI_DEPLOY_ENABLED --body true --repo zentri-repo/zentri
   ```

2. For each of `site`, `docs`, and `get`: Actions > **deploy-web** > **Run workflow** on `main`, pick the target, and approve the `cloudflare-pages` environment when the run asks. `get` fails until step 3 is merged.
3. Later Worker deploys use the same workflow with target `accounts` and the `cloudflare-accounts` environment. It applies D1 migrations, then deploys.

Check: each project's **Deployments** tab in the dashboard shows a production deployment from `main`.

## 9. Custom domains and DNS records

For each Pages project: Workers & Pages > the project > **Custom domains** > **Set up a custom domain**, and enter its host. Cloudflare creates the record and the certificate. A CNAME made by hand without this step gets error 522.

The custom domain must exist first, but on 2026-12-02 adding it through the API (`POST /accounts/{id}/pages/projects/zentri-site/domains`) did not create the record: the domain stayed at "CNAME record not set". Adding the CNAME by hand in DNS > Records, proxied, made it Active within a minute. Wrangler's OAuth login has no DNS permission, so this step is done in the dashboard.

These are the records for `zentri.dev` when you are done. Every one is proxied.

| Name | Type | Content | Made by |
| --- | --- | --- | --- |
| `zentri.dev` (`@`) | CNAME, flattened at the apex | `zentri-site.pages.dev` | Custom domain on `zentri-site` |
| `docs` | CNAME | `zentri-docs.pages.dev` | Custom domain on `zentri-docs` |
| `get` | CNAME | `zentri-get.pages.dev` | Custom domain on `zentri-get` |
| `accounts` | Worker | `zentri-accounts` | The Worker's custom domain route (step 7) |
| `cloud` | none | Reserved | Do not create |
| `status` | none | Reserved | Do not create |

Optional, `www.zentri.dev`: add an `AAAA` record `www` with content `100::`, proxied. Then Rules > Redirect Rules > the template **Redirect from WWW to root**, with request URL `https://www.zentri.dev/*`, target `https://zentri.dev/${1}`, status 301, and **Preserve query string**. Plain `http://www` needs **Always Use HTTPS** (step 4) to reach the rule.

Other records are not part of these sites. The email provider for magic links (slice B) gives its own SPF, DKIM, and MX records in its dashboard. Email Routing (Email > Email Routing > Settings > **Add missing records**) adds three `route*.mx.cloudflare.net` MX records, an SPF TXT, and a DKIM TXT. Its routing rules forward `security@` and `rcfrias@` to the owner's verified inbox.

## 10. Check

```sh
curl -sI https://zentri.dev | head -1                       # HTTP/2 200
curl -sI https://docs.zentri.dev | head -1                  # HTTP/2 200
curl -fsSL https://get.zentri.dev | cmp - deploy/install/install.sh && echo same
curl -sI https://get.zentri.dev | grep -i -E '^(content-type|strict-transport-security|x-content-type-options):'
curl -fsSL https://get.zentri.dev/install.ps1 | cmp - deploy/install/install.ps1 && echo same
curl -sI http://get.zentri.dev | head -3                    # 301 to https://
curl -sI https://accounts.zentri.dev | head -1              # a response from the Worker, not 522 or 1016
curl -s 'https://zentri.dev/zentri?go-get=1' | grep go-import   # only once web/site serves the vanity import tag
```

Then `dig +short DS zentri.dev` shows the DS record, and `dig +dnssec zentri.dev` shows the `ad` flag through a validating resolver.

## 11. First release

The first tag is the release candidate `v0.1.0-rc.1` ([ADR-0015](../adr/0015-release-candidate-demo-and-notarization.md)). Run the steps below with `v0.1.0-rc.1` in place of `v0.1.0` and the image tag `0.1.0-rc.1` in place of `0.1.0`. A candidate publishes as a GitHub prerelease, so three things differ: GoReleaser does not update the tap, the image's `latest` tag does not move, and `releases/latest` does not serve it. In step 7, install it by name with `curl -fsSL https://get.zentri.dev | ZENTRI_VERSION=v0.1.0-rc.1 sh`, and skip the `brew` check. When a candidate holds up, tag the release on the same commit and run the steps as written. `release.yml` passes the pushed tag to GoReleaser as `GORELEASER_CURRENT_TAG`. Without it, GoReleaser picked the candidate's tag on that commit, which is what broke `v0.1.0`. Never move or delete a pushed tag: the Go module proxy caches it within minutes, so a broken release is fixed with the next patch version.

Before a later release, update the version the docs name. Find every place with `git grep -nE 'v?0\.2\.0' README.md web/docs/src` and change it to the new version. Move `[Unreleased]` in `CHANGELOG.md` under the new version, and add `docs/release/vX.Y.Z.md`.

1. Run the dry run on GitHub: Actions > **release** > **Run workflow** on `main`. It needs no secret and no approval. Its artifact holds the archives, SBOMs, checksums, signature, and cask.
2. Turn releases on, and tag.

   ```sh
   gh variable set ZENTRI_RELEASE_ENABLED --body true --repo zentri-repo/zentri
   git tag -a v0.1.0 -m v0.1.0
   git push origin v0.1.0
   ```

3. Approve the `release` environment in the run. GoReleaser pushes the signed images to `ghcr.io/zentri-repo/zentri-server`, the cask to the tap, and a draft release.
4. Check the draft before you publish it.

   ```sh
   mkdir -p ~/zentri-v0.1.0 && cd ~/zentri-v0.1.0
   gh release download v0.1.0 --repo zentri-repo/zentri -p checksums.txt -p checksums.txt.sig
   printf 'release@zentri.dev namespaces="zentri-release" %s\n' "$(cut -d' ' -f1,2 ~/zentri-release-key/zentri-release.pub)" > allowed_signers
   ssh-keygen -Y verify -f allowed_signers -I release@zentri.dev -n zentri-release -s checksums.txt.sig < checksums.txt
   cosign verify ghcr.io/zentri-repo/zentri-server:0.1.0 \
     --certificate-identity 'https://github.com/zentri-repo/zentri/.github/workflows/release.yml@refs/tags/v0.1.0' \
     --certificate-oidc-issuer https://token.actions.githubusercontent.com
   ```

5. Publish it: `gh release edit v0.1.0 --repo zentri-repo/zentri --draft=false`. The cask's URLs work from now on.
6. In Packages > `zentri-server` > Package settings, set the visibility to **Public** if it is not.
7. Install it as a user would: `curl -fsSL https://get.zentri.dev | sh`, `brew install --cask zentri-repo/tap/zentri`, and `docker run --rm ghcr.io/zentri-repo/zentri-server:0.1.0 --version`.

## 12. Apple notarization (optional)

Off until you turn it on. Without it, a macOS binary downloaded with a browser is blocked by Gatekeeper, and the cask clears the quarantine attribute ([ADR-0014](../adr/0014-distribution-and-deploy.md), [ADR-0015](../adr/0015-release-candidate-demo-and-notarization.md)).

1. Join the Apple Developer Program (paid, yearly) as the organization or yourself.
2. In Certificates, Identifiers & Profiles, create a **Developer ID Application** certificate. Export it from Keychain Access as a `.p12` with a strong password.
3. In App Store Connect, Users and Access > Integrations > App Store Connect API, create a key with the **Developer** role. Note the issuer ID and key ID, and download the `.p8` once.
4. Store the five secrets in the `release` environment. `gh secret set` reads the value from stdin and does not echo it.

   ```sh
   base64 -i developer-id.p12 | gh secret set MACOS_SIGN_P12 --env release --repo zentri-repo/zentri
   gh secret set MACOS_SIGN_PASSWORD --env release --repo zentri-repo/zentri
   gh secret set MACOS_NOTARY_ISSUER_ID --env release --repo zentri-repo/zentri
   gh secret set MACOS_NOTARY_KEY_ID --env release --repo zentri-repo/zentri
   base64 -i AuthKey.p8 | gh secret set MACOS_NOTARY_KEY --env release --repo zentri-repo/zentri
   ```

5. Turn it on: `gh variable set ZENTRI_NOTARIZE_ENABLED --body true --repo zentri-repo/zentri`. The next tag signs and notarizes the darwin binaries and waits up to 20 minutes for Apple.

Check: on a Mac, download a darwin archive from the draft with a browser, unpack it, and run `spctl -a -vv -t install ./zentri`. It names the Developer ID. The binary cannot be stapled, so the first run needs the network.

## Roll back

- **A Pages site.** Workers & Pages > the project > Deployments > an earlier deployment > **Rollback to this deployment**.
- **The Worker.** `npx wrangler@4.169.1 rollback` in `web/accounts`. D1 migrations do not roll back, so a migration must stay compatible with the Worker before it.
- **A release.** `gh release edit vX.Y.Z --draft=true` hides it, and `releases/latest/download` then serves the newest published release. Revert the cask commit in `zentri-repo/homebrew-tap`. Point the image's `latest` back with `docker buildx imagetools create -t ghcr.io/zentri-repo/zentri-server:latest ghcr.io/zentri-repo/zentri-server:<previous version>`.
- **Stop all deploys or releases.** Set `ZENTRI_DEPLOY_ENABLED` or `ZENTRI_RELEASE_ENABLED` to `false`.

## HTTPS only

- The whole `.dev` TLD is on the HSTS preload list. Browsers never use plain HTTP for any `zentri.dev` name, so every host must have a certificate before anyone visits it. Custom domains in steps 7 and 9 provision one each.
- curl, wget, and PowerShell do not read the preload list. The install commands spell out `https://`, `install.sh` and `install.ps1` refuse any `http://` download URL except loopback, and **Always Use HTTPS** redirects a plain-HTTP request. For more safety, `curl --proto '=https' --tlsv1.2 -fsSL https://get.zentri.dev | sh` refuses any downgrade.
- `zentri.dev` and `docs.zentri.dev` send a Content-Security-Policy and other security headers from `_headers`, which `web/csp.mjs` writes at build time. `script-src` lists the SHA-256 hash of every inline script in the built pages, so it has no `'unsafe-inline'`. The docs add `'wasm-unsafe-eval'` for Pagefind search.
- `get.zentri.dev` sends its own HSTS header, `text/plain`, `nosniff`, and a five-minute cache (`deploy/cloudflare/get/_headers`).
