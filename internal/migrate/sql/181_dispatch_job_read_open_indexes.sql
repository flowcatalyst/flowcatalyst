-- +goose Up
-- The status index of the dispatch-job list, made to cost what the jobs an
-- operator looks for cost, not what every job costs.
--
-- idx_msg_dispatch_jobs_read_status_created (status, created_at DESC) held an
-- entry for every job, and nearly every job is COMPLETED: on a 3,000,000-row
-- copy of the projection it was 116 MB, and it took a new entry on every status
-- change of every job. It did nothing for the COMPLETED jobs it mostly held: a
-- list of completed jobs in a date range reads (created_at) or
-- (client_id, created_at DESC), because almost every row in the range matches.
--
-- It is replaced by two PARTIAL indexes over the jobs that are not COMPLETED
-- (live, failed, expired, cancelled), about 1% of the table:
--
--   * idx_msg_dispatch_jobs_read_open_status_created (status, created_at DESC):
--     the same columns as the index it replaces, so "this status, newest first"
--     is still read in order (the Failed and Stuck views with no client chosen),
--     however rare the status is. 1.3 MB on the 3,000,000-row copy.
--   * idx_msg_dispatch_jobs_read_open_status_client_created
--     (status, client_id, created_at DESC): "this client's failed jobs, newest
--     first", the read of a user confined to their clients, and the requeue
--     count grouped by status and client. Without it those read every failed
--     job in the range to find one client's: 2,535 buffers against 13 on the
--     copy for a small client. 2.3 MB there.
--
-- Rule of migration 086 (SWAP, never add): this is a swap of one index holding
-- every row for two holding about one row in a hundred between them. A job that
-- goes straight to COMPLETED adds no entry to either.
--
-- The list's SQL carries the literal `status <> 'COMPLETED'` whenever its status
-- filter cannot match COMPLETED (dispatchjob.FilterParams), so the planner can
-- prove the predicate under a generic plan too, where the statuses are
-- parameters.
--
-- Cost: msg_dispatch_jobs_read is RANGE-partitioned, so these are partitioned
-- indexes: built on every partition under one ACCESS EXCLUSIVE lock on the
-- parent. Seconds on a small database. On a populated one build them first,
-- online, with scripts/ops/181-dispatch-read-open-indexes-online.sql; IF NOT
-- EXISTS then makes the CREATEs here no-ops and only the DROP runs (brief lock,
-- no build). No rewrite, no backfill.
SET LOCAL lock_timeout = '5s';

CREATE INDEX IF NOT EXISTS idx_msg_dispatch_jobs_read_open_status_created
    ON msg_dispatch_jobs_read (status, created_at DESC)
    WHERE status <> 'COMPLETED';

CREATE INDEX IF NOT EXISTS idx_msg_dispatch_jobs_read_open_status_client_created
    ON msg_dispatch_jobs_read (status, client_id, created_at DESC)
    WHERE status <> 'COMPLETED';

-- Verify both replacement indexes are valid before dropping the old one: if an
-- online ON ONLY + CONCURRENTLY pre-build failed partway, CREATE INDEX IF NOT
-- EXISTS above was a no-op on an INVALID parent index and dropping the old
-- index would leave the table without a valid status index.
-- +goose StatementBegin
DO $$
DECLARE
    idx_name text;
    is_valid boolean;
BEGIN
    FOREACH idx_name IN ARRAY ARRAY[
        'idx_msg_dispatch_jobs_read_open_status_created',
        'idx_msg_dispatch_jobs_read_open_status_client_created'
    ] LOOP
        SELECT ix.indisvalid INTO is_valid
          FROM pg_index ix
          JOIN pg_class c ON c.oid = ix.indexrelid
         WHERE c.relname = idx_name
           AND c.relnamespace = current_schema()::regnamespace;
        IF NOT COALESCE(is_valid, false) THEN
            RAISE EXCEPTION 'migration 181: replacement index % is missing or invalid; complete or drop the online pre-build before rerunning', idx_name;
        END IF;
    END LOOP;
END $$;
-- +goose StatementEnd

DROP INDEX IF EXISTS idx_msg_dispatch_jobs_read_status_created;

-- +goose Down
SET LOCAL lock_timeout = '5s';

CREATE INDEX IF NOT EXISTS idx_msg_dispatch_jobs_read_status_created
    ON msg_dispatch_jobs_read (status, created_at DESC);
DROP INDEX IF EXISTS idx_msg_dispatch_jobs_read_open_status_client_created;
DROP INDEX IF EXISTS idx_msg_dispatch_jobs_read_open_status_created;
