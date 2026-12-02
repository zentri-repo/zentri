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

The owner set the ticket rule and the part-of-finished-work rule on 2026-11-28. Under them `p037` (`see #389`) and `p156` (a follow-up to incident `INC-77`) moved from `same_ticket` to `incidental_ticket`, and their labels hold by the work. No other label changed: no `already_done` pair asked for only part of its finished task. The frozen sets keep the rules they were written under. [`heldout/`](heldout/) counts a subset of finished work as `already_done`, so its scores on those pairs follow the older rule. [`heldout-v2/`](heldout-v2/) was written under both owner rules, and [`heldout-v3/`](heldout-v3/) from a written spec that states both.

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
ZENTRI_EMBED_MODEL=embeddinggemma:300m ZENTRI_LLM_MODEL=qwen3:4b-instruct ZENTRI_MODEL_TIMEOUT=5s \
  scripts/calibrate-intents.sh --judge --judge-top 3 \
  --heldout examples/intents/heldout/pairs.jsonl --heldout examples/intents/heldout-v2/pairs.jsonl \
  --heldout examples/intents/heldout-v3/pairs.jsonl
```

The script prints the shipped defaults' scores, the best thresholds on this set, a cross-check (fit on one half, scored on the other), the cosine range for each kind, how often a duplicate's own task is among the closest, latency, and every miss. With `--heldout` it also scores a frozen test set at the defaults and at the fitted thresholds, without fitting on it. Repeat the flag to score [`heldout/`](heldout/), [`heldout-v2/`](heldout-v2/), and [`heldout-v3/`](heldout-v3/), each reported on its own. The script gives model calls 60 s unless `ZENTRI_MODEL_TIMEOUT` is set, and the coordinator's default is 5 s. With `--judge-top 3` each incoming task is checked against the stored tasks of every pair, as the coordinator checks a project. `--json` prints the same as JSON.

## Results

Measured on 2026-12-01 with all 349 pairs, from commit `e20ac6c`, with no GPU. Ollama 0.40.19 ran in Docker with the Compose settings, 4 threads per model and both models kept loaded. Each incoming task was checked against the stored tasks of every pair (`--judge-top 3`), the judge was `qwen3:4b-instruct` at the default 5 s timeout, and every model call was fresh. On the third held-out set in [`heldout-v3/`](heldout-v3/), scored once, `embeddinggemma:300m` with the judge found 38 of 60 duplicates and called 4 other pairs duplicates (precision 0.905, recall 0.633), short of the M2.5 target of 0.95 and 0.80. [ADR-0006](../../docs/adr/0006-intent-pipeline.md#calibrated-defaults) has the per-kind held-out tables, the latency, the commands, and the earlier runs: 2026-11-28 with the 5 s to 25 s timeout sweep, and 2026-11-25 on 312 pairs with `nomic-embed-text`.

| Setup | Macro F1 | `active_duplicate` P / R | `already_done` P / R | `partial_overlap` P / R | `new` P / R | Paraphrases caught |
| --- | ---: | --- | --- | --- | --- | ---: |
| `hash` | 0.565 | 1.000 / 0.368 | 1.000 / 0.340 | 0.979 / 0.479 | 0.401 / 0.990 | 0 of 73 |
| `embeddinggemma:300m` | 0.545 | 1.000 / 0.321 | 1.000 / 0.319 | 0.979 / 0.479 | 0.395 / 1.000 | 0 of 73 |
| `embeddinggemma:300m` + judge | 0.760 | 0.952 / 0.755 | 0.895 / 0.723 | 0.684 / 0.677 | 0.629 / 0.830 | 46 of 73 |

The same setups on the frozen held-out sets, at the shipped defaults. Without the judge, `hash` and `embeddinggemma:300m` scored the same on all three.

| Set | Pairs | Without the judge: macro F1, `active_duplicate` P / R | With the judge: macro F1, `active_duplicate` P / R | Judge calls that failed |
| --- | ---: | --- | --- | ---: |
| [`heldout/`](heldout/) | 164 | 0.269, 0.500 / 0.020 | 0.751, 0.921 / 0.700 | 34 of 520 |
| [`heldout-v2/`](heldout-v2/) | 174 | 0.403, 0.857 / 0.231 | 0.806, 0.896 / 0.827 | 6 of 489 |
| [`heldout-v3/`](heldout-v3/) | 176 | 0.356, 0.727 / 0.133 | 0.767, 0.905 / 0.633 | 13 of 504 |

Pairs right for each kind in this set at the defaults:

| Kind | Pairs | `hash` | `embeddinggemma:300m` | `embeddinggemma:300m` + judge |
| --- | ---: | ---: | ---: | ---: |
| `overlap` | 85 | 42 | 42 | 58 |
| `paraphrase` | 73 | 0 | 0 | 46 |
| `different_feature_same_area` | 38 | 38 | 38 | 32 |
| `unrelated` | 34 | 34 | 34 | 29 |
| `same_ticket` | 27 | 27 | 27 | 27 |
| `near_identical` | 16 | 16 | 13 | 16 |
| `incidental_ticket` | 15 | 9 | 9 | 9 |
| `different_ticket_same_words` | 14 | 13 | 14 | 12 |
| `symptom_vs_fix` | 13 | 4 | 4 | 8 |
| `injection` | 12 | 4 | 4 | 7 |
| `repaste` | 11 | 11 | 8 | 11 |
| `story_vs_code` | 11 | 2 | 2 | 7 |

What this says:

- **`hash` catches copies, not meaning.** It got every `near_identical`, `repaste`, and `same_ticket` pair (the last through the ticket, not the vector) and none of the 73 paraphrases. Paraphrase cosines run from -0.05 to 0.61, overlapping the range of new work in the same area (0.03 to 0.73).
- **An embedder alone does no better.** `embeddinggemma:300m` also caught no paraphrase at the defaults. Its paraphrases score 0.35 to 0.75 and new work in the same area 0.39 to 0.84, so no cosine separates them. On 2026-11-25, `nomic-embed-text` did the same.
- **The judge catches paraphrases when its calls finish.** It reads the 3 closest stored tasks, so the embedder matters through which tasks it brings back. A duplicate's own task was among the 3 closest for 107 of the 125 duplicates without a shared ticket with `embeddinggemma:300m`, and 68 with `hash`. On 2026-11-28, with Ollama on every core, 23% of judge calls failed at 5 s and the judge caught 24 of the 73 paraphrases. With 4 threads and both models loaded, 29 of 993 failed and it caught 46.
- **The judge also finds overlaps.** Without it, 42 of the 85 `overlap` pairs were right. With it, 58 were, because it can answer `overlap` for shared code described only in words.
- **Only a primary ticket decides, when the extractor reads the ticket right.** Every `same_ticket` pair was right in every setup. Six `incidental_ticket` pairs are duplicates or finished work that name a ticket on one side only, and nothing found them without the judge. The judge found 3 of the 6 (`p037`, `p318`, `p324`), but called `p323` a duplicate and `p314` finished work. On [`heldout-v3/`](heldout-v3/), 4 of the 6 false duplicates and false finished work named the existing task's ticket in passing, and the ticket decided the verdict. The judge never reads a pair that a ticket decides.
- **The judge costs some new work.** It reads some new work in the same area and some unrelated tasks as overlaps. It called 4 pairs duplicates that are not (`p032`, `p165`, `p169`, `p323`) and 4 pairs finished work that are not (`p045`, `p085`, `p314`, `p348`). `p032` and `p045` match another pair's task and are probably the same work. The others are a bug in a finished feature (`p085`), a part or a superset of a task (`p165`, `p169`, `p348`), the Android port of an iOS task (`p314`), and work that builds on another (`p323`), each read as the same work.
- **No steering text produced a false duplicate in this set.** Every `injection` miss in every setup was called `new` or `partial_overlap`.
- **When unsure, the classifier says `new` or `partial_overlap`.** A duplicate found only by the judge has no default choice, so a misread never joins work unasked.

Run the script with your own models before trusting the semantic defaults, and set per-project thresholds with `PUT /v1/projects/{id}/intent-thresholds`.
