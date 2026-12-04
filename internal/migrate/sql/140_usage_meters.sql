-- +goose Up
-- Meters (docs/metering-spec.md section 2): what an application counts, declared in its code and
-- synced (POST /api/applications/{appCode}/meters/sync). One row per meter; never deleted, because
-- entries, counters, quotas and closed statements name it: a meter the application no longer
-- declares is marked retired, and listed again it is restored.
--   code        {application}:{subdomain}:{aggregate}:{meter}, the grammar of an event type code;
--               application_code, subdomain, aggregate and meter_name are its segments.
--   unit        a label such as count or bytes, shown on statements; it never changes (the sync
--               refuses METER_UNIT_CHANGED).
CREATE TABLE IF NOT EXISTS usage_meters (
    id               VARCHAR(17)   NOT NULL PRIMARY KEY,
    code             VARCHAR(255)  NOT NULL,
    application_id   VARCHAR(17)   NOT NULL,
    application_code VARCHAR(100)  NOT NULL,
    subdomain        VARCHAR(100)  NOT NULL,
    aggregate        VARCHAR(100)  NOT NULL,
    meter_name       VARCHAR(100)  NOT NULL,
    name             VARCHAR(100)  NOT NULL,
    description      VARCHAR(1000),
    unit             VARCHAR(32)   NOT NULL,
    retired          BOOLEAN       NOT NULL DEFAULT FALSE,
    created_at       TIMESTAMPTZ   NOT NULL DEFAULT NOW(),
    updated_at       TIMESTAMPTZ   NOT NULL DEFAULT NOW()
);

CREATE UNIQUE INDEX IF NOT EXISTS uq_usage_meters_code ON usage_meters (code);
CREATE INDEX IF NOT EXISTS idx_usage_meters_application ON usage_meters (application_id);

-- +goose Down
DROP TABLE IF EXISTS usage_meters;
