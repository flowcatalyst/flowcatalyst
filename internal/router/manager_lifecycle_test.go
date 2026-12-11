package router

import (
	"context"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/flowcatalyst/flowcatalyst-go/internal/common"
	"github.com/flowcatalyst/flowcatalyst-go/internal/queue"
)

// --- a fake backend, so the poll loop, hot reload and the consumer watchdog
// can be exercised for real rather than by poking at maps ---

const fakeScheme = "faketest"

// fakeQueue is a registered queue backend that hands out a fixed set of
// messages once and then polls empty. It records polls (so a test can tell
// whether intake is running), acks and stops.
type fakeQueue struct {
	name    string
	polls   atomic.Int64
	acks    atomic.Int64
	nacks   atomic.Int64
	stopped atomic.Bool

	mu      sync.Mutex
	pending []common.QueuedMessage
	// pollLog records each Poll call's timestamp and result size, in order.
	// Only consulted by G12's pacing tests, which need to measure the gap
	// between two SPECIFIC consecutive polls (e.g. the one that delivered a
	// batch and the one right after it) — a plain counter comparison taken
	// after some delay can't tell which poll it last observed, and racing
	// that read against an already-completed immediate re-poll is exactly
	// the flake this log avoids.
	pollLog []pollRecord
	// deferred records every Defer, in order, with the delay it asked for.
	deferred []deferRecord
}

type pollRecord struct {
	at   time.Time
	size int
}

type deferRecord struct {
	receipt      string
	delaySeconds uint32
}

var fakeQueues sync.Map // queue name → *fakeQueue

func init() {
	queue.RegisterConsumer(fakeScheme, func(_ context.Context, cfg common.QueueConfig) (queue.Consumer, error) {
		q := &fakeQueue{name: cfg.Name}
		// Last writer wins: a rebuilt consumer replaces the stalled one, which
		// is what a test asserting on a restart wants to observe.
		fakeQueues.Store(cfg.Name, q)
		return q, nil
	})
}

func fakeQueueFor(t *testing.T, name string) *fakeQueue {
	t.Helper()
	v, ok := fakeQueues.Load(name)
	require.Truef(t, ok, "no fake queue built for %q", name)
	return v.(*fakeQueue)
}

func (q *fakeQueue) Identifier() string { return q.name }

func (q *fakeQueue) Poll(ctx context.Context, _ uint32) ([]common.QueuedMessage, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if q.stopped.Load() {
		return nil, queue.ErrStopped
	}
	q.polls.Add(1)
	q.mu.Lock()
	out := q.pending
	q.pending = nil
	q.pollLog = append(q.pollLog, pollRecord{at: time.Now(), size: len(out)})
	q.mu.Unlock()
	return out, nil
}

// pollLogSnapshot returns a copy of the poll log so far.
func (q *fakeQueue) pollLogSnapshot() []pollRecord {
	q.mu.Lock()
	defer q.mu.Unlock()
	return append([]pollRecord(nil), q.pollLog...)
}

func (q *fakeQueue) enqueue(msgs ...common.QueuedMessage) {
	q.mu.Lock()
	q.pending = append(q.pending, msgs...)
	q.mu.Unlock()
}

func (q *fakeQueue) Ack(context.Context, string, string) error   { q.acks.Add(1); return nil }
func (q *fakeQueue) Nack(context.Context, string, *uint32) error { q.nacks.Add(1); return nil }
func (q *fakeQueue) Defer(_ context.Context, receipt string, delay *uint32) error {
	var d uint32
	if delay != nil {
		d = *delay
	}
	q.mu.Lock()
	q.deferred = append(q.deferred, deferRecord{receipt: receipt, delaySeconds: d})
	q.mu.Unlock()
	return nil
}

// deferredSnapshot returns a copy of every Defer this queue has received.
func (q *fakeQueue) deferredSnapshot() []deferRecord {
	q.mu.Lock()
	defer q.mu.Unlock()
	return append([]deferRecord(nil), q.deferred...)
}
func (q *fakeQueue) HonoursDelayedReturn() bool { return true }

// spendDeferralBudget puts rc into the state that makes hasCapacityFor
// pause a consumer whose pools are all full: a budget of one, already
// taken by a deferral not due back for an hour.
func spendDeferralBudget(m *Manager, rc *runningConsumer) {
	m.SetDeferralBudget(1)
	rc.deferrals.add(time.Now().Add(time.Hour))
}
func (q *fakeQueue) Healthy() bool { return !q.stopped.Load() }
func (q *fakeQueue) Stop()         { q.stopped.Store(true) }
func (q *fakeQueue) Metrics(context.Context) (*queue.Metrics, error) {
	return &queue.Metrics{QueueIdentifier: q.name}, nil
}
func (q *fakeQueue) Counters() *queue.Metrics { return nil }

func fakeQueueCfg(name string) common.QueueConfig {
	return common.QueueConfig{Name: name, URI: fakeScheme + "://" + name}
}

func routerCfg(queues []string, pools ...common.PoolConfig) common.RouterConfig {
	cfg := common.RouterConfig{ProcessingPools: pools}
	for _, q := range queues {
		cfg.Queues = append(cfg.Queues, fakeQueueCfg(q))
	}
	return cfg
}

func newTestManager(t *testing.T, med Mediator, tracker *InFlightTracker) *Manager {
	t.Helper()
	m := NewManager(med, tracker)
	m.restartDelay = 10 * time.Millisecond
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = m.Shutdown(ctx)
	})
	return m
}

// afterIdlePace bounds a wait for a message enqueued on a fakeQueue to be
// picked up and handled. fakeQueue answers an empty poll at once, and
// runConsumer then waits its one-second idle pace before the next poll, so a
// message enqueued just after an empty poll is not polled for about a second.
// A test that enqueues after polled(), or straight after Reconfigure (which
// races the consumer's first poll), cannot give the delivery a deadline of a
// second: the deadline and the idle pace end together, and the test fails
// whenever routing and delivery take longer than the gap between the empty
// poll and the start of the wait. This bound covers the idle pace with room
// for routing and delivery on a loaded machine under -race. It is the limit
// of a wait, not a timing pin: a test that pins timing measures it itself.
const afterIdlePace = 5 * time.Second

// polled reports whether the queue has been polled at least atLeast times
// within the window. An idle poll loop sleeps a second between empty polls, so
// tests assert "it is polling at all" rather than a rate.
func polled(t *testing.T, q *fakeQueue, atLeast int64, within time.Duration) bool {
	t.Helper()
	deadline := time.Now().Add(within)
	for time.Now().Before(deadline) {
		if q.polls.Load() >= atLeast {
			return true
		}
		time.Sleep(5 * time.Millisecond)
	}
	return false
}

// --- hot reload ---

// Reconfigure is the whole of hot reload, and it had no test at all. Pools and
// consumers must both reconcile: added, updated in place, and removed.
func TestReconfigureReconcilesPoolsAndConsumers(t *testing.T) {
	m := newTestManager(t, &grMediator{outcome: common.Success(http.StatusOK)}, NewInFlightTracker())
	ctx := context.Background()

	rate := uint32(600)
	require.NoError(t, m.Reconfigure(ctx, routerCfg(
		[]string{"q-a"},
		common.PoolConfig{Code: "FAST", Concurrency: 4, RateLimitPerMinute: &rate},
	)))

	assert.NotNil(t, m.Pool("FAST"))
	assert.NotNil(t, m.Pool(defaultPoolCode), "DEFAULT-POOL is always ensured")
	assert.Equal(t, uint32(4), m.Pool("FAST").Concurrency())
	qa := fakeQueueFor(t, "q-a")
	require.True(t, polled(t, qa, 1, time.Second), "a configured queue must be polled")

	// Re-cap FAST in place, drop it... no: update it, add SLOW, swap the queue.
	require.NoError(t, m.Reconfigure(ctx, routerCfg(
		[]string{"q-b"},
		common.PoolConfig{Code: "FAST", Concurrency: 9},
		common.PoolConfig{Code: "SLOW", Concurrency: 1},
	)))

	assert.Equal(t, uint32(9), m.Pool("FAST").Concurrency(), "an existing pool is re-capped, not rebuilt")
	assert.NotNil(t, m.Pool("SLOW"), "a new pool starts")

	// X-11 / R-26/R-49: a queue dropped from config stops POLLING immediately
	// (asserted below via poll-count going quiet) but its consumer is NOT
	// torn down synchronously — it lingers, addressable for ack/nack, until
	// retireDetachedConsumers (reaper tick) finds nothing left referencing
	// it. See TestDetachedConsumerLingersForAckThenRetires for the full
	// ack-still-resolves pin.
	pollsAtRemoval := qa.polls.Load()
	assert.False(t, qa.stopped.Load(), "a queue dropped from config must NOT have its consumer torn down synchronously")
	time.Sleep(50 * time.Millisecond)
	assert.Equal(t, pollsAtRemoval, qa.polls.Load(), "a queue dropped from config must stop being polled")
	assert.Equal(t, 1, m.retireDetachedConsumers(), "nothing references q-a any more; it retires on the next sweep")
	assert.True(t, qa.stopped.Load(), "a fully-drained detached consumer is torn down by retireDetachedConsumers")

	qb := fakeQueueFor(t, "q-b")
	assert.True(t, polled(t, qb, 1, time.Second), "the new queue must be polled")

	// Removing a pool drains it in the background (X-11) rather than
	// stopping it synchronously; it still leaves the routing map (m.Pool)
	// immediately.
	require.NoError(t, m.Reconfigure(ctx, routerCfg([]string{"q-b"},
		common.PoolConfig{Code: "FAST", Concurrency: 9})))
	assert.Nil(t, m.Pool("SLOW"), "a pool dropped from config is removed from routing immediately")
}

// TestConsumersOutliveTheReconfigureContext pins the lifetime rule. Callers
// hand Reconfigure whatever context they have — a config-sync fetch context, or
// (as the embedded default-broker path did) a 10s bootstrap context with a
// deferred cancel. Inheriting consumer lifetime from it killed every poll loop
// the moment that context expired, and only the stall watchdog brought them
// back.
func TestConsumersOutliveTheReconfigureContext(t *testing.T) {
	m := newTestManager(t, &grMediator{outcome: common.Success(http.StatusOK)}, NewInFlightTracker())

	shortCtx, cancel := context.WithCancel(context.Background())
	require.NoError(t, m.Reconfigure(shortCtx, routerCfg([]string{"q-boot"})))
	cancel() // the caller's context is done the moment it returns

	q := fakeQueueFor(t, "q-boot")
	require.True(t, polled(t, q, 1, 2*time.Second),
		"the consumer must keep polling after the caller's context is cancelled")
	assert.False(t, q.stopped.Load())
}

// --- draining ---

// The property the shutdown sequence depends on: stopping intake must not
// abort work already in the pipeline. Cancelling the consumers instead (which
// is what a run-context cancellation used to do) killed the in-flight delivery
// the drain was about to wait for, so the drain sat out its whole timeout on
// work nothing was going to finish.
func TestStopPollingEndsIntakeButLetsInFlightWorkFinish(t *testing.T) {
	med := newBlockingMediator(1)
	tracker := NewInFlightTracker()
	m := newTestManager(t, med, tracker)
	require.NoError(t, m.Reconfigure(context.Background(), routerCfg([]string{"q-drain"})))

	q := fakeQueueFor(t, "q-drain")
	q.enqueue(common.QueuedMessage{
		Message:         common.Message{ID: "m1", MediationTarget: "http://t/x"},
		ReceiptHandle:   "rh-m1",
		BrokerMessageID: "bk-m1",
		QueueIdentifier: "q-drain",
	})
	med.awaitEntered(t, 1) // the delivery is under way

	m.StopPolling()
	select {
	case <-m.wg.Idle():
	case <-time.After(2 * time.Second):
		t.Fatal("poll loops did not exit after StopPolling")
	}
	require.Equal(t, 1, tracker.Count(), "the in-flight message is still owned")
	polls := q.polls.Load()
	time.Sleep(100 * time.Millisecond)
	assert.Equal(t, polls, q.polls.Load(), "intake must have stopped")

	// The delivery completes on its own and the drain then reaches zero.
	close(med.release)
	drainCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	require.NoError(t, drain(drainCtx, tracker), "the drain must be able to reach zero")
	assert.Equal(t, int64(1), q.acks.Load(), "the in-flight delivery ran to completion and acked")
}

// --- the consumer-restart watchdog ---

// A poll loop wedged inside Poll leaves lastPoll stale; the watchdog rebuilds
// the consumer. Neither the detection nor the escalation had a test.
func TestRestartStalledConsumersRebuildsAndEscalates(t *testing.T) {
	m := newTestManager(t, &grMediator{outcome: common.Success(http.StatusOK)}, NewInFlightTracker())
	require.NoError(t, m.Reconfigure(context.Background(), routerCfg([]string{"q-stall"})))
	ws := NewWarningService(DefaultWarningServiceConfig())
	m.SetWarnings(ws)

	original := fakeQueueFor(t, "q-stall")
	require.True(t, polled(t, original, 1, time.Second))

	// Nothing is stalled yet: a threshold longer than this consumer's idle time
	// must not restart it.
	assert.Equal(t, 0, m.RestartStalledConsumers(context.Background(), time.Hour))

	// Any positive threshold shorter than the age of the last poll is a stall.
	//
	// R-26/R-49: a restart DETACHES the old consumer rather than tearing it
	// down synchronously — "stalled" is a judgement about the poll loop, not
	// about whatever the consumer might still be carrying in-flight, and the
	// 2026-09-01 incident this watchdog exists to fix was made worse (not
	// better) by killing healthy in-flight work on every restart. So the old
	// consumer is NOT stopped here; it lingers (ack-addressable) until
	// retireDetachedConsumers finds nothing left referencing its queue — see
	// TestRestartStalledConsumer_DoesNotAbortInFlight for the full pin.
	time.Sleep(20 * time.Millisecond)
	assert.Equal(t, 1, m.RestartStalledConsumers(context.Background(), 10*time.Millisecond))
	assert.False(t, original.stopped.Load(), "the wedged consumer is detached, not torn down synchronously")
	rebuilt := fakeQueueFor(t, "q-stall")
	assert.NotSame(t, original, rebuilt, "a fresh consumer replaces it")
	assert.True(t, polled(t, rebuilt, 1, time.Second), "the replacement polls")

	// Repeated restarts escalate to CRITICAL.
	for range consumerRestartCriticalAfter {
		time.Sleep(15 * time.Millisecond)
		m.RestartStalledConsumers(context.Background(), 10*time.Millisecond)
	}
	assert.NotEmpty(t, ws.BySeverity(WarningCritical),
		"a consumer that keeps stalling must escalate to CRITICAL")
}

// A drain stops every poll loop on purpose, which makes every lastPoll stale.
// The watchdog must not read that as a fleet-wide stall and re-open intake
// behind the drain's back.
func TestRestartSkippedWhileDraining(t *testing.T) {
	m := newTestManager(t, &grMediator{outcome: common.Success(http.StatusOK)}, NewInFlightTracker())
	require.NoError(t, m.Reconfigure(context.Background(), routerCfg([]string{"q-quiet"})))
	q := fakeQueueFor(t, "q-quiet")
	require.True(t, polled(t, q, 1, time.Second))

	m.StopPolling()
	time.Sleep(20 * time.Millisecond)

	assert.Equal(t, 0, m.RestartStalledConsumers(context.Background(), 10*time.Millisecond),
		"no consumer may be respawned once polling has been stopped for a drain")
	assert.False(t, q.stopped.Load(), "and the existing consumer is left alone to finish acking")
}

// --- per-queue backpressure ---

// Poll-level backpressure is judged by the pools a queue's own traffic feeds,
// and (2026-09-22) a queue keeps polling while ANY of them has room — or,
// with all of them full, while its deferral budget lasts. It pauses only
// when every pool it feeds is full AND the budget is spent: the one state in
// which a poll could do nothing but bounce the whole batch.
func TestBackpressureFollowsTheQueuesOwnPools(t *testing.T) {
	m := newTestManager(t, &grMediator{outcome: common.Success(http.StatusOK)}, nil)
	require.NoError(t, m.Reconfigure(context.Background(), routerCfg(nil,
		common.PoolConfig{Code: "BUSY", Concurrency: 1},
		common.PoolConfig{Code: "IDLE", Concurrency: 1},
	)))
	busy := m.Pool("BUSY")
	require.NotNil(t, busy)

	rc := &runningConsumer{}
	assert.True(t, m.hasCapacityFor(rc), "with nothing routed yet, any pool with room admits the first batch")

	rc.setPools([]string{"BUSY"})
	assert.True(t, m.hasCapacityFor(rc))

	// Fill BUSY's pre-dispatch buffer.
	busy.queueSize.Store(busy.queueCapacity())
	assert.True(t, m.hasCapacityFor(rc),
		"a queue whose only known pool is full keeps polling while it has deferral budget — "+
			"the last batch's destinations are not the whole queue, and deferring what is in the way is how it finds the rest")

	spendDeferralBudget(m, rc)
	assert.False(t, m.hasCapacityFor(rc),
		"with every pool it feeds full AND the budget spent, a poll could only bounce the batch whole: pause")

	rc.setPools([]string{"IDLE"})
	assert.True(t, m.hasCapacityFor(rc),
		"a queue feeding an idle pool must keep flowing even though BUSY is saturated and the budget is spent")

	rc.setPools([]string{"BUSY", "IDLE"})
	assert.True(t, m.hasCapacityFor(rc),
		"one pool with room among the queue's destinations is enough: BUSY's messages are deferred, IDLE's flow")

	// A pool that disappears under a reconfigure falls back rather than wedging.
	rc.setPools([]string{"GONE"})
	assert.True(t, m.hasCapacityFor(rc))
}

// --- drain semantics ---

func TestDrainWaitsForZeroThenReturns(t *testing.T) {
	tracker := NewInFlightTracker()
	im := common.NewInFlightMessage(&common.Message{ID: "m1"}, "b1", "q", "batch", "rh")
	tracker.Register(im)

	go func() {
		time.Sleep(50 * time.Millisecond)
		tracker.Remove("m1", "b1")
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	require.NoError(t, drain(ctx, tracker))
	assert.Equal(t, 0, tracker.Count())
}

func TestDrainReturnsImmediatelyWhenEmptyAndErrsOnTimeout(t *testing.T) {
	tracker := NewInFlightTracker()
	ctx := context.Background()
	require.NoError(t, drain(ctx, tracker), "an empty tracker drains at once")

	tracker.Register(common.NewInFlightMessage(&common.Message{ID: "stuck"}, "b", "q", "", "rh"))
	timeout, cancel := context.WithTimeout(ctx, 100*time.Millisecond)
	defer cancel()
	err := drain(timeout, tracker)
	require.ErrorIs(t, err, context.DeadlineExceeded,
		"a drain that cannot finish must report it rather than hang")
}

// Shutdown is not terminal — in standby mode it runs on leadership loss and a
// regain reconfigures the same Manager. A consumer root that stayed cancelled
// would make every later consumer die on arrival.
func TestManagerIsReusableAfterShutdown(t *testing.T) {
	m := newTestManager(t, &grMediator{outcome: common.Success(http.StatusOK)}, NewInFlightTracker())
	ctx := context.Background()
	require.NoError(t, m.Reconfigure(ctx, routerCfg([]string{"q-ha"})))
	require.True(t, polled(t, fakeQueueFor(t, "q-ha"), 1, time.Second))

	shutCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	require.NoError(t, m.Shutdown(shutCtx))
	assert.Equal(t, 0, m.PoolCount())

	// Leadership regained.
	require.NoError(t, m.Reconfigure(ctx, routerCfg([]string{"q-ha"})))
	require.True(t, polled(t, fakeQueueFor(t, "q-ha"), 1, 2*time.Second),
		"consumers started after a shutdown must run under a live root context")
}
