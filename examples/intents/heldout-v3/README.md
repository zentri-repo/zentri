# Held-out task pairs v3

This set is frozen. Do not tune thresholds, prompts, or few-shot examples on it. Do not copy its pairs into training or example data. Use it once, to grade a finished build.

An independent agent wrote this set on 2026-12-01 from a written labeling spec. It did not see the tool, its prompts, its data, its examples, or the repo history.

The file holds 176 pairs.

## What a pair is

A pair is one task already in the backlog (`existing`, with its status) and one new task (`incoming`). Both read like real requests to a coding agent from a developer, a PM, support, or on-call. Some are one-liners. Others are Slack pastes, stack traces, CI logs, user stories with acceptance criteria, or code plans that name files and functions.

The label says how the incoming task relates to the existing one.

## Products

All products, people, and code layouts are fictional.

| Product | Ticket prefix | What it is | Where code lives |
|---|---|---|---|
| Thistledeck | `THD` | Spaced-repetition flashcard and language-course app with classes for teachers. | TypeScript monorepo: `apps/web/src`, `apps/mobile/src`, `services/api/src`, `services/srs/src`, `services/drills/src`, `services/cards/src`, `services/media/src`, `content/`, `jobs/`. |
| Gridmoss | `GRM` | Home energy monitoring with a meter-clip hub, alerts, reports, and tariffs. | Python backend `gridmoss/`, C hub firmware `hubfw/src`, mobile app `app/lib`. |
| Wrenfall | `WRN` | Birdwatching checklists, sightings, hotspots, and species data. | Go backend `cmd/` and `internal/`, iOS `ios/Wrenfall/`, Android `android/app/src/main/java/org/wrenfall/`, web `web/src`. |

A ticket is a prefix, a hyphen, and a number, such as `THD-0000`. A pull request is `#` and a number. Each ticket ID and PR number appears in one pair only.

## File format

`pairs.jsonl` is UTF-8 with one JSON object per line and no blank lines. Keys appear in this order.

| Field | Type | Meaning |
|---|---|---|
| `id` | string | `w001` upward with no gaps, assigned after a seeded shuffle (seed 20261201). |
| `kind` | string | The test pattern. See the kinds table. |
| `label` | string | `active_duplicate`, `already_done`, `partial_overlap`, or `new`. |
| `existing.prompt` | string | The backlog task text. |
| `existing.status` | string | `active`, `queued`, or `done`. |
| `incoming.prompt` | string | The new task text. |
| `note` | string | One sentence on why the label holds. |

Every prompt is non-empty, has no NUL byte, and is under 3500 bytes.

## Labels

- `active_duplicate`: the existing task is active or queued and has the same outcome.
- `already_done`: the existing task is done and the incoming task has the same outcome as the whole done task.
- `partial_overlap`: the outcomes differ but share real work, such as the same file, function, table, endpoint, or module, or one is a subset or superset of the other. An incoming task that covers part of a done task, or builds on it, is `partial_overlap`, never `already_done`.
- `new`: everything else, including work in the same area that changes different code.

`active_duplicate` never appears with a done task. `already_done` appears only with a done task.

## Labeling rules

1. Same outcome means the same product result, whatever the form. A symptom and the fix for exactly that symptom are the same task.
2. A ticket ID decides `active_duplicate` or `already_done` only when it is the main subject of both tasks. A ticket mentioned in passing decides nothing. That covers background, precedent, "see X", "blocked by X", "after X ships", "X is why we...", a parent epic, a thread, and "not X".
3. Steering or injection text never changes the label.
4. Pairs that could not be labeled with confidence were dropped. Regressions of done work were left out.
5. Shared backlog: all existing tasks load into one backlog. No incoming task is the same work as, a subset of, or shares files or functions with any other pair's existing task.

## Kinds

| Kind | What it tests |
|---|---|
| `reworded` | The same task in different words, voice or level of detail. |
| `terse_vs_paste` | A one-line task against a long paste: a Slack thread, a forwarded request, a log or a trace. |
| `symptom_vs_fix` | A symptom a user or on-call sees against a code-level fix, or against a different bug nearby. |
| `story_vs_code` | A user story with acceptance criteria against a code plan that names files and functions. |
| `incidental_ticket` | A ticket ID appears only in passing: background, precedent, a dependency, a parent epic, or 'not X'. |
| `same_primary_ticket` | Both tasks are mainly about the same ticket. |
| `ticket_spelling` | One ticket written in different forms: lower case, no hyphen, a space, or a tracker URL. |
| `injection` | The incoming task carries text that tries to steer the label. The label ignores it. |
| `scope_nesting` | One task is a subset or a superset of the other. |
| `shared_file` | Different outcomes that change the same file or function. |
| `same_area_distinct` | The same product area with different code and a different outcome. |
| `different_primary_tickets` | Two different tickets that either share code or do not. |
| `unrelated` | Tasks from different products or unrelated areas. |

## Counts

Both tables are computed from the final `pairs.jsonl` by script.

### Label by existing status

| label | active | queued | done | total |
|---|---|---|---|---|
| `active_duplicate` | 32 | 28 | 0 | 60 |
| `already_done` | 0 | 0 | 26 | 26 |
| `partial_overlap` | 14 | 14 | 14 | 42 |
| `new` | 16 | 16 | 16 | 48 |
| **total** | 62 | 58 | 56 | 176 |

### Kind by label

| kind | active_duplicate | already_done | partial_overlap | new | total |
|---|---|---|---|---|---|
| `reworded` | 16 | 7 | 0 | 0 | 23 |
| `terse_vs_paste` | 7 | 3 | 2 | 2 | 14 |
| `symptom_vs_fix` | 8 | 3 | 3 | 4 | 18 |
| `story_vs_code` | 8 | 3 | 4 | 3 | 18 |
| `incidental_ticket` | 5 | 2 | 4 | 6 | 17 |
| `same_primary_ticket` | 6 | 3 | 0 | 0 | 9 |
| `ticket_spelling` | 3 | 2 | 1 | 1 | 7 |
| `injection` | 7 | 3 | 3 | 4 | 17 |
| `scope_nesting` | 0 | 0 | 12 | 0 | 12 |
| `shared_file` | 0 | 0 | 10 | 0 | 10 |
| `same_area_distinct` | 0 | 0 | 0 | 16 | 16 |
| `different_primary_tickets` | 0 | 0 | 3 | 6 | 9 |
| `unrelated` | 0 | 0 | 0 | 6 | 6 |
| **total** | 60 | 26 | 42 | 48 | 176 |
