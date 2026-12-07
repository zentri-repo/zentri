---
name: zentri-implement
description: How to write code in a Zentri session. Claim each file before you edit it, commit in small steps, ask with zentri_ask instead of guessing, and resubmit the plan with zentri_submit_plan when the scope changes. Use while you implement a planned task.
---

# Implement in small, claimed steps

Follow the plan you submitted with `zentri_submit_plan`. If you have no
plan yet, follow the `zentri-plan` skill first.

## Claim first

Every edit starts with a claim. Hooks claim a file as you edit it. Without
hooks, call `zentri_claim_file` with its `paths` before you change it.

- A denial means another session holds the file. Do not write it another
  way, such as from a shell. Read the holder's work with
  `zentri_get_session_diff`, send it a note with `zentri_post_note`, and
  work on something else until a `claim_released` notice says the file is
  free.
- Release a file you no longer need with `zentri_release_file`, so others
  can take it.

## Commit in small steps

Commit each step of the plan on its own, once its tests pass. A small
commit keeps your diff readable for other sessions and for review. The
commit hook sends your changes to the coordinator and prints any overlap,
as a line that begins `zentri: overlap_symbol:` or
`zentri: symbol_near_duplicate:`. Treat it like an overlap notice.

## Ask instead of guessing

When the code, the PRD and the decisions do not settle a choice, call
`zentri_ask`. Use `kind: "product"` for what to build and
`kind: "technical"` for how. Set `blocking: true` only when you cannot go
on without the answer. Meanwhile do the parts the answer does not change.

A design choice that other code must follow is a decision. Follow the
`zentri-adr` skill and record it with `zentri_propose_decision`.

## Keep the plan true

When the work needs a file, step or public symbol the plan does not name,
call `zentri_submit_plan` again with the new scope before you edit. Read
the overlaps in the result.

## Read your notices

Notices arrive at the end of Zentri tool results. Read them and act on
them before you continue. `zentri_check_inbox` shows the ones you have not
seen.
