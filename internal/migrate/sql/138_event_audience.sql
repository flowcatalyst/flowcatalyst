-- +goose Up
-- An event addressed to one application (docs/client-lifecycle-spec.md section 4.3): the client
-- lifecycle's announcement, platform:lifecycle:client:changed, is delivered only to the
-- subscriptions of the application it names. The fan-out gives an event with an audience only to
-- subscriptions whose application_code equals it; an event without one is matched as before.
--
-- Cost (docs/large-table-schema-changes.md): msg_events is large and partitioned. Adding a
-- nullable column with no default is a catalogue change on the parent and every partition: no
-- table rewrite, no scan, an ACCESS EXCLUSIVE lock held for milliseconds. The lock timeout makes
-- the migration fail fast, to be run again at a quiet moment, rather than queue behind a long
-- query and block the event writes behind itself. Existing rows read NULL (no audience).
SET LOCAL lock_timeout = '5s';
ALTER TABLE msg_events ADD COLUMN IF NOT EXISTS audience_application_code VARCHAR(100);

-- +goose Down
SET LOCAL lock_timeout = '5s';
ALTER TABLE msg_events DROP COLUMN IF EXISTS audience_application_code;
