package router

import (
	"context"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/flowcatalyst/flowcatalyst-go/internal/common"
	"github.com/flowcatalyst/flowcatalyst-go/internal/queue"
)

func TestCircuitBreakerLockFreeSuccessPathAndRecovery(t *testing.T) {
	cfg := BreakerConfig{
		FailureRateThreshold: 0.5,
		MinCalls:             4,
		BufferSize:           4,
		ResetTimeout:         20 * time.Millisecond,
		SuccessThreshold:     2,
	}
	cb := NewCircuitBreaker(cfg)

	// Fill the sliding window with successes so allSuccessFull latches true.
	for range 10 {
		require.NoError(t, cb.Allow())
		cb.RecordSuccess()
	}
	assert.True(t, cb.allSuccessFull.Load(), "steady-state full success window should latch fast path")
	assert.Equal(t, CircuitClosed, cb.State())

	// Failures must break out of the fast path and trip the breaker open once
	// the failure rate reaches 50% (2 of 4).
	require.NoError(t, cb.Allow())
	cb.RecordFailure()
	assert.False(t, cb.allSuccessFull.Load())
	assert.Equal(t, CircuitClosed, cb.State())

	require.NoError(t, cb.Allow())
	cb.RecordFailure()
	assert.Equal(t, CircuitOpen, cb.State())
	assert.Error(t, cb.Allow())

	// Wait for reset timeout, probe through half-open back to closed.
	time.Sleep(30 * time.Millisecond)
	for range 2 {
		require.NoError(t, cb.Allow())
		cb.RecordSuccess()
	}
	assert.Equal(t, CircuitClosed, cb.State())

	// After a full clean window, allSuccessFull must latch true again.
	for range 4 {
		require.NoError(t, cb.Allow())
		cb.RecordSuccess()
	}
	assert.True(t, cb.allSuccessFull.Load())
}

func TestPoolMetricsRingWrapAndCumulativeHistogram(t *testing.T) {
	c := NewPoolMetricsCollectorWithConfig(MetricsConfig{
		MaxSamples:  8,
		ShortWindow: time.Minute,
		LongWindow:  5 * time.Minute,
	})
	// Record 20 samples so the 8-entry circular ring wraps more than twice.
	durations := []uint64{1, 5, 10, 25, 50, 100, 250, 500, 1000, 2500, 5000, 10000, 15000}
	for i := range 20 {
		d := durations[i%len(durations)]
		if i%4 == 0 {
			c.RecordFailure(d)
		} else {
			c.RecordSuccess(d)
		}
	}

	snap := c.Snapshot()
	assert.Equal(t, uint64(15), snap.TotalSuccess)
	assert.Equal(t, uint64(5), snap.TotalFailure)
	assert.InDelta(t, 0.75, snap.SuccessRate, 0.001)

	// Circular ring keeps only the latest 8 samples (indices 12..19):
	// i=12 (fail), 13, 14, 15 (ok), 16 (fail), 17, 18, 19 (ok) -> 6/8 = 0.75.
	assert.InDelta(t, 0.75, snap.Last5Min.SuccessRate, 0.001)

	h := c.HistogramSnapshot()
	assert.Equal(t, uint64(20), h.Count)
	// Bounds are monotonically non-decreasing cumulative counts.
	for i := 1; i < len(h.Counts); i++ {
		assert.GreaterOrEqual(t, h.Counts[i], h.Counts[i-1], "bucket %d must be cumulative", i)
	}
	// Observations > 10s (durations[12]=15000, recorded once at i=12) are in +Inf
	// only, so the highest finite bucket holds 19.
	assert.Equal(t, uint64(19), h.Counts[len(h.Counts)-1])
}

func TestWarningServiceFIFOEvictionAfterRemovals(t *testing.T) {
	s := NewWarningService(WarningServiceConfig{MaxWarnings: 10})
	ids := make([]string, 0, 10)
	for i := range 10 {
		ids = append(ids, s.Add(WarningCategoryConfiguration, WarningWarning, fmt.Sprintf("w-%d", i), "test"))
	}
	// Remove the oldest two manually; add two more to reach capacity again.
	assert.True(t, s.Remove(ids[0]))
	assert.True(t, s.Remove(ids[1]))
	ids = append(ids, s.Add(WarningCategoryConfiguration, WarningWarning, "w-10", "test"))
	ids = append(ids, s.Add(WarningCategoryConfiguration, WarningWarning, "w-11", "test"))
	require.Equal(t, 10, s.Count())

	// Next Add triggers 10% (1 entry) eviction: must skip already-deleted ids[0], ids[1]
	// and evict ids[2], keeping ids[3..11] plus the new entry.
	newest := s.Add(WarningCategoryConfiguration, WarningWarning, "w-12", "test")
	assert.Equal(t, 10, s.Count())

	present := make(map[string]bool)
	for _, w := range s.All() {
		present[w.ID] = true
	}
	assert.False(t, present[ids[2]], "oldest live warning must be evicted")
	assert.True(t, present[ids[3]], "newer warning must remain")
	assert.True(t, present[newest], "newly added warning must be present")
}

type concurrentPollConsumer struct {
	id          string
	activePolls atomic.Int32
	peakPolls   atomic.Int32
	gate        chan struct{}
}

func (c *concurrentPollConsumer) Identifier() string         { return c.id }
func (c *concurrentPollConsumer) HonoursDelayedReturn() bool { return true }
func (c *concurrentPollConsumer) Healthy() bool              { return true }
func (c *concurrentPollConsumer) Stop()                      {}
func (c *concurrentPollConsumer) SupportsConcurrentPolls() bool {
	return true
}
func (c *concurrentPollConsumer) Ack(context.Context, string, string) error    { return nil }
func (c *concurrentPollConsumer) Nack(context.Context, string, *uint32) error  { return nil }
func (c *concurrentPollConsumer) Defer(context.Context, string, *uint32) error { return nil }
func (c *concurrentPollConsumer) Metrics(context.Context) (*queue.Metrics, error) {
	return nil, nil
}
func (c *concurrentPollConsumer) Counters() *queue.Metrics { return nil }
func (c *concurrentPollConsumer) Poll(ctx context.Context, _ uint32) ([]common.QueuedMessage, error) {
	cur := c.activePolls.Add(1)
	for {
		prev := c.peakPolls.Load()
		if cur <= prev || c.peakPolls.CompareAndSwap(prev, cur) {
			break
		}
	}
	defer c.activePolls.Add(-1)
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-c.gate:
		return nil, nil
	}
}

func TestConcurrentPollerSpawnsConfiguredConnections(t *testing.T) {
	const scheme = "test-concurrent-poller"
	consumer := &concurrentPollConsumer{id: "q-multi", gate: make(chan struct{})}
	queue.RegisterConsumer(scheme, func(context.Context, common.QueueConfig) (queue.Consumer, error) {
		return consumer, nil
	})

	m := NewManager(&grMediator{outcome: common.Success(200)}, NewInFlightTracker())
	cfg := common.RouterConfig{
		ProcessingPools: []common.PoolConfig{{Code: defaultPoolCode, Concurrency: 4}},
		Queues: []common.QueueConfig{{
			Name:        "q-multi",
			URI:         scheme + "://q-multi",
			Connections: 4,
		}},
	}
	require.NoError(t, m.Reconfigure(context.Background(), cfg))
	t.Cleanup(func() {
		close(consumer.gate)
		_ = m.Shutdown(context.Background())
	})

	require.Eventually(t, func() bool {
		return consumer.peakPolls.Load() == 4
	}, 2*time.Second, 10*time.Millisecond, "expected 4 concurrent poll loops for Connections=4")
}
