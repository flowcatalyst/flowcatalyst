//go:build integration

package migrate_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/flowcatalyst/flowcatalyst-go/internal/testpg"
)

// Migration 192: field_shared_worker_apps enforces non-blank decision_ref and
// unique (client_id, application_id); field_identities gains is_shared DEFAULT FALSE.
func TestMigration192_FieldSharedWorkers(t *testing.T) {
	ctx := context.Background()
	pool := testpg.ScratchDB(t, "mig192")

	_, err := pool.Exec(ctx, `INSERT INTO field_shared_worker_apps
		(client_id, application_id, decision_ref, reason, enabled_by, enabled_at)
		VALUES ('clt_mig192', 'app_mig192', 'DEC-2026-001', 'Approved exception', 'prn_mig192', NOW())`)
	require.NoError(t, err)

	// Duplicate (client_id, application_id) refused.
	_, err = pool.Exec(ctx, `INSERT INTO field_shared_worker_apps
		(client_id, application_id, decision_ref, enabled_by, enabled_at)
		VALUES ('clt_mig192', 'app_mig192', 'DEC-2026-002', 'prn_mig192', NOW())`)
	assert.Error(t, err)

	// Blank or whitespace-only decision_ref refused by CHECK constraint.
	for _, bad := range []string{"", "   ", "\t\n"} {
		_, err = pool.Exec(ctx, `INSERT INTO field_shared_worker_apps
			(client_id, application_id, decision_ref, enabled_by, enabled_at)
			VALUES ('clt_mig192', 'app_mig192_bad', $1, 'prn_mig192', NOW())`, bad)
		assert.Error(t, err, "blank decision_ref %q must be rejected", bad)
	}

	// field_identities.is_shared defaults to FALSE.
	var colDefault string
	var nullable string
	require.NoError(t, pool.QueryRow(ctx, `SELECT column_default, is_nullable FROM information_schema.columns
		WHERE table_name = 'field_identities' AND column_name = 'is_shared'`).Scan(&colDefault, &nullable))
	assert.Equal(t, "NO", nullable)
	assert.Equal(t, "false", colDefault)
}

// Migration 192 grants platform:iam:field-policy:shared-workers to
// platform:admin only, idempotently.
func TestMigration192_SharedWorkersPermission(t *testing.T) {
	ctx := context.Background()
	pool := testpg.ScratchDB(t, "mig192p")
	const perm = "platform:iam:field-policy:shared-workers"
	_, err := pool.Exec(ctx, `INSERT INTO iam_roles (id, name, display_name) VALUES
		('rol_mig192r00001', 'platform:admin', 'Platform Admin'),
		('rol_mig192r00002', 'platform:field-administrator', 'Field Administrator')
		ON CONFLICT (name) DO NOTHING`)
	require.NoError(t, err)
	up := upSection(t, "192_field_shared_workers.sql")
	for range 2 {
		_, err = pool.Exec(ctx, up)
		require.NoError(t, err)
	}
	count := func(role string) int {
		var n int
		require.NoError(t, pool.QueryRow(ctx, `SELECT COUNT(*) FROM iam_role_permissions p JOIN iam_roles r ON r.id = p.role_id
			WHERE r.name = $1 AND p.permission = $2`, role, perm).Scan(&n))
		return n
	}
	assert.Equal(t, 1, count("platform:admin"))
	assert.Equal(t, 0, count("platform:field-administrator"))
}
