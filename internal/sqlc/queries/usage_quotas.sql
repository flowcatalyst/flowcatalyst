-- Queries for usage_quotas (docs/metering-spec.md section 5.1).

-- name: UsageQuotaFindByID :one
SELECT * FROM usage_quotas WHERE id = $1;

-- name: UsageQuotaFindByClientAndMeter :one
SELECT * FROM usage_quotas WHERE client_id = $1 AND meter_id = $2;

-- name: UsageQuotaList :many
-- The quotas with their meter and client, for the operator's list; both filters optional.
SELECT q.id, q.client_id, q.meter_id, q.per_hour, q.per_day, q.per_month, q.created_at, q.updated_at, q.updated_by,
       m.code AS meter_code, m.name AS meter_name, m.unit AS meter_unit,
       c.identifier AS client_identifier, c.name AS client_name
FROM usage_quotas q
JOIN usage_meters m ON m.id = q.meter_id
JOIN tnt_clients c ON c.id = q.client_id
WHERE (sqlc.narg(client_id)::text IS NULL OR q.client_id = sqlc.narg(client_id))
  AND (sqlc.narg(meter_id)::text IS NULL OR q.meter_id = sqlc.narg(meter_id))
ORDER BY c.identifier, m.code
LIMIT 1000;

-- name: UsageQuotaUpsert :exec
INSERT INTO usage_quotas (id, client_id, meter_id, per_hour, per_day, per_month, created_at, updated_at, updated_by)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
ON CONFLICT (id) DO UPDATE SET
    per_hour = EXCLUDED.per_hour,
    per_day = EXCLUDED.per_day,
    per_month = EXCLUDED.per_month,
    updated_at = EXCLUDED.updated_at,
    updated_by = EXCLUDED.updated_by;

-- name: UsageQuotaDelete :exec
DELETE FROM usage_quotas WHERE id = $1;
