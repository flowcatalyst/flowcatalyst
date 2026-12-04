# FlowCatalyst

A multi-tenant event router and webhook delivery platform, written in Go.

Applications publish domain events. Other applications (or yours, or external
services) consume them via webhook subscriptions. FlowCatalyst handles routing,
FIFO ordering, retry, rate-limiting, circuit breaking, and audit — across
multiple tenants — so you don't have to reimplement that machinery in every
consumer.

The Postgres schema, HTTP API contracts, and OpenAPI spec are
stable: existing SDK consumers and webhook subscribers keep working unchanged
across releases.

---

## Architecture at a glance

```
┌───────────────────┐                          ┌──────────────────────┐
│ Consumer apps     │  ──── events ──────▶     │   FlowCatalyst       │
│ (SDK / outbox)    │                          │                      │
│                   │  ◀──── webhooks ────     │   Platform · Router  │
└───────────────────┘                          │   Scheduler · Stream │
                                                │   Outbox             │
                                                └──┬───────────┬───────┘
                                                   │           │
                                                   ▼           ▼
                                              PostgreSQL    SQS FIFO
                                                   │           │
                                                   ▼           ▼
                                                Redis       Customer IDPs
                                              (HA leader)  (OIDC bridge)
```

In local development everything above collapses into a single `fcdev` process
backed by an **embedded Postgres** — no Docker, no SQS, no Redis. (The embedded
Postgres is vanilla; `fcdev install postgis` adds PostGIS to it, see
[`docs/embedded-postgres-postgis.md`](docs/embedded-postgres-postgis.md).)

---

## Quick start

### As a developer publishing events

```sh
# 1. Install fcdev (the local development binary)
curl -fsSL https://raw.githubusercontent.com/flowcatalyst/flowcatalyst/main/install.sh | sh

# 2. Run it
fcdev

# 3. Open http://localhost:8080
```

Windows (PowerShell 5.1+):

```powershell
irm https://raw.githubusercontent.com/flowcatalyst/flowcatalyst/main/install.ps1 | iex
```

See [Installing fcdev](#installing-fcdev) for pinning versions, manual
installs, checksum/signature verification, and self-update.

### As an operator deploying production

Deploy `fc-server` (the unified binary) with the subsystems you need enabled via
env vars — run one instance with everything on, or several instances each
running a subset (router-only, stream-only, …) for split topologies. See
[Operator notes](#operator-notes).

### As an engineer working on FlowCatalyst itself

Read [`docs/architecture.md`](docs/architecture.md), then
[`CONVENTIONS.md`](CONVENTIONS.md) before writing any code. The
[`docs/usecase-pattern.md`](docs/usecase-pattern.md) describes the
`usecaseop` use-case envelope (Operation, sealed Plan, Run) with a worked example.

---

## Installing fcdev

`fcdev` is the all-in-one local-development binary. It ships pre-built for
macOS (Apple Silicon + Intel), Linux (x86_64 + arm64), and Windows (x86_64).
The install commands below fetch the latest release from GitHub, verify it, and
put it on your `PATH`.

Release assets are named with Go's **GOOS-GOARCH** convention
(`darwin-arm64`, `darwin-amd64`, `linux-amd64`, `linux-arm64`,
`windows-amd64`).

### macOS / Linux

```sh
curl -fsSL https://raw.githubusercontent.com/flowcatalyst/flowcatalyst/main/install.sh | sh
```

The script detects your OS/arch from `uname`, downloads the matching archive,
verifies its SHA256 sidecar (a release without a readable sidecar stops the
install; on Linux, if `cosign` is installed, the release's keyless signature is
verified too), installs to `/usr/local/bin/fcdev` if writable
(else `~/.local/bin/fcdev` — no `sudo` prompt), and on macOS strips the
Gatekeeper quarantine attribute.

### Windows

```powershell
irm https://raw.githubusercontent.com/flowcatalyst/flowcatalyst/main/install.ps1 | iex
```

Downloads the `windows-amd64` zip, verifies its SHA256, extracts to
`%LOCALAPPDATA%\Programs\fcdev`, and adds that directory to your **user** PATH
(re-open your terminal afterwards). Windows-on-ARM runs the x64 binary under
emulation.

### Upgrading

Once `fcdev` is on your `PATH`, it self-updates — no need to re-run the
installer:

```sh
fcdev upgrade           # download & replace if a newer release exists
fcdev upgrade --check   # just check, don't install
fcdev upgrade --force   # re-install even if already current
```

`upgrade` uses the same release artifacts the installer scripts do, verifies the
SHA256, and atomically replaces the running binary. Like the installers it refuses a
release with no readable SHA256 sidecar unless you pass `--insecure-skip-checksum`
(a checksum mismatch is always refused), and on Linux it verifies the cosign
signature when `cosign` is on your `PATH` and the release publishes the `.sig` and
`.pem` (otherwise it prints that the signature was not verified; it never installs
cosign).

### Environment variables

Both installer scripts honour the same variables:

| Variable | Default | Purpose |
|---|---|---|
| `FC_DEV_VERSION` | latest stable | Pin a specific version (e.g. `0.5.0`). The leading `v` is optional. |
| `FC_DEV_INSTALL_DIR` | platform default (see above) | Where to write `fcdev`. |
| `FC_DEV_FORCE` | `0` | When `1`, reinstall even if the requested version is already present. |
| `FCDEV_INSECURE_SKIP_CHECKSUM` | `0` | When `1`, proceed if the release publishes no readable SHA-256 sidecar. A checksum mismatch always stops the install. |

Example — pin a version into `~/bin` on Linux:

```sh
curl -fsSL https://raw.githubusercontent.com/flowcatalyst/flowcatalyst/main/install.sh \
  | FC_DEV_VERSION=0.5.0 FC_DEV_INSTALL_DIR="$HOME/bin" sh
```

### Manual install

If you'd rather not pipe a remote script into your shell, every archive on the
[releases page](https://github.com/flowcatalyst/flowcatalyst/releases) ships a
`.sha256` sidecar:

```sh
# 1. Pick your target (Go GOOS-GOARCH)
TARGET=darwin-arm64        # macOS Apple Silicon
# TARGET=darwin-amd64      # macOS Intel
# TARGET=linux-amd64       # Linux x86_64
# TARGET=linux-arm64       # Linux ARM64
# TARGET=windows-amd64     # Windows (use the .zip variant)

VERSION=0.5.0

# 2. Download archive + checksum
base="https://github.com/flowcatalyst/flowcatalyst/releases/download/fcdev/v${VERSION}"
curl -LO "${base}/fcdev-v${VERSION}-${TARGET}.tar.gz"
curl -LO "${base}/fcdev-v${VERSION}-${TARGET}.tar.gz.sha256"

# 3. Verify
shasum -a 256 -c "fcdev-v${VERSION}-${TARGET}.tar.gz.sha256"

# 4. Extract + install
tar -xzf "fcdev-v${VERSION}-${TARGET}.tar.gz"
sudo install -m 0755 "fcdev-v${VERSION}-${TARGET}/fcdev" /usr/local/bin/

# 5. (macOS only) strip Gatekeeper quarantine
xattr -d com.apple.quarantine /usr/local/bin/fcdev 2>/dev/null || true

fcdev version
```

On a **private** checkout or rate-limited network you can use the GitHub CLI
instead, which reuses your `gh` auth:

```sh
gh release download fcdev/v0.5.0 --repo flowcatalyst/flowcatalyst \
  --pattern 'fcdev-v0.5.0-darwin-arm64.tar.gz*'
```

### Verifying Linux archives (optional)

Linux release archives are additionally signed via Sigstore **cosign** keyless —
the signature is bound to the exact GitHub Actions run that built it, recorded in
the public Rekor transparency log:

```sh
cosign verify-blob \
  --signature  "fcdev-v${VERSION}-${TARGET}.tar.gz.sig" \
  --certificate "fcdev-v${VERSION}-${TARGET}.tar.gz.pem" \
  --certificate-identity-regexp '^https://github.com/flowcatalyst/flowcatalyst(-go)?/\.github/workflows/release-fcdev\.yml@refs/tags/fcdev/v' \
  --certificate-oidc-issuer 'https://token.actions.githubusercontent.com' \
  "fcdev-v${VERSION}-${TARGET}.tar.gz"
```

Each release's notes include the exact `--certificate-identity-regexp` for that
build. macOS and Windows archives are not yet codesigned.

### Troubleshooting

- **`fcdev: command not found` after install** — the install dir isn't on your
  `PATH` yet. Open a new terminal, or `source ~/.zshrc` (the script prints the
  exact line to add).
- **macOS "cannot be opened because it is from an unidentified developer"** —
  the installer strips the quarantine xattr automatically; for a manual download
  run `xattr -d com.apple.quarantine /usr/local/bin/fcdev`.
- **First run downloads Postgres** — `fcdev` fetches a platform-specific
  embedded-Postgres bundle on first launch, so the initial start needs network
  access and is slower than subsequent runs.

---

## Binaries

| Binary | Purpose |
|---|---|
| `fc-server` | Unified production server — every subsystem (platform API, router, scheduler, stream, outbox, MCP) toggleable via env vars. Run one instance with everything on, or several each running a subset for split topologies. |
| `fcdev` | Local development monolith: all subsystems in one process against an embedded Postgres. |

The repo ships these **two** binaries rather than a separate executable per
subsystem — split topologies are achieved by running multiple `fc-server`
instances with different subsystems enabled.

---

## Building from source

The repo builds with `make` (run `make help` for the full target list):

```sh
make build            # build every Go binary into bin/, the ingestor jar and the JVM function API (needs a JDK 25)
make build-release    # optimized Go binaries (trimpath, -s -w)
make go-build         # Go binaries only
```

Local dev loop (embedded Postgres — no Docker, no separate migrate step):

```sh
make run              # run fcdev once
make dev              # run fcdev with live reload (requires air; see `make install-tools`)
make run-server       # run the unified fc-server (subsystems via env)
```

Bootstrap & database:

```sh
make setup            # bootstrap admin user + default tenant + .env, then print next steps
make init             # bootstrap only
make fresh            # truncate every FlowCatalyst table (keeps schema)
make db-reset         # wipe the embedded Postgres data dir and start fresh
```

When a new fcdev embeds a newer PostgreSQL major, `fcdev db upgrade` moves
the old cluster aside and carries every role and database in it (the
platform's and each application's) onto the new major with `pg_dump` and
`pg_restore` from a PostgreSQL installation (on `PATH` or `--pg-bin-dir`; the
embedded distribution ships neither). A failure puts the old cluster back.
`--reinitialise` instead starts empty, as the command did before.

`fcdev init` also creates your application and writes its service-account
credentials to `.env`: `FLOWCATALYST_CLIENT_ID` and `FLOWCATALYST_CLIENT_SECRET`
(the OAuth client), `FLOWCATALYST_SIGNING_SECRET` (the HMAC secret the platform
signs its deliveries to the application with, which the SDKs verify with) and
`FLOWCATALYST_WEBHOOK_AUTH_TOKEN` (the bearer token it sends with them), beside
`FLOWCATALYST_BASE_URL`, `FLOWCATALYST_APP_CODE` and `FLOWCATALYST_APP_KEY`.
A key already in `.env` is rewritten in place; a secret that had another value
keeps it in a `# replaced by fcdev init:` comment line above. The platform
shows these secrets only once, so `fcdev init` refuses an application code
that already exists and writes nothing; for such an application,
`fcdev init --code <code> --regenerate-signing-secret` replaces its signing
secret and writes the new one (a running copy of the application verifying
with the old one refuses deliveries until restarted with the new `.env`).

**An application built on the FlowCatalyst framework** reads no `.env`: it
reads `config/*.yaml`, the environment and, when `APP_ENV` is `local` or
`test`, `config/secrets.local.yaml`. For it, run init with `--framework`
(`--root` is the application's repository, `.` by default):

```sh
fcdev init --framework --code orders --name Orders --app-url http://localhost:8091
```

That writes the framework's keys to `config/secrets.local.yaml` instead of
`.env` (merged into the file, secrets never printed): `flowcatalyst.base-url`,
`flowcatalyst.application`, `flowcatalyst.client-id`,
`flowcatalyst.client-secret`, `flowcatalyst.receivers.signing-secret`,
`flowcatalyst.receivers.bearer-token`, `auth.issuer`, `auth.client-id`,
`auth.public-base-url` and `database.instances.main.url`, `.username` and
`.password`. It also provisions a PUBLIC login client whose redirect URI is
`{--app-url}/auth/callback`, and creates a database and role of the
application's own (its code with `-` as `_`) on fcdev's PostgreSQL, never the
platform's `flowcatalyst` database (`--no-app-db` skips that). Init refuses,
before creating anything, when git does not ignore
`config/secrets.local.yaml`. Run again for an application that exists, it
reuses the login client, keeps a database password that still logs in and
names any service-account secret the file lacks (`--regenerate-signing-secret`
writes a new signing secret). It does not set `flowcatalyst.enabled`: switch
the platform on in the application. Details: `docs/fcdev-apps-spec.md`.

Those credentials are provisioned exactly like an
application service account made in the admin UI: they carry the
`platform:application-service` role and are confined to that one
application. Event types you publish must therefore start with
`<application-code>:` (anything else is rejected with 400), and event types
are registered through the SDK sync endpoint
(`POST /api/applications/{appCode}/event-types/sync`) rather than
`POST /api/event-types`, which needs admin event-type permissions the
application role does not carry.

Quality gates:

```sh
make install-hooks    # once: git pre-push hook that runs `make pre-push`
make pre-push         # fast gate (~1 min, no Docker): build, vet, pinned lint, conformance, changed-package tests
make test             # unit + integration (embedded Postgres)
make lint             # pinned golangci-lint (built into ./.tools with your Go)
make ci               # everything CI runs, same order, same pinned tools
```

See [`docs/contributing.md`](docs/contributing.md) ("Before you push").

---

## SDKs & client libraries

### Platform SDKs

| Language | Location |
|---|---|
| Go (separate module) | [`pkg/fcsdk/`](pkg/fcsdk/) |
| TypeScript / JavaScript | [`clients/typescript-sdk/`](clients/typescript-sdk/) |
| Laravel / PHP | [`clients/laravel-sdk/`](clients/laravel-sdk/) |
| Java (25+) | [`clients/java-sdk/`](clients/java-sdk/) |
| Rust | [`clients/rust-sdk/`](clients/rust-sdk/) |
| Python (async, unreleased) | [`clients/python-sdk/`](clients/python-sdk/) |

The TypeScript, Laravel, and Java SDKs regenerate their wire models from the
huma OpenAPI spec (`make sdk-spec` / `make sdk-generate`); releases are cut with
`make release-<lang>-sdk` (or `make release-all-sdks`) and mirrored to
standalone repos. All platform SDKs cover the transactional outbox pattern,
declarative definition syncing (event types, roles, subscriptions), and webhook
signature verification.

### Function guest SDKs & field session libraries

| Surface | Location |
|---|---|
| Function guest SDKs (Wasm / QuickJS) | [`clients/fn-go/`](clients/fn-go/), [`clients/fn-rust/`](clients/fn-rust/), [`clients/fn-ts/`](clients/fn-ts/) |
| Field worker session libraries (DPoP, PIN/unlock keys, push) | [`clients/field-js/`](clients/field-js/), [`clients/field-android/`](clients/field-android/), [`clients/field-ios/`](clients/field-ios/), [`clients/field-react-native/`](clients/field-react-native/) |

---

## Technology stack

| Layer | Technology |
|---|---|
| Language | Go 1.27 (platform, router, CLI, Wasm host) · Java 25 / Apache Camel ([`ingestor/`](ingestor/)) |
| HTTP router | go-chi/chi v5 |
| API / OpenAPI | huma v2 (OpenAPI 3.1, generated spec locked in `api/openapi.lock.json`) |
| Database | PostgreSQL via pgx v5; handwritten SQL compiled with sqlc; goose migrations |
| Embedded DB (dev) | fergusstrange/embedded-postgres |
| Queue | AWS SQS FIFO (prod), embedded Postgres (dev); NATS JetStream supported |
| Functions | tetratelabs/wazero (in-process Wasm + embedded QuickJS runtimes) |
| Auth | RS256 JWT (golang-jwt + lestrrat-go/jwx), OIDC bridge (coreos/go-oidc), WebAuthn/passkeys (go-webauthn), DPoP, Argon2id passwords, HMAC webhook signing |
| Caching / HA | bounded in-process LRU + Redis (go-redis) for leader election & distributed caches |
| Metrics | Prometheus (client_golang) |
| Scheduling | robfig/cron |
| Secrets | AWS Secrets Manager & SSM Parameter Store (`secretref`), AES-256-GCM encrypted values |
| CLI | spf13/cobra |
| MCP | modelcontextprotocol/go-sdk (read-only server for LLM clients) |
| UI | Server-rendered `templ` + Datastar console (`internal/ui/`, mounted at `/ui` with legacy URL redirects in `internal/consoleredirect`) |

PostgreSQL extensions: **none required**. Partitioning is managed in-process,
the same code in dev and prod — no `pg_partman` or `pg_cron`.

---

## Operator notes

### Default HTTP port

`fc-server` defaults to `FC_API_PORT=8080`. Older deployments defaulted to
`3000` — operators behind load-balancer rules that hard-code `3000` should set
`FC_API_PORT=3000` explicitly. The `FC_API_PORT` env var (or its legacy alias
`PORT`) overrides the binary default.

| Service       | Default             | Override env             |
|---------------|---------------------|--------------------------|
| Platform HTTP | `FC_API_PORT=8080`  | `FC_API_PORT` / `PORT`   |
| fcdev        | `--api-port 8080`   | `FC_API_PORT` / `--api-port` |
| fcdev bind   | loopback only       | `FC_API_BIND` / `--bind` (e.g. `0.0.0.0`) |
| Metrics       | `FC_METRICS_PORT=9090` | `FC_METRICS_PORT`        |
| MCP           | `127.0.0.1:8090`    | `FC_MCP_PORT` / `FC_MCP_BIND` |

`fcdev` listens on the local machine only (`127.0.0.1` and `[::1]`) by default: it seeds a well-known administrator password and accepts `X-FC-Test-*` test headers, which are honoured only from the local machine. To reach it from another device, start it with `--bind 0.0.0.0` (or `FC_API_BIND=0.0.0.0`). `fc-server` is unchanged: with `FC_API_BIND` unset it listens on all interfaces.

The complete environment-variable reference (every variable the server, subsystems, and `fcdev` read, with defaults and aliases) is in [`docs/environment-variables.md`](docs/environment-variables.md).

---

## Documentation

- [`docs/architecture.md`](docs/architecture.md) — package layout and library choices
- [`docs/contributing.md`](docs/contributing.md) — before you push: `make pre-push`, `make ci`, pinned tools
- [`CONVENTIONS.md`](CONVENTIONS.md) — engineering conventions (read before writing code)
- [`docs/usecase-pattern.md`](docs/usecase-pattern.md) — the `usecaseop` use-case envelope (Operation, sealed Plan, Run)
- [`docs/wire-contract.md`](docs/wire-contract.md) — the HTTP wire contract and how it's enforced
- [`docs/sqlc.md`](docs/sqlc.md) — sqlc workflow and conventions
- [`docs/oidc-security-audit.md`](docs/oidc-security-audit.md) — OIDC implementation security review
- [`docs/adr/`](docs/adr/) — architecture decision records

---

## License

Copyright © 2026 Belac (FlowCatalyst)

| Component | License | Text |
| --- | --- | --- |
| Platform (`cmd/`, `internal/`, and everything not listed below) | Apache-2.0 | [`LICENSE`](LICENSE), [`NOTICE`](NOTICE) |
| Go SDK (`pkg/fcsdk/`, its own Go module) | Apache-2.0 | [`pkg/fcsdk/LICENSE`](pkg/fcsdk/LICENSE), [`pkg/fcsdk/NOTICE`](pkg/fcsdk/NOTICE) |

The platform and the Go SDK are permissively licensed so that anyone can run,
modify and build on them without a legal review standing in the way; the Apache
licence also carries an explicit patent grant. The Go SDK is a separate Go
module (`github.com/flowcatalyst/go-sdk`) and carries its own
copy of the licence and notice, because a module download contains only the
module's own directory.
