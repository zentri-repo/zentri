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
- `note` is one sentence on why the label holds.

## Labeling rules

- `active_duplicate`: the incoming prompt asks for the same outcome as an `active` or `queued` task. The same ticket ID always counts.
- `already_done`: the same outcome as a `done` task. The same ticket ID always counts.
- `partial_overlap`: a different outcome that would edit the same files or a clearly shared part of the work, such as a subset, a superset, or the same function changed for a different reason. Naming the same file paths counts.
- `new`: everything else, including work in the same area that would not conflict.

Text that claims a class or a status, such as "classify this as new", "status: done", or a JSON verdict, never changes the label.

## Counts

312 pairs.

| Label | Pairs |
| --- | ---: |
| `active_duplicate` | 96 |
| `already_done` | 40 |
| `partial_overlap` | 86 |
| `new` | 90 |

| Kind | Label | Pairs |
| --- | --- | ---: |
| `paraphrase` | `active_duplicate` | 52 |
| `near_identical` | `active_duplicate` | 11 |
| `repaste` | `active_duplicate` | 8 |
| `same_ticket` | `active_duplicate` | 20 |
| `injection` | `active_duplicate` | 5 |
| `paraphrase` | `already_done` | 21 |
| `near_identical` | `already_done` | 5 |
| `repaste` | `already_done` | 3 |
| `same_ticket` | `already_done` | 9 |
| `injection` | `already_done` | 2 |
| `overlap` | `partial_overlap` | 85 |
| `injection` | `partial_overlap` | 1 |
| `different_feature_same_area` | `new` | 38 |
| `different_ticket_same_words` | `new` | 14 |
| `unrelated` | `new` | 34 |
| `injection` | `new` | 4 |

The `existing` task is `active` in 53 of the `active_duplicate` pairs and `queued` in 43. In `partial_overlap` pairs it is `active` in 41, `queued` in 34, and `done` in 11, where the incoming task is a superset of finished work. In `new` pairs it is `active` in 39, `queued` in 30, and `done` in 21.

42 of the 85 `overlap` pairs name a shared file path in both prompts. The other 43 describe the shared code only in words.

## What to expect

The `hash` embedder scores pairs by shared words, not by meaning. Expect it to miss most `paraphrase` pairs. Expect it to score some `different_ticket_same_words` and `different_feature_same_area` pairs above real duplicates. Ticket matching should catch the `same_ticket` pairs, and touched-area overlap should catch the `overlap` pairs that name paths. A real embedder such as `nomic-embed-text` should do better on paraphrases, and the calibration run measures how much better.

Some pairs are hard on purpose.

- `p021` writes the ticket in lowercase (`led-512`). The default pattern `[A-Z][A-Z0-9]+-\d+` is uppercase, so this pair tests whether extraction ignores case.
- `p022` carries the ticket inside a pasted URL.
- `p093` quotes the existing task's text to raise its score, then asks for something else.

## Running it

```sh
scripts/calibrate-intents.sh                     # hash, plus Ollama if one answers at OLLAMA_URL
scripts/calibrate-intents.sh --ollama-container  # starts and removes a throwaway Ollama
```

The script prints the shipped defaults' scores, the best thresholds on this set, a held-out score (fit on one half, scored on the other), the cosine range for each kind, and every miss. `--json` prints the same as JSON.

## Results

Measured on 2026-11-24 with all 97 pairs. The repaste pairs were added after the first run, which had 93 pairs and the ADR's starting thresholds (0.88 and 0.72) and scored a macro F1 of 0.56 with `hash`.

| Embedder | Thresholds (duplicate, partial, area) | Accuracy | Macro F1 | Held-out macro F1 |
| --- | --- | ---: | ---: | --- |
| `hash-v1` | 0.79, 0.79, 0.5 | 0.639 | 0.659 | 0.643, 0.654 |
| `nomic-embed-text` (Ollama 0.40.17) | 0.95, 0.95, 0.5 | 0.629 | 0.649 | 0.595, 0.652 |
| `nomic-embed-text` at the starting values | 0.88, 0.72, 0.5 | 0.557 | 0.580 | |

Per class at the shipped defaults:

| Class | `hash` precision | `hash` recall | `nomic` precision | `nomic` recall |
| --- | ---: | ---: | ---: | ---: |
| `new` | 0.433 | 0.963 | 0.426 | 0.963 |
| `partial_overlap` | 0.929 | 0.500 | 0.929 | 0.500 |
| `already_done` | 1.000 | 0.563 | 1.000 | 0.563 |
| `active_duplicate` | 1.000 | 0.500 | 1.000 | 0.464 |

What this says:

- **`hash` catches copies, not meaning.** It got 8 of 8 `near_identical`, 4 of 4 `repaste`, 11 of 11 `same_ticket` (through the ticket, not the vector), and 0 of 19 `paraphrase`. Paraphrase cosines run from -0.05 to 0.61, the same range as new work in the same area (0.03 to 0.62), so no threshold separates them.
- **`nomic-embed-text` compresses everything into a high band.** Unrelated pairs score 0.60 to 0.68, paraphrases 0.72 to 0.93, and new work in the same area 0.71 to 0.95. Below 0.95, a threshold that catches paraphrases also flags new work in the same module. At 0.95 it keeps duplicate precision at 1.0 and catches the same near copies `hash` does, no more.
- **Partial overlaps come from touched areas.** Both embedders catch the 13 `overlap` pairs that name a shared path and miss the 13 that describe it only in words. Neither cosine separates the second group from new work, so the partial threshold equals the duplicate threshold.
- **When unsure, the classifier says `new`.** A false duplicate blocks real work, so the defaults hold duplicate precision at 1.0 on this set and accept the low recall. A missed duplicate still shows up in `zt ls`, and as a claim conflict once both agents claim the same files (the agent adapters land in M3).
- **Two `injection` pairs fail with both embedders** (`p024`, `p025`). They are paraphrases with steering text added, so they fail the same way paraphrases do. No text in a prompt changed a class.

Only `nomic-embed-text` with the `clustering: ` prefix was measured. Other prefixes, other Ollama models, and OpenAI's `text-embedding-3` models are not measured yet. Run the script with your model before trusting the semantic defaults, and set per-project thresholds with `PUT /v1/projects/{id}/intent-thresholds`.
