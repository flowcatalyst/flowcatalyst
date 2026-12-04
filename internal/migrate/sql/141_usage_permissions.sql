-- +goose Up
-- Metering grants for applications (docs/metering-spec.md section 7): each application delivers its
-- own USAGE rows, syncs its own meters, checks its clients' quotas and reads the statements of the
-- clients it serves, all with its own service account. The handlers confine an application-scoped
-- caller to its own applications' meters and to the clients those applications serve. The seeder
-- only inserts a built-in role when it is missing (it never rewrites an existing role's
-- permissions), so existing deployments pick the grants up here, once.
INSERT INTO iam_role_permissions (role_id, permission)
SELECT r.id, p.permission
  FROM iam_roles r
 CROSS JOIN (VALUES
        ('platform:messaging:batch:usage-write'),
        ('platform:application-service:meters:sync'),
        ('platform:application-service:usage:check'),
        ('platform:application-service:usage:view')
      ) AS p(permission)
 WHERE r.name = 'platform:application-service'
ON CONFLICT DO NOTHING;

-- +goose Down
DELETE FROM iam_role_permissions
 WHERE permission IN (
        'platform:messaging:batch:usage-write',
        'platform:application-service:meters:sync',
        'platform:application-service:usage:check',
        'platform:application-service:usage:view')
   AND role_id IN (SELECT id FROM iam_roles WHERE name = 'platform:application-service');
