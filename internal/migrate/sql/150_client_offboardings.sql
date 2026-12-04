-- +goose Up
-- Client lifecycle, offboarding (docs/client-lifecycle-spec.md sections 5 to 7): an operator's
-- decision that one application must have destroyed one client's data by a date, the
-- application's claim, and its report. One row per (client, application, announcement); at most
-- one of a pair is OPEN or CLAIMED. Bounded by the clients that ever left times their
-- applications, so not partitioned; kept for ever, as the platform's record of who reported. No
-- foreign key to tnt_clients or app_applications: the record outlives both.
CREATE TABLE IF NOT EXISTS tnt_client_offboardings (
    id VARCHAR(17) PRIMARY KEY,
    client_id VARCHAR(17) NOT NULL,
    application_id VARCHAR(17) NOT NULL,
    status VARCHAR(16) NOT NULL
        CONSTRAINT chk_tnt_client_offboardings_status CHECK (status IN ('OPEN', 'CLAIMED', 'CANCELLED', 'REPORTED')),
    offboard_date TIMESTAMPTZ NOT NULL,
    announced_at TIMESTAMPTZ NOT NULL,
    announced_by VARCHAR(17),
    cancelled_at TIMESTAMPTZ,
    cancelled_by VARCHAR(17),
    claimed_at TIMESTAMPTZ,
    reported_at TIMESTAMPTZ,
    purge_started_at TIMESTAMPTZ,
    key_destroyed_at TIMESTAMPTZ,
    purged_at TIMESTAMPTZ,
    no_copy_after TIMESTAMPTZ,
    entitlement_removed_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL
);

-- At most one offboarding of a pair is open or claimed.
CREATE UNIQUE INDEX IF NOT EXISTS uq_tnt_client_offboardings_open
    ON tnt_client_offboardings (client_id, application_id)
    WHERE status IN ('OPEN', 'CLAIMED');

-- The operator's list of a client's offboardings, newest first.
CREATE INDEX IF NOT EXISTS idx_tnt_client_offboardings_client
    ON tnt_client_offboardings (client_id, announced_at DESC);

-- The claim and the report are the application's own service account's. The seeder only inserts a
-- built-in role when it is missing, so existing deployments pick the grants up here, once. The
-- operator's permission (platform:admin:client:offboard) is granted to no role: super-admin holds
-- it through its wildcard (decision D6).
INSERT INTO iam_role_permissions (role_id, permission)
SELECT r.id, p.permission
  FROM iam_roles r
 CROSS JOIN (VALUES ('platform:application-service:client-offboarding:claim'),
                    ('platform:application-service:client-offboarding:report')) AS p (permission)
 WHERE r.name = 'platform:application-service'
ON CONFLICT DO NOTHING;

-- +goose Down
DELETE FROM iam_role_permissions
 WHERE permission IN ('platform:application-service:client-offboarding:claim',
                      'platform:application-service:client-offboarding:report')
   AND role_id IN (SELECT id FROM iam_roles WHERE name = 'platform:application-service');
DROP TABLE IF EXISTS tnt_client_offboardings;
