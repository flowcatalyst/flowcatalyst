-- JWT signing keyring (migration 132, internal/platform/auth/signingkeys).

-- name: JWTSigningKeysLive :many
SELECT * FROM jwt_signing_keys
WHERE status IN ('PENDING', 'ACTIVE', 'RETIRED')
ORDER BY alg, created_at;

-- name: JWTSigningKeysAll :many
SELECT * FROM jwt_signing_keys ORDER BY alg, created_at;

-- name: JWTSigningKeyExists :one
SELECT EXISTS (SELECT 1 FROM jwt_signing_keys WHERE kid = $1);

-- name: JWTSigningKeyInsert :exec
INSERT INTO jwt_signing_keys (kid, alg, status, source, public_key, private_key_ref, created_at, activated_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8);

-- name: JWTSigningKeyActivate :exec
UPDATE jwt_signing_keys SET status = 'ACTIVE', activated_at = $2 WHERE kid = $1 AND status = 'PENDING';

-- name: JWTSigningKeyRetire :exec
UPDATE jwt_signing_keys SET status = 'RETIRED', retired_at = $2 WHERE kid = $1 AND status = 'ACTIVE';

-- name: JWTSigningKeyExpire :exec
UPDATE jwt_signing_keys
SET status = 'EXPIRED', expired_at = $2, private_key_ref = NULL
WHERE kid = $1 AND status IN ('PENDING', 'RETIRED');
