//go:build integration

package migrate_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/flowcatalyst/flowcatalyst-go/internal/migrate"
	"github.com/flowcatalyst/flowcatalyst-go/internal/testpg"
)

// Migration 136 (the framework's push V0002 and the partition manager's tables) on a database whose
// log of migration 104 holds rows: the head row takes the highest id, the rows are not copied, the
// log is partitioned by day with no partition (the gateway's partition manager makes them), no
// other index and the check that refuses an id at or below the old highest, and goose sent the DO
// block whole. The partition manager's tables exist in their final shape.
func TestMigration136_PushLogPartitioned(t *testing.T) {
	ctx := context.Background()
	p := emptyDB(t, "mig136_push_log")
	require.NoError(t, migrate.UpTo(ctx, p, 135))
	_, err := p.Exec(ctx, `INSERT INTO fw_push_log (id, topic, type, client, data, logged_at)
		VALUES (1, 'a:b', 't.x', NULL, '{}', now()), (2, 'a:b', 't.x', 'clt_1', '{}', now()), (7, 'a:b', 't.x', NULL, '{}', now())`)
	require.NoError(t, err)

	require.NoError(t, migrate.Run(ctx, p))

	var lastID, trimmedID int64
	require.NoError(t, p.QueryRow(ctx, `SELECT last_id, trimmed_id FROM fw_push_log_head`).Scan(&lastID, &trimmedID))
	assert.Equal(t, int64(7), lastID, "the ids go on from the old table's highest")
	assert.Zero(t, trimmedID)
	var rows, heads, parts, indexes int
	require.NoError(t, p.QueryRow(ctx, `SELECT count(*) FROM fw_push_log`).Scan(&rows))
	assert.Zero(t, rows, "the old rows are not copied")
	require.NoError(t, p.QueryRow(ctx, `SELECT count(*) FROM fw_push_log_head`).Scan(&heads))
	assert.Equal(t, 1, heads)
	assert.True(t, exists(t, p, `EXISTS (SELECT 1 FROM pg_partitioned_table pt JOIN pg_class c ON c.oid = pt.partrelid
		WHERE c.relname = 'fw_push_log' AND pt.partstrat = 'r')`), "partitioned by range")
	require.NoError(t, p.QueryRow(ctx, `SELECT count(*) FROM pg_inherits i JOIN pg_class c ON c.oid = i.inhparent
		WHERE c.relname = 'fw_push_log'`).Scan(&parts))
	assert.Zero(t, parts, "no partition and no DEFAULT partition")
	require.NoError(t, p.QueryRow(ctx, `SELECT count(*) FROM pg_indexes WHERE tablename = 'fw_push_log'`).Scan(&indexes))
	assert.Equal(t, 1, indexes, "the primary key only")
	var check string
	require.NoError(t, p.QueryRow(ctx, `SELECT pg_get_constraintdef(oid) FROM pg_constraint
		WHERE conname = 'fw_push_log_id_after_migration'`).Scan(&check))
	assert.Equal(t, "CHECK ((id > 7))", check)

	assert.True(t, hasTable(t, p, "fw_partition_archives"))
	assert.True(t, hasColumn(t, p, "fw_partition_passes", "pass_trigger"))
	assert.True(t, hasColumn(t, p, "fw_partition_passes", "actor"))
	require.NoError(t, migrate.Run(ctx, p), "second boot is a no-op")
}

// On a database migrated from nothing the check reads id > 0.
func TestMigration136_FreshDatabase(t *testing.T) {
	ctx := context.Background()
	p := testpg.Pool(t)
	var check string
	require.NoError(t, p.QueryRow(ctx, `SELECT pg_get_constraintdef(oid) FROM pg_constraint
		WHERE conname = 'fw_push_log_id_after_migration'`).Scan(&check))
	assert.Equal(t, "CHECK ((id > 0))", check)
}
