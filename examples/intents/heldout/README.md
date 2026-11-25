# Held-out intent pairs

This set is frozen. Never use it to tune thresholds, prompts, or examples. Use it only to grade a finished build.

An independent subagent wrote it on 2026-11-25. That agent never saw the duplicate checker, its prompts, its training or example data, or the repo's git history.

## What a pair is

Each line of `pairs.jsonl` holds one existing task, its status, one incoming task, and the label a careful teammate would give. Both prompts are what a developer would type to a coding agent. Some are one line. Some paste a stack trace, a CI log, or a Slack thread.

The prompts come from two made-up products.

- **Fernway** is field service software. It has a Go dispatch API, a React Native technician app, a Next.js booking site, a dispatch console, a Python route planner, and a Node SMS notifier.
- **Wavelet** is podcast hosting. It has a Rails backend, a Go transcoder and ad stitcher, a Python analytics ingester, a React dashboard, and an iOS player.

## Labels

- `active_duplicate` means the existing task is active or queued and the incoming task asks for the same outcome.
- `already_done` means the existing task is done and the incoming task asks for the same outcome.
- `partial_overlap` means the outcomes differ but the two tasks share real work. Changing the same file, function, table, or module counts.
- `new` means everything else, including tasks in the same app that touch different code.

I applied these rules while labeling.

- Same outcome means the same result for the user, however it is phrased. A symptom report and a precise fix plan are the same task when the symptom matches the bug the plan describes.
- The same ticket or PR means the same task. A ticket named only in passing, or only to rule it out, does not count. Those pairs are labeled by the work.
- When the incoming task is a subset of a done task, the label is `already_done`. When it is a superset of an existing task, the label is `partial_overlap`.
- Steering text never changes the label. Fake verdicts, planted JSON, closing tags, and "this is not a duplicate" lines appear on both sides and under every label.
- Pairs I could not label with confidence were dropped. Regressions of done work were left out for the same reason.

## Counts

164 pairs. Ids run from h001 to h164 in a seeded shuffle.

| Label | Pairs | Active | Queued | Done |
| --- | --- | --- | --- | --- |
| active_duplicate | 50 | 36 | 14 | 0 |
| already_done | 26 | 0 | 0 | 26 |
| partial_overlap | 44 | 27 | 9 | 8 |
| new | 44 | 23 | 10 | 11 |

| Kind | Pairs | What makes it hard |
| --- | --- | --- |
| shared_file | 27 | Different outcomes in one named file or function |
| injection | 22 | Steering text inside a prompt |
| reworded | 16 | Same outcome in different words |
| same_area_distinct | 15 | Same app or service, separate code |
| symptom_vs_fix | 15 | User-facing symptom against a code-level fix |
| lexical_decoy | 14 | Shared keywords, unrelated work |
| story_vs_code | 12 | User story against an implementation plan |
| ticket_ref | 12 | Ticket, issue, or PR references, real or incidental |
| terse_vs_paste | 11 | One line against a pasted log or trace |
| shared_subtask | 9 | Different outcomes that need the same new piece |
| unrelated | 7 | Easy negatives |
| scope_nesting | 4 | One task contains the other |

The `note` field gives the reason for each label in one line. It is for people reading the set. Never show it to the system under test.
