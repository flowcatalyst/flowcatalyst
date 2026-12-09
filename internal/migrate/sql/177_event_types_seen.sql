-- +goose Up
-- The event types seen per client: one row per (type, client) pair that has
-- events, with the last day one was seen. The answer to "which event types,
-- applications, subdomains and aggregates can this caller filter by" (the
-- /ui events page's facets and GET /api/events/filter-options).
--
-- Those were read with SELECT DISTINCT over msg_events_read: every retained
-- partition, on every cold read, growing with the table, and with no index
-- that could answer it for a client-scoped caller. This table holds a few
-- hundred rows whatever the event volume.
--
-- Written by the event projection in the transaction that writes
-- msg_events_read (internal/stream/events.go), and only when a pair is new or
-- has not been seen yet that day, so the projection's steady state adds one
-- primary-key probe per pair in the batch and no write. Pruned by the
-- partition manager once the pair's last event has left with its partition.
--
-- client_id is '' for an event with no client (as msg_dispatch_job_keys
-- does), so the pair is a plain primary key. application, subdomain and
-- aggregate are the segments of type, derived on read.
--
-- No foreign keys (docs/foreign-keys.md). Cost: a new, small table, empty when
-- created; 178 fills it.
SET LOCAL lock_timeout = '5s';

CREATE TABLE IF NOT EXISTS msg_event_types_seen (
    type         VARCHAR(200) NOT NULL,
    client_id    VARCHAR(17)  NOT NULL DEFAULT '',
    last_seen_on DATE         NOT NULL,
    PRIMARY KEY (type, client_id)
);

-- +goose Down
DROP TABLE IF EXISTS msg_event_types_seen;
