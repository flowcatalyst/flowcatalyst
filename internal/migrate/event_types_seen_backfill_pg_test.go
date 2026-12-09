//go:build integration

package migrate_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/flowcatalyst/flowcatalyst-go/internal/testpg"
)

// Migration 178 fills msg_event_types_seen from the events already projected:
// one row per (type, client) pair, ” for no client, with the day of the
// pair's newest event. Re-running changes nothing, and never moves a day back.
func TestMigration178_BackfillsEventTypesSeen(t *testing.T) {
	ctx := context.Background()
	pool := testpg.ScratchDB(t, "mig178")

	put := func(id, typ string, client *string, daysAgo int) {
		_, err := pool.Exec(ctx, `INSERT INTO msg_events_read (id, type, source, time, application, client_id, created_at)
			VALUES ($1, $2::text, 'svc', NOW(), split_part($2::text, ':', 1), $3,
			        date_trunc('month', NOW()) + make_interval(days => 20 - $4))`, id, typ, client, daysAgo)
		require.NoError(t, err)
	}
	acme := "clt_mig178acme01"
	put("0MIG178000001", "crm:sales:order:created", &acme, 5)
	put("0MIG178000002", "crm:sales:order:created", &acme, 1)
	put("0MIG178000003", "crm:sales:order:created", nil, 3)
	put("0MIG178000004", "ops:batch:run:closed", nil, 7)

	up := upSection(t, "178_event_types_seen_backfill.sql")
	_, err := pool.Exec(ctx, up)
	require.NoError(t, err)

	type row struct {
		Type, Client string
		DaysAgo      int
	}
	read := func() []row {
		rows, err := pool.Query(ctx, `SELECT type, client_id,
			((date_trunc('month', NOW() AT TIME ZONE 'UTC') + interval '20 days')::date - last_seen_on)
			FROM msg_event_types_seen ORDER BY type, client_id`)
		require.NoError(t, err)
		defer rows.Close()
		var out []row
		for rows.Next() {
			var r row
			require.NoError(t, rows.Scan(&r.Type, &r.Client, &r.DaysAgo))
			out = append(out, r)
		}
		require.NoError(t, rows.Err())
		return out
	}
	want := []row{
		{"crm:sales:order:created", "", 3},
		{"crm:sales:order:created", acme, 1},
		{"ops:batch:run:closed", "", 7},
	}
	assert.Equal(t, want, read())

	// A pair the projection has since recorded for a later day keeps it.
	_, err = pool.Exec(ctx, `UPDATE msg_event_types_seen SET last_seen_on = last_seen_on + 2 WHERE type = 'ops:batch:run:closed'`)
	require.NoError(t, err)
	want[2].DaysAgo = 5
	_, err = pool.Exec(ctx, up)
	require.NoError(t, err)
	assert.Equal(t, want, read(), "idempotent, and a day never moves back")
}
