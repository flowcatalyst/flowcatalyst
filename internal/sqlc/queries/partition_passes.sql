-- name: PartitionPassUpsert :exec
INSERT INTO app_partition_passes
    (table_name, granularity, retention_days, ahead, tick_seconds, ended_at, ok, error, created, dropped)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
ON CONFLICT (table_name) DO UPDATE SET
    granularity    = EXCLUDED.granularity,
    retention_days = EXCLUDED.retention_days,
    ahead          = EXCLUDED.ahead,
    tick_seconds   = EXCLUDED.tick_seconds,
    ended_at       = EXCLUDED.ended_at,
    ok             = EXCLUDED.ok,
    error          = EXCLUDED.error,
    created        = EXCLUDED.created,
    dropped        = EXCLUDED.dropped;

-- name: PartitionPassFindAll :many
SELECT table_name, granularity, retention_days, ahead, tick_seconds, ended_at, ok, error, created, dropped
FROM app_partition_passes
ORDER BY table_name;
