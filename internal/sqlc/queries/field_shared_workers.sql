-- Per-application shared field worker opt-in (migration 192).

-- name: FieldSharedWorkerAppGet :one
SELECT client_id, application_id, decision_ref, reason, enabled_by, enabled_at
FROM field_shared_worker_apps
WHERE client_id = $1 AND application_id = $2;

-- name: FieldSharedWorkerAppListByClient :many
SELECT client_id, application_id, decision_ref, reason, enabled_by, enabled_at
FROM field_shared_worker_apps
WHERE client_id = $1
ORDER BY application_id;

-- name: FieldSharedWorkerAppUpsert :exec
INSERT INTO field_shared_worker_apps (client_id, application_id, decision_ref, reason, enabled_by, enabled_at)
VALUES (@client_id, @application_id, @decision_ref, @reason, @enabled_by, @enabled_at)
ON CONFLICT (client_id, application_id) DO UPDATE SET
    decision_ref = EXCLUDED.decision_ref,
    reason       = EXCLUDED.reason,
    enabled_by   = EXCLUDED.enabled_by,
    enabled_at   = EXCLUDED.enabled_at;

-- name: FieldSharedWorkerAppDelete :execrows
DELETE FROM field_shared_worker_apps
WHERE client_id = $1 AND application_id = $2;

-- name: FieldSharedWorkerAppDeleteByApplication :exec
DELETE FROM field_shared_worker_apps
WHERE application_id = $1;

-- name: FieldSharedWorkerAppDeleteForApplicationAndClient :exec
DELETE FROM field_shared_worker_apps
WHERE application_id = $1 AND client_id = $2;

-- name: FieldSharedWorkersOfClient :many
-- Every shared worker of a client (for lock_order.go rule 2 before revoking sessions).
SELECT id FROM field_identities
WHERE client_id = $1 AND is_shared = TRUE
ORDER BY id;

-- name: FieldSessionEndSharedForApp :execrows
-- Ends live sessions of shared workers of client_id in application_id.
UPDATE field_sessions
SET revoked_at = @at, revoked_reason = @reason
WHERE revoked_at IS NULL
  AND application_id = @application_id
  AND identity_id IN (
      SELECT fi.id FROM field_identities fi
      WHERE fi.client_id = @client_id AND fi.is_shared = TRUE
  );
