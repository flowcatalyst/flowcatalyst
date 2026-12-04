-- Queries for usage periods, statements and adjustments (docs/metering-spec.md section 6).
-- A period is the TIMESTAMPTZ of its month's first instant in UTC.

-- name: UsageClosedThrough :one
-- The latest closed period; the zero instant when none is.
SELECT COALESCE(max(period), '0001-01-01T00:00:00Z'::timestamptz)::timestamptz AS period FROM usage_periods;

-- name: UsagePeriodFind :one
SELECT * FROM usage_periods WHERE period = $1;

-- name: UsagePeriodMarkClosed :exec
INSERT INTO usage_periods (period, closed_at) VALUES ($1, $2) ON CONFLICT (period) DO NOTHING;

-- name: UsagePeriodMarkComplete :exec
UPDATE usage_periods SET complete = TRUE WHERE period = $1;

-- name: UsagePeriodsIncomplete :many
SELECT period FROM usage_periods WHERE NOT complete ORDER BY period;

-- name: UsageClientsToClose :many
-- The clients with usage or an adjustment in the period and no statement yet.
SELECT client_id FROM usage_counters WHERE window_kind = 'MONTH' AND window_start = sqlc.arg(period)
UNION
SELECT client_id FROM usage_adjustments WHERE period = sqlc.arg(period)
EXCEPT
SELECT client_id FROM usage_statements WHERE period = sqlc.arg(period)
ORDER BY 1;

-- name: UsageStatementCompute :many
-- A client's statement lines of a period, from the month counters and the period's adjustments,
-- one per meter with either, by meter code.
WITH c AS (
    SELECT meter_id, quantity, entries, late_quantity, late_entries
    FROM usage_counters uc
    WHERE uc.client_id = sqlc.arg(client_id) AND uc.window_kind = 'MONTH' AND uc.window_start = sqlc.arg(period)
), a AS (
    SELECT meter_id, sum(quantity)::bigint AS adjustment_quantity, count(*)::bigint AS adjustments
    FROM usage_adjustments ua
    WHERE ua.client_id = sqlc.arg(client_id) AND ua.period = sqlc.arg(period)
    GROUP BY meter_id
)
SELECT m.id AS meter_id, m.application_id, m.application_code, m.subdomain, m.code AS meter_code,
       m.name AS meter_name, m.unit,
       COALESCE(c.quantity, 0)::bigint AS quantity, COALESCE(c.entries, 0)::bigint AS entries,
       COALESCE(c.late_quantity, 0)::bigint AS late_quantity, COALESCE(c.late_entries, 0)::bigint AS late_entries,
       COALESCE(a.adjustment_quantity, 0)::bigint AS adjustment_quantity, COALESCE(a.adjustments, 0)::bigint AS adjustments
FROM usage_meters m
LEFT JOIN c ON c.meter_id = m.id
LEFT JOIN a ON a.meter_id = m.id
WHERE c.meter_id IS NOT NULL OR a.meter_id IS NOT NULL
ORDER BY m.code;

-- name: UsageStatementInsert :exec
INSERT INTO usage_statements (id, client_id, period, closed_at) VALUES ($1, $2, $3, $4);

-- name: UsageStatementLinesCopy :execrows
-- Copies a client's computed lines of a period onto its closed statement.
WITH c AS (
    SELECT meter_id, quantity, entries, late_quantity, late_entries
    FROM usage_counters uc
    WHERE uc.client_id = sqlc.arg(client_id) AND uc.window_kind = 'MONTH' AND uc.window_start = sqlc.arg(period)
), a AS (
    SELECT meter_id, sum(quantity)::bigint AS adjustment_quantity, count(*)::bigint AS adjustments
    FROM usage_adjustments ua
    WHERE ua.client_id = sqlc.arg(client_id) AND ua.period = sqlc.arg(period)
    GROUP BY meter_id
)
INSERT INTO usage_statement_lines
    (statement_id, meter_id, application_id, application_code, subdomain, meter_code, meter_name, unit,
     quantity, entries, late_quantity, late_entries, adjustment_quantity, adjustments)
SELECT sqlc.arg(statement_id)::text, m.id, m.application_id, m.application_code, m.subdomain, m.code, m.name, m.unit,
       COALESCE(c.quantity, 0), COALESCE(c.entries, 0), COALESCE(c.late_quantity, 0), COALESCE(c.late_entries, 0),
       COALESCE(a.adjustment_quantity, 0), COALESCE(a.adjustments, 0)
FROM usage_meters m
LEFT JOIN c ON c.meter_id = m.id
LEFT JOIN a ON a.meter_id = m.id
WHERE c.meter_id IS NOT NULL OR a.meter_id IS NOT NULL;

-- name: UsageStatementFind :one
SELECT * FROM usage_statements WHERE client_id = $1 AND period = $2;

-- name: UsageStatementLines :many
SELECT * FROM usage_statement_lines WHERE statement_id = $1 ORDER BY meter_code;

-- name: UsageStatementList :many
-- Closed statements with their client and line count, newest first; filters optional.
SELECT s.id, s.client_id, s.period, s.closed_at, c.identifier AS client_identifier, c.name AS client_name,
       (SELECT count(*) FROM usage_statement_lines l WHERE l.statement_id = s.id)::bigint AS lines
FROM usage_statements s
JOIN tnt_clients c ON c.id = s.client_id
WHERE (sqlc.narg(client_id)::text IS NULL OR s.client_id = sqlc.narg(client_id))
  AND (sqlc.narg(period)::timestamptz IS NULL OR s.period = sqlc.narg(period))
ORDER BY s.period DESC, c.identifier
LIMIT 1000;

-- name: UsageAdjustmentInsert :exec
INSERT INTO usage_adjustments (id, client_id, meter_id, application_id, quantity, reason, period, for_period, created_at, created_by)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10);

-- name: UsageAdjustmentList :many
SELECT a.*, m.code AS meter_code, m.unit AS meter_unit, c.identifier AS client_identifier
FROM usage_adjustments a
JOIN usage_meters m ON m.id = a.meter_id
JOIN tnt_clients c ON c.id = a.client_id
WHERE (sqlc.narg(client_id)::text IS NULL OR a.client_id = sqlc.narg(client_id))
  AND (sqlc.narg(period)::timestamptz IS NULL OR a.period = sqlc.narg(period))
ORDER BY a.created_at DESC
LIMIT 1000;
