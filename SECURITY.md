# Security policy

Zentri runs AI coding agents and holds tokens for your repositories, so we treat security reports as our top priority.

## Reporting a vulnerability

Do not open a public issue, discussion, or pull request for a security problem.

Report it privately in one of two ways:

- a [GitHub private vulnerability report](https://github.com/zentri-repo/zentri/security/advisories/new), or
- email to `security@zentri.dev`.

Include what you found, the affected version or commit, steps to reproduce, and the impact you expect. A proof of concept helps.

## What happens next

- We acknowledge your report within 3 business days.
- We confirm or reject the issue, and agree on a severity with you, within 10 business days.
- We aim to release a fix within 90 days of your report. If we need longer, we explain why and agree a new date with you.
- We publish a GitHub security advisory, and request a CVE when the issue warrants one, when the fix ships. We credit you unless you ask us not to.

Please give us the 90 days before you disclose publicly. If the issue is being exploited in the wild, tell us, and we will move faster.

## Supported versions

Zentri has no stable release yet. Until 1.0, only the latest release and the `main` branch receive security fixes.

## Scope

In scope:

- the coordinator (`zentri-server`) and its HTTP and MCP APIs
- the CLI (`zentri`, `zt`) and the agent adapters
- the sandbox launchers and their policies
- authentication, authorization, tokens, and the audit log
- the container images, the Compose deployment files, the Helm chart in `deploy/helm`, and the release artifacts we publish

Out of scope:

- vulnerabilities in third-party dependencies that do not affect Zentri. Report those upstream.
- issues that need an attacker who already has administrator access to the host or database
- the development defaults in `deploy/docker-compose.yml` and `deploy/.env.example`, which are labelled for local use only
- denial of service by volume alone, and missing best-practice headers with no demonstrated impact
- social engineering of maintainers or users

## Safe harbor

We will not take legal action against research done in good faith under this policy. Good faith means you avoid privacy violations, data destruction, and service disruption, you test only against installs you own, and you give us the time above to fix the issue.
