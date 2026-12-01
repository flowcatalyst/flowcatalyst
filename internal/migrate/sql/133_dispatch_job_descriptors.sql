-- +goose Up
-- The dispatch job descriptor catalogue: a display name per dispatch job code,
-- so the console names a direct job (one an application raised without a
-- subscription) without the name being repeated on every job row.
--
-- The console hydrates a job's name when it shows it, one batched lookup per
-- page: a job raised by a subscription shows the subscription's name, any
-- other job the catalogue's name for its code, then the descriptor stored on
-- the row (older jobs, and jobs whose sender still sends one), then its code.
-- Nothing reads this table on the write path.
--
-- code is the four-segment application:subdomain:aggregate:action code the
-- jobs carry; application_code is its first segment, kept for the
-- application filter and for confining an application-scoped caller.
--
-- The permissions are new: the seeder never rewrites an existing role, so the
-- built-in Messaging Administrator and Platform Viewer roles of an existing
-- deployment get them here, once (super-admin holds them through its
-- wildcard).
--
-- No foreign keys (docs/foreign-keys.md). Cost: a new, small table, empty when
-- created.
SET LOCAL lock_timeout = '5s';

CREATE TABLE IF NOT EXISTS msg_dispatch_job_descriptors (
    id               VARCHAR(17)  PRIMARY KEY,
    code             VARCHAR(200) NOT NULL,
    application_code VARCHAR(100) NOT NULL,
    name             VARCHAR(255) NOT NULL,
    description      TEXT,
    created_at       TIMESTAMPTZ  NOT NULL,
    updated_at       TIMESTAMPTZ  NOT NULL,
    CONSTRAINT uq_msg_dispatch_job_descriptors_code UNIQUE (code)
);

CREATE INDEX IF NOT EXISTS idx_msg_dispatch_job_descriptors_application
    ON msg_dispatch_job_descriptors (application_code);

INSERT INTO iam_role_permissions (role_id, permission)
SELECT r.id, p.permission
  FROM iam_roles r
 CROSS JOIN (VALUES ('platform:messaging:dispatch-job-descriptor:view'),
                    ('platform:messaging:dispatch-job-descriptor:create'),
                    ('platform:messaging:dispatch-job-descriptor:update'),
                    ('platform:messaging:dispatch-job-descriptor:delete')) AS p(permission)
 WHERE r.name = 'platform:messaging-admin'
ON CONFLICT DO NOTHING;

INSERT INTO iam_role_permissions (role_id, permission)
SELECT r.id, 'platform:messaging:dispatch-job-descriptor:view'
  FROM iam_roles r
 WHERE r.name = 'platform:viewer'
ON CONFLICT DO NOTHING;

-- +goose Down
SET LOCAL lock_timeout = '5s';
DELETE FROM iam_role_permissions
 WHERE permission LIKE 'platform:messaging:dispatch-job-descriptor:%'
   AND role_id IN (SELECT id FROM iam_roles WHERE name IN ('platform:messaging-admin', 'platform:viewer'));
DROP TABLE IF EXISTS msg_dispatch_job_descriptors;
