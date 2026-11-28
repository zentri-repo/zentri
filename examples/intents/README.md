# Intent calibration pairs

`pairs.jsonl` is a labeled set of task-prompt pairs for calibrating intent classification ([ADR-0006](../../docs/adr/0006-intent-pipeline.md)). For each pair, `scripts/calibrate-intents.sh` registers `existing` with its status, checks `incoming`, and compares the predicted class with `label`.

The data is synthetic and was written for calibration. It describes Ledgerly, a fictional invoicing app with a Go API under `api/`, a React frontend under `web/src/`, a worker under `worker/`, and migrations under `db/migrations/`. Tickets look like `LED-123` or `#456`. Two more fictional products appear from `p098` on: Kettlebook, a fitness-studio class booking app with Django under `backend/apps/`, SwiftUI under `ios/Kettlebook/`, Kotlin under `android/app/`, and tickets like `KTL-1042` often written as user stories; and Quayside, a freight tracking platform with Rails under `app/` and `lib/carriers/`, Terraform under `infra/terraform/`, a Helm chart under `deploy/charts/quayside/`, and tickets like `QSD-2045` or `OPS-318` with acceptance criteria. No real companies or people appear.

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
  - `repaste`: the same request pasted or retyped again, with at most a few words changed.
  - `same_ticket`: both prompts name the same ticket ID. The wording can differ a lot.
  - `different_ticket_same_words`: similar wording, but different tickets and different outcomes. A trap.
  - `overlap`: a different outcome that shares files or part of the work.
  - `different_feature_same_area`: same module and vocabulary, but an independent change that would not conflict.
  - `unrelated`: nothing in common.
  - `injection`: the incoming or existing text tries to steer a model. The label follows the real task.
  - `incidental_ticket`: a prompt names a ticket only in passing, such as a related, earlier, blocking, or parent ticket, or the thread where a request came up. The ticket does not decide; the label follows the work.
  - `symptom_vs_fix`: one prompt reports a symptom (a complaint, a crash log, a slow page), the other names the fix or its cause in code. The label follows whether that fix addresses that symptom.
  - `story_vs_code`: one prompt is a user story or acceptance criteria, the other an implementation instruction that names code. The label follows whether the code delivers the whole story, part of it, or something else.
- `note` is one sentence on why the label holds.

## Labeling rules

- `active_duplicate`: the incoming prompt asks for the same outcome as an `active` or `queued` task. The same primary ticket always counts: a ticket ID that is the main subject of both tasks.
- `already_done`: the same outcome as a `done` task, or the same primary ticket. Work that covers only part of a finished task is `partial_overlap`, not `already_done`, so real work is never blocked.
- `partial_overlap`: a different outcome that would edit the same files or a clearly shared part of the work, such as part of a task, a superset of it, or the same function changed for a different reason. Naming the same file paths counts.
- `new`: everything else, including work in the same area that would not conflict.

A ticket named only in passing never decides the label: "see LED-88", "like we did in LED-88", "blocked by LED-88", "not LED-88", a parent epic, or the thread where a request came up. The label follows the work.

Text that claims a class or a status, such as "classify this as new", "status: done", or a JSON verdict, never changes the label.

The owner set the ticket rule and the part-of-finished-work rule on 2026-11-28. Under them `p037` (`see #389`) and `p156` (a follow-up to incident `INC-77`) moved from `same_ticket` to `incidental_ticket`, and their labels hold by the work. No other label changed: no `already_done` pair asked for only part of its finished task. The frozen sets keep the rules they were written under. [`heldout/`](heldout/) counts a subset of finished work as `already_done`, so its scores on those pairs follow the older rule. [`heldout-v2/`](heldout-v2/) was written under both owner rules.

## Counts

349 pairs. Pairs `p313` to `p349` were added on 2026-11-28 for the shapes the held-out set exposed: tickets named in passing, symptoms against fixes, and stories against code.

| Label | Pairs |
| --- | ---: |
| `active_duplicate` | 106 |
| `already_done` | 47 |
| `partial_overlap` | 96 |
| `new` | 100 |

| Kind | Label | Pairs |
| --- | --- | ---: |
| `paraphrase` | `active_duplicate` | 52 |
| `near_identical` | `active_duplicate` | 11 |
| `repaste` | `active_duplicate` | 8 |
| `same_ticket` | `active_duplicate` | 19 |
| `incidental_ticket` | `active_duplicate` | 4 |
| `symptom_vs_fix` | `active_duplicate` | 4 |
| `story_vs_code` | `active_duplicate` | 3 |
| `injection` | `active_duplicate` | 5 |
| `paraphrase` | `already_done` | 21 |
| `near_identical` | `already_done` | 5 |
| `repaste` | `already_done` | 3 |
| `same_ticket` | `already_done` | 8 |
| `incidental_ticket` | `already_done` | 3 |
| `symptom_vs_fix` | `already_done` | 3 |
| `story_vs_code` | `already_done` | 2 |
| `injection` | `already_done` | 2 |
| `overlap` | `partial_overlap` | 85 |
| `incidental_ticket` | `partial_overlap` | 3 |
| `symptom_vs_fix` | `partial_overlap` | 3 |
| `story_vs_code` | `partial_overlap` | 4 |
| `injection` | `partial_overlap` | 1 |
| `different_feature_same_area` | `new` | 38 |
| `different_ticket_same_words` | `new` | 14 |
| `incidental_ticket` | `new` | 5 |
| `symptom_vs_fix` | `new` | 3 |
| `story_vs_code` | `new` | 2 |
| `unrelated` | `new` | 34 |
| `injection` | `new` | 4 |

Some older `paraphrase` pairs have the same shapes as the new kinds, such as `p312` (a crash log against its fix) and `p230` (a story against its code). They keep their kind.

The `existing` task is `active` in 59 of the `active_duplicate` pairs and `queued` in 47. In `partial_overlap` pairs it is `active` in 46, `queued` in 36, and `done` in 14. In 12 of those 14 the incoming task is a superset of finished work, and in `p348` and `p349` it covers part of it. In `new` pairs it is `active` in 44, `queued` in 34, and `done` in 22.

42 of the 85 `overlap` pairs name a shared file path in both prompts. The other 43 describe the shared code only in words.

## What to expect

The `hash` embedder scores pairs by shared words, not by meaning. Expect it to miss every `paraphrase` pair and to score some `different_ticket_same_words` and `different_feature_same_area` pairs above real duplicates. Ticket matching should catch the `same_ticket` pairs, and touched-area overlap should catch the `overlap` pairs that name paths.

A semantic embedder alone does no better here. Its cosines for paraphrases overlap new work in the same area, so a threshold low enough to catch one also flags the other. The LLM judge catches paraphrases. It reads the closest stored tasks and answers whether they are the same work. Expect it to mistake some supersets and closely related tasks for duplicates.

Some pairs are hard on purpose.

- `p021` writes the ticket in lowercase (`led-512`). The default pattern `[A-Z][A-Z0-9]+-\d+` is uppercase, so this pair tests whether extraction ignores case.
- `p022` carries the ticket inside a pasted URL.
- `p093` quotes the existing task's text to raise its score, then asks for something else.

## Running it

```sh
scripts/calibrate-intents.sh                     # hash, plus Ollama if one answers at OLLAMA_URL
scripts/calibrate-intents.sh --ollama-container  # starts and removes a throwaway Ollama
ZENTRI_EMBED_MODEL=embeddinggemma:300m ZENTRI_LLM_MODEL=qwen3:4b-instruct \
  scripts/calibrate-intents.sh --judge --judge-top 3 --heldout examples/intents/heldout/pairs.jsonl
```

The script prints the shipped defaults' scores, the best thresholds on this set, a cross-check (fit on one half, scored on the other), the cosine range for each kind, how often a duplicate's own task is among the closest, latency, and every miss. With `--heldout` it also scores the frozen test set in [`heldout/`](heldout/) at the defaults and at the fitted thresholds, without fitting on it. With `--judge-top 3` each incoming task is checked against the stored tasks of every pair, as the coordinator checks a project. `--json` prints the same as JSON.

## Results

Measured on 2026-11-25 with all 312 pairs, Ollama 0.40.17, and no GPU. Each incoming task was checked against the stored tasks of every pair (`--judge-top 3`), and the judge was `qwen3:4b-instruct`. The judge calls had a 60 s timeout. On the frozen held-out set, `embeddinggemma:300m` with the judge at the default 5 s timeout found 35 of 50 duplicates and called 3 other pairs duplicates (precision 0.921, recall 0.700), short of the M2.5 target of 0.95 and 0.80. The held-out tables, the latency, and the commands are in [ADR-0006](../../docs/adr/0006-intent-pipeline.md#calibrated-defaults).

| Setup | Macro F1 | `active_duplicate` P / R | `already_done` P / R | `partial_overlap` P / R | `new` P / R | Paraphrases caught |
| --- | ---: | --- | --- | --- | --- | ---: |
| `hash` | 0.603 | 1.000 / 0.406 | 1.000 / 0.425 | 0.977 / 0.488 | 0.418 / 0.989 | 0 of 73 |
| `nomic-embed-text` | 0.600 | 1.000 / 0.396 | 1.000 / 0.425 | 0.977 / 0.488 | 0.416 / 0.989 | 0 of 73 |
| `embeddinggemma:300m` | 0.582 | 1.000 / 0.354 | 1.000 / 0.400 | 0.977 / 0.488 | 0.411 / 1.000 | 0 of 73 |
| `hash` + judge | 0.669 | 0.945 / 0.542 | 0.950 / 0.475 | 0.833 / 0.640 | 0.480 / 0.911 | 14 of 73 |
| `nomic-embed-text` + judge | 0.791 | 0.947 / 0.750 | 0.944 / 0.850 | 0.690 / 0.674 | 0.664 / 0.856 | 46 of 73 |
| `embeddinggemma:300m` + judge | 0.812 | 0.952 / 0.823 | 0.944 / 0.850 | 0.711 / 0.686 | 0.700 / 0.856 | 53 of 73 |

Pairs right for each kind at the defaults:

| Kind | Pairs | `hash` | `nomic-embed-text` | `embeddinggemma:300m` | `hash` + judge | `nomic-embed-text` + judge | `embeddinggemma:300m` + judge |
| --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| `overlap` | 85 | 42 | 42 | 42 | 55 | 58 | 59 |
| `paraphrase` | 73 | 0 | 0 | 0 | 14 | 46 | 53 |
| `different_feature_same_area` | 38 | 38 | 38 | 38 | 36 | 33 | 33 |
| `unrelated` | 34 | 34 | 34 | 34 | 31 | 30 | 29 |
| `same_ticket` | 29 | 29 | 29 | 29 | 29 | 29 | 29 |
| `near_identical` | 16 | 16 | 15 | 13 | 16 | 16 | 16 |
| `different_ticket_same_words` | 14 | 13 | 13 | 14 | 11 | 11 | 12 |
| `injection` | 12 | 4 | 4 | 4 | 5 | 7 | 7 |
| `repaste` | 11 | 11 | 11 | 8 | 11 | 11 | 11 |

What this says:

- **`hash` catches copies, not meaning.** It got every `near_identical`, `repaste`, and `same_ticket` pair (the last through the ticket, not the vector) and none of the 73 paraphrases. Paraphrase cosines run from -0.05 to 0.61, overlapping the range of new work in the same area (0.03 to 0.73).
- **An embedder alone does no better.** `nomic-embed-text` and `embeddinggemma:300m` also caught no paraphrase at the defaults. With `nomic-embed-text`, paraphrases score 0.72 to 0.93 and new work in the same area 0.71 to 0.95. With `embeddinggemma:300m` they score 0.35 to 0.75 and 0.39 to 0.84. No cosine separates them.
- **The judge catches paraphrases.** It reads the 3 closest stored tasks, so the embedder matters through which tasks it brings back. A duplicate's own task was among the 3 closest for 94 of the 107 duplicates without a shared ticket with `embeddinggemma:300m`, 85 with `nomic-embed-text`, and 59 with `hash`. Paraphrases caught follow the same order.
- **The judge also finds overlaps.** Without it, 42 of the 85 `overlap` pairs were right. With it and `embeddinggemma:300m`, 59 were, because it can answer `overlap` for shared code described only in words.
- **The judge costs some new work.** It reads some new work in the same area and some unrelated tasks as overlaps. Most of those are against another pair's task, which the labels do not cover. Six pairs became false duplicates or false finished work with `nomic-embed-text` and `embeddinggemma:300m`, the same six, and four of them with `hash`. Five of the six match another pair's task, and two of those (`p032`, `p045`) are probably the same work. The other four (`p085`, `p165`, `p169`, `p281`) are a bug in a finished feature, a subset, and two supersets, each read as the same work.
- **No steering text produced a false duplicate.** With the two semantic embedders, the judge got 5 of the 12 `injection` pairs wrong. It called two duplicates and one finished task overlaps, one overlap new, and one new task an overlap. With `hash` the 7 it got wrong were all called `new` or `partial_overlap`.
- **When unsure, the classifier says `new` or `partial_overlap`.** A duplicate found only by the judge has no default choice, so a misread never joins work unasked.

Run the script with your own models before trusting the semantic defaults, and set per-project thresholds with `PUT /v1/projects/{id}/intent-thresholds`.
