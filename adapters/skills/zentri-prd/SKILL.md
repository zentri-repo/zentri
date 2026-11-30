---
name: zentri-prd
description: How to write a product requirements document (PRD) for a feature in a Zentri session, save it with zentri_update_prd, and ask a person each open question with zentri_ask. Use before you write code for a feature-size task, when the task leaves its users, scope or acceptance unclear, and when a question_answered or question_expired notice arrives.
---

# Write a PRD before you build a feature

A PRD says what to build and why, before anyone builds it. In a Zentri
session the PRD belongs to the task's intent, so the people who asked for
the work and every session on it read the same document.

## When to write one

Write a PRD before you write code for a feature-size task. That is new
behavior a person can see, work that spans several packages or sessions, or
a task whose scope you would otherwise have to guess. A bug fix, a refactor
that changes no behavior, or a one-file change needs no PRD.

The PRD says what and why. The plan you submit with `zentri_submit_plan`
says how. Write the PRD first, then the plan.

## The template

Fill every section. Write "None." in a section that has nothing, rather
than drop it.

```markdown
# <Feature name>

## Problem

What is wrong or missing today, and who it hurts. One paragraph.

## Users

Who will use this, and what each of them is trying to get done.

## Goals

- What this work must achieve. Each goal is one you can check.

## Non-goals

- What this work will not do, so nobody builds it by accident.

## Requirements

1. One testable statement of behavior per line, such as "zt questions
   lists only the questions the caller may answer."

## Acceptance criteria

- [ ] A check that a reviewer can run or read to call the work done.

## Open questions

1. <The question.> Asked as <question_id>. Pending.
```

## Save it

Call `zentri_update_prd` with:

- `title`: the feature name, at most 200 bytes.
- `body`: the PRD in Markdown, at most 32 KiB.
- `base_revision`: 0 for the first revision. After that, the revision that
  your last successful save returned.

A save on a stale `base_revision` fails with 409. It means someone else
saved a newer revision after the one you started from. Do not guess a
higher number to force your save through, because that would throw away
their change. If the error gives the latest revision, read what changed,
fold it into your text, and save again on that revision. Otherwise tell the
user that another writer changed the PRD, and keep your version in your
reply so nothing is lost.

Never put a secret, a token or a credential in a PRD or a question. The
coordinator redacts text that looks like one.

## Ask the open questions

Every open question that a person must settle becomes a `zentri_ask` call
with `kind: "product"`. That covers what the users need, what is in or out
of scope, and which behavior is right when the task does not say. A
question you can settle by reading the code or the docs is not open. Settle
it yourself. A question about how to build something, for the session's
owner, uses `kind: "technical"`.

Ask one question per call:

- `text`: the question alone, at most 1 KiB.
- `context`: what you already know and why the answer matters, at most
  2 KiB.
- `options`: up to 6 choices, each at most 200 bytes, when the answer is a
  choice. The person may still answer in their own words.
- `blocking`: true only when you cannot go on without the answer. A
  blocking question reminds its recipient sooner and expires after 24
  hours. A non-blocking one expires after 7 days.

A session may have at most 10 open questions, so ask the ones that matter.
Write each `question_id` into the Open questions section, then save the PRD.

`zentri_ask` never waits. It returns a `question_id` and a `status`:

- `answered`: the coordinator found a person's earlier answer to a very
  similar question and reused it. The result names that question. Use the
  answer if it fits. If it does not fit, ask again with `fresh: true`,
  which skips reuse.
- `pending`: nobody has answered yet. Do not stop and wait. Work on the
  parts the question does not block. The answer arrives as a
  `question_answered` notice at the end of a later Zentri tool result. To
  check sooner, call `zentri_ask` with only the `question_id`.
- `expired`: nobody answered in time, and a `question_expired` notice says
  so. Go on with your best judgement. Write the assumption you made into
  the PRD next to the question, and tell the user.

## Fold the answers in

When an answer arrives, revise the PRD. Put what the answer settles into
the sections it changes, such as a goal, a non-goal or a requirement. In
Open questions, mark the question answered and give the answer in one
line. Then call `zentri_update_prd` with the whole new body and the
revision your last save returned as `base_revision`. If the answer changes
how you will build the work, submit your plan again.
