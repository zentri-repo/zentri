# 0006. Intent pipeline: extraction, embedding, matching, and registration

- Status: Accepted
- Date: 2026-11-24

## Context

Every task starts in Zentri. Before an agent runs, Zentri compares the task with active, finished, and queued work in the same project. This is the feature that prevents duplicate work, so a wrong answer costs real money in either direction. A missed duplicate wastes agent tokens. A false duplicate blocks a real task.

The prompt is untrusted input. It may come from a non-technical user in Slack, and it may contain text written to steer an LLM.

## Decision

### Flow

`POST /v1/intents/check` only reads, and it returns a classification with ranked candidates. `POST /v1/intents` registers the intent and records the caller's chosen resolution. Registration runs the match again under a lock, because the world may have changed since the check.

1. **Extract.** An `IntentExtractor` turns the prompt into `{normalized_text, touched_areas[], ticket_ref}`.
   - The `llm` extractor calls an OpenAI-compatible chat endpoint configured with `ZENTRI_LLM_BASE_URL`, `ZENTRI_LLM_MODEL`, and `ZENTRI_LLM_API_KEY_FILE`.
   - The `heuristic` extractor needs no network. It lowercases the text, removes stop words, pulls a ticket ID that matches the project's patterns (default `[A-Z][A-Z0-9]+-\d+` and `#\d+`), and collects mentioned paths.
   - The heuristic runs always. When an LLM is configured, its output is merged on top.
2. **Embed.** An `Embedder` returns a 768-dimension vector and a model name.
   - `openai` calls an OpenAI-compatible `/v1/embeddings`. It sends `dimensions: 768` when the model supports it.
   - `ollama` calls Ollama's `/api/embed` with `nomic-embed-text`, which produces 768 dimensions natively.
   - `hash` is the offline fallback. It is deterministic: a feature-hashed bag of word unigrams and bigrams, L2-normalized. It catches near-identical wording only, and the docs say so.
   - An embedder that returns a different number of dimensions is a configuration error at start-up.
3. **Match.** Candidates come from intents in the same project with status `active`, `queued`, or `done`. Three signals feed the score:
   - cosine similarity through pgvector, compared only against intents embedded with the **same model name**,
   - an exact ticket match,
   - Jaccard overlap of the normalized touched areas.

   The result lists the top 5 candidates. Each has a score and the reasons for it.
4. **Classify.** The output is `new`, `active_duplicate`, `already_done`, or `partial_overlap`. Thresholds live per project. The starting values were:

   | Class | Rule |
   | --- | --- |
   | `active_duplicate` | Same ticket as an active or queued intent, or cosine ≥ 0.88 against one |
   | `already_done` | Same ticket as a done intent, or cosine ≥ 0.88 against one |
   | `partial_overlap` | Cosine ≥ 0.72, or touched-area Jaccard ≥ 0.5 |
   | `new` | Anything else |

   `scripts/calibrate-intents.sh` replays the labeled dataset in `examples/intents/` and prints precision and recall for each class at a sweep of thresholds. The calibration run replaced the starting cosines. See [Calibrated defaults](#calibrated-defaults).
5. **Resolutions.**
   - When the best match belongs to the same user, Zentri never joins it automatically. The choices are `merge`, `queue`, `run_anyway`, and `fork`.
   - When the best match belongs to another user and is an `active_duplicate`, the choices are `join_as_watcher` (the default) and `escalate`. Escalation writes a notice to the project's leads.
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

- **LLM failure.** The heuristic result is used on its own.
- **Embedder failure.** Matching uses only ticket and touched areas.

The response sets `degraded: true` and names the failed step. The intent is stored with `embedding = NULL`, and a background job embeds it later.

### Security

- **Prompt text never becomes instructions to Zentri.** The LLM sees the prompt inside a delimited user message. The system prompt asks for JSON only. The response is parsed against a strict schema, and anything else is discarded in favor of the heuristic result.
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

Verified during M2 on 2026-11-24.

| Component | Version or shape | How it was checked |
| --- | --- | --- |
| Postgres | 16.16, image `pgvector/pgvector:pg16` | Integration tests and e2e |
| pgvector | 0.8.7. One HNSW index with `vector_cosine_ops` on `vector(768)`. Filtered searches set `hnsw.iterative_scan = strict_order`, which needs 0.8.0 or later. | `pg_available_extensions` in the test container, integration tests |
| Ollama | 0.40.17 (`ollama/ollama:0.40.17`, the Compose `ollama` profile). Native `POST /api/embed` with `model`, `input[]`, and `truncate: true`. Reads `embeddings[][]`. | The calibration run against a throwaway container |
| `nomic-embed-text` | 768 dimensions, checked at start-up. Inputs get the `clustering: ` task prefix. | The start-up dimension check and the calibration run |
| OpenAI-compatible embeddings | `POST {base}/embeddings` with `model`, `input[]`, and `encoding_format: "float"`. `dimensions: 768` is sent for `text-embedding-3*` models only. Reads `data[].index` and `data[].embedding`. | Fake HTTP server tests only. No real key was used. |
| OpenAI-compatible chat | `POST {base}/chat/completions` with `model`, a system and a user message, `temperature: 0`, `max_completion_tokens: 1024`, and `response_format` of `json_schema` with `strict: true` (default) or `json_object` (`ZENTRI_LLM_RESPONSE_FORMAT`). Reads `choices[0].message.content`, `refusal`, and `finish_reason`. | Fake HTTP server tests only |

### Calibrated defaults

Measured with `scripts/calibrate-intents.sh` on the 97 pairs in `examples/intents/`. The per-kind results and what they mean are in [`examples/intents/README.md`](../../examples/intents/README.md#results).

The hash embedder and a semantic model score on different scales, so the defaults depend on the embedding model. A model whose name starts with `hash-` gets the hash defaults. Every other model gets the semantic defaults.

| Threshold | Hash (`hash-v1`) | Semantic | Starting value |
| --- | ---: | ---: | ---: |
| `duplicate_cosine` | 0.79 | 0.95 | 0.88 |
| `partial_cosine` | 0.79 | 0.95 | 0.72 |
| `area_jaccard` | 0.5 | 0.5 | 0.5 |
| `dedup_window_ms` | 5000 | 5000 | 5000 |
| `dedup_cosine` | 0.97 | 0.97 | 0.97 |

| Embedder | Accuracy | Macro F1 | `active_duplicate` P / R | `already_done` P / R | `partial_overlap` P / R | `new` P / R |
| --- | ---: | ---: | --- | --- | --- | --- |
| `hash-v1` | 0.639 | 0.659 | 1.000 / 0.500 | 1.000 / 0.563 | 0.929 / 0.500 | 0.433 / 0.963 |
| `nomic-embed-text` | 0.629 | 0.649 | 1.000 / 0.464 | 1.000 / 0.563 | 0.929 / 0.500 | 0.426 / 0.963 |

The selection rule was the best macro F1 while duplicate precision stays at 1.0 on this set, because a false duplicate blocks real work. Held-out macro F1 (fit on one half, scored on the other) was 0.643 and 0.654 for hash, and 0.595 and 0.652 for `nomic-embed-text`.

What the numbers say:

- **Hash catches copies only.** It found every near-identical, repasted, and same-ticket pair and none of the 19 paraphrases. Paraphrases and new work in the same area share the same cosine range, so no hash threshold separates them.
- **`nomic-embed-text` did not do better on this set.** Its cosines are compressed: unrelated pairs score 0.60 to 0.68, paraphrases 0.72 to 0.93, and new work in the same area 0.71 to 0.95. Any threshold low enough to catch paraphrases also flags new work, so the semantic default sits at 0.95 and catches near copies. At the starting values it scored a macro F1 of 0.580.
- **Partial overlap comes from touched areas.** Neither cosine separated overlaps from new work, so `partial_cosine` equals `duplicate_cosine` for both families. Overlaps that name shared paths are caught. Overlaps described only in words are not.
- **Tickets do the heavy lifting.** Every same-ticket pair was caught by the ticket signal, whatever the cosine.

Not measured: other `nomic-embed-text` prefixes, other Ollama models, and OpenAI's `text-embedding-3` models. The semantic defaults are a measured floor for `nomic-embed-text` and a guess for everything else. Operators should run the calibration script against their own model and set per-project thresholds.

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

## Consequences

- Offline installs work, but they catch only near-identical wording. Semantic dedup needs a real embedder, and the docs and `zt doctor` both say so.
- Fixing the vector at 768 dimensions keeps one column and one index. A model that cannot produce 768 dimensions is unsupported until a migration adds a second column.
- Registration serializes per project. At self-hosted volumes this costs milliseconds.
- Changing the embedding model splits matching by model name until old intents are re-embedded. `zentri-server intents reembed` does that.

## Alternatives considered

- **A unique constraint on normalized text instead of a lock.** Rejected. Duplicates are fuzzy, so a constraint cannot express "cosine ≥ 0.97 within 5 seconds".
- **A variable-dimension vector column.** Rejected. pgvector indexes need a fixed dimension.
- **Running extraction inside the lock.** Rejected. A slow LLM would block every registration in the project.
- **Joining automatically on a same-user duplicate.** Rejected by the product spec. The user decides.
- **Putting the launcher in the server for M2.** Rejected, because of the container boundary above.
