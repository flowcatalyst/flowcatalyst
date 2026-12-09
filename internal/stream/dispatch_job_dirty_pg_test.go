//go:build integration

package stream

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/searchkey"
)

func readStatus(t *testing.T, pool *pgxpool.Pool, id string) string {
	t.Helper()
	var s string
	require.NoError(t, pool.QueryRow(context.Background(),
		`SELECT status FROM msg_dispatch_jobs_read WHERE id = $1`, id).Scan(&s))
	return s
}

// A status change whose updated_at is EARLIER than the time the job was last
// projected is still projected. That is what happens when the change's clock
// (the application server's, read before its UPDATE is sent) is behind the
// database's, or when the change waited on the projection's row lock: under
// the old rule (updated_at > projected_at, projected_at = NOW()) the job stayed
// PROCESSING in the list for good while the write table had it COMPLETED.
func TestDispatchJobProjection_ProjectsAChangeStampedBeforeTheLastProjection(t *testing.T) {
	ctx := context.Background()
	pool := keyDB(t, "dirty")
	cache := searchkey.NewCache(pool, nil)
	keyJob(t, pool, "0DIRTYJOB0001", "acme:shop:order:placed", nil, "[]")
	_, err := pool.Exec(ctx, `UPDATE msg_dispatch_jobs SET status = 'PROCESSING', updated_at = now() WHERE id = '0DIRTYJOB0001'`)
	require.NoError(t, err)
	projectJobs(t, pool, cache)
	require.Equal(t, "PROCESSING", readStatus(t, pool, "0DIRTYJOB0001"))

	// The completion carries a time one second before the projection ran.
	_, err = pool.Exec(ctx, `UPDATE msg_dispatch_jobs SET status = 'COMPLETED', updated_at = now() - interval '1 second'
	                          WHERE id = '0DIRTYJOB0001'`)
	require.NoError(t, err)
	projectJobs(t, pool, cache)
	assert.Equal(t, "COMPLETED", readStatus(t, pool, "0DIRTYJOB0001"), "a change is projected whatever its clock says")

	// A job that has not changed is not projected again.
	n, err := NewDispatchJobProjection(pool).UseSearchKeys(cache).step(ctx, 100)
	require.NoError(t, err)
	assert.Zero(t, n, "nothing is dirty once every job is projected")
	var same bool
	require.NoError(t, pool.QueryRow(ctx,
		`SELECT projected_at = updated_at FROM msg_dispatch_jobs WHERE id = '0DIRTYJOB0001'`).Scan(&same))
	assert.True(t, same, "projected_at is the updated_at that was projected")
}

// A job projected under the old rule (projected_at a projection time, later
// than its updated_at) and left stale by it is projected again.
func TestDispatchJobProjection_CorrectsAJobTheOldRuleLeftStale(t *testing.T) {
	ctx := context.Background()
	pool := keyDB(t, "stale")
	cache := searchkey.NewCache(pool, nil)
	keyJob(t, pool, "0STALEJOB0001", "acme:shop:order:placed", nil, "[]")
	projectJobs(t, pool, cache)
	_, err := pool.Exec(ctx, `UPDATE msg_dispatch_jobs SET status = 'COMPLETED', updated_at = now() - interval '5 seconds',
	                                 projected_at = now() WHERE id = '0STALEJOB0001'`)
	require.NoError(t, err)
	require.Equal(t, "PENDING", readStatus(t, pool, "0STALEJOB0001"))
	projectJobs(t, pool, cache)
	assert.Equal(t, "COMPLETED", readStatus(t, pool, "0STALEJOB0001"))
}

// The claim reads the partial index of the dirty rule (migration 184), not a
// partition: the query's predicate is the index's, verbatim.
func TestDispatchJobProjection_ClaimUsesTheDirtyIndex(t *testing.T) {
	ctx := context.Background()
	pool := keyDB(t, "dirtyplan")
	rows, err := pool.Query(ctx, `SELECT c.relname FROM pg_inherits h JOIN pg_class c ON c.oid = h.inhrelid
	                               WHERE h.inhparent = 'idx_msg_dispatch_jobs_dirty'::regclass`)
	require.NoError(t, err)
	dirtyIndexes, err := pgx.CollectRows(rows, pgx.RowTo[string])
	require.NoError(t, err)
	require.NotEmpty(t, dirtyIndexes)
	var def string
	require.NoError(t, pool.QueryRow(ctx, `SELECT pg_get_indexdef('idx_msg_dispatch_jobs_dirty'::regclass)`).Scan(&def))
	assert.Contains(t, def, "updated_at <> projected_at")

	tx, err := pool.Begin(ctx)
	require.NoError(t, err)
	defer func() { _ = tx.Rollback(ctx) }()
	_, err = tx.Exec(ctx, `SET LOCAL enable_seqscan = off`)
	require.NoError(t, err)
	var raw []byte
	require.NoError(t, tx.QueryRow(ctx, `EXPLAIN (FORMAT JSON)
		SELECT id, created_at FROM msg_dispatch_jobs WHERE `+jobDirtySQL+`
		 ORDER BY created_at LIMIT 100 FOR UPDATE SKIP LOCKED`).Scan(&raw))
	var used []string
	var walk func(any)
	walk = func(v any) {
		switch n := v.(type) {
		case map[string]any:
			if name, ok := n["Index Name"].(string); ok {
				used = append(used, name)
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
		assert.Contains(t, dirtyIndexes, name, "the claim reads only the dirty index")
	}
}
