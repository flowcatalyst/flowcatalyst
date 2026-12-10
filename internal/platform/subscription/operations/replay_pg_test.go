//go:build integration

package operations_test

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/flowcatalyst/flowcatalyst-go/internal/ids"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/subscription"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/subscription/operations"
	"github.com/flowcatalyst/flowcatalyst-go/internal/testpg"
	"github.com/flowcatalyst/flowcatalyst-go/internal/tsid"
	"github.com/flowcatalyst/go-sdk/usecase"
)

var replayEventSeq atomic.Int64

// replaySubscription seeds an ACTIVE subscription whose single event-type
// pattern is typ. The tests run in parallel on one database, so each gets its
// own subscription and its own event type.
func replaySubscription(t *testing.T, name string, maxAgeSeconds int) (subID, typ string) {
	t.Helper()
	subID = tsid.Generate(tsid.Subscription)
	typ = "replaytest:" + name + ":order:created"
	pool := testpg.Pool(t)
	_, err := pool.Exec(context.Background(),
		`INSERT INTO msg_subscriptions (id, code, name, target, status, mode, source, max_age_seconds)
		 VALUES ($1, $1, $1, 'https://sub.replay.test/hook', 'ACTIVE', 'IMMEDIATE', 'UI', $2)`, subID, maxAgeSeconds)
	require.NoError(t, err)
	_, err = pool.Exec(context.Background(),
		`INSERT INTO msg_subscription_event_types (subscription_id, event_type_code) VALUES ($1, $2)`, subID, typ)
	require.NoError(t, err)
	return subID, typ
}

// replayReadEvent puts an event of typ in the read table `ago` before now (the
// preview counts msg_events_read).
func replayReadEvent(t *testing.T, pool *pgxpool.Pool, typ string, ago time.Duration) {
	t.Helper()
	at := time.Now().UTC().Add(-ago)
	_, err := pool.Exec(context.Background(),
		`INSERT INTO msg_events_read (id, type, source, time, created_at)
		 VALUES ($1, $2, 'test://replay', $3, $3)`, fmt.Sprintf("0ROP%09d", replayEventSeq.Add(1)), typ, at)
	require.NoError(t, err)
}

func replayOps(t *testing.T, limits operations.ReplayLimits) (*subscription.Repository, *subscription.ReplayRepository, *operations.ReplayPlanner) {
	t.Helper()
	pool := testpg.Pool(t)
	subs := subscription.NewRepository(pool)
	return subs, subscription.NewReplayRepository(pool), operations.NewReplayPlanner(pool, subs, limits)
}

func replayStatus(t *testing.T, id string) string {
	t.Helper()
	var s string
	require.NoError(t, testpg.Pool(t).QueryRow(context.Background(),
		`SELECT status FROM msg_subscription_replays WHERE id = $1`, id).Scan(&s))
	return s
}

// A request stores a PENDING replay with the subscription's client and the
// caller, the transaction's time as to_at, and emits the event; the preview
// reports the types, the candidates and the expired ones.
func TestRequestSubscriptionReplay_StoresAPendingReplay(t *testing.T) {
	t.Parallel()
	pool := testpg.Pool(t)
	subID, typ := replaySubscription(t, "request", 60)
	subs, replays, planner := replayOps(t, operations.ReplayLimits{})
	for _, ago := range []time.Duration{2 * time.Second, 4 * time.Second, 90 * time.Second} {
		replayReadEvent(t, pool, typ, ago)
	}
	from := time.Now().UTC().Add(-3 * time.Minute)

	preview, err := planner.Preview(testpg.OperatorCtx(), subID, from)
	require.NoError(t, err)
	assert.Equal(t, []string{typ}, preview.EventTypes)
	assert.EqualValues(t, 3, preview.Candidates)
	assert.EqualValues(t, 1, preview.Expired, "the event 90s old is past the 60s max age")
	assert.False(t, preview.OverLimit)
	assert.False(t, preview.TooManyToCount)

	before := time.Now().UTC().Add(-time.Second)
	ev, err := runAuthorized(testpg.NewUoW(t), operations.RequestSubscriptionReplay(subs, replays, planner),
		operations.RequestReplayCommand{SubscriptionID: subID, From: from})
	require.NoError(t, err)
	assert.Equal(t, subID, ev.SubscriptionID)
	assert.Equal(t, operations.SubscriptionReplayRequestedType, ev.EventType())

	id, err := ids.ParseSubscriptionReplayID(ev.ReplayID)
	require.NoError(t, err)
	r, err := replays.FindByID(context.Background(), id)
	require.NoError(t, err)
	require.NotNil(t, r)
	assert.Equal(t, subscription.ReplayPending, r.Status)
	assert.Equal(t, subID, r.SubscriptionID)
	assert.WithinDuration(t, from, r.FromAt, time.Millisecond)
	assert.True(t, r.ToAt.After(before), "to_at is the transaction's time")
	require.NotNil(t, r.RequestedBy)
	live, err := replays.FindLive(context.Background(), subID)
	require.NoError(t, err)
	require.NotNil(t, live)
	assert.Equal(t, r.ID, live.ID)
	recent, err := replays.Recent(context.Background(), subID, 10)
	require.NoError(t, err)
	assert.Len(t, recent, 1)
}

// Each refusal has its own code.
func TestRequestSubscriptionReplay_Refusals(t *testing.T) {
	t.Parallel()
	pool := testpg.Pool(t)
	uow := testpg.NewUoW(t)
	subID, typ := replaySubscription(t, "refusals", 0)
	subs, replays, planner := replayOps(t, operations.ReplayLimits{MaxDays: 7, MaxEvents: 2})
	op := operations.RequestSubscriptionReplay(subs, replays, planner)
	from := time.Now().UTC().Add(-time.Minute)

	_, err := runAuthorized(uow, op, operations.RequestReplayCommand{From: from})
	testpg.RequireUsecaseError(t, err, usecase.KindValidation, "ID_REQUIRED")
	_, err = runAuthorized(uow, op, operations.RequestReplayCommand{SubscriptionID: subID})
	testpg.RequireUsecaseError(t, err, usecase.KindValidation, "FROM_REQUIRED")
	_, err = runAuthorized(uow, op, operations.RequestReplayCommand{SubscriptionID: "sub_doesnotexist1", From: from})
	testpg.RequireUsecaseError(t, err, usecase.KindNotFound, "Subscription_NOT_FOUND")

	_, err = runAuthorized(uow, op, operations.RequestReplayCommand{SubscriptionID: subID, From: time.Now().UTC().Add(time.Hour)})
	testpg.RequireUsecaseError(t, err, usecase.KindValidation, operations.ReplayFromInFuture)
	_, err = runAuthorized(uow, op, operations.RequestReplayCommand{SubscriptionID: subID, From: time.Now().UTC().AddDate(0, 0, -8)})
	testpg.RequireUsecaseError(t, err, usecase.KindValidation, operations.ReplayFromTooOld)

	for range 3 {
		replayReadEvent(t, pool, typ, 5*time.Second)
	}
	_, err = runAuthorized(uow, op, operations.RequestReplayCommand{SubscriptionID: subID, From: from})
	testpg.RequireUsecaseError(t, err, usecase.KindValidation, operations.ReplayTooManyEvents)
	preview, perr := planner.Preview(testpg.OperatorCtx(), subID, from)
	require.NoError(t, perr)
	assert.True(t, preview.OverLimit)
	assert.EqualValues(t, 3, preview.Candidates, "counted up to the maximum plus one")

	// Under the maximum it goes through; a second is refused while the first is live.
	_, err = pool.Exec(context.Background(), `DELETE FROM msg_events_read WHERE type = $1`, typ)
	require.NoError(t, err)
	_, err = runAuthorized(uow, op, operations.RequestReplayCommand{SubscriptionID: subID, From: from})
	require.NoError(t, err)
	_, err = runAuthorized(uow, op, operations.RequestReplayCommand{SubscriptionID: subID, From: from})
	testpg.RequireUsecaseError(t, err, usecase.KindValidation, subscription.ReplayAlreadyLive)

	// A disabled subscription is not replayed.
	_, err = pool.Exec(context.Background(), `UPDATE msg_subscriptions SET status = 'DISABLED' WHERE id = $1`, subID)
	require.NoError(t, err)
	_, err = runAuthorized(uow, op, operations.RequestReplayCommand{SubscriptionID: subID, From: from})
	testpg.RequireUsecaseError(t, err, usecase.KindValidation, operations.ReplayNotActive)
}

// Two concurrent requests for one subscription yield exactly one replay: the
// unique index is the guard, not a check before the insert.
func TestRequestSubscriptionReplay_ConcurrentRequestsYieldOne(t *testing.T) {
	t.Parallel()
	uow := testpg.NewUoW(t)
	subID, _ := replaySubscription(t, "concurrent", 0)
	subs, replays, planner := replayOps(t, operations.ReplayLimits{})
	op := operations.RequestSubscriptionReplay(subs, replays, planner)
	from := time.Now().UTC().Add(-time.Hour)

	const n = 8
	var wg sync.WaitGroup
	start := make(chan struct{})
	errs := make([]error, n)
	for i := range n {
		wg.Go(func() {
			<-start // all requests at once
			_, errs[i] = runAuthorized(uow, op, operations.RequestReplayCommand{SubscriptionID: subID, From: from})
		})
	}
	close(start)
	wg.Wait()

	ok := 0
	for _, err := range errs {
		if err == nil {
			ok++
			continue
		}
		testpg.RequireUsecaseError(t, err, usecase.KindValidation, subscription.ReplayAlreadyLive)
	}
	assert.Equal(t, 1, ok, "exactly one request succeeds")
	var rows int
	require.NoError(t, testpg.Pool(t).QueryRow(context.Background(),
		`SELECT count(*) FROM msg_subscription_replays WHERE subscription_id = $1`, subID).Scan(&rows))
	assert.Equal(t, 1, rows)
}

// A cancel moves a live replay to CANCELLED; a finished one, an unknown one and a
// malformed id are refused.
func TestCancelSubscriptionReplay(t *testing.T) {
	t.Parallel()
	uow := testpg.NewUoW(t)
	subID, _ := replaySubscription(t, "cancel", 0)
	subs, replays, planner := replayOps(t, operations.ReplayLimits{})
	from := time.Now().UTC().Add(-time.Hour)
	ev, err := runAuthorized(uow, operations.RequestSubscriptionReplay(subs, replays, planner),
		operations.RequestReplayCommand{SubscriptionID: subID, From: from})
	require.NoError(t, err)

	cancel := operations.CancelSubscriptionReplay(replays)
	got, err := runAuthorized(uow, cancel, operations.CancelReplayCommand{ReplayID: ev.ReplayID})
	require.NoError(t, err)
	assert.Equal(t, subID, got.SubscriptionID)
	assert.Equal(t, "CANCELLED", replayStatus(t, ev.ReplayID))

	_, err = runAuthorized(uow, cancel, operations.CancelReplayCommand{ReplayID: ev.ReplayID})
	testpg.RequireUsecaseError(t, err, usecase.KindValidation, subscription.ReplayNotLive)
	_, err = runAuthorized(uow, cancel, operations.CancelReplayCommand{ReplayID: string(ids.NewSubscriptionReplayID())})
	testpg.RequireUsecaseError(t, err, usecase.KindNotFound, "SubscriptionReplay_NOT_FOUND")
	_, err = runAuthorized(uow, cancel, operations.CancelReplayCommand{ReplayID: "nope"})
	testpg.RequireUsecaseError(t, err, usecase.KindValidation, "REPLAY_ID_INVALID")

	// A new request is possible once the live one is gone.
	_, err = runAuthorized(uow, operations.RequestSubscriptionReplay(subs, replays, planner),
		operations.RequestReplayCommand{SubscriptionID: subID, From: from})
	require.NoError(t, err)
}

// A subscription keeps its newest 20 finished replays: a request deletes the
// older ones in its own transaction, and never a live one.
//
// Mutant: skip the prune in the insert's Persist: 21 finished rows remain.
func TestRequestSubscriptionReplay_KeepsTwentyFinishedReplays(t *testing.T) {
	t.Parallel()
	pool := testpg.Pool(t)
	uow := testpg.NewUoW(t)
	subID, _ := replaySubscription(t, "retention", 0)
	subs, replays, planner := replayOps(t, operations.ReplayLimits{})

	var oldest, newest string
	for i := range 21 {
		id := string(ids.NewSubscriptionReplayID())
		status := []string{"COMPLETED", "CANCELLED", "FAILED"}[i%3]
		_, err := pool.Exec(context.Background(),
			`INSERT INTO msg_subscription_replays (id, subscription_id, from_at, to_at, status, created_at)
			 VALUES ($1, $2, NOW() - interval '2 hours', NOW() - interval '1 hour', $3, NOW() - ($4 || ' minutes')::interval)`,
			id, subID, status, fmt.Sprint(100-i))
		require.NoError(t, err)
		if i == 0 {
			oldest = id
		}
		newest = id
	}
	ev, err := runAuthorized(uow, operations.RequestSubscriptionReplay(subs, replays, planner),
		operations.RequestReplayCommand{SubscriptionID: subID, From: time.Now().UTC().Add(-time.Hour)})
	require.NoError(t, err)

	var finished int
	require.NoError(t, pool.QueryRow(context.Background(),
		`SELECT count(*) FROM msg_subscription_replays WHERE subscription_id = $1 AND status NOT IN ('PENDING','RUNNING')`,
		subID).Scan(&finished))
	assert.Equal(t, 20, finished)
	var gone, kept int
	require.NoError(t, pool.QueryRow(context.Background(), `SELECT count(*) FROM msg_subscription_replays WHERE id = $1`, oldest).Scan(&gone))
	require.NoError(t, pool.QueryRow(context.Background(), `SELECT count(*) FROM msg_subscription_replays WHERE id = $1`, newest).Scan(&kept))
	assert.Equal(t, 0, gone, "the oldest finished replay is removed")
	assert.Equal(t, 1, kept)
	assert.Equal(t, "PENDING", replayStatus(t, ev.ReplayID), "the new, live replay stays")
}
