//go:build integration

package scheduler

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The statuses that hold jobs (owner's ruling 2026-12-10): a PAUSED or
// DISABLED subscription's PENDING jobs wait, and so do the jobs of a
// subscription on a PAUSED or DISABLED connection, and a job naming a
// DISABLED connection itself; jobs already made for a DISABLED subscription
// or connection are held, never deleted. Resuming, enabling and activating
// release them.
func TestPollOnce_StatusesHoldJobs(t *testing.T) {
	ctx := context.Background()
	pool := testPool(t)

	exec := func(sql string, args ...any) {
		t.Helper()
		_, err := pool.Exec(ctx, sql, args...)
		require.NoError(t, err)
	}
	exec(`INSERT INTO msg_connections (id, code, name, service_account_id, status) VALUES
		('conn_sthold_act1', 'sched-sthold-active', 'A', 'sa_sthold0000001', 'ACTIVE'),
		('conn_sthold_dis1', 'sched-sthold-disabled', 'D', 'sa_sthold0000001', 'DISABLED')`)
	exec(`INSERT INTO msg_subscriptions (id, code, name, target, status, connection_id) VALUES
		('sub_sthold_active', 'sched-sthold-sub-active', 'A', 'http://example.invalid/hook', 'ACTIVE', 'conn_sthold_act1'),
		('sub_sthold_paused', 'sched-sthold-sub-paused', 'P', 'http://example.invalid/hook', 'PAUSED', 'conn_sthold_act1'),
		('sub_sthold_disabl', 'sched-sthold-sub-disabled', 'D', 'http://example.invalid/hook', 'DISABLED', NULL),
		('sub_sthold_ondisc', 'sched-sthold-sub-on-disabled', 'C', 'http://example.invalid/hook', 'ACTIVE', 'conn_sthold_dis1')`)
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM msg_subscriptions WHERE id LIKE 'sub_sthold_%'`)
		_, _ = pool.Exec(context.Background(), `DELETE FROM msg_connections WHERE id LIKE 'conn_sthold_%'`)
	})

	jobs := map[string]string{ // job id -> subscription
		"djstholdact1": "sub_sthold_active",
		"djstholdpau1": "sub_sthold_paused",
		"djstholddis1": "sub_sthold_disabl",
		"djstholdcon1": "sub_sthold_ondisc",
		"djstholdown1": "", // names the DISABLED connection itself
	}
	for id, sub := range jobs {
		seedJob(t, pool, id, "PENDING", "00_sthold_"+id, sub)
	}
	exec(`UPDATE msg_dispatch_jobs SET connection_id = 'conn_sthold_dis1' WHERE id = 'djstholdown1'`)

	cache := NewHoldCache(pool, 0)
	subs, conns, err := cache.HeldSlices(ctx)
	require.NoError(t, err)
	assert.Subset(t, subs, []string{"sub_sthold_paused", "sub_sthold_disabl", "sub_sthold_ondisc"})
	assert.NotContains(t, subs, "sub_sthold_active")
	assert.Contains(t, conns, "conn_sthold_dis1")
	assert.NotContains(t, conns, "conn_sthold_act1")
	held, err := cache.IsSubscriptionHeld(ctx, "sub_sthold_disabl")
	require.NoError(t, err)
	assert.True(t, held)

	poll := func() {
		cfg := DefaultConfig()
		cfg.BatchSize = 50
		mustPoll(t, NewPendingJobPoller(cfg, pool,
			NewMessageGroupDispatcher(pool, &capturePublisher{}, NewDispatchAuthService("s"), "http://localhost/api/dispatch/process"),
			NewHoldCache(pool, time.Minute)), ctx)
	}
	poll()
	assert.Equal(t, "QUEUED", jobStatus(t, pool, "djstholdact1"), "an ACTIVE subscription's job goes")
	for _, id := range []string{"djstholdpau1", "djstholddis1", "djstholdcon1", "djstholdown1"} {
		assert.Equal(t, "PENDING", jobStatus(t, pool, id), "%s is held, not deleted", id)
	}

	// Resume, enable, enable: everything held goes (a fresh cache stands for
	// the TTL elapsing).
	exec(`UPDATE msg_subscriptions SET status = 'ACTIVE' WHERE id IN ('sub_sthold_paused', 'sub_sthold_disabl')`)
	exec(`UPDATE msg_connections SET status = 'ACTIVE' WHERE id = 'conn_sthold_dis1'`)
	poll()
	for id := range jobs {
		assert.Equal(t, "QUEUED", jobStatus(t, pool, id), "%s is released", id)
	}
}
