-- Queries for usage_entries and usage_counters (docs/metering-spec.md section 4).

-- name: UsageCloseLockShared :exec
-- Taken by every ingest transaction; the statement close job takes it exclusively, so when the job
-- holds it no ingest that could still count into the closing month is in flight.
SELECT pg_advisory_xact_lock_shared(hashtext('fc_usage_statement_close'));

-- name: UsageCloseLockExclusive :exec
SELECT pg_advisory_xact_lock(hashtext('fc_usage_statement_close'));

-- name: UsageEntriesInsert :many
-- Inserts the entries of one request; an entry whose (application_id, id, occurred_at) is already
-- in the ledger (or earlier in the same request) is not inserted and not returned. The arrays are
-- one per column, of equal length (unnest in the select list zips them); an empty reference is
-- stored as NULL.
INSERT INTO usage_entries
    (application_id, id, occurred_at, counted_at, late, client_id, meter_id, quantity,
     correlation_id, reference, recorded_at, recorded_by)
SELECT u.application_id, u.id, u.occurred_at, u.counted_at, u.late, u.client_id, u.meter_id, u.quantity,
       u.correlation_id, NULLIF(u.reference, ''), u.recorded_at, u.recorded_by
FROM (
    SELECT unnest(sqlc.arg(application_ids)::text[]) AS application_id,
           unnest(sqlc.arg(ids)::text[]) AS id,
           unnest(sqlc.arg(occurred_ats)::timestamptz[]) AS occurred_at,
           unnest(sqlc.arg(counted_ats)::timestamptz[]) AS counted_at,
           unnest(sqlc.arg(lates)::boolean[]) AS late,
           unnest(sqlc.arg(client_ids)::text[]) AS client_id,
           unnest(sqlc.arg(meter_ids)::text[]) AS meter_id,
           unnest(sqlc.arg(quantities)::bigint[]) AS quantity,
           unnest(sqlc.arg(correlation_ids)::text[]) AS correlation_id,
           unnest(sqlc.arg(refs)::text[]) AS reference,
           unnest(sqlc.arg(recorded_ats)::timestamptz[]) AS recorded_at,
           unnest(sqlc.arg(recorded_bys)::text[]) AS recorded_by
) AS u
ON CONFLICT DO NOTHING
RETURNING application_id, id, occurred_at;

-- name: UsageCountersAdd :exec
-- Adds to the counters, one row per distinct key (the caller sums a request's entries per key and
-- sends the keys in order, so two requests never wait on each other in opposite orders).
INSERT INTO usage_counters
    (client_id, meter_id, window_kind, window_start, application_id, quantity, entries, late_quantity, late_entries)
SELECT unnest(sqlc.arg(client_ids)::text[]),
       unnest(sqlc.arg(meter_ids)::text[]),
       unnest(sqlc.arg(window_kinds)::text[]),
       unnest(sqlc.arg(window_starts)::timestamptz[]),
       unnest(sqlc.arg(application_ids)::text[]),
       unnest(sqlc.arg(quantities)::bigint[]),
       unnest(sqlc.arg(entry_counts)::bigint[]),
       unnest(sqlc.arg(late_quantities)::bigint[]),
       unnest(sqlc.arg(late_entry_counts)::bigint[])
ON CONFLICT (client_id, meter_id, window_kind, window_start) DO UPDATE SET
    quantity      = usage_counters.quantity + EXCLUDED.quantity,
    entries       = usage_counters.entries + EXCLUDED.entries,
    late_quantity = usage_counters.late_quantity + EXCLUDED.late_quantity,
    late_entries  = usage_counters.late_entries + EXCLUDED.late_entries;

-- name: UsageCountersCurrent :many
-- The hour, day and month counters of one client and meter for the given window starts.
SELECT window_kind, window_start, quantity, entries
FROM usage_counters
WHERE client_id = sqlc.arg(client_id) AND meter_id = sqlc.arg(meter_id)
  AND ((window_kind = 'HOUR' AND window_start = sqlc.arg(hour_start))
    OR (window_kind = 'DAY' AND window_start = sqlc.arg(day_start))
    OR (window_kind = 'MONTH' AND window_start = sqlc.arg(month_start)));
