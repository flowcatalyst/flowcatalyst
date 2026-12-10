//go:build integration

package stream

import (
	"context"
	"fmt"
	"sort"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/dispatchjob"
	"github.com/flowcatalyst/flowcatalyst-go/internal/testpg"
	"github.com/flowcatalyst/flowcatalyst-go/internal/tsid"
)

var replayEventSeq atomic.Int64

// replayDB is a fresh migrated database for one test, with the monthly
// partitions of the last ten days (a test seeds events days back, which near a
// month boundary falls in a month the migrations did not create).
func replayDB(t *testing.T, name string) *pgxpool.Pool {
	t.Helper()
	pool := testpg.CloneDB(t, testpg.MigratedTemplate(t, "replay_template"), "replay_"+name, nil)
	m := NewPartitionManager(pool)
	for _, parent := range []string{"msg_events", "msg_events_read", "msg_dispatch_jobs", "msg_dispatch_jobs_read"} {
		_, err := m.ensureBack(context.Background(), parent, time.Now().UTC(), 10)
		require.NoError(t, err)
	}
	return pool
}

// replaySub seeds an ACTIVE subscription. client and maxAge are optional.
func replaySub(t *testing.T, pool *pgxpool.Pool, id, pattern string, client *string, maxAgeSeconds int) {
	t.Helper()
	ctx := context.Background()
	_, err := pool.Exec(ctx,
		`INSERT INTO msg_subscriptions (id, code, name, target, status, mode, source, client_id, max_age_seconds)
		 VALUES ($1, $1, $1, 'https://sub.replay.test/hook', 'ACTIVE', 'IMMEDIATE', 'UI', $2, $3)`,
		id, client, maxAgeSeconds)
	require.NoError(t, err)
	_, err = pool.Exec(ctx,
		`INSERT INTO msg_subscription_event_types (subscription_id, event_type_code) VALUES ($1, $2)`, id, pattern)
	require.NoError(t, err)
}

// replayEvent seeds an event created at `at`, already fanned out (so it has no
// job unless the test gives it one).
func replayEvent(t *testing.T, pool *pgxpool.Pool, typ string, client *string, at time.Time) string {
	t.Helper()
	id := fmt.Sprintf("0RPL%09d", replayEventSeq.Add(1))
	group := "grp-" + id
	_, err := pool.Exec(context.Background(),
		`INSERT INTO msg_events (id, type, source, time, client_id, message_group, created_at, fanned_out_at)
		 VALUES ($1, $2, 'test://replay', $3, $4, $5, $3, $3)`, id, typ, at, client, group)
	require.NoError(t, err)
	return id
}

// projectAll runs the event and dispatch-job projections until they are idle.
func projectAll(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	ctx := context.Background()
	for _, step := range []func(context.Context, int) (int, error){
		NewEventProjection(pool).step, NewDispatchJobProjection(pool).step,
	} {
		for {
			n, err := step(ctx, 100)
			require.NoError(t, err)
			if n == 0 {
				break
			}
		}
	}
}

// replayJob gives an event a job for the subscription, as fan-out would.
func replayJob(t *testing.T, pool *pgxpool.Pool, eventID, typ, subID string, at time.Time) {
	t.Helper()
	_, err := dispatchjob.NewLifecycle(pool).CreateFanOut(context.Background(), []dispatchjob.FanOutJob{{
		ID: tsid.GenerateUntyped(), Code: typ, Source: "test://replay", EventID: eventID,
		TargetURL: "https://sub.replay.test/hook", Payload: "null", SubscriptionID: subID,
		Mode: "IMMEDIATE", TimeoutSeconds: 30, MaxRetries: 3,
		IdempotencyKey: eventID + ":" + subID, CreatedAt: at,
	}})
	require.NoError(t, err)
}

// replayRequest inserts a PENDING replay as the request operation does, with
// the given to_at (the operation stamps the transaction time).
func replayRequest(t *testing.T, pool *pgxpool.Pool, subID string, client *string, from, to time.Time) string {
	t.Helper()
	id := "srp_" + tsid.GenerateRaw()
	_, err := pool.Exec(context.Background(),
		`INSERT INTO msg_subscription_replays (id, subscription_id, client_id, from_at, to_at, status)
		 VALUES ($1, $2, $3, $4, $5, 'PENDING')`, id, subID, client, from, to)
	require.NoError(t, err)
	return id
}

// replayWorker is a worker whose clock is a minute ahead of the real one, so a
// replay whose to_at is "now" has settled; its retry wait is nothing.
func replayWorker(pool *pgxpool.Pool, batch int) *ReplayWorker {
	return &ReplayWorker{
		Pool: pool, BatchSize: batch, RetryBase: time.Nanosecond, PollInterval: time.Millisecond,
		Now: func() time.Time { return time.Now().UTC().Add(time.Minute) },
	}
}

// runReplays ticks until nothing progresses.
func runReplays(t *testing.T, w *ReplayWorker) {
	t.Helper()
	for range 200 {
		progressed, err := w.Tick(context.Background())
		require.NoError(t, err)
		if !progressed {
			return
		}
	}
	t.Fatal("the replay worker did not settle")
}

type replayJobRow struct {
	EventID, Key string
	Group        *string
	CreatedAt    time.Time
}

func jobsOf(t *testing.T, pool *pgxpool.Pool, subID string) map[string][]replayJobRow {
	t.Helper()
	rows, err := pool.Query(context.Background(),
		`SELECT event_id, idempotency_key, message_group, created_at
		   FROM msg_dispatch_jobs WHERE subscription_id = $1`, subID)
	require.NoError(t, err)
	defer rows.Close()
	out := map[string][]replayJobRow{}
	for rows.Next() {
		var r replayJobRow
		require.NoError(t, rows.Scan(&r.EventID, &r.Key, &r.Group, &r.CreatedAt))
		out[r.EventID] = append(out[r.EventID], r)
	}
	require.NoError(t, rows.Err())
	return out
}

type replayState struct {
	Status                                                   string
	EventsRead, JobsCreated, SkippedExisting, SkippedExpired int64
	EventTypes                                               []string
	LastError                                                *string
	Failures                                                 int
	ExpiredBefore                                            *time.Time
}

func replayOf(t *testing.T, pool *pgxpool.Pool, id string) replayState {
	t.Helper()
	var s replayState
	require.NoError(t, pool.QueryRow(context.Background(),
		`SELECT status, events_read, jobs_created, skipped_existing, skipped_expired, event_types,
		        last_error, failures, expired_before
		   FROM msg_subscription_replays WHERE id = $1`, id).
		Scan(&s.Status, &s.EventsRead, &s.JobsCreated, &s.SkippedExisting, &s.SkippedExpired, &s.EventTypes,
			&s.LastError, &s.Failures, &s.ExpiredBefore))
	return s
}

// The headline: events without a job for the subscription get exactly one, with
// the event's created_at, event id, the subscription's group key and the
// "<event>:<sub>" idempotency key; events with a job, projected or not, get
// none; events of another type get none; running again changes nothing.
//
// Mutants (each must turn this red): skip the existing-job check; skip the
// unprojected half of it (the write-table query).
func TestReplay_RaisesOneJobPerEventWithoutOne(t *testing.T) {
	pool := replayDB(t, "headline")
	ctx := context.Background()
	now := time.Now().UTC()
	const sub, typ = "sub_rpl_head001", "acme:sales:order:created"
	replaySub(t, pool, sub, typ, nil, 0)

	var events []string
	var times []time.Time
	for i := range 6 {
		at := now.Add(-time.Duration(70-i*10) * time.Hour).Add(time.Duration(i) * time.Minute) // within the last 3 days
		times = append(times, at)
		events = append(events, replayEvent(t, pool, typ, nil, at))
	}
	other1 := replayEvent(t, pool, "acme:sales:order:cancelled", nil, now.Add(-30*time.Hour))
	other2 := replayEvent(t, pool, "acme:sales:order:cancelled", nil, now.Add(-20*time.Hour))
	projectAll(t, pool)

	// Event 1 has a job that is projected into the read table; event 3 has one
	// only in the write table, unprojected.
	replayJob(t, pool, events[1], typ, sub, times[1])
	projectAll(t, pool)
	replayJob(t, pool, events[3], typ, sub, times[3])
	var inRead, unprojected int
	require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM msg_dispatch_jobs_read WHERE event_id = $1`, events[1]).Scan(&inRead))
	require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM msg_dispatch_jobs WHERE event_id = $1 AND projected_at IS NULL`, events[3]).Scan(&unprojected))
	require.Equal(t, 1, inRead)
	require.Equal(t, 1, unprojected)

	id := replayRequest(t, pool, sub, nil, now.AddDate(0, 0, -4), now.Add(-time.Minute))
	w := replayWorker(pool, 500)
	runReplays(t, w)

	jobs := jobsOf(t, pool, sub)
	require.Len(t, jobs, 6, "every matching event has exactly one job")
	for i, ev := range events {
		require.Len(t, jobs[ev], 1, "event %d", i)
		j := jobs[ev][0]
		assert.WithinDuration(t, times[i], j.CreatedAt, time.Microsecond, "the job carries its event's created_at")
		assert.Equal(t, ev+":"+sub, j.Key)
		if i == 1 || i == 3 {
			continue // the jobs the test seeded itself, without a group
		}
		assert.Equal(t, dispatchjob.SubscriptionMessageGroup(sub, new("grp-"+ev)), j.Group)
	}
	assert.Empty(t, jobs[other1])
	assert.Empty(t, jobs[other2])

	s := replayOf(t, pool, id)
	assert.Equal(t, "COMPLETED", s.Status)
	assert.EqualValues(t, 4, s.JobsCreated)
	assert.EqualValues(t, 2, s.SkippedExisting)
	assert.EqualValues(t, 6, s.EventsRead)
	assert.EqualValues(t, 0, s.SkippedExpired)

	runReplays(t, w)
	assert.Equal(t, jobs, jobsOf(t, pool, sub), "a second run raises nothing")
}

// A wildcard pattern replays every concrete type of msg_event_types_seen that
// it matches; batches smaller than a type cross the type boundary.
func TestReplay_WildcardPatternResolvesTypesSeen(t *testing.T) {
	pool := replayDB(t, "wildcard")
	now := time.Now().UTC()
	const sub = "sub_rpl_wild0001"
	replaySub(t, pool, sub, "acme:sales:*:created", nil, 0)
	var want []string
	for i := range 2 {
		want = append(want, replayEvent(t, pool, "acme:sales:order:created", nil, now.Add(-time.Duration(10+i)*time.Hour)))
		want = append(want, replayEvent(t, pool, "acme:sales:invoice:created", nil, now.Add(-time.Duration(20+i)*time.Hour)))
	}
	replayEvent(t, pool, "acme:sales:order:cancelled", nil, now.Add(-5*time.Hour))
	replayEvent(t, pool, "acme:hr:order:created", nil, now.Add(-5*time.Hour))
	projectAll(t, pool)

	id := replayRequest(t, pool, sub, nil, now.AddDate(0, 0, -2), now.Add(-time.Minute))
	runReplays(t, replayWorker(pool, 3))

	s := replayOf(t, pool, id)
	assert.Equal(t, "COMPLETED", s.Status)
	assert.Equal(t, []string{"acme:sales:invoice:created", "acme:sales:order:created"}, s.EventTypes)
	jobs := jobsOf(t, pool, sub)
	got := make([]string, 0, len(jobs))
	for ev := range jobs {
		got = append(got, ev)
		assert.Len(t, jobs[ev], 1)
	}
	sort.Strings(got)
	sort.Strings(want)
	assert.Equal(t, want, got)
}

// A subscription with a client replays only that client's events.
func TestReplay_ClientScope(t *testing.T) {
	pool := replayDB(t, "client")
	now := time.Now().UTC()
	const sub, typ = "sub_rpl_clnt0001", "acme:sales:order:created"
	clientA, clientB := "clt_rplclienta001", "clt_rplclientb001"
	replaySub(t, pool, sub, typ, &clientA, 0)
	a1 := replayEvent(t, pool, typ, &clientA, now.Add(-10*time.Hour))
	a2 := replayEvent(t, pool, typ, &clientA, now.Add(-9*time.Hour))
	replayEvent(t, pool, typ, &clientB, now.Add(-8*time.Hour))
	replayEvent(t, pool, typ, nil, now.Add(-7*time.Hour))
	projectAll(t, pool)

	id := replayRequest(t, pool, sub, &clientA, now.AddDate(0, 0, -1), now.Add(-time.Minute))
	runReplays(t, replayWorker(pool, 500))

	jobs := jobsOf(t, pool, sub)
	require.Len(t, jobs, 2)
	assert.Len(t, jobs[a1], 1)
	assert.Len(t, jobs[a2], 1)
	s := replayOf(t, pool, id)
	assert.EqualValues(t, 2, s.EventsRead, "only the client's events are read")
	assert.EqualValues(t, 2, s.JobsCreated)
}

// Events already past the subscription's max age are skipped and counted.
//
// Mutant: ignore expired_before (read from from_at): the old event gets a job
// or is not counted, and this goes red.
func TestReplay_MaxAgeSkipsExpiredEvents(t *testing.T) {
	pool := replayDB(t, "maxage")
	now := time.Now().UTC()
	const sub, typ = "sub_rpl_age00001", "acme:sales:order:created"
	replaySub(t, pool, sub, typ, nil, 86400) // one day
	old := replayEvent(t, pool, typ, nil, now.Add(-72*time.Hour))
	fresh := replayEvent(t, pool, typ, nil, now.Add(-time.Hour))
	projectAll(t, pool)

	id := replayRequest(t, pool, sub, nil, now.AddDate(0, 0, -4), now.Add(-time.Minute))
	runReplays(t, replayWorker(pool, 500))

	jobs := jobsOf(t, pool, sub)
	assert.Empty(t, jobs[old], "an event past the max age gets no job")
	assert.Len(t, jobs[fresh], 1)
	s := replayOf(t, pool, id)
	assert.Equal(t, "COMPLETED", s.Status)
	assert.EqualValues(t, 1, s.JobsCreated)
	assert.EqualValues(t, 1, s.SkippedExpired)
	assert.NotNil(t, s.ExpiredBefore)
}

// A worker stopped between batches (its context cancelled) leaves the saved
// position; a new worker resumes after it: every event ends with exactly one
// job, none twice, none missed, across a type boundary.
//
// Mutant: do not save the position (or save it before the jobs commit): events
// are raised twice or missed, and this goes red.
func TestReplay_ResumesFromTheSavedPosition(t *testing.T) {
	pool := replayDB(t, "resume")
	now := time.Now().UTC()
	const sub = "sub_rpl_resm0001"
	replaySub(t, pool, sub, "acme:sales:*:created", nil, 0)
	var events []string
	for i := range 3 {
		events = append(events, replayEvent(t, pool, "acme:sales:invoice:created", nil, now.Add(-time.Duration(30-i)*time.Hour)))
	}
	for i := range 2 {
		events = append(events, replayEvent(t, pool, "acme:sales:order:created", nil, now.Add(-time.Duration(20-i)*time.Hour)))
	}
	projectAll(t, pool)
	id := replayRequest(t, pool, sub, nil, now.AddDate(0, 0, -2), now.Add(-time.Minute))

	// First worker: stop after its second batch (the one that ends the first
	// type), by cancelling its context.
	ctx, cancel := context.WithCancel(context.Background())
	first := replayWorker(pool, 2)
	var batches int
	first.afterBatch = func() {
		batches++
		if batches == 2 {
			cancel()
		}
	}
	done := make(chan struct{})
	go func() { first.Run(ctx); close(done) }()
	select {
	case <-done:
	case <-time.After(30 * time.Second):
		t.Fatal("the first worker did not stop")
	}
	assert.Equal(t, 2, batches)
	mid := replayOf(t, pool, id)
	assert.Equal(t, "RUNNING", mid.Status)
	assert.EqualValues(t, 3, mid.JobsCreated)
	assert.Len(t, jobsOf(t, pool, sub), 3)

	runReplays(t, replayWorker(pool, 2))

	jobs := jobsOf(t, pool, sub)
	require.Len(t, jobs, 5)
	for _, ev := range events {
		assert.Len(t, jobs[ev], 1, "event %s has exactly one job", ev)
	}
	s := replayOf(t, pool, id)
	assert.Equal(t, "COMPLETED", s.Status)
	assert.EqualValues(t, 5, s.JobsCreated)
	assert.EqualValues(t, 5, s.EventsRead)
}

// A cancel between batches stops the replay: no further jobs, status
// CANCELLED, the jobs already raised remain.
func TestReplay_CancelBetweenBatches(t *testing.T) {
	pool := replayDB(t, "cancel")
	now := time.Now().UTC()
	const sub, typ = "sub_rpl_cncl0001", "acme:sales:order:created"
	replaySub(t, pool, sub, typ, nil, 0)
	for i := range 5 {
		replayEvent(t, pool, typ, nil, now.Add(-time.Duration(10+i)*time.Hour))
	}
	projectAll(t, pool)
	id := replayRequest(t, pool, sub, nil, now.AddDate(0, 0, -1), now.Add(-time.Minute))

	w := replayWorker(pool, 2)
	w.afterBatch = func() {
		_, err := pool.Exec(context.Background(),
			`UPDATE msg_subscription_replays SET status = 'CANCELLED', finished_at = NOW()
			  WHERE id = $1 AND status IN ('PENDING', 'RUNNING')`, id)
		require.NoError(t, err)
	}
	runReplays(t, w)

	assert.Equal(t, "CANCELLED", replayOf(t, pool, id).Status)
	assert.Len(t, jobsOf(t, pool, sub), 2, "the first batch's jobs remain, nothing after")
}

// A replay does not start while an event older than its to_at is still
// unfanned or unprojected, or before to_at plus the settle time; once those
// clear it starts.
//
// Mutant: ignore the start gate: the replay starts at once and the first
// assertion goes red.
func TestReplay_StartGate(t *testing.T) {
	pool := replayDB(t, "gate")
	ctx := context.Background()
	now := time.Now().UTC()
	const sub, typ = "sub_rpl_gate0001", "acme:sales:order:created"
	replaySub(t, pool, sub, typ, nil, 0)
	replayEvent(t, pool, typ, nil, now.Add(-10*time.Hour))
	projectAll(t, pool)

	toAt := now.Add(-time.Hour)
	id := replayRequest(t, pool, sub, nil, now.AddDate(0, 0, -1), toAt)
	clock := toAt.Add(time.Minute)
	w := &ReplayWorker{Pool: pool, BatchSize: 500, Now: func() time.Time { return clock }}
	status := func() string { return replayOf(t, pool, id).Status }

	// An event before to_at that fan-out has not stamped.
	unfanned := replayEvent(t, pool, typ, nil, toAt.Add(-time.Minute))
	_, err := pool.Exec(ctx, `UPDATE msg_events SET fanned_out_at = NULL WHERE id = $1`, unfanned)
	require.NoError(t, err)
	progressed, err := w.Tick(ctx)
	require.NoError(t, err)
	assert.False(t, progressed)
	assert.Equal(t, "PENDING", status(), "an unfanned older event holds the start")

	// Fanned, but not yet projected into the read table.
	_, err = pool.Exec(ctx, `UPDATE msg_events SET fanned_out_at = NOW() WHERE id = $1`, unfanned)
	require.NoError(t, err)
	progressed, err = w.Tick(ctx)
	require.NoError(t, err)
	assert.False(t, progressed)
	assert.Equal(t, "PENDING", status(), "an unprojected older event holds the start")

	// An unfanned event after to_at does not matter; the settle time does.
	projectAll(t, pool)
	late := replayEvent(t, pool, typ, nil, toAt.Add(time.Minute))
	_, err = pool.Exec(ctx, `UPDATE msg_events SET fanned_out_at = NULL WHERE id = $1`, late)
	require.NoError(t, err)
	clock = toAt.Add(9 * time.Second)
	progressed, err = w.Tick(ctx)
	require.NoError(t, err)
	assert.False(t, progressed)
	assert.Equal(t, "PENDING", status(), "to_at plus 10s has not passed")

	clock = toAt.Add(11 * time.Second)
	progressed, err = w.Tick(ctx)
	require.NoError(t, err)
	assert.True(t, progressed)
	assert.Equal(t, "RUNNING", status())

	runReplays(t, w)
	assert.Equal(t, "COMPLETED", status())
	assert.Len(t, jobsOf(t, pool, sub), 2, "the two events before to_at; the later one is live fan-out's")
}

// A replay whose older events are never fanned out does not hold its
// subscription's deliveries without end: after ten minutes it ends FAILED,
// with the reason.
func TestReplay_GivesUpWaitingToStart(t *testing.T) {
	pool := replayDB(t, "giveup")
	ctx := context.Background()
	now := time.Now().UTC()
	const sub, typ = "sub_rpl_give0001", "acme:sales:order:created"
	replaySub(t, pool, sub, typ, nil, 0)
	projectAll(t, pool)

	toAt := now.Add(-time.Hour)
	id := replayRequest(t, pool, sub, nil, now.AddDate(0, 0, -1), toAt)
	stuck := replayEvent(t, pool, typ, nil, toAt.Add(-time.Minute))
	_, err := pool.Exec(ctx, `UPDATE msg_events SET fanned_out_at = NULL WHERE id = $1`, stuck)
	require.NoError(t, err)

	clock := toAt.Add(9 * time.Minute)
	w := &ReplayWorker{Pool: pool, BatchSize: 500, Now: func() time.Time { return clock }}
	progressed, err := w.Tick(ctx)
	require.NoError(t, err)
	assert.False(t, progressed)
	assert.Equal(t, "PENDING", replayOf(t, pool, id).Status, "nine minutes: still waiting")

	clock = toAt.Add(11 * time.Minute)
	progressed, err = w.Tick(ctx)
	require.NoError(t, err)
	assert.True(t, progressed)
	got := replayOf(t, pool, id)
	assert.Equal(t, "FAILED", got.Status)
	require.NotNil(t, got.LastError)
	assert.Contains(t, *got.LastError, "still waiting to be fanned out or projected")
	assert.Empty(t, jobsOf(t, pool, sub), "a replay that never started raises nothing")
}

// A subscription disabled while its replay runs ends the replay CANCELLED,
// with the reason: a DISABLED subscription makes no jobs (owner's ruling
// 2026-12-10).
func TestReplay_SubscriptionDisabledMidReplay(t *testing.T) {
	pool := replayDB(t, "disabled")
	now := time.Now().UTC()
	const sub, typ = "sub_rpl_paus0001", "acme:sales:order:created"
	replaySub(t, pool, sub, typ, nil, 0)
	for i := range 4 {
		replayEvent(t, pool, typ, nil, now.Add(-time.Duration(10+i)*time.Hour))
	}
	projectAll(t, pool)
	id := replayRequest(t, pool, sub, nil, now.AddDate(0, 0, -1), now.Add(-time.Minute))

	w := replayWorker(pool, 2)
	w.afterBatch = func() {
		_, err := pool.Exec(context.Background(), `UPDATE msg_subscriptions SET status = 'DISABLED' WHERE id = $1`, sub)
		require.NoError(t, err)
	}
	runReplays(t, w)

	s := replayOf(t, pool, id)
	assert.Equal(t, "CANCELLED", s.Status)
	require.NotNil(t, s.LastError)
	assert.Contains(t, *s.LastError, "disabled")
	assert.Len(t, jobsOf(t, pool, sub), 2, "only the first batch ran")
}

// A subscription paused while its replay runs keeps replaying: a PAUSED
// subscription still makes jobs, held until it is resumed (owner's ruling
// 2026-12-10).
func TestReplay_SubscriptionPausedMidReplayCarriesOn(t *testing.T) {
	pool := replayDB(t, "paused")
	now := time.Now().UTC()
	const sub, typ = "sub_rpl_paus0001", "acme:sales:order:created"
	replaySub(t, pool, sub, typ, nil, 0)
	for i := range 4 {
		replayEvent(t, pool, typ, nil, now.Add(-time.Duration(10+i)*time.Hour))
	}
	projectAll(t, pool)
	id := replayRequest(t, pool, sub, nil, now.AddDate(0, 0, -1), now.Add(-time.Minute))

	w := replayWorker(pool, 2)
	w.afterBatch = func() {
		_, err := pool.Exec(context.Background(), `UPDATE msg_subscriptions SET status = 'PAUSED' WHERE id = $1`, sub)
		require.NoError(t, err)
	}
	runReplays(t, w)

	s := replayOf(t, pool, id)
	assert.Equal(t, "COMPLETED", s.Status)
	assert.Len(t, jobsOf(t, pool, sub), 4, "every replayed event made its job, to be held")
}

// A batch that keeps failing is retried, then ends the replay FAILED after ten
// consecutive failures (which releases the hold); it never spins.
func TestReplay_FailsAfterTenConsecutiveFailures(t *testing.T) {
	pool := replayDB(t, "failing")
	ctx := context.Background()
	now := time.Now().UTC()
	const sub, typ = "sub_rpl_fail0001", "acme:sales:order:created"
	replaySub(t, pool, sub, typ, nil, 0)
	replayEvent(t, pool, typ, nil, now.Add(-10*time.Hour))
	projectAll(t, pool)
	_, err := pool.Exec(ctx, `
		CREATE FUNCTION replay_refuse_jobs() RETURNS trigger LANGUAGE plpgsql AS
		$$ BEGIN RAISE EXCEPTION 'replay test: jobs refused'; END $$;
		CREATE TRIGGER replay_refuse_jobs BEFORE INSERT ON msg_dispatch_jobs
		FOR EACH ROW EXECUTE FUNCTION replay_refuse_jobs()`)
	require.NoError(t, err)
	id := replayRequest(t, pool, sub, nil, now.AddDate(0, 0, -1), now.Add(-time.Minute))

	w := replayWorker(pool, 500)
	progressed, err := w.Tick(ctx) // starts it
	require.NoError(t, err)
	require.True(t, progressed)
	for i := 1; i <= 10; i++ {
		progressed, err = w.Tick(ctx)
		require.Error(t, err, "attempt %d", i)
		assert.False(t, progressed)
		assert.Equal(t, i, replayOf(t, pool, id).Failures)
	}
	s := replayOf(t, pool, id)
	assert.Equal(t, "FAILED", s.Status)
	require.NotNil(t, s.LastError)
	assert.Contains(t, *s.LastError, "jobs refused")
	progressed, err = w.Tick(ctx)
	require.NoError(t, err)
	assert.False(t, progressed, "a failed replay is left alone")
}

// A count that outruns its statement timeout surfaces as ErrReplayCountTimeout
// (the preview's "too many to count"), and the transaction it ran in is simply
// discarded.
func TestReplay_CountTimesOut(t *testing.T) {
	pool := replayDB(t, "counttimeout")
	ctx := context.Background()
	old := replayCountTimeout
	replayCountTimeout = 200 * time.Millisecond
	t.Cleanup(func() { replayCountTimeout = old })

	// Another transaction holds the read table exclusively, so the count waits.
	blocker, err := pool.Begin(ctx)
	require.NoError(t, err)
	defer func() { _ = blocker.Rollback(ctx) }()
	_, err = blocker.Exec(ctx, `LOCK TABLE msg_events_read IN ACCESS EXCLUSIVE MODE`)
	require.NoError(t, err)

	now := time.Now().UTC()
	err = CountReplayEventsBounded(ctx, pool.Begin, func(q ReplayQuerier) error {
		_, err := CountReplayEvents(ctx, q, []string{"acme:sales:order:created"}, nil, now.Add(-time.Hour), now, 10)
		return err
	})
	assert.ErrorIs(t, err, ErrReplayCountTimeout)
}

// existingJobEvents returns only jobs whose event_id is in the requested batch,
// ignoring jobs for other events of the same subscription inside [lo, hi].
func TestExistingJobEvents_FiltersByEventID(t *testing.T) {
	pool := replayDB(t, "existingfilter")
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Microsecond)
	const sub, typ = "sub_rpl_exf0001", "acme:sales:order:created"
	replaySub(t, pool, sub, typ, nil, 0)

	evRead := replayEvent(t, pool, typ, nil, now.Add(-30*time.Minute))
	evUnproj := replayEvent(t, pool, typ, nil, now.Add(-20*time.Minute))
	evOther := replayEvent(t, pool, "acme:sales:order:other", nil, now.Add(-25*time.Minute))
	evMissing := replayEvent(t, pool, typ, nil, now.Add(-10*time.Minute))
	projectAll(t, pool)

	// Projected jobs in read table (one in batch, one outside batch).
	replayJob(t, pool, evRead, typ, sub, now.Add(-30*time.Minute))
	replayJob(t, pool, evOther, "acme:sales:order:other", sub, now.Add(-25*time.Minute))
	projectAll(t, pool)
	// Unprojected job in write table.
	replayJob(t, pool, evUnproj, typ, sub, now.Add(-20*time.Minute))

	tx, err := pool.Begin(ctx)
	require.NoError(t, err)
	defer func() { _ = tx.Rollback(ctx) }()

	got, err := existingJobEvents(ctx, tx, sub, now.Add(-30*time.Minute), now.Add(-10*time.Minute), []string{evRead, evUnproj, evMissing})
	require.NoError(t, err)
	assert.Equal(t, map[string]bool{evRead: true, evUnproj: true}, got)
}
