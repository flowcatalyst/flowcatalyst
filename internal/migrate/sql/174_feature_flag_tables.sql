-- +goose Up
-- Platform feature flags control plane (docs/contracts/flags.md):
--
--   ffg_flags             — code-declared flag metadata plus operator runtime state
--                           (master kill switch, global default override, global rules, salt).
--   ffg_client_overrides  — per-client value override, sub-rules, and operator lock flag.
--   ffg_app_revisions     — monotonic revision per application, bumped atomically on every
--                           write alongside pg_notify('fc_flags_changed', application_id).
--
-- The permissions are new: the seeder never rewrites an existing role, so existing
-- deployments pick up the grants for platform:application-service, platform:admin,
-- platform:admin-readonly and platform:viewer here, once (super-admin holds them
-- through its wildcard).
--
-- No foreign keys (docs/foreign-keys.md). Cost: three new small tables, empty when
-- created.
SET LOCAL lock_timeout = '5s';

CREATE TABLE IF NOT EXISTS ffg_flags (
    id               VARCHAR(17)  PRIMARY KEY,
    application_id   VARCHAR(17)  NOT NULL,
    key              VARCHAR(100) NOT NULL,
    value_type       VARCHAR(16)  NOT NULL CHECK (value_type IN ('BOOL', 'ENUM')),
    allowed_values   JSONB        NOT NULL DEFAULT '[]'::jsonb,
    code_default     JSONB        NOT NULL,
    description      TEXT         NOT NULL DEFAULT '',
    lifecycle        VARCHAR(20)  NOT NULL DEFAULT 'RELEASE' CHECK (lifecycle IN ('RELEASE', 'EXPERIMENT', 'KILL_SWITCH', 'PERMANENT')),
    governance       VARCHAR(20)  NOT NULL DEFAULT 'OPERATORS_ONLY' CHECK (governance IN ('OPERATORS_ONLY', 'CLIENT_MANAGED')),
    expose_to_client BOOLEAN      NOT NULL DEFAULT FALSE,
    review_after     DATE,
    in_code          BOOLEAN      NOT NULL DEFAULT TRUE,
    killed           BOOLEAN      NOT NULL DEFAULT FALSE,
    default_override JSONB,
    rules            JSONB        NOT NULL DEFAULT '[]'::jsonb,
    salt             VARCHAR(64)  NOT NULL,
    version          BIGINT       NOT NULL DEFAULT 1,
    created_at       TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    updated_at       TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    CONSTRAINT uq_ffg_flags_app_key UNIQUE (application_id, key)
);

CREATE INDEX IF NOT EXISTS idx_ffg_flags_app
    ON ffg_flags (application_id);

CREATE TABLE IF NOT EXISTS ffg_client_overrides (
    id             VARCHAR(17) PRIMARY KEY,
    flag_id        VARCHAR(17) NOT NULL,
    application_id VARCHAR(17) NOT NULL,
    client_id      VARCHAR(17) NOT NULL,
    value          JSONB,
    sub_rules      JSONB       NOT NULL DEFAULT '[]'::jsonb,
    locked         BOOLEAN     NOT NULL DEFAULT FALSE,
    version        BIGINT      NOT NULL DEFAULT 1,
    created_at     TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at     TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CONSTRAINT uq_ffg_client_overrides_flag_client UNIQUE (flag_id, client_id)
);

CREATE INDEX IF NOT EXISTS idx_ffg_client_overrides_app
    ON ffg_client_overrides (application_id);

CREATE INDEX IF NOT EXISTS idx_ffg_client_overrides_client
    ON ffg_client_overrides (client_id);

CREATE INDEX IF NOT EXISTS idx_ffg_client_overrides_flag
    ON ffg_client_overrides (flag_id);

CREATE TABLE IF NOT EXISTS ffg_app_revisions (
    application_id VARCHAR(17) PRIMARY KEY,
    revision       BIGINT      NOT NULL DEFAULT 1,
    updated_at     TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

-- Application service accounts sync declarations, read snapshots/watch streams,
-- and set/delete delegated client overrides (confined to own app + CLIENT_MANAGED + unlocked).
INSERT INTO iam_role_permissions (role_id, permission)
SELECT r.id, p.permission
  FROM iam_roles r
 CROSS JOIN (VALUES
        ('platform:application-service:flags:sync'),
        ('platform:application-service:flags:read'),
        ('platform:application-service:flags:client-override')
      ) AS p(permission)
 WHERE r.name = 'platform:application-service'
ON CONFLICT DO NOTHING;

-- Platform operators view and manage feature flags across applications.
INSERT INTO iam_role_permissions (role_id, permission)
SELECT r.id, p.permission
  FROM iam_roles r
 CROSS JOIN (VALUES
        ('platform:admin:flags:view'),
        ('platform:admin:flags:manage')
      ) AS p(permission)
 WHERE r.name = 'platform:admin'
ON CONFLICT DO NOTHING;

INSERT INTO iam_role_permissions (role_id, permission)
SELECT r.id, 'platform:admin:flags:view'
  FROM iam_roles r
 WHERE r.name IN ('platform:admin-readonly', 'platform:viewer')
ON CONFLICT DO NOTHING;

-- +goose Down
SET LOCAL lock_timeout = '5s';

DELETE FROM iam_role_permissions
 WHERE permission IN (
        'platform:application-service:flags:sync',
        'platform:application-service:flags:read',
        'platform:application-service:flags:client-override',
        'platform:admin:flags:view',
        'platform:admin:flags:manage'
       )
   AND role_id IN (
        SELECT id FROM iam_roles
         WHERE name IN ('platform:application-service', 'platform:admin', 'platform:admin-readonly', 'platform:viewer')
       );

DROP TABLE IF EXISTS ffg_app_revisions;
DROP TABLE IF EXISTS ffg_client_overrides;
DROP TABLE IF EXISTS ffg_flags;
