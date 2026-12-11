-- +goose Up
-- Process Managers, Scenarios, and Per-Client Flow Selection
-- (docs/process-managers-spec.md).
--
-- Configuration tables (unpartitioned):
--   pm_scenarios         - named orchestration slots declared by an application
--   pm_managers          - executable event-driven state machines (APPLICATION or INTEGRATION)
--   pm_versions          - immutable graph + Mermaid snapshots per manager version
--   pm_scenario_bindings - per-client active Process Manager selection per Scenario
--
-- Runtime tables:
--   pm_instances         - partitioned monthly on created_at (stream.PartitionedTables)
--   pm_transitions       - partitioned monthly on created_at (stream.PartitionedTables)
--   pm_seen_events       - partitioned monthly on created_at (stream.PartitionedTables)
--   pm_correlations      - active-only correlation lookup (unpartitioned; rows deleted on terminal state)
--
-- Transactional tables carry no foreign keys (docs/foreign-keys.md).

CREATE TABLE IF NOT EXISTS pm_scenarios (
    id                     VARCHAR(17)  PRIMARY KEY,
    code                   VARCHAR(255) NOT NULL UNIQUE,
    application_id         VARCHAR(17)  NOT NULL,
    application_code       VARCHAR(100) NOT NULL,
    name                   VARCHAR(255) NOT NULL,
    description            TEXT,
    input_event_types      TEXT[]       NOT NULL DEFAULT ARRAY[]::TEXT[],
    allowed_dispatch_codes TEXT[]       NOT NULL DEFAULT ARRAY[]::TEXT[],
    default_manager_code   VARCHAR(255),
    source                 VARCHAR(20)  NOT NULL DEFAULT 'CODE'
        CONSTRAINT chk_pm_scenarios_source CHECK (source IN ('CODE', 'API', 'UI')),
    created_at             TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    updated_at             TIMESTAMPTZ  NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_pm_scenarios_app ON pm_scenarios (application_id);
CREATE INDEX IF NOT EXISTS idx_pm_scenarios_app_code ON pm_scenarios (application_code);

CREATE TABLE IF NOT EXISTS pm_managers (
    id               VARCHAR(17)  PRIMARY KEY,
    code             VARCHAR(255) NOT NULL UNIQUE,
    application_id   VARCHAR(17)  NOT NULL,
    application_code VARCHAR(100) NOT NULL,
    application_type VARCHAR(20)  NOT NULL DEFAULT 'APPLICATION'
        CONSTRAINT chk_pm_managers_app_type CHECK (application_type IN ('APPLICATION', 'INTEGRATION')),
    scenario_code    VARCHAR(255),
    availability     VARCHAR(20)  NOT NULL DEFAULT 'GLOBAL'
        CONSTRAINT chk_pm_managers_availability CHECK (availability IN ('GLOBAL', 'CLIENT_SCOPED')),
    scoped_client_ids TEXT[]      NOT NULL DEFAULT ARRAY[]::TEXT[],
    executor_kind    VARCHAR(20)  NOT NULL
        CONSTRAINT chk_pm_managers_executor_kind CHECK (executor_kind IN ('DECLARATIVE', 'FUNCTION', 'REMOTE_HTTP', 'SELF_HOSTED')),
    function_id      VARCHAR(17),
    function_address VARCHAR(255),
    endpoint_path    VARCHAR(255),
    connection_code  VARCHAR(100),
    live_version     INTEGER      NOT NULL DEFAULT 1,
    status           VARCHAR(20)  NOT NULL DEFAULT 'ACTIVE'
        CONSTRAINT chk_pm_managers_status CHECK (status IN ('ACTIVE', 'PAUSED', 'ARCHIVED')),
    name             VARCHAR(255) NOT NULL,
    description      TEXT,
    created_at       TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    updated_at       TIMESTAMPTZ  NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_pm_managers_app ON pm_managers (application_id);
CREATE INDEX IF NOT EXISTS idx_pm_managers_scenario ON pm_managers (scenario_code) WHERE scenario_code IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_pm_managers_function ON pm_managers (function_id) WHERE function_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_pm_managers_status ON pm_managers (status);

CREATE TABLE IF NOT EXISTS pm_versions (
    id               VARCHAR(17) PRIMARY KEY,
    manager_id       VARCHAR(17) NOT NULL,
    version          INTEGER     NOT NULL,
    function_version INTEGER,
    graph            JSONB       NOT NULL,
    mermaid          TEXT        NOT NULL,
    checksum         VARCHAR(64) NOT NULL,
    created_at       TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (manager_id, version)
);

CREATE INDEX IF NOT EXISTS idx_pm_versions_manager ON pm_versions (manager_id, version DESC);

CREATE TABLE IF NOT EXISTS pm_scenario_bindings (
    client_id   VARCHAR(17) NOT NULL,
    scenario_id VARCHAR(17) NOT NULL,
    manager_id  VARCHAR(17) NOT NULL,
    bound_by    TEXT,
    bound_at    TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at  TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (client_id, scenario_id)
);

CREATE INDEX IF NOT EXISTS idx_pm_scenario_bindings_scenario ON pm_scenario_bindings (scenario_id);
CREATE INDEX IF NOT EXISTS idx_pm_scenario_bindings_manager ON pm_scenario_bindings (manager_id);

-- Runtime partitioned tables (monthly on created_at).
CREATE TABLE IF NOT EXISTS pm_instances (
    id                  VARCHAR(17)  NOT NULL,
    created_at          TIMESTAMPTZ  NOT NULL,
    client_id           VARCHAR(17)  NOT NULL,
    manager_id          VARCHAR(17)  NOT NULL,
    manager_code        VARCHAR(255) NOT NULL,
    manager_version     INTEGER      NOT NULL,
    scenario_code       VARCHAR(255),
    status              VARCHAR(16)  NOT NULL
        CONSTRAINT chk_pm_instances_status CHECK (status IN ('ACTIVE', 'COMPLETED', 'CANCELLED', 'FAILED')),
    current_state       VARCHAR(63)  NOT NULL,
    stage               VARCHAR(63),
    state_version       INTEGER      NOT NULL DEFAULT 1,
    transitions         INTEGER      NOT NULL DEFAULT 0,
    correlation_id      TEXT         NOT NULL,
    start_traceparent   TEXT,
    flags               TEXT[]       NOT NULL DEFAULT ARRAY[]::TEXT[],
    data                JSONB,
    attributes          JSONB,
    wake_at             TIMESTAMPTZ,
    deadline_at         TIMESTAMPTZ,
    error_code          VARCHAR(100),
    error_message       TEXT,
    purge_when_finished BOOLEAN      NOT NULL DEFAULT FALSE,
    purged_at           TIMESTAMPTZ,
    updated_at          TIMESTAMPTZ  NOT NULL,
    finished_at         TIMESTAMPTZ,
    PRIMARY KEY (id, created_at)
) PARTITION BY RANGE (created_at);

CREATE INDEX IF NOT EXISTS idx_pm_instances_client_created ON pm_instances (client_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_pm_instances_manager_created ON pm_instances (manager_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_pm_instances_active ON pm_instances (client_id, manager_id, status)
    WHERE status = 'ACTIVE';
CREATE INDEX IF NOT EXISTS idx_pm_instances_scenario_active ON pm_instances (client_id, scenario_code, status)
    WHERE status = 'ACTIVE' AND scenario_code IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_pm_instances_wake ON pm_instances (wake_at)
    WHERE status = 'ACTIVE' AND wake_at IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_pm_instances_correlation ON pm_instances (correlation_id, created_at DESC);

CREATE TABLE IF NOT EXISTS pm_transitions (
    instance_id             VARCHAR(17)  NOT NULL,
    seq                     INTEGER      NOT NULL,
    created_at              TIMESTAMPTZ  NOT NULL,
    client_id               VARCHAR(17)  NOT NULL,
    trigger_kind            VARCHAR(16)  NOT NULL
        CONSTRAINT chk_pm_transitions_trigger_kind CHECK (trigger_kind IN ('EVENT', 'TIMEOUT', 'BARRIER', 'OPERATOR')),
    trigger_event_id        VARCHAR(17),
    trigger_event_type      VARCHAR(255),
    from_state              VARCHAR(63),
    to_state                VARCHAR(63)  NOT NULL,
    outcome                 VARCHAR(24)  NOT NULL,
    issued_dispatch_job_ids TEXT[]       NOT NULL DEFAULT ARRAY[]::TEXT[],
    issued_event_ids        TEXT[]       NOT NULL DEFAULT ARRAY[]::TEXT[],
    bound_keys              JSONB,
    error_code              VARCHAR(100),
    error_message           TEXT,
    actor_id                TEXT,
    started_at              TIMESTAMPTZ  NOT NULL,
    finished_at             TIMESTAMPTZ  NOT NULL,
    duration_ms             BIGINT       NOT NULL DEFAULT 0,
    PRIMARY KEY (instance_id, seq, created_at)
) PARTITION BY RANGE (created_at);

CREATE INDEX IF NOT EXISTS idx_pm_transitions_instance ON pm_transitions (instance_id, seq);

CREATE TABLE IF NOT EXISTS pm_seen_events (
    instance_id VARCHAR(17) NOT NULL,
    event_id    VARCHAR(17) NOT NULL,
    created_at  TIMESTAMPTZ NOT NULL,
    client_id   VARCHAR(17) NOT NULL,
    PRIMARY KEY (instance_id, event_id, created_at)
) PARTITION BY RANGE (created_at);

CREATE INDEX IF NOT EXISTS idx_pm_seen_events_lookup ON pm_seen_events (instance_id, event_id);

-- Active-only correlation table (unpartitioned so uniqueness is enforced globally;
-- rows are deleted atomically when an instance reaches a terminal state).
CREATE TABLE IF NOT EXISTS pm_correlations (
    client_id           VARCHAR(17)  NOT NULL,
    manager_id          VARCHAR(17)  NOT NULL,
    key_name            VARCHAR(63)  NOT NULL,
    key_value           VARCHAR(255) NOT NULL,
    instance_id         VARCHAR(17)  NOT NULL,
    instance_created_at TIMESTAMPTZ  NOT NULL,
    created_at          TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    PRIMARY KEY (client_id, manager_id, key_name, key_value)
);

CREATE INDEX IF NOT EXISTS idx_pm_correlations_instance ON pm_correlations (instance_id);
CREATE INDEX IF NOT EXISTS idx_pm_correlations_client_key ON pm_correlations (client_id, key_name, key_value);

-- +goose StatementBegin
DO $$
DECLARE
    m DATE;
    parent TEXT;
BEGIN
    FOREACH parent IN ARRAY ARRAY['pm_instances', 'pm_transitions', 'pm_seen_events'] LOOP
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
DROP TABLE IF EXISTS pm_correlations;
DROP TABLE IF EXISTS pm_seen_events;
DROP TABLE IF EXISTS pm_transitions;
DROP TABLE IF EXISTS pm_instances;
DROP TABLE IF EXISTS pm_scenario_bindings;
DROP TABLE IF EXISTS pm_versions;
DROP TABLE IF EXISTS pm_managers;
DROP TABLE IF EXISTS pm_scenarios;
