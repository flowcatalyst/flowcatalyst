// Package eventtest is test support for the events read model.
package eventtest

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

// SyncTypesSeen makes msg_event_types_seen match msg_events_read, as the
// event projection keeps it for the events it projects: for a test that seeds
// (or deletes) msg_events_read rows directly and then reads the filter
// options. One transaction, so a concurrent reader sees the old pairs or the
// new, never none.
func SyncTypesSeen(t testing.TB, pool *pgxpool.Pool) {
	t.Helper()
	ctx := context.Background()
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatalf("eventtest: begin: %v", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `DELETE FROM msg_event_types_seen`); err != nil {
		t.Fatalf("eventtest: clear types seen: %v", err)
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO msg_event_types_seen (type, client_id, last_seen_on)
		SELECT type, COALESCE(client_id, ''), (max(created_at) AT TIME ZONE 'UTC')::date
		  FROM msg_events_read GROUP BY 1, 2`); err != nil {
		t.Fatalf("eventtest: fill types seen: %v", err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatalf("eventtest: commit: %v", err)
	}
}
