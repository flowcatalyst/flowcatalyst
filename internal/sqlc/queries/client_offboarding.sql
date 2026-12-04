-- Client lifecycle, offboarding (docs/client-lifecycle-spec.md sections 5 to 7).

-- name: ClientOffboardingUpsert :exec
INSERT INTO tnt_client_offboardings (
    id, client_id, application_id, status, offboard_date, announced_at, announced_by,
    cancelled_at, cancelled_by, claimed_at, reported_at, purge_started_at, key_destroyed_at,
    purged_at, no_copy_after, entitlement_removed_at, created_at, updated_at
) VALUES (
    @id, @client_id, @application_id, @status, @offboard_date, @announced_at, @announced_by,
    @cancelled_at, @cancelled_by, @claimed_at, @reported_at, @purge_started_at, @key_destroyed_at,
    @purged_at, @no_copy_after, @entitlement_removed_at, @created_at, @updated_at
)
ON CONFLICT (id) DO UPDATE SET
    status = EXCLUDED.status,
    cancelled_at = EXCLUDED.cancelled_at,
    cancelled_by = EXCLUDED.cancelled_by,
    claimed_at = EXCLUDED.claimed_at,
    reported_at = EXCLUDED.reported_at,
    purge_started_at = EXCLUDED.purge_started_at,
    key_destroyed_at = EXCLUDED.key_destroyed_at,
    purged_at = EXCLUDED.purged_at,
    no_copy_after = EXCLUDED.no_copy_after,
    entitlement_removed_at = EXCLUDED.entitlement_removed_at,
    updated_at = EXCLUDED.updated_at;

-- name: ClientOffboardingFindForUpdate :many
-- One offboarding, its row locked for the transaction (cancel, claim, report).
SELECT * FROM tnt_client_offboardings WHERE id = @id FOR UPDATE;

-- name: ClientOffboardingClientOf :many
-- The client of an offboarding, read without a lock (it never changes).
SELECT client_id FROM tnt_client_offboardings WHERE id = @id;

-- name: ClientOffboardingListByClient :many
-- Every offboarding of a client, newest first, with its application's code and name (absent when
-- the application no longer exists).
SELECT o.*, a.code AS application_code, a.name AS application_name
  FROM tnt_client_offboardings o
  LEFT JOIN app_applications a ON a.id = o.application_id
 WHERE o.client_id = @client_id
 ORDER BY o.announced_at DESC, o.id DESC;

-- name: ClientOffboardingOpenForPair :one
-- Whether the pair has an offboarding that is open or claimed.
SELECT EXISTS (
    SELECT 1 FROM tnt_client_offboardings
     WHERE client_id = @client_id AND application_id = @application_id AND status IN ('OPEN', 'CLAIMED')
)::boolean AS open;

-- name: ClientOffboardingOpenForClient :one
-- Whether the client has any offboarding that is open or claimed.
SELECT EXISTS (
    SELECT 1 FROM tnt_client_offboardings
     WHERE client_id = @client_id AND status IN ('OPEN', 'CLAIMED')
)::boolean AS open;

-- name: ClientOffboardingEnabledApplications :many
-- The applications enabled for the client, by id; read under the client's field-policy lock.
SELECT application_id FROM app_client_configs
 WHERE client_id = @client_id AND enabled
 ORDER BY application_id;

-- name: ClientOffboardingRemoveEntitlement :execrows
-- The report removes the pair's entitlement row (section 7). The caller holds the client's
-- field-policy lock and removes the application's override of the client's field policy with it.
DELETE FROM app_client_configs WHERE application_id = @application_id AND client_id = @client_id;

-- name: ClientOffboardingRemovePlatformConfigs :execrows
-- The report removes the application's per-client platform-config values and secrets (section 7).
-- A secret held as a reference (aws-ps://, aws-sm://) loses its reference here; the target is the
-- operator's.
DELETE FROM app_platform_configs
 WHERE client_id = @client_id
   AND application_code = (SELECT a.code FROM app_applications a WHERE a.id = @application_id::varchar);
