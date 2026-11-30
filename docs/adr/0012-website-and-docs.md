# 0012. Website and docs: two static Astro sites, generated references, and quality gates in CI

- Status: Accepted. M6 slice A builds it. Nothing is deployed.
- Date: 2026-11-30
- Deciders: owner (approved M6 slice A on 2026-11-30)

## Context

Zentri needs a marketing site on `zentri.dev` and documentation on `docs.zentri.dev` (spec 8.1 and 8.2). Cloudflare Pages hosts both. Deploying them is slice C, and nothing is deployed or pointed at DNS without the owner.

The forces are these.

1. **The reference docs must not drift.** The CLI, the HTTP API, the MCP tools, the configuration, and the metrics change every milestone. Handwritten reference pages would go stale within weeks.
2. **The quality bar is a gate, not a goal.** The spec asks for WCAG 2.2 AA, Lighthouse at 95 or more in every category, and a link check. If these checks only run by hand, they will be skipped.
3. **No tracking by default.** Zentri is self-hosted first, and the threat model treats data leaving the customer as a risk. The site must make no third-party requests unless the owner turns analytics on.
4. **Trademarks and placeholders.** Other vendors' names appear as plain text only, with no logos and no implied endorsement. Company details stay as placeholders such as `<LEGAL_ENTITY_NAME>` until the owner supplies them (NEEDS.md).
5. **The repository is private.** `zentri-repo/zentri` cannot show a live star count or "edit this page" links yet.
6. **One toolchain.** The Slack bot already uses Node 22 and pnpm with exact versions and a committed lockfile (ADR-0010).

## Decision

1. **Two standalone static packages.** `web/site` uses Astro 7, Tailwind 4, and MDX. `web/docs` uses Astro 7 and Starlight. Each has its own `package.json`, pnpm lockfile, and exact versions, like `integrations/slack-bot`. There is no root pnpm workspace yet. If slice B adds one, both packages join it unchanged. Both build to static HTML with no server code. The site ships JavaScript only for the theme toggle and the terminal demo. The docs ship JavaScript only for Starlight's own UI and search.

2. **The headline.** The spec gives one headline and asks for three alternatives.

   | Option | Headline |
   | --- | --- |
   | A (spec) | Run AI coding agents in parallel without stepping on each other's toes |
   | B (picked) | Run AI coding agents in parallel without doing the same work twice |
   | C | Stop your team's AI agents from doing the same work twice |
   | D | One coordinator for every coding agent on your team |

   B keeps the spec's frame, parallel agents, and names the concrete pain instead of an idiom. It matches the launch post, "Why your AI agents keep doing the same work twice". The subheading names all three catches. The headline is one value in `web/site/src/site.config.ts`, so the owner can switch to another option with a one-line change.

3. **Generated reference pages, checked by `go test`.** Golden-file tests in the packages that own each surface write Markdown to `web/docs/src/content/docs/reference/`.

   | Page | Source |
   | --- | --- |
   | `reference/cli.md` | The `zt` Cobra tree from `cli/internal/app.NewRoot`, hidden commands left out |
   | `reference/server-cli.md` | The `zentri-server` Cobra tree |
   | `reference/mcp-tools.md` | The MCP tool definitions and their JSON schemas in `server/internal/mcp` |
   | `reference/configuration.md` and `reference/environment.md` | The coordinator's configuration code and every environment variable it reads |
   | `reference/metrics.md` | The Prometheus registry in `server/internal/telemetry` |

   With `ZENTRI_UPDATE_REFERENCE=1` (`make docs-gen`), a test rewrites its page. Without it, the test fails when the page on disk differs and names the command to run. `make test` and CI already run `go test ./...`, so a stale page fails CI with no new job. Each page starts with a comment saying it is generated. The HTTP API reference is rendered at docs build time from `server/internal/api/openapi.yaml` by `starlight-openapi`, so it has nothing to regenerate.

4. **Search is static.** Starlight indexes the docs with Pagefind at build time into `dist/pagefind/`. There is no search server and no third-party search service. The marketing site has no search.

5. **Versioned docs later.** Until 1.0 the docs describe `main`, and each page states what is not built yet. At 1.0 we cut a versioned archive. If `starlight-versions` (0.10.2 today, which calls itself early) is stable by then, it archives each version under `src/content/docs/<version>/`. If not, each minor release's docs deploy to their own Pages alias, such as `v1-0.docs.zentri.dev`, with a version banner.

6. **Quality gates, in `make` and in CI.** `make build test lint` runs them all, and the CI web job runs the same scripts per package.

   | Gate | Tool | Rule |
   | --- | --- | --- |
   | Lint | ESLint 10 with `eslint-plugin-astro` and its strict jsx-a11y rules, `astro check`, Prettier | No errors |
   | Unit | Vitest | The docs frontmatter and no em dashes. On the site: no em dash or stray placeholder, the analytics flag, `security.txt`, the changelog loader, the terminal demo against the README, and that Lighthouse lists every page. |
   | Accessibility | Playwright with `@axe-core/playwright` on the built output | No WCAG 2.0, 2.1, or 2.2 A or AA violation on every page of both sites, in light and dark mode, and no request to another host. The docs also run each page at 390 px wide, where tables and code blocks scroll. |
   | Lighthouse | Lighthouse CI on the built output, mobile profile | 95 or more in performance, accessibility, best practices, and SEO on every site page and the key docs pages. Reports go to `.lighthouseci/reports` only. `temporary-public-storage` is never used, because it uploads the report to a public bucket. |
   | Links | `starlight-links-validator` at docs build time, then `linkinator` over `dist/` | Every internal link and anchor resolves. External links are skipped. The validator cannot see the routes that `starlight-openapi` injects, so it skips links under `/reference/http-api/`, and linkinator checks those in the built site. |

   The tests serve `dist/` with a small Node server (`test/e2e/serve.mjs`), because `astro preview` leaves a child process running after Playwright exits. They use the installed Google Chrome, so nothing is downloaded.

   External links, such as the vendor terms pages, are checked by hand and dated in this ADR. They are not checked in CI, because third-party sites rate-limit and change, and a flaky gate gets ignored.

7. **No third-party requests by default.** Fonts are local or system fonts. There is no live GitHub stars badge, because it needs a third-party image and the repository is private. The site links to the repository instead. Analytics are off by default. `PUBLIC_ANALYTICS` is read at build time and must be `off`, `plausible` (with `PUBLIC_PLAUSIBLE_DOMAIN`), or `cloudflare` (with `PUBLIC_CF_BEACON_TOKEN`). Any other value fails the build.

8. **Placeholders in one place.** `web/site/src/site.config.ts` holds every placeholder and site-wide value: `<LEGAL_ENTITY_NAME>`, `<ADDRESS>`, `<COUNTRY_OF_INCORPORATION>`, `<SECURITY_EMAIL>`, and `<CONTACT_EMAIL>`. Pages show the placeholder text until the owner fills it in. `<GITHUB_ORG>` is already `zentri-repo` (NEEDS.md). The legal pages carry "DRAFT: requires legal review" at the top, and the paid pricing tiers say "Early access: talk to us". The spec writes both labels with a dash; the site uses a colon because its copy uses no em dashes.

9. **Trademarks.** Other products appear as plain text names, never logos. The footer of every site page says that the names are trademarks of their owners and that their use does not imply endorsement.

10. **Open Graph images at build time.** Each site page gets a PNG made at build time from its title and description, with a font file committed to the repository. Nothing is fetched while building.

11. **The changelog page reads `CHANGELOG.md`.** The site renders the repository's changelog at build time, so the page and the file cannot disagree.

12. **The Go vanity import.** The site serves a `go-import` meta tag for `zentri.dev/zentri` pointing at the GitHub repository. This closes the known limitation in the roadmap once the site is deployed. Go fetches it only after the repository is public.

## Consequences

- A reference page cannot drift without failing `go test`. After a change to a command, a tool, a setting, or a metric, the author runs `make docs-gen` and commits the result. Slice C is merged into this slice and its pages are regenerated. After slice B merges, the lead runs `make docs-gen` once more.
- `make test` and `make lint` now need Node 22.23.4 or later and pnpm. `make test` also needs Google Chrome for the browser tests. The docs' accessibility test loads every page three times, about 410 runs, which takes under three minutes with five workers.
- A Starlight table that scrolls sideways is not focusable, so a keyboard cannot scroll it. The docs add a short inline script that makes such a table focusable while it scrolls, as Expressive Code does for code blocks, and let long identifiers in table cells wrap. `starlight-openapi` gets three CSS overrides for contrast and one to wrap long operation paths, all in `web/docs/src/styles/custom.css`.
- Lighthouse performance scores vary on shared CI runners. If the gate flakes, we raise `numberOfRuns` to 3 and assert on the median run, rather than lowering the bar.
- External links can break without CI noticing. Whoever touches the vendor terms page checks its links by hand and updates the date.
- There are now three Node packages with their own lockfiles (the Slack bot, the site, and the docs). Dependabot watches the site and the docs. A root workspace would cut this to one lockfile. That is slice B's call.
- The docs describe features that are not built yet only to say they are not built. Every limitation is stated on the page that a reader would check.

## Alternatives considered

- **Docusaurus, VitePress, or MkDocs for the docs.** Rejected. The spec names Starlight. One framework for both sites means one set of build and lint tools.
- **One Astro project with the docs under `/docs`.** Rejected. The spec puts the docs on their own subdomain, and keeping Starlight's styles out of the marketing site keeps both simple.
- **A `docgen` command run by `make`, with `git diff --exit-code` in CI.** Rejected. It needs a new CI step and a clean tree. Golden tests reuse `go test`, which every contributor already runs.
- **Cobra's own Markdown generator (`cobra/doc`).** Rejected. It writes one file per command with its own header format. One page per binary, with Starlight frontmatter, reads better and is a few dozen lines of code.
- **Lychee for the link check.** Not chosen. It is a separate binary or GitHub Action. Linkinator installs from the lockfile with everything else and runs the same way locally and in CI.
- **A live stars badge from shields.io and fonts from Google Fonts.** Rejected. Both are third-party requests on every page view.
- **Checking external links in CI.** Rejected, for the reason in decision 6.

## Measured on 2026-11-30

`make lighthouse` on macOS, from the built sites, with Lighthouse 13.6.0's defaults: mobile form factor and simulated throttling, one run per page. Every page scored 100 in every category, so every assertion passed.

| Site | Pages | Performance | Accessibility | Best practices | SEO |
| --- | --- | --- | --- | --- | --- |
| zentri.dev | `/`, `/pricing/`, `/open-source/`, `/security/`, `/blog/`, the first post, `/changelog/`, the three legal drafts, `/zentri/`, `/404.html` | 100 | 100 | 100 | 100 |
| docs.zentri.dev | `/`, the quickstart, the three catches, an engineer's day, compliance, the CLI reference, the HTTP API overview, and one HTTP API operation | 100 | 100 | 100 | 100 |

The pages are the `url` lists in `web/site/lighthouserc.json` and `web/docs/lighthouserc.json`. The other docs pages are not measured by Lighthouse. The accessibility test checks all 137 of them with axe instead.

## Versions targeted

Checked on 2026-11-30 against each project's documentation and package metadata.

| Component | Version | Notes |
| --- | --- | --- |
| Node | 22.23.4 or later | Astro 7's minimum. CI uses the latest Node 22. |
| pnpm | 11.1.1 | Through Corepack, from `packageManager` |
| Astro | 7.4.13 | Unclosed tags and invalid nesting are build errors. `compressHTML` removes whitespace between inline tags, so a space between two inline elements needs `{" "}`. Zod comes from `astro/zod`. |
| @astrojs/mdx, @astrojs/sitemap, @astrojs/rss | 8.1.6, 3.7.6, 4.0.19 | |
| Tailwind CSS | 4.3.5 | Through `@tailwindcss/vite`. Dark mode is a custom variant on `[data-theme=dark]`. |
| Starlight | 0.43.2 | Sidebar groups are `{ label, items: [{ autogenerate: { directory } }] }`. The older `{ label, autogenerate }` form was removed in 0.39. |
| Pagefind | 1.6.0 | Bundled by Starlight |
| starlight-openapi | 0.27.1 | The schema path resolves against the docs package root. |
| starlight-links-validator | 0.27.1 | Internal links and anchors only |
| linkinator | 8.1.0 | `--skip` drops every URL that is not on localhost. |
| Lighthouse CI | 0.16.1 (Lighthouse 13.6.0) | `staticDistDir` with explicit URLs, upload target `filesystem` |
| Playwright, @axe-core/playwright | 1.65.1, 4.14.1 | `channel: 'chrome'`. Tags `wcag2a`, `wcag2aa`, `wcag21a`, `wcag21aa`, `wcag22aa`. |
| ESLint, eslint-plugin-astro | 10.16.0, 3.2.3 | eslint-plugin-astro 3 needs ESLint 10. |
| eslint-plugin-jsx-a11y-x | 0.2.0 | `eslint-plugin-jsx-a11y` 6.10.2 declares ESLint 9 at most. |
| Prettier, prettier-plugin-astro | 3.10.1, 1.1.2 | |
| TypeScript, Vitest | 6.0.3, 5.1.2 | |

Vendor terms linked from the docs, opened by hand on 2026-11-30.

| Vendor | Page | URL |
| --- | --- | --- |
| Anthropic | Claude Code legal and compliance | https://code.claude.com/docs/en/legal-and-compliance |
| Anthropic | Consumer Terms | https://www.anthropic.com/legal/consumer-terms |
| Anthropic | Commercial Terms | https://www.anthropic.com/legal/commercial-terms |
| Anthropic | Usage Policy | https://www.anthropic.com/legal/aup |
| OpenAI | Terms of Use | https://openai.com/policies/terms-of-use/ |
| OpenAI | Services Agreement | https://openai.com/policies/services-agreement/ |
| OpenAI | Usage Policies | https://openai.com/policies/usage-policies/ |
| OpenAI | Codex authentication | https://learn.chatgpt.com/docs/auth (the old `developers.openai.com/codex/auth` redirects here) |
| OpenCode | Terms of Use | https://opencode.ai/legal/terms-of-service |
| OpenCode | License (MIT) | https://github.com/anomalyco/opencode/blob/dev/LICENSE |
| xAI | Terms of Service, consumer and enterprise | https://x.ai/legal/terms-of-service and https://x.ai/legal/terms-of-service-enterprise |
| xAI | Grok Build docs | https://docs.x.ai/build/overview |
| GitHub | Terms of Service | https://docs.github.com/en/site-policy/github-terms/github-terms-of-service |
| Slack | API Terms of Service | https://slack.com/terms-of-service/api |
| Tailscale | Terms of Service | https://tailscale.com/terms |
| NVIDIA OpenShell | License (Apache-2.0) | https://github.com/ai-openshell/openshell/blob/main/LICENSE (the repository moved from `NVIDIA/OpenShell`) |
