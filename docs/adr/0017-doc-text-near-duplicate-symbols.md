# 0017. Doc text as a second signal for near-duplicate symbols

- Status: Accepted. M8 slice D builds it. Doc thresholds are measured for the offline lexical scorer and two Ollama models only.
- Date: 2026-12-02
- Deciders: owner (the M8 plan in docs/plan/ROADMAP.md)

## Context

[ADR-0007](0007-mcp-and-agent-adapters.md) section 10.7 raises `symbol_near_duplicate` when two sessions add symbols of one kind whose normalized names reach a `pg_trgm` similarity of 0.63. On its 200 held-out name pairs that rule reached precision 0.710 and recall 0.660. Names that share no letters, such as `parseCSV` and `readCommaSeparated`, never match.

ADR-0007 also planned a doc-text cosine at ADR-0006's `partial_cosine`. It was to run only with a semantic embedder, fed by the background re-embed job, and stay off with `hash`, the offline default. Slice 2 did not build it.

The pieces it needs already exist:

- The indexer keeps each public symbol's doc comment. It keeps the first sentence of the first paragraph, on one line, at most 300 characters (ADR-0007 10.5).
- The coordinator redacts secrets from docs before it stores them, and records `snapshot.redacted` (THREAT_MODEL T18).
- `session_symbols.doc` holds the redacted doc of every snapshot symbol.

Doc comments come from agents' code, so they are untrusted input. They can hold anything a repository holds.

The M8 plan set these limits:

- The default stays offline.
- No new service.
- Doc text goes nowhere that is not already configured.
- Doc text is capped and never logged.
- ADR-0006's dedup thresholds and results stay as they are.

## Decision

1. **Doc text is a second signal.** Two symbols of one kind with different normalized names are near duplicates when their names reach 0.63, or when their doc texts reach the doc scorer's threshold. Exact matches and the name rule are unchanged. A plan names symbols without docs, so matching against plans is unchanged.
2. **The scorer follows the configured embedder.**
   - An embedder listed in `overlap.SemanticDocCosine` reads the docs. Today that is `ollama/embeddinggemma:300m` at 0.73 and `ollama/nomic-embed-text:v1.5` at 0.89, plus each model's untagged and `:latest` names.
   - Any other embedder gets the lexical scorer `doc-lexical-v1` at 0.47. That includes `hash`, the default, and OpenAI. It runs in the coordinator process and sends nothing anywhere.
   - So a doc reaches a model only when the operator already sends prompts and plan summaries to that model, and only when that model has a measured threshold.
3. **The lexical scorer counts shared words.** It splits a doc into words the way names are split, lowercases them, drops stop words, and strips common suffixes. It hashes each distinct word with FNV-64a to a signed slot of a 768-dimension vector, then scales the vector to unit length. 768 is the width of every stored vector.
4. **What a scorer reads.**
   - A leading copy of the symbol's own name is dropped, because Go docs start with the name. For `Receiver.Method` the bare method name is dropped.
   - A doc with fewer than 3 content words takes no part.
   - The lexical scorer reads the content words. A semantic model reads the sentence.
   - Either way the text is at most 300 bytes, cut at a rune boundary.
5. **Each model has its own threshold.** Each model spreads cosines on its own scale. Two unrelated docs score a median of 0.28 under embeddinggemma and 0.67 under nomic-embed-text. So no single threshold holds, and `partial_cosine`, fit on task prompts, does not apply. A model with no measured threshold falls back to the lexical scorer instead of a guess.
6. **How a threshold is picked.**
   - `zentri-server overlap calibrate-docs` picks it, run by `scripts/calibrate-symbol-docs.sh`.
   - It sweeps from 0.30 to 0.99 in steps of 0.01 on the tuning set only. Names count as they do in the coordinator, through `pg_trgm` in a throwaway Postgres.
   - It picks the best F0.5 among the thresholds that flag at most 0.1% of the tuning set's unlabeled pairs. A tie goes to the higher threshold.
   - An unlabeled pair is two symbols of one kind from different labeled pairs, both with doc text and with different names. Nearly all are unrelated.
   - The labeled pairs are mostly hard cases, so they cannot show how often a threshold fires on symbols that only share a codebase. That is most of what a snapshot meets. A session that changed 30 symbols, beside two others that changed 30 each, forms 1,800 pairs.
7. **Vectors are stored once per text.**
   - Migration `00015_symbol_doc_embeddings.sql` adds `symbol_doc_embeddings`. Its key is the project, the model name, and the SHA-256 of the text the scorer read. It holds a `vector(768)` and no text.
   - The migration also adds `session_symbols.doc_key`, which names a symbol's vector. It is NULL for a doc that takes no part, and on every row written before the migration.
   - A vector matches only vectors of the same model name, so a model switch never compares two scales.
   - The table is insert-only and never pruned, like `session_symbols`. `zentri_app` has `SELECT` and `INSERT`.
8. **Docs are embedded in the snapshot request.**
   - Embedding runs before the snapshot's transaction, because a semantic model is a network call.
   - At most 200 symbols with doc text take part per snapshot.
   - At most 32 new texts per snapshot go to a semantic model. A session's snapshots are cumulative, so the rest go with later ones.
   - The embedder gets 2 seconds. The commit hook waits 5.
9. **A failed embed loses no snapshot.** When the embedder fails or times out, the snapshot is stored. Its symbols keep their keys and match through vectors already stored. A new text takes part once a later snapshot stores its vector. The coordinator logs one warning with the session ID, the model, the number of texts, and a reason label from `intents.ErrorReason`. It never logs the text or the model's error message, which may quote it.
10. **Scores leave the coordinator, text does not.**
    - API results and the `symbol_near_duplicate` payload gain `doc_similarity`, a score rounded to three places, set when the docs reached the threshold.
    - The digest appends "(similar doc comments)" to the line.
    - `zt`'s commit hook prints `doc 0.86` beside the name similarity.
    - No payload, result, or log line carries doc text.
11. **Matching runs in SQL.**
    - The doc query joins the snapshot's keyed symbols to the symbols of other active sessions' latest snapshots. A match has the same kind, a different normalized name, and a vector of the same model.
    - It computes the cosine with pgvector, keeps pairs at or above the threshold, and reads at most 500 candidates, as the name query does.
    - A pair that both queries return is listed once, with its doc score.

## Calibration

Two labeled sets, both of fictional products:

| Set | Pairs | `near_duplicate` / `distinct` | Pairs with doc text on both sides | Unlabeled pairs |
| --- | ---: | ---: | ---: | ---: |
| Tuning, `examples/symbols/docs/pairs.jsonl` | 140 | 70 / 70 | 130 | 17,466 |
| Held-out, `examples/symbols/docs/heldout/pairs.jsonl` | 120 | 60 / 60 | 112 | 12,884 |

A separate writer wrote the held-out set from a written spec, before any doc scorer existed. It was committed before any tuning ran (`3cbb2e3`), nobody read it while tuning, and it was scored once. Both sets lean on synonyms, paraphrases, and traps whose docs mirror each other. So names alone do badly on them, and they are harder than the pairs a typical snapshot meets.

The rule is "names reach 0.63, or docs reach t". Intervals are 95% Wilson intervals. Ollama 0.40.19 served the models, and nomic-embed-text got Ollama's `clustering: ` prefix.

| Scorer | Set | t | TP | FP | FN | TN | Precision [95% CI] | Recall [95% CI] | F0.5 | Unlabeled flagged |
| --- | --- | ---: | ---: | ---: | ---: | ---: | --- | --- | ---: | --- |
| Names alone | Tuning | | 9 | 16 | 61 | 54 | 0.360 [0.202, 0.555] | 0.129 [0.069, 0.227] | 0.265 | |
| Names alone | Held-out | | 6 | 10 | 54 | 50 | 0.375 [0.185, 0.614] | 0.100 [0.047, 0.201] | 0.242 | |
| `doc-lexical-v1` | Tuning | 0.47 | 38 | 35 | 32 | 35 | 0.521 [0.408, 0.631] | 0.543 [0.427, 0.654] | 0.525 | 17 (0.10%) |
| `doc-lexical-v1` | Held-out | 0.47 | 31 | 30 | 29 | 30 | 0.508 [0.386, 0.629] | 0.517 [0.393, 0.638] | 0.510 | 33 (0.26%) |
| `ollama/embeddinggemma:300m` | Tuning | 0.73 | 40 | 29 | 30 | 41 | 0.580 [0.462, 0.689] | 0.571 [0.455, 0.681] | 0.578 | 7 (0.04%) |
| `ollama/embeddinggemma:300m` | Held-out | 0.73 | 29 | 26 | 31 | 34 | 0.527 [0.398, 0.653] | 0.483 [0.362, 0.607] | 0.518 | 1 (0.01%) |
| `ollama/nomic-embed-text:v1.5` | Tuning | 0.89 | 39 | 36 | 31 | 34 | 0.520 [0.409, 0.629] | 0.557 [0.441, 0.668] | 0.527 | 12 (0.07%) |
| `ollama/nomic-embed-text:v1.5` | Held-out | 0.89 | 29 | 30 | 31 | 30 | 0.492 [0.368, 0.616] | 0.483 [0.362, 0.607] | 0.490 | 19 (0.15%) |

Held-out errors by category, at each shipped threshold:

| Category | Pairs | Lexical errors | embeddinggemma errors | nomic-embed-text errors |
| --- | ---: | ---: | ---: | ---: |
| `copied_doc`, 11 near duplicates | 11 | 0 | 0 | 0 |
| `cross_language`, 12 near duplicates | 13 | 4 | 4 | 5 |
| `synonym`, 13 near duplicates | 14 | 11 | 11 | 10 |
| `paraphrase`, 13 near duplicates | 13 | 13 | 13 | 13 |
| `version`, all distinct | 9 | 9 | 8 | 8 |
| `antonym`, all distinct | 9 | 8 | 8 | 8 |
| `sibling`, all distinct | 11 | 7 | 4 | 9 |

`zentri-server overlap calibrate-docs` lists every tuning miss. Run the script with `ZENTRI_EMBEDDER` and its variables set to calibrate another model.

## Consequences

- Doc matching works on a default install, offline, with no setup. On the held-out doc set it lifts recall from 0.100 to 0.517 and precision from 0.375 to 0.508.
- It catches copied docs and most reimplementations in another language. It misses paraphrases: none of the 13 held-out paraphrases was caught by any scorer. It catches 2 or 3 of 13 synonym pairs.
- It flags versions, antonyms, and lifecycle siblings whose docs mirror each other, such as `encryptMedicalNote` and `decryptMedicalNote`. Two methods whose doc is the same boilerplate, such as "Processes pending items." in the tuning set, score 1.0. The 3-word minimum drops only shorter boilerplate.
- On the held-out set's unlabeled pairs the lexical scorer flagged 0.26%, above the 0.1% the tuning set held it to. Expect more stray notices than tuning predicted. nomic-embed-text flagged 0.15%, and embeddinggemma 0.01%. `symbol_near_duplicate` stays the lowest-priority session notice, and repeats fold into one notice.
- OpenAI and every other unmeasured model get the lexical scorer, so docs never go to OpenAI even when it reads prompts. Adding a model means running the script and adding a row to `SemanticDocCosine`. An environment override for the threshold is a possible follow-up.
- `symbol_doc_embeddings` grows with the distinct doc texts of each project and model, about 3 KB a row for the vector. Nothing prunes it, as nothing prunes `session_symbols`.
- After the embedder changes, symbols from earlier snapshots have no vector of the new model, and the lexical and semantic scorers read different texts. Those symbols match by name alone until a snapshot under the new model embeds the same text. A session's own next commit does that, because snapshots are cumulative.
- A semantic embedder that keeps timing out costs each snapshot up to 2 seconds, inside the hook's 5.
- Each snapshot compares at most 200 symbols against the other live sessions' keyed symbols of the same kinds, with no vector index. That cost was not measured at scale.
- The API gains the optional `doc_similarity` on `SymbolOverlap` and on the notice payload. An older `zt` ignores it.
- ADR-0006's thresholds and results are unchanged. `intents.Service` gains `Embedder()`, `EmbedWith`, and `ErrorReason`, which the doc path reuses for the timeout, the vector check, and log-safe reasons.
- The untagged and `:latest` Ollama names are assumed to be the measured tags. That was not checked against the registry.

## Alternatives considered

- **`partial_cosine` as the doc threshold, as ADR-0007 planned.** It was fit on task prompts with one model. Doc cosines sit on each model's own scale.
- **One semantic threshold for every model.** Unrelated docs score a median of 0.67 under nomic-embed-text, close to embeddinggemma's 0.73 threshold. No one number serves both.
- **Off with `hash`, as ADR-0007 planned.** Default installs would never get the signal. The lexical scorer needs no model.
- **Embedding docs in the background re-embed job.** A notice would arrive a job run late, and the commit is when the overlap matters. Stored vectors make the request path cheap after a text's first snapshot.
- **Sending docs to any configured embedder.** A model with no measured threshold would get a guess, which either floods or never fires. Keeping unmeasured models on the lexical scorer also keeps agent-written text inside the coordinator.
- **`pg_trgm` on doc text.** Character trigrams reward shared letters across a whole sentence, not shared words, and they cannot use a semantic model. Not tried.
- **An LLM judge on each candidate pair, like ADR-0006's judge.** A model call per pair does not fit the hook's 5 seconds, and a default that calls a model would not be offline.
- **Cosine in Go over loaded vectors.** Each snapshot would load every other session's vectors. pgvector computes it where the name query already runs.
- **Storing the doc text beside its vector.** `session_symbols.doc` already holds the redacted text. A hash key keeps one copy.
