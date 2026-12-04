-- +goose Up
-- The usage ledger and its counters (docs/metering-spec.md section 4).
--
-- usage_entries: one row per accepted usage item, append-only (nothing updates or deletes a row;
-- whole partitions are dropped by retention, FC_USAGE_RETENTION_DAYS).
--   (application_id, id, occurred_at) is the primary key and the duplicate check: an outbox row
--   delivered twice carries the same id and occurredAt, so the second insert does nothing.
--   occurred_at  the instant the usage happened, as the application sent it; the partition key.
--   counted_at   the instant whose windows the entry counts in: occurred_at, or the arrival when
--                the entry is late (late = TRUE: more than five minutes ahead, or before the open
--                period, so that a closed statement never changes).
--   quantity     1 to 10^12.
--
-- usage_counters: per client, meter and UTC window (HOUR, DAY, MONTH) the sum of the quantities
-- counted in it, the number of entries, and the late part of both. A batch adds to them in the
-- transaction that writes its entries. Partitioned on window_start (every window of an entry
-- starts in one month).
--
-- Partitions: monthly, <parent>_YYYY_MM, kept by the partition manager (stream.PartitionedTables)
-- back to the retention cutoff and three months ahead. Created here for the previous month to the
-- third month ahead, so ingest works before the manager's first pass.
CREATE TABLE IF NOT EXISTS usage_entries (
    application_id VARCHAR(17)  NOT NULL,
    id             VARCHAR(64)  NOT NULL,
    occurred_at    TIMESTAMPTZ  NOT NULL,
    counted_at     TIMESTAMPTZ  NOT NULL,
    late           BOOLEAN      NOT NULL,
    client_id      VARCHAR(17)  NOT NULL,
    meter_id       VARCHAR(17)  NOT NULL,
    quantity       BIGINT       NOT NULL,
    correlation_id VARCHAR(100) NOT NULL,
    reference      VARCHAR(200),
    recorded_at    TIMESTAMPTZ  NOT NULL,
    recorded_by    VARCHAR(17)  NOT NULL,
    PRIMARY KEY (application_id, id, occurred_at),
    CONSTRAINT chk_usage_entries_quantity CHECK (quantity BETWEEN 1 AND 1000000000000)
) PARTITION BY RANGE (occurred_at);

CREATE INDEX IF NOT EXISTS idx_usage_entries_client_counted ON usage_entries (client_id, counted_at);

CREATE TABLE IF NOT EXISTS usage_counters (
    client_id      VARCHAR(17) NOT NULL,
    meter_id       VARCHAR(17) NOT NULL,
    window_kind    VARCHAR(5)  NOT NULL,
    window_start   TIMESTAMPTZ NOT NULL,
    application_id VARCHAR(17) NOT NULL,
    quantity       BIGINT      NOT NULL,
    entries        BIGINT      NOT NULL,
    late_quantity  BIGINT      NOT NULL,
    late_entries   BIGINT      NOT NULL,
    PRIMARY KEY (client_id, meter_id, window_kind, window_start),
    CONSTRAINT chk_usage_counters_window_kind CHECK (window_kind IN ('HOUR', 'DAY', 'MONTH'))
) PARTITION BY RANGE (window_start);

-- The month counters of a period, for the statement close job and the open statement read.
CREATE INDEX IF NOT EXISTS idx_usage_counters_kind_start ON usage_counters (window_kind, window_start);

-- +goose StatementBegin
DO $$
DECLARE
    m DATE;
    parent TEXT;
BEGIN
    FOREACH parent IN ARRAY ARRAY['usage_entries', 'usage_counters'] LOOP
        FOR i IN -1..3 LOOP
            m := (date_trunc('month', now() AT TIME ZONE 'UTC') + make_interval(months => i))::date;
            EXECUTE format('CREATE TABLE IF NOT EXISTS %I PARTITION OF %I FOR VALUES FROM (%L) TO (%L)',
                           parent || '_' || to_char(m, 'YYYY_MM'), parent,
                           m::text, (m + interval '1 month')::date::text);
        END LOOP;
    END LOOP;
END
$$;
-- +goose StatementEnd

-- +goose Down
DROP TABLE IF EXISTS usage_counters;
DROP TABLE IF EXISTS usage_entries;
