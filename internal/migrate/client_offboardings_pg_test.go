//go:build integration

package migrate_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/flowcatalyst/flowcatalyst-go/internal/testpg"
)

// Migration 150 (docs/client-lifecycle-spec.md sections 5 and 6): the claim
// and the report are granted to the existing application-service role and to
// no other, once; at most one offboarding of a pair is open or claimed, while
// closed ones of the pair may be many. Down removes both.
func TestMigration150_OffboardingsTableAndGrants(t *testing.T) {
	ctx := context.Background()
	pool := testpg.ScratchDB(t, "mig150")

	up := upSection(t, "150_client_offboardings.sql")
	_, err := pool.Exec(ctx, up)
	require.NoError(t, err, "idempotent: run again over the migrated database")

	perms := func(role string) []string {
		rows, err := pool.Query(ctx, `SELECT p.permission FROM iam_role_permissions p JOIN iam_roles r ON r.id = p.role_id
			WHERE r.name = $1 AND p.permission LIKE '%client-offboarding%' OR (r.name = $1 AND p.permission LIKE '%:offboard')
			ORDER BY p.permission`, role)
		require.NoError(t, err)
		defer rows.Close()
		var out []string
		for rows.Next() {
			var p string
			require.NoError(t, rows.Scan(&p))
			out = append(out, p)
		}
		return out
	}
	for _, r := range [][2]string{{"rol_m150svc00001", "platform:application-service"}, {"rol_m150adm00001", "platform:admin"}} {
		_, err := pool.Exec(ctx, `INSERT INTO iam_roles (id, name, display_name) VALUES ($1, $2, $2) ON CONFLICT (name) DO NOTHING`, r[0], r[1])
		require.NoError(t, err)
	}
	_, err = pool.Exec(ctx, up)
	require.NoError(t, err)
	assert.Equal(t, []string{
		"platform:application-service:client-offboarding:claim",
		"platform:application-service:client-offboarding:report",
	}, perms("platform:application-service"))
	assert.Empty(t, perms("platform:admin"), "no other role is granted anything, the operator's permission included (D6)")

	insert := func(id, status string) error {
		_, err := pool.Exec(ctx, `INSERT INTO tnt_client_offboardings
			(id, client_id, application_id, status, offboard_date, announced_at, created_at, updated_at)
			VALUES ($1, 'clt_m1500000001', 'app_m1500000001', $2, now(), now(), now(), now())`, id, status)
		return err
	}
	require.NoError(t, insert("cof_m1500000001", "CANCELLED"))
	require.NoError(t, insert("cof_m1500000002", "REPORTED"))
	require.NoError(t, insert("cof_m1500000003", "OPEN"))
	assert.ErrorContains(t, insert("cof_m1500000004", "CLAIMED"), "uq_tnt_client_offboardings_open",
		"a second open or claimed offboarding of the pair is refused")
	assert.ErrorContains(t, insert("cof_m1500000005", "DONE"), "chk_tnt_client_offboardings_status")

	_, err = pool.Exec(ctx, downSection(t, "150_client_offboardings.sql"))
	require.NoError(t, err)
	assert.Empty(t, perms("platform:application-service"))
	var exists bool
	require.NoError(t, pool.QueryRow(ctx, `SELECT to_regclass('tnt_client_offboardings') IS NOT NULL`).Scan(&exists))
	assert.False(t, exists)
}
