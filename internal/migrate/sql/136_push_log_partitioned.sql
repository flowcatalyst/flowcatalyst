-- +goose Up
-- The push log partitioned by day (framework push contract section 17, amendment 18). Part 1 is the
-- framework push module's second migration (go/push/migrations/V0002__partition_push_log.sql of
-- github.com/flowcatalyst/framework, at 0de56db), copied byte for byte except for goose's
-- StatementBegin/StatementEnd around the DO block, so goose sends the block as one statement. Like
-- 104, which copies V0001: the gateway hosts the module with push.ExternalMigrations(), so this
-- file changes its tables. Keep part 1 identical to the framework file.
--
-- It replaces fw_push_log and does NOT copy its rows: the ids go on from the old table's highest
-- (fw_push_log_head.last_id), and a client that resumes from an older id gets one reset. On the
-- emptied table a gateway task of the previous version computes max(id) + 1 = 1, which the CHECK
-- refuses: its pushes wait in fw_push_outbox until a task of this version relays them. Stop the
-- previous version soon after this ran, as a rolling deploy does (amendment 18).
-- The table has no partition here: the gateway's partition manager (push.LogTable()) creates them
-- at start-up and drops a day 24 hours after it ended.
-- ---- part 1: framework push V0002__partition_push_log.sql, verbatim ----
-- The A1 log becomes a table partitioned by day on logged_at (push contract section 4 and amendment
-- 18; owner ruling 2026-12-03). Its partitions are created and dropped by the framework's
-- partition manager (the application registers the table: Go push.LogTable(), Java
-- PushModule.logTable()); this file creates none, and no DEFAULT partition.
--
-- PostgreSQL requires the partition column in every unique key, so the key is (id, logged_at) and no
-- longer guards the id by itself. The ids come from the one row of fw_push_log_head instead: the
-- relay takes them with an UPDATE of that row, whose lock makes a second relay wait for the first.
-- last_id is the highest id ever logged (it never falls, so ids never start again, even when every
-- partition was dropped); trimmed_id is the highest id retention has removed (the rows at or below
-- it are invisible to every read until their partition is dropped).
--
-- The rows of the old table are NOT copied. last_id starts at the old table's highest id, so the ids
-- go on from there, and the new table is empty: the log reports everything up to last_id as no
-- longer kept, so a client that resumes after the upgrade from an id below it gets a reset (reason
-- retention) and reloads its state. A client that had the newest push loses nothing.
CREATE TABLE fw_push_log_head (
    one        BOOLEAN PRIMARY KEY DEFAULT TRUE CHECK (one),   -- one row only
    last_id    BIGINT NOT NULL,
    trimmed_id BIGINT NOT NULL DEFAULT 0
);

-- No relay of the previous version may log between the read of max(id) and the drop.
LOCK TABLE fw_push_log IN ACCESS EXCLUSIVE MODE;

INSERT INTO fw_push_log_head (last_id) SELECT coalesce(max(id), 0) FROM fw_push_log;

DROP TABLE fw_push_log;

CREATE TABLE fw_push_log (
    id         BIGINT NOT NULL,
    topic      VARCHAR(255) NOT NULL,
    type       VARCHAR(100) NOT NULL,
    client     VARCHAR(100),
    data       TEXT NOT NULL,
    logged_at  TIMESTAMPTZ NOT NULL,
    PRIMARY KEY (id, logged_at)
) PARTITION BY RANGE (logged_at);

-- Every id is above the head's last_id of this moment (0 on a new database, so the check reads
-- id > 0). During a rolling deploy a relay of the previous version computes max(id) + 1 = 1 on the
-- emptied table; the check refuses that insert, its run rolls back, and the pushes wait in
-- fw_push_outbox for a relay of this version instead of being logged under ids nobody reads. The
-- number is only known here, so the statement is built at run time.
-- +goose StatementBegin
DO $$
BEGIN
    EXECUTE format('ALTER TABLE fw_push_log ADD CONSTRAINT fw_push_log_id_after_migration CHECK (id > %s)',
                   (SELECT last_id FROM fw_push_log_head));
END
$$;
-- +goose StatementEnd

-- ---- part 2: the framework partition manager's tables (go/partitions/migrations V0001 to V0003, verbatim) ----
-- fw_partition_passes records each pass of the manager; fw_partition_archives is the manifest of
-- archived partitions (unused while no table is archived, created so the module's set is whole).
-- ---- V0001__create_partition_archives_table.sql ----
CREATE TABLE fw_partition_archives (
    table_name     text        NOT NULL,
    partition_name text        NOT NULL,
    part           int         NOT NULL,
    row_count      bigint      NOT NULL,
    byte_count     bigint      NOT NULL,
    sha256         text        NOT NULL,
    object_key     text        NOT NULL,
    archived_at    timestamptz NOT NULL,
    PRIMARY KEY (table_name, partition_name, part)
);
-- ---- V0002__create_partition_passes_table.sql ----
CREATE TABLE fw_partition_passes (
    table_name       text        NOT NULL PRIMARY KEY,
    ended_at         timestamptz NOT NULL,
    ensure_status    text        NOT NULL,
    retention_status text        NOT NULL,
    archive_status   text        NOT NULL,
    created          int         NOT NULL,
    dropped          int         NOT NULL,
    archived         int         NOT NULL
);
-- ---- V0003__add_partition_pass_trigger.sql ----
ALTER TABLE fw_partition_passes
    ADD COLUMN pass_trigger text,   -- LOOP | MANUAL; NULL: recorded before this column existed
    ADD COLUMN actor        text;   -- the principal id of a manual pass; NULL for the loop's
