# FlowCatalyst Python SDK

Async-first Python client for the FlowCatalyst platform. Design and plan:
`docs/sdk-audit-and-python-sdk.md` (Part B). **Not published**; nothing here is released or tagged.

Two distributions in a uv workspace:

| Distribution | Import | State |
|---|---|---|
| `flowcatalyst` | `flowcatalyst` | M0 built (below) |
| `flowcatalyst-fastapi` | `flowcatalyst_fastapi` | placeholder (pyproject + empty package); arrives with M4 |

## Platform token verification

This SDK has no verifier for platform access or ID tokens; it only obtains tokens (client credentials)
and verifies webhook signatures. It does not verify RS256, EdDSA or ML-DSA-65 tokens.

## What M0 covers

The core transport and auth layer (the plan's M1 content, built first because the platform
prerequisites in the plan's table were assigned to another agent).

* `FlowCatalyst` (async, `httpx.AsyncClient`, pydantic v2) and `FlowCatalystSync` (blocking facade
  that runs the same async client on a private loop thread).
* Retries: 3 attempts; full-jitter backoff (base 100 ms, cap 5 s); `Retry-After` (seconds or HTTP
  date, capped at 30 s); timeouts connect 5 s / read 30 s / overall 60 s, overridable per call.
  Whether a request is sent again depends on whether it is idempotent: GET, HEAD, OPTIONS, PUT
  and DELETE are, and a POST is only when its call marks it `idempotent=True` (the SDK marks the
  roles sync and the token request; `Transport.request(..., idempotent=True)` for a custom call
  you know the platform treats as safe to repeat).

  | What happened | Idempotent | Not idempotent (any other POST) |
  |---|---|---|
  | 408, 425, 429 (refused before it was processed) | retried | retried |
  | could not connect (nothing was sent) | retried | retried |
  | 502, 503, 504 | retried | not repeated: `OutcomeUnknownError` |
  | reset, read timeout, the overall deadline after it was sent | retried | not repeated: `OutcomeUnknownError` |
  | 500 and every other status | not retried (500 opt-in via `RetryPolicy(retry_server_error=True)`, idempotent only) | not retried |

  `OutcomeUnknownError` means the platform may have applied the request and the SDK did not send
  it again; it carries `method`, `path`, `status` (the gateway status, `None` for a transport
  failure), `body` and `cause`. It is also a `ServerError` (gateway status), a
  `RequestTimeoutError` or a `NetworkError` (transport), so existing `except` clauses still catch
  it; catch `OutcomeUnknownError` first, then read the state before sending again. A DELETE
  answered 404 on a retry after an unknown outcome has succeeded (the first attempt most likely
  deleted it); a 404 on the first attempt is still `NotFoundError`.
* One error taxonomy (`FlowCatalystError` and subclasses); no `httpx` exception escapes.
* `ClientCredentialsTokenProvider`: cached, single-flight, refreshes 60 s early; one
  refresh-and-retry on 401, then `AuthError`.
* `metadata_to_wire()`: array of `{key, value}` on the wire, accepts a mapping.
* `Settings.from_env()` with an explicit prefix and variable names.
* One operation, to exercise the stack and the contract test: `fc.sync.roles(app_code, roles,
  remove_unlisted=False)` (`POST /api/applications/{appCode}/roles/sync`).
* No use-case envelope, no admin client, no generated client.

```python
from flowcatalyst import FlowCatalyst, ClientCredentials, SyncRole

async with FlowCatalyst(
    "https://platform.example", credentials=ClientCredentials(id_, secret)
) as fc:
    result = await fc.sync.roles("agent-planner", [SyncRole(name="planner", permissions=[...])])
```

Blocking code: `with FlowCatalystSync(url, credentials=...) as fc: fc.sync.roles(...)`.

## Platform config and secret reveal

`fc.platform_config` (and the same on `FlowCatalystSync`): `list(app)`, `get`, `set`, `delete`,
and `reveal_secret(app, section, property, client_id=None)`.

* `list`/`get`/`set` always return the literal `"***"` as `value` for `value_type == "SECRET"`
  properties, for every caller. `reveal_secret` is the only way to read the plaintext
  (`GET /api/config/{app}/{section}/{property}/secret`); every call is audited server-side.
* Needs a reveal permission: `platform:admin:config:reveal` (a platform administrator), or
  `platform:application-service:config:reveal` (an application's service account, confined by the
  platform to its own applications and the clients it is linked to: its explicit clients, else the
  clients its application is enabled for, plus the application-wide value). Errors: `ForbiddenError` (403), `NotFoundError` (404), `ValidationError` with
  `code == "NOT_A_SECRET"` (400, property is PLAIN: use `get`).
* The result's `value` is a pydantic `SecretStr` (redacted in `repr`/`str`/JSON); read it with
  `result.value.get_secret_value()`. The SDK never caches or logs it; add your own TTL cache if needed.
* Writing a SECRET: the mask is not a value. `set(..., "***", value_type="SECRET")` is refused
  (`ValidationError`, `code == "SECRET_VALUE_MASKED"`), as is an empty secret
  (`SECRET_VALUE_REQUIRED`); to leave a secret unchanged, do not set it.
* Acting for a person: `set`, `delete` and `reveal_secret` take `on_behalf_of="<who>"`, sent as
  `X-On-Behalf-Of` and recorded in the audit row. The platform honours it only from a service
  account (ignored from anyone else) and refuses more than 256 characters or a control character
  (`INVALID_ON_BEHALF_OF`).
* List rows carry `client_identifier` (e.g. `acme`) beside the stored `client_id`.

## Ingestions

`fc.ingestions` and `fc.ingestion_sets` (and the same on `FlowCatalystSync`) cover the ingestion
API: CRUD, pause/resume, versions, the YAML definition, history, failures, source kinds, connection
tests and sets (`apply(..., dry_run=True)`, applies, reapply, release). The runtime operations
(`/api/ingestion-runtime/v1/*`) are the runtime's own client and are not here.

* An ingestion needs an `application` (code of an INTEGRATION application) and a `client` (id or
  identifier). Its `IngestionDefinition` (`name`, `source`, `split`, `target`) is typed per kind
  (`HttpSource`, `SftpSource`, ..., `CustomSource(type=..., settings={...})` for a runtime
  extension's kind). Secrets are `SecretRef(name=...)`: names, never values.
* `list`/`failures` return a page with `next_cursor`; `iter()`/`iter_failures()` follow it (async
  client only).
* `update(id, definition, expected_version=...)`; a stale version or a taken code is a
  `ConflictError` (`code` is `INGESTION_CODE_EXISTS`, `INGESTION_SET_OWNED`, ...).
* Drafts: without the promote permission `create`/`update`/`save_version` save the definition as a
  draft, never a refusal: `result.save.outcome == "DRAFT"` and `save.awaiting_promote` is true
  until someone with promote makes it live (`make_version_live`). A definition an existing version
  already says is not saved again (`UNCHANGED`, `MADE_LIVE`, `DRAFT_EXISTS`); versions carry
  `draft` and `digest`. `warnings` names what will not run as meant (for example an `SftpSource`
  with neither `known_hosts` nor `accept_any_host_key`).
* Notices are failures the platform refused (`category == "rejected"`); the ingestion counts the
  open ones (`notices`, `latest_notice`). `failures(id, category="rejected", undismissed=True)`
  lists them and `dismiss_failure(id, failure_id)` dismisses one (it stays listed).
* `secrets(id)` lists the secret names the live definition binds and, per runtime, the last fetch
  (`fetch_count`, `last_fetched_at`). Names only, never values.
* Hand-written like the other resources (no generator in this SDK);
  `tests/test_contract_lock.py` checks the operations and models against the lock.

## Webhooks: receiving deliveries

`flowcatalyst.webhook` verifies the signature of what the platform sends you (dispatch webhooks and
scheduled-job firings) and parses the delivery envelope.

* Verify over the **raw bytes** before parsing: `X-FlowCatalyst-Signature` is
  `hex(HMAC-SHA256(timestamp + raw body, signing secret))` and `X-FlowCatalyst-Timestamp` is the
  value that was signed. A body that was parsed and serialised again will not verify.
* `verify_delivery_signature(raw_body, signature, timestamp, secret)` raises
  `WebhookSignatureError`; its `.code` (`missing_signature`, `timestamp_expired`,
  `invalid_signature`, ...) says what to fix. `check_delivery_signature(...)` returns a bool.
  Options: `tolerance_seconds=300`, `now=` (tests). The secret is your application service
  account's signing secret; `SIGNING_SECRET_ENV_VAR` names the variable the other SDKs read it from
  (`FLOWCATALYST_SIGNING_SECRET`). An empty secret is refused, never a bypass.
* `parse_delivery(raw_body, data_type=None)` returns a `Delivery[T]`: `id` (the dispatch job id,
  **the same on every retry**: use it as your idempotency key), `type`, `attempt_number`, and the
  optional `time`, `data_content_type`, `source`, `subject`, `correlation_id`, `message_group`,
  `client_id`, `client_code`, `data`, and `context_data`. Pass a pydantic model, dataclass or
  `list[...]` as `data_type` to validate `data`. Anything wrong with the body is a
  `DeliveryParseError`.
* `delivery.context_data` is the event's context data: a tuple of `ContextEntry(key, value)` in
  the order sent (for a dispatch job created directly, the job's metadata; a key may repeat), empty
  when there is none and from a platform older than 2026-12-10. `delivery.context_value("key")`
  returns the first entry's value or `None`. A `contextData` that is not a list of objects with a
  string `key` and `value` is a `DeliveryParseError`.
* **A data-only subscription gets the raw payload with no envelope**, so do not use
  `parse_delivery` for it: validate the body as your own payload type.
* Answer 2xx when the work is done (or was already done for that `id`); anything else is retried.

```python
# FastAPI
import os
from fastapi import FastAPI, HTTPException, Request
from flowcatalyst.webhook import (
    DeliveryParseError,
    WebhookSignatureError,
    parse_delivery,
    verify_delivery_signature,
)
from pydantic import BaseModel

app = FastAPI()
SECRET = os.environ["FLOWCATALYST_SIGNING_SECRET"]


class OrderPlaced(BaseModel):
    orderId: str
    status: str


@app.post("/webhooks/order-placed")
async def order_placed(request: Request) -> dict[str, bool]:
    raw = await request.body()  # the bytes as received
    try:
        verify_delivery_signature(
            raw,
            request.headers.get("x-flowcatalyst-signature"),
            request.headers.get("x-flowcatalyst-timestamp"),
            SECRET,
        )
        delivery = parse_delivery(raw, OrderPlaced)
    except WebhookSignatureError as err:
        raise HTTPException(401, err.code) from err
    except DeliveryParseError as err:
        raise HTTPException(400, str(err)) from err
    if not already_processed(delivery.id):  # delivery.id is stable across retries
        handle(delivery.data)
    return {"ack": True}
```

```python
# Flask
from flask import Flask, abort, request
from flowcatalyst.webhook import check_delivery_signature, parse_delivery

app = Flask(__name__)


@app.post("/webhooks/order-placed")
def order_placed() -> tuple[str, int]:
    raw = request.get_data()  # the bytes as received
    if not check_delivery_signature(
        raw,
        request.headers.get("X-FlowCatalyst-Signature"),
        request.headers.get("X-FlowCatalyst-Timestamp"),
        SECRET,
    ):
        abort(401)
    delivery = parse_delivery(raw)  # data is the plain JSON value
    handle(delivery)
    return "", 204
```

## Transactional outbox

The drivers take your own connection; install the client you use with the matching extra,
`flowcatalyst[postgres]` (psycopg 3) or `flowcatalyst[mysql]` (PyMySQL).

`flowcatalyst.outbox` writes events, dispatch jobs and audit entries to an `outbox_messages` table
in **your own database, inside your own transaction**. The platform's outbox poller (Postgres or
MySQL/MariaDB) then sends each row's payload to `/api/events/batch`, `/api/dispatch-jobs/batch` or
`/api/audit-logs/batch`, so a business change and the event announcing it commit together or not at
all. (PUSH rows are not supported.)

* The table: `CREATE_TABLE_POSTGRES` / `CREATE_TABLE_MYSQL` (the same DDL as the other SDKs); in
  production put it in your migration tool. Set `FC_OUTBOX_INIT_SCHEMA=false` on the poller when
  your migrations create it.
* `DbApiOutboxDriver(conn, "postgres" | "mysql")` takes any PEP 249 connection or cursor with `%s`
  placeholders (psycopg 3, PyMySQL, mysqlclient); `AsyncDbApiOutboxDriver` takes a psycopg 3
  `AsyncConnection` or an aiomysql-style connection. **The driver never commits or rolls back**:
  you pass the connection that holds your transaction. No database driver is installed with the
  SDK.
* `OutboxManager(driver, client_id)` / `AsyncOutboxManager`: `create_event(s)`,
  `create_dispatch_job(s)`, `create_audit_log(s)`; each returns the row id(s) (TSIDs, time-sorted).
* DTOs are immutable with `with_*` builders. Event types and dispatch-job codes must be fully
  qualified `application:subdomain:aggregate:action`. An event's `deduplicationId` defaults to the
  row id, so a batch the poller sends again does not create a second event. An audit entry needs a
  `principal_id` (the platform refuses one without) and, for an application-scoped credential,
  an `application_code`.
* Dispatch jobs have two entry points. `CreateDispatchJobDto.of(code, target_url)` is the
  framework's shape (the Java SDK's `of`; what the shared conformance vector pins): kind `TASK`,
  `source` the code's application segment, payload `{}` as `application/json`, `data_only` False,
  and `timeout_seconds`, `max_retries`, `sequence`, `mode` left to the platform. The code only
  needs `{application}:{rest}`; chain `with_kind`, `with_platform_client_id` / `with_client_code`,
  `with_subscription_id`, `with_service_account_id`, `with_descriptor`, `with_id`, `with_payload`,
  `with_json_payload` and the rest. `CreateDispatchJobDto.create(source, code, target_url,
  payload, dispatch_pool_id)` keeps the TypeScript SDK's defaults (`data_only` True, timeout 30,
  retries 5, four-segment code). The managers call `validate()` first, so a job the platform would
  refuse is never stored; a job with an id uses it as the row id.
* Event `data` is any JSON value. A dict or list is written as a **string holding the encoded
  JSON**; a str, number, bool or `None` is written as the JSON value itself, because the platform
  unwraps only an encoded object or array (an encoded scalar would arrive double-quoted). The cost:
  a str whose text is a JSON object or array arrives as that object; wrap it in a dict to send it
  as text. Values `json` cannot encode (and NaN/Infinity) raise `ValueError` at creation.

```python
import psycopg
from flowcatalyst.outbox import CreateAuditLogDto, CreateEventDto, DbApiOutboxDriver, OutboxManager

with psycopg.connect(DSN) as conn:  # leaving the block commits, or rolls back
    outbox = OutboxManager(DbApiOutboxDriver(conn, "postgres"), client_id="clt_0HZXEQ5Y8JY5Z")
    conn.execute("UPDATE orders SET status = 'shipped' WHERE id = %s", (order_id,))
    outbox.create_event(
        CreateEventDto.create("shop:sales:order:shipped", {"orderId": order_id})
        .with_subject(f"sales.order.{order_id}")
        .with_message_group(f"sales:order:{order_id}")
    )
    outbox.create_audit_log(
        CreateAuditLogDto.create("Order", order_id, "ship-order").with_principal_id(user_id)
    )
```

Async: `AsyncOutboxManager(AsyncDbApiOutboxDriver(aconn, "postgres"), client_id)` with
`await outbox.create_event(...)` on a psycopg `AsyncConnection`.

## Develop

Everything runs in a venv inside this directory (git-ignored). No network is needed to run tests.

```sh
cd clients/python-sdk
uv sync --all-packages                     # both packages, the dev group (psycopg included); uv.lock pins it
uv run pytest                              # 400+ tests, all faked with respx
uv run ruff check . && uv run ruff format --check .
uv run mypy && uv run pyright              # both strict
uv run python tools/mutate.py              # manual mutation check; every mutant must be KILLED
```

`tests/test_contract_lock.py` reads `api/openapi.lock.json` from the repository at test time (never
copied) and checks the operation, parameters and model fields the SDK depends on; additive lock
changes pass. It skips when the lock is absent.

Tests never touch a real platform: all HTTP is faked with `respx`.

The outbox has one extra test, `tests/test_outbox_postgres_integration.py` (marker `integration`): it
starts a throwaway Postgres cluster on a free loopback port and writes through both managers,
rolling back once and committing once. It needs psycopg (in the dev group) and a Postgres
server install (a directory with `initdb`, `pg_ctl` and `postgres`: on PATH, or `FC_TEST_PG_BIN=<bin dir>`),
and skips otherwise.
