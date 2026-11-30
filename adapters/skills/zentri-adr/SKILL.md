---
name: zentri-adr
description: How to record an architecture decision (ADR) in a Zentri session. Search the project's decisions with zentri_search_decisions first and follow an accepted one, then propose a new one with zentri_propose_decision and the right risk. Use before you make a design choice that other code or other sessions must follow, and when a decision_decided notice arrives.
---

# Record a decision before you build on it

An architecture decision record (ADR) is a design choice that other code
and other sessions must follow, written down with its reasons. In a Zentri
session the coordinator keeps the project's decisions, so every session
can find them and a lead can review the risky ones.

## When to record one

Record a decision when you choose something that is hard to undo or that
others must build on. That includes a data shape, a wire format, a
dependency, a module boundary, how errors or retries work, and anything on
the high-risk list below. A choice that stays inside one function needs no
ADR.

## Search first

Before you choose, call `zentri_search_decisions` with a short `query`
that names the subject, at most 500 bytes, such as "how sessions store
tokens". It returns up to 10 of the project's decisions, the closest first,
both accepted and proposed. `limit` asks for fewer.

- An accepted decision on your subject is the rule. Follow it, and name it
  in your plan. Do not propose a second decision that says the same thing.
- If an accepted decision no longer fits, do not quietly work around it.
  Propose a new decision with `supersedes` set to the old decision's id and
  say in Context why the old one no longer holds.
- A proposed decision on your subject is still waiting for review. Do not
  build on it as if it were accepted.

## Propose it

Call `zentri_propose_decision` with the fields of the repo's ADR shape:

- `title`: the decision as a short phrase, at most 200 bytes.
- `context`: the forces at play. Facts, constraints, and the versions of
  the tools you checked.
- `decision`: what you will do, stated as a rule.
- `consequences`: what becomes easier, what becomes harder, and what must
  now be done.
- `alternatives`: each option you rejected, with the reason. This is the
  Alternatives considered section.
- `risk`: `low` or `high`, as below.
- `supersedes`: the id of the decision this one replaces, if any.

Each of context, decision, consequences and alternatives is at most 4 KiB.
Never put a secret, a token or a credential in a decision. The coordinator
redacts text that looks like one.

Written out, the decision reads like the repo's ADRs:

```markdown
# <Title>

## Context

## Decision

## Consequences

## Alternatives considered
```

## Choose the risk

Use `risk: "high"` when the decision touches security, authentication,
authorization or permissions, secrets, credentials, encryption, a schema
migration, deleting data, payments, or a public API. Use `low` for the
rest. When in doubt, use `high`.

The coordinator never lowers the risk you give. It raises `low` to `high`
when the title or the decision names one of those subjects, and the result
says so.

## What happens next

- `accepted`: a low-risk decision is accepted at once. Follow it.
- `proposed`: a high-risk decision waits for one approval from a lead, or
  an admin, other than the proposer. The proposer is the person who owns
  your session. No session can approve a decision, so you cannot approve
  it, and neither can they. While it waits, work on the parts that do
  not depend on it. Do not merge, and do not build around the decision as
  if it were accepted. The merge check fails while a high-risk decision of
  your session is still proposed. The verdict arrives as a
  `decision_decided` notice at the end of a later Zentri tool result.
- `rejected`: the lead said no. Change course. Drop the approach, and undo
  any work that depends on it. If you still need a decision, propose a
  different one with `supersedes` set to the rejected decision's id. The
  merge check fails until an accepted decision of your session supersedes
  the rejected one. Tell the user what was rejected and what you will do
  instead.
