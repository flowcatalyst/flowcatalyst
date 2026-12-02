# Error Handling

The Go SDK follows two stdlib patterns: **`errors.Is(err, Sentinel)`**
when you want to branch on a known failure kind, and
**`errors.As(err, &Typed{})`** when you need the wrapped detail. This
page lists every exported sentinel and typed error, by package, so you
can copy the right idiom without spelunking through godoc.

## Quick rules

- Anything declared as `var ErrXxx = errors.New(...)` → use
  `errors.Is`.
- Anything declared as a type (`type FooError struct { ... }`) →
  use `errors.As(err, &target)` to pull it out for inspection.
- Backend / driver failures in `cache` and `lock` each wrap that package's
  own `ErrBackend` sentinel (`cache.ErrBackend`, `lock.ErrBackend`), so
  `errors.Is(err, cache.ErrBackend)` covers a transient infra fault in that
  package. `auth` has no `ErrBackend`; its failures are the `auth.Err*`
  sentinels listed below.

## `client`

The platform HTTP client returns a typed `*APIError` for every
non-2xx response, and `*OutcomeUnknownError` when a request that is not
repeatable may have been applied but its answer was lost. There are no
sentinels; all branching is by status code on the typed value, and by
`client.IsOutcomeUnknown(err)`. A success status never produces an error:
routes that answer `204 No Content` return only an `error` (nil on success), so
there is no body to decode.

```go
import "github.com/flowcatalyst/go-sdk/client"

err := c.Principals().Update(ctx, id, &req)
var apiErr *client.APIError
if errors.As(err, &apiErr) {
    switch apiErr.StatusCode {
    case 404:
        // not found
    case 409:
        // conflict
    default:
        // log apiErr.Body for the platform's structured response
    }
}
```

Convenience methods on `*APIError`: `IsNotFound()`, `IsConflict()`,
`IsUnauthorized()`, `IsForbidden()`, `Retryable()`, `Code()`,
`Message()`.

`Retryable()` says the status is a transient one; the client itself repeats
a request only when that is safe (see "Retries" in the README).

`*OutcomeUnknownError` (fields `Method`, `URL`, `StatusCode`, `Body`, `Err`)
is returned for a POST or PATCH (other than the syncs and read-only POSTs the
SDK marks repeatable) that ended with 502, 503, 504, or with a transport
failure after the request may have been sent (reset, EOF, the attempt's
timeout). The client did not send it again. `StatusCode` is 0 for a transport
failure. It unwraps to the `*APIError` or the transport error, so the
`errors.As` above still sees a 502; test for it first:

```go
res, err := c.Applications().ProvisionServiceAccount(ctx, appID)
switch {
case client.IsOutcomeUnknown(err):
    // may have been applied: read the state before sending again
    sa, getErr := c.Applications().GetServiceAccount(ctx, appID)
    _, _ = sa, getErr
case err != nil:
    // the platform answered: a refusal (4xx) or an ordinary 500, not retried for a POST
}
_ = res
```

## `usecase`

Domain operations return `*usecase.Error`. The `Kind` field drives
HTTP status mapping via `(*Error).HTTPStatus()`. Use the constructor
functions to build them in an operation's `Validate` / `Authorize` /
`Execute`: `Validation`, `BusinessRule`, `Authorization`, `NotFound`,
`Conflict`, `Internal`. `usecaseop.Run` returns them unchanged, and wraps
a failed commit (repository, event or audit write) as an `Internal` one.

```go
import (
    "github.com/flowcatalyst/go-sdk/usecase"
    "github.com/flowcatalyst/go-sdk/usecaseop"
)

event, err := usecaseop.Run(ctx, uow, PlaceOrder(repo), cmd, ec)
if err != nil {
    if e := usecase.AsError(err); e != nil {
        http.Error(w, e.Message, e.HTTPStatus())
        return
    }
    http.Error(w, "internal", 500)
    return
}
```

The lower-level `usecasepgx.Commit*` functions return a sealed
`usecase.Result[E]`; `usecase.Into(result)` turns it into `(E, error)`.

## `auth`

A single typed `*auth.Error` for everything, branched by `Kind`. The
sentinel values exist so you can `errors.Is` against a *kind* without
caring about the message.

| Sentinel | Meaning |
|---|---|
| `auth.ErrTokenExpired` | JWT exp has passed. Refresh and retry. |
| `auth.ErrInvalidToken` | Bad signature / issuer / audience / format. Reject. |
| `auth.ErrDiscovery` | OIDC discovery or JWKS fetch failed. Network or DNS. |
| `auth.ErrTokenExchange` | `/oauth/token` or related endpoint failed. |
| `auth.ErrConfig` | Bad config (missing required field, etc.). |
| `auth.ErrCrypto` | Crypto operation failed. |

```go
ctx, err := validator.ValidateBearer(r.Context(), r.Header.Get("Authorization"))
switch {
case errors.Is(err, auth.ErrTokenExpired):
    http.Error(w, "token expired", 401)
case errors.Is(err, auth.ErrInvalidToken):
    http.Error(w, "invalid token", 401)
case err != nil:
    http.Error(w, "auth error", 500)
}
```

## `webhook`

Two parallel APIs exist:

- `Verifier` — matches THIS Go platform's router (uppercase headers, ISO8601
  millisecond timestamps; a bare Unix-seconds timestamp is rejected as
  `ErrBadTimestamp`). Sentinels:
  `ErrMissingSignature`, `ErrMissingTimestamp`, `ErrBadTimestamp`,
  `ErrStaleTimestamp`, `ErrBadSignature`, plus `ErrMissingSecret` (empty secret).
- `Validator` — same signature scheme in a different API style
  (mixed-case header constants; `Validate(signature, timestamp, payload)`).
  It also takes the router's ISO8601 millisecond timestamps, and additionally
  accepts a bare Unix-seconds integer for backward compatibility. The two
  types are otherwise equivalent; prefer `Verifier` for new code.

`Validator` sentinels — `errors.Is` branching maps to HTTP status codes:

| Sentinel | Suggested HTTP status |
|---|---|
| `webhook.ErrValidatorMissingSignature` | 400 |
| `webhook.ErrValidatorMissingTimestamp` | 400 |
| `webhook.ErrValidatorInvalidTimestamp` | 400 |
| `webhook.ErrTimestampExpired` | 401 |
| `webhook.ErrTimestampInFuture` | 401 |
| `webhook.ErrValidatorInvalidSignature` | 403 |
| `webhook.ErrMissingSecret` | 500 (caller misconfiguration; also returned by `Validate` and `Verifier.Verify` when the secret is empty) |

See `examples/webhook-receiver/main.go` for the full switch.

`ParseDelivery[T]` (the typed delivery envelope; not for data-only
subscriptions) returns a `*webhook.DeliveryError` carrying a `Code` and the
offending `Field`. Use `errors.As`, or `errors.Is` against the sentinels
(which match on `Code` alone). A malformed body is the sender's fault: 400.

| Sentinel | `Code` | Meaning |
|---|---|---|
| `webhook.ErrDeliveryInvalidJSON` | `invalid_json` | Body is not valid JSON. |
| `webhook.ErrDeliveryNotObject` | `not_object` | Valid JSON, but not an object (e.g. a data-only body). |
| `webhook.ErrDeliveryMissingField` | `missing_field` | `id`, `type` or `attemptNumber` absent/null (or `id`/`type` empty). |
| `webhook.ErrDeliveryInvalidField` | `invalid_field` | Wrong type or value: `attemptNumber` not an integer >= 1, non-string member, bad `time`. |
| `webhook.ErrDeliveryInvalidData` | `invalid_data` | `data` does not decode into `T`. |

## `cache`

| Sentinel | Meaning |
|---|---|
| `cache.ErrInvalidTTL` | Caller passed a zero / negative TTL to `SetBytes`. |
| `cache.ErrBackend` | Any driver-level I/O failure. Wrap → `errors.Is` works. |

Plus two typed errors for JSON conversion:

| Type | When |
|---|---|
| `*cache.SerializeError` | `Set` / `GetOrSet` failed to marshal the value. |
| `*cache.DeserializeError` | `Get` / `GetOrSet` failed to unmarshal stored bytes into `T`. |

```go
v, ok, err := cache.Get[User](ctx, c, "u:1")
var de *cache.DeserializeError
switch {
case errors.As(err, &de):
    // stored bytes don't match T — schema migration?
case errors.Is(err, cache.ErrBackend):
    // network / DB hiccup; usually retryable
}
```

## `lock`

| Sentinel | Meaning |
|---|---|
| `lock.ErrInvalidTTL` | Caller passed a zero / negative TTL to `Acquire`. |
| `lock.ErrBackend` | Driver-level I/O failure. |

`Acquire` returns `(nil, nil)` on contention — that's **not** an
error. The error path is reserved for backend faults.

```go
h, err := lp.Acquire(ctx, key, 30*time.Second)
switch {
case err != nil:
    // ErrInvalidTTL or wrapped ErrBackend
case h == nil:
    // contended; another holder owns the key
default:
    defer h.Release(ctx)
    // critical section
}
```

## `scheduledjobs`

The `Runner.ProcessSigned` and `Runner.Process` entry points never return
an error — they return a `Result{Kind: ...}` value the caller maps to HTTP
status (`ResultAccepted` 202, `ResultBadRequest` 400, `ResultUnauthorized` 401,
`ResultNotFound` 404). `ResultUnauthorized` means the firing's signature is
missing, invalid or stale, or `RequireSignature()` is set and no signing secret
is configured. Mount `ProcessSigned` with the raw body and the
`X-FlowCatalyst-Signature` / `X-FlowCatalyst-Timestamp` headers. Background
failures (handler panics, lock-acquire failures, callback failures)
are surfaced via the `OnError` hook, which receives a `*RunnerError`
carrying an `ErrorKind`:

| Kind | Meaning |
|---|---|
| `scheduledjobs.ErrCallbackFailed` | `/log` or `/complete` API call failed. |
| `scheduledjobs.ErrLockFailed` | Lock acquire or release failed. |
| `scheduledjobs.ErrHandlerPanicked` | User handler returned an error or panicked. |

```go
runner := scheduledjobs.NewBuilder(api, lp).
    OnError(func(err error, env *scheduledjobs.Envelope) {
        var re *scheduledjobs.RunnerError
        if errors.As(err, &re) && re.Kind == scheduledjobs.ErrLockFailed {
            metrics.LockFailures.Inc()
        }
        log.Printf("runner: %s instance=%s: %v", env.JobCode, env.InstanceID, err)
    }).
    Build()
```

## `outbox`, `outboxpgx`, `outboxsql`

No sentinels. The writers return:

- a plain `error` from building the row, before anything is written: a
  dispatch job that breaks the batch endpoint's rules
  (`outbox.DispatchJob.Validate`; the messages are the framework's, e.g.
  `dispatch job targetUrl must be an absolute http(s) URL with a host and no
  user info`), an event with no id or type, an event whose `ToDataJSON` fails
  or returns invalid JSON, a command that cannot be serialised for its audit
  row, an invalid table name;
- the driver's error from the `INSERT` (`pgx` / `database/sql`), unwrapped.

Inside `usecaseop.Run` / `usecasepgx.Commit*` both surface as a
`usecase.Internal` error (`EVENT_WRITE`, `DISPATCH_JOB_WRITE`, `AUDIT_WRITE`)
wrapping the cause, and the transaction rolls back.

Dispatch jobs on a plan (`Plan.Dispatch`, `usecasepgx.WithDispatchJobs`) are
checked before the transaction opens, so these write nothing:

| Code | Kind | When |
|---|---|---|
| `DISPATCH_JOB_INVALID` | `internal` | a job breaks a 7a rule; `Message` is the rule's text exactly (as `DispatchJob.Validate` returns it), `Details["index"]` the job's position |
| `DISPATCH_JOB_UNSUPPORTED` | `internal` | the `UnitOfWork`'s sink is not a `usecasepgx.DispatchJobSink` |

Check job values that come from the command in `Validate` (see
`examples/dispatch-jobs`), so the caller gets a `validation` error (400)
rather than `internal`.

## `sync`

`Synchronizer.Sync` never returns an error — per-category failures are
captured on the returned `*Result`. Subscriptions are not sent when the
connections sync failed (their `Error` says so). `SkippedRoles` and
`PasswordHashIgnored` on the principals result are **not** errors: the
sync applied, those names/hashes were left out.

```go
r := sync.NewSynchronizer(c).Sync(ctx, set, sync.DefaultOptions())
if r.HasErrors() {
    for cat, msg := range r.Errors() {
        log.Printf("sync category %s failed: %s", cat, msg)
    }
}
```
