# PostgreSQL data dictionary

The embedded [migration files](../internal/database/migrations) are the complete executable schema definition, including every column, default, check, foreign key, index, trigger and grant. This dictionary explains their ownership and invariants. UUIDs identify resources; household-owned records carry `household_id` and attribution. Mutable domain records use optimistic versions; immutable journals and identity links follow their explicit contracts. Audit uses a generated sequence plus a public event UUID.

Current development schema checkpoint: Core25, Shopping6, Pantry10, Recipes4, Expenses4 and Mealplan7; other foundation schemas retain their independent histories. The manifest contains66migration files, and readiness classifies77audit policies/48optional-domain tables. The verified [shared editor](finance-workspace.md) introduced Expenses3 integrity and Core24 minimal operation proofs. Core25/Expenses4 now add a shared-only identity foundation;[current root verification](financial-visibility-verification.md) remains separate from selected financial access, which is unavailable. The numbered sections below retain the migration history that introduced each invariant. [Meal participants](planning-participants.md) and [read-only suggestions](planning-suggestions.md) extend that history.

## Core schema

| Tables | Purpose and key constraints |
|---|---|
| `households` | Singleton installation, locale/timezone/EUR settings and module revision |
| `users` | Case-insensitive generated username key, bcrypt hash, forced-change/status/auth-version fields |
| `memberships` | Unique household/user, role enum, composite household/id uniqueness |
| `user_preferences` | Household/user primary key, theme and explicit offline preference |
| `module_installations` | Compiled stable ID, unique schema name and first/last build inventory |
| `module_states` | Household/module primary key, lifecycle state, data generation, state version/settings/actor |
| `units` | Dimension, label and exact base factor; seeded piece/g/kg/ml/l/kWh/m³/km |
| `sessions` | Unique 32-byte token hash, auth version, idle/absolute expiry, revocation, bounded UA and IP prefix |
| `auth_challenges` | Hashed single-use challenge, purpose/payload/attempts/expiry |
| `rate_limit_buckets` | Scope/HMAC subject/window primary key, durable counts and expiry index |
| `totp_credentials` | One encrypted factor per user, key ID, accepted counter and enrollment state |
| `recovery_codes` | Unique hashed code with single-use consumption time |
| `audit_log` | Runtime append-only events, actor kind/ID, database role, resource key/label, action/outcome/request ID, exact masked field diffs and limited metadata |
| `audit_policies` | Owner-only explicit table/key/safe-column/label/ignored-column policy; unknown columns are masked |
| `jobs` | Unique dedupe key, versioned payload, attempts/availability/state, lease token/expiry and terminal diagnostics |
| `outbox_events` | Versioned module-generation event written with domain transaction; unique dedupe key |
| `event_deliveries` | Event/consumer primary key for idempotent local delivery |
| `idempotency_records` | Household/user/operation/key primary key, request hash, response, source and destination generations and 30-day retention |
| `expense_edit_operations` | Permanent minimal shared editor acceptance: actor/key uniqueness across generations/actions, request hash, Expenses generation, save/post, source UUID and result version; no optional-schema FK, form or amount. App SELECT/INSERT only; deferred same-transaction effect and exact readiness guards |
| `financial_policies` | Generation-bound entry identity, explicit database-enforced household-only mode, nullable responsibility, server revision/actor/time and retirement. Unique household/module/generation/type/source; no optional-schema FK. App SELECT/INSERT/UPDATE only; immutable identity, current scope and deferred source/completeness guards |
| `financial_subjects` | Entry/line identity inheriting its same-household Core policy. Composite policy FK, unique household/module/generation/type/source, immutable binding and retained retirement; source liveness/parent checks commit with domain writes |
| `resource_links` | Explicit cross-module source/target/relation, household-scoped uniqueness |
| `module_purge_requests` | Requester, expected generation, verified backup reference, confirmation/expiry/terminal status |
| `attachments` | Authorized resource pointer, generation, unique opaque storage key, MIME/size/SHA-256 and state |
| `attachment_derivatives` | Unique attachment/variant, private key, dimensions/MIME/size/hash |
| `file_deletions` | Durable storage-key tombstones, household/attachment and earliest cleanup time |
| `capture_jobs` | Source file, target schema/version, provider, bounded untrusted source text, proposals/review/result/expiry |
| `reminders` | Resource/generation, recipient, timezone/schedule, kind/state and unique delivery key |
| `notifications` | Per-user title/target, read/dismiss times and unique delivery key |
| `alert_states` | Household/module/resource/kind primary key, active flag and low-stock episode counter |
| `push_subscriptions` | Reserved encrypted integration data; external push is not active |
| `search_documents` | Resource/generation projection, German generated tsvector, GIN full-text and trigram title indexes |
| `import_batches` | Entity/generation, preview counts, validation/confirmation state and actor |
| `import_rows` | Batch/row primary key, values/errors, state and resulting UUID |
| `backup_runs` | Schema manifest, encrypted repository/snapshot references, outcome and independent restore verification time |

Core migration1 creates the foundation; migration2 adds bounded capture source text, durable file tombstones and runtime backup-verification restrictions; migration3 adds trusted `pg_trgm` and low-stock episode state; migration4 binds action receipts to destination generations; migration5 adds generic protected field-level audit history. The runner installs triggers after all module schemas exist. Readiness rejects missing/disabled triggers and unclassified persistent tables. The current versioned checksum manifest in deploy/migration-checksums.json is verified by scripts/check-migrations.cjs; pull-request CI also rejects edits/deletions of existing migration files. See [audit-trail.md](audit-trail.md) for the schema and extension contract.

## Module schemas

| Schema / tables | Fields and invariants |
|---|---|
| `shopping.lists` | Name, description, stable sort order and archive timestamp |
| `shopping.items` | List FK, name, positive optional quantity/unit, group/note/order, paired checked timestamp/actor |
| `shopping.item_events` | Item/action/actor/time history; list deletion cleans shared projections |
| `fuel.fuel_types` | Seeded diesel/petrol/LPG/CNG labels and compatible l/kg units; retained during purge |
| `fuel.vehicles` | Name/registration/fuel/notes/archive |
| `fuel.odometer_series` | Vehicle FK, start/end dates, nonnegative initial reading and change reason; composite vehicle/series scope |
| `fuel.fillups` | Vehicle+series FK, date/fuel, nonnegative odometer, positive quantity/cost/unit price, full/missing flags, station/notes |
| `recipes.recipes` | Title/summary, positive base servings, nonnegative preparation/cooking times, source/notes/archive |
| `recipes.ingredients` | Recipe FK with cascade, section/position/name, positive optional quantity/unit and preparation notes |
| `recipes.steps` | Recipe FK with cascade, position, nonempty instruction and positive optional timer |
| `recipes.tags`, `recipe_tags` | Unique household tag names and household/recipe/tag association key |
| `pantry.products` | Name/unit, optional minimum, integer-quantity flag, barcode/notes/archive |
| `pantry.locations` | Unique household/name and sort order |
| `pantry.lots` | Product/location FKs, received/best-before/use-by/opened dates and label; identities freeze with movement history |
| `pantry.stock_movements` | Nonzero exact delta, reason/correlation, unique reversed-movement reference; runtime UPDATE/DELETE revoked |
| `expenses.categories` | Unique household name, sort order/archive |
| `expenses.entries` | Date/payee/description, signed nonzero bigint cents, expense/refund/reversal kind, payer, draft/posted state, reversal/replacement references |
| `expenses.entry_lines` | Entry/category composite FKs, signed nonzero cents, note/order; parent cannot change |
| `chores.task_templates` | Title/description, assignee, optional repeat interval, timezone and active state |
| `chores.task_occurrences` | Template/assignee FKs, unique template/occurrence key, due time and paired completion state/actor/time |
| `meters.meters` | Logical meter name, unit/location/archive |
| `meters.devices` | Logical meter FK, serial, installation/removal, initial reading and optional rollover limit |
| `meters.readings` | Device FK, unique measured timestamp, nonnegative exact value, actual/estimated kind and note |
| `documents.documents` | Title/category/issuer, validity/warranty dates, reminder days and notes |
| `mealplan.plans` | Name and bounded start/end dates |
| `mealplan.meals` | Plan FK, planned date/slot/title, positive servings and notes; recipes linked through core |

Quantities use `numeric(18,6)`; currency uses integer cents, never floating-point storage. Domain boundaries reject excess precision, incompatible units and out-of-range dates/values. The application locks history parents before validating concurrent inserts/updates. Vehicle consumption reports reset at odometer and fuel changes. Meter consumption comes from the Energy workspace's interval projection, which treats device boundaries and documented rollovers as described in `docs/meters-module-contract.md`; the former aggregated meter report is retired.

## Financial trigger behavior

`expenses.protect_posted` blocks mutation/deletion of a posted entry and mutation of its allocations. Every allocation write locks its household-bound parent with NOWAIT; the generic Go child path uses the same fail-fast lock. Reparenting and identity changes are prohibited. Expenses3 increments the parent version after every runtime child insert/update/delete, preserves owner restore versions, and allows draft cascade after parent deletion. Its household upgrade barrier drains prior writers; the ordered editor index supports the101-row completeness sentinel. `expenses.editing_ready()` checks exact trigger behavior/identity, individual privileges, composite parent FK and ordered index definition. Deferred constraint triggers require posted allocation totals to equal the entry exactly, and reversal amounts to negate their original. Owner maintenance is separately privileged; the HTTP runtime never receives those credentials.

`core.reject_mutation` protects audit history and stock movements. It is an invoker function with no `SECURITY DEFINER`; PUBLIC execution grants are removed. Runtime DML privileges additionally prevent direct UPDATE/DELETE of immutable tables. Runtime has no schema CREATE/ALTER/TRUNCATE permission.

## Schema lifecycle and recovery

The migration runner owns a dedicated advisory-lock connection, applies Core through version 26, the accepted module histories with Recipes held at version 4 and Fuel held at version 5, then Core 27, Recipes 5 and Fuel 6. Fuel 6 advances the vehicle overview and command-authorization Core predicates to the reviewed Core 27 successor. It preserves the accepted column, constraint, index and function fingerprints, replacing only the changed authorization function hash in module readiness. Shopping 8, Fuel 5 and Pantry 12 require the exact Core 26 audit predecessor; the staged order works for fresh and populated upgrades without rewriting old SQL. It rejects dirty/incompatible histories and embeds every SQL file. Readiness derives each expected version from the embedded migrations. Fresh installation, no-op repeated migration and migration of the existing local installation were exercised. A complete populated prior-release upgrade/rollback acceptance rehearsal is still open in docs/implementation.md. Down files intentionally fail for destructive changes; recovery uses a verified backup or forward migration.

Foreign keys use composite household ownership where resources can reference each other. Module schemas do not depend directly on other domain schemas. Module purge therefore truncates its own allowlisted tables, cleans shared projections/links/jobs, and increments generation without deleting the migration namespace.

```mermaid
erDiagram
    households ||--o{ memberships : contains
    users ||--o{ memberships : holds
    users ||--o{ sessions : authenticates
    households ||--o{ module_states : configures
    households ||--o{ attachments : owns
    attachments ||--o{ attachment_derivatives : produces
    attachments ||--o{ capture_jobs : supplies
    households ||--o{ jobs : schedules
    outbox_events ||--o{ event_deliveries : delivers
    import_batches ||--o{ import_rows : validates
    entries ||--o{ entry_lines : allocates
    lots ||--o{ stock_movements : tracks
```

## Reviewed purchase completion

Shopping4 adds `shopping.checkouts`, an immutable durable record per household/list. It stores a 32-byte request hash, an item count from 1 to 500, a bounded JSON purchase snapshot (at most 4 MiB), the authenticated creator and creation time. The composite list foreign key preserves household ownership. Runtime SELECT/INSERT privileges plus `core.reject_mutation` prevent history rewriting; a unique household/list key prevents duplicate completion even after generic idempotency records expire. Core10 registers its audit policy, bringing readiness to 50 policies.

The snapshot contains source positions and dated price provenance, explicit purchase/skip decisions, actual quantities and prices, authorized receipt identity, stock destination metadata and exact comparison totals. Stock identities are historical values plus core links, with no foreign key between optional shopping/pantry schemas. Pantry purge can remove current stock while the original purchase remains readable. All runtime checkout effects share one transaction; the destination balance projection is updated by the existing journal trigger.
## Recipe workspace and immutable versions

Recipes2 adds `recipes.recipes.content_version bigint` and nullable `source_version_id`, referencing `recipes.versions` within the same household. Versions contain UUID identity, household, source recipe UUID, positive revision, transaction ID/start timestamp, bounded complete JSON snapshot, nullable actor and creation timestamp. Unique constraints cover household/recipe/revision, household/recipe/transaction ID/start time and household/UUID. The recipe cursor index orders revisions descending. Runtime has SELECT only; owner-trigger insertion and immutable UPDATE/DELETE guards protect historical values.

Deferred parent capture plus child/tag parent-touch triggers produce a final transaction snapshot for every supported write path. Numeric quantities are stored as JSON strings. Runtime bundle reads have a fixed query shape, stable ordering and explicit 500/500/100 collection limits. The migration baselines current data behind the household barrier and rejects oversized existing recipes transactionally. See [recipe-workspace.md](recipe-workspace.md) for locks, provenance, device drafts, purge and restoration semantics.

## Cooking sessions (recipes3/core12)

`recipes.cooking_sessions` stores immutable household/user/source-version identity, positive exact servings, current step, selected ingredient UUIDs, active/completed/abandoned state and monotonic version. The source FK targets the immutable recipe version, so deleting a live recipe does not erase an existing session. Sessions are private and absent from generic CRUD, search and reference projections. Per-user creation locks enforce at most ten active sessions; parent row locks serialize changes.

`recipes.cooking_timers` stores a session FK, name, duration from 1 to 86400 seconds, optimistic version and running/paused/done state. Its state check requires either a UTC deadline, positive remaining milliseconds or neither. Twenty stored timers are allowed per session. Session-first row locks precede authoritative clock_timestamp reads; direct inverted timer writers fail immediately through a NOWAIT parent guard. The supported API advances both timer and session versions.

`recipes.cooking_records` stores immutable, household-readable actual servings, nullable rating, notes, household-local date and the exact source/owner/session association. A unique household/session key remains after generic request receipts expire. Runtime SELECT/INSERT plus immutable triggers protect completed history. Completion replay compares normalized values and cannot create a second result. Core12 adds three redacted audit policies, bringing readiness to 54 policies and audit domain coverage to 35 tables. Private quantities, checklist content, timer names and cooking notes are not included in audit payloads.

## Meal planning workspace (mealplan2/core13)

Plans gain `is_template`, nullable `copy_source_plan`, `copy_key` and a 32-byte `copy_request_hash`. Copy provenance must be entirely absent or complete and is immutable. A unique household/creator/source-plan/key tuple preserves once-only week copies after short-lived receipts expire. Source-plan UUID is historical provenance without a restrictive foreign key.

Meals gain explicit `kind` and `status` checks. `mealplan.components` has household/meal foreign keys, deferred unique positions 0–9, exact positive numeric(18,6) portions, nullable preparation/cooking minutes, immutable recipe/version UUIDs, positive source generation/revision, JSON source snapshot, copy time, creator and monotonic version. Snapshots require recipe/ingredients/steps, a matching source recipe UUID and at most 1 MiB. No optional recipe-schema foreign key is introduced.

Narrow guards lock parent rows with NOWAIT, advance parent versions, prohibit silent moves of cooked/cancelled meals, protect plan date bounds and enforce ten components/2 MiB per meal. A deferred final-state constraint enforces at most 42 meals in each seven-day window while allowing atomic swaps between full windows. Migration preserves larger legacy windows and marks live-linked meals as unreviewed recipe drafts without inventing historical snapshots. Date/slot and component-position indexes support bounded reads; lock preselection is bounded separately from metadata reads.

Core13 adds a redacted component audit policy and safe meal kind/status/date/version fields. Readiness now requires 55 policies and domain coverage includes 36 tables. Human plan names, meal titles, notes and recipe contents remain outside audit payloads. See [mealplan-workspace.md](mealplan-workspace.md) for source authorization, replay and shopping boundaries.

## Pantry daily operations (pantry3/core14)

`pantry.packs` belongs to one household/product and stores a bounded label, positive numeric(18,6) quantity, compatible unit, disabled state, creator and optimistic version. The same-product parent is immutable. Parent serialization enforces 50 definitions per product and exact conversion into the product base unit. `pantry.barcodes` stores 1–64 printable ASCII characters, unique per household, optionally bound to a pack of the same product; a parent guard enforces 100 aliases per product. Legacy product barcode values are preserved read-only; migration copies only unambiguous valid trimmed identifiers.

Lots gain nullable after_open_days (0–3660), explicit user/manufacturer source and a bounded source note. Null means unknown and requires empty provenance. An expression index supports household/date/id priority; use-by, opening hint and best-before remain separate source fields. Identity/version guards serialize metadata changes and prevent product/location reparenting after journal history. Product base-unit changes are prohibited after packs or movements, and integer-only products cannot reinterpret a fractional journal.

`pantry.stock_operations` is an immutable durable consume/undo identity with a same-household lot/movement FK, actor, UUID request key, 32-byte hash and bounded JSON result (64KiB maximum). Unique household/actor/key and household/movement constraints survive generic receipt pruning. Runtime SELECT/INSERT only, invoker relationship guard and immutable trigger protect the record. A movement guard serializes on the lot and validates integer amounts plus exact same-lot reversal identity/quantity. Consumption takes parent locks before a fresh statement reads stock/count; projection values from the lock-acquiring statement are not trusted.

Core14 adds the three audit policies and safe opening-provenance columns, bringing readiness to 58 policies/39 domain tables and 37 embedded migration hashes. Readiness verifies the six new guard identities/types, safe search paths, immutable operation trigger and individual required/forbidden runtime grants. No foreign key is introduced between optional domain schemas.

## Ingredient identity and read-only stock comparison (recipes4/core15)

`recipes.ingredient_catalog` stores UUID identity, household FK, display name (1–200 characters), generated normalized key with C collation, archived boolean, notes (20,000-character maximum), creator/timestamps and monotonic version. Household/name-key uniqueness applies Unicode NFC, collapsed whitespace and lowercase through the immutable, parallel-safe `recipes.ingredient_key(text)` function. Diacritics and punctuation remain significant. `recipes.ingredient_aliases` adds immutable same-household catalogue parent, display name/key, creator/timestamps and version; alias keys are household-unique and parent serialization limits each catalogue to 50 aliases. A canonical name may match another entry's alias; search returns explicit alternatives.

`recipes.ingredients.catalog_id` is nullable with a same-household catalogue FK and restrictive deletion. `catalog_label` captures the selected active catalogue's name, remains unchanged on unrelated edits and is empty when unassigned. Existing live rows start unassigned, while old version JSON remains byte-for-byte unchanged. Complete new recipe versions retain catalogue UUID and captured label. Omitted selection fields from older clients preserve existing row selections; an explicit empty/null value clears them.

`core.ingredient_product_bindings` stores UUID identity, household FK, source catalogue UUID/positive Recipes generation, nullable product UUID/positive Pantry generation, creator/changed-by user FKs, timestamps and monotonic version. Target UUID and generation are either both absent or both present. Household/source-generation/catalogue uniqueness and a partial household/product index support bounded reads and exact deletion cleanup. Optional schema identities deliberately have no cross-schema FK. Clearing a binding retains a versioned tombstone; deleting a product clears only bindings for that exact deleted UUID. Source deletion removes its binding; either module purge removes the core contract in the authorized purge transaction.

Invoker guards use a fixed pg_catalog search path, protected function execution and explicit individual grants. `recipes.catalog_ready()` validates trigger identities/types, runtime CRUD privileges and forbidden TRUNCATE/TRIGGER privileges. Core readiness requires 61 audit policies/41 domain tables and 39 migration hashes. Audit data includes identities, generations and versions, excluding names, aliases and private recipe content.

The read-only comparison uses a repeatable-read transaction: selected immutable recipe version (latest when unspecified), current module generations, explicit current product bindings and full stock across active locations. Input is capped at 500 ingredients; only required source fields cross the database boundary. Exact rational scaling and compatible dimension conversion precede aggregation by product, then stock is subtracted once. Unknown quantities or incompatible units suppress that product's claimed complete shortage. Physical stock and positive-lot counts use all matching lots; only the separately labelled FEFO preview is limited to three. This contract does not reserve or book stock.

## Meal participants and portion invariants (mealplan7/core23)

`mealplan.participants` has UUID `id`, household FK, `meal_id`, `membership_id`, creator user FK and creation timestamp. Unique(household,id) and Unique(household,meal,membership) preserve identities; composite same-household meal and membership FKs prevent cross-household references. Meal deletion cascades its roster; membership deletion is restrictive. The household/membership index supports reverse checks. These immutable identity links have no optimistic version; the parent meal carries the version. The runtime role receives only SELECT/INSERT/DELETE.

Meals gain `servings_mode`(manual/participants, default manual) and `guest_count`(0..100, default0). Components gain `servings_mode`(independent/meal, default independent). A meal has at most100members, and participant-derived portions equal member count plus guests with a positive total. Explicitly linked component quantities equal the meal quantity at transaction end. Ordered parent/activity locks and narrowly scoped deferred final-state guards enforce this without recursive synchronization. Existing rows preserve their exact quantities/default modes; retained inactive members are not silently removed. Core23 classifies aggregate audit fields while redacting person identities. Readiness validates exact guards, expressions, keys and grants; see [the contract and executed evidence](planning-participants-verification.md).

## Read-only alternatives (MP11/MP12)

Suggestions introduce no table, migration or persisted ranking. One current-authorized RR snapshot reads immutable Recipe versions, current Core mappings/reservation contracts and eligible Pantry lot balances. Twenty sources/500ingredients/16MiB/5000lots and allocation dependencies bound the evaluated scope. Exact demand is grouped before free stock subtraction. Every eligible lot influences evaluation, while date presentation exposes at most50reasons with an explicit full count. Signed cursors validate current module generations/activation, query, portions and household calendar in that same transaction. See [the reader contract](planning-suggestions.md); implementation evidence remains separate from this schema description.

## Shared-only financial identity foundation (EX19 staging)

Core25 owns financial policy/subject identities; Expenses4 backfills from each household's actual Expenses generation and installs automatic INSERT/DELETE bindings before row audit. Missing historical generation aborts the binding migration. Backfill retains unknown responsibility and changes no domain amount, date, payer, content version or posting state; oversized legacy child sets are preserved completely.

The runtime role cannot delete identities. Immutable scope/binding, fixed-search-path Invoker guards, current actor/module validation and deferred final source/parent/liveness/completeness checks reject forged or premature retirement. Policy SHARE NOWAIT and source KEY SHARE NOWAIT avoid indefinite opposite-order waits. Exact readiness checks functions, trigger kinds/deferral/conditions, individual privileges, unique identity, composite policy FK and the household-only CHECK. Actual purge retires old-generation identities under the existing household barrier; restore preserves them through the Owner maintenance contract.

These tables do not implement selected authorization. The database deliberately permits only household access until centralized predicates, all direct/indirect consumers and the maintenance cutover are complete. Account/grant policies remain a later EX19/EX06 extension. See[the contract](financial-visibility-contract.md) and[actual evidence](financial-visibility-verification.md).

## Backup operations (core42)

`core.backup_settings` holds one schedule row per household: local start time and interval, local and offsite retention, the offsite switch and interval, and the restore-test interval and target. The web role may insert and update only those columns (column grants) with an optimistic `version`; the owner backup service writes `service_seen_at`, `service_version`, the nonsecret `local_label`/`offsite_label` and the rotating `offsite_check_cursor`. A missing row means the Core41 defaults (daily 03:00, 7/4/12, weekly local restore test).

`core.backup_jobs` records requested and scheduled backup work (`backup`, `verify`, `restore`, `offsite_test`, `discard_previous`) with target, snapshot, state (`requested` → `running`/`preparing` → `awaiting_drain` → `swapping` → `complete`/`failed`/`cancelled`), public phase and result codes, requester, requesting session and typed confirmation. CHECK constraints bind kinds to targets and snapshots, require a confirmation for restores and tie `finished_at` to terminal states; a unique partial index allows one active restore and one pending request per kind and target. Column grants let the web role insert only request columns; the invoker trigger `core.backup_jobs_guard` additionally refuses web-role inserts that are not plain unclaimed requests with a requester (and a session for a restore) and every web-role update except cancelling an unclaimed request. `core.acknowledge_backup_drain(job)` is the only `SECURITY DEFINER` path for the web role: it sets `app_drained_at` for a restore awaiting the pause. Both tables are operational state like `core.jobs` and are classified as such by `core.audit_ready()`; requests, cancellations, schedule changes and completed or failed restores are semantic audit events (`backup_requested`, `backup_cancelled`, `backup_settings_changed`, `restore_completed`, `restore_failed`).

`core.backup_runs` gains `repository_kind` (`local`/`offsite`), `job_id`, `data_added` and `total_bytes`; its audit policy and safe columns are unchanged. Core42 freezes the replaced Core41 definitions in `core.backup_operations_predecessor_catalog()` for upgrade fixtures, re-pins `pantry.prepared_capture_ready()` and `pantry.notification_observations_ready()` to the new `core.audit_ready()` body hash, and advances the Fuel authority and overview pins to Core42.

## Account security policy (core43)

`core.security_policies` holds one row per household: whether administrators (and, only together with them, editors) need a second factor, the grace period (0, 7, 14 or 30 days), when enforcement started and an optimistic `version`. `core.known_devices` keeps per account a 32-byte keyed hash of a coarse browser/system label with first and last use; it is pruned after 400 days. Both are operational state, classified as such by `core.audit_ready()`; policy changes are the semantic audit action `security_policy_changed`. The security event guard accepts the new kind `security_sign_in_new_device`; `core.security_events_ready()` is re-pinned to it. Core43 freezes the replaced Core42 definitions in `core.security_policy_predecessor_catalog()` and advances the audit, Pantry and Fuel pins as Core42 did.

## Export audit events (core44)

Core44 adds the semantic audit actions `household_exported` (resource type `core.households`) and `audit_exported` (`core.audit_log`) to `core.record_audit_event`. Both carry no details; the actor, time and request ID identify the download. The web process records the event in its own transaction before it sends any byte, so a failed audit write refuses the export. The audit export records its event after the hash chain is final, so it never contains its own download. Core44 adds `local_label` and `offsite_label` to `core.backup_jobs` (written by the backup service when work starts, so health and schedules count only the configured repository), and `core.sessions.second_factor` (boolean, default false): whether the session's sign-in verified a second factor (password plus TOTP or a recovery code, or a passkey), or a later confirmation did. Existing sessions of accounts whose TOTP was active when the session began are set to true; every other existing session counts as password-only until confirmed again. The column is not part of the session audit policy. Core44 freezes the replaced Core43 definitions in `core.export_audit_predecessor_catalog()` and advances the Fuel version pins to 44; no audit policy changes.
