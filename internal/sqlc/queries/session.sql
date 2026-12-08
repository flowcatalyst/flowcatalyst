-- Browser sessions (iam_sessions, migration 175). handle_hash is the SHA-256 of
-- the cookie's opaque handle; the handle itself is never stored.

-- name: SessionInsert :exec
INSERT INTO iam_sessions (handle_hash, principal_id, created_at, expires_at, host_cookie)
VALUES ($1, $2, $3, $4, $5);

-- name: SessionFindLive :one
SELECT handle_hash, principal_id, created_at, expires_at, host_cookie
FROM iam_sessions
WHERE handle_hash = $1 AND expires_at > $2;

-- name: SessionDelete :execrows
DELETE FROM iam_sessions WHERE handle_hash = $1;

-- name: SessionDeleteByPrincipal :execrows
DELETE FROM iam_sessions WHERE principal_id = $1;

-- name: SessionDeleteExpired :execrows
DELETE FROM iam_sessions WHERE expires_at <= $1;
