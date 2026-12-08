# JWT signing keys

The platform signs its tokens with keys it keeps in Postgres (`jwt_signing_keys`,
migration 132) and rotates on its own. Code: `internal/platform/auth/signingkeys`
(the keyring and rotator), `internal/platform/auth/jwtkeys` (algorithms and key
handling), `internal/server/wire_signing_keys.go` (wiring).

## Algorithms

| Algorithm | Signs | Published in the JWKS |
|---|---|---|
| `RS256` (RSA, 3072-bit when generated) | access tokens, field tokens, client assertions, ID tokens by default | yes, `kty=RSA` |
| `EdDSA` (Ed25519) | ID tokens of clients that choose it; access tokens with `FC_JWT_ACCESS_TOKEN_ALG=EdDSA` | yes, `kty=OKP` |
| `ML-DSA-65` (FIPS 204, RFC 9964) | ID tokens of clients that choose it (`id_token_signed_response_alg`); access tokens of clients that choose it (`access_token_signed_response_alg`), or of every client that has not chosen with `FC_JWT_ACCESS_TOKEN_ALG=ML-DSA-65` | yes, `kty=AKP` |
| `HS256` (256-bit HMAC) | nothing new: it only verifies session cookies issued before the opaque-handle release | never: only the platform verifies them |

Which SDKs verify which algorithm is in `docs/wire-contract.md` (signing algorithms). In short, for an
OAuth client whose access or ID tokens an application verifies with an SDK: Go verifies RS256, EdDSA
and ML-DSA-65; TypeScript the same on Node.js >= 24.7.0 with jose >= 6.1.0 (ML-DSA-65 is refused
below that); Laravel RS256 and EdDSA, and ML-DSA-65 only on a PHP whose OpenSSL can (PHP 8.4+ tested);
Rust RS256 and ML-DSA-65 (not EdDSA); Java and Python have no platform-token verifier. A client whose
tokens a Laravel application on an older PHP must verify has to stay on RS256 or EdDSA.

An OAuth client picks its ID-token algorithm with `id_token_signed_response_alg`
(the console's OAuth client form, or the API). The keyring holds a key of every
algorithm the deployment has enabled, so a client can switch without any operator
step; discovery lists the published algorithms that are enabled. `ML-DSA-65` is
enabled only with `FC_JWT_MLDSA_ENABLED=true` (default off): off, the keyring holds
the other three algorithms and the console and API refuse `ML-DSA-65` as a client
setting (`SIGNING_ALG_NOT_ENABLED`).

An OAuth client picks its access-token algorithm with `access_token_signed_response_alg`
(the same form and API): `RS256` or `ML-DSA-65`, or unset to follow the platform
default (`FC_JWT_ACCESS_TOKEN_ALG`). EdDSA is not offered per client. Every access token
minted for a request bound to that client (authorization code and its refresh, whichever
`token_use`; `client_credentials` of the client's service account) is signed with it.
A client set to `ML-DSA-65` on a server with no ML-DSA signing key gets `server_error`
from `/oauth/token`, never an RS256 token. Tokens minted with no client in hand (the
dashboard client switch, `/auth/refresh`, a developer credential, the service-account
admin token mint) use the platform default; field tokens, client assertions and session
cookies are unaffected. An ML-DSA-65 access token is about 5 KB; the platform accepts it
as an API bearer beside RS256 (and EdDSA), and discovery lists the algorithms it can sign
in `access_token_signing_alg_values_supported`. Choose `ML-DSA-65` only when every service
that verifies the client's access tokens can verify it (see the SDK summary above and
`docs/wire-contract.md`).

Session cookies are opaque handles (32 random bytes, base64url, 43 characters)
backed by an `iam_sessions` row keyed by the handle's SHA-256; they are not signed,
so no key signs them. Session JWTs (HS256, and RS256 before the keyring) minted by
the previous release keep verifying until they expire, at most one session TTL
(`OIDC_SESSION_TTL`). The HS256 key can be retired one session TTL after every
replica runs the handle release; retiring it earlier only signs out the sessions
of the previous release. 2FA pending/enrol tokens (HS256 too) are signed with a
secret derived from
`FLOWCATALYST_APP_KEY`, never a keyring key, and a session verifier refuses them.

Verifiers pick keys by the token's `alg` and `kid` from the algorithms they accept.
An HMAC key is never offered for an asymmetric algorithm or the reverse, so a token
cannot switch algorithm to get past verification.

## Lifecycle

Each algorithm's keys move through four states:

| State | Signs | Verifies, published | Ends when |
|---|---|---|---|
| `PENDING` | no | yes | it has been published for the lead time: a day for RS256, EdDSA and ML-DSA-65 (so relying parties' cached JWKS pick it up), 5 minutes for HS256 (every replica reloads within 30 s) |
| `ACTIVE` | yes | yes | its successor becomes ACTIVE |
| `RETIRED` | no | yes | the retire grace passes: the longest token lifetime (session, access, field, ID) plus an hour |
| `EXPIRED` | no | no | never: the row stays, the private key is erased |

An ACTIVE key gets a PENDING successor after 90 days (HS256: 30 days).

Only API processes (`FC_PLATFORM_ENABLED=true`) rotate. Each rotation step runs once
a minute in one transaction holding `pg_try_advisory_xact_lock(0x66634a4b, 0)`, so
replicas never rotate at the same time, and a replica that cannot get the lock skips
that minute. Every process (a standalone push gateway included) reloads the keyring
every 30 seconds. Every change is written to the audit log (entity type
`JwtSigningKey`: `KeyGenerated`, `KeyImported`, `KeyActivated`, `KeyRetired`,
`KeyExpired`).

## Upgrading a deployment

The first API process to start with the keyring adopts the configured RSA key
(`FLOWCATALYST_JWT_PRIVATE_KEY` / `FC_JWT_SIGNING_KEY_PEM` / `FC_JWT_SIGNING_KEY_PATH`)
as the ACTIVE RS256 key, under the `kid` it always had. Outstanding tokens and relying
parties' cached JWKS are therefore unaffected. It generates the Ed25519 and HS256 keys,
and with `FC_JWT_MLDSA_ENABLED=true` the ML-DSA-65 key too, adopting a configured ML-DSA
key if there is one. The configured RSA key
is rotated away 90 days later. After that the key in configuration is no longer used,
and an expired key is never adopted again. Remove it from configuration once it has
expired (`fc-server signing-keys list`).

`FLOWCATALYST_JWT_PREVIOUS_PUBLIC_KEY` is not used with the keyring.

Requirements: `FLOWCATALYST_APP_KEY` on every process that signs or verifies (the
private keys are sealed with it, bound to their kid). `fc-server reencrypt` moves them
to a new app key with every other secret (docs/key-rotation.md).

## Settings

| Variable | Default | Meaning |
|---|---|---|
| `FC_JWT_KEY_STORE` | `database` when `FLOWCATALYST_APP_KEY` is set, else `config` | `database`: the keyring. `config`: the keys in configuration, never rotated. |
| `FC_JWT_MLDSA_ENABLED` | `false` | Turns ML-DSA-65 on for the deployment: the keyring keeps an ML-DSA-65 key, it is published and advertised, and OAuth clients may select it. Off, none of that holds; see "Settings (ML-DSA-65)" below. Set it the same on every process. `FC_JWT_ACCESS_TOKEN_ALG=ML-DSA-65` needs it. |
| `FC_JWT_ACCESS_TOKEN_ALG` | `RS256` | The platform default for access tokens: `RS256`, `EdDSA` or `ML-DSA-65`. It signs the access tokens of every OAuth client that has not chosen an algorithm, and every token minted with no client in hand. A client's own `access_token_signed_response_alg` overrides it. The platform verifies all three that are enabled. `ML-DSA-65` needs `FC_JWT_MLDSA_ENABLED=true`. Any other value stops startup; so does a value that no configured key can sign when the keys come from configuration. Field tokens and client assertions stay RS256. See "Moving to post-quantum access tokens" below. |

## Settings (ML-DSA-65)

ML-DSA-65 is off unless a deployment turns it on, so a deployment that does not set
`FC_JWT_MLDSA_ENABLED` behaves as if the algorithm did not exist. With it off:

- No ML-DSA-65 key is generated, imported from configuration, promoted, retired or
  expired. The keyring does not load ML-DSA-65 rows, so a row already in
  `jwt_signing_keys` is left as it is: it does not sign, does not verify, and is not
  published. Setting the switch to `true` again loads that row unchanged.
- The JWKS has no `kty=AKP` key, and discovery omits `ML-DSA-65` from
  `id_token_signing_alg_values_supported` and `access_token_signing_alg_values_supported`.
- An ML-DSA-65 token is not accepted as an API bearer.
- Creating or updating an OAuth client with `ML-DSA-65` in `id_token_signed_response_alg`
  or `access_token_signed_response_alg` fails with `SIGNING_ALG_NOT_ENABLED`, also when
  the client already holds that value and the same value is sent again. The console
  form does not offer the option, except that a client already set to it shows it as
  "not enabled on this platform". A token request for a client still stored as
  `ML-DSA-65` fails with `server_error`, never an RS256 token.
- `fc-server signing-keys rotate --alg ML-DSA-65` refuses; `signing-keys list` still
  shows the rows.
- With `FC_JWT_KEY_STORE=config`, a configured ML-DSA key (and its previous public key)
  is not loaded, and startup logs one warning.
- `FC_JWT_ACCESS_TOKEN_ALG=ML-DSA-65` stops startup with
  `FC_JWT_ACCESS_TOKEN_ALG=ML-DSA-65 needs FC_JWT_MLDSA_ENABLED=true`.

## Moving to post-quantum access tokens

The default stays `RS256`. Clients opt in one at a time; the platform default moves only
if RSA itself becomes a problem.

1. **Enable ML-DSA-65 on the deployment.** Set `FC_JWT_MLDSA_ENABLED=true` on every
   process and restart. The first API process generates the ML-DSA-65 key (or adopts the
   configured one); a first key signs at once, as no token can be in flight. Until this step, no ML-DSA-65 key exists or is
   published or advertised, and the client settings below are refused.
2. **Per client.** Set a client's `access_token_signed_response_alg` (and
   `id_token_signed_response_alg`) to `ML-DSA-65` once every service that verifies that
   client's tokens can verify ML-DSA-65. The platform itself can once step 1 is done. A client that
   has not chosen keeps getting RS256.
3. **Only for a problem with RSA.** `FC_JWT_ACCESS_TOKEN_ALG=ML-DSA-65` makes ML-DSA-65
   the default for every client that has not chosen, and for tokens minted with no client
   in hand (the dashboard client switch, `/auth/refresh`, developer credentials, the
   service-account admin token mint). A verifier that cannot verify ML-DSA-65 then
   refuses those tokens, so this is an emergency switch, not a rollout step. A client set
   to `RS256` by name keeps RS256 even then: clear the setting to move it.

`EdDSA` as the default is not a step towards post-quantum: Ed25519 is as exposed to a
quantum computer as RSA, and the NSA's December 2026 advisory lists EdDSA and 256-bit
curves among the algorithms to move off. Use it only if a relying party cannot verify
RS256 or ML-DSA-65.

A configured algorithm is never replaced by another: with no signing key for it, token
requests fail with `server_error` instead of falling back to RS256.

### Size

An ML-DSA-65 signature is 4.4 KB in a token, whatever the token holds, so every token is
about 4 KB larger than its RS256 form:

| Access token for | RS256 | ML-DSA-65 |
|---|---|---|
| 1 role, 1 client, 1 application | 1.1 KB | 5.2 KB |
| 5 roles, 3 clients, 2 applications | 1.4 KB | 5.5 KB |
| 40 roles, 20 clients, 10 applications | 4.2 KB | 8.3 KB |
| 150 roles, 60 clients, 20 applications | 12.3 KB | 16.4 KB |

Before a client moves, check what its tokens pass through:

| Where | Limit |
|---|---|
| AWS Application Load Balancer | 16 K for one header, 64 K for all request headers; fixed. Over it: `413` |
| The platform, and Go services | 1 MiB of request headers (`net/http` default) |
| Node services | 16 KB for all request headers together (`--max-http-header-size`) |
| Java framework services | 32 KiB for all request headers together (Vert.x's own default is 8 KiB) |
| nginx, Apache in front of a relying party | commonly 8 KB for one header line by default |
| A browser cookie | 4096 bytes: a session kept in a cookie cannot hold such a token |

So an ML-DSA-65 client's tokens fit the platform's own path until a principal holds about
190 roles and clients together. A relying party that keeps the tokens in a cookie must
move to a server-side session first.

## Manual and emergency rotation

```
fc-server signing-keys list
fc-server signing-keys rotate --alg RS256              # successor signs after the lead
fc-server signing-keys rotate --alg RS256 --immediate  # successor signs now; old key RETIRED
fc-server signing-keys expire <kid>                    # PENDING or RETIRED key: stop verifying now
```

A **compromised key**: run `rotate --alg <alg> --immediate`, then `expire <old kid>`.
Every token the old key signed stops verifying within 30 seconds (a session
cookie is a handle, not a signed token, and is unaffected).

**An algorithm broken outright** (RSA factored, for instance): set
`FC_JWT_ACCESS_TOKEN_ALG=ML-DSA-65` and restart, so every access token without a client
setting is ML-DSA-65 at once. Set every OAuth client's `id_token_signed_response_alg` to
`ML-DSA-65`, and clear any client's explicit `access_token_signed_response_alg=RS256`.
Then run `rotate --immediate` and `expire` for every RS256 kid. ML-DSA-65 is the only
algorithm here that a quantum computer does not break. What cannot move: field tokens,
and RS256 client assertions to external identity providers (Entra requires RS256).

After an immediate rotation, a relying party whose cached JWKS predates the new key
fails to verify new ID tokens until it fetches the JWKS again. Most libraries refetch
when they see an unknown `kid`.
