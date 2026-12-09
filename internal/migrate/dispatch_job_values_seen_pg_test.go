//go:build integration

package migrate_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/flowcatalyst/flowcatalyst-go/internal/testpg"
)

// Migration 182 creates msg_dispatch_job_values_seen and 183 fills it from the
// jobs already projected: one row per (code, client, subscription, pool, kind)
// combination, ” for none, with the day of the combination's newest job.
// Re-running changes nothing, and never moves a day back. The scratch database
// is the migration suite's fully migrated fixture, so 182 has applied.
func TestMigration183_BackfillsDispatchJobValuesSeen(t *testing.T) {
	ctx := context.Background()
	pool := testpg.ScratchDB(t, "mig183")

	var exists bool
	require.NoError(t, pool.QueryRow(ctx, `SELECT to_regclass('msg_dispatch_job_values_seen') IS NOT NULL`).Scan(&exists))
	require.True(t, exists, "182 created the table")

	put := func(id, code string, client, sub, dpool *string, kind string, daysAgo int) {
		_, err := pool.Exec(ctx, `INSERT INTO msg_dispatch_jobs_read
			(id, code, target_url, application, client_id, subscription_id, dispatch_pool_id, kind, protocol, mode, status, max_retries, updated_at, created_at)
			VALUES ($1, $2::text, 'http://x', split_part($2::text, ':', 1), $3, $4, $5, $6, 'HTTP_WEBHOOK', 'IMMEDIATE', 'PENDING', 3, NOW(),
			        date_trunc('month', NOW()) + make_interval(days => 20 - $7))`, id, code, client, sub, dpool, kind, daysAgo)
		require.NoError(t, err)
	}
	acme, s1, p1 := "clt_mig183acme01", "sub_mig183aaaa01", "dpl_mig183pool001"
	put("0MIG183000001", "crm:sales:order:created", &acme, &s1, &p1, "EVENT", 5)
	put("0MIG183000002", "crm:sales:order:created", &acme, &s1, &p1, "EVENT", 1)
	put("0MIG183000003", "crm:sales:order:created", nil, nil, nil, "EVENT", 3)
	put("0MIG183000004", "ops:batch:run:closed", nil, nil, nil, "TASK", 7)

	up := upSection(t, "183_dispatch_job_values_seen_backfill.sql")
	_, err := pool.Exec(ctx, up)
	require.NoError(t, err)

	type row struct {
		Code, Client, Sub, Pool, Kind string
		DaysAgo                       int
	}
	read := func() []row {
		rows, err := pool.Query(ctx, `SELECT code, client_id, subscription_id, dispatch_pool_id, kind,
			((date_trunc('month', NOW() AT TIME ZONE 'UTC') + interval '20 days')::date - last_seen_on)
			FROM msg_dispatch_job_values_seen ORDER BY code, client_id, subscription_id, dispatch_pool_id, kind`)
		require.NoError(t, err)
		defer rows.Close()
		var out []row
		for rows.Next() {
			var r row
			require.NoError(t, rows.Scan(&r.Code, &r.Client, &r.Sub, &r.Pool, &r.Kind, &r.DaysAgo))
			out = append(out, r)
		}
		require.NoError(t, rows.Err())
		return out
	}
	want := []row{
		{"crm:sales:order:created", "", "", "", "EVENT", 3},
		{"crm:sales:order:created", acme, s1, p1, "EVENT", 1},
		{"ops:batch:run:closed", "", "", "", "TASK", 7},
	}
	assert.Equal(t, want, read())

	// A combination the projection has since recorded for a later day keeps it.
	_, err = pool.Exec(ctx, `UPDATE msg_dispatch_job_values_seen SET last_seen_on = last_seen_on + 2 WHERE code = 'ops:batch:run:closed'`)
	require.NoError(t, err)
	want[2].DaysAgo = 5
	_, err = pool.Exec(ctx, up)
	require.NoError(t, err)
	assert.Equal(t, want, read(), "idempotent, and a day never moves back")
}
