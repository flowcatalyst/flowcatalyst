-- +goose Up
-- A replay of the events a subscription did not receive: an operator picks a
-- subscription and a start time, and the platform raises dispatch jobs for the
-- events that subscription would have received since then and has no job for
-- (internal/stream/replay.go). One row per request; the row is also the
-- worker's saved position, so a restart or a change of leader resumes where it
-- stopped.
--
-- While a replay is PENDING or RUNNING the subscription's deliveries are held
-- (the scheduler's paused-subscription set, internal/platform/scheduler), so the
-- replayed older events are delivered before newer ones.
--
-- The partial unique index is the guard for "one live replay per subscription";
-- the request operation maps its violation to a refusal. The table is a small
-- operator-action table: a request deletes the subscription's finished replays
-- beyond its newest 20 in its own transaction.
--
-- No foreign keys (docs/foreign-keys.md). Cost: a new, small table, empty when
-- created.
SET LOCAL lock_timeout = '5s';

CREATE TABLE IF NOT EXISTS msg_subscription_replays (
    id                  VARCHAR(17)  PRIMARY KEY,
    subscription_id     VARCHAR(17)  NOT NULL,
    client_id           VARCHAR(17),
    from_at             TIMESTAMPTZ  NOT NULL,
    to_at               TIMESTAMPTZ  NOT NULL,
    status              VARCHAR(20)  NOT NULL DEFAULT 'PENDING'
        CONSTRAINT msg_subscription_replays_status_check
        CHECK (status IN ('PENDING', 'RUNNING', 'COMPLETED', 'CANCELLED', 'FAILED')),
    -- The event types to replay, resolved when the replay starts.
    event_types         TEXT[]       NOT NULL DEFAULT '{}',
    -- Events created before this are past the subscription's max age and are
    -- skipped; NULL when the subscription has no max age or it is not later than from_at.
    expired_before      TIMESTAMPTZ,
    -- The saved position: the event type being read and the last event raised
    -- in (created_at, id) order.
    position_type       VARCHAR(200),
    position_created_at TIMESTAMPTZ,
    position_id         VARCHAR(17),
    events_read         BIGINT       NOT NULL DEFAULT 0,
    jobs_created        BIGINT       NOT NULL DEFAULT 0,
    skipped_existing    BIGINT       NOT NULL DEFAULT 0,
    skipped_expired     BIGINT       NOT NULL DEFAULT 0,
    -- Consecutive failed batches; the worker fails the replay after 10.
    failures            INT          NOT NULL DEFAULT 0,
    requested_by        VARCHAR(17),
    created_at          TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    started_at          TIMESTAMPTZ,
    finished_at         TIMESTAMPTZ,
    updated_at          TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    last_error          TEXT
);

CREATE UNIQUE INDEX IF NOT EXISTS msg_subscription_replays_live_uq
    ON msg_subscription_replays (subscription_id)
    WHERE status IN ('PENDING', 'RUNNING');

CREATE INDEX IF NOT EXISTS msg_subscription_replays_sub_created_idx
    ON msg_subscription_replays (subscription_id, created_at DESC);

-- +goose Down
DROP INDEX IF EXISTS msg_subscription_replays_sub_created_idx;
DROP INDEX IF EXISTS msg_subscription_replays_live_uq;
DROP TABLE IF EXISTS msg_subscription_replays;
