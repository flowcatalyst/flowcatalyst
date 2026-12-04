# Authorization for applications' MCP endpoints: platform specification

Status: **written 2026-12-04, before the code; amended as built; every decision of section 11
confirmed by the owner 2026-12-04.**
The platform's half of the framework contract `flowcatalyst-framework/docs/contracts/mcp.md`,
section 12, items 1 to 3. Everything here is new. File paths are this repository's unless they name
the framework. "Build status" (at the end) says what is built.

An application built on the framework can serve some of its typed operations as MCP tools at one
endpoint (`POST {mcp.path}`). The endpoint is an OAuth resource server and this platform is its
authorization server. Today every access token the platform issues names the platform as its
audience, so a token for one application's endpoint is also a token for every other application's,
and the framework meets MCP's audience rule by a scope instead (its section 4.4). An agent that acts
for a person also needs an OAuth client that an operator registered by hand. This specification
closes both gaps:

| Contract item (section 12) | Platform piece | Section |
|---|---|---|
| 1. A token's audience per resource (RFC 8707) | Protected resources, declared by applications; `resource` on `/oauth/authorize` and `/oauth/token`; `aud` is the resource | 2, 3 |
| 2. Client ID Metadata Documents | A client whose `client_id` is an HTTPS URL, fetched under SSRF rules, cached, with a consent page and an operator switch | 4 |
| 3. Authorization server metadata and `iss` (RFC 8414, RFC 9207) | `/.well-known/oauth-authorization-server`; `iss` on every authorization response | 5 |

The owner's rule decides the split: the platform holds the identity, the clients and the grants (a
credential held once, a consent given once); the application declares what it serves and checks the
audience.

## 1. Terms

- **Resource:** an absolute URI that names a protected resource of one application, such as
  `https://orders.example.com/mcp`. A token issued for it carries it as `aud`.
- **Canonical form** of a URI (section 2.2): what the platform stores, compares and puts in `aud`.
- **Metadata client:** an OAuth client whose `client_id` is the HTTPS URL of a Client ID Metadata
  Document (draft-ietf-oauth-client-id-metadata-document), as opposed to a **registered client**
  (a row of `oauth_clients`).

## 2. Protected resources

### 2.1 The registry

Table `oauth_resources` (migration 170): `id` (`ors_` TSID), `uri` (the canonical form, unique,
at most 500 characters), `application_id`, `application_code`, `name` (1 to 100 characters, shown on
the consent page), `created_at`, `updated_at`. Not partitioned: one row per declared resource.

A resource belongs to exactly one application. The platform issues a resource-bound token only for a
URI in this table.

Resources are declared by the application, in code, and synced:
`POST /api/applications/{appCode}/resources/sync` (operation `syncResources`, tag `sdk-sync`).

- Permission `platform:application-service:resources:sync`, held by `platform:application-service`
  (seed, and migration 171 for existing deployments). The handler resolves `{appCode}` (404 when
  unknown) and confines an application-scoped caller to its own applications (`requireAppAccess`,
  as every sync).
- Body `{"resources":[{"uri","name"}]}`, at most 20. Response: the shared sync result
  `{applicationCode, created, updated, deleted, syncedCodes}`, where `syncedCodes` are the
  canonical URIs.
- **The payload is the set.** A resource of the application that is not listed is deleted. Tokens
  already issued for it stay valid until they expire (an hour at most); a refresh token bound to it
  stops working (`invalid_grant`).
- Refusals, each refusing the whole sync with nothing written: a URI that is not acceptable
  (section 2.2) `400 RESOURCE_URI_INVALID`; a URI listed twice (after canonicalisation)
  `400 RESOURCE_DUPLICATE`; a name empty or over 100 characters `400 RESOURCE_INVALID`; a URI equal
  to the platform's own issuer, or with the issuer's origin, `400 RESOURCE_RESERVED`; a URI another
  application holds `409 RESOURCE_TAKEN` (naming the other application's code).
- One `usecaseop.Sync` plan: the saved and deleted rows and the rollup event
  `platform:admin:oauth-resource:synced` (`applicationCode`, `created`, `updated`, `deleted`,
  `syncedUris`).

Operator read: `GET /api/oauth/resources?applicationCode=` (tag `oauth-clients`; anchor scope and
`platform:auth:oauth-client:view`, the permission that reads OAuth clients).

### 2.2 The canonical form

A URI is acceptable as a resource when it parses as an absolute URI with scheme `https` (or `http`
with a loopback host: `localhost`, `127.0.0.1`, `[::1]`, for development), a host, no user
information, no query and no fragment, and is at most 500 characters. Its canonical form lower-cases
the scheme and the host, drops the default port (`:443` for `https`, `:80` for `http`) and drops a
path that is exactly `/`. The rest of the path is kept as given (no trailing-slash folding, no
percent-decoding): RFC 8707 and the MCP specification compare resources as strings, and the
framework sends `mcp.public-url` as it is configured.

The same function canonicalises a URI at sync and a `resource` parameter at `/oauth/authorize` and
`/oauth/token`, so `HTTPS://Orders.Example.com:443/mcp` asks for `https://orders.example.com/mcp`.

## 3. Resource indicators (RFC 8707)

### 3.1 The parameter

`resource` is accepted on `/oauth/authorize` and on every grant of `/oauth/token`
(`authorization_code`, `refresh_token`, `client_credentials`).

- **One resource per request.** Two or more `resource` parameters are `invalid_target`.
- A value that is not acceptable (section 2.2) is `invalid_target`.
- A value whose canonical form equals the platform's issuer is the platform itself: the request is
  treated as if `resource` were absent and the token is the platform token it is today. (An OAuth
  client that names the platform as its resource keeps working.)
- Any other value must be a registered resource (section 2.1), else `invalid_target`.
- Absent: nothing changes for a registered client. A metadata client must send it (section 4.5).

At `/oauth/authorize`, every check of the client and the `redirect_uri` comes first; a refusal of the
resource is then an error redirect (`error=invalid_target`), as RFC 8707 section 2 describes.

### 3.2 Who may ask for which resource

| Grant | Client | May ask for resource R of application A when |
|---|---|---|
| `client_credentials` | registered, confidential, linked to a service account | always (the token is narrowed to A, 3.3) |
| `client_credentials` | a developer credential (a `prn_` client id) | always |
| `authorization_code` | registered | the client is flagged `apiAccess` and its `applicationIds` are empty or contain A |
| `authorization_code` | metadata client | always, after the person's consent (section 4.6) |
| `refresh_token` | the client the family was issued to | R is the family's resource (or absent, meaning the family's) |

A registered client that is not flagged `apiAccess` receives identity tokens only (no authority);
asking it for a resource is `invalid_target` rather than a silent identity token.

At the token endpoint, redeeming a code: a `resource` parameter must equal the code's resource
(both canonical), or be absent; anything else is `invalid_target`. A code issued without a resource
cannot gain one at redemption.

### 3.3 The token

A token for resource R of application A is an access token (`token_use` `api`) with:

- `aud`: R's canonical URI, a string. It does **not** contain the platform's audience, so the
  platform's own API refuses it (the bearer check requires the platform audience in `aud`), and so
  does every application's ordinary bearer check (framework contract sessions-and-login 5.6, which
  requires the issuer): it is good only at R.
- `roles`: the principal's roles that belong to A (platform-wide roles and other applications'
  roles drop out).
- `scope`: the permissions of those roles, intersected with the requested permission scopes when
  any were requested (the same rule as today's `grantedScope`); for a metadata client, further
  limited to what the person consented to (section 4.6).
- `applications`: A when the principal reaches A (`all_applications` or an access binding), else
  empty; `all_applications` false.
- `clients`, `tier`, `type`, `sub`, `name`, `email`: as for any access token (the client the call
  acts for is still chosen by the application from `clients`).
- `azp`: the client id for the authorization-code and refresh grants (a metadata client's URL), as
  today; absent for `client_credentials`, as today.

**An empty grant is refused**, never issued: when the scope comes out empty, `client_credentials`
answers `invalid_scope`; the authorization endpoint redirects with `access_denied` (checked when the
code would be issued); redeeming a code or a refresh token answers `invalid_grant`.

The token response carries `scope` as today. The ID token (when `openid` was asked) is unchanged:
its audience is the client.

### 3.4 Where the resource is kept

- The authorization code and the refresh token family carry the resource in their stored payload
  (`oauth_oidc_payloads`, JSON member `resource`); a rotation copies it, so a family stays bound to
  one resource.
- The sign-in round trip carries `resource` with the other `/oauth/authorize` parameters (the
  sign-in pages' context, the pending-authorization stash) and through an SSO sign-in: the OIDC
  login state gets a column `oauth_resource` (migration 172) and the resumed `/oauth/authorize`
  carries it.

## 4. Client ID Metadata Documents

### 4.1 Why this and not dynamic registration

The MCP authorization specification (2025-11-25) prefers Client ID Metadata Documents (CIMD) and
keeps dynamic client registration (RFC 7591) for compatibility. CIMD stores nothing: a client is a
URL that its owner serves, and the platform reads it when the client is used. Dynamic registration
would create a row per registration from an unauthenticated endpoint (storage that grows with every
caller, a clean-up job, a registration rate limit, and clients nobody owns). No client the platform
must serve needs it, so **dynamic registration is not built** (decision 9).

### 4.2 The operator switch

`FC_OAUTH_CLIENT_METADATA_DOCUMENTS` (`off` by default; `on`). Off, a URL `client_id` is an unknown
client everywhere, the discovery documents say `client_id_metadata_document_supported: false`, and
the refresh tokens already issued to metadata clients stop working at their next use (the client can
no longer be resolved). `FC_OAUTH_CLIENT_METADATA_HOSTS` optionally restricts the hosts a document
may come from (comma-separated host patterns, `*` matching within one label (patterns and hosts are compared label by label with `path.Match`), such
as `claude.ai,*.example.com`); empty allows any public host.

`FC_OAUTH_CLIENT_METADATA_ALLOW_LOOPBACK` (development only, off by default) lets a document be
fetched over `http` from a loopback host, for a client under development on the same machine. The
server logs a warning at start when it is on.

### 4.3 Which `client_id` is a metadata client

A `client_id` is looked up as a registered client first. When there is none, the switch is on and the
value starts with `https://` (or `http://` with the loopback allowance), it is a metadata client and
must be a **client identifier URL** (draft section 3), else `invalid_client`:

- at most 200 characters (the width the sign-in state's `oauth_client_id` column has);
- scheme `https`; a host; no user information; a path other than `/`; no `.` or `..` segment; no
  query; no fragment;
- its host is not an IP address of a special-use range and not the name `localhost`, unless the
  loopback allowance is on (section 4.4 checks the address the name resolves to as well);
- its origin is not the platform's own (the platform never serves a client's document; this also
  keeps the fetch off the platform itself);
- its host matches `FC_OAUTH_CLIENT_METADATA_HOSTS` when that is set.

URLs are compared as strings, never normalised (draft section 3).

### 4.4 Fetching the document

`internal/platform/auth/clientmetadata`:

- `GET` with `Accept: application/json` and a fixed `User-Agent`, no cookies, no credentials, no
  proxy from the environment.
- **SSRF:** the connection goes through `netguard` with the strict policy (public unicast addresses
  only; loopback only with the allowance; never link-local, metadata, private or CGNAT). The check
  runs on the resolved address at dial time, so a name that resolves to a private address is
  refused.
- **No redirects** (a `3xx` is an error); only `200` is a document.
- **Limits:** 5 seconds for the whole request; at most 5,120 bytes of body (a larger body is an
  error, not a truncation); the `Content-Type` must be `application/json` or `application/*+json`.
- **Concurrency:** at most 8 fetches at once in a process; a fetch for a URL already being fetched
  waits for that one. When 8 are running the request is answered as unavailable.
- **Caching:** a valid document is cached in memory per URL for its `Cache-Control: max-age`, clamped
  to 5 minutes at least and 24 hours at most (10 minutes when the header gives none; `no-store` and
  `no-cache` count as the minimum). At most 5,000 entries; the oldest is dropped first. An error is
  never cached, but a URL that failed is not fetched again for 30 seconds (the draft allows
  rate-limiting fetches): requests in that window get the same answer as the failure (invalid stays
  invalid, unavailable stays unavailable). An invalid document also drops any cached copy.
- **Failures:** a document that breaks a rule (4.5) or a `4xx` is *invalid*: `invalid_client`
  (at `/oauth/authorize` a `400` page, never a redirect to the client). A timeout, a network error, a
  `5xx`, the concurrency limit or a pause after such a failure is *unavailable*: `/oauth/authorize` answers `503`
  `temporarily_unavailable`, `/oauth/token` the same. A transient failure does not discard a document
  still cached: the expired copy is used until a fetch succeeds or finds the document invalid. A
  host that resolves to a refused address is *invalid*.

### 4.5 The document

The body is one JSON object (draft sections 4 and 5; MCP's requirements):

| Member | Rule |
|---|---|
| `client_id` | Required; equal to the URL fetched, character for character |
| `client_name` | Required; 1 to 100 characters after trimming; no control or formatting characters (Unicode `Cc` and `Cf`, so no right-to-left override that would disguise the name) |
| `redirect_uris` | Required; 1 to 10 strings; each `https` with a host, or `http` on `127.0.0.1`, `[::1]` or `localhost`; no fragment; at most 500 characters |
| `grant_types` | Optional, default `["authorization_code"]`; must contain `authorization_code`; only `authorization_code` and `refresh_token` are used, others ignored |
| `response_types` | Optional, default `["code"]`; must contain `code` |
| `token_endpoint_auth_methods_supported`, `token_endpoint_auth_method` | Optional; absent means `none`. The platform supports `none` only in this version, so `none` must be among them; when both are present the method must be in the list |
| `client_secret`, `client_secret_expires_at` | Must be absent |
| `jwks` and `jwks_uri` | Not both |
| anything else (`client_uri`, `logo_uri`, `scope`, `contacts` and so on) | Ignored: never fetched, never shown |

A metadata client is then used as a registered client would be, with these fixed properties: public
(it must not present a secret: `invalid_client`), PKCE with `S256` required, the
`authorization_code` grant (and `refresh_token` when the document lists it), its `redirect_uris`
compared exactly, except that a loopback `redirect_uri` matches whatever its port (RFC 8252 section
7.3, draft section 7). It is never a portal client, never `apiAccess`, and has no `applicationIds`.

### 4.6 What a metadata client can get, and the consent

- **Only the authorization-code grant, only for a resource.** `/oauth/authorize` without a
  `resource` (or with the platform's own) is `invalid_target`; `client_credentials` is refused (the
  client is public).
- **Never more than the person consents to.** After the person signs in, `/oauth/authorize` does not
  issue a code: it stores a pending consent (`oauth_oidc_payloads`, type `Consent`, 10 minutes,
  bound to the signed-in principal) and redirects to `GET /oauth/consent?id=`. The page shows:
  the host of the `client_id` in large type, the name the document gives (marked as the client's own
  claim), the host the browser will be sent back to (and, for a loopback `redirect_uri`, a warning
  that the application runs on this computer and that only a program the person just started should
  be approved), the application and the resource the token is for, the exact permissions the token
  will carry (3.3, from the person's roles and the requested scope), and the account. **Allow** posts
  to `/oauth/consent`; the platform issues the code with the consented permissions as its scope;
  **Deny** redirects with `access_denied`. When the permissions come out empty the page is not shown:
  the redirect is `access_denied`.
- The consent is **not remembered**: every authorization of a metadata client shows the page
  (`prompt=none` is `consent_required`). A token family lives on through refresh tokens, so a person
  approves once per connection, not per call.
- At redemption and on every refresh the scope is the consented set intersected with what the
  person's roles grant **now**, so a role removed later is a permission removed at the next refresh.
- The consent page is not framed (`frame-ancestors 'none'`, `X-Frame-Options: DENY`), its form is
  posted only by a same-site document (the `Origin` of the post must be the platform's), and the
  pending consent is single-use and only usable by the principal it was made for.

## 5. Discovery and the authorization response

### 5.1 `/.well-known/oauth-authorization-server`

RFC 8414 metadata beside `/.well-known/openid-configuration`, unauthenticated, `Cache-Control:
public, max-age=300`:

`issuer`, `authorization_endpoint`, `token_endpoint`, `jwks_uri`, `revocation_endpoint`,
`introspection_endpoint`, `userinfo_endpoint`, `scopes_supported`, `response_types_supported`
(`["code"]`), `response_modes_supported` (`["query"]`), `grant_types_supported`,
`token_endpoint_auth_methods_supported` (`client_secret_basic`, `client_secret_post`, `none`),
`code_challenge_methods_supported` (`["S256"]`), `authorization_response_iss_parameter_supported`
(`true`), `client_id_metadata_document_supported` (the switch). No `registration_endpoint`.

The OpenID configuration gains `authorization_response_iss_parameter_supported`,
`client_id_metadata_document_supported` and `none` in `token_endpoint_auth_methods_supported` (a
public client with PKCE already authenticates with none; the document did not say so).

The issuer has no path, so the RFC 8414 path-insertion forms are not needed.

### 5.2 `iss` on the authorization response (RFC 9207)

Every redirect from `/oauth/authorize` and `/oauth/consent` to a client's `redirect_uri`, a code or
an error, carries `iss={issuer}`. The SSO round trip ends in `/oauth/authorize`, so it is covered.
The portal plane's `/portal/authorize` carries it too, since it issues codes under the same issuer.

## 6. What the framework must change

Framework contract `mcp.md` section 4.4 is retired by this; the framework then changes in four
places (it is not changed here):

1. **The adapter's audience check.** On `{mcp.path}` (and its protected resource metadata routes) a
   bearer token is accepted when `aud` (a string, or an array containing it) equals the canonical
   form (section 2.2) of `mcp.public-url`. The issuer as audience is refused there: such a token was
   not issued for this endpoint. Everything else of sessions-and-login 5.6 still applies (`iss`, the
   signature, `exp`, `token_use` `api`, `sub`). The application's other routes keep requiring the
   issuer as audience, so a token for the MCP endpoint opens nothing else.
2. **Declaring the resource.** The framework syncs `{uri: mcp.public-url, name: "{application name}
   tools"}` to `POST /api/applications/{appCode}/resources/sync` with the application's other
   definitions, so that the platform knows the resource (without it, the agent's `resource` is
   `invalid_target`).
3. **The protected resource metadata.** `resource` is the canonical form of `mcp.public-url`; the
   platform's issuer stays the only `authorization_servers` entry.
4. **`{application}:admin:mcp:call` stays** the endpoint's own permission (it is how an operator sees
   and removes agent access in one place), but it no longer carries the audience rule.

A transition is needed only for agents that hold tokens with the issuer as audience (service
accounts calling today): they must send `resource` on their client-credentials request. The
framework may keep a setting that accepts the issuer as audience on the MCP endpoint for one
release; whether to have it is decision 10.

## 7. The Java platform

`flowcatalyst-javalin` runs beside this one on a shared database:

- **Migrations 170 to 172 byte for byte**: Flyway `V57`, `V58` and `V59` there (branch
  `platform/mcp-auth`, commit `e8df8318`, after mail's `V52` to `V56`), with the jOOQ classes, the
  migration counts, the schema fingerprint and a test of `V58`'s grant. A later mirror of Go 140 to
  144 or 150 takes `V60` or later (Flyway runs with `outOfOrder(false)`).
- **The role catalogue.** The port's `Permissions.APPLICATION_SERVICE` lacks
  `platform:application-service:resources:sync` (as it lacks `client-state:view`, `push:sync` and
  `meters:sync`); its anchor-only platform-roles sync would remove the grant from the role. Open there.
- **The stored payloads.** Authorization codes and refresh tokens now carry a `resource` member, and
  metadata clients' codes and families have a URL as `clientId`. A Java token endpoint that redeems
  or rotates one without knowing the member would mint a token without the resource binding, so
  until the Java port implements sections 3 and 4, **`/oauth/*` must be served by the Go platform**
  in a mixed deployment (or the Java port must refuse a payload with a `resource` member). This is
  reported, not built there.
- The resources table, its sync and the consent page are new Java work if the port resumes.

## 8. Permissions

| Permission | Held by | Gate |
|---|---|---|
| `platform:application-service:resources:sync` | `platform:application-service` | resources sync |
| `platform:auth:oauth-client:view` (existing) | as today | the operator's list of resources |

## 9. Configuration

| Variable | Default | Meaning |
|---|---|---|
| `FC_OAUTH_CLIENT_METADATA_DOCUMENTS` | `off` | Accept Client ID Metadata Documents (`on`/`off`) |
| `FC_OAUTH_CLIENT_METADATA_HOSTS` | empty | Hosts a document may come from; empty is any public host |
| `FC_OAUTH_CLIENT_METADATA_ALLOW_LOOPBACK` | `false` | Development only: fetch from a loopback host over `http` |

## 10. Security

1. A resource-bound token is good at one resource only: its `aud` is that resource and not the
   platform's audience, which every other verifier requires.
2. A resource-bound token never carries more than the roles of the resource's application grant,
   and never more than what was requested; for a person through a metadata client, never more than
   the consent page listed.
3. Only an application's own service account can declare its resources; a URI another application
   holds cannot be taken over by a sync.
4. The metadata fetch reaches public addresses only (checked on the resolved address), follows no
   redirect, reads at most 5 KiB within 5 seconds, sends no credential, and is bounded in
   concurrency, in retries and in cache size.
5. Nothing a document says is trusted beyond its own `redirect_uris`: the name is shown as a claim,
   the host of the URL is what the person is asked to recognise, logos and links are never fetched.
6. A loopback `redirect_uri` can be claimed by any program on the person's computer (MCP's localhost
   risk): the consent page warns, and the consent is never remembered.
7. A refusal before the `redirect_uri` is validated never redirects.

## 11. Decisions for the owner

Confirmed by the owner, 2026-12-04: every decision of this section as written.

1. **Resources are declared by the application and synced**, like meters; an operator can list them
   but not add one. (Alternative: an operator registers them in the console.)
2. **A resource belongs to one application**, first come: a second application's sync of the same
   URI is `409 RESOURCE_TAKEN`, which an operator resolves.
3. **Unknown resources are refused** (`invalid_target`), not ignored. MCP clients always send
   `resource`, so an application whose resource is not synced fails loudly instead of receiving a
   platform-wide token.
4. **The platform's own issuer as `resource`** means the platform: the request gets today's token.
5. **A resource token is narrowed to the resource's application's roles** (and their permissions),
   for every grant, service accounts included.
6. **An empty grant is refused** rather than issued as a token with no permissions.
7. **Registered clients need `apiAccess`** to obtain a resource token in a person's name; a
   registered client without it asking for a resource is `invalid_target`.
8. **CIMD is off by default**, switched by an environment variable (not a console setting), with an
   optional host allowlist; turning it off also stops the refresh tokens already issued to metadata
   clients.
9. **No dynamic client registration** (section 4.1).
10. **The framework's transition**: the MCP endpoint accepts only its own audience as soon as the
    framework adopts this (recommended), or accepts the issuer as well for one release behind a
    setting.
11. **Metadata clients are public only** (`none`); `private_key_jwt` is not built.
12. **The consent is not remembered** and is asked on every authorization of a metadata client.
13. **The metadata cache is per process and in memory** (no table): each replica fetches a document
    once per cache period.
14. **Cache bounds**: 5 minutes to 24 hours, 10 minutes by default, 5,000 entries; 30 seconds before a
    failed URL is fetched again; 8 fetches at once.
15. **Loopback `redirect_uris` match any port** for metadata clients (RFC 8252); registered clients
    keep their exact rules.
16. **`iss` on `/portal/authorize`'s responses too.**
17. **A metadata client must not present a secret**, and a document that declares only secret-based
    methods is refused (`invalid_client`).
18. **In a mixed deployment `/oauth/*` is served by Go** until the Java port implements resources
    (section 7).

## Build status

Built on branch `platform/mcp-auth` (2026-12-04):

- Section 5: `/.well-known/oauth-authorization-server`, `iss` on every authorization response of
  `/oauth/authorize`, `/oauth/consent`, the SSO bridge and `/portal/authorize`.
- Section 2: `oauth_resources` (170), the permission (171), the sync and the operator's list, the
  event `platform:admin:oauth-resource:synced`.
- Section 3: the `resource` parameter on every grant, the bound code and refresh family, the
  narrowed token, the sign-in and SSO round trip (172).
- Section 4: `internal/platform/auth/clientmetadata`, the metadata client, the consent page, the
  switch and its two settings.

Not built: dynamic client registration (decision 9); `private_key_jwt` for metadata clients
(decision 11); the regenerated TypeScript and Laravel SDK clients for the two new routes
(`make sdk-generate`); a `resources` category in `pkg/fcsdk/sync`; the Java port's sections 2 to 5.
