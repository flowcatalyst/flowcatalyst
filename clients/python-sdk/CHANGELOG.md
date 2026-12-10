# Changelog

Notable changes to the `flowcatalyst` Python SDK.

## Unreleased

Additive: new parameters are keyword-only with defaults, so existing calls are unchanged.

### Webhooks (`flowcatalyst.webhook`)
- New `verify_delivery_signature(raw_body, signature, timestamp, secret, *, tolerance_seconds=300,
  now=None)` and the boolean `check_delivery_signature(...)`: HMAC-SHA256 hex over
  `timestamp + raw body` (headers `X-FlowCatalyst-Signature` / `X-FlowCatalyst-Timestamp`),
  constant-time compare, 300 s replay window, 60 s future grace, ISO 8601 or Unix-seconds
  timestamps, case-insensitive hex. Failures raise `WebhookSignatureError(code, message)` with the
  same codes as the TypeScript and Java SDKs (`WebhookSignatureErrorCode`; the opt-in bearer gate
  is `expected_bearer_token=` / `authorization=`). `SIGNING_SECRET_ENV_VAR` is
  `FLOWCATALYST_SIGNING_SECRET`. Held to the shared vectors in
  `clients/rust-sdk/tests/fixtures/wire/webhook-signatures.json`.
- New `Delivery[T]` (pydantic; snake_case attributes, camelCase wire names) and
  `parse_delivery(raw_body, data_type=None)` for the envelope the platform POSTs to a subscription
  endpoint: `id` (the idempotency key, the same on every retry), `type`, `attemptNumber`, and the
  optional `time`, `dataContentType`, `source`, `subject`, `correlationId`, `messageGroup`,
  `clientId`, `clientCode`, `data`. Unknown members are ignored, `null` counts as absent, and
  `data_type` (a pydantic model, dataclass, `list[...]` ...) validates `data`. Every failure is a
  `DeliveryParseError`. A data-only subscription's body has no envelope; do not use
  `parse_delivery` for it.
- `Delivery.context_data`: the envelope's `contextData` (the event's context data, or a directly
  created dispatch job's metadata) as a tuple of the new `ContextEntry(key, value)`, in the order
  sent; empty when absent (a platform older than 2026-12-10) or `null`, and left out of
  `model_dump()` when empty. `Delivery.context_value(key)` returns the first entry's value or
  `None`. A malformed `contextData` is a `DeliveryParseError`.

### Outbox (`flowcatalyst.outbox`)
- `CreateEventDto` and `CreateAuditLogDto` leave `clientCode` out when it is `_platform`: it is no
  client's identifier, and the platform skipped or refused such rows (the framework's write-path
  contract, section 7, 2026-12-10).
- New transactional outbox writers: `CreateEventDto`, `CreateDispatchJobDto`, `CreateAuditLogDto`
  (immutable, `with_*` builders, qualified-code validation), `OutboxManager` and
  `AsyncOutboxManager`, and the drivers `DbApiOutboxDriver(conn, "postgres" | "mysql")` and
  `AsyncDbApiOutboxDriver` for psycopg 3, PyMySQL, mysqlclient and aiomysql-style connections. The
  driver writes on the connection you pass and never commits, so the row joins your transaction.
  No database driver is a dependency; install the one you use. `CREATE_TABLE_POSTGRES` /
  `CREATE_TABLE_MYSQL` hold the table DDL.
- Event `data` takes any JSON value. A dict or list is written as a string holding the encoded
  JSON (`"data":"{\"a\":1}"`, as the TypeScript SDK does); a str, number, bool or `None` is written
  as the JSON value itself (`"data":"hello"`, `"data":42`), because the platform unwraps only an
  encoded object or array. Known cost: a str whose text is a JSON object or array arrives as that
  object. Values `json` cannot encode (and NaN/Infinity) raise `ValueError` when the DTO is created.
- Row ids are TSIDs (the Go SDK's layout: Unix-epoch milliseconds, a 12-bit sequence above 10
  random bits, strictly increasing in a process); `deduplicationId` defaults to the row id.
- Dispatch jobs: `CreateDispatchJobDto.of(code, target_url)` is the Java/Go entry point (kind
  `TASK`, source the code's application segment, payload `{}` as `application/json`,
  `data_only` False, no timeout or retries unless set, a `{application}:{rest}` code) with the
  full set of withers: `with_id`, `with_kind`, `with_source`, `with_payload(text, content_type)`,
  `with_json_payload`, `with_platform_client_id` (written as `clientId`), `with_client_code`,
  `with_subscription_id`, `with_service_account_id`, `with_dispatch_pool_id`, `with_descriptor`.
  `CreateDispatchJobDto.create(...)` and its defaults (`data_only` True, timeout 30, retries 5,
  four-segment code) are unchanged. New `validate()` (the Java/Go messages) is called by the
  managers before a job is written; a job's id, when set, is the row id, otherwise the row's TSID
  is written as the job `id`. Payload members are written in the framework's order. New
  `DispatchKind` type.
- Not included: PUSH rows.
- Held to the shared outbox vector (`pkg/fcsdk/outbox/testdata/conformance/outbox.json`) for
  EVENT, DISPATCH_JOB and AUDIT_LOG rows (exact payload text), and its invalid dispatch jobs.
- A Postgres integration test (`tests/test_outbox_postgres_integration.py`, marker `integration`)
  runs against a throwaway cluster when a Postgres server install and psycopg 3 are available
  (`FC_TEST_PG_BIN` names the `bin` directory); it skips otherwise.

### Retries
- Fix: a request that is not idempotent (a POST not marked `idempotent=True`) is no longer sent
  again after a 502, 503 or 504. Before, every status in `RetryPolicy.retry_statuses` was retried
  for any method, so a POST the platform had committed but whose answer the gateway lost was sent
  twice (a create could duplicate; a provisioning is refused 409 on the repeat and its one-time
  secrets are lost). 408, 425 and 429 are still retried for every request, and 502/503/504 for
  idempotent ones; a status of 500 or above that a policy adds to `retry_statuses` is retried
  only for idempotent requests. `RetryPolicy`'s names and defaults are unchanged.
- New `OutcomeUnknownError` (exported from `flowcatalyst`), raised instead of retrying when a
  request that is not idempotent got 502/503/504, or failed in transport after it may have been
  sent (reset, read or write timeout, the overall deadline while it was on the wire). It carries
  `method`, `path`, `status`, `body` and `cause`, and says the request may have been applied and
  was not repeated. The instance raised is also a `ServerError` (gateway status), a
  `RequestTimeoutError` (a timeout) or a `NetworkError` (another transport failure), so the
  `except` clauses that caught those before still catch it. How to adapt: catch
  `OutcomeUnknownError` before those, read the state (look the record up), then decide whether to
  send the request again.
- A DELETE answered 404 on a retry after an unknown outcome (a 502/503/504 or a failure after
  sending) now succeeds: `Transport.request` returns an empty 204 response, and the resources'
  `delete` methods return `None` as before. A 404 on the first attempt is still `NotFoundError`.
- `ingestions.pause`, `resume`, `make_version_live` and `ingestion_sets.release` are no longer
  marked idempotent: after a gateway status or a failure after sending they raise
  `OutcomeUnknownError` instead of being sent again. The roles sync and the token request stay
  marked.
- `httpx.UnsupportedProtocol` (a base URL with a scheme httpx cannot send) counts as nothing
  sent.

### Ingestions
- New `SignatureVerification` (`flowcatalyst.models.ingestion`; with the `SignatureFormat` and
  `SignaturePolicy` literals) and `signature_verification` on `IngestionDefinition`, `Ingestion`
  (and its `definition`), `IngestionVersion` and `ApplyIngestionSetItem`: the platform's
  `signatureVerification` (fcsig-v1, cms or pgp), which these models refused or dropped before.
- `Ingestion` gains `notices` (undismissed notices; 0 when an older platform omits it),
  `latest_notice`, `latest_notice_at`, `warnings` and `save` (`IngestionSaveOutcome`: `outcome`
  `SAVED | MADE_LIVE | DRAFT | DRAFT_EXISTS | UNCHANGED`, `version`, `awaiting_promote`,
  `message`). Without the promote permission a create or update saves a draft
  (`save.outcome == "DRAFT"`).
- `IngestionVersion` gains `draft`, `digest` and `save`; `IngestionFailure` gains `category`
  (`payload | rejected`), `created_at`, `dismissed_at` and `dismissed_by`.
- `failures()` / `iter_failures()` take `category` and `undismissed`; new `dismiss_failure(id,
  failure_id)` and `secrets(id)` (`IngestionSecretList`: bound names and each runtime's last
  fetch, never a value). The blocking facade has the same.
- `SftpSource.accept_any_host_key`.
- `Target` gains `kind` (`TargetKind`: `DISPATCH_JOB` | `EVENT`), `data_only` and `wrap_non_json`;
  `target_url`, `pool` and `mode` are now optional (an `EVENT` target has none of them).
  `HttpSource` gains `accept` (`Accept`: `content_types`, `body`).

### Platform config
- `set`, `delete` and `reveal_secret` take `on_behalf_of`, sent as `X-On-Behalf-Of`
  (`ON_BEHALF_OF_HEADER`); `Transport.request` takes extra `headers`.
- `ConfigProperty.client_identifier` (the client's identifier beside the stored `client_id`).
- Docs: writing `***` or an empty value to a SECRET is refused (`SECRET_VALUE_MASKED` /
  `SECRET_VALUE_REQUIRED`).
