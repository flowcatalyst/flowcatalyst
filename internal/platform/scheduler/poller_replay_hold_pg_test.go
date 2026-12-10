//go:build integration

package scheduler

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/dispatchjob"
)

// A subscription with a replay PENDING or RUNNING is held with the paused ones,
// so its jobs stay PENDING and the replayed older events go first; once the
// replay is COMPLETED, CANCELLED or FAILED the hold is released.
//
// Mutant: drop the replay half of the UNION in PausedConnectionCache.current:
// the held assertions go red (the claim returns the job).
func TestPausedConnectionCache_HoldsASubscriptionWithALiveReplay(t *testing.T) {
	ctx := context.Background()
	pool := testPool(t)

	const (
		subID    = "sub_rplhold0001"
		replayID = "srp_rplhold000001"
		jobID    = "djrplhold0001"
	)
	_, err := pool.Exec(ctx,
		`INSERT INTO msg_subscriptions (id, code, name, target)
		 VALUES ($1, 'scheduler-replay-hold-sub', 'Replay hold sub (poller IT)', 'http://example.invalid/hook')`, subID)
	require.NoError(t, err)
	_, err = pool.Exec(ctx,
		`INSERT INTO msg_subscription_replays (id, subscription_id, from_at, to_at, status)
		 VALUES ($1, $2, NOW() - interval '1 day', NOW(), 'PENDING')`, replayID, subID)
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, `DELETE FROM msg_subscription_replays WHERE id = $1`, replayID)
		_, _ = pool.Exec(ctx, `DELETE FROM msg_subscriptions WHERE id = $1`, subID)
	})
	seedJob(t, pool, jobID, "PENDING", "grp_rplhold", subID)

	setStatus := func(status string) {
		_, err := pool.Exec(ctx, `UPDATE msg_subscription_replays SET status = $2 WHERE id = $1`, replayID, status)
		require.NoError(t, err)
	}
	// A fresh cache per assertion (ttl 0 refreshes on every read).
	held := func() (bool, []string) {
		subs, conns, err := NewPausedConnectionCache(pool, 0).PausedSlices(ctx)
		require.NoError(t, err)
		ids, err := NewPausedConnectionCache(pool, 0).PausedSubscriptionIDs(ctx)
		require.NoError(t, err)
		_, inSet := ids[subID]
		assert.Equal(t, slices.Contains(subs, subID), inSet, "the slice and the set agree")
		return slices.Contains(subs, subID), conns
	}
	claimed := func() bool {
		subs, conns, err := NewPausedConnectionCache(pool, 0).PausedSlices(ctx)
		require.NoError(t, err)
		rows, err := dispatchjob.NewLifecycle(pool).ClaimPending(ctx, 100, subs, nil, nil, conns, nil)
		require.NoError(t, err)
		for _, r := range rows {
			if r.ID == jobID {
				return true
			}
		}
		return false
	}

	for _, status := range []string{"PENDING", "RUNNING"} {
		setStatus(status)
		isHeld, _ := held()
		assert.True(t, isHeld, "%s: the subscription is held", status)
		assert.False(t, claimed(), "%s: the claim does not return its PENDING job", status)
	}
	for _, status := range []string{"COMPLETED", "CANCELLED", "FAILED"} {
		setStatus(status)
		isHeld, _ := held()
		assert.False(t, isHeld, "%s: the hold is released", status)
		assert.True(t, claimed(), "%s: the claim returns the job", status)
	}
}

// Even when PausedCacheTTL is 60s, live replay holds refresh on replayTTL so
// the scheduler observes a newly requested replay well within ReplayWorker's
// 10s settle window.
func TestPausedConnectionCache_ReplayHoldRefreshesFasterThanPausedTTL(t *testing.T) {
	ctx := context.Background()
	pool := testPool(t)

	const (
		subID    = "sub_rplttl00001"
		replayID = "srp_rplttl0000001"
	)
	_, err := pool.Exec(ctx,
		`INSERT INTO msg_subscriptions (id, code, name, target)
		 VALUES ($1, 'scheduler-replay-ttl-sub', 'Replay ttl sub (poller IT)', 'http://example.invalid/hook')`, subID)
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, `DELETE FROM msg_subscription_replays WHERE id = $1`, replayID)
		_, _ = pool.Exec(ctx, `DELETE FROM msg_subscriptions WHERE id = $1`, subID)
	})

	cache := NewPausedConnectionCache(pool, time.Minute).WithReplayHoldTTL(20 * time.Millisecond)
	subs, _, err := cache.PausedSlices(ctx)
	require.NoError(t, err)
	assert.False(t, slices.Contains(subs, subID), "no replay yet")

	_, err = pool.Exec(ctx,
		`INSERT INTO msg_subscription_replays (id, subscription_id, from_at, to_at, status)
		 VALUES ($1, $2, NOW() - interval '1 hour', NOW(), 'PENDING')`, replayID, subID)
	require.NoError(t, err)

	require.Eventually(t, func() bool {
		s, _, err := cache.PausedSlices(ctx)
		return err == nil && slices.Contains(s, subID)
	}, 2*time.Second, 10*time.Millisecond, "replay hold picked up on replayTTL without waiting 60s")
}
