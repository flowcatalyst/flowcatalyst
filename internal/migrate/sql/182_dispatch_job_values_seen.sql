-- +goose Up
-- The values dispatch jobs have carried, as combinations: one row per
-- (code, client, subscription, pool, kind) that has jobs, with the last day one
-- was seen. The answer to "which codes, clients, pools, subscriptions and kinds
-- can this caller filter by" (the /ui dispatch jobs page's facets and
-- GET /api/dispatch-jobs/filter-options).
--
-- Those were read with SELECT DISTINCT over msg_dispatch_jobs_read: every job
-- in the window, 10 to 70 million rows at the target volume, once per column
-- and per cold read. This table's size follows the number of combinations
-- (event type, client, subscription, pool, kind), not the number of jobs.
--
-- Written by the dispatch job projection in the transaction that writes
-- msg_dispatch_jobs_read (internal/stream/dispatch_jobs.go), and only when a
-- combination is new or has not been seen yet that day: a job is projected
-- again on every status change, so the steady state adds one primary-key probe
-- per combination in the batch and no write. Pruned by the partition manager
-- once the combination's last job has left with its partition.
--
-- client_id, subscription_id and dispatch_pool_id are '' for a job with none
-- (as msg_event_types_seen does for client_id), so the combination is a plain
-- primary key. The statuses are not recorded: they are a fixed set.
--
-- No foreign keys (docs/foreign-keys.md). Cost: a new, small table, empty when
-- created; 183 fills it.
SET LOCAL lock_timeout = '5s';

CREATE TABLE IF NOT EXISTS msg_dispatch_job_values_seen (
    code             VARCHAR(200) NOT NULL,
    client_id        VARCHAR(17)  NOT NULL DEFAULT '',
    subscription_id  VARCHAR(17)  NOT NULL DEFAULT '',
    dispatch_pool_id VARCHAR(17)  NOT NULL DEFAULT '',
    kind             VARCHAR(20)  NOT NULL,
    last_seen_on     DATE         NOT NULL,
    PRIMARY KEY (code, client_id, subscription_id, dispatch_pool_id, kind)
);

-- +goose Down
DROP TABLE IF EXISTS msg_dispatch_job_values_seen;
