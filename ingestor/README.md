# Ingestor

The runtime that reads sources and turns what it reads into dispatch jobs on a FlowCatalyst platform.

An **ingestion** is defined on the platform (see `docs/ingestion-design.md` in the platform repository):
a source, how a payload is split into records, and the dispatch job each record becomes. The platform
stores the definitions, the leases, the state and the reports. This runtime is the part that touches the
sources. It is optional: a platform without a runtime simply has no ingestions running.

```
platform  <--  /api/ingestion-runtime/v1  --  ingestor runtime  --  SFTP, S3, SQS, RabbitMQ, a database,
 (poll, report, state, jobs, secrets)                                 an API, HTTP push, a Camel route,
                                                                      or a kind an extension adds
```

The runtime talks to the platform only through that API, as a service account:

| Call | What for |
|---|---|
| `POST /poll` | every `INGEST_POLL_INTERVAL`: the live ingestions this runtime should run, the lease length, pending "test connection" requests. Sends `contractVersion` 2, the kinds the runtime adds (`kinds`), the built-in kinds it runs (`builtinKinds`) and this process's `instanceId` |
| `POST /report` | route states, exchange counts (with `polls` and `lastPollAt`), failures and test answers |
| `POST /leases/release` | gives back the leases of single-owner ingestions whose routes have actually stopped: after a round stopped ones the platform no longer lists (`goodbye: false`), and once at shutdown (`goodbye: true`, even with none). Below, "Leases, stopping and shutting down" |
| `POST /traces` | trace records (poll, exchange, http, error) captured while an operator has tracing on for an ingestion; redacted in the runtime before they leave it. See the repository's `docs/ingestion-trace-design.md` |
| `GET/PUT /state/{ingestionId}/{key}` | the watermark or cursor of a polled source, kept on the platform so it follows the ingestion to another runtime |
| `POST /ingestions/{id}/jobs` | the **only** way jobs are created: the runtime sends records, the platform builds each job from the ingestion's own target (URL, pool, connection, signer, client); for an `EVENT` target it stores one event per record instead, and the answer says which (`kind`) |
| `GET /ingestions/{id}/secrets/{name}` | the **only** way secrets are read: only secrets the ingestion's live definition binds; logged on the platform as security telemetry (not an audit row per read; a refused fetch is audited) |

### Contract version 2, and what was added to it

Every addition keeps `contractVersion` 2; a platform that predates a field ignores it.

- **`builtinKinds`** in the poll: `sftp`, `http`, `rabbitmq`, `sqs`, `s3`, `database-poll`, `api-poll` (not the
  `custom` envelope; extension kinds and `camel-route` are in `kinds`). A newer platform hands an ingestion of a
  built-in kind only to a runtime that names it.
- **The poll answer is read one ingestion at a time.** An ingestion whose definition this runtime cannot read
  (a source kind, a variant or an enum value of a newer platform) is reported as a `FAILED` route with
  `definition not supported by this runtime version` (and the source kind when it is one the runtime does not
  know); a route an earlier version of it had is stopped. The other ingestions run. A test whose definition
  cannot be read is answered `FAILED` with the same reason. The poll itself never fails for one of them.
- **`category`** on a `REJECTED` failure: `payload` when the payload could not be read, `rejected` when the
  platform refused its jobs for good. The platform shows a `rejected` one as a notice to dismiss, with the
  platform's own message.
- **`acceptAnyHostKey`** on an `sftp` source (below).
- **Idempotency keys** (`externalId`) on the records (below).
- **`instanceId`** in the poll: a random UUID made once per process start, also sent with every lease release.
  A newer platform refuses a poll with `409 RUNTIME_ID_IN_USE` while another process that polled within one
  lease, and has not said goodbye, holds the same `runtimeId` (below).
- **`POST /leases/release`** `{runtimeId, instanceId, ingestionIds (0..1000), goodbye}`, answered
  `200 {released}`. A platform that answers it `404` predates it: the runtime says so once at INFO and does not
  call it again until it restarts.
- **A lease too short for the poll interval** (it would end before the next round could renew it) runs no
  single-owner ingestion, as before, and now reports each of them as a `FAILED` route with
  `the lease (<lease>) is too short for the poll interval (<interval>)` (ISO-8601 durations, such as
  `the lease (PT30S) is too short for the poll interval (PT1M)`), so the platform shows why and can move them.

### When the platform refuses jobs

A jobs request the platform answers with a client error it would repeat (any 4xx but 401, 403, 408, 409,
425 and 429), or with a refusal of one of its records, is **permanent**: the payload is let go of exactly as
one that cannot be read (an SFTP or S3 file moves to `.rejected`, an SQS message is deleted, a RabbitMQ message
is rejected without requeue so it dead-letters, a database poll's watermark or status and an API poll's cursor
move past it, an HTTP caller gets `422 REFUSED`), so the source keeps moving, and a `REJECTED` failure with
`category: rejected` and the platform's message is reported. Jobs already made from earlier records of the
payload stay made.

Anything else (5xx, no answer, 408, 409 such as a lease or a paused target, 425, 429, and 401/403 after the
token was dropped so the next call fetches a new one) is **transient**: the batch is sent again after 0.5 s and
1.5 s, and if the third attempt fails the exchange fails and the source keeps the payload and offers it again
(the file stays, the message comes back, the watermark stays).

### Sizes

| | The platform takes | The runtime sends |
|---|---|---|
| a jobs request | 10 MiB of JSON, 1000 records | batches cut at the ingestion's `batchSize` (at most 1000) **and** at 8 MiB of serialised JSON, measured as sent; a record over 8 MiB goes alone, one over 10 MiB is the payload's fault (`REJECTED`, `category: payload`) |
| a report | 4 MiB of JSON; 2000 routes and windows, 500 failures, 20 test answers | under 4 MiB by measured size, oldest first; what does not fit goes in the next report. At most 100 unsent test answers are kept |

NUL characters are taken out of every message, error, step and excerpt (the platform's database cannot store
them). A report the platform refuses with a client error is dropped with a log line. A report that fails 5
times in a row while the platform answers polls is taken to carry something the platform cannot store: its
failures and test answers are dropped with an error log line, so reporting goes on; the counts are kept.

## Kinds

Built in: `http`, `sftp`, `s3`, `sqs`, `rabbitmq`, `database-poll`, `api-poll`. Added by extensions: any
other kind — either a Java extension (the `generator` example is in `ingestor-extensions/generator`) or a
standalone Apache Camel 4.24 source Kamelet (`kamelet-<name>`, see [docs/kamelets.md](docs/kamelets.md)
and `examples/kamelet-example`). `camel-route` is a kind the
runtime reports only when `INGEST_CAMEL_ROUTES_ENABLED=true`; the platform then requires
`platform:ingestion:ingestion:route` of whoever writes one, a permission only anchor users can hold, because a
route runs with the runtime's own network, identity and environment. See [docs/camel-routes.md](docs/camel-routes.md).

A polled source (`sftp`, `s3`, `database-poll`, `api-poll`, any extension kind, `camel-route`) runs on one
runtime at a time, under a lease the poll renews; a runtime that cannot renew it stops the route before it
ends. `http`, `sqs` and `rabbitmq` run on every runtime that carries them.

HTTP ingestions are posted to the runtime: `POST /ingest/{client}/{code}` (the client's identifier or its
platform id), or `POST /ingest/{application}/{client}/{code}` when two applications have an ingestion of the
same code for the client (the short form answers `409` then). Failed logins are limited: an address that fails
20 times in a minute against one ingestion is answered `429` (with `Retry-After`) without its credentials being
checked until its wait is over; other addresses and other ingestions are not held up.

The listener checks, in order: the login (bearer, basic or a FlowCatalyst token), the ingestion's `rateLimit`, the
source's `accept` (`415` for a media type it does not take; `400` for an empty body, or one that is not the JSON,
non-empty JSON object or XML it must be, a `DOCTYPE` being refused outright), then the headers. `X-Message-Group`
(`^[A-Za-z0-9_.:-]{1,128}$`, else `400`) becomes every record's group as `<ingestion id>:<value>`, and
`X-Correlation-Id` (at most 100 characters, else `400`) every record's correlation id. It answers `202` only after
the platform has the jobs: `{"accepted":true,"jobId"}` for a payload that is not split, `"jobIds"` in record order
for one that is, and `eventId` / `eventIds` when the ingestion's target is an event; `503` means send it again, and
with an `Idempotency-Key` a resend answers the same ids. The reader's description, with examples, is "HTTP
ingestions" in `docs/published/80-ingestion.md`.

### SQS queues

An `sqs` source long-polls (20 s) and takes up to 10 messages a poll, asking SQS how many times each has been
received (`ApproximateReceiveCount`). The route deletes a message itself once its exchange ends without failing:
its jobs are made, or it was rejected (unreadable, or refused for good by the platform). A message whose jobs the
platform did not take is not deleted and comes back after the queue's visibility timeout. A delete that fails is
a failed commit, as a file not moved: a `SOURCE` failure `read and sent, but could not be deleted from the queue:
<why>; it will be read again`, the route `FAILING`, and the next poll paced; the message comes back and its
identity keeps it from making new jobs. A message received more than 5 times (it keeps failing, or it is not
being deleted) is reported: a WARN naming the queue and the count, and a `SOURCE` failure, each at most once a
minute for the ingestion, not once a message; the route is not `FAILING` for it.

**Give every source queue a dead-letter queue** (a redrive policy with a `maxReceiveCount`, 5 to 10). The
platform keeps a record's identity for 7 days and SQS keeps a message up to 14: a message that is never deleted,
or that keeps failing, would otherwise come back after the 7 days and make its jobs again.

### SFTP host keys

An `sftp` source checks the server's host key against `knownHosts` (a `known_hosts` line). Without one the
route **does not start** and is reported `FAILED` (and logged at WARN) with `the sftp source has no known host
key`, unless the definition sets `acceptAnyHostKey: true`, which connects without checking who the server is
(anyone who can intercept the connection is sent the login) and logs a WARN line each time the route starts.

### Which addresses a source may reach

A host a definition names (an SFTP or RabbitMQ host, a JDBC URL's hosts in the `//host` or Oracle `@host` form,
an API and its token or login endpoint) is resolved, and **every** address it resolves to is checked, when the
route starts and again before each connection (each SFTP or database poll, each API request, each RabbitMQ
connect and reconnect). Refused: loopback (`127.0.0.0/8`, `::1`), link-local (`169.254.0.0/16`, `fe80::/10`,
where cloud metadata services answer), unspecified and "this network" (`0.0.0.0/8`, `::`), and the metadata
addresses `100.100.100.200` and `fd00:ec2::254`, also inside an IPv4-compatible or NAT64 IPv6 address. Private
ranges (`10/8`, `172.16/12`, `192.168/16`, `fc00::/7`) are allowed. Loopback is allowed only when `APP_ENV` is
`local` or `test` (fcdev). The JVM keeps a resolved name for 30 s (`networkaddress.cache.ttl`), and every
client resolves through the JVM (the HTTP client's own DNS resolver is switched off, `vertx.disableDnsResolver`),
so the client that connects right after the check gets the same answer and a name re-pointed in between (DNS
rebinding) does not get through. A start that is refused is a `FAILED` route; a poll that is refused is a `SOURCE` failure and
the route is `FAILING`. S3 and SQS are not checked (their hosts are AWS's, or `INGEST_AWS_ENDPOINT`), nor are
extensions' own connections or Camel routes (which run with the runtime's network by design).

### Idempotency keys

Each record's job carries `externalId` = the SHA-256 (hex) of the **identity of the payload it came from** and
the record's position in it (`<identity>#<index>`, from 0). The platform answers a record sent again under the
same key with the job it made first, so a payload read twice (a retry after a timeout, a message redelivered, a
file read again because it was not moved, the ingestion moving to another runtime) makes its jobs once. The key
is made from where the payload came from, never from its content alone: two different payloads must not share
one.

| Kind | Identity | Without one |
|---|---|---|
| `sftp` | `<host>:<absolute path>@<modified time>\|<size>` | |
| `s3` | `<bucket>/<key>@<ETag>` | |
| `sqs` | `<queue URL>\|<message id>` | |
| `rabbitmq` | `<queue>\|<message-id property>`, when the publisher set one | no key |
| `database-poll`, `status` track | `<ingestion id>\|<key column>=<value>`; each row is one record (`#0`) | |
| `database-poll`, `watermark` track | `<ingestion id>\|<column>=<value>/<place among the rows of that value>` | |
| `api-poll` with a `cursor` | the request: `<url>?<param>=<cursor sent>` | no key without a cursor (every poll asks the same address) |
| `http` | the caller's `Idempotency-Key` request header | no key: a request sent again makes its jobs again |
| an extension kind | what the extension gives (`PayloadIdentity`, see [docs/extensions.md](docs/extensions.md)) | no key |
| a Kamelet kind (`kamelet-*`) | `flowcatalyst.io/payload-identity` annotation (or built-in header rule for `kafka-source`, `smb-source`, `debezium-postgresql-source`) | no key |
| `camel-route` | the exchange property `ingestPayloadIdentity`, if a step sets it | no key |

Consequences to know: the platform keeps a key for 7 days, so a `status`-track row set back to pending within
that time is **not** dispatched again (give it a new key value, or use a watermark); rows that share a watermark value are keyed by
their place in the database's order, which is stable only if the order of ties is; an API poll whose answer
gives no new cursor asks the same request again, and its records are keyed as before (new records at new
positions get new keys, a record at a position already keyed is taken as already sent).

The jobs of one payload share a `messageGroup` (and `correlationId`): `<ingestion id>:` and the start of the
SHA-256 of its identity, or of its content when it has no identity and is held whole (an HTTP body, a
message), so a payload read again lands in the same group. An HTTP caller can name the group
itself with `X-Message-Group` (and the correlation id with `X-Correlation-Id`).

## Running it

You need a platform with ingestion enabled (`FC_INGESTION_ENABLED=true`, on by default in `fcdev`), and a
service account for the runtime holding the platform role `platform:ingestion-runtime`. The role is platform-wide: the runtime routes reach every client's and every application's ingestions, however the
account was provisioned, so one fleet serves them all. With more than one runtime instance the platform spreads the polled
sources evenly over the live ones (fair share). An instance that shuts down gives back the leases of the routes it stopped
cleanly and says goodbye, so the others take them at their next poll; one that stops polling without that (killed, or a
route that would not stop) hands its share over once its leases expire.

```
java -jar ingestor-runtime-X.Y.Z-all.jar        # from a directory that holds config/application.yaml
```

The jar reads `config/application.yaml` from its working directory and does not start without it (the image has it); without the file `flowcatalyst.application` is unset and the start fails. Or the image `flowcatalyst/ingestor:X.Y.Z`. Under `fcdev`, the dev tool fetches the released jar and runs
it for you; a deployment runs it as its own service (a container or a process beside the platform).

### Configuration

Every value is a key in `config/application.yaml` and an environment variable named after its path.

| Environment variable | Key | Default | |
|---|---|---|---|
| `FLOWCATALYST_BASE_URL` | `flowcatalyst.base-url` | `http://localhost:8080` | the platform. Anything but `localhost` development must be `https` |
| `FLOWCATALYST_CLIENT_ID` | `flowcatalyst.client-id` | | OAuth client id of the runtime's service account. **Required** |
| `FLOWCATALYST_CLIENT_SECRET` | `flowcatalyst.client-secret` | | its secret. **Required**; or `config/secrets.local.yaml` (never committed) |
| `FLOWCATALYST_APPLICATION` | `flowcatalyst.application` | `ingestor` | names the account's application to the client library; the runtime API does not use it |
| `INGEST_RUNTIME_ID` | `ingest.runtime-id` | `runtime-<hostname>` | names this runtime; two running runtimes must never share one. `[A-Za-z0-9._:-]`, at most 100. A second live process under the same id is refused by the platform (`409 RUNTIME_ID_IN_USE`): it renews no lease, logs an ERROR every round, fails readiness, and keeps polling until the other is gone |
| `INGEST_EXTENSIONS_DIR` | `ingest.extensions-dir` | unset | a directory of extension jars and/or standalone `*.kamelet.yaml` source Kamelets, loaded at start in addition to those on the class path |
| `INGEST_EXTENSIONS_MANIFEST` | `ingest.extensions-manifest` | unset | `s3://<bucket>/<key>` of a manifest pinning extension jars and/or `*.kamelet.yaml` files (same bucket, SHA-256 checked) to load at start; exclusive with files in `INGEST_EXTENSIONS_DIR`. See [docs/extensions.md](docs/extensions.md) and [docs/kamelets.md](docs/kamelets.md) |
| `INGEST_CAMEL_ROUTES_ENABLED` | `ingest.camel-routes-enabled` | `false` | report and run the `camel-route` kind |
| `INGEST_KAMELETS_REQUIRED_PERMISSION` | `ingest.kamelets-required-permission` | unset | optional default platform permission required to create or change Kamelet source ingestions (unset: same RBAC as Java extensions; individual Kamelets can override via `flowcatalyst.io/required-permission`) |
| `INGEST_POLL_INTERVAL` | `ingest.poll-interval` | `PT1M` | how often to poll and report. The platform's lease is 3 minutes |
| `INGEST_FUNCTIONS_ENABLED` | `ingest.functions-enabled` | `true` | host JVM functions (docs/jvm-functions-in-ingestor.md): fetch the pool's desired state from the platform's function control plane, load the `jvm` versions in it and serve `/fn/{address}[@{alias}\|@v{n}]/{path}` on this server. The runtime's service account must also hold `platform:function-runner`. The server's `HTTP_MAX_BODY_BYTES` (default 5 MiB, framework 0.1.5) caps every function's request body. An `auth: "platform"` endpoint answers only callers that reach the function's client (anchor callers always; `403 FORBIDDEN` otherwise, before the body is read) unless its `function.json` entry declares `"reach": "any"` |
| `INGEST_FUNCTIONS_POOL` | `ingest.functions-pool` | `default` | the function pool this process serves (the `pool` of its desired-state request) |
| `INGEST_FUNCTIONS_DB_MAX_POOLS` | `ingest.functions-db-max-pools` | `32` | database pools the host keeps for `ctx.dataSource(name)`: one per distinct DSN, shared by every function; at the cap the least recently used is closed (as the Go runner) |
| `INGEST_FUNCTIONS_DB_MAX_CONNS` | `ingest.functions-db-max-conns` | `4` | connections per pool |
| `INGEST_FUNCTIONS_DB_IDLE_TTL` | `ingest.functions-db-idle-ttl` | `PT10M` | a pool unused this long is closed (made again by the next call) |
| `INGEST_FUNCTIONS_LOG_RATE` | `ingest.functions-log-rate` | `100` | the most log lines a second one function may write; over it, lines are dropped and counted, and one WARN a minute per function says how many (written by one timer for the host, so a function that floods and falls silent is reported too, and when the function is closed) |
| `INGEST_FUNCTIONS_LOG_BURST` | `ingest.functions-log-burst` | `1000` | the most log lines one function may write in a burst |
| `INGEST_INGESTION_ENABLED` | `ingest.ingestion-enabled` | `true` | run ingestions. `false` makes a functions-only process: it never polls for ingestions, so it takes no ingestion leases, runs no routes and serves no `/ingest/` endpoint |
| `INGEST_ADVERTISED_URL` | `ingest.advertised-url` | unset | where this runtime can be reached; shown by the platform for information, never called |
| `INGEST_SECRETS_CACHE_TTL` | `ingest.secrets-cache-ttl` | `PT1M` | how long a fetched secret is kept, and how often each running route's secrets are read again (each fetch is a security log line and a "last fetched" update on the platform, not an audit row) |
| `INGEST_TRACE_QUEUE` | `ingest.trace-queue` | `2000` | trace records (and at most 16 MiB of them) waiting to be shipped to the platform while an operator has tracing switched on for an ingestion; when full the oldest are dropped and counted. Nothing is captured unless the platform lists a trace window for the ingestion |
| `FLOWCATALYST_TIMEOUT` | `flowcatalyst.timeout` | `PT30S` | the longest a call to the platform waits; the poll and the report wait at most a sixth of the lease |
| `INGEST_AWS_ENDPOINT` | `ingest.aws.endpoint` | unset | a stand-in for AWS (LocalStack, an S3-compatible store) |
| `HTTP_PORT` / `HTTP_HOST` | `http.port` / `http.host` | `8091` / `0.0.0.0` | the listener for HTTP ingestions and `/health/live`, `/health/ready`. Readiness (`platform`) fails while the platform has not answered a poll for three intervals, and while it refuses the polls because the runtime id is in use, naming that id |
| `APP_ENV` | | `local` (the image: `production`) | `local` also reads `config/application-local.yaml` and `config/secrets.local.yaml`; only `local` and `test` accept a platform on plain `http` and sources on loopback addresses |

### Secrets from the environment (`env:`)

The documented fallback for a secret not yet moved to the platform: an ingestion that names `env:<name>` reads
the runtime's environment variable

    INGEST_SECRET_V2_<client>__<name>

where `<client>` is the client's identifier and `<name>` the name after `env:`, each written with its ASCII
letters and digits **as they are (case kept)** and every other character as `_` followed by its two upper-case
hex digits (four, after `_U`, beyond U+00FF):

| Character | Written |
|---|---|
| `-` | `_2D` |
| `_` | `_5F` |
| `.` | `_2E` |
| `:` | `_3A` |

So client `acme` and `env:sftp-password` read `INGEST_SECRET_V2_acme__sftp_2Dpassword`; client `acme--eu` and
`env:db.password` read `INGEST_SECRET_V2_acme_2D_2Deu__db_2Epassword`. An encoded part never contains `__`, so
the `__` between client and name is never ambiguous, and no two clients and names share a variable.

The earlier form, `INGEST_SECRET_<CLIENT>__<NAME>` (upper-cased, every other character `_`,
`INGEST_SECRET_ACME__SFTP_PASSWORD`), is still read when the new variable is not set, **only when it cannot
belong to another client and name**: neither encoded part contains `__` or starts or ends with `_` (so a client
identifier with `--` in it, such as `acme--eu`, must use the new form). Reading it logs a WARN line once naming
the new variable to set. Infrastructure code should write the new form.

Every other name is read from the platform.

### Secrets on a running route

Every `INGEST_SECRETS_CACHE_TTL` (and no more often than a poll), the runtime reads each running route's
platform secrets again; when one has another value the route is rebuilt (stopped, letting the exchange in
flight finish, and started with the new value), so a rotated password or key is picked up without a restart.
A secret that cannot be read at that moment leaves the route as it is. An HTTP ingestion checks its secret on
every request (kept for the TTL) and is not rebuilt; `env:` secrets do not change while the runtime runs. Kept
values past the TTL, and everything kept for an ingestion no longer running, are dropped from memory every
round.

### Leases, stopping and shutting down

A single-owner (polled) route runs under the lease the poll renews (3 minutes on the platform). It is stopped:

- by the round, when a poll fails (or is refused, below) and the lease would end before the next round could
  renew it;
- by the round, when the platform no longer lists it (it moved to another runtime, was paused or deleted);
- by the round, when the lease is too short to cover the next interval: it is then reported `FAILED` with
  `the lease (<lease>) is too short for the poll interval (<interval>)`;
- by a **watchdog** that runs every second apart from the rounds, once the lease is within its margin of the
  end without a renewal: 30 s or twice the poll's timeout, whichever is longer, at most half the lease (with
  the defaults, 1 minute). A round stuck on a slow platform, or on a route whose source does not return from
  its start, cannot keep a lapsed lease's routes running: the watchdog never waits for the round. It marks the
  routes it takes as revoked and suspends, directly, the consumer of the route that reads each one's source (no
  new poll or message is taken; a batch ends after the exchange in flight; the exchange in flight goes on, through
  a camel-route ingestion's own routes behind it, which keep running), which takes neither the reconciler's lock
  nor the Camel context's; the routes are then stopped and removed as below when nothing else is changing them,
  or by the next round, which starts them anew if the platform lists them again;
- on shutdown.

The poll and the report wait at most `FLOWCATALYST_TIMEOUT` and at most a sixth of the lease (30 s for 3
minutes).

A route is stopped gracefully, and the routes a round or a shutdown stops are stopped together, in three
steps. First every one of them stops taking from its source at once: the consumer that reads the source is
suspended directly, without the Camel context's lock. A file (SFTP), S3 or SQS poll in the middle of a batch
ends it after the exchange in flight, as Camel's own graceful stop does, and what the batch did not reach
stays with the source: a file or object is not moved, an SQS message is not deleted and comes back after its
visibility timeout (the same message id, so the same record identity). Then each is given up to 10 s, at the
same time as the others, to finish its exchange in flight (its jobs sent, its file moved, its message
acknowledged) and, for a polled source, the poll in progress (a database poll stores its watermark or marks its
rows after the exchange; an extension's poll is not interrupted but told to stop: its next dispatch is not
taken, and it ends there, see docs/extensions.md, "Stopping cleanly"). Last they are stopped and removed one
after another (Camel stops one route at a time under its context's lock), which is quick once nothing is in
flight; one that has not finished by then is given a second more and cut off (an extension's poll half a
second, then it is interrupted), and its payload stays with the source.

**Giving a lease back.** The runtime gives a lease back (`POST /leases/release`) only for a route that has
**actually stopped**: stopped within the bound, with no exchange still running in it (Camel cuts an exchange
off at the timeout but cannot end its thread, so one cut off may still be running) and, for a polled source,
no poll still running, and not revoked by the watchdog. A route still stopping is left to its lease.

- After a round stopped single-owner routes the platform no longer lists, it gives those back
  (`goodbye: false`), waiting at most the poll's timeout.
- At shutdown it closes the function host (waiting at most 2 s for it; it goes on closing), stops the
  watchdog and the round's connection tests, stops every route, then gives back the single-owner ones that
  stopped cleanly with `goodbye: true`, once, even when there are none, then ships the last trace records. The
  platform then hands them to another runtime at its next poll, no longer counts this one as live for fair
  shares, and lets a successor under the same runtime id poll at once.
- The application framework gives each shutdown step `app.shutdown.drain` and then interrupts it and moves
  on; the image's `config/application.yaml` sets it to 20 s (the framework's own default is 10 s). The
  shutdown fits itself inside it: it keeps 3.5 s at the end for the goodbye (its call waits at most 5 s, at least
  2.5 s, and a second more to give up) and half a second of margin; the routes get the rest, at most 12 s; the
  trace records get what is left, at most 2 s. With 20 s the routes get their 12 s, the goodbye its 5 s and the
  trace records their 2 s. Before the modules shut down, the framework waits at most `app.shutdown.drain` for a
  round in progress, then interrupts it and moves on; HTTP requests in flight get as long (`http.shutdown-grace`
  defaults to it). A shutdown takes about 20 s at most; when a round was stuck, about 20 s (the round) + 20 s
  (the module) + Camel's own close (its graceful stop gives routes 10 s), about 50 s, inside ECS's 60 s
  `stopTimeout`. If the stuck start still holds the Camel context's lock, its close may wait for the whole
  bound, and ECS may end the process during it, after the goodbye was sent.
- fcdev kills the runtime 15 s after SIGTERM, so the config it writes for the runtime sets
  `app.shutdown.drain` to 10 s: the routes get 6 s there, the goodbye at least 2.5 s. A slow stop after a stuck
  round can still leave the goodbye unsent under fcdev.
- A round stuck starting a route whose source does not answer holds the reconciler's lock, and the Camel
  context's. The shutdown waits for the reconciler at most 3 s, then goes on without it, the watchdog's way:
  every started ingestion is revoked and the consumer that reads its source suspended directly, which takes
  neither lock; each that, within what is left of the routes' time, has no exchange in flight in any of its
  routes and no poll in progress counts as stopped cleanly and is given back (it takes nothing more from its
  source and nothing of it is running, so it can make no job and move no watermark). The others are left to
  their leases, and so is a route the stuck round starts afterwards; the Camel context's close stops them.
  From the start of the shutdown no route is started any more, so a round still running cannot start again an
  ingestion whose lease the goodbye gave back.
- The watchdog's stops and those after a failed poll never give a lease back: the lease is ending anyway, and
  the platform may not be reachable.
- A release that fails is logged at WARN and not tried again; a platform that answers it `404` predates it, is
  said so once at INFO, and is not asked again until the runtime restarts. Either way the lease runs out (at
  most 3 minutes after the last poll), as before. The watermarks and cursors are on the platform, so nothing is
  read twice or skipped beyond what the idempotency keys absorb.

**One runtime id, one process.** Each process sends a random `instanceId`, made at start, with every poll and
release. When the platform refuses a poll with `409 RUNTIME_ID_IN_USE` (another process polled under the same
`runtimeId` within one lease and has not said goodbye), the runtime treats it as a platform it cannot reach for
the leases: nothing is renewed, the watchdog stops the single-owner routes before the lease ends, the shared
routes keep running. It sends no report (the platform reads route states from reports, and this process's
would overwrite the owner's); what it counts is kept, within the usual caps, and reported once a poll is
accepted. It logs an ERROR every round, readiness fails naming the runtime id, and it keeps polling
every interval, so it takes over once the other process is gone.

**One runtime id, one account.** A runtime id belongs to the service account whose runtime first polled with it
(platforms from 2026-11-22). Under another account every call is refused `403 RUNTIME_ID_NOT_OWNED`; the runtime
treats it as a platform it cannot reach (a WARN each round naming the code, readiness failing after three
intervals, nothing started), and the id stays the first account's until the platform has not seen it for 7
days. Give a fleet moved to a new service account new runtime ids.

"Test connection" requests run on their own threads, at most 2 minutes each (or until the request expires);
the round waits up to 10 s for them and reports the rest when they finish, or as failed at their deadline. A
round that throws anything is logged and the next one runs; so does a polled source or an API poll whose poll
throws. Running out of memory ends the process (`-XX:+ExitOnOutOfMemoryError` in the image, and the runtime's
own handlers halt the JVM) so that it is restarted healthy.

### The image

`APP_ENV=production` (a plain-`http` platform and loopback sources are refused), `-XX:+ExitOnOutOfMemoryError`,
`-XX:+UseCompactObjectHeaders` (8-byte object headers: a smaller heap for the same work; fcdev runs the jar
with it too), and `/app` (the jar and its config) and `/opt/ingestor/extensions` owned by root and not writable by the
runtime's user; mount extension jars read-only or build an image of your own that copies them in as root.

### Secrets on the platform

A secret is a platform config property of the ingestion's application, section `secrets`, at the ingestion's
client. The runtime's service account needs no config permission: the platform answers a secret to a runtime
only when the ingestion's live definition binds it, the runtime carries the kind and (for a polled source)
holds the lease, and the client is active. This fetch is not a config reveal: the platform logs each one as
security telemetry (a `security.ingestion_secret_fetch` log line, the `fc_ingestion_secret_fetch_total`
counter and a "last fetched" record per ingestion, secret and runtime, shown on the ingestion) rather than
writing an audit row per read; a refused fetch is audited. A "test connection" of a polled source from a runtime that does not hold the lease cannot read
its secrets, and says so. A definition under test that is not saved cannot read secrets at all.

## Failure pacing

A failure that repeats is paced and logged once, so a broken source or platform cannot make a tight retry loop
or flood the log. After `n` failed polls in a row a polled source (sftp, s3, sqs, database poll, API poll,
extension) waits `5 s * 2^(n-1)` (at most 5 minutes, with jitter, never less than its own interval); a payload
read and sent but not marked done (a file not moved, a row not marked) counts as a failure. While the platform
is not taking jobs (no answer, 5xx, 429, 401 or 403) every ingestion is held for the same kind of wait, or the
platform's `Retry-After`, and one probe tests it. A failure is logged in full the first time and then at most
once a minute with a count. Camel's own line for the same failure is handed to the runtime (a consumer's
exception handler), or, where a component logs it itself on every failed poll or exchange (`Sqs2Consumer` "Error
while polling", the S3 consumer's "Exchange failed, so rolling back", the file consumer's "Rollback file
strategy", the SFTP connect's "SftpReconnect does not have more budget"), that logger is turned down in
`ingestor-runtime/src/main/resources/simplelogger.properties`; only lines whose failure the runtime reports
itself are. A `-Dorg.slf4j.simpleLogger.log.<logger>=<level>` system property overrides it. The rulings, the
building blocks (`Backoff`, `FailureLog`) and the tests are in
[docs/ingestor-failure-pacing.md](../docs/ingestor-failure-pacing.md).

## Extensions

A jar in `INGEST_EXTENSIONS_DIR` adds a kind. Each jar has a class loader of its own that sees the runtime's
classes (the contract, the extension API, Camel). The jar's manifest must declare the extension API it was
built against, `Ingestor-Extension-Api: 1`; the runtime refuses to start with a jar of another major version,
or one that declares none, naming the jar. Extensions on the class path (a build that depends on
`ingestor-runtime` and its own extension modules) are not checked: they are compiled with the runtime.
The major is the ingestor API's ("The API's version", below).
See [docs/extensions.md](docs/extensions.md); `ingestor-extensions/generator` is the worked example. A
`PolledSource` is suspended rather than interrupted when its route stops: its next `dispatch` returns `false`
and `payloads.stopping()` is true, so a poll that does not move past a payload not taken stops cleanly (see
"Stopping cleanly" there).

## The API's version

Functions and extensions built outside this repository compile against three modules, with Maven scope
`provided` because the runtime gives them their classes: `function-api` (what a JVM function is written against),
`ingestor-extension` (what an extension is written against) and `ingestor-contract` (which `ingestor-extension`
builds on). Together they are **the ingestor API**, and they carry a version of their own: `ingestor/API_VERSION`,
the pom's `ingestor-api.version`, tagged `ingestor-api/vX.Y.Z`. Every other module carries the runtime's version
(`ingestor/VERSION`, `<revision>`, `ingestor/vX.Y.Z`). The three share one version and move together; **a runtime
release does not change it**. It moves only when the API does, and its major is `FunctionApi.MAJOR` and
`ExtensionApi.MAJOR` (tests fail when they disagree with `ingestor/API_VERSION`).

What the version promises:

- **Within a major the API only adds.** A function or an extension built against `X.m` runs on every runtime
  that serves `X.n` with `n >= m`, so a newer runtime runs what was built for an older minor of its major. A
  runtime serves one major; it says which at start ("ingestor runtime 0.2.0 serves ingestor API 1.0.0 (function
  API major 1, extension API major 1)") and the function host puts the major in its heartbeat (`functionApi`).
- **Major** (a breaking change): anything that can stop code built against the previous version from compiling,
  linking or behaving as it did. A public type, method, constructor, field or constant removed or renamed, or its
  signature changed; an abstract method added to a type a function or extension implements or extends
  (`Function`, `IngestExtension`, `ExtensionKind`, `PolledSource`); an existing call that now means something
  else (what `Result.reject` answers, when `dispatch` returns `false`); a library the runtime gives them (the
  framework, its Jackson, Camel for an extension) moved in a way that breaks code built against the old one.
  A new major moves `FunctionApi.MAJOR` and `ExtensionApi.MAJOR`, and a runtime of the new major refuses jars
  of the old one.
- **Minor** (an addition): a new type, a new method with a default or on a class, a new constant. Code that does
  not use it is unaffected. Code that does needs a runtime that serves that minor: on an older runtime the call
  fails (`NoSuchMethodError`), so deploy the runtime first.
- **Patch**: the API's classes changed without changing what they offer (a fix inside a method, documentation).

A consumer **pins a tag** `ingestor-api/vX.Y.Z` and moves it only to use something new. At that tag, in
`ingestor/`:

```
./mvnw -B -DskipTests install -pl ingestor-contract,ingestor-extension,function-api -am
```

installs `io.flowcatalyst.ingestor:function-api:X.Y.Z`, `ingestor-extension:X.Y.Z` and `ingestor-contract:X.Y.Z`,
and `ingestor-parent` at the runtime version of that commit, which the three name as their parent (their
installed poms carry both versions as numbers). The framework the parent names (`flowcatalyst-framework.version`
in `ingestor/pom.xml`) must be in the local repository or reachable on GitHub Packages, as for building the
runtime.

A jar says which major it was built for in its manifest: an extension `Ingestor-Extension-Api: 1` (required; see
"Extensions"), a function `Ingestor-Function-Api: 1`:

```xml
<plugin>
  <artifactId>maven-jar-plugin</artifactId>
  <configuration>
    <archive>
      <manifestEntries>
        <Ingestor-Function-Api>1</Ingestor-Function-Api>
      </manifestEntries>
    </archive>
  </configuration>
</plugin>
```

The function host refuses a function jar that declares another major, or a value that is not a version, before
it loads any of its classes: the version is `FAILED` with `LOAD:API_MAJOR: function <address> v<n> was built for
function API <jar's>; this runtime serves function API <runtime's>. ...`, and the host logs the same at WARN. **A
function jar that declares nothing is taken as major 1** and loads on a major-1 runtime, because every function
deployed before the attribute existed declares nothing; declare it in new builds. `ingestor/examples/function-hello`
does both.

## Build and test

Needs JDK 25 and the FlowCatalyst framework at the version `ingestor/pom.xml` names
(`flowcatalyst-framework.version`, 0.10.2 today) in the local Maven repository (or the GitHub Packages
repository `flowcatalyst/framework`), with the Java SDK its BOM pins (`flowcatalyst-sdk.version`, 0.4.0).

```
./mvnw -o -B verify              # offline; add -DskipTests to only package
ls ingestor-runtime/target/ingestor-runtime-*-all.jar
docker build -t flowcatalyst/ingestor:local .
```

Tests against real SFTP, RabbitMQ, a local AWS and PostgreSQL use Testcontainers and are skipped when no
Docker daemon answers; everything else runs against in-process fakes (a fake platform, Camel with direct
endpoints, compiled extension jars).

## Releasing

`make release-ingestor BUMP=patch|minor|major|X.Y.Z` in the platform repository bumps `ingestor/VERSION` and the
`<revision>` in `ingestor/pom.xml`, and tags `ingestor/vX.Y.Z`. The tag splits this directory to
`flowcatalyst/ingestor` (`.github/workflows/split-ingestor.yml`) and builds the fat jar and image
(`.github/workflows/ingestor-release.yml`). It leaves the API's version alone, and it is refused while a file
under `src/main` of `ingestor-contract`, `ingestor-extension` or `function-api` differs from the newest
`ingestor-api/v*` tag and `ingestor/API_VERSION` still names that tag: release the API first. Until the first
`ingestor-api/v*` tag exists the API counts as unreleased and the runtime's release says so and goes on.

`make release-ingestor-api BUMP=patch|minor|major|X.Y.Z` bumps `ingestor/API_VERSION` and `<ingestor-api.version>`
in `ingestor/pom.xml`, and tags `ingestor-api/vX.Y.Z`; no workflow runs, a consumer builds the API from the tag. It
is refused when the new major is not `FunctionApi.MAJOR` and `ExtensionApi.MAJOR`: a breaking change moves them in
its own commit. The first tag is `make release-ingestor-api BUMP=1.0.0`, which tags the commit as it is (the file
already says 1.0.0).
