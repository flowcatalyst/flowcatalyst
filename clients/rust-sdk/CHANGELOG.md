# Changelog

All notable changes to `flowcatalyst-sdk` (Rust). Versions are tagged
`rust-sdk/vX.Y.Z` in the platform repository.

## 0.3.0

- Subscription and connection states (platform, 2026-12-10): `subscriptions().pause` now holds the subscription: dispatch jobs are still created for its events and wait, pending, until `resume`. What pause did before (no jobs are made) is now `subscriptions().disable`, and the platform migrates existing `PAUSED` subscriptions to `DISABLED`. New `subscriptions().disable` / `enable` (`Result<(), ClientError>`, the platform answers 204) and `connections().disable` / `enable` (return the `ConnectionResponse`, like `pause` / `activate`): a `DISABLED` connection's subscriptions create no jobs and a new dispatch job naming it is refused with 409 `CONNECTION_DISABLED`. `resume` refuses a `DISABLED` subscription (`SUBSCRIPTION_DISABLED`) and `enable` a `PAUSED` one (`SUBSCRIPTION_PAUSED`); likewise `activate` / `enable` on connections (`CONNECTION_DISABLED`, `CONNECTION_PAUSED`). `UpdateConnectionRequest.status` may be `DISABLED`. Needs a platform with these routes.
- Behaviour change (outbox): `CreateEventDto` and `CreateAuditLogDto` leave `clientCode` out of the payload when it is `_platform` (`outbox::push::PLATFORM_CLIENT_CODE`), as dispatch jobs and pushes already did: it is no client's identifier, and the platform skipped or refused such rows (the framework's write-path contract, section 7, 2026-12-10). The pinned `tests/fixtures/push/outbox-push.json` is the framework's again.

## 0.2.0

The first tagged version (`rust-sdk/v0.2.0`); 0.1.0 was never tagged.

- Fix (retries): a `POST` is no longer sent again after a `502`, `503` or `504`, or after a transport failure once it may have been sent (reset, end of stream, timeout). Before, every request was retried on `502/503/504` and on a timeout, so a `POST` the platform had committed but whose answer the gateway lost was sent twice: `applications().provision_service_account` was then refused `409 ALREADY_PROVISIONED` and its one-time secrets were lost, and a create could make a duplicate. The rule now: `408`, `429` and a failure to connect (nothing sent) are retried for every request; `502/503/504` and failures after sending are retried only for a repeatable request, which is `GET`, `HEAD`, `OPTIONS`, `PUT`, `DELETE` and the `POST`s the SDK marks repeatable (every definition sync: the `roles`, `event_types`, `subscriptions`, `connections`, `dispatch_pools`, `principals`, `processes`, `scheduled_jobs`, `openapi`, `push` and `docs` `sync`, which the platform applies as one idempotent batch, and the router's read-only `in_pipeline_batch`). `500` is still never retried. `with_retry` keeps its name, defaults and meaning; `0` still turns retrying off.
- New `ClientError::OutcomeUnknown { method, url, status, body, source }`, returned when a request that is not repeatable failed that way: the platform may have applied it, and it was not repeated. `status` is the gateway status (`None` when no answer arrived; the status whose body could not be read when that was the failure), `source` the transport error when there was one; `ClientError::is_outcome_unknown()` tests for it and `status()` returns its status. How to adapt: on `OutcomeUnknown`, read the state before deciding to send the request again (after a provisioning, `applications().get_service_account(id)`; after a create, look the record up by its code). `ClientError` is `#[non_exhaustive]`, so a `match` on it already has a wildcard arm and keeps compiling; add an `OutcomeUnknown` arm where it needs handling of its own.
- A `DELETE` that answers `404` on a retry after an unknown outcome (a `502/503/504` or a failure after sending) now succeeds with no body: the first attempt most likely removed it. A `404` on the first attempt is still `ClientError::Api { status: 404, .. }`. `roles().revoke_permission`, the one `DELETE` that decodes a body, fails with `ClientError::Decode` in that case instead.
- Fix: `applications().get_service_account(id)` is one call of `GET /api/applications/{id}/service-account`. It read the application and then `GET /api/service-accounts/{serviceAccountId}`, but the application's `serviceAccountId` is the id of the account's service principal, not of the service account, so against the platform it always answered `404`. An unknown application, or one without a service account, is `ClientError::Api { status: 404, .. }`. Needs a platform that serves the route.

- `ApplicationServiceAccountCredentials` (the answer to `applications().provision_service_account`) gains `webhook: Option<ServiceAccountWebhookCredentials>`: the provisioned account's webhook auth token and signing secret, shown once, as the service-account create response carries them. `None` from a platform that predates it.

- Security (L14): `TokenValidator` forces at most ONE JWKS refetch per issuer per 60 seconds for a token whose `kid` is not in the cached set (`JwksCache::get_jwks_for_unknown_kid`, interval via `JwksCache::with_forced_refetch_interval`). Inside the window an unknown `kid` is refused with no network call; a failed refetch keeps the previously cached key set until its normal expiry. Consequence: a token signed by a key rotated in within the last 60 seconds is refused until the window passes.

- Fix: `OutboxManager` writes an event's `deduplicationId` as the outbox row id unless `CreateEventDto::deduplication_id` sets one, so a batch the outbox processor sends again no longer creates duplicate events (as the Go and Java SDKs do). New `CreateEventDto::to_payload_for_row(row_id)`; `to_payload()` is unchanged.

First version, seeded from `flowcatalyst-rust/crates/fc-sdk` with the wire
shapes fixed to the platform contract. The README lists every change from
fc-sdk and the wire-contract ambiguities found. Summary:

### Ingestions
- `Target` gains `kind` (`TargetKind::{DispatchJob, Event}`), `data_only` and `wrap_non_json`;
  `target_url`, `pool` and `mode` are now `Option` (an `EVENT` target has none of them).
  `Source::Http` gains `accept` (`SourceAccept`, `AcceptBody`).
- `ingestions()` resource: CRUD, `pause`/`resume`, versions (`list_versions`,
  `save_version`, `make_version_live`), `definition` (the YAML file as text),
  `list_history`, `list_failures`, `list_source_kinds`, connection tests
  (`test_connection`, `get_test`) and sets (`apply_set` with `dry_run`,
  `list_sets`, `list_set_applies`, `get_set_apply`, `reapply_set`,
  `release_set`). `dryRun`, filters and cursors are sent only when given.
- `Source`, `Split`, `HttpAuth`, `ApiAuth`, `DatabaseTrack` and `PollResults`
  are tagged enums on `kind`; a runtime extension's kind (and `camel-route`) is
  `Source::Custom { kind_type, settings }`. Secrets are `SecretRef` names only.
- The runtime operations (`/api/ingestion-runtime/v1/*`) are not in this SDK.
- Drafts, notices and secrets: `IngestionResponse` gains `notices`,
  `latest_notice`, `latest_notice_at`, `warnings` and `save`
  (`IngestionSaveOutcome`: `outcome` SAVED | MADE_LIVE | DRAFT | DRAFT_EXISTS
  | UNCHANGED, `version`, `awaiting_promote`, `message`);
  `IngestionVersionResponse` gains `draft`, `digest` and `save`;
  `IngestionFailureResponse` gains `category` (payload | rejected),
  `created_at`, `dismissed_at` and `dismissed_by`. New `dismiss_failure(id,
  failure_id)` and `list_secrets(id)` (names and each runtime's last fetch,
  never a value). Without promote a create or update saves a draft.
- **Breaking** (against the earlier draft of this version):
  `list_failures(id, after, limit)` is now `list_failures(id,
  &ListIngestionFailuresQuery)` (`after`, `limit`, `category`, `undismissed`;
  `Default` for none), as the Go SDK's `Failures` takes filters; and
  `Source::Sftp` gains `accept_any_host_key: bool` (struct literals must name
  it; it is omitted from the wire when false).

### Platform config
- `platform_config()` resource: `list`, `get`, `set`, `delete` and
  `reveal_secret(app, section, property, client_id)`. `SECRET` properties come
  back as `"***"` from list/get/set; `reveal_secret` (`GET
  /api/config/{app}/{section}/{property}/secret`) is the only way to read the
  plaintext. It is audited server-side, never cached by the SDK, and returns a
  `SecretValue` that prints `***` in `Debug`/`Display` (`expose()` reads it).
  Errors: 403, 404, 400 `NOT_A_SECRET`. Reveal needs
  `platform:admin:config:reveal` or `platform:application-service:config:reveal`
  (an application's service account is confined to its own applications and
  the clients it is linked to); being the application's own service account
  is not enough.
- `platform_config().on_behalf_of(who)` makes set, delete and reveal send
  `X-On-Behalf-Of` (`ON_BEHALF_OF_HEADER`), recorded in the audit row; a value
  that cannot be a header is `ClientError::InvalidHeader` (new variant) before
  anything is sent. `ConfigResponse` gains `client_identifier`. Writing `***`
  or an empty value to a SECRET is refused (`400 SECRET_VALUE_MASKED` /
  `SECRET_VALUE_REQUIRED`).

### Outbox
- `outbox_messages` DDL is the Java SDK's migration byte for byte (PostgreSQL
  and MySQL); payload bound as `TEXT`, `status` as `SMALLINT`.
- Dispatch jobs are the platform's batch item: `metadata` as a key/value
  array, ignored fields never written, numbers only when set (at least 1),
  validated builder (`DispatchJob::builder`), job id = row id.
- Events in the Java SDK's key order with `clientCode`; four-segment type
  required; `data` must be an object.
- Audit entries require `principalId`; `applicationCode`, `clientCode` added;
  operation data redacted with the shared vectors.
- `OutboxManager::prepare_*` + `PgOutboxDriver::insert_in` /
  `MySqlOutboxDriver::insert_in` for the caller's transaction.

### Webhooks
- Java SDK rules: fail closed on an empty secret, case-insensitive hex, digits
  only for Unix seconds, 300 s / 60 s window, optional bearer gate; Java's
  refusal codes. `MediationResponse`, `parse_client_header`.

### TSIDs
- OS randomness; 65-bit strings refused; `Tsid` newtype.

### Client
- `TokenSource`: `StaticToken`, `ClientCredentials` (cached, single-flight,
  refreshed once on `401`).
- Retries on `408/429` and connection failures with backoff, and on
  `502/503/504` and failures after sending for repeatable requests only.
- `ClientError::Api` carries the `{error, message}` envelope.
- Path segments percent-encoded.
- `connections().create/pause/activate` return the record; app-owned
  connections (`applicationCode`); connections and docs sync endpoints;
  application `website`/`logo`/`logoMimeType`/`hasLoginClient`.
- Removed `applications().update_client_config` (no such route on the Go
  platform) and `event_types().archive` (sent a hard delete).

### Definition sync
- Category order: roles, event types, dispatch pools, connections,
  subscriptions, processes, scheduled jobs, principals, OpenAPI, docs (pools
  before subscriptions so a new pool reference resolves on the first sync).
- New connections and docs categories; subscriptions carry `connectionCode`,
  `sharedConnection` and the request `clientId`; subscriptions are not sent
  when the connections category failed.
- Local checks before any request (the category fails, naming the values):
  duplicate codes/names, event-type codes (four segments, first = the
  application), role permissions outside the application (also lowercased),
  subscription targets (absolute http(s), path targets resolved against
  `with_subscription_target_base_url`), `sharedConnection` without
  `connectionCode`, scheduled-job crons that are not 6-field seconds-first,
  docs slugs.
- Scheduled jobs grouped per `client_id`, one request per group;
  `synced_codes` excludes archived codes.
- Principal role names without `app:` are prefixed with the application
  (the Go platform stores names verbatim).
- `SyncResult` is `#[must_use]`; `into_result()` turns any failed category
  into a `DefinitionSyncError` carrying the whole result.

### Auth
- `aud` string or array; `nbf`, `jti`, `name` optional; `azp`.
- Unknown `kid`: one JWKS refetch, then refused (no fallback key).
- Full percent-encoding of OAuth query parameters; secrets redacted in
  `Debug`; `tracing` and `rand` dependencies dropped.
