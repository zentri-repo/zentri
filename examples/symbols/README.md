# Symbol near-duplicate pairs

`pairs.jsonl` is a labeled set of symbol-name pairs for calibrating the symbol near-duplicate notice in ADR-0007, section 10. When two parallel sessions add public symbols that look like the same thing under different names, the coordinator tells both authors so they can talk before both merge. Each pair says whether that notice should fire for two names, and the set is used to measure the notice and set its cutoff.

The data is synthetic and was labeled by judgment, without knowledge of how the coordinator scores a pair. It uses two fictional products. Ledgerly is an invoicing app with a Go API under `api/`, a React frontend under `web/src/`, and migrations under `db/migrations/`. Kettlebook is a fitness-studio class booking app with Django under `backend/apps/`, SwiftUI under `ios/Kettlebook/`, and Kotlin under `android/app/`. No real companies, people, or products appear.

[`heldout/`](heldout/) holds a frozen test set written separately, from other fictional products. Tuning never reads it.

[`docs/`](docs/README.md) holds pairs of symbols with their doc comments, which calibrate the doc-text signal of the same notice ([ADR-0017](../../docs/adr/0017-doc-text-near-duplicate-symbols.md)).

## Format

One JSON object per line, with keys in this order:

```json
{"id":"s001","kind":"func","category":"inflection","label":"near_duplicate","a":"ParseInvoiceLine","b":"parseInvoiceLines","note":"short why"}
```

- `id` runs from `s001` to `s240` with no gaps.
- `kind` is the kind of both symbols. A pair never mixes kinds.
  - `func`: a function or method, such as `ParseInvoice` (Go), `CurrencyConverter.Convert` (a Go method, written `Receiver.Method`), `parseInvoice` (TypeScript, Swift, Kotlin), or `parse_invoice` (Python).
  - `type`: a class, interface, type alias, enum, or struct, such as `InvoiceDTO` or `WaitlistEntry`.
  - `component`: an exported, capitalized React component, such as `InvoiceList`.
  - `route`: an HTTP route with its method, such as `GET /v1/invoices/:id` (Go) or `POST /api/bookings/<int:booking_id>/cancel/` (Django).
  - `table`: a database table, such as `invoice_items`, `billing.tax_rates`, or the Django default `bookings_classbooking`.
  - `migration`: a migration file's base name, such as `00052_add_due_date_to_invoices` (Ledgerly) or `0014_member_add_emergency_contact` (Kettlebook).
- `a` and `b` are the two names as a code indexer reports them. They can come from different languages, since two sessions can work in different parts of a repository.
- `label` is `near_duplicate` or `distinct`.
- `category` says why the pair is in the set. See the categories below.
- `note` is one sentence on why the label holds.

## Labeling rules

A pair is `near_duplicate` when, if one session added `a` and another added `b` in the same repository, each author would want to be told, because `b` most likely names the same thing as `a` or a second implementation of the same behavior. A pair is `distinct` when a notice would be noise: the two names are different things, even if they look alike or live in the same area.

Each pair is judged as a reviewer who sees only the two names and the kind. When a pair is a coin flip, it carries the label a careful reviewer would pick most often, and its `note` says why. Pairs that could not be decided were left out.

Some pairs are left out because the coordinator already treats both names as one name, so they are not near duplicates:

- names that differ only in letter case, separators (`_`, `-`, `.`, `/`, space), or camelCase boundaries, such as `ParseInvoice`, `parse_invoice`, and `Parse.Invoice`;
- routes with the same method and path that differ only in parameter names or syntax, or a trailing slash, such as `GET /users/:id`, `GET /users/{userId}`, and `GET /users/<int:id>/`, where a route with no method equals one with method `ANY`;
- migrations that differ only in the leading version number, such as `00005_add_invoice_items` and `00012_add_invoice_items`.

Eight categories usually lean `near_duplicate`. Each pair is still labeled on its merits.

- `inflection`: singular and plural, tense, or agent nouns, such as `RefundPayment` and `RefundPayments`.
- `abbreviation`: a short form of a word, such as `LoadConfig` and `LoadCfg`.
- `word_order`: the same words in another order, such as `InvoiceFindByNumber` and `FindInvoiceByNumber`.
- `affix`: one name adds a generic word, such as `PaymentGateway` and `PaymentGatewayImpl`.
- `typo`: a misspelling, such as `ReconcileStatement` and `ReconcileStatment`.
- `synonym`: different words for the same action or thing, such as `FetchCustomer` and `LoadCustomer`.
- `route_variant`: the same endpoint written differently beyond parameter names, such as `GET /api/bookings/` and `GET /api/v1/bookings/`.
- `table_variant`: the same table under another name, such as `credit_note_lines` and `credit_note_line_items`.

Seven categories usually lean `distinct`. They are the traps.

- `sibling`: CRUD or lifecycle siblings, such as `CreateCustomer` and `DeleteCustomer`.
- `antonym`: opposite operations, such as `EncryptBankAccount` and `DecryptBankAccount`.
- `shared_stem`: a long shared prefix naming a different object, such as `CustomerTable` and `CustomerTableRow`.
- `version`: deliberate versions or variants, such as `SignWebhookV1` and `SignWebhookV2`, or `ExportLedgerCSV` and `ExportLedgerXLSX`.
- `short_name`: short names one or two letters apart, such as `ParseID` and `ParseIP`.
- `same_area`: the same module and vocabulary but a different operation, such as `ValidateInvoice` and `SendInvoice`.
- `unrelated`: nothing in common.

The set aims for an even split of labels and for about 40% `func`, 20% `type`, 10% `component`, 15% `route`, 10% `table`, and 5% `migration` pairs. Every category appears, and none is more than 15% of the set. Names vary in language style, length, and domain, and no name is reused across many pairs.

## Counts

240 pairs.

| Label | Pairs |
| --- | ---: |
| `near_duplicate` | 120 |
| `distinct` | 120 |

| Kind | `near_duplicate` | `distinct` | Pairs |
| --- | ---: | ---: | ---: |
| `func` | 47 | 49 | 96 |
| `type` | 23 | 25 | 48 |
| `component` | 12 | 12 | 24 |
| `route` | 17 | 19 | 36 |
| `table` | 15 | 9 | 24 |
| `migration` | 6 | 6 | 12 |

| Category | `near_duplicate` | `distinct` | Pairs |
| --- | ---: | ---: | ---: |
| `inflection` | 15 | 1 | 16 |
| `abbreviation` | 16 | 0 | 16 |
| `word_order` | 14 | 0 | 14 |
| `affix` | 14 | 2 | 16 |
| `typo` | 12 | 0 | 12 |
| `synonym` | 19 | 1 | 20 |
| `route_variant` | 14 | 0 | 14 |
| `table_variant` | 11 | 1 | 12 |
| `sibling` | 1 | 17 | 18 |
| `antonym` | 0 | 14 | 14 |
| `shared_stem` | 2 | 18 | 20 |
| `version` | 2 | 14 | 16 |
| `short_name` | 0 | 14 | 14 |
| `same_area` | 0 | 22 | 22 |
| `unrelated` | 0 | 16 | 16 |

Ten pairs are labeled against their category's lean, so the category alone never decides the label:

- `distinct` in a category that leans `near_duplicate`: `s005` (`retryWebhook`, `retriedWebhooks`), `s054` (`InvoiceService`, `InvoiceServiceMock`), `s060` (`MemberCard`, `MemberCardSkeleton`), `s078` (`ArchiveInvoice`, `DeleteInvoice`), and `s113` (`payments`, `payments_archive`).
- `near_duplicate` in a category that leans `distinct`: `s124` (`SaveBooking`, `UpdateBooking`), `s153` (`ParseRemittance`, `ParseRemittancePayload`), `s166` (`GET /api/classes/<int:class_id>/`, `GET /api/classes/<int:class_id>/details/`), `s175` (`ComputeTaxV2`, `ComputeTaxNew`), and `s187` (`InvoiceEditorV2`, `InvoiceEditorNew`).

Tables lean `near_duplicate` (15 of 24) because 12 of them are `table_variant` pairs.
