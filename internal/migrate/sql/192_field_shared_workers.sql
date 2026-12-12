-- +goose Up
-- Per-application shared field worker accounts (platform-admin opt-in).
--
-- field_shared_worker_apps records each (client, application) where a platform
-- administrator has explicitly allowed shared (non-individual) field worker
-- accounts, together with the required Decision Register reference and audit
-- metadata. Kept separate from field_policy_overrides so client administrators
-- and application service accounts can never enable, modify or clear it.
--
-- field_identities.is_shared marks a shared device account (set at creation
-- only; immutable). Shared accounts require enrolled devices, use a fixed PIN
-- (no forced or self-service PIN change), and have a 24-hour session cap.
--
-- No foreign keys (docs/foreign-keys.md). Cost: one new empty table plus a
-- constant-default boolean column on field_identities (instant in Postgres 11+).
SET LOCAL lock_timeout = '5s';

CREATE TABLE IF NOT EXISTS field_shared_worker_apps (
    client_id      VARCHAR(17)  NOT NULL,
    application_id VARCHAR(17)  NOT NULL,
    decision_ref   VARCHAR(255) NOT NULL CHECK (btrim(decision_ref, E' \t\r\n') <> ''),
    reason         TEXT         NOT NULL DEFAULT '',
    enabled_by     VARCHAR(100) NOT NULL,
    enabled_at     TIMESTAMPTZ  NOT NULL,
    PRIMARY KEY (client_id, application_id)
);

ALTER TABLE field_identities
    ADD COLUMN IF NOT EXISTS is_shared BOOLEAN NOT NULL DEFAULT FALSE;

-- Platform-admin permission: the seeder never rewrites existing roles, so
-- existing deployments receive the permission on platform:admin here once
-- (platform:super-admin holds it through its wildcard).
INSERT INTO iam_role_permissions (role_id, permission)
SELECT r.id, 'platform:iam:field-policy:shared-workers'
  FROM iam_roles r
 WHERE r.name = 'platform:admin'
ON CONFLICT DO NOTHING;

-- +goose Down
SET LOCAL lock_timeout = '5s';
DELETE FROM iam_role_permissions
 WHERE permission = 'platform:iam:field-policy:shared-workers'
   AND role_id IN (SELECT id FROM iam_roles WHERE name = 'platform:admin');
ALTER TABLE field_identities
    DROP COLUMN IF EXISTS is_shared;
DROP TABLE IF EXISTS field_shared_worker_apps;
