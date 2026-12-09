-- +goose Up
-- What the stream partition manager did on its last pass over each partitioned table, so the
-- Partitions console page shows the manager's real settings and last result from whichever
-- process serves the page (the manager's configuration lives in the process that runs it).
--
-- One row per table the manager owns, replaced at the end of every pass: small and bounded, so it
-- is neither partitioned nor pruned. A table the manager skips (absent, or not partitioned) has no
-- row. No foreign keys (docs/foreign-keys.md). Cost: a new, empty table.
SET LOCAL lock_timeout = '5s';

CREATE TABLE IF NOT EXISTS app_partition_passes (
    table_name     TEXT        PRIMARY KEY,
    granularity    VARCHAR(10) NOT NULL,
    retention_days INTEGER     NOT NULL,
    ahead          INTEGER     NOT NULL,
    tick_seconds   INTEGER     NOT NULL,
    ended_at       TIMESTAMPTZ NOT NULL,
    ok             BOOLEAN     NOT NULL,
    error          TEXT,
    created        INTEGER     NOT NULL,
    dropped        INTEGER     NOT NULL
);

-- +goose Down
DROP TABLE IF EXISTS app_partition_passes;
