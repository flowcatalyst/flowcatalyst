# Metering and usage statements (N4): platform specification

Status: **written 2026-12-04, before the code; amended as built (section 11 lists the choices).** The platform's half of the framework contract
`flowcatalyst-framework/docs/contracts/metering.md` (approved 2026-12-04; its section 12 lists
what the platform must provide, its section 13 the rulings). Everything here is new. File paths
are this repository's unless they name the framework. "Build status" (at the end) says what is
built.

The owner's rule decides the split: a count that every replica of every service must share, the
quotas an operator sets per client and the statement of what a client used are the platform's.
What is counted, and when, is the application's: it declares meters in code and records usage in
the use case that caused it, as a `USAGE` row of its outbox. The platform stops at the usage
statement: no prices, no currency, no invoices (ruling 1).

Mail (`docs/contracts/mail.md` in the framework, section 7) is the first platform consumer of the
counters: its limits per hour, day and month count on them. Mail is not built; section 8 is the
seam it will use.

## 1. Overview

| Contract item (section 12) | Platform piece | Section |
|---|---|---|
| 1. `USAGE` row, `POST /api/usage/batch` | outbox item type, ingest endpoint, permission, role grant | 3 |
| 2. Meters as a synced category | `usage_meters`, `POST /api/applications/{appCode}/meters/sync` | 2 |
| 3. Ledger and counters | `usage_entries`, `usage_counters` (both partitioned), the recorder | 4, 8 |
| 4. Quotas and the check | `usage_quotas`, operator API and console, `POST /api/usage/check` | 5 |
| 5. Statements | `usage_periods`, `usage_statements`, `usage_statement_lines`, `usage_adjustments`, the close job, the event, JSON and CSV reads, console | 6, 7 |

Package layout: `internal/platform/meter` (the meter aggregate and its sync, the shape of
`internal/platform/eventtype`), `internal/platform/usage` (ledger, counters, quotas, adjustments,
statements; `usage/operations` one file per operation; `usage/api` the HTTP layer), the console
pages under `internal/ui/pages/usage_*.go`.

## 2. Meters (contract section 2)

Table `usage_meters`: `id` (`mtr_` TSID), `code` (unique), `application_id`, `application_code`,
`subdomain`, `aggregate`, `meter_name` (the fourth segment), `name`, `description`, `unit`,
`retired`, `created_at`, `updated_at`. Not partitioned: one row per declared meter.

`POST /api/applications/{appCode}/meters/sync` (operation `syncMeters`, tag `sdk-sync`).

- Permission `platform:application-service:meters:sync`, held by `platform:application-service`
  (seed, and migration 141 for existing deployments). The handler resolves `{appCode}` (404 when
  unknown) and confines an application-scoped caller to its own applications (`requireAppAccess`,
  as every sync).
- Body `{"meters":[{"code","name","description","unit"}]}`. Response: the shared sync result
  `{applicationCode, created, updated, deleted, syncedCodes}`; `deleted` counts meters retired by
  this sync.
- Rules, each refusing the whole sync with `400` and nothing written: `code` is four segments
  `[a-z][a-z0-9-]*` with the event-type grammar, at most 255 characters, and its first segment is
  `{appCode}` (`METER_CODE_INVALID`, `METER_NOT_OWNED`); a code given twice (`METER_DUPLICATE`);
  `unit` matches `[a-z][a-z0-9-]{0,31}` (`METER_UNIT_INVALID`); `name` 1 to 100 characters,
  `description` at most 1000 (`METER_INVALID`).
- **A unit never changes.** A listed meter whose stored unit differs refuses the sync with `409`
  `METER_UNIT_CHANGED`, naming the meter; nothing is written. A new unit is a new meter.
- **The payload is the set.** A meter of the application that is not listed is marked `retired`;
  it is never deleted, because entries, counters, quotas and closed statements name it. A retired
  meter that is listed again is restored. Entries for a retired meter are still accepted (rows
  written before the meter left the code are still in outboxes).
- One `usecaseop.SaveAll` plan: the changed meters and the rollup event
  `platform:usage:meters:synced` (`applicationCode`, `created`, `updated`, `retired`,
  `syncedCodes`).

Operator read: `GET /api/usage/meters?applicationCode=` (`platform:admin:usage:view`, anchor).

## 3. Recording: the `USAGE` row and `POST /api/usage/batch` (contract sections 3 and 4)

### 3.1 The outbox item type

`USAGE` joins `internal/common.OutboxItemType` with the API path `/api/usage/batch`. The
platform's outbox processor (`internal/outbox`, run by `fc-server` and `fcdev outbox`) is the only
drainer in this repository: the TypeScript, Laravel, Java, Rust and Python SDKs write rows but
deliver none (the Rust crate's `OutboxItemType` maps paths, but the crate has no drainer). A
processor older than this change posts a `USAGE` row to the bare platform URL and fails it, so
**the processor ships before any application writes a `USAGE` row**: the framework must not turn
recording on against a platform release without this change.

The processor needs nothing else: the `429` hold (Retry-After, no attempt spent) applies to any
row type since the push gateway. `USAGE` rows are written without a message group by default
(order does not matter to a sum) and without a `pg_notify` (a delay of one poll interval is
harmless for a counter).

Go SDK (`pkg/fcsdk/outbox`): `TypeUsage`, `Usage` with `NewUsage(meter, quantity, occurredAt)`
and `WithID`, `WithClientCode`, `WithCorrelationID`, `WithReference`; `UsagePayload` and
`UsageRow`; `WriteUsage` on `outboxpgx.Sink` and `outboxsql.Writer`. The writer refuses what the
platform would refuse terminally (a malformed meter code, a quantity outside 1 to 10^12, a missing
client, a reference over 200 characters). Pinned vectors: `pkg/fcsdk/outbox/testdata/conformance/outbox-usage.json`
(the framework copies them).

### 3.2 The item

`{"items":[...]}`, at most 1000 items, each the row's payload unchanged; members in this order,
`reference` only when set:

| Member | Rule (refusal `INVALID_ITEM` unless stated) |
|---|---|
| `id` | 1 to 64 characters `[0-9A-Za-z_-]`; the entry's id |
| `meter` | A four-segment code; first segment the caller's application (`METER_NOT_OWNED`), then a synced meter (`METER_NOT_FOUND`) |
| `quantity` | A JSON integer from 1 to 1,000,000,000,000 (a fraction, zero, a negative or a larger number is refused) |
| `occurredAt` | RFC 3339; see 3.4 for the range |
| `clientCode` | The client's identifier (a `clt_` id is accepted too); `CLIENT_NOT_FOUND` when none; `CLIENT_FORBIDDEN` when the caller does not reach it or the meter's application does not serve it |
| `correlationId` | 1 to 100 characters |
| `reference` | Optional, at most 200 characters |

"The application serves the client" is an enabled `app_client_configs` row for the meter's
application and the client. The check runs for every caller, anchors included.

### 3.3 The answer

Positional, one result per item, in the shape the outbox processor reads:
`{"results":[{"id","status","code","error"}]}`. The processor maps `status`; `code` is the
contract's result code; `error` starts with the code so that the row's stored message names it.

| Contract result | `status` | `code` |
|---|---|---|
| Accepted | `SUCCESS` | `ACCEPTED` |
| Duplicate: the id was seen, nothing added | `SUCCESS` | `DUPLICATE` |
| `METER_NOT_FOUND`, `CLIENT_NOT_FOUND`, `INVALID_ITEM` | `BAD_REQUEST` | the code |
| `METER_NOT_OWNED`, `CLIENT_FORBIDDEN` | `FORBIDDEN` | the code |

`BAD_REQUEST` and `FORBIDDEN` are terminal for the processor: the row is kept, not retried. A
refusal is a bug in the application, never a business outcome. A whole-batch failure (a database
error) is a `500` and the processor retries. The endpoint does not answer `429` in this version;
the processor already honours one, so overload protection can be added without an SDK change.

### 3.4 Counted once, and when (contract section 6)

- The entry's key is `(application_id, id, occurred_at)`: the primary key of the ledger. A row the
  outbox delivers twice carries the same id and the same `occurredAt`, so the second insert does
  nothing and the item answers `DUPLICATE`. Two items of one request with one key: the first is
  accepted, the second is a duplicate. `occurred_at` is kept to the microsecond (a `timestamptz`):
  an `occurredAt` with nanoseconds is stored, matched and counted at its microsecond, so two
  instants that differ only below it are one key.
- **Windows.** An entry counts in the UTC hour, day and calendar month its `occurredAt` falls in,
  not those of its arrival.
- **Late.** The open period is the current month, and the previous month until its statement
  closes (three days after the month by default, section 6). An `occurredAt` more than five minutes
  ahead of the platform's clock, or before the start of the open period, is counted in the windows
  of the arrival instead and the entry is marked `LATE` (`counted_at` is the arrival). So a closed
  statement never changes.
- **Range.** An `occurredAt` older than the ledger's retention (section 4.3) or more than 31 days
  ahead is refused (`INVALID_ITEM`): no partition holds it, and both are a broken clock, not usage.
- Recording never fails because of a quota (contract section 3).

## 4. The ledger and the counters (contract section 6)

### 4.1 `usage_entries`: the ledger

Append-only: nothing updates or deletes a row (partitions are dropped by retention, 4.3).
Columns: `application_id`, `id`, `occurred_at`, `counted_at`, `late`, `client_id`, `meter_id`,
`quantity` (bigint), `correlation_id`, `reference`, `recorded_at`, `recorded_by` (the principal
that delivered it). Primary key `(application_id, id, occurred_at)`. `PARTITION BY RANGE
(occurred_at)`, monthly partitions `usage_entries_YYYY_MM`. Indexes on `(client_id, counted_at)`
for an operator's look at a client's entries.

### 4.2 `usage_counters`

Per client, meter (which names the application and subdomain) and window: `client_id`,
`meter_id`, `application_id`, `window_kind` (`HOUR`, `DAY`, `MONTH`), `window_start`, `quantity`,
`entries`, `late_quantity`, `late_entries`. Primary key `(client_id, meter_id, window_kind,
window_start)`. `PARTITION BY RANGE (window_start)`, monthly (every window of an entry starts in
one month).

An accepted batch adds to the counters in the transaction that writes its entries: the entries of
the request are summed per counter key first, then each key is upserted once, in key order (no
deadlock between two requests). A check reads three rows.

### 4.3 Partitions and retention

Both tables follow `internal/stream/partition_manager.go`: monthly partitions named
`<parent>_YYYY_MM`, created ahead and dropped whole when their range ends before the cutoff. They
join `PartitionedTables` with a retention of their own, **`FC_USAGE_RETENTION_DAYS`, default 400**
(at least 62), chosen so that:

- a statement can be checked entry by entry for thirteen months after its period (a year-on-year
  comparison and the dispute window of an annual contract);
- the open periods' partitions always exist (the floor of 62 days).

Statements, their lines and adjustments are not dropped: they are the record a billing system
reads, and they are small (a row per client per month, a line per meter). The partition manager
also creates the **past** partitions of the usage tables back to the retention cutoff (a fresh
install accepts a late row of the previous month); the migration creates the previous, current and
next three months so ingest works before the first pass.

The ledger needs no dedup table: the occurrence instant is in the key and in the partition key, so
the duplicate check is the primary key itself.

### 4.4 The close lock and closed periods

The ingest transaction takes `pg_advisory_xact_lock_shared` on one constant key and then reads the
latest closed period (`usage_periods`); the close job (section 6) inserts a period into
`usage_periods` holding the exclusive lock. So when the job holds it, every ingest that might still
count into the closing month has committed, and every later one reads the period closed and marks
an entry of it `LATE` (counted at its arrival), whatever its own clock says. An adjustment's write
takes the same shared lock and refuses (`409 PERIOD_CLOSED`) when the period it lands on closed
between the decision and the write.

## 5. Quotas and the check (contract section 5)

### 5.1 Quotas

Table `usage_quotas`: `id` (`uqt_`), `client_id`, `meter_id`, `per_hour`, `per_day`, `per_month`
(each a nullable bigint, 1 to 10^15, at least one set), `created_at`, `updated_at`, `updated_by`;
unique `(client_id, meter_id)`. Quotas are the operator's data: no application endpoint writes
them, and setting or removing one is a person's act (a service account is refused whatever role
it holds).

- `GET /api/usage/meters?application=` (`platform:admin:usage:view`, anchor): the synced meters.
- `GET /api/usage/quotas?clientId=&meter=` (`platform:admin:usage:view`, anchor).
- `PUT /api/usage/quotas` `{clientId, meter, perHour, perDay, perMonth}` sets the quota of a client
  and meter (at least one window; replaces the row). `platform:admin:usage:manage`, anchor. Event
  `platform:usage:quota:set`, audited.
- `DELETE /api/usage/quotas/{id}`: event `platform:usage:quota:removed`, audited.
- Console: **Usage > Quotas** (list by client, set, remove).

### 5.2 `POST /api/usage/check`

Permission `platform:application-service:usage:check`, held by `platform:application-service`.
Body `{"meter","quantity","clientCode"}`. The caller's confinement is the ingest's: the meter's
application is one the caller is bound to (`403 METER_NOT_OWNED`), the meter exists
(`404 METER_NOT_FOUND`), the client exists (`404 CLIENT_NOT_FOUND`), the caller reaches it and the
meter's application serves it (`403 CLIENT_FORBIDDEN`); `quantity` 1 to 10^12 (`400
INVALID_CHECK`).

Answer `200`:

```json
{"outcome":"ALLOWED","meter":"orders:fulfilment:shipment:dispatched","quantity":1,
 "remaining":259,"window":"MONTH","windowEndsAt":"2027-01-01T00:00:00Z"}
{"outcome":"EXCEEDED","meter":"...","quantity":1,
 "quota":1000,"used":1000,"window":"MONTH","windowEndsAt":"2027-01-01T00:00:00Z"}
```

- For each window with a quota, `used` is the counter of the current UTC window. A window is
  exceeded when `used + quantity > quota`.
- **Exceeded:** the exceeded window that ends last (waiting until then lets the request through
  every window), with its quota, used and end. The framework turns it into `429 QUOTA_EXCEEDED`
  with `Retry-After` to `windowEndsAt`.
- **Allowed:** with a quota, `remaining` (`quota - used - quantity`) in the tightest window, with
  that window and its end; without a quota, only `outcome`.
- *Unavailable* is the caller's (a timeout, a `5xx`, no answer): the platform never answers it.
- The check reads the counters as they are; it is not a reservation.

## 6. Statements (contract section 7)

A statement is what one client used in one calendar month (UTC): per application, subdomain and
meter, the total quantity, the unit, the number of entries, the late quantity and entries, and the
adjustments apart.

- **Open.** While a period is open (its month, then `FC_USAGE_STATEMENT_GRACE_DAYS`, default 3)
  its statement is computed when read, from the month counters and the period's adjustments, with
  `status: OPEN`.
- **Close job.** A leader-gated loop on the stream processor's election
  (`FC_USAGE_CLOSE_INTERVAL`, default 10 minutes). Each pass first closes every period from the
  oldest the ledger holds to the latest whose close instant (`first of the next month + grace`)
  has passed: it inserts the period into `usage_periods` holding the close lock exclusively (4.4).
  Then, for every closed period not yet `complete`, per client with month counters or adjustments
  in it and no statement, in one transaction: the statement row (`ust_`, unique `(client_id,
  period)`), its lines copied from the counters and adjustments, and the event. When every client
  of the period is written the period is marked `complete`. A client with no usage and no
  adjustment gets no statement.
- **Closing.** Between the period's close and its statement's write, a read computes the lines
  (they no longer change) with `status: CLOSING`.
- **Event** `platform:usage:statement:closed`: `statementId`, `clientId`, `clientIdentifier`,
  `period` (`YYYY-MM`), `closedAt`, `lines` (the count). Platform-scoped, like every platform event;
  a billing system subscribes to it and reads the statement.
- **Closed never changes.** Late entries and later adjustments land on the open period's statement,
  marked.

Tables (not partitioned, kept; a period is the `timestamptz` of its month's first instant in UTC):
`usage_periods` (`period`, `closed_at`, `complete`), `usage_statements` (`id`, `client_id`,
`period`, `closed_at`; only closed statements are stored), `usage_statement_lines`
(`statement_id`, `meter_id`, `application_id`, `application_code`, `subdomain`, `meter_code`,
`meter_name`, `unit`, `quantity`, `entries`, `late_quantity`, `late_entries`,
`adjustment_quantity`, `adjustments`).

### 6.1 Reads

| Route | Who |
|---|---|
| `GET /api/usage/statements?clientId=&period=` | the closed statements; operators and billing (`platform:admin:usage:view`, anchor) |
| `GET /api/usage/statements/{clientId}/{period}` (JSON) | operators and billing; and an application's service account (`platform:application-service:usage:view`) for a client its application serves, **with only its own applications' lines** |
| `GET /api/usage/statements/{clientId}/{period}/csv` | the same callers and confinement; `text/csv` |

`{clientId}` is the client's id or identifier; `{period}` is `YYYY-MM`. A period that has not
started, or a closed one in which the client had nothing, is `404 STATEMENT_NOT_FOUND`; an open
month with nothing yet is `200` with no lines. The answer: `id` (closed only), `clientId`,
`clientIdentifier`, `period`, `status` (`OPEN`, `CLOSING`, `CLOSED`), `closedAt`, `lines` (per
meter: `applicationCode`, `subdomain`, `meter`, `meterName`, `unit`, `quantity`, `entries`,
`lateQuantity`, `lateEntries`, `adjustmentQuantity`, `adjustments`).

An application's read is refused (`403`) unless the service account is bound to applications
(not all-applications), reaches the client, and at least one of its applications serves the
client (an enabled enablement); the lines are those of its applications that serve the client.

The CSV columns: `period,status,client_id,application_code,subdomain,meter,unit,quantity,entries,late_quantity,late_entries,adjustment_quantity,adjustments`.

### 6.2 Adjustments

A correction is a new record, never an edit (contract section 6, ruling 8). Table
`usage_adjustments`: `id` (`uad_`), `client_id`, `meter_id`, `application_id`, `quantity`
(non-zero bigint, at most 10^12 either way), `reason` (1 to 500 characters), `period` (the
statement it lands on), `for_period` (the period it corrects, optional), `created_at`,
`created_by`. Append-only.

- `POST /api/usage/adjustments` `{clientId, meter, quantity, reason, forPeriod}`:
  `platform:admin:usage:adjust`, anchor, a person. Lands on the open statement of `forPeriod`
  when that is still open, else on the current month's. Event `platform:usage:adjustment:recorded`
  (`adjustmentId`, `clientId`, `meterCode`, `quantity`, `period`, `forPeriod`; the reason stays in
  the record), audited.
- `GET /api/usage/adjustments?clientId=&period=` (`platform:admin:usage:view`).
- Adjustments change statements, not counters: a quota check does not see them.

### 6.3 Console

**Usage > Statements**: pick a client and a month; the lines, open, closing or closed, the CSV
download, the month's adjustments and the form to record one. Without a client: the month's
closed statements. **Usage > Quotas**: list (by client), set, remove.

## 7. Permissions and role seeds

| Permission | Held by | Gate |
|---|---|---|
| `platform:messaging:batch:usage-write` | `platform:application-service` | `POST /api/usage/batch` |
| `platform:application-service:meters:sync` | `platform:application-service` | meters sync |
| `platform:application-service:usage:check` | `platform:application-service` | the check |
| `platform:application-service:usage:view` | `platform:application-service` | statements of the clients its application serves, its own lines only |
| `platform:admin:usage:view` | super-admin (listed, so the catalogue has it); a custom role for a billing system's service account | operator and billing reads |
| `platform:admin:usage:manage` | super-admin (listed) | quotas |
| `platform:admin:usage:adjust` | super-admin (listed) | adjustments |

Operator routes also require anchor scope (an operator act is never open to a service account
below anchor, and the application-service role holds none of the `platform:admin:usage:*`
permissions). Existing deployments get the application-service grants from migration 141 (the
seeder never rewrites an existing role).

## 8. The platform's own features

`usage.Ledger.Record(ctx, tx, now, entries)` is the one way an entry is written: ingest uses it,
and a platform feature calls it in its own transaction with meters under the `platform`
application (`platform:{subdomain}:{aggregate}:{meter}`, seeded in code, not synced).
`usage.Ledger.Current` reads the hour, day and month counters of a client and meter. Mail's limits (mail contract section 7, item 6) will read the counters of its
own meters; nothing else of mail exists yet, so no platform meter is declared in this version.

## 9. Security

1. A record's and a check's client is checked three ways: it exists, the caller reaches it, and
   the meter's application serves it.
2. An application-scoped caller records and checks only on its own applications' meters; the
   check is on the meter's first segment before the meter is looked up, so a caller cannot learn
   whether another application's meter exists.
3. The quantity is bounded (1 to 10^12; adjustments the same either way).
4. A statement read by an application shows only its own applications' lines: another
   application's usage for the same client never crosses.
5. Quotas, adjustments and operator reads are anchor-only and hold permissions the
   application-service role does not.
6. A quota is never a permission: the check grants nothing.

## 10. Configuration

| Variable | Default | Meaning |
|---|---|---|
| `FC_USAGE_RETENTION_DAYS` | `400` | Ledger and counter partitions are dropped when their month ends before now minus this (at least 62) |
| `FC_USAGE_STATEMENT_GRACE_DAYS` | `3` | Days after a month before its statement closes (0 to 27) |
| `FC_USAGE_CLOSE_INTERVAL` | `10m` | How often the close job looks for a period to close |

## 11. Decisions, confirmed by the owner

The owner confirmed all nineteen on 2026-12-04, as built.

1. **Result shape.** The contract's `ACCEPTED`/`DUPLICATE`/refusal codes travel in a `code`
   member beside the outbox processor's `status` (`SUCCESS`, `BAD_REQUEST`, `FORBIDDEN`), as the
   push ingest does, so the existing processor maps them without change.
2. **Dedup key** `(application, id, occurredAt)`: an id is unique per application, not
   platform-wide, and a writer that reuses an id with another instant has written two entries.
3. **Out-of-range instants are refused** (`INVALID_ITEM`): older than the retention or more than
   31 days ahead. The contract counts every late instant as `LATE`; these two are broken clocks,
   and no partition holds them.
4. **Sync retires, never deletes.** An unlisted meter is `retired`, still accepted on ingest, and
   restored when listed again. There is no `removeUnlisted` flag.
5. **A unit change refuses the whole sync** (`409 METER_UNIT_CHANGED`), not only that item.
6. **No `429` from ingest** in this version.
7. **The exceeded window reported** is the one that ends last.
8. **Adjustments do not change counters**, so quotas never see them; they change statements only.
9. **A statement exists only for a client with usage or an adjustment** in its period.
10. **Retention** 400 days for the ledger and counters; statements and adjustments kept.
11. **`clientCode` accepts the identifier or the `clt_` id**, as the framework's `Context` may hold
    either form.
12. **No platform meter yet.** Mail will declare the first ones when it is built.
13. **The close job** runs on the stream processor's leader (the partition manager's election).
14. **Quotas and adjustments are a person's acts.** Anchor scope and the permission are not
    enough: a service account is refused even with a custom role that grants
    `platform:admin:usage:manage` or `:adjust`. A billing system's service account may be given
    `platform:admin:usage:view` (a custom role) to read every statement.
15. **An application's statement read** needs a service account bound to applications; an
    all-applications account is refused on that path (it would read every application's lines).
16. **`CLOSING`**: the status of a statement whose period is closed and not yet written.
17. **A closed period is a row** (`usage_periods`), read under the close lock by ingest and
    adjustments, so closing does not depend on the clocks of the API processes.
18. **The adjustment event carries no reason** (free text an operator typed); the API and the
    console show it.
19. **Partition bounds** follow the partition manager's convention (date strings, read in the
    database session's time zone, UTC on the platform's databases); counter windows are UTC
    instants.

## Build status

Built on the branch `platform/metering` (all five items of contract section 12):

1. The `USAGE` outbox item type and `POST /api/usage/batch`: built (`internal/common/outbox.go`,
   `internal/platform/usage/api/ingest.go`); the Go SDK's builder and both writers (`pkg/fcsdk`).
2. Meters as a synced category: built (`POST /api/applications/{appCode}/meters/sync`,
   `internal/platform/meter`).
3. The ledger and the counters: built (`internal/platform/usage/ledger.go`, migration 142); both
   tables join the partition manager.
4. Quotas, the operator's pages and the check: built (`/api/usage/quotas`, `/api/usage/check`,
   Usage > Quotas).
5. Statements: built (the close job `usageops.Closer` on the stream leader, the event, the JSON and
   CSV reads, adjustments, Usage > Statements).

Not built: a `USAGE` builder in the other SDKs (TypeScript, Java, Python, Rust, Laravel). They
write outbox rows only; none drains an outbox, so none needs upgrading first. The drainer is this
repository's outbox processor: an older one posts an unknown type to the bare platform URL and
fails the row, so it must be deployed before an application writes a `USAGE` row. No platform
meter is declared (mail will be the first); there is no `fcdev` command for meters or statements.
