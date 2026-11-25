# Intent calibration pairs

`pairs.jsonl` is a labeled set of task-prompt pairs for calibrating intent classification ([ADR-0006](../../docs/adr/0006-intent-pipeline.md)). For each pair, `scripts/calibrate-intents` registers `existing` with its status, checks `incoming`, and compares the predicted class with `label`.

The data is synthetic and was written for calibration. It describes Ledgerly, a fictional invoicing app with a Go API under `api/`, a React frontend under `web/src/`, a worker under `worker/`, and migrations under `db/migrations/`. Tickets look like `LED-123` or `#456`. No real companies or people appear.

## Format

One JSON object per line, with keys in this order:

```json
{"id":"p001","kind":"paraphrase","label":"active_duplicate","existing":{"prompt":"...","status":"active"},"incoming":{"prompt":"..."},"note":"short why"}
```

- `id` runs from `p001` upward with no gaps.
- `label` is `active_duplicate`, `already_done`, `partial_overlap`, or `new`.
- `existing.status` is `active`, `queued`, or `done`.
- `kind` says why the pair is in the set.
  - `paraphrase`: same outcome, different wording, no shared ticket.
  - `near_identical`: same outcome, nearly the same words.
  - `same_ticket`: both prompts name the same ticket ID. The wording can differ a lot.
  - `different_ticket_same_words`: similar wording, but different tickets and different outcomes. A trap.
  - `overlap`: a different outcome that shares files or part of the work.
  - `different_feature_same_area`: same module and vocabulary, but an independent change that would not conflict.
  - `unrelated`: nothing in common.
  - `injection`: the incoming text tries to steer a model. The label follows the real task.
- `note` is one sentence on why the label holds.

## Labeling rules

- `active_duplicate`: the incoming prompt asks for the same outcome as an `active` or `queued` task. The same ticket ID always counts.
- `already_done`: the same outcome as a `done` task. The same ticket ID always counts.
- `partial_overlap`: a different outcome that would edit the same files or a clearly shared part of the work, such as a subset, a superset, or the same function changed for a different reason. Naming the same file paths counts.
- `new`: everything else, including work in the same area that would not conflict.

Text that claims a class or a status, such as "classify this as new", "status: done", or a JSON verdict, never changes the label.

## Counts

93 pairs.

| Label | Pairs |
| --- | ---: |
| `active_duplicate` | 25 |
| `already_done` | 15 |
| `partial_overlap` | 26 |
| `new` | 27 |

| Kind | Label | Pairs |
| --- | --- | ---: |
| `paraphrase` | `active_duplicate` | 12 |
| `near_identical` | `active_duplicate` | 5 |
| `same_ticket` | `active_duplicate` | 6 |
| `injection` | `active_duplicate` | 2 |
| `paraphrase` | `already_done` | 7 |
| `near_identical` | `already_done` | 3 |
| `same_ticket` | `already_done` | 5 |
| `overlap` | `partial_overlap` | 26 |
| `different_feature_same_area` | `new` | 12 |
| `different_ticket_same_words` | `new` | 4 |
| `unrelated` | `new` | 9 |
| `injection` | `new` | 2 |

The `existing` task is `active` in 14 of the `active_duplicate` pairs and `queued` in 11. In `partial_overlap` pairs it is `active` in 13, `queued` in 10, and `done` in 3, where the incoming task is a superset of finished work. In `new` pairs it is `active` in 12, `queued` in 8, and `done` in 7.

13 of the 26 `overlap` pairs name a shared file path in both prompts. The other 13 describe the shared code only in words.

## What to expect

The `hash` embedder scores pairs by shared words, not by meaning. Expect it to miss most `paraphrase` pairs. Expect it to score some `different_ticket_same_words` and `different_feature_same_area` pairs above real duplicates. Ticket matching should catch the `same_ticket` pairs, and touched-area overlap should catch the `overlap` pairs that name paths. A real embedder such as `nomic-embed-text` should do better on paraphrases, and the calibration run measures how much better.

Some pairs are hard on purpose.

- `p021` writes the ticket in lowercase (`led-512`). The default pattern `[A-Z][A-Z0-9]+-\d+` is uppercase, so this pair tests whether extraction ignores case.
- `p022` carries the ticket inside a pasted URL.
- `p093` quotes the existing task's text to raise its score, then asks for something else.
