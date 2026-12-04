-- Queries for usage_meters (docs/metering-spec.md section 2).

-- name: UsageMeterFindByCode :one
SELECT id, code, application_id, application_code, subdomain, aggregate, meter_name,
       name, description, unit, retired, created_at, updated_at
FROM usage_meters
WHERE code = $1;

-- name: UsageMeterFindByID :one
SELECT id, code, application_id, application_code, subdomain, aggregate, meter_name,
       name, description, unit, retired, created_at, updated_at
FROM usage_meters
WHERE id = $1;

-- name: UsageMeterFindByApplication :many
SELECT id, code, application_id, application_code, subdomain, aggregate, meter_name,
       name, description, unit, retired, created_at, updated_at
FROM usage_meters
WHERE application_id = $1
ORDER BY code;

-- name: UsageMeterList :many
-- Every meter, or the meters of one application code; retired ones included.
SELECT id, code, application_id, application_code, subdomain, aggregate, meter_name,
       name, description, unit, retired, created_at, updated_at
FROM usage_meters
WHERE (sqlc.narg(application_code)::text IS NULL OR application_code = sqlc.narg(application_code))
ORDER BY code;

-- name: UsageMeterUpsert :exec
INSERT INTO usage_meters
    (id, code, application_id, application_code, subdomain, aggregate, meter_name,
     name, description, unit, retired, created_at, updated_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13)
ON CONFLICT (id) DO UPDATE SET
    name = EXCLUDED.name,
    description = EXCLUDED.description,
    retired = EXCLUDED.retired,
    updated_at = EXCLUDED.updated_at;
