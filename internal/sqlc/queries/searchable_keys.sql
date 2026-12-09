-- The declared searchable keys (msg_searchable_keys, migration 180): the keys
-- of an application the stream projectors index into msg_event_keys and
-- msg_dispatch_job_keys. A write goes through the searchkey repository's
-- Persist / Delete, which also sends the fc_searchable_keys_changed
-- notification in the same transaction.

-- name: SearchableKeyListAll :many
SELECT application_code, key, created_at, created_by, source
FROM msg_searchable_keys
ORDER BY application_code, key;

-- name: SearchableKeyFind :one
SELECT application_code, key, created_at, created_by, source
FROM msg_searchable_keys
WHERE application_code = $1 AND key = $2;

-- name: SearchableKeyCountByApplication :one
SELECT count(*)::bigint
FROM msg_searchable_keys
WHERE application_code = $1;

-- name: SearchableKeyInsert :exec
INSERT INTO msg_searchable_keys (application_code, key, created_at, created_by, source)
VALUES ($1, $2, $3, $4, $5)
ON CONFLICT (application_code, key) DO NOTHING;

-- name: SearchableKeyDelete :exec
DELETE FROM msg_searchable_keys
WHERE application_code = $1 AND key = $2;

-- name: SearchableKeyListByApplication :many
SELECT application_code, key, created_at, created_by, source
FROM msg_searchable_keys
WHERE application_code = $1
ORDER BY key;
