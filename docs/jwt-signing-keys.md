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
| `ML-DSA-65` (FIPS 204, RFC 9802) | ID tokens of clients that choose it | yes, `kty=AKP` |
| `HS256` (256-bit HMAC) | nothing new: it only verifies session cookies issued before the opaque-handle release | never: only the platform verifies them |

An OAuth client picks its ID-token algorithm with `id_token_signed_response_alg`
(the console's OAuth client form, or the API). The keyring always holds a key of
every algorithm, so a client can switch without any operator step; discovery lists
all three published algorithms.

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
parties' cached JWKS are therefore unaffected. It generates the Ed25519, ML-DSA-65 and
HS256 keys, adopting a configured ML-DSA key if there is one. The configured RSA key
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
| `FC_JWT_ACCESS_TOKEN_ALG` | `RS256` | `EdDSA` mints access tokens with Ed25519. The platform verifies both. Switch only once every SDK that verifies your access tokens supports EdDSA: today Go (jwx), TypeScript (jose) and Laravel (ext-sodium) do; the Rust and Java SDKs do not. Field tokens and client assertions stay RS256. |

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

**An algorithm broken outright** (RSA factored, for instance): run `rotate --immediate`
and `expire` for every RS256 kid. Then move access tokens to EdDSA
(`FC_JWT_ACCESS_TOKEN_ALG`) and every OAuth client to EdDSA or ML-DSA-65. RS256 client
assertions to external identity providers (Entra requires RS256) cannot move.

After an immediate rotation, a relying party whose cached JWKS predates the new key
fails to verify new ID tokens until it fetches the JWKS again. Most libraries refetch
when they see an unknown `kid`.
