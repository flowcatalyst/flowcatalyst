// Package dispatchjobtest is test support for the dispatch jobs read model.
package dispatchjobtest

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

// SyncValuesSeen makes msg_dispatch_job_values_seen match
// msg_dispatch_jobs_read, as the dispatch job projection keeps it for the jobs
// it projects: for a test that seeds (or deletes) msg_dispatch_jobs_read rows
// directly and then reads the filter options. One transaction, so a concurrent
// reader sees the old combinations or the new, never none.
func SyncValuesSeen(t testing.TB, pool *pgxpool.Pool) {
	t.Helper()
	ctx := context.Background()
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatalf("dispatchjobtest: begin: %v", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `DELETE FROM msg_dispatch_job_values_seen`); err != nil {
		t.Fatalf("dispatchjobtest: clear values seen: %v", err)
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO msg_dispatch_job_values_seen (code, client_id, subscription_id, dispatch_pool_id, kind, last_seen_on)
		SELECT code, COALESCE(client_id, ''), COALESCE(subscription_id, ''), COALESCE(dispatch_pool_id, ''), kind,
		       (max(created_at) AT TIME ZONE 'UTC')::date
		  FROM msg_dispatch_jobs_read GROUP BY 1, 2, 3, 4, 5`); err != nil {
		t.Fatalf("dispatchjobtest: fill values seen: %v", err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatalf("dispatchjobtest: commit: %v", err)
	}
}
