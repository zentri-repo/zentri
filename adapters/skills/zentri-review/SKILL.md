---
name: zentri-review
description: How to review your own work in a Zentri session before the pull request. Run the review in subagents when you can, or else do one self-review pass, check the diff against the submitted plan, the claims and the decisions, then finish with zt done --pr. Use when the planned work is done.
---

# Review before the pull request

Review the whole diff before anyone else does. A fresh reader finds what
the author missed.

## Who reviews

If your agent can start subagents, give the diff to one or more reviewers
in subagents. Hand them the diff and the plan, not your own conclusions.
Otherwise make one self-review pass over the full diff, file by file.

## Check the diff against the plan

Call `zentri_context` to read the plan you submitted, the files you hold
and the rules. Then check:

- Every changed file is in the plan and is claimed by this session. The
  merge check fails a pull request with a file the session did not claim.
- Every step of the plan is done, or the plan was resubmitted with
  `zentri_submit_plan` without it.
- Each public symbol you added or changed is in the plan's `symbols`.
- The diff follows each `accepted` decision. Search them with
  `zentri_search_decisions` for each subject the diff touches.
- A new design choice is recorded with `zentri_propose_decision`, as the
  `zentri-adr` skill says.
- No question you asked with `zentri_ask` is still open on a choice the
  diff makes.

Fix what the review finds, commit, and review the new diff again.

## Finish

Commit everything. Then run `zt done --pr`. It marks the session done,
pushes the branch and opens the pull request. It refuses while the
worktree holds work that no commit has.
