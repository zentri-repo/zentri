# Held-out symbol pairs

This set is frozen. Never use it to choose a cutoff, tune a scorer, or pick examples. Use it only to grade a finished build, once, after the cutoff is chosen on the tuning set in [`../pairs.jsonl`](../pairs.jsonl).

A separate writer wrote it on 2026-11-28, before any cutoff was tuned. That writer never saw the tuning pairs, the coordinator's scoring code, or its design notes. Nobody read this set while tuning. Never edit it. A new or corrected set goes in a new directory.

## What a pair is

Each line of `pairs.jsonl` holds two public symbol names of one kind and the label a careful reviewer would give if one coding session added the first name and another session added the second in the same repository.

The names come from two made-up products. Each pair stays inside one product.

- **Quayside** is a freight tracking platform. It has Rails under `app/` and carrier adapters under `lib/carriers/`, with Terraform under `infra/terraform/` and a Helm chart under `deploy/charts/quayside/`. Its names are Ruby methods and classes, Rails routes, Postgres tables, and Rails migrations: shipments, containers, bookings, bills of lading, vessels, berths, customs holds, demurrage, and ETAs.
- **Lumenhall** is museum ticketing and collections software in a TypeScript monorepo. It has a Next.js site under `apps/web/`, a Node API under `apps/api/`, a React UI kit under `packages/ui/`, a Go gate service under `services/gate/` that checks tickets at the turnstiles, and a Python FastAPI data service under `services/collections/` that ingests catalog records and forecasts attendance. Its names are TS, Go, and Python functions and types, React components, Next.js, API, and FastAPI routes, Postgres tables, and Prisma migrations: exhibitions, timed-entry tickets, members, loans, artworks, docent tours, and gate scans.

No real companies, people, or products appear.

## Format

The format and labels are the ones the [tuning README](../README.md) states. They are restated here so this file stands alone.

One JSON object per line, with keys in this order:

```json
{"id":"h001","kind":"func","category":"synonym","label":"near_duplicate","a":"fetch_container_status","b":"get_container_status","note":"Fetch and get mean the same read here."}
```

- `id` runs from `h001` to `h200` with no gaps, in a seeded shuffle, so an id says nothing about the label.
- `kind` is the kind of both symbols: `func`, `type`, `component`, `route`, `table`, or `migration`. A pair never mixes kinds.
- `a` and `b` are names as a code indexer reports them. A function is `ValidateTicket` (Go), `ShipmentRepo.find_by_ref` (a method, `Receiver.Method`), `formatTimeSlot` (TS), or `parse_tracking_event` (Ruby or Python). A route is `METHOD /path` with its parameters, or a bare Next.js path such as `/api/members/[id]` when no method is known. A migration is the file's base name.
- `label` is `near_duplicate` or `distinct`.
- `category` says why the pair is in the set.
- `note` gives the reason for the label in one sentence. It is for people reading the set. Never show it to the system under test.

## Labeling rules

- `near_duplicate` means each author would want to be told, because `b` most likely names the same thing as `a` or a second implementation of the same behavior.
- `distinct` means a notice would be noise. The names are different things, even if they look alike or live in the same area.

I applied these rules while labeling.

- I judged each pair from the two names and the kind alone, as a reviewer would.
- I labeled each pair on its merits, not by its category's lean. Where a pair was close, I picked the label a careful reviewer would pick most often and said why in `note`. I left out pairs I could not decide.
- I left out pairs the coordinator already treats as one name: names that differ only in case, separators, or camelCase boundaries; routes with the same method and path that differ only in parameter names or syntax or a trailing slash, where no method equals `ANY`; and migrations that differ only in the leading version number.
- No name appears in more than one pair.

## Counts

200 pairs.

| Label | Pairs |
| --- | ---: |
| `near_duplicate` | 100 |
| `distinct` | 100 |

| Kind | Pairs | near_duplicate | distinct |
| --- | ---: | ---: | ---: |
| `func` | 80 | 38 | 42 |
| `type` | 40 | 20 | 20 |
| `route` | 30 | 16 | 14 |
| `component` | 20 | 9 | 11 |
| `table` | 20 | 13 | 7 |
| `migration` | 10 | 4 | 6 |

The first eight categories usually lean `near_duplicate` and the last seven lean `distinct`. Eleven pairs go against their category's lean, and each `note` says why.

| Category | Pairs | near_duplicate | distinct | What makes it hard |
| --- | ---: | ---: | ---: | --- |
| `inflection` | 14 | 12 | 2 | Singular and plural, tense, agent nouns; a tense change can turn an action into a query |
| `abbreviation` | 14 | 12 | 2 | Short forms such as `Cfg`, `POD`, `Evt`; some short forms mean another word |
| `affix` | 14 | 13 | 1 | A generic word added, such as `Helper`, `Impl`, `Container`, `Must` |
| `synonym` | 18 | 16 | 2 | Different verbs or nouns for the same thing; some near synonyms do different work |
| `word_order` | 11 | 10 | 1 | The same words reordered; some reorderings reverse a conversion |
| `typo` | 11 | 11 | 0 | Misspellings and variant spellings |
| `route_variant` | 13 | 13 | 0 | The same endpoint with a different version prefix, plural, nesting, or wording |
| `table_variant` | 10 | 10 | 0 | The same table with a different plural, schema prefix, word order, or extra word |
| `sibling` | 14 | 1 | 13 | CRUD and lifecycle siblings on one resource |
| `antonym` | 12 | 1 | 11 | Opposite operations or events |
| `shared_stem` | 17 | 1 | 16 | A long shared prefix naming a different object |
| `version` | 12 | 0 | 12 | Deliberate versions, formats, or variants |
| `short_name` | 10 | 0 | 10 | Short names one or two letters apart |
| `same_area` | 17 | 0 | 17 | Same module and vocabulary, different operation |
| `unrelated` | 13 | 0 | 13 | Easy negatives |
