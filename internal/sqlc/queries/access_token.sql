-- Opaque platform bearer access tokens (iam_access_tokens, migration 189).
-- token_hash is the SHA-256 of the raw fc_at_... token; the raw token is never stored.

-- name: AccessTokenInsert :exec
INSERT INTO iam_access_tokens (token_hash, principal_id, oauth_client_id, token_family, scope_mask, created_at, expires_at)
VALUES ($1, $2, $3, $4, $5, $6, $7);

-- name: AccessTokenFindLive :one
SELECT token_hash, principal_id, oauth_client_id, token_family, scope_mask, created_at, expires_at
FROM iam_access_tokens
WHERE token_hash = $1 AND expires_at > $2;

-- name: AccessTokenDelete :execrows
DELETE FROM iam_access_tokens WHERE token_hash = $1;

-- name: AccessTokenDeleteByFamily :execrows
DELETE FROM iam_access_tokens WHERE token_family = $1;

-- name: AccessTokenDeleteByPrincipal :execrows
DELETE FROM iam_access_tokens WHERE principal_id = $1;

-- name: AccessTokenDeleteExpired :execrows
DELETE FROM iam_access_tokens WHERE expires_at <= $1;
