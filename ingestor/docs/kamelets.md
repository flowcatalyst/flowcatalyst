# Kamelet source kinds

An Apache Camel **source Kamelet** (`*-source.kamelet.yaml`) adds a typed source kind to the ingestor
runtime without writing Java. Kamelets run standalone inside the runtime's `CamelContext` — **no
Kubernetes cluster is required**.

Use a Kamelet when a built-in kind does not cover a protocol (for example Kafka, Debezium PostgreSQL
CDC, SMB, SOAP, MLLP or ActiveMQ) and you want a reusable, form-driven kind with platform config and
client-scoped secrets. Prefer a built-in kind when one fits; write a Java [extension](extensions.md)
when a source needs bespoke Java state or an SDK; use a [Camel route](camel-routes.md) only for a
one-off anchor-authored pipeline.

## How a Kamelet becomes a `SourceKind`

At startup the runtime parses each `*-source.kamelet.yaml` (`metadata.labels["camel.apache.org/kamelet.type"] == "source"`;
sink and action Kamelets are refused) and reports it to the platform as a `RuntimeKind`:

| Kamelet YAML | FlowCatalyst `SourceKind` |
|---|---|
| `metadata.name` (e.g. `kafka-source`) | `type`: `kamelet-<name>` (`kamelet-kafka-source`), at most 50 characters |
| `spec.definition.title` | `name` (form label) |
| `spec.definition.description` | `description`: first paragraph (Camel 4.24's summary), capped at 500 characters |
| Property with `format: password` | `Type.SECRET` — rendered as a password input, bound to a client secret, rotated automatically and redacted from traces |
| Property with `enum: [...]` | `Type.CHOICE` |
| `type: boolean` | `Type.BOOLEAN` |
| `type: integer` or `long` | `Type.INTEGER` (with `minimum`/`maximum` bounds) |
| `type: binary` | `Type.MULTILINE` |
| `type: string` | `Type.TEXT` (with `pattern` when declared) |
| Hyphen/underscore property name (e.g. `personal-token`) | Normalized to camelCase (`personalToken`) for FlowCatalyst settings and mapped back to the Kamelet property at runtime |

On the platform the source is `{kind: custom, type: kamelet-<name>, settings: {...}}`; a definition
file writes `kind: kamelet-<name>` with its settings beside it, or `config: <key>` to keep
environment- and client-specific settings and secrets in platform configuration:

```yaml
source:
  kind: kamelet-http-feed-source
  config: partner-feed
split:
  kind: json
  arrayPath: $.items
```

## Deploying Kamelets

Kamelets use the exact same deployment mechanisms as Java [extensions](extensions.md):

1. **Standalone `*.kamelet.yaml` file** in `INGEST_EXTENSIONS_DIR` or listed in
   `INGEST_EXTENSIONS_MANIFEST` (in S3, with its SHA-256). Use this when every Camel component the
   Kamelet needs (`timer`, `http`, `ftp`/`sftp`, `aws2-s3`, `aws2-sqs`, `jackson3`, `log`, `direct`)
   is already in the runtime.
2. **Kamelet bundle JAR** in `INGEST_EXTENSIONS_DIR` or `INGEST_EXTENSIONS_MANIFEST`. Package one or
   more `META-INF/kamelets/*-source.kamelet.yaml` files together with the Camel components they need
   (for example `camel-kafka`, `camel-smb` or `camel-debezium-postgres`), shaded into a JAR whose
   manifest declares `Ingestor-Extension-Api: 1`. No Java classes are required (a JAR may carry
   Kamelets, Java `IngestExtension`s, or both). See `examples/kamelet-example/`.
3. **Class path** (`META-INF/kamelets/*.kamelet.yaml`), when building a custom runtime image.

At startup the runtime verifies that every `camel:<component>` listed in `spec.dependencies` is
present on the class path or inside a bundle JAR and fails fast if anything is missing. Remote
Kamelet fetching (`github:...`) and runtime Maven downloads are disabled.

## Secrets, network guardrails and permissions

- **Zero-leak secret injection.** Every `SECRET` setting is resolved through the platform's runtime
  secrets API (or `env:` fallback) and passed into Camel via `KameletComponent`'s per-route
  `routeProperties` keyed by `<ingestionId>-source` — never interpolated into endpoint URIs. Secrets
  are tracked for automatic rotation (`INGEST_SECRETS_CACHE_TTL`), redacted from traces, and wiped
  from memory when the route stops.
- **Outbound address guard.** Before starting a Kamelet route (and during Test connection), any
  setting value that parses as an absolute URL or `jdbc:` URL is checked against `OutboundGuard`
  (refusing loopback outside `local`/`test`, link-local and cloud metadata addresses).
- **Permissions.** By default a Kamelet kind uses the same RBAC as a Java extension (normal create/update
  plus `bind-secrets` when naming or redirecting secrets). Set `INGEST_KAMELETS_REQUIRED_PERMISSION`
  on the runtime (for example `platform:ingestion:ingestion:route`), or annotate an individual Kamelet
  with `flowcatalyst.io/required-permission`, to require an additional permission.
- **Test connection.** Running "Test connection" on a Kamelet ingestion validates its settings, checks
  any URL settings against `OutboundGuard` and resolves every bound secret without starting the
  Kamelet consumer, answering `NOT_SUPPORTED` with the verification steps.

## Idempotency (`flowcatalyst.io/payload-identity`)

Add the annotation `flowcatalyst.io/payload-identity` with a Camel Simple expression to give each
payload a deterministic identity (hashed into each record's 7-day `externalId`):

```yaml
metadata:
  name: http-feed-source
  labels:
    camel.apache.org/kamelet.type: "source"
  annotations:
    flowcatalyst.io/payload-identity: "http-feed|${header.ETag}"
```

Built-in defaults are applied automatically for `kafka-source` (topic/partition/offset), `smb-source`
(UNC path/modified time/length) and `debezium-postgresql-source` (table/key/LSN) unless overridden
by the annotation.

## Lifecycle

Each Kamelet ingestion instantiates its template route as `<ingestionId>-source` feeding
`IngestionRoute` (`<ingestionId>`). The reconciler and lease watchdog suspend `<ingestionId>-source`
directly when a lease lapses or the runtime shuts down, drain exchanges in flight, stop and remove
both routes, and clear the route's resolved properties before releasing the lease.
