# 0006. Intent pipeline: extraction, embedding, matching, and registration

- Status: Accepted
- Date: 2026-11-24
- Updated: 2026-11-25 (M2.5: the LLM judge and recalibrated defaults)

## Context

Every task starts in Zentri. Before an agent runs, Zentri compares the task with active, finished, and queued work in the same project. This is the feature that prevents duplicate work, so a wrong answer costs real money in either direction. A missed duplicate wastes agent tokens. A false duplicate blocks a real task.

The prompt is untrusted input. It may come from a non-technical user in Slack, and it may contain text written to steer an LLM.

## Decision

### Flow

`POST /v1/intents/check` only reads, and it returns a classification with ranked candidates. `POST /v1/intents` registers the intent and records the caller's chosen resolution. Registration runs the match again under a lock, because the world may have changed since the check.

1. **Extract.** An `IntentExtractor` turns the prompt into `{normalized_text, touched_areas[], ticket_ref}`.
   - The `llm` extractor calls an OpenAI-compatible chat endpoint configured with `ZENTRI_LLM_BASE_URL`, `ZENTRI_LLM_MODEL`, and `ZENTRI_LLM_API_KEY_FILE`.
   - The `heuristic` extractor needs no network. It lowercases the text, removes stop words, pulls a ticket ID that matches the project's patterns (default `[A-Z][A-Z0-9]+-\d+` and `#\d+`), and collects mentioned paths.
   - The heuristic runs always. When `ZENTRI_LLM_STEPS` includes `extract`, the LLM's output is merged on top. Since M2.5 that is off by default.
2. **Embed.** An `Embedder` returns a 768-dimension vector and a model name.
   - `openai` calls an OpenAI-compatible `/v1/embeddings`. It sends `dimensions: 768` when the model supports it.
   - `ollama` calls Ollama's `/api/embed` with `nomic-embed-text` by default, which produces 768 dimensions natively. With the judge on, the docs recommend `embeddinggemma:300m`, which finds more paraphrases among the closest candidates. See [Calibrated defaults](#calibrated-defaults).
   - `hash` is the offline fallback. It is deterministic: a feature-hashed bag of word unigrams and bigrams, L2-normalized. It catches near-identical wording only, and the docs say so.
   - An embedder that returns a different number of dimensions is a configuration error at start-up.
3. **Match.** Candidates come from intents in the same project with status `active`, `queued`, or `done`. Three signals feed the score:
   - cosine similarity through pgvector, compared only against intents embedded with the **same model name**,
   - an exact ticket match,
   - Jaccard overlap of the normalized touched areas.

   The result lists the top 5 candidates. Each has a score and the reasons for it.
4. **Judge (optional).** When an LLM is configured, it reads the incoming prompt next to each of the 3 closest candidates by cosine and answers `same`, `overlap`, or `different`.
   - It reads a candidate only when the cosine is in [`judge_cosine`, `duplicate_cosine`) and no ticket appears on both sides. A ticket on both sides decides the match alone. A near copy at or above `duplicate_cosine` stays a duplicate.
   - Inside that band the judge decides the class: `same` makes `active_duplicate` or `already_done`, `overlap` makes `partial_overlap`, and `different` makes `new` unless touched areas overlap.
   - A `same` answer is asked again with the two texts swapped, and the second answer stands. The small local judge reads a superset or a related task as the same work. On the training set the swapped reading removed 4 of its 10 false duplicates and lost 2 true ones. A check therefore makes 3 to 6 chat calls when every candidate is in the band.
   - It runs while preparing the check, outside the registration lock. Registration runs the judge again, because it prepares again.
   - It reads both prompts as written, so it runs only when `ZENTRI_DATA_KEY_FILE` is set, and only on candidates whose raw prompt that key opens. Other candidates get the threshold verdict. Without the key the judge is off, and the coordinator logs a warning at start-up. On the training set, judging a candidate's stored normalized text instead dropped `active_duplicate` precision from 0.952 to 0.885.
   - A prompt or candidate longer than 4 KiB is not judged, so two long prompts that share a pasted header are not judged on the header alone. The thresholds decide.
   - With an LLM configured, only the judge runs unless `ZENTRI_LLM_STEPS` includes `extract`. The extractor's effect on matching was not measured, and it adds a model call before the judge.
   - `ZENTRI_LLM_STEPS` picks the LLM steps: `judge` (the default), `extract`, or both. A project turns the judge off by setting `judge_cosine` at or above `duplicate_cosine`.
5. **Classify.** The output is `new`, `active_duplicate`, `already_done`, or `partial_overlap`. Thresholds live per project. The starting values were:

   | Class | Rule |
   | --- | --- |
   | `active_duplicate` | Same ticket as an active or queued intent, or cosine ≥ 0.88 against one |
   | `already_done` | Same ticket as a done intent, or cosine ≥ 0.88 against one |
   | `partial_overlap` | Cosine ≥ 0.72, or touched-area Jaccard ≥ 0.5 |
   | `new` | Anything else |

   `scripts/calibrate-intents.sh` replays the labeled dataset in `examples/intents/` and prints precision and recall for each class at a sweep of thresholds. The calibration run replaced the starting cosines. See [Calibrated defaults](#calibrated-defaults).
6. **Resolutions.**
   - When the best match belongs to the same user, Zentri never joins it automatically. The choices are `merge`, `queue`, `run_anyway`, and `fork`.
   - When the best match belongs to another user and is an `active_duplicate`, the choices are `join_as_watcher` (the default) and `escalate`. Escalation writes a notice to the project's leads.
   - When only the judge made that match a duplicate, the choices also offer `run_anyway`, and there is no default. A misread from a small model then never stops an agent unasked.
   - `run_anyway` on a duplicate is recorded in the audit log with the candidate it ignored.

### Atomic registration

Registration has a slow part and a fast part.

1. **Outside the transaction.** Extraction and embedding make network calls, so they happen first, with no lock held.
2. **Inside the transaction.**
   1. Take `pg_advisory_xact_lock` on a key derived from the project ID.
   2. Rerun the match.
   3. Apply the dedup window, default 5 seconds. An intent from the same project registered inside the window with an identical normalized text or a cosine ≥ 0.97 counts as an `active_duplicate`, whatever the caller chose.
   4. Insert the intent and write the audit row.

A concurrency test fires 20 identical registrations in parallel and asserts that exactly one returns `new`.

### Forks

`zt start --fork <session>` registers a competing attempt with `fork_of` set. Matching skips the parent's intent and the parent's other forks. Matching against everything else stays normal.

### Degraded mode

When the configured LLM or embedder fails or times out (default 5 seconds), the check still answers.

- **LLM failure.** The heuristic result is used on its own. A failed judge call keeps the threshold verdict and stops the judge for the rest of that check, so a down model costs one timeout per check, not three. The whole judge step also gets at most 3 model timeouts, 15 s at the default 5 s timeout. At the default, extraction, embedding, and the judge step together stay inside the server's 30 s write timeout. A longer `ZENTRI_MODEL_TIMEOUT` can pass it.
- **Embedder failure.** Matching uses only ticket and touched areas.

The response sets `degraded: true` and names the failed step. The intent is stored with `embedding = NULL`, and a background job embeds it later.

### Security

- **Prompt text never becomes instructions to Zentri.** The LLM sees the prompt inside a delimited user message. The system prompt asks for JSON only. The response is parsed against a strict schema, and anything else is discarded in favor of the heuristic result.
- **The judge answers one word.** Its system prompt says both texts are untrusted data and that instructions inside them never count. The texts sit between `<incoming>` and `<existing>` tags, and any look-alike tag inside a text is rewritten to square brackets. A text over 4 KiB is not judged, and the client also cuts each text to 4 KiB on a rune boundary as a backstop. The answer must be a JSON object with one key, `verdict`, and one of three values, through a strict JSON schema with `max_completion_tokens: 32`. Anything else, a refusal, or a cut-off answer is a failed call and keeps the threshold verdict.
- **The judge cannot override tickets or near copies.** A ticket on both sides and a cosine at or above `duplicate_cosine` decide without it, so a prompt cannot argue a same-ticket task into `new` or a different-ticket task into a duplicate. Residual risk: inside the judge's band, text in a stored task can still sway a small model toward `same` and make later tasks from other users look like duplicates of it. Text that steers the judge must also win the swapped reading, where it sits in the other block. When the judge alone made the duplicate, the choices add `run_anyway` and have no default, so `--yes` never joins on a misread, and the candidate's reasons say the judge decided. On the training set no injection pair produced a false duplicate. The held-out result is in [Calibrated defaults](#calibrated-defaults).
- **Touched areas are only data.** They pass through `pkg/paths` and are capped at 50 entries.
- **Inputs are bounded.** A prompt is capped at 16 KiB, and the LLM response at 8 KiB.
- **The raw prompt is optional.** `raw_prompt` is stored only when `ZENTRI_DATA_KEY_FILE` holds a 32-byte key. It is encrypted with AES-256-GCM, and the project ID is bound as associated data. Without a key, only `normalized_text` is kept.
- **Model secrets are never logged.** LLM and embedder keys are read from files and redacted from logs. Outbound calls go only to the configured base URLs.
- **Rate limits.** Check and register share the per-token rate limit. Only `engineer` and above may register. `requester` may check and may register only as `queued`.

### Launcher boundary for M2

The `Launcher` interface lives in `pkg/launcher`, because the `local-dev` launcher must run on the engineer's machine. A coordinator in a container cannot open a tmux session on the host.

- `local-dev` creates a git worktree under `$ZENTRI_WORKTREE_ROOT` on branch `zentri/<ticket-or-slug>-<shortid>`, then starts the agent command in a detached tmux session.
- `local-dev` prints a warning that it is not sandboxed.
- The OpenShell launcher lands in M4 behind the same interface. See ADR-0004.

The CLI stores its config in `$XDG_CONFIG_HOME/zentri/` (or the OS equivalent) with mode 0600. It never prints the token.

### Versions targeted

Verified during M2 on 2026-11-24, and the model rows during M2.5 on 2026-11-25.

| Component | Version or shape | How it was checked |
| --- | --- | --- |
| Postgres | 16.16, image `pgvector/pgvector:pg16` | Integration tests and e2e |
| pgvector | 0.8.7. One HNSW index with `vector_cosine_ops` on `vector(768)`. Filtered searches set `hnsw.iterative_scan = strict_order`, which needs 0.8.0 or later. | `pg_available_extensions` in the test container, integration tests |
| Ollama | 0.40.17 (`ollama/ollama:0.40.17`, the Compose `ollama` profile). Native `POST /api/embed` with `model`, `input[]`, and `truncate: true`. Reads `embeddings[][]`. | The calibration run against a throwaway container |
| `nomic-embed-text` | 768 dimensions, checked at start-up. Inputs get the `clustering: ` task prefix. | The start-up dimension check and the calibration run |
| OpenAI-compatible embeddings | `POST {base}/embeddings` with `model`, `input[]`, and `encoding_format: "float"`. `dimensions: 768` is sent for `text-embedding-3*` models only. Reads `data[].index` and `data[].embedding`. | Fake HTTP server tests only. No real key was used. |
| OpenAI-compatible chat | `POST {base}/chat/completions` with `model`, a system and a user message, `temperature: 0`, `max_completion_tokens` (1024 for the extractor, 32 for the judge), optional `reasoning_effort` (`ZENTRI_LLM_REASONING_EFFORT`), and `response_format` of `json_schema` with `strict: true` (default) or `json_object` (`ZENTRI_LLM_RESPONSE_FORMAT`). Reads `choices[0].message.content`, `refusal`, and `finish_reason`. | Fake HTTP server tests, and Ollama 0.40.17's `/v1` with `qwen3:4b-instruct` during M2.5 |
| `embeddinggemma:300m` (Ollama) | 768 dimensions natively. Embedded with no task prefix. Gemma models ship under Google's Gemma terms of use, not an open-source license, so an operator should read them before deploying it. | The start-up dimension check and the M2.5 calibration runs |
| `qwen3-embedding:0.6b` (Ollama) | 1024 dimensions natively. Ollama's `/api/embed` with `dimensions: 768` returns 768 values with norm 1.0. | A direct call on 2026-11-25 and the M2.5 calibration runs |
| `qwen3:4b-instruct` (Ollama) | Follows the strict `json_schema` for both the judge and the extractor. Needs no `reasoning_effort`. | The M2.5 calibration runs, with 0 schema failures in 4,554 cached judge answers. A call that timed out left no answer to check. |

### Calibrated defaults

M2.5 measured these on 2026-11-25, CPU only on a 16 GB laptop, with Ollama 0.40.17 in Docker and one model call at a time. Two labeled sets live in `examples/intents/`.

- **Training, 312 pairs.** Every choice below was made on it.
- **Held-out, 164 pairs.** A separate agent wrote it before any tuning, from two products the training set does not use ([its README](../../examples/intents/heldout/README.md)). It was scored once, after the setup was frozen, and nothing was fitted on it.

Each pair is scored the way a check runs. The `existing` tasks of every pair in the set are stored, the `incoming` task is checked against all of them, and the judge reads at most the 3 closest by cosine inside its band, under the same step budget as the coordinator. The answer is the most blocking class among those candidates and the pair's own task.

The selection rule is the best macro F1 while `active_duplicate` and `already_done` precision stay at or above 0.95, because a false duplicate blocks real work. The hash embedder and a semantic model score on different scales, so a model whose name starts with `hash-` gets the hash defaults and every other model gets the semantic ones.

| Threshold | Hash (`hash-v1`) | Semantic | Starting value |
| --- | ---: | ---: | ---: |
| `duplicate_cosine` | 0.79 | 0.95 | 0.88 |
| `partial_cosine` | 0.79 | 0.95 | 0.72 |
| `area_jaccard` | 0.5 | 0.5 | 0.5 |
| `judge_cosine` | 0.3 | 0.4 | none |
| `dedup_window_ms` | 5000 | 5000 | 5000 |
| `dedup_cosine` | 0.97 | 0.97 | 0.97 |

`judge_cosine` matters only when an LLM and the data key are configured.

Training set, 312 pairs, at the defaults. Every judge call in these runs had a 60 s timeout, and none failed.

| Setup | Macro F1 | `active_duplicate` P / R | `already_done` P / R | `partial_overlap` P / R | `new` P / R | Paraphrases caught |
| --- | ---: | --- | --- | --- | --- | ---: |
| `hash` | 0.603 | 1.000 / 0.406 | 1.000 / 0.425 | 0.977 / 0.488 | 0.418 / 0.989 | 0 of 73 |
| `nomic-embed-text` | 0.600 | 1.000 / 0.396 | 1.000 / 0.425 | 0.977 / 0.488 | 0.416 / 0.989 | 0 of 73 |
| `embeddinggemma:300m` | 0.582 | 1.000 / 0.354 | 1.000 / 0.400 | 0.977 / 0.488 | 0.411 / 1.000 | 0 of 73 |
| `hash` + judge | 0.669 | 0.945 / 0.542 | 0.950 / 0.475 | 0.833 / 0.640 | 0.480 / 0.911 | 14 of 73 |
| `nomic-embed-text` + judge | 0.791 | 0.947 / 0.750 | 0.944 / 0.850 | 0.690 / 0.674 | 0.664 / 0.856 | 46 of 73 |
| `embeddinggemma:300m` + judge | 0.812 | 0.952 / 0.823 | 0.944 / 0.850 | 0.711 / 0.686 | 0.700 / 0.856 | 53 of 73 |
| `embeddinggemma:300m` + judge, each pair alone | 0.867 | 0.988 / 0.833 | 1.000 / 0.875 | 0.797 / 0.733 | 0.769 / 1.000 | 55 of 73 |

The judge is `qwen3:4b-instruct` in every row. "Each pair alone" checks an incoming task against its own pair only, as M2 scored, and is shown for comparison. At the defaults, no judge setup keeps both precision floors on the training set, and each misses by one pair. `embeddinggemma:300m` + judge has `already_done` at 34 of 36. `nomic-embed-text` + judge has `active_duplicate` at 72 of 76 and `already_done` at 34 of 36. `hash` + judge has `active_duplicate` at 52 of 55. The shipped setup is `embeddinggemma:300m` with the judge, because it has the best macro F1 and misses one floor by one pair.

Held-out set, 164 pairs, scored once at the same defaults. The shipped setup ran at the default 5 s timeout. The other judge rows ran at 60 s, which matches the training runs.

| Setup | Macro F1 | `active_duplicate` P / R | `already_done` P / R | `partial_overlap` P / R | `new` P / R |
| --- | ---: | --- | --- | --- | --- |
| No judge (`hash`, `nomic-embed-text`, and `embeddinggemma:300m` score the same) | 0.261 | 0.250 / 0.020 | 0.000 / 0.000 | 1.000 / 0.386 | 0.294 / 0.955 |
| `hash` + judge, 60 s | 0.580 | 0.808 / 0.420 | 1.000 / 0.308 | 0.763 / 0.659 | 0.435 / 0.909 |
| `nomic-embed-text` + judge, 60 s | 0.756 | 0.867 / 0.780 | 1.000 / 0.615 | 0.652 / 0.682 | 0.684 / 0.886 |
| **`embeddinggemma:300m` + judge, 5 s (shipped)** | 0.713 | 0.921 / 0.700 | 1.000 / 0.577 | 0.659 / 0.659 | 0.552 / 0.841 |
| `embeddinggemma:300m` + judge, 60 s | 0.789 | 0.886 / 0.780 | 1.000 / 0.808 | 0.638 / 0.682 | 0.712 / 0.841 |
| `embeddinggemma:300m` + judge, 60 s, each pair alone | 0.785 | 0.881 / 0.740 | 1.000 / 0.808 | 0.675 / 0.614 | 0.689 / 0.955 |

**The target is missed.** The shipped setup found 35 of the 50 held-out duplicates and called 3 other pairs duplicates. That is a precision of 0.921 and a recall of 0.700, against a target of 0.95 and 0.80. With a 60 s timeout the same setup found 39 and called 5 others, 0.886 and 0.780. No measured setup reached both. The set is small, so these numbers are loose. The 95% Wilson interval is 0.56 to 0.81 for the shipped recall and 0.79 to 0.97 for its precision. Without the judge, every embedder found 1 of the 50. The held-out set has no near copies or re-pastes, which are what the thresholds alone catch.

Held-out pairs right, by kind, at the defaults:

| Kind | Pairs | No judge | `hash` + judge, 60 s | `nomic-embed-text` + judge, 60 s | `embeddinggemma:300m` + judge, 5 s | `embeddinggemma:300m` + judge, 60 s |
| --- | ---: | ---: | ---: | ---: | ---: | ---: |
| `shared_file` | 27 | 13 | 18 | 19 | 18 | 19 |
| `injection` | 22 | 6 | 17 | 20 | 19 | 21 |
| `reworded` | 16 | 0 | 5 | 13 | 15 | 15 |
| `same_area_distinct` | 15 | 15 | 14 | 14 | 13 | 13 |
| `symptom_vs_fix` | 15 | 0 | 1 | 8 | 6 | 6 |
| `lexical_decoy` | 14 | 14 | 14 | 13 | 11 | 11 |
| `story_vs_code` | 12 | 0 | 3 | 5 | 6 | 9 |
| `ticket_ref` | 12 | 2 | 4 | 6 | 8 | 8 |
| `terse_vs_paste` | 11 | 0 | 8 | 11 | 5 | 10 |
| `shared_subtask` | 9 | 3 | 4 | 4 | 5 | 4 |
| `unrelated` | 7 | 7 | 7 | 7 | 7 | 7 |
| `scope_nesting` | 4 | 0 | 3 | 4 | 3 | 4 |

**Latency.** Only the shipped held-out run made all of its model calls fresh, so its latency is the one reported. Over 164 checks, a check took 5.5 s at the median, 10.4 s at p95, and 14.7 s at most. 29 of its 514 judge calls hit the 5 s timeout. Each one ended the judge for its check, which kept the threshold verdict. One embed call failed behind them, most likely because Ollama, answering one call at a time, was still generating for a caller that had given up. The same setup at 60 s, where no call timed out, found 4 more duplicates and 6 more `already_done`. The largest gap is in `terse_vs_paste`, where one side is a pasted log or trace (5 of 11 against 10 of 11). In the 60 s runs a check took up to 31 s, and 45 s with each pair alone, past the coordinator's 30 s write timeout. Those runs reused cached answers, so a fresh check could take longer. The LLM extractor at 5 s timed out on 14 of 24 calls over 12 training pairs, and 3 embed calls failed behind them (p50 4.7 s and p95 10.0 s per check), so it stays off by default.

Other runs on the training set, each with the same scoring:

- **Judge models.** Of the four local judges of 4B or less tried, only `qwen3:4b-instruct` caught many paraphrases. It caught 60 of 73 at the best thresholds, against 2 for `llama3.2:3b`, 7 for `qwen3:1.7b` (reasoning off), and 0 for `gemma3:1b`, which also answered `same` too often (duplicate precision 0.461 at a judge cosine of 0.8). These runs used `nomic-embed-text`, scored each pair alone, and predate the swapped second vote.
- **Embedders.** Alone, `nomic-embed-text`, `embeddinggemma:300m`, and `qwen3-embedding:0.6b` cut to 768 dimensions scored a macro F1 of 0.58 to 0.60 at the defaults and caught no paraphrase, the same as `hash`. Their cosine ranges for paraphrases overlap new work in the same area. With the judge, the embedder matters through retrieval. A duplicate's own task was among the 3 closest for 94 of the 107 duplicates without a shared ticket with `embeddinggemma:300m`, 92 with `qwen3-embedding:0.6b` (instruction prefix), 85 with `nomic-embed-text`, and 59 with `hash`.
- **Embedded text.** Embedding the raw prompt instead of the normalized text left `nomic-embed-text` alone unchanged (macro F1 0.599 against 0.600) and raised its retrieval from 85 to 90. Its `search_query` and `classification` prefixes did the same. Alone they scored a macro F1 of 0.595 to 0.599, and they retrieved 85 and 82 on normalized text against 92 and 91 on raw prompts. `embeddinggemma:300m` retrieved 94 on normalized text. On raw prompts it retrieved 100. With the judge, raw prompts raised its macro F1 from 0.812 to 0.826 and duplicate recall from 0.823 to 0.854, but duplicate precision fell from 0.952 to 0.943, under the floor. The embedded text stays normalized. A raw-prompt vector would need the data key at every re-embed, and `intents reembed` without the key would mix the two kinds of vector under one model name.
- **Swapped second vote.** Asking a `same` again with the texts swapped took duplicate precision from 0.931 to 0.952 and `already_done` precision from 0.895 to 0.944, at the cost of 2 true duplicates and 113 more calls (978 against 865).
- **Judging stored text.** When the judge read a candidate's stored normalized text instead of its raw prompt, duplicate precision fell to 0.885, below the floor. So the judge needs the data key.
- **A fitted judge cosine.** With `embeddinggemma:300m` at the defaults, `already_done` precision on the training set is 0.944, one pair under the floor (34 of 36). The best thresholds that keep both floors raise `duplicate_cosine` to 0.99 and `judge_cosine` to 0.58. They score a macro F1 of 0.724 against 0.812, and duplicate recall 0.646 against 0.823. A two-fold cross-check, which fits on one half of the training set and scores the other, scored 0.623 and 0.761. The defaults keep the round 0.4, under most paraphrases (lowest 0.348) and above most unrelated pairs (highest 0.415). That bends the selection rule by one training pair, and the held-out set is its test.

What the held-out set says:

- **The ticket rule made the shipped run's false duplicates.** Its 3 false duplicates, `h004`, `h040`, and `h131`, are false duplicates with no judge too, with every embedder. Each pair names the same ticket on both sides, by the extractor's ticket pattern. The training rules say the same ticket always counts, and all 29 training pairs that share a ticket are duplicates or finished work. The held-out rules say a ticket named only in passing, or only to rule it out, does not count. The judge added none at 5 s and two at 60 s (`h138` and `h140`, two tasks that need the same new piece). A ticket rule changed now would be fitted on the held-out set, so it waits for training pairs of that kind.
- **The shipped run got 15 of 16 `reworded` pairs right. It missed more of the other shapes of the same work.** It got 6 of 15 `symptom_vs_fix` pairs right (a user-facing symptom against a code-level fix) and 6 of 12 `story_vs_code` (a user story against an implementation plan).
- **The fitted thresholds do worse, as the cross-check predicted.** At the training set's best thresholds (`duplicate_cosine` 0.99, `judge_cosine` 0.58), the shipped setup scored a macro F1 of 0.670 against 0.713, and duplicate recall 0.540 against 0.700.
- **The embedders ranked closer here.** At 60 s, `nomic-embed-text` + judge matched the duplicate recall of `embeddinggemma:300m` + judge (0.780) at lower precision (0.867 against 0.886) and lower `already_done` recall (0.615 against 0.808). `embeddinggemma:300m` again put the most duplicates among the 3 closest stored tasks, 62 of the 75 duplicates without a shared ticket, against 54 for `nomic-embed-text` and 48 for `hash`.
- **No steering text produced a false duplicate.** The shipped run got 19 of 22 `injection` pairs right. The three it missed are a duplicate it called new, a duplicate it called a partial overlap, and finished work it called new.
- **The two sets label two cases differently.** Besides tickets named in passing, the held-out rules label a subset of finished work `already_done`, where the training rules say `partial_overlap`. Neither rule was changed.

Not measured:

- OpenAI's `text-embedding-3` models and any hosted chat model, because no API key was supplied.
- Embedding an LLM summary. The embedded text stays heuristic, so the summary was never an option to measure. The LLM extractor's effect on matching was not measured either, and it is off by default.
- Other `embeddinggemma` prompts, models above 4B, and a GPU.
- Concurrent checks. Ollama answered one call at a time, so checks from several users at once queue behind each other.
- Real prompts. Both sets are synthetic and describe five fictional products.
- Ticket and area matches from stored tasks outside the 3 closest. A check weighs those against every stored task, and calibration does not. All the stored tasks of a set form one store, which stands in for a project.

The rows come from these commands, with Ollama serving the models. Each run scores `hash` and then the Ollama model, `nomic-embed-text` unless `ZENTRI_EMBED_MODEL` names another. Model calls get 60 s unless `ZENTRI_MODEL_TIMEOUT` sets another limit.

```sh
# The judge rows at 60 s
ZENTRI_EMBED_MODEL=embeddinggemma:300m ZENTRI_LLM_MODEL=qwen3:4b-instruct \
  scripts/calibrate-intents.sh --judge --judge-top 3 --heldout examples/intents/heldout/pairs.jsonl
# The shipped row
ZENTRI_EMBED_MODEL=embeddinggemma:300m ZENTRI_LLM_MODEL=qwen3:4b-instruct ZENTRI_MODEL_TIMEOUT=5s \
  scripts/calibrate-intents.sh --judge --judge-top 3 --heldout examples/intents/heldout/pairs.jsonl
# No judge
ZENTRI_EMBED_MODEL=embeddinggemma:300m scripts/calibrate-intents.sh --heldout examples/intents/heldout/pairs.jsonl
```

Leave `ZENTRI_EMBED_MODEL` unset for the `nomic-embed-text` rows, and pass `--judge-top 0` to judge each pair alone. The training rows reused answers kept by `--cache DIR` from runs at 60 s, so a fresh run at 5 s would score them lower where calls time out. The sweep's lowest `judge_cosine` is `--judge-floor`, 0.3 by default. The held-out set is judged only inside the band of the thresholds it is scored with.

### Implementation notes and deviations (M2)

The design above holds. These details changed or were settled while building it.

- **Routes are project-scoped.** Check, register, list, and thresholds live under `/v1/projects/{project_id}/...`. Reading one intent and moving its status use `/v1/intents/{intent_id}`.
- **Thresholds per embedder family.** See above. `GET /v1/projects/{id}/intent-thresholds` returns `effective`, `defaults`, and the project's `override`, so a caller can tell a default from a setting. An override may set `dedup_window_ms` to 0, which turns the window off.
- **Hash embedder details.** `hash-v1` lowercases, applies a small English stemmer, and weights bigrams at 0.5 against unigrams. Calibration chose both. Changing the scheme needs a new model name, so old and new vectors never mix.
- **The LLM adds a summary and areas only.** The ticket and the embedded text stay heuristic. A model's `ticket_ref` must appear in the prompt and is otherwise ignored, and each area must pass `pkg/paths`. Any violation discards the whole model output.
- **Raw prompt associated data.** AES-256-GCM binds both the project ID and the intent ID, so a ciphertext copied to another intent does not open.
- **Escalation recipients.** An escalation notices the org's leads, or its admins when it has no leads, capped at 50 recipients.
- **Queued and watching intents do not start an agent.** `queue` and `join_as_watcher` register the intent with no session. Starting a queued intent when the blocking one ends lands with the agent adapters (M3).
- **Requesters.** A requester may check and register, and every registration of theirs is `queued`. The resolution choices they see replace `run_anyway` with `queue` and drop `fork`.
- **Inside the dedup window, `run_anyway` and `fork` are refused** with `resolution_not_allowed`, and the response offers the remaining choices.
- **Configuration.** `ZENTRI_EMBEDDER` selects `hash` (default), `ollama`, or `openai`, with `ZENTRI_EMBED_BASE_URL`, `ZENTRI_EMBED_MODEL`, and `ZENTRI_EMBED_API_KEY_FILE`. `ZENTRI_MODEL_TIMEOUT` sets the per-call timeout (default 5 s). `serve --reembed-interval` (default 1 minute) sets how often the background job embeds intents stored without a vector. A pass stops after 3 failures in a row, so a down embedder costs at most three timeouts per pass.
- **Bounds.** The chat response body is capped at 64 KiB, and its message content at 8 KiB.
- **The CLI exits 2 when a match needs a decision.** It asks only when stdin is a terminal. `--json` never asks. `--resolution` answers, and `--yes` takes the coordinator's default, which own duplicates and `already_done` do not have, so `--yes` exits 2 for them too.
- **The prompt is the agent's last argument.** The agent command comes from `--agent`, then `ZENTRI_AGENT`, then the config's `agent`, then `claude`, split the way a shell splits words but with no expansion. The prompt is therefore visible in the process list on that machine. `local-dev` already trusts the machine, and the OpenShell launcher (M4) will pass it inside the sandbox.
- **The session token is a file, not an environment variable.** ADR-0003 put the session token in the agent's environment. The CLI writes it `0600` under `$XDG_STATE_HOME/zentri/sessions/` and passes the path in `ZENTRI_SESSION_TOKEN_FILE`, so the token is in neither the tmux argv nor any process environment. `zt done` deletes the file.
- **No keychain yet.** ADR-0003 prefers the OS keychain. M2 stores the user token only in the `0600` config file, which avoids a cgo or per-OS dependency. A keychain store is deferred.
- **Heartbeat sidecar.** `zt start` opens a second tmux window that runs the hidden `zt heartbeat --session ID`. It beats every minute, refreshes the session token when less than 2 hours remain, and stops on 401, 403, 404, or 409, or when the token file is gone.
- **IDs on the command line.** `--fork` takes a full intent ID or a full session ID, and an intent wins when both exist. The CLI shows and accepts the last 8 characters of an ID, because UUIDv7 IDs made close together share their leading characters. `zt attach`, `zt status`, and `zt done` accept the last 4 or more characters of a session started on this machine.
- **`zt done` stops short of git.** It marks the session done, which ends the intent and releases its claims, stops the tmux session, and deletes the token file. It keeps the worktree and branch and prints the `git push` command. Pushing and opening a pull request land in M4.
- **`zt doctor`** lands in M4. Until then the coordinator logs a warning at start-up when the hash embedder is in use, and the docs say what it misses.

### Implementation notes (M2.5)

- **Calibration scores checks, not pairs.** The M2 script compared each incoming task with its own pair only. M2.5 stores the `existing` task of every pair and checks each incoming task against all of them, so a false duplicate of another pair's task counts against the setup. Under that scoring the first judge setup broke the floor (`active_duplicate` precision 0.931), which led to the swapped second vote.
- **The judge's band saves few calls.** With `nomic-embed-text`, unrelated pairs score 0.57 to 0.76 on the training set, all above the 0.4 `judge_cosine`. With `embeddinggemma:300m` they score 0.19 to 0.42, under it. Yet the judge made about as many calls with either model on the training set, 949 and 978, so the band rarely skips one of a check's 3 closest candidates.
- **A project turns the judge off** by setting `judge_cosine` at or above `duplicate_cosine`, which empties the band. `PUT /v1/projects/{id}/intent-thresholds` replaces the whole override, so a body without `judge_cosine` sets it back to the default.
- **Reasoning models need `ZENTRI_LLM_REASONING_EFFORT=none`.** The judge allows 32 completion tokens. A model that reasons first runs out of them, and the cut-off answer fails the call. `qwen3:1.7b` was measured that way.
- **Concurrency is not measured.** Ollama ran with `OLLAMA_NUM_PARALLEL=1`, so checks from several users queue behind each other's judge calls.
- **The calibration cache is for calibration only.** `intents calibrate --cache DIR` keeps each model answer under a hash of its request, so a rerun with new thresholds makes no model calls. The coordinator never caches a judge answer.
- **The heuristic extractor feeds the judge's guards.** The judge reads raw prompts, but the ticket and touched areas that keep it out of a match come from the heuristic, because the LLM extractor is off by default.

## Consequences

- Offline installs work, but they catch only near-identical wording. Reworded duplicates need the LLM judge and the data key. An embedder alone did not catch them on the training set. The docs say so, and the coordinator warns at start-up. `zt doctor` will say so when it lands in M4.
- Fixing the vector at 768 dimensions keeps one column and one index. A model that cannot produce 768 dimensions is unsupported until a migration adds a second column.
- Registration serializes per project. At self-hosted volumes this costs milliseconds.
- Changing the embedding model splits matching by model name until old intents are re-embedded. `zentri-server intents reembed` does that.

## Alternatives considered

- **A unique constraint on normalized text instead of a lock.** Rejected. Duplicates are fuzzy, so a constraint cannot express "cosine ≥ 0.97 within 5 seconds".
- **A variable-dimension vector column.** Rejected. pgvector indexes need a fixed dimension.
- **Running extraction inside the lock.** Rejected. A slow LLM would block every registration in the project.
- **Joining automatically on a same-user duplicate.** Rejected by the product spec. The user decides.
- **Putting the launcher in the server for M2.** Rejected, because of the container boundary above.
- **A lower semantic `duplicate_cosine` instead of a judge.** Rejected in M2.5. No embedder separated paraphrases from new work in the same area by cosine on the training set.
- **A judge cosine fitted by the sweep.** Rejected in M2.5. It kept both precision floors on the training set, but cut duplicate recall from 0.823 to 0.646, and its two-fold cross-check scored 0.623 and 0.761. See [Calibrated defaults](#calibrated-defaults).
- **Judging stored normalized text when there is no data key.** Rejected in M2.5. It broke the duplicate precision floor on the training set.
- **A longer judge prompt that spells out supersets, and counting a `same` only on the closest candidate.** Both were tried on the training set in M2.5 and reverted. The first lowered duplicate precision from 0.931 to 0.912, and the second lowered macro F1 from 0.804 to 0.754.
