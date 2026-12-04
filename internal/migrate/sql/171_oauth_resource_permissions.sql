-- +goose Up
-- An application declares its own protected resources (docs/mcp-auth-spec.md section 2) with its
-- own service account; the handler confines an application-scoped caller to its own applications.
-- The seeder only inserts a built-in role when it is missing (it never rewrites an existing
-- role's permissions), so existing deployments pick the grant up here, once.
INSERT INTO iam_role_permissions (role_id, permission)
SELECT r.id, 'platform:application-service:resources:sync'
  FROM iam_roles r
 WHERE r.name = 'platform:application-service'
ON CONFLICT DO NOTHING;

-- +goose Down
DELETE FROM iam_role_permissions
 WHERE permission = 'platform:application-service:resources:sync'
   AND role_id IN (SELECT id FROM iam_roles WHERE name = 'platform:application-service');
