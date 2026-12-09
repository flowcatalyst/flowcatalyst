-- +goose Up
-- The dispatch-job projection's "needs projecting" rule compared two clocks and
-- lost changes; it now compares a job's updated_at with the updated_at that was
-- projected (internal/stream/dispatch_jobs.go, jobDirtySQL):
--
--     projected_at IS NULL OR updated_at <> projected_at
--
-- The old rule was `updated_at > projected_at`, with projected_at stamped NOW()
-- by the projection. A status change stamps updated_at from the application
-- server's clock, taken before its UPDATE is sent; one that reached the row just
-- after a projection (it waits on the projection's row lock) carried a time
-- earlier than the projection's NOW() and was never projected. The list then
-- showed a job as PROCESSING that the write table had COMPLETED.
--
-- idx_msg_dispatch_jobs_dirty is the partial index of that rule, so its
-- predicate changes with it. It keeps its name (internal/migrate/probes.go
-- finds migration 045 by it): the new one is built beside the old, the old is
-- dropped, the new renamed.
--
-- Cost. msg_dispatch_jobs is RANGE-partitioned, so this is a partitioned index:
-- built on every partition under one ACCESS EXCLUSIVE lock on the parent, and
-- the write table is the busy one. Seconds on a small database. On a large one,
-- build it online first under the name idx_msg_dispatch_jobs_dirty_v2 (ON ONLY
-- the parent, CONCURRENTLY per partition, ATTACH: see
-- docs/large-table-schema-changes.md); the CREATE below is then a no-op.
--
-- After this migration every job projected under the old rule counts as changed
-- once (its projected_at is a projection time, not its updated_at), so the
-- projection goes over every job in the write table again, oldest first. That
-- is also what corrects the jobs the old rule left stale. It is one pass of the
-- projector, and new jobs wait behind it: seconds on a small table. On a large
-- one, first set projected_at = updated_at, in batches, for the jobs whose read
-- row already matches (same status and updated_at), so only the stale ones are
-- projected again.
--
-- A projector of the previous release running during the deploy still works: its
-- query no longer matches the index (it scans until it is replaced) and it
-- stamps NOW(), which the new rule sees as changed and projects once more.
SET LOCAL lock_timeout = '5s';

CREATE INDEX IF NOT EXISTS idx_msg_dispatch_jobs_dirty_v2
    ON msg_dispatch_jobs (created_at)
    WHERE projected_at IS NULL OR updated_at <> projected_at;
DROP INDEX IF EXISTS idx_msg_dispatch_jobs_dirty;
ALTER INDEX idx_msg_dispatch_jobs_dirty_v2 RENAME TO idx_msg_dispatch_jobs_dirty;

-- +goose Down
SET LOCAL lock_timeout = '5s';

CREATE INDEX IF NOT EXISTS idx_msg_dispatch_jobs_dirty_v1
    ON msg_dispatch_jobs (created_at)
    WHERE projected_at IS NULL OR updated_at > projected_at;
DROP INDEX IF EXISTS idx_msg_dispatch_jobs_dirty;
ALTER INDEX idx_msg_dispatch_jobs_dirty_v1 RENAME TO idx_msg_dispatch_jobs_dirty;
