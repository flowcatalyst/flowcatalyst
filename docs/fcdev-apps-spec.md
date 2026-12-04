# fcdev for applications on the FlowCatalyst framework

Status: **specification, written before the code (2026-12-04); decisions D1 to D8 confirmed by the owner
(2026-12-04).** Section 6 says what was built.

The framework's contract `docs/contracts/application-template.md` (framework repository, sections 3,
8.2 and 15) asks two things of the platform's development binary, both confirmed by the owner on
2026-12-04:

- **Decision 9.** An `fcdev init` option that writes the framework's keys to the application's
  `config/secrets.local.yaml` and provisions a login client for a local redirect URI. The framework
  reads no `.env` file, and the template ships no translator and no fake sign-in.
- **Decision 11.** The application's database lives on fcdev's embedded PostgreSQL 18, in a database
  and role of its own (never the platform's `flowcatalyst` database), created by fcdev with decision
  9's option, idempotently, its URL written to the same file; `fcdev db upgrade` keeps the
  application databases across a PostgreSQL major version.

The platform's rule holds: fcdev does what a developer would otherwise do by hand against the local
platform (register an application, provision its credentials, create a database). Nothing here is a
platform feature of a deployed environment.

## 1. The option: `fcdev init --framework`

```
fcdev init --framework --code orders --name Orders --app-url http://localhost:8091 --root ../orders
```

| Flag | Meaning |
|---|---|
| `--framework` | The application is built on the framework: write its keys to `<root>/config/secrets.local.yaml` instead of `.env`, provision a login client, create its database. |
| `--app-url` | The application's local origin (scheme, host, port; no path). Required with `--framework` (asked for when interactive). It is `auth.public-base-url`, and `{app-url}/auth/callback` is the login client's redirect URI. |
| `--no-app-db` | With `--framework`: do not create a database; no `database.*` key is written (a team with its own PostgreSQL sets the URL itself). |

Without `--framework`, `fcdev init` is exactly what it was: the `.env` with the SDKs' names
(`FLOWCATALYST_APP_CODE`, `FLOWCATALYST_SIGNING_SECRET`, `FLOWCATALYST_WEBHOOK_AUTH_TOKEN`, ...). Those
names are the platform SDKs' (Go SDK `webhook.SigningSecretEnvVar`, Laravel, Rust, TypeScript) and are
right for them; only the framework reads other names, in another file.

### 1.1 The keys written

Every key is the framework's, checked against its code (`go/flowcatalyst/settings.go`,
`go/auth/module.go`, `go/database/database.go`), in the nested YAML shape its examples use. The file is
read by the framework only when `APP_ENV` is `local` or `test` (`go/config/load.go`).

| Key | Value | Secret |
|---|---|---|
| `flowcatalyst.base-url` | `--api-base-url` (default `http://localhost:8080`) | no |
| `flowcatalyst.application` | the application code | no |
| `flowcatalyst.client-id` | the service account's OAuth client id | no |
| `flowcatalyst.client-secret` | its client secret | yes |
| `flowcatalyst.receivers.signing-secret` | the service account's signing secret (the platform signs every delivery with it) | yes |
| `flowcatalyst.receivers.bearer-token` | the service account's webhook token (sent as `Authorization: Bearer` on every delivery) | yes |
| `auth.issuer` | `--api-base-url` (fcdev's token issuer is its own base URL) | no |
| `auth.client-id` | the login client's id | no |
| `auth.public-base-url` | `--app-url` | no |
| `database.instances.main.url` | `jdbc:postgresql://<host>:<port>/<db>`, the server the platform's database is on | no |
| `database.instances.main.username` | the application's role | no |
| `database.instances.main.password` | the role's password | yes |

Not written: `flowcatalyst.enabled` (the application's `application.yaml` decides, and the same file is
read under `APP_ENV=test`, where switching the platform on would be a surprise), `auth.client-secret`
(the login client is PUBLIC, see 1.3), `auth.cookie-keys` (only for the cookie session store),
`flowcatalyst.subscription-target-base-url` (not a secret; it belongs in `application.yaml`).

The `url` uses the `jdbc:` form because both the Go framework (which drops the prefix) and the Java
framework read it; the password is its own key so the URL can be printed.

### 1.2 Secrets

- Generated at random (the platform's own generators; the role's password 32 random bytes, base64url).
- Written only to `config/secrets.local.yaml`, mode `0600`, never printed: the output names the keys
  written, not their values.
- **Before anything is created**, fcdev asks git whether `config/secrets.local.yaml` is ignored in
  `--root` (`git check-ignore`). Not ignored, or tracked: init refuses and creates nothing, naming the
  line to add to `.gitignore`. `--root` not in a git repository, or no git: a warning, and init goes on.
- The file is merged, not replaced: other keys, comments and order stay. A secret that had another,
  non-empty value keeps it in a comment above the key (`# replaced by fcdev init: <old>`), as the
  `.env` writer does, so a value the developer set is never lost.
- A key written as one dotted key (`flowcatalyst.client-secret: ...` at the top level) is found and
  rewritten where it is, so the file never holds a key twice.

### 1.3 The login client

The same use case as the console and `POST /api/applications/{id}/provision-login-client`
(`ProvisionLoginClient`): a **PUBLIC** client (authorization code with PKCE, refresh token, `openid
profile email`), linked to the application, redirect URI `{app-url}/auth/callback` (the framework's
fixed callback path). PUBLIC because the template's configuration names `auth.client-id` only (contract
sections 5 and 8.1).

Idempotent: an active PUBLIC client linked to the application with the authorization-code grant and
that redirect URI already is reused; its id is not secret, so nothing is lost by reusing it. No
post-logout redirect URI is registered (decision D3).

### 1.4 The database (decision 11)

- On the server the platform's database is on: the embedded PostgreSQL (port 15432) by default, or
  the server of `--database-url`, connected as fcdev connects (the embedded superuser).
- Database and role: the application code with `-` replaced by `_` (`order-intake` → `order_intake`),
  at most 63 bytes. Refused: `flowcatalyst`, `postgres`, `template0`, `template1` and a `pg_` prefix.
- The role: `LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION`, owner of the database (so it
  owns the `public` schema's rights to create there; nothing else on the server).
- Idempotent: the role and the database are created when missing. A role that exists keeps its
  password when the file's `database.instances.main.password` still logs in as it; otherwise a new
  password is set and written.
- The service's tests are unchanged: they use the framework's own embedded PostgreSQL (`fwtest`).

### 1.5 An application that exists

Without `--framework`, init refuses an existing code as before. With `--framework` it does not
refuse: it does the idempotent parts (the login client, the database, the non-secret keys including
the service account's client id, found through its principal) and leaves the three service-account
secrets in the file as they are, because the platform shows them only when it creates them. With
`--regenerate-signing-secret` it also regenerates the signing secret and writes it to
`flowcatalyst.receivers.signing-secret`. The client secret is rotated on the console's OAuth client
page, as today. Init says which of the three keys the file still lacks.

### 1.6 Validation

With `--framework` the code must match the framework's `[a-z][a-z0-9-]*` (the platform alone also
allows `_`), and `--app-url` must be an `http` or `https` origin with no path, query or fragment (what
the framework's `auth.public-base-url` check accepts).

## 2. `fcdev db upgrade`: every database is carried

Today the command moves the old data directory aside and initialises an empty cluster: the platform's
database is rebuilt from migrations and seed, and every other database is left only in the backup.
With an application's database on the same server that loses the developer's data, and with it the
platform's registrations the application's secrets belong to.

### 2.1 The new behaviour

1. The old cluster's major comes from `PG_VERSION`, as today.
2. fcdev finds `pg_dump` and `pg_restore` (in `--pg-bin-dir`, else on `PATH`) and checks that their
   major is at least the old cluster's (pg_dump cannot read a newer server). The embedded PostgreSQL
   distribution ships neither tool, nor `pg_upgrade`; a developer has them from a PostgreSQL
   installation or the client package (`brew install libpq`, `apt install postgresql-client-18`).
3. The data directory is moved aside to the timestamped backup, as today.
4. The old cluster is started **from the backup** with the old major's binaries (downloaded by the
   embedded-postgres library into their own directory beside the current ones), on a free port.
5. A fresh cluster of the pinned major is initialised in the data directory.
6. Every role other than the superuser and the `pg_` roles is copied with its attributes, its
   password verifier (SCRAM or MD5, copied as stored, so the passwords in the applications' files
   still work) and its memberships.
7. Every database that accepts connections and is not a template is copied: `pg_dump --format=custom`
   from the old server, `pg_restore` into the new one (`--create` for a database the new cluster lacks,
   so its owner and settings come along; into the existing one for `flowcatalyst` and `postgres`).
8. Both servers stop; the platform's migrations and seed run on the carried `flowcatalyst` database
   (the newer fcdev may have newer migrations).
9. `--no-backup` removes the backup only now, after success.

If any step fails, the new data directory is removed and the backup is moved back into place: the
cluster is as it was before the command, and the error says so.

### 2.2 Without the tools

`fcdev db upgrade` refuses and names the tools and `--pg-bin-dir`. `--reinitialise` is today's
behaviour, kept for a developer who wants it: a fresh cluster, the platform's database rebuilt from
migrations and seed, every other database only in the backup (or gone, with `--no-backup`).

### 2.3 Caveats

- A database using PostGIS needs the add-on for the new major installed first (`fcdev install
  postgis`), and the old cluster must have had it: the copy otherwise fails and the cluster is put back.
- Database-level grants and settings come along for the databases restored with `--create`; for
  `flowcatalyst` and `postgres` only their contents.

## 3. Tests

- Unit (`go test -race ./cmd/fcdev`): the YAML merge (new file, nested and dotted keys, comments kept,
  replaced secret kept in a comment, mode `0600`), the database name rules, the origin check, the git
  ignore check against a real temporary repository (ignored, not ignored, tracked, not a repository),
  the tool version parse.
- Integration (`-tags=integration`): `--framework` against the test server end to end (application,
  service account, login client, role and database created; the role logs in with the written
  password; a second run reuses the client and keeps the password; nothing printed holds a secret);
  `db upgrade` from a real PostgreSQL 17 cluster to 18 carrying a role, its database and a row, and a
  row in `flowcatalyst`; a failing `pg_dump` leaves the 17 cluster in place. The upgrade test skips
  when `pg_dump` is not on `PATH` or the two embedded archives are not cached (it never downloads).

## 4. Decisions for the owner

**Confirmed by the owner, 2026-12-04: D1 to D8 as written below.**

- **D1. `.env` or the YAML file.** `--framework` writes `config/secrets.local.yaml` **instead of**
  `.env`: one copy of each secret, in the file the framework reads. Without the flag nothing changes
  for the SDKs' users. Alternative: both files.
- **D2. `flowcatalyst.enabled` is not written** (section 1.1): the developer switches the platform on
  in `application-local.yaml` or with `FLOWCATALYST_ENABLED=true`. Alternative: write `true`, which
  `APP_ENV=test` would also read.
- **D3. No post-logout redirect URI** on the login client: the framework sends none unless the
  application sets `auth.PostLogoutRedirect(path)`, whose path fcdev cannot know. Alternative: an
  `--app-post-logout-path` flag.
- **D4. Database name from the code** (`-` to `_`), no flag to choose another. Alternative:
  `--app-db-name`.
- **D5. `db upgrade` needs `pg_dump`/`pg_restore` from outside fcdev** and refuses without them, with
  `--reinitialise` as the old behaviour. Alternatives: fcdev downloads a client package (none is
  published in the embedded-postgres format), or re-initialise silently when only the platform's
  database exists (it still loses the registrations an application's secrets belong to).
- **D6. Refuse when the file is not git-ignored; warn when there is no repository** to ask. A flag to
  override was not added: adding the line is the fix.
- **D7. An existing application with `--framework` is not refused** (section 1.5): the idempotent parts
  run and the missing secrets are named. Today's refusal stays without the flag.
- **D8. The platform's database is carried too** by `db upgrade` (not rebuilt), so the applications'
  registrations and credentials survive with their databases.

## 5. Not in scope

The framework's template (`fw new`), which writes `config/secrets.local.example.yaml` and the
`.gitignore` line; the Java platform's tooling; a deployed environment.

## 6. What is built

Built 2026-12-04 as specified, each decision of section 4 as recommended there (awaiting the owner).

| Part | Where | Tests |
|---|---|---|
| `init --framework`, `--app-url`, `--no-app-db` | `cmd/fcdev/init.go`, `cmd/fcdev/init_framework.go` | `init_framework_test.go` (YAML merge, names, origin, git check); `init_framework_pg_test.go` (end to end against the test server, idempotence, a password that no longer logs in, `--regenerate-signing-secret`, an existing application, an unignored file) |
| `db upgrade` carrying, `--pg-bin-dir`, `--reinitialise` | `cmd/fcdev/db.go`, `cmd/fcdev/db_carry.go` | `db_carry_test.go` (tool discovery and versions, quoting); `db_upgrade_pg_test.go` (a real PG17 cluster carried to 18; a failing `pg_dump` puts the 17 cluster back) |

Choices the build made within the spec:

- Without `--framework`, `--app-url` and `--no-app-db` are refused rather than ignored.
- The login client is found again by: active, PUBLIC, linked to the application, the
  authorization-code grant, and the exact redirect URI. A different `--app-url` provisions a second
  client (the first is left alone).
- A database that exists with another owner is left as it is, with a warning.
- When a step after the service account's creation fails (the login client, the database), the keys
  gathered so far, with the once-shown secrets, are still written before the error is returned.
- `db upgrade` keeps the old major's binaries beside the current ones (`bin-pg<major>`,
  `runtime-pg<major>` in fcdev's cache) and uses a free port for the old server; the upgrade test
  skips unless both embedded archives are already cached and `pg_dump` 17 or newer is on `PATH`.
- `FLOWCATALYST_APP_KEY` (the platform's own key, which `.env` carried) is not written to the
  application's file: it is not a framework key, and fcdev persists it beside its data directory.
