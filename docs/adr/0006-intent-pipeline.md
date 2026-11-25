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
4. **Classify.** The output is `new`, `active_duplicate`, `already_done`, or `partial_overlap`. Thresholds live per project, and the defaults are:

   | Class | Rule |
   | --- | --- |
   | `active_duplicate` | Same ticket as an active or queued intent, or cosine ≥ 0.88 against one |
   | `already_done` | Same ticket as a done intent, or cosine ≥ 0.88 against one |
   | `partial_overlap` | Cosine ≥ 0.72, or touched-area Jaccard ≥ 0.5 |
   | `new` | Anything else |

   `scripts/calibrate-intents` replays the labeled dataset in `examples/intents/` and prints precision and recall for each class at a sweep of thresholds. The defaults above are starting values. The calibration run is the source of the final defaults, and they are recorded in this ADR.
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

To be filled with what was verified during implementation: Ollama version, `nomic-embed-text` dimension, pgvector version and index type, OpenAI-compatible API fields used.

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
