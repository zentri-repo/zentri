## Why

<!-- The problem this solves. Link the issue: Fixes #123. -->

## What changed

<!-- The change, in a few lines. -->

## Verification

<!-- Commands you ran and what they showed. -->

## Checklist

- [ ] Every commit has a `Signed-off-by` line (`git commit -s`). See [CONTRIBUTING.md](../CONTRIBUTING.md#developer-certificate-of-origin).
- [ ] The title follows Conventional Commits: `type(scope): subject`.
- [ ] `make lint test build` passes locally.
- [ ] Tests cover the behavior I changed.
- [ ] `CHANGELOG.md` has a line under `Unreleased` if a user can see this change.
- [ ] New code sits in the Apache-2.0 core, or in `ee/` with a reason ([ADR-0002](../docs/adr/0002-open-core-boundary.md)).
- [ ] A decision that is hard to reverse has an ADR in `docs/adr/`.
