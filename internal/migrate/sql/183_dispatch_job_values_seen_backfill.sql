-- +goose Up
-- Fill msg_dispatch_job_values_seen (182) from the jobs already projected.
--
-- Cost: ONE read of msg_dispatch_jobs_read, every retained partition, grouped:
-- the same read the filter-options DISTINCTs made on each cold page load, made
-- here once. It takes ACCESS SHARE on msg_dispatch_jobs_read only, so the
-- projection and the lists keep running while it reads; it writes only the
-- new, small table. Duration follows the size of msg_dispatch_jobs_read: fine
-- on today's small tables (seconds for millions of rows). On a very large one
-- it can be skipped: the projector fills the table within a day, as each job
-- is projected again on its next status change or a new job of the combination
-- arrives.
--
-- A job projected by a still-running older version after this read's snapshot
-- is not in it; its combination is recorded when the next job of it is
-- projected. Idempotent: a combination already recorded keeps the later day.
INSERT INTO msg_dispatch_job_values_seen (code, client_id, subscription_id, dispatch_pool_id, kind, last_seen_on)
SELECT code, COALESCE(client_id, ''), COALESCE(subscription_id, ''), COALESCE(dispatch_pool_id, ''), kind,
       (max(created_at) AT TIME ZONE 'UTC')::date
  FROM msg_dispatch_jobs_read
 GROUP BY 1, 2, 3, 4, 5
ON CONFLICT (code, client_id, subscription_id, dispatch_pool_id, kind) DO UPDATE
   SET last_seen_on = GREATEST(msg_dispatch_job_values_seen.last_seen_on, EXCLUDED.last_seen_on);

-- +goose Down
DELETE FROM msg_dispatch_job_values_seen;
