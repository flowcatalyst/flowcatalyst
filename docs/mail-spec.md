# Outbound mail for applications: platform specification

Status: **written 2026-12-04, before the code; amended as built (section 15 lists the choices, confirmed
by the owner 2026-12-04).** The
platform's half of the framework contract `flowcatalyst-framework/docs/contracts/mail.md` (approved
2026-12-03; its section 12 lists what the platform must provide, section 13 the owner's rulings,
section 15 the wire the framework's Go build writes). The owner asked for it on 2026-12-04, with the
providers in this order: **SendGrid first, then Amazon SES, and plain SMTP**, behind one interface,
with failover across the providers configured for a sender. File paths are this repository's unless
they name the framework. "Build status" (at the end) says what is built.

The owner's rule decides the split: the platform takes only what is genuinely shared or needs central
control. An application decides what a mail says, who receives it and when; it renders the bodies and
writes a `MAIL` row in its outbox in the transaction of the change. The platform decides whether a
delivery may go out and through whom: limits, repeat and loop protection, the suppression list,
pausing, the sandbox, the providers and their credentials, the sender identities, the callbacks and
the record. The platform's own security mail (password reset, MFA) keeps its SMTP relay
(`internal/platform/shared/email`) and is not part of this.

## 1. Overview

| Contract item (section 12) | Platform piece | Section |
|---|---|---|
| 1. `MAIL` row, `POST /api/mail/batch` | outbox item type, ingest endpoint, permission, role grant, per-application ingest settings | 3, 4 |
| 2. Message types as a synced category | `mail_types`, `POST /api/applications/{appCode}/mail-types/sync` | 2 |
| 3. Providers, failover, sender identities | `internal/platform/mail/provider` (SendGrid, SES, SMTP, log); `mail_domains`, `mail_senders` | 6, 7 |
| 3a. Essential types | a column of `mail_types` only an operator's route writes | 2.3 |
| 4. The controls, shared counters | the sender (a loop on the stream leader), `mail_limits`, `mail_pauses`, `mail_suppressions`; the counters are metering's (`usage_counters`) | 5 |
| 5. Record, callbacks, suppression list | `mail_messages`, `mail_deliveries` (partitioned), the SendGrid and SNS callback routes | 4.4, 8 |
| 6. Outcome events | `platform:mail:delivery:*`, `platform:mail:type:paused` / `:resumed`, addressed to the sending application, for the mail's client | 9 |
| 7. Console pages | Mail > Types, Limits, Pauses, Senders, Suppressions, Deliveries | 11 |
| 8. Admin read endpoints for the framework | not built (the framework's admin section is a later slice) | 14 |

Package layout: `internal/platform/mailtype` (the message-type aggregate and its sync, the shape of
`internal/platform/meter`), `internal/platform/mail` (the record, the controls, the sender, the
callbacks; `mail/operations` one file per operator act; `mail/api` the HTTP layer),
`internal/platform/mail/provider` (the provider interface, the four providers, the callback parsers),
the console pages under `internal/ui/pages/mail_*.go`.

## 2. Message types (contract section 2)

### 2.1 The table

`mail_types`: `id` (`mlt_` TSID), `code` (unique), `application_id`, `application_code`, `subdomain`,
`aggregate`, `message_name` (the fourth segment), `name`, `description`,
`declared_repeat_window_seconds` (what the code says), `repeat_window_seconds` (the operator's value,
nullable: null means the declared one), `essential` (boolean, default false), `meter_id` (section
5.6), `created_at`, `updated_at`. Not partitioned: one row per declared type.

The repeat window in force is `coalesce(repeat_window_seconds, declared_repeat_window_seconds)`.

### 2.2 The sync

`POST /api/applications/{appCode}/mail-types/sync` (operation `syncMailTypes`, tag `sdk-sync`), the
framework's category `MAIL_TYPES` after `EVENT_TYPES`.

- Permission `platform:application-service:mail-types:sync`, held by `platform:application-service`
  (seed, and the migration for existing deployments). `{appCode}` must exist (404) and the caller
  must reach it (`requireAppAccess`, as every sync).
- Body `{"mailTypes":[{"code","name","description","repeatWindowSeconds"}]}`. Answer: the shared
  sync result `{applicationCode, created, updated, deleted, syncedCodes}`.
- Rules, each refusing the whole sync with `400` and nothing written: `code` is four segments
  `[a-z][a-z0-9-]*` (the event-type grammar, at most 255 characters) whose first segment is
  `{appCode}` (`MAIL_TYPE_CODE_INVALID`, `MAIL_TYPE_NOT_OWNED`); a code given twice
  (`MAIL_TYPE_DUPLICATE`); `name` 1 to 100 characters, `description` at most 1000,
  `repeatWindowSeconds` an integer from 0 to 86,400 (`MAIL_TYPE_INVALID`).
- A new code is created with its meter (section 5.6). A listed type's name, description and
  declared window are updated. **The operator's window is never touched by a sync** (contract ruling
  8), and neither is `essential` (ruling 11).
- **Unlisted types are kept.** The framework never sends `removeUnlisted`; a type the code no longer
  declares stays, because deliveries, limits and the record name it. `deleted` is always 0.
- One `usecaseop.SaveAll` plan: the changed types and the rollup event
  `platform:mail:types:synced` (`applicationCode`, `created`, `updated`, `syncedCodes`).

### 2.3 The operator's settings of a type

`PUT /api/mail/types/{id}/settings` `{essential, repeatWindowSeconds}` (`repeatWindowSeconds` null
returns to the declared value; 0 turns repeat protection off). `platform:admin:mail:manage`, anchor,
a person (section 10). Event `platform:mail:type:updated` (`typeId`, `code`, `essential`,
`repeatWindowSeconds`), audited. This is the only route that writes `essential`.

## 3. The `MAIL` row (contract sections 4 and 5)

`MAIL` joins `internal/common.OutboxItemType` with the API path `/api/mail/batch`. The platform's
outbox processor (`internal/outbox`) is the only drainer: no SDK in this repository drains an outbox.
A processor older than this change posts a `MAIL` row to the bare platform URL and fails it, so
**the processor ships before any application writes a `MAIL` row** (the framework writes them with
`mail.driver=platform`). The `429` hold (Retry-After, no attempt spent) already applies to every row
type. The framework writes `MAIL` rows with no message group and no `pg_notify`; the processor sends
them in batches like `USAGE` rows.

No platform SDK gets a `MAIL` builder in this version: the framework is the writer (contract section
15), and its vector file `conformance/mail/messages.json` is the wire.

## 4. Ingest: `POST /api/mail/batch` (contract section 5)

### 4.1 The item

`{"items":[...]}`, at most 1000 items (`400 BATCH_TOO_LARGE`, the request's only whole refusal
besides `429` and authentication). Every member is optional to the schema and other members are
allowed, so a bad item is refused alone (`INVALID_ITEM`). The members, as the framework writes them:

| Member | Rule (refusal `INVALID_ITEM` unless stated) |
|---|---|
| `id` | 1 to 64 characters `[0-9A-Za-z_-]` (the framework writes a 13-character TSID) |
| `type` | four segments; first segment an application the caller reaches (`TYPE_NOT_OWNED`), then a synced type (`TYPE_NOT_FOUND`) |
| `to`, `cc`, `bcc` | arrays of `{"address","name"}`; at least one `to`; at most 50 recipients in all |
| `sender` | optional code `[a-z][a-z0-9-]*`, at most 64; must resolve (section 7.3) for the application and client (`SENDER_NOT_FOUND`) |
| `replyTo` | optional address |
| `subject` | 1 to 255 code points, no control character |
| `text`, `html` | at least one; together at most 256 KiB of UTF-8 |
| `reference` | optional, 1 to 255 code points, no line break |
| `correlationId` | 1 to 100 characters |
| `clientCode` | optional: the client's identifier or its `clt_` id (`CLIENT_NOT_FOUND`); the caller must reach it and the type's application must serve it, an enabled `app_client_configs` row (`CLIENT_FORBIDDEN`). Absent: a mail of the platform client's context, with no client |
| `idempotencyKey` | optional, not blank, at most 100 bytes |
| `expiresAt` | optional RFC 3339 instant |

An address follows the contract's section 3 rule (ASCII, at most 254 characters, one `@`, a local
part of 1 to 64, a domain with a dot and no empty label, no white space, no control character, none
of `<>()[],;:\"`); a display name at most 100 code points with no control character; a line break in
the subject, a name, an address or the reference refuses the item. The platform checks what the
framework checks because another writer may post; the framework's `SIGNED_URL` refusal is the
framework's alone.

### 4.2 The answer

Positional, in the shape the outbox processor reads: `{"results":[{"id","status","code","error"}]}`.

| Contract result | `status` | `code` | `id` |
|---|---|---|---|
| Accepted | `SUCCESS` | `ACCEPTED` | the item's id |
| Duplicate | `SUCCESS` | `DUPLICATE` | **the first message's id** |
| `TYPE_NOT_FOUND`, `SENDER_NOT_FOUND`, `CLIENT_NOT_FOUND`, `INVALID_ITEM` | `BAD_REQUEST` | the code | the item's id |
| `TYPE_NOT_OWNED`, `CLIENT_FORBIDDEN` | `FORBIDDEN` | the code | the item's id |

`error` starts with the code. A database failure is a `500` (the processor retries).

**A whole-batch `429` with `Retry-After`** when an application of the batch is paused at ingest
(`MAIL_INGEST_PAUSED`, Retry-After 5 seconds) or over its ingest rate (`MAIL_INGEST_RATE`, a token
bucket per application and per process, from `mail_app_settings`, default 50 messages a second, burst
500). Nothing is written; the processor keeps the rows and spends no attempt.

### 4.3 Duplicates (contract section 7, item 2)

`mail_ingest_keys` (`application_id`, `kind` `ID` or `KEY`, `client_key` (the client id, `''` for
none, and `''` for every `ID`), `key`, `message_id`, `created_at`), primary key `(application_id,
kind, client_key, key)`. In the ingest transaction each accepted item inserts its `ID` row and, when
it names one, its `KEY` row, `ON CONFLICT DO NOTHING`; an item whose id or key is already there is
`DUPLICATE` and answers the stored message id. Two items of one request with one id or key: the first
is accepted. Kept 7 days: the sender's maintenance pass deletes older rows in batches of 5,000 on an
index of `created_at`. Not partitioned: the table is correct only because of its key, which holds no
time (the framework's partitions ruling, section 8a).

### 4.4 What an accepted item writes

In one transaction per request: the `mail_messages` row and one `mail_deliveries` row per recipient
(`to`, then `cc`, then `bcc`, in order; an address listed twice is two deliveries, and repeat
protection drops the second). Ingest applies no control: **accepted is not sent**.

`mail_messages` (partitioned by month on `created_at`): `id` (the framework's id), `created_at` (the
ingest instant), `application_id`, `application_code`, `client_id` (null for none), `type_id`,
`type_code`, `sender_code` (null for the default), `reply_to`, `subject`, `text_body`, `html_body`,
`headers` (JSONB: the `to` and `cc` lists as written, `{"to":[...],"cc":[...]}`, for the copy's
headers), `reference`, `correlation_id`, `idempotency_key`, `expires_at` (section 5.1),
`bodies_removed_at`, `received_by` (the principal). Primary key `(id, created_at)`.

`mail_deliveries` (partitioned by month on `created_at`, the message's): `id` (`mld_`), `created_at`,
`message_id`, `application_id`, `client_id`, `type_id`, `subdomain`, `recipient` (as written),
`recipient_lower`, `role` (`TO`, `CC`, `BCC`), `fingerprint` (bytea, section 5.3), `status`,
`reason`, `next_attempt_at`, `attempts`, `lease_until`, `expires_at`, `counted_at`, `provider`,
`provider_message_id`, `sent_at`, `delivered_at`, `bounced_at`, `bounce_permanent`,
`complained_at`, `dropped_at`, `last_error` (a code and a short text, never an address or a body),
`updated_at`. Primary key `(id, created_at)`.

Statuses: `PENDING` (due at `next_attempt_at`), `HELD` (paused or held by a limit; due again at
`next_attempt_at`), `SENDING` (handed to a provider, leased), `SENT`, `DELIVERED`, `BOUNCED`,
`COMPLAINED`, `DROPPED` (with `reason`). `SENT` can move on to `DELIVERED`, `BOUNCED` or
`COMPLAINED` from a callback; `DELIVERED` can still move to `BOUNCED` (a late bounce) or
`COMPLAINED`. The final states are `DROPPED`, `BOUNCED` and `COMPLAINED`, and `SENT` or `DELIVERED`
with no callback to come.

## 5. The controls (contract section 7)

### 5.1 The sender loop

A loop on the stream processor's leader (`mail.Sender`, `FC_MAIL_SEND_INTERVAL`, default 1 second;
woken at once by `pg_notify('fc_mail_ingested')` from the ingest transaction). Each pass claims up to
`FC_MAIL_SEND_BATCH` (default 100) deliveries with `status IN ('PENDING','HELD') AND next_attempt_at
<= now`, oldest first, and decides them **one at a time**, each in its own transaction that takes a
transaction advisory lock on the delivery's client (the application's id for a mail with no client)
and re-reads the delivery `FOR UPDATE`. One decision per client at a time, on every replica, so two
decisions never both pass a count. The decided sends then go to the providers concurrently
(`FC_MAIL_SEND_CONCURRENCY`, default 16), outside any transaction.

A delivery's `expires_at` is the message's `expiresAt`, or 24 hours after ingest, and never more than
`FC_MAIL_MAX_HOLD` (default 7 days) after ingest. Every decision first expires a delivery past it:
`DROPPED` with reason `EXPIRED`.

Then, in the contract's order; the first that stops a delivery decides it:

1. **Paused** (5.5): `HELD`, `next_attempt_at` one minute on (a resume makes them due at once).
2. **Idempotency key:** decided at ingest (4.3).
3. **Repeat protection** (5.3): `DROPPED` `REPEAT`.
4. **Suppression list** (5.4): `DROPPED` `SUPPRESSED`.
   An **essential** type skips 5 and 6 and nothing else (ruling 11).
5. **Per-recipient cap:** more than `recipient_per_hour` (default 20) or `recipient_per_day` (default
   100) deliveries to the address counted in the last hour or day, for the application and client:
   `DROPPED` `RECIPIENT_LIMITED`. Counted from the record (`counted_at` of the deliveries with the
   same application, client and `recipient_lower`), under the client's lock.
6. **Limits** (5.2): `DROPPED` `LIMITED`, or for a `HOLD` limit `HELD` until the exceeded window that
   ends last allows it.
7. **Surge pause** (5.5): the type is paused for the client and the delivery is `HELD`.
8. **Sandbox** (5.7): `DROPPED` `SANDBOXED`, sent to the catch-all address first when there is one.

A delivery that passes is **counted**: `counted_at` is set and, when it has a client, one usage
entry is recorded on its type's meter (5.6) in the same transaction; it becomes `SENDING` with a
lease of 5 minutes. A delivery sent again after a transient failure is not counted again (the entry's
id is the delivery's id: a duplicate).

The send (section 6) ends in a transaction that writes the outcome: `SENT` (with the provider and its
message id); `BOUNCED` with `bounce_permanent` true when the provider refused the recipient at send
(an SMTP `5xx` to `RCPT TO` or `DATA`; the address joins the suppression list); or, when every
provider failed transiently or is not usable for the sender, back to `PENDING` with
`next_attempt_at` after a backoff (30 seconds doubled per attempt, at most 30 minutes) until it
expires. A lease that ran out (the process died between the decision and the outcome) puts the
delivery back to `PENDING`: a send is **at least once**.

### 5.2 Limits (item 6)

`mail_limits`: `id` (`mlm_`), `level` (`CLIENT`, `APPLICATION`, `SUBDOMAIN`, `TYPE`), `client_id`
(null: every client, each counted on its own), `application_id` (null for `CLIENT`), `subdomain`
(`SUBDOMAIN` only), `type_id` (`TYPE` only), `per_hour`, `per_day`, `per_month` (each nullable, 1 to
10^9, at least one set), `action` (`DROP`, the default, or `HOLD`; ruling 5), `created_at`,
`updated_at`, `updated_by`. Unique on the level and its keys. A delivery is subject to at most one
limit per level: the client's own row over the every-client row.

Counted per client, in UTC hours, days and calendar months, on metering's counters (5.6): the
level's count is the sum of the counters of the mail types it covers (the client: every mail type;
the application and client: the application's; the subdomain: the application's types of that
subdomain; the type: its own). A delivery is over a limit when `count + 1 > limit` in any window the
limit sets. A mail with no client is subject to no limit (every level is per client).

Operator routes: `GET /api/mail/limits?applicationCode=&clientId=` (`platform:admin:mail:view`),
`PUT /api/mail/limits` (set; the body names the level and its keys), `DELETE /api/mail/limits/{id}`
(`platform:admin:mail:manage`, anchor, a person). Events `platform:mail:limit:set` and
`:removed`, audited.

### 5.3 Repeat protection (item 3)

The fingerprint is SHA-256 over the application code, the client id (`''` for none), the type code,
the recipient address in lower case, the subject, the text body and the HTML body, each written as
its byte length (4 bytes, big-endian) followed by its UTF-8 bytes, so no two different tuples share
an encoding. A delivery is `REPEAT` when a delivery with the same fingerprint was counted within the
type's repeat window (`counted_at >= now - window`); a window of 0 turns it off. Index on
`(fingerprint, counted_at)`.

### 5.4 The suppression list (item 4)

`mail_suppressions`: `id` (`msp_`), `client_key` (the client id, `''` for mail with no client),
`address_lower`, `reason` (`BOUNCE` or `COMPLAINT`), `provider`, `delivery_id`, `created_at`;
unique `(client_key, address_lower)`. A hard bounce and a complaint add an entry for the delivery's
client (a bounce at one application protects the others sending for that client). Operators list
(`GET /api/mail/suppressions?clientId=&address=`) and remove an entry (`DELETE
/api/mail/suppressions/{id}`, event `platform:mail:suppression:removed`, audited, without the
address). Not partitioned: it is a set, not a history, and an operator's removal is its only delete.

### 5.5 Pausing (item 1, item 7 and section 7.5)

`mail_pauses`: `id` (`mps_`), `application_id`, `client_id` (nullable), `type_id` (nullable),
`reason` (`OPERATOR` or `SURGE`), `created_at`, `created_by` (null for a surge). One row per scope:
the application; the application and a client; a type (every client); a type and a client. A
delivery is paused when any of the four rows that cover it exists.

- An operator pauses (`POST /api/mail/pauses` `{applicationCode, clientId, typeId}`) and resumes
  (`DELETE /api/mail/pauses/{id}`): `platform:admin:mail:manage`, anchor, a person. Resuming makes the
  held deliveries the pause covered due at once. Audited events: `platform:mail:application:paused` and
  `:resumed` for an application's pause, and **`platform:mail:type:paused` and `:resumed` for a
  type's**, which the application receives (section 9).
- **Surge.** After a delivery passes the limits, the type's deliveries counted for that client in the
  last five minutes are compared with `FC_MAIL_SURGE_MIN` (default 200) and with
  `FC_MAIL_SURGE_FACTOR` (default 10) times the type's average per five minutes over the 24 hours
  before; a surge exceeds both. The type is paused for the client (`reason` `SURGE`), the delivery is
  held, `platform:mail:type:paused` is written for the application, a WARN is logged and
  `fc_mail_surge_pauses_total` rises. Only an operator resumes it.
- Held deliveries go out when the pause is removed, or expire (`EXPIRED`).
- **Ingest pause** is another switch (4.2): `mail_app_settings.ingest_paused` answers `429` and
  holds the rows in the application's outbox. Delivery pauses hold the deliveries in the platform.

### 5.6 The counters are metering's; mail declares the platform's first meters

Every mail type has a **platform meter** of its own, created by the sync with the type: code
`platform:mail:{applicationCode}:{type id in lower case with a dash}` (for example
`platform:mail:orders:mlt-0hzk3m9q2b1xa`), application `platform`, unit `delivery`, name `Mail:
{type name}`, description naming the type's code. `mail_types.meter_id` links them. A counted
delivery with a client is one usage entry (`id` the delivery id, the platform application, the
client, the meter, quantity 1, `occurredAt` the decision instant, the message's correlation id,
reference the message id) through `usage.Ledger.Record` in the decision's transaction: metering's
`usage_counters` hold the hour, day and month sums the limits read, and each client's usage
statement shows its mail deliveries per type (lines of the `platform` application, which only
operators and billing read). This is the seam metering section 8 left for mail; mail keeps no counter
of its own. A meter is never retired by the mail-type sync (types are not removed).

### 5.7 The sandbox (item 8)

`FC_MAIL_ENVIRONMENT`: `production` (the default) or `non-production`. In a non-production
environment a delivery to an address that `FC_MAIL_SANDBOX_ALLOW` does not admit (comma-separated
addresses or `@domain` entries, compared in lower case) is redirected to `FC_MAIL_SANDBOX_CATCHALL`
when it is set (the copy goes to the catch-all, `To` header unchanged) or not sent; either way its
outcome is `DROPPED` `SANDBOXED` (the recipient did not get it), and callbacks about the catch-all's
copy are recorded but emit nothing.

### 5.8 Per-application settings

`mail_app_settings` (`application_id` primary key, `ingest_paused`, `ingest_rate`, `ingest_burst`,
`recipient_per_hour`, `recipient_per_day`, `updated_at`, `updated_by`): absent means the defaults.
`GET` and `PUT /api/applications/{appCode}/mail/settings` (`platform:admin:mail:view` /
`:manage`, anchor, a person for the write). Event `platform:mail:settings:updated`, audited.

## 6. Providers

### 6.1 The interface (`internal/platform/mail/provider`)

```go
type Provider interface {
    Name() string                                            // "sendgrid", "ses", "smtp", "log"
    Send(ctx context.Context, m Message) (Sent, error)       // one copy to one recipient
    RegisterDomain(ctx context.Context, domain string) ([]DNSRecord, error) // idempotent
    DomainStatus(ctx context.Context, domain string) (DomainState, error)
}
```

`Message` is one delivery's copy: the delivery and message ids, `From` (address and display name),
`ReplyTo`, the `To` and `Cc` header lists as written, the envelope recipient (one address), the
subject, the text and HTML bodies, the date and a `Message-ID`. A send error is a `*SendError` with a
kind: `Transient` (a timeout, a `5xx`, a throttle: try the next provider, then later), `Unusable`
(credentials refused, the sender's domain not verified with it: try the next provider; logged and
counted, never retried on the same provider within the pass) or `Refused` (the provider refused the
recipient for good: no failover; the delivery is `BOUNCED` permanent).

**One provider call per delivery.** A message to three recipients is three copies, each sent to its
recipient alone, so controls, failover and outcomes are per delivery. SES and SMTP send the MIME the
platform builds: every copy carries the message's `To` and `Cc` headers as written (never `Bcc`), and
the envelope names the delivery's recipient. SendGrid builds the headers from its personalization,
so a SendGrid copy is addressed `To` its own recipient and shows no `Cc` list.

The MIME (`provider.BuildMIME`): `From`, `Reply-To`, `To`, `Cc`, `Subject` (RFC 2047 when not
ASCII), `Date`, `Message-ID` (`<{deliveryId}.{messageId}@{sender domain}>`), `MIME-Version`, and
`multipart/alternative` with `text/plain` and `text/html` (each quoted-printable, UTF-8), or the one
part there is. No other header: no tracking, no custom headers (contract section 11).

### 6.2 SendGrid (first)

- Send: `POST {FC_MAIL_SENDGRID_BASE_URL}/v3/mail/send` with `Authorization: Bearer
  {FC_MAIL_SENDGRID_API_KEY}`, one personalization `{to:[{email,name}], custom_args:{fc_delivery_id,
  fc_message_id}}`, `from`, `reply_to`, `subject`, `content` (`text/plain` then `text/html`),
  `tracking_settings` with click and open tracking off. `202` is sent (`X-Message-Id` is the
  provider's id); `401`/`403` `Unusable`; `400` naming the recipient `Refused`, any other `400`
  `Unusable`; `429` and `5xx` `Transient`.
- Domain: `POST /v3/whitelabel/domains` `{domain, automatic_security: true}` (the CNAME records to
  publish), and `POST /v3/whitelabel/domains/{id}/validate` for the status.
- Callbacks: the signed Event Webhook (8.1).

### 6.3 Amazon SES (second)

- Send: SES v2 `SendEmail` through the AWS SDK with the role's credentials (the default chain:
  the task role; no long-lived key in the platform's configuration), region `FC_MAIL_SES_REGION`,
  `Content.Raw` the platform's MIME, `Destination.ToAddresses` the delivery's recipient,
  `ConfigurationSetName` `FC_MAIL_SES_CONFIGURATION_SET` (its event destination is the SNS topic of
  8.2), `EmailTags` `fc_delivery_id` and `fc_message_id`. `MessageRejected` with a recipient reason
  is `Refused`; `MailFromDomainNotVerified`, `AccountSendingPaused`, access denied `Unusable`;
  throttling and `5xx` `Transient`.
- Domain: `CreateEmailIdentity` (Easy DKIM: three CNAMEs `{token}._domainkey.{domain}` to
  `{token}.dkim.amazonses.com`), `GetEmailIdentity` (`VerifiedForSendingStatus`).
- Callbacks: SES events published to SNS, delivered to the platform's HTTPS endpoint (8.2).

### 6.4 SMTP (third)

- Send: `FC_MAIL_SMTP_HOST`, `FC_MAIL_SMTP_PORT` (default 587), `FC_MAIL_SMTP_USERNAME`,
  `FC_MAIL_SMTP_PASSWORD`, `FC_MAIL_SMTP_TLS` (`starttls`, the default, or `implicit`). **TLS is
  required**: a server that does not offer `STARTTLS` is `Unusable`, never sent to in clear; the
  certificate is verified. `MAIL FROM` the sender, `RCPT TO` the one recipient, `DATA` the MIME.
  A `5xx` reply to `RCPT TO` or `DATA` is `Refused`; `4xx`, a dropped connection or a timeout
  `Transient`; an authentication failure `Unusable`.
- Outcomes are only what SMTP can say: `sent` when the server accepts the message, `bounced`
  (permanent) when it refuses the recipient. A later bounce mail is not read (inbound mail is out of
  scope): there is no `delivered`, no `complained`.
- Domain: nothing to register; the status is `VERIFIED` (the relay decides what it accepts).

### 6.5 The log provider (development)

`log` writes one INFO line per copy (delivery id, message id, type, recipient, subject, the text body,
the HTML body's length) and answers sent. It is **refused at start-up unless
`FC_MAIL_ENVIRONMENT=non-production`**. It has no callbacks; every domain is `VERIFIED`.

### 6.6 Configuration and failover

`FC_MAIL_PROVIDERS`: the providers in the order they are tried, for example `sendgrid,ses,smtp`.
Unset: mail is accepted and held (the sender loop does not run and a WARN says so at start-up);
deliveries expire after their hold. A provider named without its configuration fails start-up.
Credentials come only from the platform's environment (which a deployment fills from its secret
store, for example ECS secrets from Secrets Manager), or for SES from the role; none is in the
repository, a test or the database.

**Failover across the providers configured for a sender:** the sender's domain (section 7) lists,
per provider, whether it is verified there. A copy is tried with each configured provider, in the
configured order, whose status for the domain is `VERIFIED`; the first that sends wins. `Transient`
and `Unusable` move on to the next; `Refused` stops. When none sends, the delivery waits (5.1).
`fc_mail_provider_sends_total{provider,result}` counts every attempt.

## 7. Sender identities (contract section 3 and ruling 7)

### 7.1 Domains

`mail_domains`: `id` (`mdm_`), `domain` (lower case, unique), `client_id` (null: a domain of the
platform's own), `ownership_token`, `ownership_verified_at`, `status` (`PENDING`, `VERIFIED`),
`dns_records` (JSONB: the records to publish, each `{type, name, value, purpose, provider}`),
`provider_status` (JSONB: provider name to `PENDING`, `VERIFIED` or `FAILED`), `checked_at`,
`created_at`, `updated_at`, `created_by`.

- `POST /api/mail/domains` `{domain, clientId}` (`platform:admin:mail:manage`, anchor, a person)
  creates it, asks every configured provider to register it, and stores the records to publish: the
  ownership record `_flowcatalyst.{domain} TXT "flowcatalyst-mail-verification={token}"` and each
  provider's DKIM records.
- `POST /api/mail/domains/{id}/check` looks the ownership TXT record up in DNS and asks each provider
  for its status; the sender's maintenance pass does the same hourly for domains not yet verified. A
  domain is `VERIFIED` when the ownership record is found and at least one configured provider has
  it verified.
- `DELETE /api/mail/domains/{id}` refuses (`409 MAIL_DOMAIN_IN_USE`) while a sender names it.
- `GET /api/mail/domains?clientId=` (`platform:admin:mail:view`).
- Events `platform:mail:domain:created`, `:checked` (a check that did not verify it, with the
  domain's `status`), `:verified`, `:removed`, audited.

### 7.2 Senders

`mail_senders`: `id` (`msn_`), `application_id`, `client_id` (null: on a platform domain), `code`
(`[a-z][a-z0-9-]*`, at most 64; `default` is the default sender), `local_part`, `display_name`
(optional), `domain_id`, `created_at`, `updated_at`, `updated_by`. Unique `(application_id,
coalesce(client_id, ''), code)`. A client's sender must be on a domain of that client; a platform
sender on a platform domain.

`PUT /api/mail/senders` (set), `DELETE /api/mail/senders/{id}`, `GET /api/mail/senders?applicationCode=&clientId=`.
Events `platform:mail:sender:set` and `:removed`, audited.

### 7.3 Resolution

For an application, a client (or none) and a code (`default` when the item names none), at send time:

1. the client's sender of that code, when its domain is `VERIFIED`;
2. otherwise the platform sender of that code (no client), when its domain is `VERIFIED`;
3. otherwise, for `default` only, `{applicationCode}@{FC_MAIL_PLATFORM_DOMAIN}` when that platform
   domain is registered and `VERIFIED` (the platform's domain with a local part per application).

At ingest an item is `SENDER_NOT_FOUND` when no sender row of the code exists for the application
(for the client or the platform) and it is not `default` with `FC_MAIL_PLATFORM_DOMAIN` set. A sender
that exists but does not resolve at send time (no verified domain) keeps the delivery waiting until it
expires, with `last_error` `SENDER_UNVERIFIED`. An application never writes a `From` address.

## 8. Provider callbacks

Public routes, no platform credential: each is authenticated by the provider's signature, refused
with `401` before anything is read when it does not verify. A callback names a delivery by the
`fc_delivery_id` the send attached (SendGrid's `custom_args`, SES's tags) and, failing that, by the
provider's message id. A callback for a delivery the record does not hold (dropped by retention, or
the sandbox's catch-all copy) is counted and acknowledged.

### 8.1 SendGrid: `POST /api/mail/providers/sendgrid/events`

The signed Event Webhook: ECDSA P-256 over SHA-256 of the `X-Twilio-Email-Event-Webhook-Timestamp`
header followed by the raw body, the signature (ASN.1 DER, base64) in
`X-Twilio-Email-Event-Webhook-Signature`, the public key `FC_MAIL_SENDGRID_WEBHOOK_PUBLIC_KEY`
(base64 of the DER key SendGrid shows). A timestamp more than 10 minutes from the platform's clock is
refused. Without the key configured the route answers `404`. Events: `delivered` to `DELIVERED`;
`bounce` (`type` `bounce`) to `BOUNCED` permanent and `blocked` to `BOUNCED` not permanent; `dropped`
to `BOUNCED` permanent (SendGrid will not send to it); `spamreport` to `COMPLAINED`; `processed`,
`deferred`, `open`, `click`, `unsubscribe` and others are acknowledged and ignored.

### 8.2 SES through SNS: `POST /api/mail/providers/ses/notifications`

The body is an SNS message. Its signature is verified (`SignatureVersion` 1, SHA-1, or 2, SHA-256,
RSA PKCS#1 v1.5, over the canonical string of the message type's fields) with the certificate at
`SigningCertURL`, which must be `https` on a host `sns.{region}.amazonaws.com` (or
`sns.{region}.amazonaws.com.cn`) and is cached by URL. `TopicArn` must be one of
`FC_MAIL_SES_SNS_TOPIC_ARNS`. A verified `SubscriptionConfirmation` is confirmed by a `GET` of its
`SubscribeURL` (same host rule). A `Notification`'s `Message` is the SES event: `Delivery` to
`DELIVERED`; `Bounce` to `BOUNCED`, permanent when `bounceType` is `Permanent`; `Complaint` to
`COMPLAINED`; `Reject` to `BOUNCED` not permanent; `Send`, `DeliveryDelay` and others are
acknowledged and ignored. Each named recipient of the event is matched to its delivery.

### 8.3 What an outcome does

In one transaction: the delivery's state and its instant (a state never moves back: a `delivered`
after a `bounced` is recorded in nothing but the metric), a hard bounce or a complaint adds the
address to the client's suppression list, and the outcome event is written (section 9). A callback
delivered twice writes one outcome.

## 9. Outcome events (contract section 9)

Written by the platform's sink in the transaction that records the outcome, **addressed to the
sending application** (`audience_application_code`) and **for the mail's client** (`client_id`, so
the dispatch job carries `X-FlowCatalyst-Client` and the framework's handler runs in that client's
context). No audit row: the record is the delivery. Source `platform:mail`, subject
`platform.mail.delivery.{deliveryId}`, message group `platform:mail:message:{messageId}` (a
delivery's outcomes reach a subscription in order), correlation id the message's.

| Event type | When | Data (the framework's member names) |
|---|---|---|
| `platform:mail:delivery:sent` | a provider accepted the copy | `messageId`, `type`, `reference`, `clientCode`, `recipient` |
| `platform:mail:delivery:delivered` | a callback says delivered | the same |
| `platform:mail:delivery:bounced` | a callback says bounced, or the provider refused at send | the same and `permanent` |
| `platform:mail:delivery:complained` | a callback says complained | the same |
| `platform:mail:delivery:dropped` | a control dropped it | the same and `reason` (`REPEAT`, `SUPPRESSED`, `RECIPIENT_LIMITED`, `LIMITED`, `SANDBOXED`, `EXPIRED`) |
| `platform:mail:type:paused` | an operator or a surge paused a type | `type`, `clientCode` (absent for every client) |
| `platform:mail:type:resumed` | an operator resumed a type | the same |

`reference` and `clientCode` are left out when the mail has none; `clientCode` is the client's
identifier. `recipient` is the address in clear (ruling 9), held in the event store for its
retention. The seven types are already the bindable ones (`internal/platform/platformevents`,
decision D9); they are catalogued with their schemas like every platform event. The other mail
events of this spec (`platform:mail:types:synced`, `:type:updated`, `:limit:*`,
`:application:*`, `:suppression:removed`, `:domain:*`, `:sender:*`, `:settings:updated`) are not
addressed and no application receives them.

The sink gains two optional interfaces: an event that names a client (`EventClientID()`) is written
with it, and the sender writes events through `Sink.WriteEventTx(ctx, pgx.Tx, event)` (an event and
its addressed copies, no audit row) because a delivery's outcome is not a use case.

## 10. Permissions and role seeds

| Permission | Held by | Gate |
|---|---|---|
| `platform:messaging:batch:mail-write` | `platform:application-service` | `POST /api/mail/batch` |
| `platform:application-service:mail-types:sync` | `platform:application-service` | the mail-type sync |
| `platform:admin:mail:view` | super-admin (listed) | the operator's reads |
| `platform:admin:mail:manage` | super-admin (listed) | every operator write: type settings, limits, pauses, domains, senders, suppressions, settings |

Operator routes require anchor scope; writes are a person's acts (a service account is refused
whatever role it holds), as metering's quotas. Existing deployments get the application-service
grants from a migration (the seeder never rewrites an existing role).

## 11. Console

A **Mail** section: **Types** (by application: code, name, essential, the repeat window declared and
in force, paused; set the settings, pause and resume), **Limits** (list, set, remove), **Pauses**
(the current pauses, surges marked; pause an application or an application and client; resume),
**Senders** (domains with their status and the DNS records to publish, check, add, remove; senders by
application and client), **Suppressions** (search by client and address, remove), **Deliveries**
(search by application, client, type, reference, recipient and outcome; a delivery's message and
outcomes, the bodies while they are kept).

## 12. The record's retention

`mail_messages` and `mail_deliveries` join the partition manager with
**`FC_MAIL_RETENTION_DAYS`, default 400** (at least 31): the contract keeps the record "as the
platform's audit data is", and the audit log is kept; 400 days matches metering's ledger, so a
statement's mail lines can be checked against the deliveries. The migration creates the previous,
current and next three months.

**Bodies** are removed after `FC_MAIL_BODY_RETENTION_DAYS` (default 7; `0` keeps none once sent):
the maintenance pass (hourly, on the leader) sets `text_body`, `html_body` and `headers` to null and
`bodies_removed_at` for messages older than that whose deliveries are all final, in batches of 1,000.
A body still needed by a held or pending delivery is kept until the delivery ends.

## 13. Metrics

In a registry of the mail package's own, mounted on the platform's metrics listener. Labels never
carry an address, a subject, a reference or a client.

| Series | Meaning |
|---|---|
| `fc_mail_ingest_items_total{application,result}` | ingested items by result code |
| `fc_mail_ingest_rejected_total{application,code}` | whole-batch `429`s |
| `fc_mail_deliveries_total{application,outcome}` | outcomes (`sent`, `delivered`, `bounced`, `complained`, `dropped_{reason}`) |
| `fc_mail_provider_sends_total{provider,result}` | provider attempts (`sent`, `transient`, `unusable`, `refused`) |
| `fc_mail_provider_send_seconds{provider}` | send latency |
| `fc_mail_callbacks_total{provider,result}` | callbacks (`applied`, `ignored`, `unknown`, `invalid_signature`) |
| `fc_mail_surge_pauses_total{application}` | surge pauses |
| `fc_mail_due` | deliveries due and not yet decided, at the last pass |

## 14. Not in this version

The framework's admin read endpoints (contract item 8; the admin section is a later slice); a `MAIL`
builder in the platform's SDKs; an operator's own suppression entry (only bounces and complaints add
one); Postmark (the owner named SendGrid, SES and SMTP); reading SMTP bounce mail; per-application
surge thresholds; the document-link route of the contract's ruling 12 (the framework's, not
specified).

## 15. Decisions for the owner

**Confirmed by the owner, 2026-12-04: every decision of this section as written.**

Each is the specification's choice where the contract leaves one open.

1. **Result shape.** The contract's codes travel in `code` beside the processor's `status`, as for
   `PUSH` and `USAGE`; a `DUPLICATE` answers the first message's id in `id`.
2. **One provider call per delivery.** Controls, failover and outcomes are per delivery. SES and
   SMTP keep the message's `To` and `Cc` headers on every copy; a SendGrid copy shows only its own
   recipient in `To` (SendGrid builds the headers from its personalization).
3. **Platform meters, one per mail type** (5.6): the limits count on metering's counters (contract
   section 12 item 4: mail builds no counter of its own), and each client's statement shows its mail
   deliveries per type under the `platform` application. This answers metering decision 12: mail
   declares the platform's first meters.
4. **Every limit is per client**; a mail with no client is subject to no limit, only to the other
   controls. A limit row with no client applies to every client, each counted on its own; a client's
   own row wins over it.
5. **The per-recipient cap and repeat protection count from the record** (indexed lookups of
   `mail_deliveries` under the client's lock), because an address is not a meter dimension and must
   not be a counter label.
6. **Decisions are serialised per client** by a transaction advisory lock; the sender loop runs on
   the stream leader, and the lock keeps a handover correct.
7. **A send is at least once**: a process that dies between the provider's answer and the outcome's
   commit leaves a lease that runs out, and the copy is sent again.
8. **Counted when handed to a provider**, once per delivery even when it is retried; a dropped or
   held delivery is not counted.
9. **Expiry.** A delivery expires at the message's `expiresAt`, else 24 hours after ingest, capped
   at `FC_MAIL_MAX_HOLD` (7 days); a provider outage longer than that ends in `EXPIRED` too.
10. **A sender that does not resolve waits** (`SENDER_UNVERIFIED`) rather than failing: a domain
    being verified should not lose mail; the expiry bounds it.
11. **Provider refusals at send** (an SMTP `5xx` to the recipient, a SendGrid `400` naming it, an
    SES rejection of the recipient) are `bounced` permanent and suppress the address; SendGrid's
    `dropped` is `bounced` permanent; SendGrid's `blocked` and SES's `Reject` are `bounced` not
    permanent and suppress nothing.
12. **The sandbox's environment marker** is a new setting, `FC_MAIL_ENVIRONMENT` (the platform has
    no environment marker today); a redirected copy is still `dropped` `SANDBOXED`.
13. **The log provider** is allowed only with `FC_MAIL_ENVIRONMENT=non-production`.
14. **No providers configured** accepts mail and holds it (then `EXPIRED`), with a WARN at start-up,
    so a platform without mail still boots.
15. **Unlisted mail types are kept** by a sync (`deleted` is 0).
16. **Retention** 400 days for the record (the audit log is kept indefinitely; a partitioned record
    needs a number); bodies 7 days.
17. **Operator acts are a person's**, anchor only, as metering's quotas; the application-service role
    holds no `platform:admin:mail:*` permission.
18. **Domain verification** needs the platform's ownership TXT record and at least one provider's
    verification; SMTP counts as verified for any domain.
19. **Ingest rate** default 50 messages a second, burst 500, per application and per process.
20. **The sender's maintenance pass** (hourly on the leader) prunes `mail_ingest_keys` after 7 days
    (in batches of 5,000), removes bodies (batches of 1,000) and checks unverified domains. Expired
    leases are released on **every pass**, not hourly (amended while building: a delivery whose
    process died should not wait up to an hour more than its lease).
21. **The surge pause applies to client mail only**: the comparison is per client, and a mail with
    no client has no counter to compare (decision 4). A platform-wide flood of client-less mail is
    bounded by the ingest rate and the per-recipient cap.
22. **A domain check that does not verify it is an event of its own**,
    `platform:mail:domain:checked` (with `status`), so a manual check is audited whether or not it
    succeeds; `:verified` is written once, when the domain becomes `VERIFIED`.
23. **`POST /api/mail/batch` is an application operation** in the SDK classification (the
    framework calls it with the application's service account), and the operator routes are admin
    operations under the tag `mail`.
24. **An SES rejection that quotes the sender** (`MessageRejected` naming the `From` address or its
    identity) is not a refusal of the recipient: the provider is unusable for the copy
    (`SES_SENDER_REJECTED`), the next provider is tried, and nothing is suppressed.
25. **A copy the MIME builder refuses** (a header that would not be safe) makes the provider unusable
    for it (`MAIL_MIME_INVALID`); ingest's checks make it unreachable in practice.
26. **The SMTP provider's message id** is the copy's `Message-ID` header without its angle
    brackets; an SMTP server sends no callbacks, so an SMTP delivery ends at `SENT`.
27. **The pause routes answer the pause's id** (`{id}`), which the resume route takes.

## 16. The Java platform

The Java port (`flowcatalyst-javalin`) runs beside Go on the shared database (owner, 2026-12-04).

- **It mirrors the migrations** of this spec statement for statement as Flyway migrations (the
  next free `V` numbers), so either platform may run them first (`docs/large-table-schema-changes.md`
  rule 6).
- **The fan-out needs nothing new**: the outcome events use the audience column and the client
  column that the Java fan-out already reads (`Subscription#matchesAudience`, decision D9).
- **It does not ingest, send or receive callbacks.** A `MAIL` batch must reach a Go instance: a
  deployment that routes `/api/*` to Java instances routes `/api/mail/*` and
  `/api/applications/*/mail-types/sync` to Go. The Go release does not wait for Java; Java must not
  be the only API while applications send mail.

## Build status

Written before the code; built on branch `platform/mail` (2026-12-04).

| Part | State |
|---|---|
| The `MAIL` item type (`internal/common/outbox.go`) | built |
| Migrations 151 to 155 (`mail_types`, the application-service grants, `mail_domains` and `mail_senders`, the record, the controls) | built |
| The mail-type sync and the platform meter per type | built |
| Providers: SendGrid, SES (v2, the role's credentials), SMTP (TLS required), log; failover | built |
| Ingest, the controls, the sender loop, callbacks (SendGrid signed webhook, SES through SNS) | built |
| Outcome and pause events addressed to the application, for the mail's client | built |
| Operator routes, console pages, metrics, retention through the partition manager | built |
| Java mirror of the migrations (`flowcatalyst-javalin` V52 to V56) | built, branch `platform/mail` there |
| Not built: section 14 | |
