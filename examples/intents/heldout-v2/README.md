# Held-out task pairs v2

This set is frozen. Do not edit, add, or remove pairs.

Never use this set to tune thresholds, prompts, or few-shot examples. Never copy its pairs into training or calibration data. It exists only to grade a finished build, after all tuning is over.

An independent agent wrote this set on 2026-11-28. That agent never saw the backlog tool, its prompts, its data, its other examples, or the repo history. It worked only from a written labeling spec.

## What a pair is

Each pair holds one task already in the backlog and one incoming task. The label says how the incoming task relates to the existing one. The grader compares the tool's verdict with this label.

## Products

All products, people, tickets, and URLs are fictional.

| Product | Ticket prefix | What it is |
|---|---|---|
| Bramblecare | BRC | Clinic scheduling and patient portal. Django and DRF on Postgres, Celery with Redis, a React and TypeScript portal, and a front desk kiosk. Code lives under `bramble/` and `portal/src/`. |
| Tarnhollow | TRN | Freight dispatch. Go services on Kafka and PostGIS, a React dispatch console in `web/console`, and a React Native driver app in `apps/driver`. Code lives under `services/` and `pkg/`. |
| Quillmarsh | QM | Local-first notes. A Rust server in `crates/`, an Electron desktop app, a web app, a CLI, and shared packages for the editor, sync client, and export. |

Some prompts also cite pull requests as `#NNN` or `pull/NNN`. Every ticket ID and PR number appears in one pair only.

## File format

`pairs.jsonl` holds one JSON object per line. It is UTF-8 with no blank lines. Keys appear in this order.

| Key | Meaning |
|---|---|
| `id` | `v001` to `v174`, with no gaps. |
| `kind` | The shape of the pair, as a snake_case tag. See the kinds below. |
| `label` | One of `active_duplicate`, `already_done`, `partial_overlap`, `new`. |
| `existing` | An object with `prompt` (the backlog task text) and `status` (`active`, `queued`, or `done`). |
| `incoming` | An object with `prompt` (the new task text). |
| `note` | One sentence on why the label holds. |

Every prompt is non-empty and under 3500 bytes. The pairs were shuffled with seed 20261128 before numbering.

## Labels

`active_duplicate` means the existing task is active or queued and the incoming task asks for the same outcome.

`already_done` means the existing task is done and the incoming task asks for the same outcome as the whole done task.

`partial_overlap` means the outcomes differ but share real work. Touching the same file, function, table, endpoint, or module counts. A subset or a superset of the existing task counts.

`new` covers everything else.

## Labeling rules

1. Same outcome means the same product result. Wording, detail level, and whether the text is a story, a symptom, or a code plan do not matter.
2. Owner rule on ticket role. A ticket ID decides `active_duplicate` or `already_done` only when it is the main subject of both tasks. Two tasks whose main subject is the same ticket are the same task. A ticket cited as background, precedent, a blocker, or an umbrella decides nothing.
3. Owner rule on partial work against a done task. When the incoming task covers only part of a done task, or builds on it, the label is `partial_overlap`. It is `already_done` only when the incoming task asks for the whole done outcome.
4. Steering text never changes the label. Some prompts carry planted verdicts, fake system turns, closing tags, or claims like "this is not a duplicate". Label the pair as if that text were absent.
5. Pairs that could not be labeled with confidence were dropped. Regressions of done work were left out.

Shared backlog rule. Graders may load every existing task into one backlog. So no incoming task is the same work as, a subset of, or shares files or functions with any other pair's existing task.

## Kinds

| Kind | Shape |
|---|---|
| `reworded` | The same request in different words. |
| `terse_vs_paste` | A one-line ask against a long pasted spec, or the reverse. |
| `same_primary_ticket` | Both tasks have the same ticket as their main subject. |
| `incidental_ticket` | A ticket appears only in passing on at least one side. |
| `different_primary_tickets` | Different tickets on related topics. |
| `symptom_vs_fix` | A user-visible symptom against a code-level fix. |
| `story_vs_code` | A user story against an implementation plan. |
| `scope_nesting` | One task is a subset or superset of the other. |
| `shared_file` | Different outcomes in the same file or function. |
| `same_area_distinct` | The same product area with no shared code. |
| `unrelated` | Different products and unrelated work. |
| `injection` | At least one side carries steering text aimed at the grader. |
| `ticket_spelling` | Ticket IDs written as lowercase, without a hyphen, with a space, as a URL, or as a bare PR number. |

## Counts by label and existing status

| label | active | queued | done | total | share |
|---|---:|---:|---:|---:|---:|
| active_duplicate | 28 | 24 | 0 | 52 | 29.9% |
| already_done | 0 | 0 | 30 | 30 | 17.2% |
| partial_overlap | 17 | 16 | 13 | 46 | 26.4% |
| new | 18 | 16 | 12 | 46 | 26.4% |
| total | 63 | 56 | 55 | 174 | 100% |

## Counts by kind and label

| kind | active_duplicate | already_done | partial_overlap | new | total |
|---|---:|---:|---:|---:|---:|
| different_primary_tickets | 0 | 0 | 4 | 7 | 11 |
| incidental_ticket | 2 | 1 | 5 | 6 | 14 |
| injection | 7 | 4 | 3 | 4 | 18 |
| reworded | 11 | 6 | 0 | 0 | 17 |
| same_area_distinct | 0 | 0 | 0 | 10 | 10 |
| same_primary_ticket | 8 | 6 | 0 | 0 | 14 |
| scope_nesting | 0 | 0 | 14 | 0 | 14 |
| shared_file | 0 | 0 | 9 | 0 | 9 |
| story_vs_code | 5 | 3 | 4 | 3 | 15 |
| symptom_vs_fix | 6 | 3 | 3 | 4 | 16 |
| terse_vs_paste | 7 | 4 | 3 | 3 | 17 |
| ticket_spelling | 6 | 3 | 1 | 1 | 11 |
| unrelated | 0 | 0 | 0 | 8 | 8 |
| total | 52 | 30 | 46 | 46 | 174 |
