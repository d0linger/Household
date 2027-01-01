# Pantry daily workflows

Next approved expansion slice: PA02/PA03/PA06/PA07/PA08/PA09/PA18. This is a working contract, not implementation or acceptance evidence. It extends the existing pantry workspace in Household's established Operate design. The planning slice must finish its independent acceptance before this slice is checkpointed.

## Purpose and screens

Keep exact stock and the immutable movement journal as the authority. Product rows retain their full-selection totals and separately loaded lots. Add a labelled consumption-priority view, an explainable lot suggestion and a reviewed quick-consume form directly beside the selected lot. Product detail gains packaging and barcode management. Lot detail gains optional, sourced guidance for use after opening. All controls remain keyboard-accessible on mobile and desktop; no camera permission is needed for manual barcode entry or a hardware scanner.

The consumption review shows product, named location/lot, amount/unit, current stock and resulting stock. It offers an exact own amount, half of the reviewed stock, or a configured number of packs. A pack is an explicit exact quantity in a compatible unit; it never means the entire current lot. Half/pack results that violate integer quantities or the supported decimal precision require correction rather than rounding. Review survives validation failures. An unknown network outcome retains the exact body and request key and freezes further writes until explicitly recovered.

The priority list also books directly in the row, decided by the owner on 2026-12-31: all of the stock, half of it or an own amount, with one press and without the review, and with an undo in the same row that asks nothing. This is limited to lots that are not past any of their dates; for the others, and for packs, the reviewed form stays the way. DESIGN.md "Direct consumption" is the binding description.

## Stock concurrency and undo

Use the household/session/module barrier, operation-key serialization and lot-first locking. A journal insertion does not currently advance `lots.version`: compare the reviewed metadata version, projection movement count and exact remaining stock after the lot lock. Treat a missing projection as zero stock/count, never as an implicit positive balance. A concurrent booking returns the named current balance and preserves the intended quantity; continuing requires a new explicit review, or in the priority row a new press on the amounts of the current balance. Do not blindly rebase a half-stock or pack operation.

Consumption and its durable operation identity, audit/projections and outbox effects must commit together. A matching operation key must recover the original movement after a lost response and receipt expiry; a changed payload under that key conflicts. Bounded snapshots/metadata cannot contain raw credentials or unbounded human content.

Undo appends exactly one compensating movement. Reuse the immutable journal's `reverses_movement_id` uniqueness, but validate original household, lot and the exact opposite amount as well. Existing generic reversal and transfer paths must remain compatible with this contract. No UPDATE/DELETE of journal history is introduced. A repeated undo returns or identifies the existing compensation; it must not create stock twice.

## Packs and barcode identity

Packs belong to pantry products within the same household. Store label, positive exact amount/unit, active state and optimistic version; convert only through supported dimension-compatible exact unit rules. Product base units cannot change after stock history exists. A changed pack definition must not reinterpret an earlier stock movement or a pending consumption review.

Allow multiple exact barcode strings on a product and optionally its pack. Preserve leading zeroes. The household-wide identity must resolve to one product/pack; conflicting assignments produce a named review error. Enforce bounded input and describe supported GTIN/custom-code validation explicitly. Manual scanner input uses local lookup; no external catalogue lookup is enabled implicitly.

Existing `products.barcode` values must be preserved during upgrade, including duplicates or malformed legacy entries. Backfill only unambiguous supported identities; expose remaining legacy conflicts for explicit correction. Every existing generic write/import/search path must either maintain the new identity contract or reject the unsupported edit clearly. Optional shopping/recipe integrations continue through core contracts, never a foreign key into another optional schema.

## Dates, opening guidance and FEFO

Preserve separate best-before, use-by and opened dates. An optional after-opening duration must carry its source (user/manufacturer plus a bounded source note). Unknown remains unknown. A derived opened-date hint must be visibly labelled as a hint and must not silently replace a recorded use-by date. Date arithmetic uses household-local calendar days, including DST boundaries. No automatic consumption or disposal follows a date.

Consumption priority and FEFO suggestions show the effective date, its type and the reason for the ordering. They consider positive current stock only, keep unknown dates distinct and use stable tie-breakers. Cap/paginate candidates without presenting an incomplete selection as a whole-stock total. A suggestion is a proposal: the user can select another authorized lot and review exact remaining quantities. Archived or incompatible products/locations and later stock changes must be handled explicitly. Reservations and recipe-product bindings are still separate open expansion work; do not claim those deductions here.

## Acceptance

Use unit tests for exact pack/half arithmetic, unsupported dimensions, integer/precision boundaries, barcode normalization/checks and date ordering. Real PostgreSQL tests must cover populated upgrades with conflicting legacy barcodes, concurrent stock operations, stale projection counts, rollback, once-only retry/undo after receipt pruning, cross-household denial, generic-path compatibility, privileges and audit redaction. Browser checks must cover practical consume/undo, a named concurrent balance change, uncertain-response recovery, pack/barcode edits, explanatory date ordering and mobile keyboard/error states. Preserve populated backup/restore and run the affected unit, integration, race, security and accessibility checks before marking any item verified.

## Direction contract

THESIS: Put a named lot and its exact stock immediately beside a reviewable consumption decision. Date priority explains the proposed order; it never substitutes a hidden stock mutation for the user's choice. In the priority row that choice is the press on an exact amount: it books at once and stays reversible there.

OWN-WORLD: Extend Household's established Operate surface, system sans, green accent, quiet separators, labelled native inputs and 44px controls. Preserve DESIGN.md and existing light/dark tokens. This is an ordinary extension, with no new visual world or generated imagery.

STORY: Find an earlier-dated lot or look up a local barcode, inspect source/date/stock, select an exact amount, review before/after, then book. A conflict retains the selection. A lost response freezes further writes while the same operation is recovered. For a lot that is not past a date the list is enough: open the row, press the amount, take it back there if it was wrong.

FIRST VIEWPORT: Area navigation, page title and status precede the selected product/lot, exact balance and opening source. The amount form and its explicit review follow in the same bounded column. Priority uses readable separated rows; smaller screens stack actions and inputs.

FORM: Extend the incumbent pantry task flow with a lot-specific review and a separately filtered priority list. No new composition lottery or seed is introduced for this extension. Existing screenshots and DESIGN.md are the visual authority.

FINISH: unreviewed and undocumented is unfinished; this build ends with the finish review, the verdict, DESIGN.md, and every shipping raster carrying its provenance

## Implemented workflow boundaries

- Pack definitions: at most 50 per product; compatible exact base quantity with six decimal places. Barcode aliases: at most 100 per product; 1–64 printable ASCII characters, surrounding whitespace trimmed, case and leading zeroes preserved. These are local identifiers; no GTIN check digit certification is claimed.
- The priority list returns at most 50 lots per page with a signed cursor tied to household, member, generation, filters, timezone and current calendar day. Positive active stock only; unknown dates follow known dates. Product-specific filtering is the manual FEFO suggestion.
- Consumption reviews load one bounded consistent statement: lot, packs, barcodes and the latest 20 operation summaries. Full journal history remains separately reachable. The server locks parents first, then reads the current projection in a new READ COMMITTED statement before comparing metadata versions, stock and movement count.
- Direct consumption in the priority row uses the same endpoint, body and receipts as the reviewed form (`mode` `amount` or `half`, never `pack`) and adds `direct: true`; the journal notes it as "Geprüfter Schnellverbrauch" as well. The next booking or undo in the row continues from the answer's `stock_after` and `movement_count`; a booking changes no version. The server compares both under the lot lock, so two presses on the same shown stock can never both be booked. For `direct` the server also checks the dates under that lock: a lot whose use-by, opening hint or best-before date lies before the household's day at that moment is refused with 409, the current lot and that day (`current.today`). The reviewed form sends no `direct` and stays open to such a lot, and its requests keep the hash that stored receipts have. The page checks the dates only for what it shows; it takes the server's time from the `Date` header of any answer and falls back to the device's clock without one. The row keeps the undo of its last booking only. An earlier one is taken back on the consumption page while it is among the lot's latest 20 operations. An open outcome is kept by the page alone, as on the reviewed form: once the page is closed, the lot's operations and journal tell what was saved.
- `GET /api/v1/pantry/lots/{lot}/consume?request_key=…` names a request whose outcome is open. The answer then brings its stored `receipt`, read in one statement with the lot, or `null` when none is stored for that key, that lot and the asking member. While the server is still working on that request, the answer waits for it. A request that reaches the server only after the answer is not found. It cannot add to a booking made after the answer, because both name the same movement count and only one of them fits. The answer also names the `member` and the `household` whose receipts were searched, and the module `generation`. That there is no such lot is an answer as well, with `lot` and `receipt` as `null`; it stays a 404 without a key, for an invalid identifier of the lot and while the pantry is switched off. The row asks this way after a refused repeat and settles the booking by this one answer, because anything may change between two. The answer has to name the member and the household the page was made for: another member's session finds no such receipt, and another household not even the lot. A key that is no identifier is refused with 422.
- Uncertain-response recovery retains the exact request/key in the current page and warns before navigation. It is not a persistent offline booking queue. Stored operation receipts are durable; their immediate-after stock is explicitly historical.
- Opening durations may be zero, remain null when unknown, and must name their source. They do not replace use-by dates. Existing generic administration handles pack/barcode edits; local lookup does not request a camera or external catalogue.
