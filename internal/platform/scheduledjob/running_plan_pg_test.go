//go:build integration

package scheduledjob

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/flowcatalyst/flowcatalyst-go/internal/testpg"
)

// Running reads each job's latest firing from (scheduled_job_id, created_at
// DESC), in index order, under a planned-per-call and under a cached plan. It
// must not read the partial "active" index: that one holds every DELIVERED
// firing a non-tracking job ever had, which is what made the list slow. With
// the page's bounds known, only the partitions inside them are opened.
func TestRunningReadsTheLatestFiringFromTheJobIndex(t *testing.T) {
	ctx := context.Background()
	pool := testpg.Pool(t)
	rows, err := pool.Query(ctx, `SELECT c.relname FROM pg_inherits h JOIN pg_class c ON c.oid = h.inhrelid
	                               WHERE h.inhparent = 'idx_msg_scheduled_job_instances_job'::regclass`)
	require.NoError(t, err)
	jobIndexes, err := pgx.CollectRows(rows, pgx.RowTo[string])
	require.NoError(t, err)
	require.Greater(t, len(jobIndexes), 1, "the table has more than one partition, or pruning proves nothing")

	now := time.Now().UTC()
	since := now.Add(-runningSinceMargin)
	for _, mode := range []string{"force_custom_plan", "force_generic_plan"} {
		t.Run(mode, func(t *testing.T) {
			tx, err := pool.Begin(ctx)
			require.NoError(t, err)
			defer func() { _ = tx.Rollback(ctx) }()
			_, err = tx.Exec(ctx, `SET LOCAL enable_seqscan = off`)
			require.NoError(t, err)
			_, err = tx.Exec(ctx, `SET LOCAL plan_cache_mode = `+mode)
			require.NoError(t, err)
			var raw []byte
			require.NoError(t, tx.QueryRow(ctx, `EXPLAIN (FORMAT JSON) `+runningSQL,
				[]string{"sjb_a", "sjb_b"}, []bool{true, false}, []time.Time{since, since}, since, now).Scan(&raw))
			var used []string
			sorts := false
			var walk func(any)
			walk = func(v any) {
				switch n := v.(type) {
				case map[string]any:
					if name, ok := n["Index Name"].(string); ok {
						used = append(used, name)
					}
					if n["Node Type"] == "Sort" {
						sorts = true
					}
					for _, c := range n {
						walk(c)
					}
				case []any:
					for _, c := range n {
						walk(c)
					}
				}
			}
			var plan any
			require.NoError(t, json.Unmarshal(raw, &plan))
			walk(plan)
			require.NotEmpty(t, used, string(raw))
			for _, name := range used {
				assert.Contains(t, jobIndexes, name, "reads only the (scheduled_job_id, created_at) index")
			}
			assert.False(t, sorts, "the latest firing comes off the index in order, with no sort: %s", raw)
			if mode == "force_custom_plan" {
				// A five-minute window sits in one partition (two across midnight
				// of a partition boundary).
				assert.LessOrEqual(t, len(used), 2, "partitions outside the bounds are pruned: %s", raw)
			}
		})
	}
}
