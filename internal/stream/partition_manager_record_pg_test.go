//go:build integration

package stream

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/flowcatalyst/flowcatalyst-go/internal/testpg"
)

type passRow struct {
	Granularity                              string
	Retention, Ahead, Tick, Created, Dropped int
	OK                                       bool
	Error                                    *string
	EndedAt                                  time.Time
}

func readPasses(t *testing.T, pool *pgxpool.Pool) map[string]passRow {
	t.Helper()
	rows, err := pool.Query(context.Background(),
		`SELECT table_name, granularity, retention_days, ahead, tick_seconds, ended_at, ok, error, created, dropped FROM app_partition_passes`)
	require.NoError(t, err)
	defer rows.Close()
	out := map[string]passRow{}
	for rows.Next() {
		var name string
		var r passRow
		require.NoError(t, rows.Scan(&name, &r.Granularity, &r.Retention, &r.Ahead, &r.Tick, &r.EndedAt, &r.OK, &r.Error, &r.Created, &r.Dropped))
		out[name] = r
	}
	require.NoError(t, rows.Err())
	return out
}

func partitionCounts(t *testing.T, pool *pgxpool.Pool) map[string]int {
	t.Helper()
	out := map[string]int{}
	for _, parent := range PartitionedTables {
		var n int
		require.NoError(t, pool.QueryRow(context.Background(), `
			SELECT count(*) FROM pg_inherits i JOIN pg_class p ON p.oid = i.inhparent WHERE p.relname = $1`, parent).Scan(&n))
		out[parent] = n
	}
	return out
}

// Every pass leaves one row per managed table: the retention that table really gets (the global,
// scheduled-job, usage and mail windows differ), the manager's settings, and how many partitions
// were new. A second pass over the same state creates nothing, and says so.
func TestPartitionManager_RecordsEachPass(t *testing.T) {
	ctx := context.Background()
	pool := testpg.ScratchDB(t, "pm_record")
	m := NewPartitionManager(pool)
	m.Config = PartitionManagerConfig{
		MonthsForward: 6, RetentionDays: 91, TickInterval: 6 * time.Hour,
		ScheduledJobRetentionDays: 31, UsageRetentionDays: 130, MailRetentionDays: 210,
	}
	before := partitionCounts(t, pool)

	_, _, err := m.pass(ctx)
	require.NoError(t, err)
	after := partitionCounts(t, pool)

	first := readPasses(t, pool)
	require.Len(t, first, len(PartitionedTables), "one row per managed table")
	wantRetention := map[string]int{
		"msg_events": 91, "msg_dispatch_jobs": 91, "msg_payloads": 91, // global
		"msg_scheduled_job_instances": 31, "msg_scheduled_job_instance_logs": 31, // scheduled-job history
		"usage_entries": 130, "usage_counters": 130, // usage
		"mail_messages": 210, "mail_deliveries": 210, // mail
	}
	for _, parent := range PartitionedTables {
		r, ok := first[parent]
		require.True(t, ok, parent)
		assert.Equal(t, "MONTH", r.Granularity, parent)
		assert.Equal(t, m.cfg().retentionFor(parent), r.Retention, parent)
		assert.Equal(t, 6, r.Ahead, parent)
		assert.Equal(t, 6*3600, r.Tick, parent)
		assert.True(t, r.OK, parent)
		assert.Nil(t, r.Error, parent)
		assert.Equal(t, after[parent]-before[parent]+r.Dropped, r.Created, "created is the partitions that were new: "+parent)
		assert.WithinDuration(t, time.Now().UTC(), r.EndedAt, time.Minute, parent)
	}
	for parent, days := range wantRetention {
		assert.Equal(t, days, first[parent].Retention, parent)
	}
	// Migrations leave this month and three more; six ahead adds three. The usage tables are also
	// kept back to their cutoff, so they add the months behind as well.
	assert.Equal(t, 3, first["msg_events"].Created)
	assert.Greater(t, first["usage_entries"].Created, 3)

	_, _, err = m.pass(ctx)
	require.NoError(t, err)
	for parent, r := range readPasses(t, pool) {
		assert.Zero(t, r.Created, "a second pass finds every partition: "+parent)
		assert.Zero(t, r.Dropped, parent)
		assert.True(t, r.OK, parent)
		assert.False(t, r.EndedAt.Before(first[parent].EndedAt), parent)
	}
	assert.Equal(t, after, partitionCounts(t, pool))
}

// A table that fails records its error and the others still record theirs; the pass itself goes on.
func TestPartitionManager_RecordsAFailingTable(t *testing.T) {
	ctx := context.Background()
	pool := testpg.ScratchDB(t, "pm_record_fail")
	now := time.Now().UTC()
	current := "msg_events_" + monthStart(now, 0).Format("2006_01")
	// The month's partition under another name: creating it under its own name now overlaps.
	_, err := pool.Exec(ctx, fmt.Sprintf(`DROP TABLE %s`, current))
	require.NoError(t, err)
	_, err = pool.Exec(ctx, fmt.Sprintf(`CREATE TABLE msg_events_renamed PARTITION OF msg_events FOR VALUES FROM ('%s') TO ('%s')`,
		monthStart(now, 0).Format("2006-01-02"), monthStart(now, 1).Format("2006-01-02")))
	require.NoError(t, err)

	m := NewPartitionManager(pool)
	_, _, err = m.pass(ctx)
	require.NoError(t, err, "a table's failure does not fail the pass")

	rows := readPasses(t, pool)
	require.Len(t, rows, len(PartitionedTables))
	bad := rows["msg_events"]
	assert.False(t, bad.OK)
	require.NotNil(t, bad.Error)
	assert.Contains(t, *bad.Error, current)
	for parent, r := range rows {
		if parent != "msg_events" {
			assert.True(t, r.OK, parent)
			assert.Nil(t, r.Error, parent)
		}
	}
}

// The record is a convenience for the console: losing it must not stop the manager.
func TestPartitionManager_PassSurvivesALostRecordTable(t *testing.T) {
	ctx := context.Background()
	pool := testpg.ScratchDB(t, "pm_record_lost")
	_, err := pool.Exec(ctx, `DROP TABLE app_partition_passes`)
	require.NoError(t, err)

	m := NewPartitionManager(pool)
	m.Config = PartitionManagerConfig{MonthsForward: 5}
	created, _, err := m.pass(ctx)
	require.NoError(t, err)
	assert.Positive(t, created, "the partitions were still created")
}
