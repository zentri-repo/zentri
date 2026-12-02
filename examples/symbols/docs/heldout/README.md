# Held-out symbol doc pairs

This set is frozen. Never use it to choose a cutoff, tune a scorer, or pick examples. Use it only to grade a finished build, once, after the doc cutoffs are chosen on the tuning set in [`../pairs.jsonl`](../pairs.jsonl).

A separate writer wrote it on 2026-12-02, before any doc cutoff was tuned and before the doc scorer existed. That writer worked from a written spec alone. It never saw the tuning pairs, the coordinator's code, or its design notes, and was told not to guess at any scoring method. It was committed before any tuning ran, and nobody read it while tuning. Never edit it. A new or corrected set goes in a new directory.

## What a pair is

Each line of `pairs.jsonl` holds two public symbols of one kind, each with its doc comment, and the label a careful reviewer would give if one coding session added the first symbol and another session added the second in the same repository.

The symbols come from two made-up products. Each pair stays inside one product.

- **Marrowgate** is public library lending software. It has a Django backend under `backend/` (Python), a React web catalog under `web/src/` (TypeScript), and a Go service under `services/selfcheck/` that runs the self-checkout kiosks: patrons, library cards, holds, loans, renewals, fines, branches, interlibrary transfers, catalog records, ISBNs, and barcodes.
- **Saltgrass** is a farm cooperative's produce ordering and delivery routing platform. It has a Go API under `api/`, a React storefront under `web/` (TypeScript), and a SwiftUI driver app under `ios/Saltgrass/` (Swift): growers, harvest lots, crates, orders, standing orders, delivery routes, stops, cold-chain readings, and invoices to restaurants.

No real companies, people, or products appear.

## Format

One JSON object per line, with keys in this order:

```json
{"id":"x001","kind":"func","category":"paraphrase","label":"near_duplicate","a":"parseCSV","doc_a":"parseCSV reads comma-separated rows from r and returns one record per line.","b":"readCommaSeparated","doc_b":"Reads a comma-separated file and returns its rows as records.","note":"Both parse CSV input into records under unrelated names."}
```

That line is the spec's example, not a line of this set.

- `id` runs from `dh001` to `dh120` with no gaps, in a shuffled order, so an id says nothing about the label.
- `kind` is the kind of both symbols: `func`, `type`, or `component`. A pair never mixes kinds.
- `a` and `b` are names as a code indexer reports them. A Go method is `Receiver.Method`.
- `doc_a` and `doc_b` are the doc comments as the indexer keeps them: the first sentence of the first paragraph, comment markers stripped, on one line, at most 300 characters. Go docs start with the symbol's name, and TypeScript, Python, and Swift docs usually start with a verb. Some docs are terse and some are boilerplate, as in real code.
- `label` is `near_duplicate` or `distinct`.
- `category` says why the pair is in the set.
- `note` gives the reason for the label in one sentence. It is for people reading the set. Never show it to the system under test.

## Labeling rules

- `near_duplicate` means each author would want to be told, because the two most likely are the same thing or two implementations of the same behavior.
- `distinct` means a notice would be noise. The two are different things, even if they look alike or share vocabulary.
- The writer judged each pair from the kind, both names, and both docs, as a reviewer would, and labeled each pair on its merits, not by its category's lean.
- Pairs whose names are the same after ignoring case, separators, and camelCase boundaries are left out. The coordinator already treats those as one name.

## Counts

120 pairs.

| Label | Pairs |
| --- | ---: |
| `near_duplicate` | 60 |
| `distinct` | 60 |

| Kind | Pairs | near_duplicate | distinct |
| --- | ---: | ---: | ---: |
| `func` | 82 | 40 | 42 |
| `type` | 22 | 12 | 10 |
| `component` | 16 | 8 | 8 |

| Category | Pairs | near_duplicate | distinct |
| --- | ---: | ---: | ---: |
| `synonym` | 14 | 13 | 1 |
| `paraphrase` | 13 | 13 | 0 |
| `copied_doc` | 11 | 11 | 0 |
| `cross_language` | 13 | 12 | 1 |
| `abbreviation` | 6 | 5 | 1 |
| `inflection_or_typo` | 6 | 5 | 1 |
| `sibling` | 11 | 0 | 11 |
| `antonym` | 9 | 0 | 9 |
| `version` | 9 | 0 | 9 |
| `same_area` | 10 | 0 | 10 |
| `shared_stem` | 6 | 0 | 6 |
| `generic_doc` | 9 | 1 | 8 |
| `unrelated` | 3 | 0 | 3 |
