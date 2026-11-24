# Governance

## Today: a single lead maintainer

Zentri is early. One lead maintainer, the project owner, has final say on the roadmap, on design decisions, on releases, and on what merges. This keeps decisions fast while the project finds its shape.

The lead maintainer:

- reviews and merges pull requests, or delegates review
- accepts or rejects ADRs in `docs/adr/`
- cuts releases and approves the `release` environment in CI
- enforces the [Code of Conduct](CODE_OF_CONDUCT.md)
- decides which features belong in the Apache-2.0 core and which in `ee/`, following [ADR-0002](docs/adr/0002-open-core-boundary.md)

Decisions happen in public, in issues, pull requests, and ADRs. Security reports are the exception and follow [SECURITY.md](SECURITY.md).

## How decisions are made

- Most changes merge after one maintainer approves and CI passes.
- A decision that is hard to reverse needs an ADR. Anyone can propose one. The lead maintainer accepts it after public discussion in the pull request.
- When contributors disagree, the people involved try to reach consensus first. If they cannot, the lead maintainer decides and records why.

## Becoming a maintainer

We want more maintainers, including people outside <LEGAL_ENTITY_NAME>. A contributor can become a maintainer after they have:

- made sustained, high-quality contributions over at least three months, such as code, reviews, docs, or triage
- shown good judgment in review and in design discussion
- followed the Code of Conduct

An existing maintainer nominates the contributor in a pull request that adds them to `CODEOWNERS`. The nomination passes when the lead maintainer approves it and no other maintainer objects within seven days.

Maintainers can review and merge pull requests in the areas `CODEOWNERS` assigns to them. A maintainer who is inactive for six months moves to emeritus status, and can return by asking.

## The path beyond one maintainer

When the project has at least three active maintainers, at least one of them outside <LEGAL_ENTITY_NAME>, we will replace this document with a maintainer council model, in which maintainers vote on ADRs and releases. That change will itself be an ADR.

## Changes to this document

Changes to governance go through a pull request that stays open for at least seven days, and the lead maintainer must approve it.
