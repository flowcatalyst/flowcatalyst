-- +goose Up
-- Quotas per client and meter (docs/metering-spec.md section 5.1). The operator's data: no
-- application endpoint writes them. At most one row per client and meter; each window's limit is
-- optional, and a row has at least one. Small and kept (not partitioned).
CREATE TABLE IF NOT EXISTS usage_quotas (
    id         VARCHAR(17) PRIMARY KEY,
    client_id  VARCHAR(17) NOT NULL,
    meter_id   VARCHAR(17) NOT NULL,
    per_hour   BIGINT,
    per_day    BIGINT,
    per_month  BIGINT,
    created_at TIMESTAMPTZ NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL,
    updated_by VARCHAR(17),
    CONSTRAINT uq_usage_quotas_client_meter UNIQUE (client_id, meter_id),
    CONSTRAINT chk_usage_quotas_some CHECK (per_hour IS NOT NULL OR per_day IS NOT NULL OR per_month IS NOT NULL),
    CONSTRAINT chk_usage_quotas_bounds CHECK (
        (per_hour IS NULL OR per_hour BETWEEN 1 AND 1000000000000000) AND
        (per_day IS NULL OR per_day BETWEEN 1 AND 1000000000000000) AND
        (per_month IS NULL OR per_month BETWEEN 1 AND 1000000000000000))
);

CREATE INDEX IF NOT EXISTS idx_usage_quotas_meter ON usage_quotas (meter_id);

-- +goose Down
DROP TABLE IF EXISTS usage_quotas;
