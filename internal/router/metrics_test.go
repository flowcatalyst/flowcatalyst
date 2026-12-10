package router

import (
	"sync"
	"testing"
	"time"
)

func TestPoolMetricsCollector_Empty(t *testing.T) {
	c := NewPoolMetricsCollector()
	m := c.Snapshot()

	if m.TotalSuccess != 0 || m.TotalFailure != 0 {
		t.Fatalf("expected zero totals, got %+v", m)
	}
	if m.SuccessRate != 1.0 {
		t.Fatalf("empty success rate should be 1.0, got %v", m.SuccessRate)
	}
	if m.ProcessingTime.SampleCount != 0 {
		t.Fatalf("empty histogram should have 0 samples, got %d", m.ProcessingTime.SampleCount)
	}
}

func TestPoolMetricsCollector_SuccessRecording(t *testing.T) {
	c := NewPoolMetricsCollector()

	c.RecordSuccess(100)
	c.RecordSuccess(200)
	c.RecordSuccess(300)

	m := c.Snapshot()

	if m.TotalSuccess != 3 {
		t.Fatalf("TotalSuccess=%d, want 3", m.TotalSuccess)
	}
	if m.TotalFailure != 0 {
		t.Fatalf("TotalFailure=%d, want 0", m.TotalFailure)
	}
	if m.SuccessRate != 1.0 {
		t.Fatalf("SuccessRate=%v, want 1.0", m.SuccessRate)
	}
	if m.ProcessingTime.SampleCount != 3 {
		t.Fatalf("SampleCount=%d, want 3", m.ProcessingTime.SampleCount)
	}
	// Avg of 100/200/300 = 200; allow 1ms slack for rounding.
	if got := m.ProcessingTime.AvgMs; got < 199.0 || got > 201.0 {
		t.Fatalf("AvgMs=%v, want ~200", got)
	}
}

func TestPoolMetricsCollector_FailureRecording(t *testing.T) {
	c := NewPoolMetricsCollector()

	c.RecordSuccess(100)
	c.RecordFailure(500)

	m := c.Snapshot()
	if m.TotalSuccess != 1 || m.TotalFailure != 1 {
		t.Fatalf("got %+v, want 1/1", m)
	}
	if m.SuccessRate != 0.5 {
		t.Fatalf("SuccessRate=%v, want 0.5", m.SuccessRate)
	}
}

func TestPoolMetricsCollector_TransientNotCounted(t *testing.T) {
	c := NewPoolMetricsCollector()

	c.RecordSuccess(100)
	c.RecordTransient(200)

	m := c.Snapshot()
	// Transient should NOT bump TotalFailure (will be retried), but it
	// IS reflected in the windowed success-rate.
	if m.TotalSuccess != 1 || m.TotalFailure != 0 {
		t.Fatalf("totals=%+v, want 1/0", m)
	}
	// Windowed: 1 success + 1 failure(transient) → 0.5
	if m.Last5Min.SuccessRate != 0.5 {
		t.Fatalf("Last5Min.SuccessRate=%v, want 0.5 (transient counted as window non-success)",
			m.Last5Min.SuccessRate)
	}
}

func TestPoolMetricsCollector_Percentiles(t *testing.T) {
	c := NewPoolMetricsCollector()

	for i := uint64(1); i <= 100; i++ {
		c.RecordSuccess(i)
	}
	m := c.Snapshot()

	// Nearest-rank: p50 of 1..100 = 50, p95 = 95, p99 = 99.
	if got := m.ProcessingTime.P50Ms; got < 49 || got > 51 {
		t.Errorf("P50Ms=%d, want ~50", got)
	}
	if got := m.ProcessingTime.P95Ms; got < 94 || got > 96 {
		t.Errorf("P95Ms=%d, want ~95", got)
	}
	if got := m.ProcessingTime.P99Ms; got < 98 || got > 100 {
		t.Errorf("P99Ms=%d, want ~99", got)
	}
	if m.ProcessingTime.MinMs != 1 {
		t.Errorf("MinMs=%d, want 1", m.ProcessingTime.MinMs)
	}
	if m.ProcessingTime.MaxMs != 100 {
		t.Errorf("MaxMs=%d, want 100", m.ProcessingTime.MaxMs)
	}
}

func TestPoolMetricsCollector_Windowed(t *testing.T) {
	c := NewPoolMetricsCollector()
	for i := range 10 {
		if i%3 == 0 {
			c.RecordFailure(uint64(100 + i*10))
		} else {
			c.RecordSuccess(uint64(100 + i*10))
		}
	}
	m := c.Snapshot()

	if got := m.Last5Min.SuccessCount + m.Last5Min.FailureCount; got != 10 {
		t.Fatalf("Last5Min count=%d, want 10", got)
	}
	if m.Last5Min.ThroughputPerSec <= 0 {
		t.Fatalf("Last5Min throughput should be > 0, got %v", m.Last5Min.ThroughputPerSec)
	}
}

func TestPoolMetricsCollector_RateLimitedWindowed(t *testing.T) {
	c := NewPoolMetricsCollector()
	c.RecordRateLimited()
	c.RecordRateLimited()
	c.RecordRateLimited()

	m := c.Snapshot()

	if m.TotalRateLimited != 3 {
		t.Fatalf("TotalRateLimited=%d, want 3", m.TotalRateLimited)
	}
	if m.Last5Min.RateLimitedCount != 3 {
		t.Fatalf("Last5Min.RateLimitedCount=%d, want 3", m.Last5Min.RateLimitedCount)
	}
	if m.Last30Min.RateLimitedCount != 3 {
		t.Fatalf("Last30Min.RateLimitedCount=%d, want 3", m.Last30Min.RateLimitedCount)
	}
}

func TestPoolMetricsCollector_WindowEviction(t *testing.T) {
	// Use a tiny short window so we can verify samples drop out without
	// relying on real time-of-day.
	c := NewPoolMetricsCollectorWithConfig(MetricsConfig{
		MaxSamples:  100,
		ShortWindow: 50 * time.Millisecond,
		LongWindow:  500 * time.Millisecond,
	})
	c.RecordSuccess(10)
	time.Sleep(100 * time.Millisecond)
	c.RecordSuccess(20)

	m := c.Snapshot()
	// First sample should have dropped out of the short window.
	if m.Last5Min.SuccessCount != 1 {
		t.Fatalf("Last5Min.SuccessCount=%d, want 1 (oldest evicted)", m.Last5Min.SuccessCount)
	}
	// Both still in the long window.
	if m.Last30Min.SuccessCount != 2 {
		t.Fatalf("Last30Min.SuccessCount=%d, want 2", m.Last30Min.SuccessCount)
	}
}

func TestPoolMetricsCollector_Reset(t *testing.T) {
	c := NewPoolMetricsCollector()
	c.RecordSuccess(50)
	c.RecordFailure(60)
	c.RecordRateLimited()
	c.Reset()

	m := c.Snapshot()
	if m.TotalSuccess != 0 || m.TotalFailure != 0 || m.TotalRateLimited != 0 {
		t.Fatalf("Reset failed: %+v", m)
	}
	if m.ProcessingTime.SampleCount != 0 {
		t.Fatalf("Reset failed to clear samples: %d", m.ProcessingTime.SampleCount)
	}
}

func TestPoolMetricsCollector_MaxSamplesBound(t *testing.T) {
	c := NewPoolMetricsCollectorWithConfig(MetricsConfig{
		MaxSamples:  3,
		ShortWindow: 5 * time.Minute,
		LongWindow:  30 * time.Minute,
	})
	for i := 1; i <= 10; i++ {
		c.RecordSuccess(uint64(i))
	}
	m := c.Snapshot()
	if m.TotalSuccess != 10 {
		t.Fatalf("TotalSuccess should track all-time even when buffer wraps: %d", m.TotalSuccess)
	}
	if m.ProcessingTime.SampleCount != 3 {
		t.Fatalf("SampleCount should be capped at MaxSamples=3, got %d", m.ProcessingTime.SampleCount)
	}
	// Most-recent 3 are 8, 9, 10.
	if m.ProcessingTime.MinMs != 8 || m.ProcessingTime.MaxMs != 10 {
		t.Fatalf("expected min=8 max=10, got min=%d max=%d",
			m.ProcessingTime.MinMs, m.ProcessingTime.MaxMs)
	}
}

// R-53: a message ACKed because its group is suppressed by the
// GroupFlushRegistry must show up as its own counter, distinct from
// success/failure/rate-limited — a pool suppressing a flushed group should
// read busy-but-suppressed, not idle. RecordSuppressed does not add a
// latency sample (no HTTP call was made, so there is no duration to record)
// and does not move SuccessRate, which is computed only from
// TotalSuccess/TotalFailure.
func TestPoolMetricsCollector_SuppressedRecording(t *testing.T) {
	c := NewPoolMetricsCollector()

	c.RecordSuccess(100)
	c.RecordSuppressed()
	c.RecordSuppressed()
	c.RecordSuppressed()

	m := c.Snapshot()

	if m.TotalSuppressed != 3 {
		t.Fatalf("TotalSuppressed=%d, want 3", m.TotalSuppressed)
	}
	if m.TotalSuccess != 1 || m.TotalFailure != 0 {
		t.Fatalf("suppressed ACKs must not be counted as success or failure: TotalSuccess=%d TotalFailure=%d",
			m.TotalSuccess, m.TotalFailure)
	}
	if m.SuccessRate != 1.0 {
		t.Fatalf("SuccessRate must be unaffected by suppressed ACKs (1 success / 0 failure): got %v", m.SuccessRate)
	}
	if m.ProcessingTime.SampleCount != 1 {
		t.Fatalf("suppressed ACKs must not add a latency sample; got SampleCount=%d", m.ProcessingTime.SampleCount)
	}

	c.Reset()
	if got := c.Snapshot().TotalSuppressed; got != 0 {
		t.Fatalf("Reset must clear TotalSuppressed, got %d", got)
	}
}

func TestPoolMetricsCollector_MonotonicTimestampsUnderClockStep(t *testing.T) {
	c := NewPoolMetricsCollectorWithConfig(MetricsConfig{
		MaxSamples:  64,
		ShortWindow: 5 * time.Minute,
		LongWindow:  30 * time.Minute,
	})
	// Simulate an NTP backward clock step: an existing sample has a future timestamp.
	future := time.Now().Add(time.Minute)
	c.seedSample(future, 10, true)

	// Subsequent samples must clamp monotonically so binary search invariants hold.
	c.RecordSuccess(20)
	c.RecordFailure(30)

	c.mu.Lock()
	defer c.mu.Unlock()
	if c.sampleCount != 3 {
		t.Fatalf("sampleCount = %d, want 3", c.sampleCount)
	}
	for i := 1; i < c.sampleCount; i++ {
		prev := c.sampleAtLocked(i - 1).tsNs
		cur := c.sampleAtLocked(i).tsNs
		if cur < prev {
			t.Fatalf("sample %d timestamp %d < sample %d timestamp %d", i, cur, i-1, prev)
		}
	}
	if got := c.sampleAtLocked(2).tsNs; got != future.UnixNano() {
		t.Fatalf("clamped sample tsNs = %d, want %d", got, future.UnixNano())
	}
}

func TestPoolMetricsCollector_RateLimitStaleSlotDoesNotWipeNewerBucket(t *testing.T) {
	c := NewPoolMetricsCollectorWithConfig(MetricsConfig{
		MaxSamples:  16,
		ShortWindow: 5 * time.Minute,
		LongWindow:  30 * time.Minute,
	})
	c.mu.Lock()
	nowSlot := time.Now().UnixNano() / c.rlBucketNs
	// Record 3 events in the current slot.
	c.recordRateLimitedAtSlotLocked(nowSlot)
	c.recordRateLimitedAtSlotLocked(nowSlot)
	c.recordRateLimitedAtSlotLocked(nowSlot)
	// Attempt a stale write for an older slot that aliases the exact same bucket index.
	staleSlot := nowSlot - int64(len(c.rlBuckets))
	c.recordRateLimitedAtSlotLocked(staleSlot)
	c.mu.Unlock()

	snap := c.Snapshot()
	if snap.Last5Min.RateLimitedCount != 3 {
		t.Fatalf("Last5Min.RateLimitedCount = %d, want 3 (stale write must not wipe newer bucket)", snap.Last5Min.RateLimitedCount)
	}
	if snap.Last30Min.RateLimitedCount != 3 {
		t.Fatalf("Last30Min.RateLimitedCount = %d, want 3", snap.Last30Min.RateLimitedCount)
	}
}

func TestPoolMetricsCollector_ConcurrentAddAndSnapshotMonotonic(t *testing.T) {
	c := NewPoolMetricsCollectorWithConfig(MetricsConfig{
		MaxSamples:  256,
		ShortWindow: 5 * time.Minute,
		LongWindow:  30 * time.Minute,
	})
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			for i := range 200 {
				c.RecordSuccess(uint64(i))
				c.RecordRateLimited()
				if i%25 == 0 {
					_ = c.Snapshot()
					_, _ = c.CompletionSample(time.Minute)
				}
			}
		})
	}
	wg.Wait()

	c.mu.Lock()
	defer c.mu.Unlock()
	for i := 1; i < c.sampleCount; i++ {
		if c.sampleAtLocked(i).tsNs < c.sampleAtLocked(i-1).tsNs {
			t.Fatalf("out-of-order samples at %d: %d < %d", i, c.sampleAtLocked(i).tsNs, c.sampleAtLocked(i-1).tsNs)
		}
	}
}
