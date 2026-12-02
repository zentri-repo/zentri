# Symbol doc pairs

`pairs.jsonl` is a labeled set of symbol pairs, each symbol with its doc comment, for calibrating the doc-text signal of the symbol near-duplicate notice ([ADR-0017](../../../docs/adr/0017-doc-text-near-duplicate-symbols.md)). Two symbols of one kind whose names look nothing alike can still be the same thing, and their doc comments can say so. Each pair says whether the notice should fire, and the set picks the doc cutoffs that `zentri-server overlap calibrate-docs` reports.

A separate writer wrote it on 2026-12-02 from a written spec, labeling by judgment without knowledge of how the coordinator scores a pair. It uses two fictional products. No real companies, people, or products appear.

- **Tidewell** is a water utility's billing and meter-reading platform: a Go API under `api/`, a React customer portal under `portal/src/` (TypeScript), and a Python ingest service under `ingest/` that reads meter telemetry.
- **Brindlewood** is veterinary clinic scheduling and records software: a Node API in TypeScript under `server/src/`, a React front desk app under `desk/src/`, and a Kotlin Android app for vets under `android/app/`.

[`heldout/`](heldout/) holds a frozen test set written separately, from other fictional products, and committed before any tuning. Tuning never reads it.

## Format

One JSON object per line, with keys in this order:

```json
{"id":"dt001","kind":"func","category":"paraphrase","label":"near_duplicate","a":"parseCSV","doc_a":"parseCSV reads comma-separated rows from r and returns one record per line.","b":"readCommaSeparated","doc_b":"Reads a comma-separated file and returns its rows as records.","note":"short why"}
```

- `id` runs from `dt001` to `dt140` with no gaps, in a shuffled order.
- `kind` is the kind of both symbols: `func`, `type`, or `component`. A pair never mixes kinds.
- `a` and `b` are names as a code indexer reports them. A Go method is `Receiver.Method`.
- `doc_a` and `doc_b` are the doc comments as the indexer keeps them: the first sentence of the first paragraph, comment markers stripped, on one line, at most 300 characters. Go docs start with the symbol's name. TypeScript, Python, and Kotlin docs usually start with a verb. Some are terse and some are boilerplate.
- `label` is `near_duplicate` or `distinct`.
- `category` says why the pair is in the set.
- `note` is one sentence on why the label holds. It is for people reading the set.

## Labeling rules

- `near_duplicate` means each author would want to be told, because the two most likely are the same thing or two implementations of the same behavior.
- `distinct` means a notice would be noise. The two are different things, even if they look alike or share vocabulary.
- Each pair is judged from the kind, both names, and both docs, on its merits rather than by its category's lean. Six pairs go against their category's lean.
- Pairs whose names are the same after ignoring case, separators, and camelCase boundaries are left out. The coordinator already treats those as one name.

## Counts

140 pairs: 70 `near_duplicate` and 70 `distinct`.

| Kind | Pairs | near_duplicate | distinct |
| --- | ---: | ---: | ---: |
| `func` | 97 | 48 | 49 |
| `type` | 24 | 13 | 11 |
| `component` | 19 | 9 | 10 |

| Category | Pairs | near_duplicate | distinct | What makes it hard |
| --- | ---: | ---: | ---: | --- |
| `synonym` | 16 | 16 | 0 | Different verbs or nouns in the names, docs about the same thing |
| `paraphrase` | 14 | 14 | 0 | Unrelated-looking names, docs that say the same thing in other words |
| `cross_language` | 14 | 14 | 0 | One behavior in two languages, each with its own naming and doc style |
| `copied_doc` | 12 | 12 | 0 | A second implementation whose doc was copied and lightly edited |
| `abbreviation` | 7 | 6 | 1 | Short forms in the names |
| `inflection_or_typo` | 7 | 5 | 2 | Names nearly equal; a plural can be a different query |
| `shared_stem` | 9 | 2 | 7 | A thing and a part of it, or a thing built on it |
| `version` | 11 | 1 | 10 | Deliberate versions or formats with near-identical docs |
| `sibling` | 13 | 0 | 13 | CRUD and lifecycle siblings whose docs share most words |
| `antonym` | 10 | 0 | 10 | Opposite operations with mirrored docs |
| `same_area` | 14 | 0 | 14 | The same object and vocabulary, a different operation |
| `generic_doc` | 10 | 0 | 10 | Boilerplate docs on different behaviors |
| `unrelated` | 3 | 0 | 3 | Easy negatives |
