<!-- SPDX-License-Identifier: Apache-2.0 -->

# Cloudflare deploy configuration

Each folder here is one Cloudflare Pages project. Its `wrangler.jsonc` names
the project, and `wrangler pages deploy` runs from the folder and uploads its
`dist/`.

| Folder | Pages project | Host | `dist/` comes from |
| --- | --- | --- | --- |
| `site` | `zentri-site` | `zentri.dev` | `web/site`, `pnpm run build` |
| `docs` | `zentri-docs` | `docs.zentri.dev` | `web/docs`, `pnpm run build` |
| `get` | `zentri-get` | `get.zentri.dev` | `scripts/build-get-site.sh` |

The accounts Worker keeps its own config in `web/accounts/wrangler.jsonc`.

`get` serves the installers from `deploy/install`. `_redirects` makes `/`
return `install.sh` with status 200, so `curl -fsSL https://get.zentri.dev | sh`
works with no redirect. `_headers` sends every file as `text/plain` with HSTS
and a five-minute cache. `scripts/build-get-site.sh` refuses while the
installers still trust the placeholder release key.

`.github/workflows/deploy-web.yml` runs these deploys. It starts only by hand
on `main`, with the repository variable `ZENTRI_DEPLOY_ENABLED` set to `true`
and a reviewer's approval of the deploy environment. Nothing has been
deployed. [DEPLOY.md](../../docs/plan/DEPLOY.md) is the owner's runbook.

To preview the get site on your machine:

```sh
ZENTRI_ALLOW_PLACEHOLDER_KEY=1 scripts/build-get-site.sh
cd deploy/cloudflare/get && npx wrangler@4.169.1 pages dev
```
