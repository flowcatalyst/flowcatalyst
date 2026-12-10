# Kamelet bundle example

A standalone Apache Camel 4.24 source Kamelet packaged as a FlowCatalyst ingestor extension bundle
(`META-INF/kamelets/http-feed-source.kamelet.yaml` + `Ingestor-Extension-Api: 1` manifest header,
zero Java classes).

## Deploy it

**Option A — standalone YAML (no Maven build needed when all Camel components are already in the runtime):**

Copy `src/main/resources/META-INF/kamelets/http-feed-source.kamelet.yaml` directly into
`INGEST_EXTENSIONS_DIR` (or list it in `INGEST_EXTENSIONS_MANIFEST` in S3 with its SHA-256).

**Option B — bundle JAR (required when your Kamelet uses extra Camel components like `camel-kafka`, `camel-smb`, or `camel-debezium-postgres`):**

```sh
mvn package
cp target/kamelet-example-0.1.0.jar /opt/ingestor/extensions/
```

When the runtime starts, it registers the kind **`kamelet-http-feed-source`** with the platform:

- `feedUrl` (`TEXT`, required, SSRF-checked by `OutboundGuard`)
- `apiKey` (`SECRET`, required — bound to a client secret on the platform, injected via `KameletComponent.routeProperties`, rotated automatically, and redacted from traces)
- `periodMs` (`INTEGER`, default `60000`)

See `../../docs/kamelets.md` for full details on packaging official Camel 4.24 Kamelets with their
Camel component dependencies.
