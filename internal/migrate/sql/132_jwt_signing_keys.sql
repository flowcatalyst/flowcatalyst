-- +goose Up
-- The JWT signing keyring (internal/platform/auth/signingkeys,
-- docs/jwt-signing-keys.md): every key the platform signs or verifies its
-- tokens with, per algorithm, and where each stands in its rotation.
--
--   PENDING  generated, published in the JWKS and accepted, not yet signing:
--            relying parties and the other replicas learn it first.
--   ACTIVE   signs new tokens. At most one per algorithm.
--   RETIRED  no longer signs; still published and accepted until every token
--            it signed has expired.
--   EXPIRED  done: not published, not accepted, private key erased. The row
--            stays so the kid is never reused and a configured key that was
--            rotated away is never imported again.
--
-- private_key_ref is the private key sealed with FLOWCATALYST_APP_KEY
-- (encryption.EncryptBound, bound to the kid), so `fc-server reencrypt` moves it
-- with every other secret. public_key is the PKIX PEM (NULL for HS256).
--
-- No foreign keys (docs/foreign-keys.md). Cost: a new, small table, empty when
-- created; the first API process fills it.
SET LOCAL lock_timeout = '5s';

CREATE TABLE IF NOT EXISTS jwt_signing_keys (
    kid             VARCHAR(64)  PRIMARY KEY,
    alg             VARCHAR(16)  NOT NULL CHECK (alg IN ('RS256', 'EdDSA', 'ML-DSA-65', 'HS256')),
    status          VARCHAR(16)  NOT NULL CHECK (status IN ('PENDING', 'ACTIVE', 'RETIRED', 'EXPIRED')),
    source          VARCHAR(16)  NOT NULL CHECK (source IN ('GENERATED', 'IMPORTED')),
    public_key      TEXT,
    private_key_ref TEXT,
    created_at      TIMESTAMPTZ  NOT NULL,
    activated_at    TIMESTAMPTZ,
    retired_at      TIMESTAMPTZ,
    expired_at      TIMESTAMPTZ,
    CHECK (status = 'EXPIRED' OR private_key_ref IS NOT NULL),
    CHECK (alg = 'HS256' OR public_key IS NOT NULL)
);

CREATE UNIQUE INDEX IF NOT EXISTS jwt_signing_keys_one_active
    ON jwt_signing_keys (alg) WHERE status = 'ACTIVE';

-- +goose Down
DROP TABLE IF EXISTS jwt_signing_keys;
