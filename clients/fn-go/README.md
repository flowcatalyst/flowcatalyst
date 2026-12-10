# clients/fn-go

The Go guest SDK for FlowCatalyst functions (plan `docs/function-runner-plan.md`
§9). Package `fn`, zero third-party dependencies, Go 1.24+.

Write handlers as plain `net/http`:

```go
package main

import (
	"net/http"

	fn "github.com/flowcatalyst/flowcatalyst/clients/fn-go"
)

var greeting = fn.Config("GREETING")

func init() {
	fn.Open("GET /healthz", health)
	fn.Platform("GET /hello/{name}", hello)
}

func main() {}

func health(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) }

func hello(w http.ResponseWriter, r *http.Request) {
	g, found, _ := greeting.Get(r.Context())
	if !found {
		g = "Hello"
	}
	w.Write([]byte(g + ", " + r.PathValue("name")))
}
```

## Platform endpoint reach

A `fn.Platform` endpoint is answered only for callers that reach the function's client (anchor
callers always reach every function; a function with no client is reached by anchor callers only).
This is a default: an endpoint that previously relied on being callable with any client's token
must now declare `fn.AnyClient()`, which writes `"reach": "any"` in the describe document. The
handler must then do its own checks on the caller. `AnyClient` is valid only on `Platform`;
using it on `Webhook` or `Open` panics at registration. Nothing is written for the default.

```go
fn.Platform("GET /api/catalog", catalog, fn.AnyClient())
```

## Trust model

**Trust model (owner ruling 2026-10-21).** Functions are first-party code. Everything a
function runs is written, reviewed and published by the people who operate this platform, in
order to provide services to their customers. Customers never publish or run their own code on
FlowCatalyst, there are no plans for them to, and nothing here may be built, documented, exposed
or configured to allow it. The sandbox (WebAssembly, capability declarations, limits, deadlines)
exists for fault isolation, least privilege and fair sharing between our own functions. It is not
designed, hardened or tested to contain a hostile author. Treat any idea of letting a customer or
other third party run code here as a new product that needs a new owner decision first: it would
need real hardening (VM-level isolation, per-tenant pools, CPU and memory quotas), which this
system does not have.

## Package layout

- `frame.go` — the ABI v1 frame codec (`u32 LE metaLen | meta JSON | body`),
  portable, no build tag.
- `host.go` — the `host` interface that separates ABI transport from SDK
  logic, plus the shared `*Error`/error-code vocabulary.
- `abi_wasip1.go` (`//go:build wasip1`) — the entire ABI surface: the two
  `fc` host imports (`call`/`take`) and the four guest exports
  (`fc_abi_v1`, `fc_alloc`, `fc_handle`, `fc_describe`).
- `abi_other.go` (`//go:build !wasip1`) — a settable `FakeHost` so the rest
  of the package runs under a normal `go test` on the host OS.
- `registry.go`, `endpoint.go`, `subscribe.go`, `schedule.go`, `config.go`
  — the `init()`-time declaration API (`Webhook`/`Platform`/`Open`,
  `Subscribe`, `Schedule`, `Config`/`Secret`/`DB`, `HTTPAllow`, `Emits`).
  `Subscribe` takes `Mode`, `MaxRetries`, `DataOnly`, `SubTimeout`, and the optional
  `SubPool("orders-pool")` (the subscription's jobs use that dispatch pool instead of the
  function's own `fn-<address>`) and `SubConnection("orders-conn")` (the connection's service
  account signs the deliveries, so it must be the account the function verifies webhook
  deliveries with; pausing the connection holds the jobs, disabling it stops them being made),
  written to describe as `pool` and `connection` only when given.
- `describe.go` — builds the `fc_describe` JSON document (plan §5.4) from
  the registry; never touches a host import.
- `dispatch.go` — turns a request frame into an `*http.Request`, runs it
  through the registered `http.ServeMux`, and turns the response back into
  a frame. Recovers handler panics into `500 {"error":"FUNCTION_PANIC"}`.
- `caller.go`, `invocation.go` — `Caller`/`Principal` (with the platform's
  wildcard `HasPermission` semantics) and `Invocation` accessors, both read
  from the request context dispatch.go populates.
- `respond.go` — `Retry`/`Reject` helpers for the retry/terminal-outcome
  contract (plan §13.2).
- `log.go` — an `slog.Handler` over host op 1.
- `http.go` — `HTTPClient()`, an `*http.Client` whose `RoundTripper` runs
  over host op 4, forwarding the request context's deadline as `timeoutMs`.
- `job.go` — `Dispatches` (declare a target function and webhook path; `DispatchConnection("yard-conn")`
  is REQUIRED, `Dispatches` panics at registration without it, and names the connection the jobs go through:
  pausing it holds them PENDING, its service account signs them; optional `DispatchPool("yard-process-pool")`
  names the dispatch pool; declared only, resolved by the platform on every call) and `Dispatch`
  (`fn.Job{Target, Path, Payload, Metadata, …}` → job id), wrapping host op 11; same error classes
  as `Emit`; not idempotent (see `docs/function-runner-plan.md` §8.7).
- `platformtoken.go` — `UsesPlatformToken()` declares the capability (describe key `platformToken: true`) and
  `PlatformToken(ctx, fn.Refresh())` returns a FlowCatalyst access token (host op 15) to send as a bearer to
  another first-party application that accepts FlowCatalyst tokens. It is the service account linked to the
  function's application; the function holds no secret. The host caches the token and renews it before it
  expires, so call it per request; `fn.Refresh()` skips the cache (after a 401 from the target). Never log it.
  Errors are `*Error` (`errors.Is(err, ErrRetryable)` for `UNAVAILABLE`; `NOT_DECLARED`, `NOT_ALLOWED`,
  `DEADLINE` are final); an older runner's `UNKNOWN_OP` becomes an error saying the runner does not support
  platform tokens.
- `trace.go` — trace logs (host ops 12/13): `TraceContexts` declares named contexts (describe key
  `traceContexts`; a bad declaration panics at registration), `Trace(ctx, "orders", msg, data, fn.WithLevel(..),
  fn.WithReference(..))` records, `Tracing(ctx, "orders")` says whether the context is live for this invocation,
  `SetReference(ctx, ref)` (host op 14) stamps the business key on every later record of the invocation,
  including the runner's built-in http and log records (this needs a runner that knows op 14; an older runner
  stamps only trace records); a per-call `WithReference` applies to that record only. A context description is
  at most 200 bytes of UTF-8. A no-op unless an operator switches the
  context on for a limited time; none of these can fail (an older runner's `UNKNOWN_OP`, `NOT_DECLARED` — one
  stderr warning per context — and `TOO_LARGE` are swallowed). See `docs/published/60-functions.md`.
- `event.go` — `Emit`, wrapping host op 5; `errors.Is(err, ErrRetryable)`
  distinguishes platform trouble (`UNAVAILABLE`) from a permanent refusal.
- `db.go` — a `database/sql` driver registered as `"fc"` over host ops
  6-10 (query/exec/begin/commit/rollback), with an order-preserving row
  decoder (`DBBinding.SQL()`).

## Testing

```
go test ./...
```

Every capability wrapper (config, secret, http, emit, db, log) and the
dispatch path are tested against `FakeHost` on the host OS — no wasm runtime
needed. `db.go`, `dispatch.go` and the declaration API each have dedicated
`_test.go` files; `describe_test.go` pins the exact `fc_describe` JSON shape
with a golden-style structural comparison.

## Local development loop

1. **Unit tests** (`go test ./...`) run your handlers against a fake host in milliseconds.
2. **`fcdev fn dev [dir]`** builds the project, serves it on the *real* function
   runner at `127.0.0.1:8099` (no platform needed), and rebuilds and hot-reloads on
   every save. A failed rebuild keeps the last good build serving. Add
   `--send sample.xml --path /events/x` to replay a request after every reload and see
   the response, emitted events and would-be dispatch jobs. See `docs/fcdev-fn-dev.md`.
3. **`fcdev fn deploy`** to a non-production platform for what a local run cannot
   check: signing, pool and connection existence, real delivery.

## Building the example to wasm

```
make build-hello
```

This runs:

```
GOOS=wasip1 GOARCH=wasm go build -buildmode=c-shared -o examples/hello/hello.wasm ./examples/hello
```

`examples/hello` declares an open health check, a platform-authenticated
greeting that reads a declared config value and the caller's principal, and
a webhook endpoint that emits an event. The built `.wasm` is not committed;
run `make build-hello` locally (or `make clean` to remove it).

As measured on this checkout (darwin/arm64, Go 1.27.1): `hello.wasm` is
**7,634,743 bytes** unstripped, **7,493,869 bytes** with `-ldflags="-s -w"`.
This is larger than the plan's §2.1 standard-Go reference point (4.4 MB) —
expected, since that guest's `.wasm` was presumably measured with symbols
stripped and/or a smaller Go/toolchain version; `-ldflags="-s -w"` only
narrows the gap here. `wasm-opt -Os` on this binary fails to validate
(reports "error validating input" partway through `memory.copy` lowering):
wasm-opt 133 does not yet fully understand every feature Go 1.27's wasip1
`c-shared` output emits. Not required by this work package's spec (only the
Rust build lists `wasm-opt` as optional) but noted here as a real gap for
whoever picks up further wasm-size work in phase 0/2.

## Decisions where the plan was silent

- `DB(name).SQL()` params: `[]byte` values are base64-encoded (standard
  encoding) into the JSON `params` array element; `time.Time` uses
  `RFC3339Nano` (an explicit task requirement). The host side (out of this
  work package's lane) must mirror the `[]byte` choice for bytea columns to
  round-trip, since the wire carries no per-parameter type tag.
- `db.query` rows: nested JSON/JSONB column values are re-marshaled to a
  JSON string `driver.Value` rather than exposed as a Go map/slice — the
  ABI's row JSON has no column-type metadata, so the SDK can't tell a
  JSON/JSONB column from any other nested value; callers who know a column
  is JSON/JSONB can `json.Unmarshal` the returned string themselves.
- Endpoint `method` is always emitted in `fc_describe` (every
  `Webhook`/`Platform`/`Open` registration requires an explicit "METHOD
  /path" pattern), even though the plan's §5.4 example shows a bare
  `/healthz` entry with no `method` key. The schema marks `method` optional,
  so always including it is valid; the SDK favours requiring an explicit
  method at every call site over supporting a method-less registration.
- `Reject(w, reason)` writes `reason` as a plain-text response body (no
  wrapping JSON envelope); `reason == ""` writes no body.
