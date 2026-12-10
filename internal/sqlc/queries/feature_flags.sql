-- name: FeatureFlagFindByID :one
SELECT id, application_id, key, value_type, allowed_values, code_default, description,
       lifecycle, governance, expose_to_client, review_after, in_code, killed,
       default_override, rules, salt, version, created_at, updated_at
FROM ffg_flags
WHERE id = $1;

-- name: FeatureFlagFindByAppAndKey :one
SELECT id, application_id, key, value_type, allowed_values, code_default, description,
       lifecycle, governance, expose_to_client, review_after, in_code, killed,
       default_override, rules, salt, version, created_at, updated_at
FROM ffg_flags
WHERE application_id = $1 AND key = $2;

-- name: FeatureFlagListAll :many
SELECT id, application_id, key, value_type, allowed_values, code_default, description,
       lifecycle, governance, expose_to_client, review_after, in_code, killed,
       default_override, rules, salt, version, created_at, updated_at
FROM ffg_flags
ORDER BY application_id ASC, key ASC;

-- name: FeatureFlagListByApp :many
SELECT id, application_id, key, value_type, allowed_values, code_default, description,
       lifecycle, governance, expose_to_client, review_after, in_code, killed,
       default_override, rules, salt, version, created_at, updated_at
FROM ffg_flags
WHERE application_id = $1
ORDER BY key ASC;

-- name: FeatureFlagListByApps :many
SELECT id, application_id, key, value_type, allowed_values, code_default, description,
       lifecycle, governance, expose_to_client, review_after, in_code, killed,
       default_override, rules, salt, version, created_at, updated_at
FROM ffg_flags
WHERE application_id = ANY(@application_ids::text[])
ORDER BY application_id ASC, key ASC;

-- name: FeatureFlagUpsert :exec
INSERT INTO ffg_flags (
    id, application_id, key, value_type, allowed_values, code_default, description,
    lifecycle, governance, expose_to_client, review_after, in_code, killed,
    default_override, rules, salt, version, created_at, updated_at
) VALUES (
    $1, $2, $3, $4, $5, $6, $7,
    $8, $9, $10, $11, $12, $13,
    $14, $15, $16, $17, $18, $19
)
ON CONFLICT (id) DO UPDATE SET
    value_type       = EXCLUDED.value_type,
    allowed_values   = EXCLUDED.allowed_values,
    code_default     = EXCLUDED.code_default,
    description      = EXCLUDED.description,
    lifecycle        = EXCLUDED.lifecycle,
    governance       = EXCLUDED.governance,
    expose_to_client = EXCLUDED.expose_to_client,
    review_after     = EXCLUDED.review_after,
    in_code          = EXCLUDED.in_code,
    killed           = EXCLUDED.killed,
    default_override = EXCLUDED.default_override,
    rules            = EXCLUDED.rules,
    salt             = EXCLUDED.salt,
    version          = EXCLUDED.version,
    updated_at       = EXCLUDED.updated_at;

-- name: FeatureFlagSyncUpsert :execrows
INSERT INTO ffg_flags (
    id, application_id, key, value_type, allowed_values, code_default, description,
    lifecycle, governance, expose_to_client, review_after, in_code, killed,
    default_override, rules, salt, version, created_at, updated_at
) VALUES (
    $1, $2, $3, $4, $5, $6, $7,
    $8, $9, $10, $11, $12, $13,
    $14, $15, $16, $17, $18, $19
)
ON CONFLICT (application_id, key) DO UPDATE SET
    allowed_values   = EXCLUDED.allowed_values,
    code_default     = EXCLUDED.code_default,
    description      = EXCLUDED.description,
    lifecycle        = EXCLUDED.lifecycle,
    governance       = EXCLUDED.governance,
    expose_to_client = EXCLUDED.expose_to_client,
    review_after     = EXCLUDED.review_after,
    in_code          = EXCLUDED.in_code,
    version          = ffg_flags.version + 1,
    updated_at       = EXCLUDED.updated_at
WHERE ffg_flags.value_type = EXCLUDED.value_type;

-- name: FeatureFlagUpdateRuntime :execrows
UPDATE ffg_flags
SET killed           = $2,
    default_override = $3,
    rules            = $4,
    salt             = $5,
    version          = $6,
    updated_at       = $7
WHERE id = $1 AND version = $8;

-- name: FeatureFlagDelete :exec
DELETE FROM ffg_flags
WHERE id = $1;

-- name: FeatureFlagOverrideFindByID :one
SELECT id, flag_id, application_id, client_id, value, sub_rules, locked, version, created_at, updated_at
FROM ffg_client_overrides
WHERE id = $1;

-- name: FeatureFlagOverrideFindByFlagAndClient :one
SELECT id, flag_id, application_id, client_id, value, sub_rules, locked, version, created_at, updated_at
FROM ffg_client_overrides
WHERE flag_id = $1 AND client_id = $2;

-- name: FeatureFlagOverrideListByFlag :many
SELECT id, flag_id, application_id, client_id, value, sub_rules, locked, version, created_at, updated_at
FROM ffg_client_overrides
WHERE flag_id = $1
ORDER BY client_id ASC;

-- name: FeatureFlagOverrideListByFlagWithClient :many
SELECT o.id, o.flag_id, o.application_id, o.client_id, o.value, o.sub_rules, o.locked,
       o.version, o.created_at, o.updated_at,
       COALESCE(c.identifier, '')::text AS client_identifier,
       COALESCE(c.name, '')::text AS client_name
FROM ffg_client_overrides o
LEFT JOIN tnt_clients c ON c.id = o.client_id
WHERE o.flag_id = $1
ORDER BY o.client_id ASC;

-- name: FeatureFlagOverrideListEnabledByFlag :many
SELECT o.id, o.flag_id, o.application_id, o.client_id, o.value, o.sub_rules, o.locked,
       o.version, o.created_at, o.updated_at,
       c.identifier AS client_identifier,
       c.name AS client_name
FROM ffg_client_overrides o
JOIN app_client_configs ac
  ON ac.application_id = o.application_id
 AND ac.client_id = o.client_id
 AND ac.enabled = TRUE
JOIN tnt_clients c
  ON c.id = o.client_id
 AND c.status = 'ACTIVE'
WHERE o.flag_id = $1
ORDER BY o.client_id ASC;

-- name: FeatureFlagOverrideCountsAll :many
SELECT flag_id, COUNT(*)::bigint AS override_count
FROM ffg_client_overrides
GROUP BY flag_id;

-- name: FeatureFlagOverrideCountsByApp :many
SELECT flag_id, COUNT(*)::bigint AS override_count
FROM ffg_client_overrides
WHERE application_id = $1
GROUP BY flag_id;

-- name: FeatureFlagOverrideListByApp :many
SELECT id, flag_id, application_id, client_id, value, sub_rules, locked, version, created_at, updated_at
FROM ffg_client_overrides
WHERE application_id = $1
ORDER BY flag_id ASC, client_id ASC;

-- name: FeatureFlagOverrideListByClient :many
SELECT id, flag_id, application_id, client_id, value, sub_rules, locked, version, created_at, updated_at
FROM ffg_client_overrides
WHERE client_id = $1
ORDER BY application_id ASC, flag_id ASC;

-- name: FeatureFlagOverrideListEnabledForAppSnapshot :many
SELECT o.id, o.flag_id, o.application_id, o.client_id, o.value, o.sub_rules, o.locked,
       o.version, o.created_at, o.updated_at, c.identifier AS client_identifier
FROM ffg_client_overrides o
JOIN app_client_configs ac
  ON ac.application_id = o.application_id
 AND ac.client_id = o.client_id
 AND ac.enabled = TRUE
JOIN tnt_clients c
  ON c.id = o.client_id
 AND c.status = 'ACTIVE'
WHERE o.application_id = $1
ORDER BY o.flag_id ASC, o.client_id ASC;

-- name: FeatureFlagOverrideUpsert :exec
INSERT INTO ffg_client_overrides (
    id, flag_id, application_id, client_id, value, sub_rules, locked, version, created_at, updated_at
) VALUES (
    $1, $2, $3, $4, $5, $6, $7, $8, $9, $10
)
ON CONFLICT (flag_id, client_id) DO UPDATE SET
    value      = EXCLUDED.value,
    sub_rules  = EXCLUDED.sub_rules,
    locked     = EXCLUDED.locked,
    version    = EXCLUDED.version,
    updated_at = EXCLUDED.updated_at;

-- name: FeatureFlagOverrideUpdateOptimistic :execrows
UPDATE ffg_client_overrides
SET value      = $2,
    sub_rules  = $3,
    locked     = $4,
    version    = $5,
    updated_at = $6
WHERE id = $1 AND version = $7;

-- name: FeatureFlagOverrideUpsertUnlocked :execrows
INSERT INTO ffg_client_overrides (
    id, flag_id, application_id, client_id, value, sub_rules, locked, version, created_at, updated_at
) VALUES (
    $1, $2, $3, $4, $5, $6, FALSE, $7, $8, $9
)
ON CONFLICT (flag_id, client_id) DO UPDATE SET
    value      = EXCLUDED.value,
    sub_rules  = EXCLUDED.sub_rules,
    version    = ffg_client_overrides.version + 1,
    updated_at = EXCLUDED.updated_at
WHERE ffg_client_overrides.locked = FALSE;

-- name: FeatureFlagOverrideDelete :exec
DELETE FROM ffg_client_overrides
WHERE id = $1;

-- name: FeatureFlagOverrideDeleteUnlocked :execrows
DELETE FROM ffg_client_overrides
WHERE id = $1 AND locked = FALSE;

-- name: FeatureFlagOverrideDeleteByFlag :exec
DELETE FROM ffg_client_overrides
WHERE flag_id = $1;

-- name: FeatureFlagClientStatusGet :one
SELECT status
FROM tnt_clients
WHERE id = $1;

-- name: FeatureFlagRevisionGet :one
SELECT revision
FROM ffg_app_revisions
WHERE application_id = $1;

-- name: FeatureFlagRevisionBump :one
INSERT INTO ffg_app_revisions (application_id, revision, updated_at)
VALUES ($1, 1, $2)
ON CONFLICT (application_id) DO UPDATE
    SET revision   = ffg_app_revisions.revision + 1,
        updated_at = EXCLUDED.updated_at
RETURNING revision;

-- name: FeatureFlagNotifyChanged :exec
SELECT pg_notify('fc_flags_changed', $1::text);
