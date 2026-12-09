-- +goose Up
-- Fill msg_event_types_seen (177) from the events already projected.
--
-- Cost: ONE read of msg_events_read, every retained partition, grouped: the
-- same read the facet DISTINCT made on each cold page load, made here once.
-- It takes ACCESS SHARE on msg_events_read only, so the projection and the
-- lists keep running while it reads; it writes only the new, small table.
-- Duration follows the size of msg_events_read (seconds for millions of rows).
--
-- An event projected by a still-running older version after this read's
-- snapshot is not in it; its pair is recorded when its next event is
-- projected. Idempotent: a pair already recorded keeps the later day.
INSERT INTO msg_event_types_seen (type, client_id, last_seen_on)
SELECT type, COALESCE(client_id, ''), (max(created_at) AT TIME ZONE 'UTC')::date
  FROM msg_events_read
 GROUP BY 1, 2
ON CONFLICT (type, client_id) DO UPDATE
   SET last_seen_on = GREATEST(msg_event_types_seen.last_seen_on, EXCLUDED.last_seen_on);

-- +goose Down
DELETE FROM msg_event_types_seen;
