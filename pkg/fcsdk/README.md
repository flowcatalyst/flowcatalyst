# FlowCatalyst Go SDK

The Go member of the FlowCatalyst SDK family (TypeScript, Laravel, Java and
Rust live beside it under `clients/`). It is a separate Go module:

```
github.com/flowcatalyst/go-sdk
```

It is also the dependency of the FlowCatalyst application framework's
FlowCatalyst module (`../flowcatalyst-framework`): the framework builds on
this module rather than talking to the platform itself.

What it gives an application:

- **use cases and an outbox**: one business operation writes its aggregate,
  its domain event and its audit row in one transaction, into
  `outbox_messages`; the platform's outbox processor delivers them;
- **dispatch jobs** queued in the same transaction;
- **declarative sync** of everything an application owns on the platform
  (roles, event types, dispatch pools, connections, subscriptions,
  processes, scheduled jobs, principals, its OpenAPI document and its
  documentation pages);
- a **platform API client**, **OIDC/OAuth** helpers, **webhook** signature
  validation, a **scheduled-job runner**, **TSIDs**, and pluggable **cache**
  and **lock** providers.

## Install

Go 1.27 or later.

Breaking change since v0.0.20: the SDK now uses `github.com/lestrrat-go/jwx/v4`
(v2 is unmaintained), which needs Go 1.27. The key set returned by
`auth.JwksCache.Get` is therefore jwx v4's `jwk.Set`, not v2's.

```
go get github.com/flowcatalyst/go-sdk@latest
```

Releases are the tags `vX.Y.Z` on `github.com/flowcatalyst/go-sdk`, one commit
per release. To build against a local checkout instead:

```
go mod edit -require=github.com/flowcatalyst/go-sdk@v0.0.0-00010101000000-000000000000 \
            -replace=github.com/flowcatalyst/go-sdk=../go-sdk
```

Versions up to v0.0.8 were published as
`github.com/flowcatalyst/flowcatalyst/pkg/fcsdk`; moving to this module path
means changing the import paths (`github.com/flowcatalyst/flowcatalyst/pkg/fcsdk/...`
becomes `github.com/flowcatalyst/go-sdk/...`). Nothing else changed.

## A use case, end to end

`examples/order-service` is the complete, runnable version of this section
(its test runs it against Postgres when `FC_TEST_DATABASE_URL` is set).

```
HTTP request → command
             → usecase.ExecutionContext (principal, correlation, execution ids)
             → usecaseop.Run(ctx, uow, PlaceOrder(repo), cmd, ec)
                  Validate → Authorize → Execute → Plan
                  the Plan is applied in ONE transaction:
                    repository Persist      → orders
                    Sink.WriteEvent         → outbox_messages (EVENT)
                    Sink.WriteDispatchJobs  → outbox_messages (DISPATCH_JOB, if the plan has jobs)
                    Sink.WriteAudit         → outbox_messages (AUDIT_LOG)
             → (event, error) → HTTP 201 / 4xx / 500
```

An operation is a value with named phases; `Execute` can reach the database
only by returning a `Plan` (`usecaseop.Save`, `Delete`, `Emit`, `SaveAll`,
`Sync`, plus `.Dispatch(jobs...)` for dispatch jobs), and `usecaseop.Run` is
the only thing that applies one, so "row written ⇒ event, jobs and audit
written, atomically" holds by construction.

```go
func PlaceOrder(repo OrderRepository) usecaseop.Operation[PlaceOrderCommand, OrderPlaced] {
	return usecaseop.Operation[PlaceOrderCommand, OrderPlaced]{
		Name: "PlaceOrder",
		Validate: func(_ context.Context, cmd PlaceOrderCommand) error {
			if cmd.TotalCents <= 0 {
				return usecase.Validation("TOTAL_INVALID", "totalCents must be positive")
			}
			return nil
		},
		Authorize: usecaseop.Public[PlaceOrderCommand], // or a real check
		Execute: func(_ context.Context, cmd PlaceOrderCommand, ec usecase.ExecutionContext) (usecaseop.Plan[OrderPlaced], error) {
			order := &Order{ID: tsid.GenerateWithPrefix("ord"), CustomerID: cmd.CustomerID, TotalCents: cmd.TotalCents}
			event := OrderPlaced{Meta: newMeta(ec, "sales", "order", "placed", order.ID), OrderID: order.ID}
			return usecaseop.Save(order, repo, event), nil
		},
	}
}

// wiring
sink := outboxpgx.NewSink(outboxpgx.Config{
	ClientCode:      "acme",   // the client's identifier slug (optional)
	ApplicationCode: "orders", // required on audit rows for an application-scoped credential
	AuditEnabled:    true,
})
uow := usecasepgx.New(pool, sink)

// in the handler
event, err := usecaseop.Run(r.Context(), uow, PlaceOrder(repo), cmd, usecase.NewExecutionContext(principalID))
```

The repository implements `usecasepgx.Persist[A]` (aggregates never persist
themselves); the event implements `usecase.DomainEvent` (usually by embedding
`usecase.EventMetadata`). A command may implement `AuditOperation() string`
to name its audit row's operation and `AuditData() any` to choose what the row
records; whatever is recorded is redacted first (`usecase.RedactAuditJSON`:
passwords, secrets, tokens, API keys...).

### The outbox rows

Package `outbox` builds every row; `outboxpgx` (pgx, the use-case Sink) and
`outboxsql` (`database/sql`, Postgres or MySQL) write them. The outbox
processor sends each row's payload unchanged:

| Row | Endpoint | Payload |
|---|---|---|
| `EVENT` | `POST /api/events/batch` | `specVersion, type, source, subject, data, correlationId, causationId, deduplicationId, messageGroup, clientCode, contextData` |
| `AUDIT_LOG` | `POST /api/audit-logs/batch` | `entityType, entityId, operation, operationData, principalId, performedAt, source, correlationId, applicationCode, clientCode` |
| `DISPATCH_JOB` | `POST /api/dispatch-jobs/batch` | the batch item (`id, kind, code, source, targetUrl, payload, ...`) |
| `PUSH` | `POST /api/push/batch` | `topic, type, data, clientCode, pushId` |
| `USAGE` | `POST /api/usage/batch` | `id, meter, quantity, occurredAt, clientCode, correlationId, reference` |

- `data` and `operationData` are the JSON value itself, never a string of
  encoded JSON (the other SDKs encode them; the platform unwraps those).
- The event row's id and `deduplicationId` are the event id.
- `clientCode` (the client's identifier slug) comes from the writer's
  configuration or from an event implementing `outbox.ClientCoded`. Leave it
  empty to let the platform scope by the credential: an anchor writes
  platform-scoped events, a single-client credential writes under its client;
  a code the credential cannot reach is refused (403, whole batch). A writer
  configured with `_platform` (`outbox.PlatformClientCode`) leaves it out of
  events and audit rows too (the framework's write-path contract, section 7,
  2026-12-10): `_platform` is no client's identifier, and the platform
  skipped or refused such rows.
- An event without `source` gets the platform's default,
  `{application}:{subdomain}` of its type.

A usage record (`outbox.NewUsage(meter, quantity, occurredAt)`, written with
`WriteUsage` in the transaction of the change that caused it) is counted once
by the platform: the row id is the entry's id, so a row delivered twice adds
nothing (`docs/metering-spec.md`). The meter must be synced first; the quantity
is a whole number from 1 to 10^12; the record always names a client (the
writer's `ClientCode` or `WithClientCode`, never `_platform`). Its vectors are
`outbox/testdata/conformance/outbox-usage.json`.

The rows, the `INSERT` statement and the dispatch-job rules are the
application framework's outbox conformance vector, pinned by
`outbox/conformance_test.go` (`outbox/testdata/conformance`).

### Dispatch jobs

A use case declares dispatch jobs on its plan, next to the aggregate write
and the event (framework write-path contract 7a; `examples/dispatch-jobs`):

```go
Execute: func(_ context.Context, cmd IssueInvoiceCommand, ec usecase.ExecutionContext) (usecaseop.Plan[InvoiceIssued], error) {
	inv, event := /* ... */
	export, err := outbox.NewDispatchJob("billing:ledger:export", "https://ledger.example.com/exports").
		WithEventID(event.EventID()).
		WithJSONPayload(map[string]any{"invoiceId": inv.ID})
	if err != nil {
		return nil, err
	}
	notify := outbox.NewDispatchJob("billing:invoice:notify", cmd.NotifyURL).
		WithClientCode(cmd.ClientCode). // or WithPlatformClientID; the platform resolves the code
		WithMessageGroup("invoice:" + inv.ID)
	return usecaseop.Save(inv, repo, event).Dispatch(export, notify), nil
},
```

`usecaseop.Run` writes, in ONE transaction: the aggregate, the event, the
jobs (in the order the plan lists them), the audit row. If anything fails,
nothing is written.

- Every job is validated before the transaction opens (code
  `{application}:{rest}`, absolute `http(s)` target with no user info, ids
  `[0-9A-Za-z_-]{1,17}`, ...): a row the platform would refuse terminally is
  never stored. An invalid job fails the operation as `internal`
  `DISPATCH_JOB_INVALID` whose message is the rule's text; check values that
  come from the command in `Validate` (`job.Validate()`) to answer 400.
- Defaults: kind `TASK`, source the code's application, payload `{}` as
  `application/json`, a generated 13-character id (in the payload, so a
  redelivered batch creates the job with the same id), and the plan's
  correlation id (its event's; a `Sync` plan's rollup) unless the job sets
  one. The causation id is never sent (the batch endpoint has no such
  field), and `eventId` only when the job sets it.
- Client: a job that names one keeps it (`WithClientCode`, resolved by the
  platform, an unknown code refuses the whole batch; or `WithPlatformClientID`;
  not both). A job that names neither inherits the sink's `ClientCode`
  (`outbox.DispatchJobRow`), unless that is `_platform`, in which case the job
  is platform-scoped and uses the default pool.
- `Dispatch` returns a new plan; calls accumulate. A plan always has its
  event, so a job never travels alone.
- The sink must implement `usecasepgx.DispatchJobSink` (`outboxpgx.Sink`
  does); otherwise `DISPATCH_JOB_UNSUPPORTED`, again before any write.

Lower-level paths, for code outside the `usecaseop` envelope:

```go
// a scoped commit inside usecasepgx.RunErr: same order, same checks
usecasepgx.CommitScoped(ctx, s, inv, repo, event, cmd, usecasepgx.WithDispatchJobs(job))

// a transaction the application runs itself: just the row
err = sink.WriteDispatchJob(ctx, tx, job) // tx is a pgx.Tx
```

`Sink.WriteDispatchJob` (and `outboxsql.Writer.WriteDispatchJob`) validate
and write the row only: no ordering with an event, no correlation id from
anywhere, and the transaction is the caller's.

### `database/sql` and MySQL

```go
w, err := outboxsql.NewWriter(outboxsql.DialectMySQL, outboxsql.WriterConfig{ClientCode: "acme"})
// inside the application's own *sql.Tx:
err = w.WriteEvent(ctx, tx, event)
err = w.WriteAudit(ctx, tx, event, command)
err = w.WriteDispatchJob(ctx, tx, job)
```

`outboxsql.InitSchema` / `outboxpgx.InitSchema` create the table (use your
own migrations in production). See `examples/outbox-sql`.

## Syncing definitions

```go
set := sync.ForApplication("orders").
	AddRole(sync.MakeRole("admin").WithPermissions("orders:sales:order:manage")).
	AddEventType(sync.MakeEventType("orders:sales:order:placed", "Order placed")).
	AddSearchableKey("order").
	AddDispatchPool(sync.MakeDispatchPool("orders-default", "Orders").WithConcurrency(8).WithRateLimit(600)).
	AddConnection(sync.MakeConnection("orders-billing", "Billing webhooks")).
	AddSubscription(sync.MakeSubscription("order-billing", "Billing", "https://billing.example.com/webhooks").
		WithConnectionCode("orders-billing").
		Bind("orders:sales:order:placed", "")).
	AddProcess(sync.MakeProcess("orders:sales:place-order", "Place order").WithBody("graph LR; A-->B")).
	AddScheduledJob(sync.MakeScheduledJob("orders:nightly", "Nightly", "0 0 2 * * *").
		WithTargetURL("https://orders.example.com/jobs")).
	AddPrincipal(sync.MakePrincipal("ops@example.com").WithName("Ops").WithRoles("orders:admin")).
	AddDoc(sync.MakeDoc("getting-started", "# Getting started\n"))

res := sync.NewSynchronizer(c).Sync(ctx, set, sync.DefaultOptions())
if res.HasErrors() { log.Println(res.Errors()) }
log.Println("unknown roles skipped:", res.Principals.SkippedRoles)
```

One call per category, in dependency order (roles, event types, dispatch
pools, connections, subscriptions, processes, scheduled jobs, principals,
OpenAPI, docs; searchable keys follow event types); a failed category does not stop the others, except that
subscriptions are not sent when connections failed. `sync.WithRemoveUnlisted()`
removes the SDK-sourced rows a set no longer lists (never UI-created ones);
docs are always a full replace. `set.ForClient("acme")` scopes connections and
subscriptions to a client; scheduled jobs carry their own `ForClient`.
`SyncUsers` syncs users without an application. See `examples/fc-sync`.

### Searchable keys

Events and dispatch jobs carry key/value tags. The platform indexes only the
keys an application declares searchable, so an operator can find a record by,
say, `order = 124566` for a client. Declare them with
`set.AddSearchableKey("order").AddSearchableKey("shipment")`; the sync sends
them after the event types (`sync.SearchableKeysOnly()` syncs just this
category, `Options.SyncSearchableKeys` switches it off, and
`WithRemoveUnlisted` removes keys an earlier sync created, never keys declared
in the console). The platform enforces 1 to 100 characters, no leading or
trailing space, and at most 20 keys per application.

> Only declare keys whose values identify one record or a handful, such as an
> order number or a shipment id. Do not declare short codes that repeat (a
> daily counter, a status): look up the full id first. A key is searchable from
> the moment it is declared; earlier records are not indexed.

## Platform client and auth

```go
cc := auth.NewClientCredentialsProvider(auth.ClientCredentialsConfig{
	IssuerURL: "https://auth.flowcatalyst.io", ClientID: "svc-app", ClientSecret: secret,
})
c := client.New("https://api.flowcatalyst.io", client.WithTokenProvider(cc.Token))
types, err := c.EventTypes().List(ctx, &client.EventTypeFilters{Application: "orders"})
```

`client` returns `*client.APIError` for non-2xx and retries what is safe to
retry (below).
`auth.NewTokenValidator` validates incoming bearer tokens through OIDC
discovery and a cached JWKS. It accepts exactly RS256, EdDSA and ML-DSA-65
(FIPS 204; the algorithm also comes from the JWK) and refuses HS*, ES*, PS* and
`none` before looking up a key; a token that names a `kid` is verified by that
key only. `TokenValidatorConfig.Now` sets the clock (tests). Verified against the
shared vector `clients/rust-sdk/tests/fixtures/wire/mldsa-token.json`.
`auth.OAuthClient` does PKCE, refresh, revoke,
introspect, userinfo and RP-initiated logout. See `examples/list-event-types`.

Every `client` method follows the platform's OpenAPI lock: a route that
answers `204 No Content` (update, suspend, activate, archive, delete, pause,
resume, enable, disable) returns only an `error`; a create route that answers
`{ "id" }` returns `*client.CreatedResponse` (call `Get` for the record); and
a route that answers a body returns it. `go test ./client/` checks all of this
against `api/openapi.lock.json`.

### Retries

`client.WithRetry(attempts, baseDelay)` sets the total number of attempts
(default 3; 0 or 1 turns retries off) and the base of the exponential delay
(default 100ms). `client.WithTimeout` bounds each attempt (default 30s); the
caller's context bounds the whole call and, when it ends, nothing is retried.

What is retried depends on whether the request is **repeatable**: GET, HEAD,
OPTIONS, PUT and DELETE are; a POST is only when its method marks it, which
the SDK does for the declarative syncs (every `Sync`, `Principals.SyncUsers`),
`FieldTokens.Introspect` and `Router.InPipelineBatch`. PATCH and every other
POST (create, provision, activate, suspend, fire, reset, ...) are not.

| What happened | Repeatable | Not repeatable |
|---|---|---|
| 408, 425, 429 | retried | retried |
| 500 | retried | returned as `*APIError` |
| 502, 503, 504 | retried | `*OutcomeUnknownError`, not sent again |
| transport failure before sending (DNS, connection refused, dial or TLS handshake failure, connect timeout) | retried | retried |
| transport failure after sending (reset, EOF, the attempt's timeout) | retried | `*OutcomeUnknownError`, not sent again |
| any other status | returned | returned |

`*client.OutcomeUnknownError` means the platform may have applied the request
and its answer was lost. It carries `Method`, `URL`, `StatusCode` (0 for a
transport failure), `Body` and `Err`, and unwraps to the `*APIError` or the
transport error. Check with `client.IsOutcomeUnknown(err)`, then read the state
before deciding to send again:

```go
res, err := c.Applications().ProvisionServiceAccount(ctx, appID)
if client.IsOutcomeUnknown(err) {
	sa, getErr := c.Applications().GetServiceAccount(ctx, appID)
	// found: it was provisioned, and its one-time secrets are lost (rotate them);
	// a 404: it was not, and provisioning again is safe.
}
```

A DELETE whose earlier attempt ended with an unknown outcome and whose retry
answers 404 succeeds (the first attempt most likely deleted it); a 404 on the
first attempt is still an error. `c.PostRepeatable` is `c.Post` for a custom
POST the caller knows is safe to send twice.

### Ingestions

`c.Ingestions()` covers `/api/ingestions`, source kinds and connection tests
(`List`, `Create`, `Get`, `Update`, `Delete`, `Pause`, `Resume`, `ListVersions`,
`SaveVersion`, `MakeVersionLive`, `Definition`, `History`, `Failures`,
`DismissFailure`, `Secrets`, `SourceKinds`, `TestConnection`, `GetTest`); `c.IngestionSets()` covers
`/api/ingestion-sets` (`List`, `Apply`, `ListApplies`, `GetApply`, `Reapply`,
`Release`; `dryRun` is a `*bool`, sent only when given). An ingestion needs an
`Application` code (an INTEGRATION application) and a `Client` (id or
identifier). The source and split are typed unions (`client.HTTPSource`,
`client.CSVSplit`, ...); `client.CustomSource{Type, Settings}` is the escape
hatch for a runtime extension's kind, and a kind this SDK does not know reads
back as `client.Unrecognized` and is written back unchanged. Secrets are
`client.SecretRef` names, never values. Lists are cursor-paged: pass the
answer's `NextCursor` as `After`. `Definition` returns the YAML that
`fcdev ingest apply` reads. The runtime API (`/api/ingestion-runtime/v1/*`) is
the runtime's own client and is not in this SDK.

Without the promote permission `Create`, `Update` and `SaveVersion` save the
definition as a **draft**, never a refusal: the answer's `Save.Outcome` is
`DRAFT` and `Save.AwaitingPromote` is true until someone who holds promote
makes it live (`MakeVersionLive`). A definition an existing version already
says is not saved again (`UNCHANGED`, `MADE_LIVE`, `DRAFT_EXISTS`); versions
carry `Draft` and `Digest`, and `Warnings` names what will not run as meant.
Notices are failures the platform refused (`Category` `rejected`); an
ingestion counts the open ones (`Notices`, `LatestNotice`).
`Failures(ctx, id, client.IngestionFailureFilters{Category: "rejected",
Undismissed: true})` lists them and `DismissFailure(ctx, id, failureID)`
dismisses one (it stays listed). `Secrets(ctx, id)` lists the secret names the
live definition binds and each runtime's last fetch of them; never a value.

### Platform config and secrets

`c.PlatformConfig()` has `Get`, `Set`, `Delete` and `RevealSecret`. Ordinary
reads (`Get`, and the response to `Set`) return the literal `"***"`
(`client.SecretMask`) as the value of every SECRET property, for every
caller. The only way to read the plaintext is:

```go
s, err := c.PlatformConfig().RevealSecret(ctx, "orders", "smtp", "password", "" /* clientID, optional */)
```

It always needs a reveal permission, never implied by being the application's
service account: `platform:admin:config:reveal` (a platform administrator) or
`platform:application-service:config:reveal` (an application's service
account; the `platform:application-service` role carries it). The platform
confines an application's service account to its own applications and to the
clients it is linked to (its own client list, else the clients its application
is enabled for), plus the application-wide value. Every reveal is audited by
the platform. Writing `"***"` or an empty value to a SECRET is refused (`400
SECRET_VALUE_MASKED` / `SECRET_VALUE_REQUIRED`): to keep a secret, do not set
it. Errors are
`*client.APIError`: 403 not authorised, 404 no such property, 400
`NOT_A_SECRET` for a PLAIN property (use `Get`). The SDK does not cache the
value and does not log it; `SecretResponse` redacts the value under
`%v`/`%+v`/`%#v` and `slog`.

A service account acting for a person can have the platform's audit row name
them: call `Set`, `Delete` or `RevealSecret` with
`client.WithOnBehalfOf(ctx, personID)` (sent as `X-On-Behalf-Of`, at most 256
characters, no control characters; the platform honours it only from service
accounts).

### Field workers

The field-worker identity admin API (workers, devices, per-client policy and
token introspection) is available as `c.FieldWorkers()`, `c.FieldDevices()`,
`c.FieldPolicies()` and `c.FieldTokens()`:

```go
// No WorkerCode: the platform generates one (three letters, then the client
// policy's workerCodeDigits digits, e.g. KTM482) and returns it in w.WorkerCode.
// The IdempotencyKey (your own record's id) makes the call safe to retry.
w, _ := c.FieldWorkers().Ensure(ctx, &client.EnsureFieldWorkerRequest{
    ClientID: "clt_1", Name: "Sam", AppCodes: []string{"deliveries"}, IdempotencyKey: "employee-1042",
})
// Or give the code yourself (a payroll number): the call is then an ensure
// keyed by (client, code), as before.
pin, _ := c.FieldWorkers().ResetPin(ctx, w.ID, nil) // nil: platform generates a PIN
if pin.TemporaryPin != nil { /* shown once, hand it to the worker */ }

code, _ := c.FieldDevices().CreateEnrolmentCode(ctx, &client.CreateEnrolmentCodeRequest{
    ClientID: "clt_1", Mode: "SHARED", AppCodes: []string{"deliveries"},
}) // render code.QrPayload as a QR code

res, _ := c.FieldTokens().Introspect(ctx, accessToken) // res.Active
```

**Photos.** A worker can have a photograph (shown to the people who manage and work with them):

```go
// The bytes of a JPEG, PNG or WebP; the platform decides the type from the bytes
// (contentType may only agree; "" is fine), scales it to 512 px (full) and 128 px
// (thumb) and keeps nothing else of the upload, metadata included.
w, err := c.FieldWorkers().SetPhoto(ctx, workerID, "image/jpeg", jpegBytes)
// Refusals are *APIError with a Code(): PHOTO_EMPTY, PHOTO_TOO_LARGE (413),
// PHOTO_UNSUPPORTED_TYPE (415), PHOTO_TYPE_MISMATCH, PHOTO_DIMENSIONS_TOO_LARGE,
// PHOTO_UNREADABLE, PHOTO_BUSY (503), PHOTOS_DISABLED_FOR_CLIENT (409: the client has
// photos off) and PHOTOS_DISABLED (404: the platform has them off).

img, err := c.FieldWorkers().GetPhoto(ctx, workerID, client.PhotoThumb, "") // or client.PhotoFull
// img.Bytes, img.ContentType, img.ETag. A worker with no photo is a 404 with Code() PHOTO_NOT_FOUND.
again, err := c.FieldWorkers().GetPhoto(ctx, workerID, client.PhotoThumb, img.ETag)
// again.NotModified is true (and again.Bytes nil) while the photo is unchanged.

w, err = c.FieldWorkers().RemovePhoto(ctx, workerID) // not an error when there is none
```

`FieldWorkerResponse.Photo` is `nil` or `{Version, UpdatedAt}`. The photo calls
need `platform:iam:field-worker:manage` (reading: `view` or `manage`), and an
application-confined service account reaches only its own workers. A client's
`FieldPolicyResponse.PhotosEnabled` (default true) hides the photos when false
(they are kept); `WorkerMaySetOwnPhoto` (default false) lets a signed-in worker set
their own from the device. **A PUT of the policy replaces it, so a field left out
goes back to its default**: `PutFieldPolicyRequest{}` sets `PhotosEnabled` true,
`WorkerMaySetOwnPhoto` false and `UnlockKeysEnabled` false (which revokes the client's
unlock keys and signs those workers out). Change a policy with
`c.FieldPolicies().Update(ctx, clientID, func(r *client.PutFieldPolicyRequest) { ... })`,
which reads it and writes every other field back, or start from
`policy.ToRequest()`; build a `PutFieldPolicyRequest` by hand only to set every field.
`c.FieldPolicies().DeletePhotos(ctx, clientID)` deletes every stored photo of the
client's workers (`{Removed}`; `403 APPLICATION_FORBIDDEN` for a confined account) and
cannot be undone.

A creation without a code is repeatable only with an `IdempotencyKey`:
`Ensure` then retries it after a lost answer and the platform answers the
repeat with the worker the first call made (`Created` false). Without a key
it is not resent and ends with `*OutcomeUnknownError`; list the client's
workers before creating again. A request with a `WorkerCode` is not resent
either, as before. `FieldPolicies().Put` takes `WorkerCodeDigits` (3 to 6).

**Unlock keys.** On a personal, enrolled device a worker can register an unlock key
(held in the phone's secure hardware, usable only after a biometric match) and sign
in again with it instead of the PIN:

```go
keys, _ := c.FieldWorkers().ListUnlockKeys(ctx, workerID) // keys.UnlockKeys, newest first, live and revoked
k, _ := c.FieldWorkers().RevokeUnlockKey(ctx, workerID, keys.UnlockKeys[0].ID)
// A live key is revoked (reason ADMIN) and the sessions it signed in end. On a key that is
// already revoked the key keeps its reason and the call ends the sessions it left;
// k.LiveSessions is the count after.
d, _ := c.FieldDevices().Get(ctx, deviceID) // d.UnlockKey: the device's live key, nil when none
```

`FieldPolicyResponse` and `PutFieldPolicyRequest` have `UnlockKeysEnabled` (default
false; switching it off revokes every unlock key of the client) and
`UnlockKeyAttestation` (`NONE`, the default, records the attestation only; `REQUIRED`
admits only a key with a trusted Android key attestation). `PinReauthDays` is 0 to 90
and now defaults to 0 (no periodic PIN); a stored policy keeps its value.

Workers: `Ensure`, `List`, `Get`, `Update`, `Delete`, `ResetPin`, `Unlock`,
`Suspend`, `Activate`, `GrantApp`, `RevokeApp`, `SignIns`, `ListUnlockKeys`,
`RevokeUnlockKey`. Devices:
`CreateEnrolmentCode`, `List`, `Get`, `Suspend`, `Activate`, `Revoke`.
Policies: `Get`, `Put`, `Update`, `DeletePhotos`. Timestamps are RFC 3339 strings; the action methods
return only an error (the platform's `{ message }` is discarded). Offline
verification of a field access token is `auth.FieldTokenVerifier`;
`Introspect` is the online check that the session is still live.

### Scheduled jobs

Mount `Runner.ProcessSigned` at the job's `target_url`. The platform signs
every firing (`X-FlowCatalyst-Signature` and `X-FlowCatalyst-Timestamp`,
HMAC-SHA256 hex over `timestamp + rawBody`); pass the raw body and the two
headers and the runner verifies before it parses, locks or runs anything:

```go
runner := scheduledjobs.NewBuilder(api, lockProvider).
	RequireSignature(). // refuse firings if no secret is configured
	Handler("daily-rollup", rollup).
	Build()

http.HandleFunc("POST /webhooks/scheduled-job", func(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
	if err != nil {
		http.Error(w, "bad body", http.StatusBadRequest)
		return
	}
	res := runner.ProcessSigned(body,
		r.Header.Get(webhook.SignatureHeader),
		r.Header.Get(webhook.TimestampHeader))
	switch res.Kind {
	case scheduledjobs.ResultAccepted:
		w.WriteHeader(http.StatusAccepted)
	case scheduledjobs.ResultUnauthorized:
		http.Error(w, res.Message, http.StatusUnauthorized)
	case scheduledjobs.ResultNotFound:
		http.Error(w, res.Message, http.StatusNotFound)
	default:
		http.Error(w, res.Message, http.StatusBadRequest)
	}
})
```

The secret is `Builder.SigningSecret(...)`, else the
`FLOWCATALYST_SIGNING_SECRET` environment variable. With neither, firings run
unverified and one warning is logged per runner; `RequireSignature()` turns
that into `ResultUnauthorized`. `Runner.Process(raw)` has no headers and
cannot verify: use it only for trusted in-process callers.

### Receiving event deliveries

A webhook delivery body is a JSON envelope (`id`, `type`, `attemptNumber`,
optional `time`, `source`, `subject`, `correlationId`, `messageGroup`,
`clientId`, `clientCode`, `dataContentType`, `contextData`, and the event
payload in `data`).
Verify the signature over the raw body, then parse the same bytes:

```go
type OrderPlaced struct {
	OrderID string  `json:"orderId"`
	Total   float64 `json:"total"`
}

d, err := webhook.ParseDelivery[OrderPlaced](body) // or webhook.RawDelivery
if err != nil {
	var de *webhook.DeliveryError // de.Code, de.Field; errors.Is(err, webhook.ErrDeliveryMissingField) etc.
	http.Error(w, err.Error(), http.StatusBadRequest)
	return
}
// d.ID is the idempotency key: identical on every retry. d.AttemptNumber >= 1.
legacyID, ok := d.ContextValue("sourceEventId") // the event's context data
```

`d.ContextData` is the event's context data, the `{key, value}` entries its
producer attached (for a dispatch job created directly, the job's metadata), in
the order sent; a key may repeat and `ContextValue` returns the first. It is
empty when there is none, and from a platform older than 2026-12-10. A
`contextData` that is not a list of objects with string `key` and `value` is a
`DeliveryInvalidField` error.

Absent and `null` optional members both read as the zero value; unknown
members are ignored. `data` is a JSON string when the stored payload was not
valid JSON. A **data-only** subscription sends the bare payload with no
envelope; do not use `ParseDelivery` for it, unmarshal your payload type directly.

## Packages

| Package | Purpose |
|---|---|
| `usecase` | `DomainEvent`, `EventMetadata`, `ExecutionContext`, typed `*Error`, the sealed `Result[E]`, audit redaction. No I/O. |
| `usecaseop` | The use-case envelope: `Operation[C,E]` (Validate / Authorize / Execute → `Plan`, with `Plan.Dispatch` for dispatch jobs), `Run`, `TxOperation` / `RunTx` for multi-aggregate operations. |
| `usecasepgx` | pgx unit of work: `New`, `Persist[A]`, `Sink` / `DispatchJobSink`, `Commit*` / `EmitEvent` (with `WithDispatchJobs`), `Run` / `RunErr` with `TxScopedUnitOfWork`. |
| `outbox` | The outbox rows (event, audit, dispatch job), the `INSERT`, `DispatchJob` and its validation. No I/O. |
| `outboxpgx` | The use-case `Sink` (a `DispatchJobSink`) writing to `outbox_messages` via pgx, plus the lower-level `WriteDispatchJob`. |
| `outboxsql` | `Writer` for `database/sql` (Postgres, MySQL) and the table DDL. |
| `sync` | `DefinitionSet` + `Synchronizer`: declarative sync of every application category. |
| `client` | Platform HTTP API client: event types, subscriptions, dispatch pools, applications, processes, principals, roles, permissions, audit logs, clients, connections, ingestions and ingestion sets, field workers/devices/policies/tokens, me, router, scheduled jobs, OpenAPI, docs. |
| `auth` | Access-token claims, `TokenValidator` (JWKS), `HmacTokenValidator`, `OAuthClient`, `ClientCredentialsProvider`. |
| `webhook` | HMAC-SHA256 webhook signature verification (`Verifier` for the platform's router; `Validator` for the SDK-peer shape) and `ParseDelivery[T]`, the typed delivery envelope (`Delivery[T]` / `RawDelivery`). |
| `scheduledjobs` | `Runner` for platform-fired scheduled jobs: handlers by job code, a lock per firing, logs and completion reported back. |
| `tsid` | 13-character Crockford Base32 TSIDs, typed prefixes. |
| `cache` | Byte cache with required TTLs and JSON helpers; `MemoryCache`, `cache/postgrescache`, `cache/rediscache`. |
| `lock` | Distributed locks; `Memory`, `lock/postgreslock`, `lock/redislock`. |

## Examples

All of them build with `go build ./...` (CI does this).

| Example | What |
|---|---|
| `examples/order-service` | A use case through `usecaseop.Run`, the pgx outbox, a dispatch job on a plan. |
| `examples/dispatch-jobs` | A plan that saves an aggregate and carries two dispatch jobs (`Save(...).Dispatch(...)`); validating command-derived job fields. |
| `examples/outbox-sql` | The `database/sql` writer: event, audit row and dispatch job in one `*sql.Tx`. |
| `examples/fc-sync` | Syncing every category of one application. |
| `examples/list-event-types` | `client` with a static token or `ClientCredentialsProvider`. |
| `examples/scheduled-jobs-runner` | `scheduledjobs.Runner` behind an HTTP handler. |
| `examples/webhook-receiver` | Webhook signature verification and its error switch. |

## Developing the SDK

The SDK is developed in the FlowCatalyst platform repository (`pkg/fcsdk`) and
published here by its release script; changes made directly in this repository
are not carried back. From the platform repository's root: `make test-go-sdk` (build, vet, race tests;
the tests that need a database live in the nested module `pkg/fcsdk/tests`,
which boots its own embedded Postgres and keeps `embedded-postgres` out of
the SDK's `go.mod`: `make test-go-sdk-tests`, or `go test ./...` in that
directory),
`make lint-go-sdk`, `make go-sdk-smoke` (a scratch module consumes the SDK
through a local `replace` and through `go get` of HEAD published to a
throwaway repository), and
`RELEASE_DRY_RUN=1 make release-go-sdk BUMP=0.1.0`. The platform module uses
this tree through `replace ... => ./pkg/fcsdk`. The SDK imports nothing from
the platform. Wire references: `docs/wire-contract.md`, the OpenAPI lock
`api/openapi.lock.json`.

## v0.13.0

- **Subscription and connection states** (ACTIVE, PAUSED, DISABLED).
  `Subscriptions.Pause` now **holds**: jobs are still made for the
  subscription's events and wait, pending, until `Resume` (before, pause made
  no jobs). New `Subscriptions.Disable` turns a subscription off (no jobs are
  made; replay stays available after `Enable`) and `Subscriptions.Enable`
  turns it back on. New `Connections.Disable` (its subscriptions make no jobs;
  a new dispatch job naming it is refused with 409 `CONNECTION_DISABLED`) and
  `Connections.Enable`, both returning `*ConnectionResponse` like
  `Connections.Pause/Activate`. `Resume` refuses a DISABLED subscription
  (`SUBSCRIPTION_DISABLED`) and `Enable` a PAUSED one (`SUBSCRIPTION_PAUSED`);
  `Connections.Activate` and `Enable` likewise (`CONNECTION_DISABLED`,
  `CONNECTION_PAUSED`). `UpdateConnectionRequest.Status` accepts `DISABLED`.
  Needs a platform with these routes.
- **Delivery context data.** `webhook.Delivery` gains `ContextData`
  (`[]ContextEntry`, the envelope's `contextData`: the event's context data, or
  a directly created dispatch job's metadata, in the order sent; empty when
  absent, as from a platform older than 2026-12-10) and `ContextValue(key)`,
  the first entry's value. A malformed `contextData` is a
  `DeliveryInvalidField` error.
- **`_platform` names no client** (behaviour change; the framework's write-path
  contract, section 7, 2026-12-10). A writer configured with
  `outbox.PlatformClientCode`, or an event whose `ClientCode()` is `_platform`,
  now leaves `clientCode` out of event and audit payloads, as dispatch jobs and
  pushes already did; the platform skipped or refused such rows. The outbox
  conformance vectors are the framework's again.
- **Synthetic users.** `CreateUserRequest` gains `Synthetic` and
  `GeneratePassword`; `PrincipalResponse` gains `Synthetic` and
  `GeneratedPassword` (set only on a create that asked for one; shown once,
  never log it); `PrincipalFilters` gains `Synthetic` (`"true"` or `"false"`).
  `ResetPasswordRequest` gains `GeneratePassword` and sends `NewPassword` only
  when set; the new `Principals().ResetPasswordWithResponse` returns the
  answer with its generated password (`ResetPassword` is unchanged). Needs a
  platform with synthetic users.

## v0.9.0

- **Usage records** (`docs/metering-spec.md`): `outbox.TypeUsage`, `outbox.Usage`
  (`NewUsage`, `WithID`, `WithClientCode`, `WithCorrelationID`, `WithReference`,
  `WithMessageGroup`), `UsagePayload`, `UsageRow`, `UsageError` and its codes;
  `WriteUsage` on `outboxpgx.Sink` and `outboxsql.Writer`. Vectors in
  `outbox-usage.json`. Needs a platform whose outbox processor knows `USAGE`.

## v0.6.0

- **Field-worker unlock keys** (`docs/field-unlock-keys-spec.md`).
  `FieldWorkers().ListUnlockKeys` and `RevokeUnlockKey` (on an already revoked key it
  ends the sessions the key left), `FieldUnlockKeyListResponse`; the device's
  `UnlockKey`; the policy's `UnlockKeysEnabled` and `UnlockKeyAttestation`;
  `PinReauthDays` accepts 0 and defaults to 0.
- `FieldPolicyResponse.ToRequest` and `FieldPolicies().Update`: read, change, write
  back every field. A policy PUT replaces the policy, so a request that leaves
  `UnlockKeysEnabled` out switches unlock keys off for the client, revokes its keys
  and signs those workers out; `Put` is unchanged and sends what it is given.

## v0.5.0

- **Field-worker photos** (`docs/field-worker-photo-spec.md`). `FieldWorkers().SetPhoto`
  (raw image body, with its content type), `GetPhoto` (the size, an ETag for a
  not-modified answer; returns the bytes, the ETag and whether it was not
  modified) and `RemovePhoto`; `FieldPolicies().DeletePhotos`;
  `FieldWorkerResponse.Photo`; `FieldPolicyResponse` and `PutFieldPolicyRequest`
  gain `PhotosEnabled` and `WorkerMaySetOwnPhoto` (a PUT replaces the policy: a
  field left out takes its default, `PhotosEnabled` true and `WorkerMaySetOwnPhoto`
  false). The client sends a body of bytes as it is (it was always JSON) and can read
  an answer of bytes.

## v0.4.0

- **A token verifies only in the spelling it was issued in** (behaviour
  change; `docs/wire-contract.md`, "Token spelling"). `TokenValidator`,
  `HmacTokenValidator` and `FieldTokenVerifier` now refuse a token whose
  segments are not canonical base64url: another last character with the same
  significant bits, `=` padding, `+` or `/`, a line break, or whitespace in
  the token (for a field token, `FieldReasonMalformed`); a DPoP proof so
  spelled, with its key's `x` or `y` so spelled, or with whitespace around
  it, is `FieldReasonInvalidProof`. Before, the JWT library's decoding
  accepted these as the same token. Nothing the platform issues is affected:
  its tokens, and the field libraries' proofs, are written by standard
  encoders and are always canonical (the shared field vectors, minted before
  the change, all still verify). What stops working is only a token or proof
  someone re-spelled after it was issued, or one from a signer of your own
  with a non-standard encoder.
- **A field worker can be created without a code.** `EnsureFieldWorkerRequest.WorkerCode`
  is now optional (`omitempty`); left empty, the platform generates the code
  and `FieldWorkerResponse.WorkerCode` carries it. New
  `EnsureFieldWorkerRequest.IdempotencyKey` (only without a code): a repeat
  with the same key answers the same worker, and `Ensure` marks such a request
  repeatable. A request with a `WorkerCode` is sent exactly as before.
- **`PutFieldPolicyRequest.WorkerCodeDigits` and
  `FieldPolicyResponse.WorkerCodeDigits`**: the number of digits of a generated
  worker code (3 to 6, default 3).

## v0.3.0

- **Retries follow the request's repeatability.** Before, every request was
  retried on 408, 425, 429, 500, 502, 503, 504 and on any transport error, so a
  POST the platform had applied was sent again when its answer was lost (a
  provisioning retried after a gateway 502 was refused 409
  `ALREADY_PROVISIONED`, and its one-time secrets were gone; a create could
  make a duplicate). Now a POST or PATCH is not repeated after 500, 502, 503,
  504 or a transport failure after the request may have been sent; only the
  syncs, `FieldTokens.Introspect` and `Router.InPipelineBatch` are marked
  repeatable. 408, 425, 429 and failures before sending are still retried for
  every request. See "Retries" above.
- **New `*client.OutcomeUnknownError` and `client.IsOutcomeUnknown`**: a
  non-repeatable request that ends with 502, 503, 504 or a transport failure
  after sending returns it instead of the bare `*APIError` or transport error.
  It unwraps to them, so `errors.As(err, &apiErr)` still sees a 502. To adapt:
  test `client.IsOutcomeUnknown(err)` where you create or change something,
  read the state (for a provisioning, `Applications.GetServiceAccount`), and
  send again only if it was not applied. A POST 500 is no longer retried.
- **New `FlowCatalystClient.PostRepeatable`** for a custom POST that is safe
  to send twice.
- **`WithTimeout` bounds each attempt**, not all attempts together, so a
  repeatable request that times out can be retried. With the defaults a call
  can now take up to three timeouts plus the delays; bound it with the
  context.
- **`WithRetry(0, ...)` makes one request** (it made none and returned nil).
- **A DELETE that answers 404 on a retry** after an unknown outcome succeeds.
- **`Applications.GetServiceAccount` is back**: `GET
  /api/applications/{id}/service-account` (new on the platform) returns the
  application's `*ServiceAccountResponse` (no secret); 404 when the
  application is unknown or has no account; needs read access to the
  application and `service-account:view`. The earlier advice to call
  `ServiceAccounts().Get` with the application's `serviceAccountId` was wrong:
  that is the id of the account's service principal, not of the service
  account, so the lookup answers 404.

## v0.2.0

Security fixes; behaviour changes:

- **`webhook.Verifier.Verify` and `webhook.Validator.Validate` return
  `ErrMissingSecret` for an empty secret**, before any other check. A verifier
  built from an unset environment variable no longer accepts requests signed
  with the empty key. Constructors are unchanged (no panic).
- **`scheduledjobs.Runner.ProcessSigned` verifies with
  `FLOWCATALYST_SIGNING_SECRET`** when `Builder.SigningSecret` was not called.
  A firing with a missing, invalid or stale signature is `ResultUnauthorized`;
  no handler runs and no lock is taken. With no secret from either source it
  still runs the firing and logs one warning per runner (`log/slog`).
  `Runner.Process` is unchanged (refuses only for an explicit
  `SigningSecret`) but logs the same one-time warning when it runs a firing
  unverified.
- **New `Builder.RequireSignature()`** (default off): with no resolvable
  secret `Process` and `ProcessSigned` return `ResultUnauthorized`; `Process`
  can never verify, so with this option it always refuses.
- **New `webhook.SigningSecretEnvVar` and `webhook.SigningSecretFromEnv()`**;
  `ValidatorFromEnv` uses them.
- **Path segments are escaped** (`url.PathEscape`) in every `client` method that
  put a caller-supplied id, code, name or identifier into the URL path. Before,
  an id like `a/b?c` changed the request's path or query. Affected: scheduled
  jobs (incl. instance get/logs/log/complete), applications, clients,
  connections, dispatch pools, event types, me, openapi sync, permissions,
  principals, processes, roles, service accounts, subscriptions, audit logs.
  Ids made of `[A-Za-z0-9_:-]` are unchanged on the wire.

## v0.0.13

Behaviour changes:

- **`FieldTokenVerifier` requires `exp`**: a field token with no `exp` claim is
  refused as `invalid_token` (shared vector `missing_exp`).
- **`auth.FieldMiddleware` requires `FieldTokenVerifierConfig.BaseURL`** and
  panics at construction without it. The proof's `htu` is compared with
  `BaseURL` + request path; the `Host` and `X-Forwarded-Proto` fallback is gone.
- **`TokenValidator` accepts `token_use` `identity`** again (allowlist is `api`,
  `identity` or absent; `field` and anything else stay refused). v0.0.12's
  refusal of `identity` was an unintended break.

## Changes before 0.1.0

The platform client was audited method by method against the OpenAPI lock.
These signatures changed:

- **204 routes return only `error`** (they decoded an empty body into a
  struct before): `Applications.Update`, `Applications.EnableForClient`,
  `Applications.DisableForClient`, `Clients.Update`, `Clients.EnableApplication`,
  `Clients.DisableApplication`, `Clients.UpdateApplications`,
  `DispatchPools.Update/Archive/Suspend/Activate`, `EventTypes.Update`,
  `Subscriptions.Update`, `Processes.Update`,
  `ScheduledJobs.Update/Pause/Resume/Archive/LogForInstance/CompleteInstance`.
- **`{id}` creates return `*CreatedResponse`**, not a fabricated aggregate:
  `DispatchPools.Create`, `EventTypes.Create`, `Subscriptions.Create`,
  `Processes.Create`. (`Connections.Create` is the opposite: the platform
  answers 201 with the whole connection, so it returns `*ConnectionResponse`.)
- **Responses that were discarded are returned**: `Connections.Pause/Activate`
  (`*ConnectionResponse`), `Principals.AddRole/RemoveRole`
  (`*PrincipalResponse`), `Principals.SetRoles` (`*SetRolesResponse`),
  `Principals.GrantClientAccess` (`*ClientAccessGrantResponse`).
  `Principals.SyncUsers` returns `*SyncUsersResult` (`syncedEmails`, not
  `syncedCodes`). `Roles.ListForApplication` returns `[]RoleResponse` (the
  platform answers a bare array). `ScheduledJobs.Fire` also carries `id` and
  `scheduledJobId`.
- **Routes the platform does not have, removed**: `Applications.GetServiceAccount`
  (`GET /api/applications/{id}/service-account` did not exist then; it is back,
  see v0.3.0; point an application at an account with the new
  `Applications.LinkServiceAccount`) and
  `Applications.UpdateClientConfig` (`PUT .../clients/{clientId}` does not
  exist; use `Applications.GetClientConfig`, `EnableForClient` and
  `DisableForClient`). `ClientConfigRequest` and `SuccessResponse` are gone.
- **Query parameters match the lock**: `Applications.List(ctx, appType, active)`
  (no paging), `Clients.List(ctx)` (no filters or paging),
  `Connections.List(ctx, clientID, status)`, `EventTypes.List(ctx, *EventTypeFilters)`
  (adds subdomain and aggregate), `Processes.List(ctx, *ProcessFilters)`
  (application, subdomain, status; clientId was never accepted),
  `PrincipalFilters` gains roles, paging and sorting, and `InstanceFilters`
  drops `TriggerKind`, `From` and `To`.
- **Wrong routes fixed**: `Processes.Archive` called the hard `DELETE`; it now
  posts `/archive`, and `Processes.Delete` no longer sends a `?hard=true` the
  platform ignores. `DispatchPools.Archive` called `DELETE` (a real delete); it
  now posts `/archive`, and `DispatchPools.Delete` is new.
- **Required request members are always sent**: `UpdateConnectionRequest.Name`,
  `UpdateEventTypeRequest.Name` and `AddSchemaVersionRequest.Version` are
  required fields; `CreateRoleRequest.ClientManaged` and
  `CreateScheduledJobRequest.Concurrent/TracksCompletion` are sent when false.
  `SyncEventTypesRequest` takes `[]SyncEventTypeItem` (code, name, description:
  the sync schema has no schema or client members).

## Errors

See [ERRORS.md](ERRORS.md) for which sentinels use `errors.Is` and which typed
errors use `errors.As`, per package.

## License

Copyright © 2026 Belac (FlowCatalyst)

Licensed under the Apache License, Version 2.0 — see [`LICENSE`](LICENSE) and
[`NOTICE`](NOTICE) in this directory (the module ships its own copies; a module
download contains only this directory).
