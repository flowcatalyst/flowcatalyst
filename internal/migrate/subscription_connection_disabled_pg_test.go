//go:build integration

package migrate_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/flowcatalyst/flowcatalyst-go/internal/testpg"
)

// Migration 187 lets a subscription and a connection be DISABLED (and
// nothing else new); 188 turns every PAUSED subscription DISABLED, so a
// subscription that made no jobs before the upgrade makes none after it
// (owner's ruling 2026-12-10). Connections keep PAUSED. The scratch database
// is fully migrated, so the rows are put back to PAUSED and 188 re-run.
func TestMigration187And188_PausedSubscriptionsBecomeDisabled(t *testing.T) {
	ctx := context.Background()
	pool := testpg.ScratchDB(t, "mig188")

	put := func(id, status string) {
		_, err := pool.Exec(ctx,
			`INSERT INTO msg_subscriptions (id, code, name, target, status, mode, source)
			 VALUES ($1, $1, $1, 'https://mig188.test/hook', $2, 'IMMEDIATE', 'UI')`, id, status)
		require.NoError(t, err)
	}
	put("sub_mig188active1", "ACTIVE")
	put("sub_mig188paused1", "PAUSED")
	put("sub_mig188disabl1", "DISABLED")
	_, err := pool.Exec(ctx,
		`INSERT INTO msg_connections (id, code, name, status, service_account_id)
		 VALUES ('con_mig188paused1', 'mig188-paused', 'P', 'PAUSED', 'sac_mig188'),
		        ('con_mig188disabl1', 'mig188-disabled', 'D', 'DISABLED', 'sac_mig188')`)
	require.NoError(t, err, "187: a connection may be DISABLED")

	_, err = pool.Exec(ctx, upSection(t, "188_paused_subscriptions_disabled.sql"))
	require.NoError(t, err)

	status := func(table, id string) string {
		var s string
		require.NoError(t, pool.QueryRow(ctx, `SELECT status FROM `+table+` WHERE id = $1`, id).Scan(&s))
		return s
	}
	assert.Equal(t, "ACTIVE", status("msg_subscriptions", "sub_mig188active1"))
	assert.Equal(t, "DISABLED", status("msg_subscriptions", "sub_mig188paused1"), "a PAUSED subscription made no jobs: it is DISABLED now")
	assert.Equal(t, "DISABLED", status("msg_subscriptions", "sub_mig188disabl1"))
	assert.Equal(t, "PAUSED", status("msg_connections", "con_mig188paused1"), "a connection's PAUSED keeps its meaning")

	_, err = pool.Exec(ctx, `UPDATE msg_subscriptions SET status = 'OFF' WHERE id = 'sub_mig188active1'`)
	require.Error(t, err, "the check still refuses an unknown status")
	_, err = pool.Exec(ctx, `UPDATE msg_connections SET status = 'OFF' WHERE id = 'con_mig188paused1'`)
	require.Error(t, err, "the check still refuses an unknown status")
}
