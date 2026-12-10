# Working rules for `flowcatalyst-go`

Read `CONVENTIONS.md` first — it is the binding contract for aggregates, `usecaseop`, `sqlc`, migrations (`internal/migrate/sql/`), typed IDs (`internal/ids/`), huma HTTP handlers, `api/openapi.lock.json`, and `uowseal`/`idconv` static analyzers.

## Key Architectural Rules

- **Feature flags (`internal/platform/featureflag/`, `pkg/fcsdk/flags`, `clients/*/flags`):**
  - Value types are **strictly `BOOL` and closed `ENUM` ONLY** (never free-form string/int flags — prevent configuration creep).
  - Never overwrite runtime state (`killed`, `default_override`, `rules`, `ffg_client_overrides`) on code sync (`POST /api/applications/{appCode}/flags/sync`); omitted keys are marked `in_code = FALSE` ("Orphaned").
  - Every flag/override write MUST bump `ffg_app_revisions` and emit `SELECT pg_notify('fc_flags_changed', application_id)` inside the same committing transaction.
  - Delegated client overrides honour `X-On-Behalf-Of` only from service accounts, enforce `governance == CLIENT_MANAGED`, `locked == false`, and active client enablement in `app_client_configs`.
  - Keep `api/openapi.lock.json` and `tools/dump-spec/testdata/sdk-classification.golden` in sync (`make api-diff`), and regenerate downstream clients (`make sdk-generate`) when adding endpoints.
- **Unbounded tables & cleanup:**
  - Range-partition unbounded operational/audit/event/log tables on their timestamp and drop expired partitions rather than running unbounded `DELETE` sweeps.
- **Relational columns vs. JSONB:**
  - Promote fields used in `WHERE`, `ORDER BY`, joins, or tenant/app scoping to real indexed relational columns; keep `JSONB` for cohesive rule/payload documents only.
- **Synthetic (test / smoke) users (`iam_principals.synthetic`, `docs/synthetic-users.md`):**
  - Use `synthetic: true` (with `generatePassword: true` or via `fcdev synthetic-user create` / `/ui/users`) for non-human smoke/QA accounts on a dedicated owned non-SSO subdomain — never build custom `/smoke-login` bypasses or use unowned third-party domains.
  - Platform use cases enforce zero outbound email (invite, welcome, reset, forgot-password), forbid `ANCHOR` scope, forbid platform roles / `platform:*` permissions, and forbid `allApplications: true`; minted ID and access tokens emit `"synthetic": true` (omitted when false).
  - Generated passwords are 32 random URL-safe chars stored hashed only and returned once (`PopGeneratedPassword`, never logged or persisted in plaintext).
- **Verification before committing:**
  - `go test -race ./...` (plus `-tags=integration` for Postgres suites), `make analyze` (`uowseal` + `idconv`), `make vet`, `make api-diff`, and pinned `golangci-lint`.

## Internal Notes & Handoffs (`../flowcatalyst-notes`)

- **Do NOT commit handoffs, working plans, punch-lists, spikes, security-scan logs, or client-specific notes into `docs/`.** This repository is public (Apache-2.0); `docs/` is reserved for living architecture, operator, contributor, and feature documentation (and `docs/published/` for embedded platform docs).
- Write internal/working documents to the private sibling repository **`../flowcatalyst-notes`** (GitHub: `flowcatalyst/flowcatalyst-notes`, private):
  - `../flowcatalyst-notes/handoffs/` — cross-implementation handoff notes (Go ↔ Java/Rust/SPA/SDKs)
  - `../flowcatalyst-notes/client-specific/` — consulting-client or customer-specific rollout notes, comparisons, and audits
  - `../flowcatalyst-notes/plans-archive/` — working implementation plans, owner-ruling TODOs, bug-fix ledgers, and point-in-time security scan reports
  - `../flowcatalyst-notes/spikes/` — point-in-time spikes, benchmarks, and language comparisons
- **No client or customer names in public docs or examples:** never reference real customer/consulting-client organisations, internal mono-repos, or private deploy repos in `docs/`, comments, or fixtures — use neutral placeholders (e.g. `acme`).
