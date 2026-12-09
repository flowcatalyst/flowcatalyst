# Client lifecycle: what the platform provides to an application

Status: **specification, written before the code (2026-12-04).** Items 1 to 5 are built, and D9 and D11 are
closed (section 4.5). Section 9 says what is built and what is not; section 9.2 lists the choices the build made.

The framework's contract `docs/contracts/tenant-lifecycle.md` (framework repository, approved 2026-12-03,
plan item N5) gives an application a registry of the clients it serves, a gate, hooks and an offboarding
that ends in a purge. Its section 18 lists what the platform must provide first. This document is the
platform's half: the endpoints, tables, permissions, events and console pages, and the choices the
contract left to the platform.

The owner's rule for what the platform takes: only what is genuinely shared or needs central control.
Which clients exist, whether one is suspended, which applications serve it and the date by which it must
be gone are such facts: every application must agree on them and an operator sets them in one place.
What "being gone" means inside an application is the application's.

## 1. The words

| Word | Meaning here |
|---|---|
| client | the platform's tenant: a row of `tnt_clients`, id `clt_…` |
| entitlement | a row of `app_client_configs` for (application, client); `enabled` true or false |
| the answer | what the platform says about one client to one application: section 3 |
| revision | a number in the answer that rises with every change to the answer (section 3.2) |
| announcement | a delivery to one application that names a client whose answer changed (section 4) |
| offboarding | an operator's decision that one application must have destroyed one client's data by a date (section 5) |
| claim, report | the application's two calls on an offboarding (section 6) |

## 2. What the framework contract asks (its section 18) and where each item is here

| # | Asked | Here |
|---|---|---|
| 1 | The read of the clients an application serves, with their state, for its service account; the two Go SDK calls | section 3 |
| 2 | An announcement delivered only to the application concerned, naming the client's id only, ordered so a suspension and a disabling keep their order | section 4 |
| 3 | Offboarding as an operator's act, with a date and a minimum notice, cancellable until claimed, never open to a service account | section 5 |
| 4 | The claim and the report; the operator sees which applications are done | section 6 |
| 5 | The entitlement lasts until the report; then the platform removes it and what it holds for that application and client | section 7 |
| 6 | Backups of at most 30 days for secret values; a stated retention for events, dispatch jobs and audit rows | section 8 (infrastructure: reported, not changed) |
| 7 to 9 | Tokens refused for a suspended client; dispatch jobs held for a suspended client; the development binary | wanted, not blocking: not built (section 9) |

## 3. The answer (item 1)

### 3.1 The routes

Both are read-only and are keyed by the application's **code**, like the SDK sync routes
(`/api/applications/{appCode}/…/sync`): the framework knows its application by code.

| Route | Answers |
|---|---|
| `GET /api/applications/{appCode}/client-states` | `200 {"items": [ClientState…]}`: every client that has an entitlement row for the application and still exists, ordered by client id |
| `GET /api/applications/{appCode}/client-states/{clientId}` | `200 ClientState`; `404 CLIENT_STATE_NOT_FOUND` when the client has no entitlement row for the application, or no longer exists |

`ClientState`:

| Member | Type | Meaning |
|---|---|---|
| `clientId` | string | the platform's id, `clt_…` |
| `identifier` | string | the client's identifier (the framework's client code; it cannot be changed) |
| `status` | `ACTIVE`, `SUSPENDED` or `INACTIVE` | the client's status |
| `enabled` | boolean | the application is enabled for the client |
| `entitledAt` | RFC 3339 instant | when the entitlement row was created (a row removed by a report and made again later is a new row; contract section 5, `PURGED` to `ONBOARDING`) |
| `offboarding` | object or absent | the open offboarding of this client for this application: `id` (`cof_…`), `announcedAt`, `offboardDate`, and `claimedAt` once the application has claimed it. Absent when there is none, or once it is cancelled or reported |
| `revision` | integer | rises with every change to any member above (section 3.2) |

Nothing else is in the answer: no name, no status reason, no note, no other application.

A client that is deleted, or whose entitlement row is removed, is not in the list and is `404` for the
one-client read. The framework reads both as "gone" (contract section 5: hold, `GONE_WITHOUT_OFFBOARDING`
unless an offboarding was announced). The list is not paginated (decision D2).

### 3.2 The revision

A table of its own, `app_client_lifecycle_revisions`:

| Column | Type | Meaning |
|---|---|---|
| `application_id` | `varchar(17)` | |
| `client_id` | `varchar(17)` | |
| `revision` | `bigint`, not null | from the sequence `app_client_lifecycle_revision_seq` |
| `changed_at` | `timestamptz`, not null | when it last rose |

Primary key `(application_id, client_id)`. It is bounded by applications times clients, so it is not
partitioned. A pair with no row answers revision `0`.

Every change that can change the answer for a pair raises its revision, **in the transaction of the
change** (section 4.2 lists the changes): `INSERT … ON CONFLICT (application_id, client_id) DO UPDATE SET
revision = nextval(…)`. `ON CONFLICT DO UPDATE` locks the row before it evaluates the new value, so two
changes to one pair get increasing values in commit order. The row outlives the entitlement row: an
entitlement removed and made again continues from the higher number, never from `0`, so the
framework's rule "an answer whose revision is not higher is no change" is never fooled by a re-created
row. The value may rise when the answer did not change (a client re-suspended with another reason); the
framework then finds nothing to do.

### 3.3 Who may call

- The permission `platform:application-service:client-state:view`, granted to the built-in role
  `platform:application-service` (migration, and the seed for new databases).
- The caller must reach the application (`AuthContext.CanAccessApplication(app.id)`): an application's
  service account reads its own application only, at any tier. Another application's code is `403`.
- A caller that is not anchor tier sees only the clients it may act for (`CanAccessClient`), in the list
  and in the one-client read (`404` otherwise). An application's service account is normally anchor tier
  and sees every client its application has an entitlement row for.
- Platform operators: super-admin's wildcard holds the permission. The console shows the same facts on
  the client pages.

### 3.4 The Go SDK (`pkg/fcsdk/client`)

```go
func (r *ApplicationsResource) ListClientStates(ctx context.Context, appCode string) (*ClientStatesResponse, error)
func (r *ApplicationsResource) GetClientState(ctx context.Context, appCode, clientID string) (*ClientStateResponse, error)
```

`GetClientState` answers the SDK's not-found error for `404`, which the framework's `Source.One` turns
into "not found".

## 4. The announcement (item 2)

### 4.1 What is delivered

An event of the type **`platform:lifecycle:client:changed`**, data `{"clientId": "clt_…"}` and nothing
else, written **addressed to one application**: it is delivered only to that application's own
subscriptions. Source `platform:lifecycle`, subject `platform.client.{clientId}`, message group
`platform:client-lifecycle:{clientId}`, no client (`client_id` null, like every platform event).

The framework subscribes to it on its named dispatch endpoint `client-lifecycle` with a client-less
subscription synced under its application's code (contract sections 4.2 and 12). The payload is a
hint: the framework reads the answer (section 3) and applies it by revision.

### 4.2 When it is written

In the transaction of the change, one addressed event for each application whose answer changed, after
that pair's revision is raised. The platform's own event sink does it when it writes one of these
domain events, so no use case can change the answer without the announcement:

| Domain event | Applications announced to |
|---|---|
| `platform:admin:client:activated`, `…:suspended`, `…:deactivated`, `…:deleted` | every application with an entitlement row for the client (enabled or not) |
| `platform:iam:application:enabled-for-client`, `…:disabled-for-client` | that application |
| `platform:iam:client:applications-updated` (the bulk route) | the applications it enabled or disabled |
| `platform:admin:client:offboarding-announced`, `…:offboarding-cancelled` (section 5) | the applications of the offboardings concerned |
| `platform:admin:client:offboarding-claimed`, `…:offboarding-reported` (section 6) | that application |

A client's creation, rename and notes change no answer and announce nothing.

### 4.3 How it reaches only the application concerned

`msg_events` gains a nullable column `audience_application_code` (the application code subscriptions are
keyed by; an application's code cannot be changed). The fan-out gives an event that names an audience
only to subscriptions whose `application_code` equals it; an event without one is matched as before.
Only the subscription sync sets a subscription's `application_code`, and the sync requires the caller to
reach that application, so another application cannot make a subscription that receives the event. A
subscription made in the console has no application code and never receives an addressed event.

The column is added nullable without a default (no table rewrite, a brief lock on the partitioned
parent). Existing events have none and fan out as before.

### 4.4 Order

All announcements about one client carry the message group `platform:client-lifecycle:{clientId}`,
whatever the cause, so a suspension and a disabling of the same client reach a subscription in the
order they were committed (the fan-out claims events in `created_at` order and gives each subscription
its own view of the group). The framework's subscription should use `NEXT_ON_ERROR` (the default) or
`BLOCK_ON_ERROR`; `IMMEDIATE` has no order. Because the framework applies the answer by revision,
order is a convenience here, not a condition of correctness.

### 4.5 The platform's events are not an application's (D9, closed)

Until this change an application could sync a client-less subscription to `platform:admin:client:*` and
receive the events of every client, with names, suspension reasons and note texts (contract section
3.1). The owner ruled on 2026-12-04 that it be closed. Three parts, in Go and in the Java platform:

1. **The fan-out.** An application's subscription (one with an application code: made by the
   subscription sync or by a function's wiring) receives an event of the platform (type code
   `platform:…`) only when the event is addressed to that application (section 4.3); since D11 no
   platform event reaches an application unaddressed. A subscription with no application code (the
   console's, operators only) and a subscription of the platform's own application (`platform`)
   receive every platform event that is not addressed, as before. An application's own events are
   not affected. The rule holds whatever the binding's pattern, so a binding that predates the change or
   a wildcard over the application segment (`*:*:*:*`) gets nothing more.
2. **The bindings.** The subscription sync, and a function's wiring at promotion, refuse a binding whose
   first segment is `platform` and which is not one of the codes below, by its exact code:
   `400 PLATFORM_EVENT_TYPE_NOT_SUBSCRIBABLE`, and nothing of the sync is written. A wildcard over the
   platform's events (`platform:admin:client:*`, `platform:*:*:*`) is refused. A pattern whose first
   segment is `*` is not refused; the fan-out rule keeps platform events from it.
3. **Migration 139** moves the bindings that exist and are not allowed (of subscriptions with an
   application code other than `platform`) to `msg_subscription_event_types_archive` with
   `archived_reason` `139_platform_event_type_not_subscribable`, and raises the counts as a `NOTICE` in
   the migration's output. The archive is the report an operator reads:

   ```sql
   SELECT s.application_code, s.code, a.event_type_code, a.archived_at
     FROM msg_subscription_event_types_archive a JOIN msg_subscriptions s ON s.id = a.subscription_id
    WHERE a.archived_reason = '139_platform_event_type_not_subscribable';
   ```

   A subscription left with no binding matches nothing. Down puts the bindings back.

The codes an application may bind (`internal/platform/platformevents`, one list for the fan-out, the
sync and the wiring), and why each is there:

| Code | Why | Delivered |
|---|---|---|
| `platform:lifecycle:client:changed` | the client lifecycle's announcement (section 4) | addressed |
| `platform:iam:field-worker:suspended`, `platform:iam:field-device:revoked`, `platform:iam:field-session:revoked` | the framework's `OnFieldRevocation` ends a suspended worker's, a revoked device's or a revoked session's push streams (framework `go/flowcatalyst/field.go`) | addressed (D11, below) |
| `platform:mail:delivery:sent`, `…:delivered`, `…:bounced`, `…:complained`, `…:dropped`, `platform:mail:type:paused`, `…:resumed` | the outcomes of an application's own mail, which the framework's `OnMailOutcomes` subscribes to (mail contract section 9). The platform does not emit them yet | only addressed: the platform must write each addressed to the application that sent the mail |

**The field revocations are addressed (decision D11, built 2026-12-04, Go and the Java port).** Each
of the three is written once as the record, unaddressed, which only console subscriptions and the
platform's own receive, and once more for each application it concerns, addressed to it, in the same
transaction (the platform's sink, as it writes the announcements). A copy has the record's type, data,
subject, message group and time, its own id, and the record as its causation, so the framework's
`OnFieldRevocation` reads it unchanged; an application receives one copy per revocation, as it received
the one event before, and nothing about a worker or a device of an application it is not. The
applications a revocation concerns:

| Revocation | Addressed to |
|---|---|
| `field-worker:suspended`, and `field-session:revoked` of a suspension, a deletion or a PIN reset or change | the applications the worker is granted, and those of the worker's live sessions (its own, and those it holds open as another worker's actor) |
| `field-device:revoked`, and `field-session:revoked` of a device's suspension or revocation | the applications the device is enrolled for, and those of its live sessions |
| `field-session:revoked` of a refresh-token reuse | as for the worker and the device, and the family's application |
| `field-session:revoked` of an application grant's revocation | that application alone (only its sessions end) |
| `field-session:revoked` of an unlock key's end (a key, a worker's or a device's keys, the client's keys, a policy that turns keys off) | the applications of the sessions it ended |

The audience is read in the operation's transaction before the sessions are revoked (the live sessions
are part of it), so a worker deleted or a grant revoked in the same act is still counted. A revocation
that concerns no application (a worker granted none, with no live session) is written as the record only.
An application learns of another application's revocations of the same worker only when it is concerned
itself: a worker granted two applications is suspended in both, and both receive the suspension.

Until D11 the three were written once and unaddressed, and every application that bound them received
every client's revocations (ids, the worker code and a reason code).

**Who can still see every platform event.** A console subscription needs
`platform:messaging:subscription:create` and anchor tier for one without a client; the built-in
application-service role does not hold that permission. A custom role that grants it to a service
account reopens the path; the console is the operators'.

**Metering's events** (`platform:usage:*`, `docs/metering-spec.md`) fall under the same rule: none is on
the list. `platform:usage:statement:closed` names every client (its id and identifier), and the
metering spec has "a billing system" subscribe to it. A billing system gets it through a subscription
an operator makes in the console (no application code); a billing application that syncs its own
subscription is refused and is not delivered it. Decision D13.

## 5. Offboarding as an operator's act (item 3)

### 5.1 The table

`tnt_client_offboardings`, one row per (client, application, announcement):

| Column | Type | Meaning |
|---|---|---|
| `id` | `varchar(17)`, primary key | `cof_` and a TSID |
| `client_id`, `application_id` | `varchar(17)`, not null | |
| `status` | `varchar(16)`, not null, checked | `OPEN`, `CLAIMED`, `CANCELLED`, `REPORTED` |
| `offboard_date` | `timestamptz`, not null | by when the application must have destroyed the client's data and key |
| `announced_at`, `announced_by` | `timestamptz`, `varchar(17)` | the operator who announced it |
| `cancelled_at`, `cancelled_by` | null | |
| `claimed_at` | null | |
| `reported_at`, `purge_started_at`, `key_destroyed_at`, `purged_at`, `no_copy_after` | null | the report (section 6) |
| `entitlement_removed_at` | null | section 7 |
| `created_at`, `updated_at` | not null | |

At most one offboarding of a pair is `OPEN` or `CLAIMED` (a partial unique index). The table is bounded
by the clients that ever left, times their applications; it is not partitioned and is kept for ever (it
is the platform's record of who reported).

### 5.2 The acts

| Route | Who | Does |
|---|---|---|
| `POST /api/clients/{id}/offboardings` | operator | announces: body `{"offboardDate": "…", "applicationIds": ["app_…"]}`, or `{"offboardDate": "…", "allApplications": true}` for every application enabled for the client. One offboarding per application, in one transaction. `201 {"items": [Offboarding…]}` |
| `GET /api/clients/{id}/offboardings` | operator | every offboarding of the client, newest first, with each application's progress |
| `POST /api/clients/{id}/offboardings/{offboardingId}/cancel` | operator | `OPEN` to `CANCELLED`. `409 OFFBOARDING_CLAIMED` once claimed, `409 OFFBOARDING_CLOSED` when cancelled or reported |

Refusals of an announcement: `400 OFFBOARD_DATE_TOO_NEAR` when the date is nearer than the minimum
notice (`FC_CLIENT_OFFBOARDING_MIN_NOTICE_DAYS`, default 30; decision D5); `409 OFFBOARDING_OPEN` when the
pair already has one open; `409 APPLICATION_NOT_ENABLED` when an application named is not enabled for the
client; `400 NO_APPLICATIONS` when "all" finds none.

**Operator only, never a service account.** Each route needs anchor tier, access to every application
(`RequireAllApplications`: an application's own service account is confined to its application), a
human principal (`PrincipalType` `USER`: `403 PRINCIPAL_NOT_HUMAN` otherwise) and the permission
`platform:admin:client:offboard`, which no built-in role but super-admin holds (`platform:admin` is
not given it: decision D6). The service-account role never holds it.

### 5.3 The events

| Type | Data |
|---|---|
| `platform:admin:client:offboarding-announced` | `clientId`, `offboardings`: `[{offboardingId, applicationId, offboardDate}]` |
| `platform:admin:client:offboarding-cancelled` | `clientId`, `offboardingId`, `applicationId` |
| `platform:admin:client:offboarding-claimed` | `clientId`, `offboardingId`, `applicationId` |
| `platform:admin:client:offboarding-reported` | `clientId`, `offboardingId`, `applicationId` |

Ids and dates only. Each raises the pair's revision and announces (section 4.2).

## 6. The claim and the report (item 4)

| Route | Answers |
|---|---|
| `POST /api/applications/{appCode}/client-offboardings/{offboardingId}/claim` | `200 {"result": "ACCEPTED", "claimedAt": "…"}`, or `200 {"result": "CANCELLED"}`, or `200 {"result": "UNKNOWN"}` |
| `POST /api/applications/{appCode}/client-offboardings/{offboardingId}/report` | body `{"purgeStartedAt", "keyDestroyedAt" (optional), "purgedAt", "noCopyAfter"}`; `200 {"reportedAt": "…"}`; `409 OFFBOARDING_NOT_CLAIMED` before a claim |

- The claim is the answer "yes, purge" or "no". `ACCEPTED` moves `OPEN` to `CLAIMED` (from then on the
  operator's cancel is refused); a second claim answers `ACCEPTED` again with the first `claimedAt`. An
  offboarding of another application, or of no application, is `UNKNOWN`, never `403`, so the answer
  does not tell one application about another's offboardings.
- The report is accepted once, in `CLAIMED`; a repeat in `REPORTED` answers the first `reportedAt`
  (the framework repeats it until it has an answer). It carries instants only.
- Permissions `platform:application-service:client-offboarding:claim` and `…:report`, granted to
  `platform:application-service`; the caller must reach the application.
- The operator sees, on the client's page (section 5.2's list and the console), each application's
  offboarding with its status and instants: which are claimed and which reported.

## 7. The entitlement lasts until the report (item 5)

- While a pair has an offboarding `OPEN` or `CLAIMED`, disabling the application for the client is
  refused (`409 OFFBOARDING_OPEN`), by the single route and by the bulk route, and the client cannot be
  deleted (`409 CLIENT_OFFBOARDING_OPEN`). Suspending or deactivating the client is still allowed: that
  is a hold, and the application keeps its service account's reach to the client's secrets.
- In the report's transaction the platform removes what it holds for that application and client: the
  entitlement row (with the application's field-policy override, as a removal always does), the
  application's per-client platform-config values and secrets (`app_platform_configs` of that
  application code and client), and its feature-flag overrides for the client (the platform has no
  feature-flag store on its main branch yet; when one lands, its per-client overrides go here). It sets
  `entitlement_removed_at`, raises the revision and announces: the one-client read then answers `404`.
- A client is deleted only when no offboarding of it is `OPEN` or `CLAIMED`. The operator's override
  for an application that never reports is decision D8.

## 8. Backups and retention (item 6: reported, not changed)

What the platform does today, from its source:

- **Database backups** are the deployment's. Nothing in this repository takes, rotates or states them
  (`docs/production-deploy-checklist-2026-10.md` section 5 leaves the type, location and retention as
  blanks to fill in). The 30-day bound the framework's data protection contract needs for the tables
  that hold secret values (`app_platform_configs`) is therefore a deployment rule, not code; it belongs
  in the deploy checklist and the hosting's backup policy.
- **Events and dispatch jobs** (`msg_events`, `msg_events_read`, `msg_dispatch_jobs`,
  `msg_dispatch_jobs_read`, `msg_dispatch_job_attempts`, `msg_payloads`) are in monthly partitions
  dropped once a partition's whole month is older than `FC_STREAM_PARTITION_RETENTION_DAYS` (default
  90): a row lives between 90 and about 121 days (`internal/stream/partition_manager.go`). A file payload
  store is cleaned 35 days after that; an S3 store by its bucket's lifecycle rule. The names of a
  client's event types (`msg_event_types_seen`, one row per event type and client) leave in the same
  pass, once the client's last event of that type has been dropped.
- **Audit rows** (`aud_logs`) are not partitioned and nothing deletes them: they are kept for ever.

## 9. What is built

| Item | State on this branch |
|---|---|
| 1 | built: section 3 (routes, revision table, permission, migration, SDK calls, tests) |
| 2 | built: section 4 (event type, audience column, fan-out rule, the sink's announcements, tests) |
| 3 to 5 | built: migration 150 (`tnt_client_offboardings` with the partial unique index, the grants of claim and report to the existing `platform:application-service` role); the `cof_` prefix in `internal/tsid` and `pkg/fcsdk/tsid`; the three permissions (`platform:admin:client:offboard` listed on super-admin only); the aggregate and repository (`internal/platform/clientlifecycle/offboarding.go`); the use cases announce, cancel, claim and report (`clientlifecycle/operations`), each event a `clientlifecycle.Concern`, catalogued with its schema; the operator routes and the application routes (`clientlifecycle/api/offboardings.go`); the SDK calls `ClaimClientOffboarding` and `ReportClientOffboarding`; the `offboarding` member of the answer; the refusals in disable-for-client, the bulk route and client deletion; the removal in the report's transaction; a read-only view on the console's client drawer; `FC_CLIENT_OFFBOARDING_MIN_NOTICE_DAYS`. Not built: flag overrides (no flag store on main), the console's announce and cancel (API only), D8's override. Tests: `clientlifecycle/api/offboardings_pg_test.go`, `migrate/client_offboardings_pg_test.go`, `seed/roles_test.go`, `ui/pages/clients_page_test.go`; the refusals, the removal and the three operator gates mutation-checked |
| 6 | reported in section 8; nothing changed |
| 7 to 9 | not built (wanted, not blocking) |

### 9.1 The Java platform, and how the two ship together

The Java platform (`flowcatalyst-javalin`, in use beside Go; the owner, 2026-12-04) mirrors migrations
137 and 138 as its Flyway `V49` and `V50`, statement for statement and idempotent, so either platform
may run them first on the shared database (`docs/large-table-schema-changes.md` rule 6). Its fan-out
has the same audience rule (`Subscription#matchesAudience` in `io.flowcatalyst.stream.FanOut`), with a
test and a mutation check; its ledger is `docs/go-mirror/2026-12-04-client-lifecycle-audience.md` there.
The Rust port is not in use and mirrors nothing.

**Order of release.** The Java build with the audience rule is released **before, or with,** the Go
release that writes addressed events (item 2). A Java build without the rule, run against a database
where Go has written addressed events (a rollback from Go to Java), would deliver each announcement to
every subscription to `platform:lifecycle:client:changed`, whatever its application: another
application would learn which clients changed. Migration 138 and V50 add the same nullable column, so
the schema step is the same whichever platform deploys first.

**What Java does not do.** It does not serve the read (section 3) and does not write the announcement
(section 4.2): a change made through the Java platform (a suspension, an enabling) raises no revision
and announces nothing, and an application sees it only when it next reads the answer from Go. Mirroring
those, and items 3 to 5, is further Java work.

### 9.2 Items 3 to 5 as built: the choices made

The spec left these open; each is the build's choice, listed for the owner.

- **One lock orders the acts on a client.** The announcement, a disabling (single route, bulk route and
  console, all through `ClientConfigRepo.Persist`), a client's deletion (`client.Repository.Delete`) and
  the report all take the client's field-policy advisory lock first (the lock `fieldidentity` already
  orders by) and read the offboardings under it, so a refusal read stays true until commit. The report
  takes the client's lock before the offboarding's row, so it cannot deadlock with an announcement. The
  refusals live in the repositories, so no route that disables or deletes can miss them.
- **Announcement.** Neither or both of `applicationIds` and `allApplications` is `400
  APPLICATIONS_REQUIRED`; a missing date `400 OFFBOARD_DATE_REQUIRED`; an application named twice counts
  once; an application never entitled is `409 APPLICATION_NOT_ENABLED`, like a disabled one; an unknown
  client `404`. A suspended or inactive client may be offboarded (D7 says nothing against it). The
  response's offboardings do not carry `applicationCode`; the list does.
- **Cancel** of an offboarding that is not the client's (wrong client in the path, or none) is `404
  OFFBOARDING_NOT_FOUND`.
- **Report.** `purgeStartedAt`, `purgedAt` and `noCopyAfter` are required (`400
  REPORT_INSTANT_REQUIRED`); their order is not checked. A report of another application's offboarding,
  or of none, is `404 OFFBOARDING_NOT_FOUND` (the claim answers `UNKNOWN`, D10; the report has no such
  answer, and a 404 tells nothing more). A report of a cancelled offboarding is `409 OFFBOARDING_CLOSED`.
  A caller below anchor tier is treated as the application only for the clients it may act for.
- **The list** (`GET /api/clients/{id}/offboardings`) has the operator's gate, as the other two
  operator routes do.
- **The removal** deletes the entitlement row, the application's field-policy override of the client,
  and its `app_platform_configs` rows for the client. A secret held as a reference (`aws-ps://`,
  `aws-sm://`) loses its reference; the secret it points at is the operator's and is not deleted.
- **Events.** The four offboarding events use the client's message group (`platform:client:{id}`), like
  the client's other events; the announcements keep theirs (section 4.4). Each announces to the
  applications it names. They are `platform:admin:client:*` types, so no application receives them
  (D9, section 4.5); an application learns of its offboarding from the announcement and the answer.
- **An application with an open offboarding cannot be deleted**: its entitlement stays enabled, and an
  enabled entitlement already blocks an application's deletion.
- **The console** shows a client's offboardings (application, status, offboard date, announced,
  claimed, reported) in the client drawer to an operator who passes the operator's gate. Announce and
  cancel are API only.
- **The Java port does not mirror migration 150** (decision D12): it neither reads nor writes the table.

## 10. Answers to the contract's open questions about the platform (its section 20)

- **3. How far ahead may a durable timer be set?** The dispatch-job batch route sets no limit on
  `scheduledFor` (`internal/platform/shared/sdk/dispatch_jobs_batch.go`). But a job is stored in the
  monthly partition of its `created_at`, and the partition is dropped, whatever its jobs' status, once
  its whole month is older than `FC_STREAM_PARTITION_RETENTION_DAYS` (90 by default). A job scheduled
  more than about 90 days after it was created can be dropped unseen: the safe horizon is the retention
  less a day. The framework's reconcile covers a purge further ahead; a date more than 90 days ahead
  needs it.
- **4. A delivery deferred for weeks.** A deferral puts the job back to `PENDING` with a later
  `scheduled_for` and spends no attempt (`dispatchjob.Lifecycle.Defer`). Fan-out gives every job an
  `expires_at` of the event's creation plus the subscription's `maxAgeSeconds` (default 86,400: one
  day). A job reached after it is `EXPIRED`, not delivered, and an operator can requeue it. Past the
  partition retention the row is dropped. So with the default age a delivery deferred again and again
  stops after a day; a subscription that defers for a suspension must raise its `maxAgeSeconds`, and
  nothing survives the partition retention.
- **5. Does the platform refuse a token for a user of a suspended client?** No. The token endpoint
  (`internal/platform/auth/oauthapi/token.go`) checks the OAuth client and the principal; the `clients`
  claim is built from the principal's scope and assignments (`buildClients` in
  `internal/platform/auth/authservice/authservice.go`) without reading the client's status. Only the
  console's client selection and field-worker sign-in refuse a client that is not `ACTIVE`.
- **8. May a client's code be reused after the client is deleted?** Yes. `tnt_clients.identifier` is
  `UNIQUE` among existing rows (`001_tenant_tables.sql`), and a delete removes the row
  (`DELETE FROM tnt_clients WHERE id = $1`); nothing keeps a tombstone. A new client may take the
  identifier, with a new id. Item 5 narrows it: a client with an open offboarding cannot be deleted.

## 11. Decisions, confirmed by the owner

The owner confirmed all ten on 2026-12-04: D1 to D4 as built; D5 to D8 and D10 for the build of items 3
to 5, which the owner asked for the same day; D9 with the instruction to close the subscription (section
4.5); and that the Java platform port is in use beside Go and must mirror migrations 137 and 138 and the
audience rule (the Rust port is not in use).

- **D1. Routes keyed by application code**, under `/api/applications/{appCode}/client-states`, not by
  id: the framework knows its code; the sync routes do the same.
- **D2. The list is not paginated.** One response per application, ordered by client id. A few
  thousand clients is a few hundred kilobytes. Pagination by `after` can be added without breaking the
  shape.
- **D3. The revision is a global sequence value kept in a table of its own** (section 3.2), not a
  counter per row and not a column of `app_client_configs`: it survives an entitlement removed and made
  again, and only the lifecycle writes it.
- **D4. The announcement is an event addressed to one application** (a nullable column on
  `msg_events` and a rule in the fan-out), written by the platform's event sink when it writes one of
  the domain events of section 4.2, rather than dispatch jobs written directly or a new outbox: it is
  in the event log, uses the subscription the framework already syncs, and cannot be forgotten by a new
  use case that writes one of those events.
- **D5. The minimum notice of an offboarding is 30 days by default** (`FC_CLIENT_OFFBOARDING_MIN_NOTICE_DAYS`),
  the same as the application's own floor, so that an announcement the platform accepts does not
  normally need an application operator's confirmation.
- **D6. Only super-admin holds `platform:admin:client:offboard`.** A custom role can be given it; an
  operator must be a human at anchor tier with access to every application.
- **D7. An offboarding is per application.** "Every application" makes one per application enabled at
  the time, each with its own id, claim and report; an application enabled later is not included.
- **D8. A client with an open or claimed offboarding cannot be deleted.** For an application that never
  reports, the override proposed is an operator's `close` of its offboarding (recorded, with the
  principal), which is not specified further until the owner decides whether it may exist at all.
- **D9. The finding of section 4.5 is closed** (the owner's instruction, 2026-12-04): the fan-out
  rule, the refusal of the bindings and migration 139, in Go and in the Java platform.
- **D10. An offboarding of another application answers `UNKNOWN`**, not `403`, to the claim.

## 12. Decisions, answered by the owner

The owner answered all three on 2026-12-04: D11 approved, the revocations to be addressed (to build, in
Go and the Java port); D12 as proposed, a rule only: do not roll back to the Java port while an
offboarding is open or claimed, and mirror offboarding there only if the port must run them; D13 as
written: a billing system's subscription is made in the console by an operator.

The owner also confirmed D11's audience as built (2026-12-04): the applications the worker or device is
granted plus those holding a live session for it; a revoked grant goes only to that application; the two
revocations the framework rejects go to the applications of the sessions ended (section 4.5).

- **D11. Address the field revocations** (section 4.5; built 2026-12-04, Go and the Java port): write each of
  `platform:iam:field-worker:suspended`, `platform:iam:field-device:revoked` and
  `platform:iam:field-session:revoked` once per application the worker or device is granted, addressed
  to it, and take them off the unaddressed list. Until then every application that binds them received
  every client's revocations (ids, the worker code and a reason code).
- **D12. The Java platform port has no offboarding.** It does not mirror migration 150 and does not
  refuse a disabling or a client's deletion while an offboarding is open, nor serve the claim and the
  report. While the Java port is the running platform, those refusals do not hold and no application can
  report. Proposed: do not roll back to the Java port while an offboarding is open or claimed; mirror it
  (V52 and the three refusals) only if the port must run offboardings.
- **D13. A billing system receives `platform:usage:statement:closed` through a console subscription**
  (section 4.5), made by an operator, not through a subscription its application syncs: the event names
  every client, and D9 keeps every platform event from an application's subscription. If the billing
  system is to be an application on the framework, the event would need an audience (one per billing
  application, a new grant) before it can go on the list.
