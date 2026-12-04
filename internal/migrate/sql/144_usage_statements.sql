-- +goose Up
-- Usage statements and adjustments (docs/metering-spec.md section 6). Small and kept: none of
-- these tables is partitioned or pruned; they are the record a billing system reads.
--
-- usage_periods: one row per calendar month (UTC) the close job has closed. The job inserts it
-- holding the close lock exclusively; ingest and adjustments hold it shared and read the latest
-- closed period, so nothing counts into a closed month. complete: every client's statement of
-- the period is written.
CREATE TABLE IF NOT EXISTS usage_periods (
    period    TIMESTAMPTZ PRIMARY KEY,
    closed_at TIMESTAMPTZ NOT NULL,
    complete  BOOLEAN     NOT NULL DEFAULT FALSE
);

-- usage_statements: a closed statement, one per client and period that had usage or an
-- adjustment. An open statement is computed when read and never stored.
CREATE TABLE IF NOT EXISTS usage_statements (
    id        VARCHAR(17) PRIMARY KEY,
    client_id VARCHAR(17) NOT NULL,
    period    TIMESTAMPTZ NOT NULL,
    closed_at TIMESTAMPTZ NOT NULL,
    CONSTRAINT uq_usage_statements_client_period UNIQUE (client_id, period)
);

CREATE INDEX IF NOT EXISTS idx_usage_statements_period ON usage_statements (period);

-- usage_statement_lines: per meter, copied at close from the month counter and the period's
-- adjustments; the meter's names are copied too, so a statement reads the same after a rename.
-- No foreign key to usage_statements (docs/foreign-keys.md: transactional data carries none); the
-- statement and its lines are written in one transaction and never deleted.
CREATE TABLE IF NOT EXISTS usage_statement_lines (
    statement_id        VARCHAR(17)  NOT NULL,
    meter_id            VARCHAR(17)  NOT NULL,
    application_id      VARCHAR(17)  NOT NULL,
    application_code    VARCHAR(100) NOT NULL,
    subdomain           VARCHAR(100) NOT NULL,
    meter_code          VARCHAR(255) NOT NULL,
    meter_name          VARCHAR(255) NOT NULL,
    unit                VARCHAR(50)  NOT NULL,
    quantity            BIGINT       NOT NULL,
    entries             BIGINT       NOT NULL,
    late_quantity       BIGINT       NOT NULL,
    late_entries        BIGINT       NOT NULL,
    adjustment_quantity BIGINT       NOT NULL,
    adjustments         BIGINT       NOT NULL,
    PRIMARY KEY (statement_id, meter_id)
);

-- usage_adjustments: an operator's correction, a new record, never an edit. period is the
-- statement it lands on (an open one); for_period the one it corrects, when given.
CREATE TABLE IF NOT EXISTS usage_adjustments (
    id             VARCHAR(17)  PRIMARY KEY,
    client_id      VARCHAR(17)  NOT NULL,
    meter_id       VARCHAR(17)  NOT NULL,
    application_id VARCHAR(17)  NOT NULL,
    quantity       BIGINT       NOT NULL,
    reason         VARCHAR(500) NOT NULL,
    period         TIMESTAMPTZ  NOT NULL,
    for_period     TIMESTAMPTZ,
    created_at     TIMESTAMPTZ  NOT NULL,
    created_by     VARCHAR(17)  NOT NULL,
    CONSTRAINT chk_usage_adjustments_quantity CHECK (quantity <> 0 AND quantity BETWEEN -1000000000000 AND 1000000000000)
);

CREATE INDEX IF NOT EXISTS idx_usage_adjustments_client_period ON usage_adjustments (client_id, period);
CREATE INDEX IF NOT EXISTS idx_usage_adjustments_period ON usage_adjustments (period);

-- +goose Down
DROP TABLE IF EXISTS usage_adjustments;
DROP TABLE IF EXISTS usage_statement_lines;
DROP TABLE IF EXISTS usage_statements;
DROP TABLE IF EXISTS usage_periods;
