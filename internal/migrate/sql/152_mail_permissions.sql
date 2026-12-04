-- +goose Up
-- Mail grants for applications (docs/mail-spec.md section 10): each application delivers its own
-- MAIL rows and syncs its own mail types with its own service account. The handlers confine an
-- application-scoped caller to its own applications' types and to the clients those applications
-- serve. The seeder only inserts a built-in role when it is missing (it never rewrites an existing
-- role's permissions), so existing deployments pick the grants up here, once.
INSERT INTO iam_role_permissions (role_id, permission)
SELECT r.id, p.permission
  FROM iam_roles r
 CROSS JOIN (VALUES
        ('platform:messaging:batch:mail-write'),
        ('platform:application-service:mail-types:sync')
      ) AS p(permission)
 WHERE r.name = 'platform:application-service'
ON CONFLICT DO NOTHING;

-- +goose Down
DELETE FROM iam_role_permissions
 WHERE permission IN (
        'platform:messaging:batch:mail-write',
        'platform:application-service:mail-types:sync')
   AND role_id IN (SELECT id FROM iam_roles WHERE name = 'platform:application-service');
