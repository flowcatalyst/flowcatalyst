-- +goose Up
-- Find events and dispatch jobs by a key and a value.
--
-- Events carry key/value tags (msg_events.context_data) and a dispatch job
-- copies them (msg_dispatch_jobs.metadata), but nothing could search them. An
-- application declares which of its keys are searchable; only those keys are
-- indexed, so the index grows with what is worth finding, not with every tag.
--
-- msg_searchable_keys: the declared keys. application_code is the first
-- segment of an event type (the application of an event, or of a job's code).
-- source is UI for a key declared in the console and API for a key an
-- application's sync created (the same two values every synced category
-- stamps); a sync removes only API keys.
-- Small (at most 20 keys per application, enforced by the use case). Every
-- node caches it in memory and reloads it on the fc_searchable_keys_changed
-- notification and every five minutes.
--
-- msg_event_search_keys / msg_dispatch_job_search_keys: one row per (record, declared key,
-- value), written by the stream projectors in the transaction that writes the
-- read row, and only for a key declared at that time: a key is searchable from
-- its declaration on, nothing is backfilled. client_id is '' for a record with
-- no client. A key search needs a client, so (client_id, key, value) leads the
-- index.
--
-- Both are RANGE-partitioned monthly on created_at (the created_at of the
-- event or job), like msg_events_read and msg_dispatch_jobs_read, and the
-- partition manager creates and drops their partitions with the retention of
-- those tables (stream.PartitionedTables). One partition is created here for
-- every month the read table it follows has one, with that partition's bounds.
--
-- No primary key and one index on each key table: the index is the table's
-- only access path (a read is always client + key + value, newest first), and
-- the projector's own first-projection rule keeps a record from being written
-- twice, so a unique key would only cost an index. No foreign keys
-- (docs/foreign-keys.md).
--
-- Cost: three new, empty tables and their empty partitions; nothing existing
-- is altered.
SET LOCAL lock_timeout = '5s';

CREATE TABLE IF NOT EXISTS msg_searchable_keys (
    application_code VARCHAR(100) NOT NULL,
    key              VARCHAR(100) NOT NULL,
    created_at       TIMESTAMPTZ  NOT NULL,
    created_by       VARCHAR(17),
    source           VARCHAR(10)  NOT NULL DEFAULT 'UI',
    PRIMARY KEY (application_code, key),
    CONSTRAINT chk_msg_searchable_keys_source CHECK (source IN ('UI', 'API'))
);

CREATE TABLE IF NOT EXISTS msg_event_search_keys (
    client_id  VARCHAR(17)  NOT NULL,
    key        VARCHAR(100) NOT NULL,
    value      VARCHAR(200) NOT NULL,
    created_at TIMESTAMPTZ  NOT NULL,
    event_id   VARCHAR(13)  NOT NULL
) PARTITION BY RANGE (created_at);

CREATE INDEX IF NOT EXISTS idx_msg_event_search_keys_lookup
    ON msg_event_search_keys (client_id, key, value, created_at DESC, event_id);

CREATE TABLE IF NOT EXISTS msg_dispatch_job_search_keys (
    client_id  VARCHAR(17)  NOT NULL,
    key        VARCHAR(100) NOT NULL,
    value      VARCHAR(200) NOT NULL,
    created_at TIMESTAMPTZ  NOT NULL,
    job_id     VARCHAR(13)  NOT NULL
) PARTITION BY RANGE (created_at);

CREATE INDEX IF NOT EXISTS idx_msg_dispatch_job_search_keys_lookup
    ON msg_dispatch_job_search_keys (client_id, key, value, created_at DESC, job_id);

-- +goose StatementBegin
DO $$
DECLARE
    p RECORD;
BEGIN
    FOR p IN
        SELECT c.relname, pg_get_expr(c.relpartbound, c.oid) AS bound, parent.relname AS parent
          FROM pg_inherits i
          JOIN pg_class c ON c.oid = i.inhrelid
          JOIN pg_class parent ON parent.oid = i.inhparent
         WHERE parent.relname IN ('msg_events_read', 'msg_dispatch_jobs_read')
           AND c.relname ~ '_[0-9]{4}_[0-9]{2}$'
    LOOP
        EXECUTE format('CREATE TABLE IF NOT EXISTS %I PARTITION OF %I %s',
                       CASE p.parent WHEN 'msg_events_read' THEN 'msg_event_search_keys_' ELSE 'msg_dispatch_job_search_keys_' END
                           || right(p.relname, 7),
                       CASE p.parent WHEN 'msg_events_read' THEN 'msg_event_search_keys' ELSE 'msg_dispatch_job_search_keys' END,
                       p.bound);
    END LOOP;
END $$;
-- +goose StatementEnd

-- +goose Down
DROP TABLE IF EXISTS msg_dispatch_job_search_keys;
DROP TABLE IF EXISTS msg_event_search_keys;
DROP TABLE IF EXISTS msg_searchable_keys;
