-- +goose Up
-- An application no longer subscribes to the platform's own events (docs/client-lifecycle-spec.md
-- section 4.5, decision D9, the owner's ruling of 2026-12-04). Until now an application could sync a
-- subscription to platform:admin:client:* and receive every client's events, with names, suspension
-- reasons and notes. From this release the subscription sync and a function's wiring refuse such a
-- binding (400 PLATFORM_EVENT_TYPE_NOT_SUBSCRIBABLE) and the fan-out does not deliver it; this removes
-- the bindings that exist.
--
-- A binding is removed when its subscription has an application code other than the platform's own
-- (made by the sync or by a function), its pattern's first segment is `platform` (a wildcard such as
-- platform:admin:client:* included), and it is not one of the codes an application may bind (the
-- list in internal/platform/platformevents). A subscription with no application code (made in the
-- console by an operator) is not touched. Removed bindings are moved to
-- msg_subscription_event_types_archive with archived_reason '139_platform_event_type_not_subscribable',
-- which is the report an operator reads:
--
--   SELECT s.application_code, s.code, a.event_type_code, a.archived_at
--     FROM msg_subscription_event_types_archive a JOIN msg_subscriptions s ON s.id = a.subscription_id
--    WHERE a.archived_reason = '139_platform_event_type_not_subscribable';
--
-- The counts are also raised as a NOTICE. A subscription left with no binding matches nothing.
-- Stored events and dispatch jobs are not touched. Idempotent: once moved, nothing matches.
CREATE TABLE IF NOT EXISTS msg_subscription_event_types_archive (
    id INTEGER NOT NULL,
    subscription_id VARCHAR(17) NOT NULL,
    event_type_id VARCHAR(17),
    event_type_code VARCHAR(255) NOT NULL,
    spec_version VARCHAR(50),
    archived_reason VARCHAR(100) NOT NULL,
    archived_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_msg_sub_event_types_archive_subscription
    ON msg_subscription_event_types_archive (subscription_id);

-- +goose StatementBegin
DO $$
DECLARE
    moved_bindings bigint;
    subscriptions  bigint;
    applications   bigint;
BEGIN
    WITH moved AS (
        DELETE FROM msg_subscription_event_types b
         USING msg_subscriptions s
         WHERE s.id = b.subscription_id
           AND s.application_code IS NOT NULL
           AND s.application_code <> 'platform'
           AND split_part(btrim(b.event_type_code), ':', 1) = 'platform'
           AND btrim(b.event_type_code) NOT IN (
                'platform:lifecycle:client:changed',
                'platform:iam:field-worker:suspended',
                'platform:iam:field-device:revoked',
                'platform:iam:field-session:revoked',
                'platform:mail:delivery:sent',
                'platform:mail:delivery:delivered',
                'platform:mail:delivery:bounced',
                'platform:mail:delivery:complained',
                'platform:mail:delivery:dropped',
                'platform:mail:type:paused',
                'platform:mail:type:resumed')
        RETURNING b.id, b.subscription_id, b.event_type_id, b.event_type_code, b.spec_version, s.application_code),
         archived AS (
        INSERT INTO msg_subscription_event_types_archive
            (id, subscription_id, event_type_id, event_type_code, spec_version, archived_reason)
        SELECT id, subscription_id, event_type_id, event_type_code, spec_version,
               '139_platform_event_type_not_subscribable'
          FROM moved
        RETURNING subscription_id)
    SELECT count(*), count(DISTINCT m.subscription_id), count(DISTINCT m.application_code)
      INTO moved_bindings, subscriptions, applications
      FROM moved m;

    RAISE NOTICE 'Migration 139: removed % binding(s) to the platform''s events from % subscription(s) of % application(s); they are in msg_subscription_event_types_archive with archived_reason 139_platform_event_type_not_subscribable',
        moved_bindings, subscriptions, applications;
END $$;
-- +goose StatementEnd

-- +goose Down
-- Puts the removed bindings back under their original ids. The archive table stays: 071 owns it.
INSERT INTO msg_subscription_event_types
    (id, subscription_id, event_type_id, event_type_code, spec_version)
SELECT a.id, a.subscription_id, a.event_type_id, a.event_type_code, a.spec_version
  FROM msg_subscription_event_types_archive a
 WHERE a.archived_reason = '139_platform_event_type_not_subscribable'
   AND NOT EXISTS (SELECT 1 FROM msg_subscription_event_types b WHERE b.id = a.id);

DELETE FROM msg_subscription_event_types_archive
 WHERE archived_reason = '139_platform_event_type_not_subscribable';
