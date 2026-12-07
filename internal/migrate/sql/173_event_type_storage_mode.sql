-- +goose Up
-- Event type storage mode: DURABLE (default, persisted to msg_events / msg_dispatch_jobs)
-- or STREAM (ephemeral high-volume telemetry dispatched directly to the queue with zero
-- Postgres/S3 writes on the 2xx happy path; materialized into msg_dispatch_jobs only on
-- first failure or while a target connection or dispatch pool is paused/held).
ALTER TABLE msg_event_types
    ADD COLUMN IF NOT EXISTS storage_mode VARCHAR(16) NOT NULL DEFAULT 'DURABLE'
    CHECK (storage_mode IN ('DURABLE', 'STREAM'));

-- +goose Down
ALTER TABLE msg_event_types DROP COLUMN IF EXISTS storage_mode;
