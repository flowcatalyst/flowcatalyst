package router

import (
	"math"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/flowcatalyst/flowcatalyst-go/internal/common"
)

// MetricsConfig configures the windowed sample buffer.
type MetricsConfig struct {
	MaxSamples  int
	ShortWindow time.Duration
	LongWindow  time.Duration
}

// DefaultMetricsConfig returns the default tuning (10k samples,
// 5 min short, 30 min long).
func DefaultMetricsConfig() MetricsConfig {
	return MetricsConfig{
		MaxSamples:  10000,
		ShortWindow: 5 * time.Minute,
		LongWindow:  30 * time.Minute,
	}
}

// metricSample is one record in the rolling circular buffer. Storing tsNs as
// int64 keeps it 24 B and pointer-free (noscan), so the GC never scans the
// 10k-entry sample ring.
type metricSample struct {
	tsNs       int64
	durationMs uint64
	success    bool
}

type rateLimitBucket struct {
	slot  int64
	count uint64
}

// PoolMetricsCollector aggregates per-pool throughput + latency for the
// dashboard. Uses a sorted snapshot for percentiles instead of a
// histogram library to avoid pulling in
// a new dep — at MaxSamples=10000 a sort.Slice on a snapshot copy runs
// in well under a millisecond, and the snapshot only happens when
// /monitoring/pool-stats is requested.
type PoolMetricsCollector struct {
	cfg MetricsConfig

	totalSuccess     atomic.Uint64
	totalFailure     atomic.Uint64
	totalRateLimited atomic.Uint64
	totalSuppressed  atomic.Uint64

	// Cumulative mediation-latency histogram, emitted as the Prometheus
	// fc_mediation_duration_seconds histogram. Monotonic across the process
	// lifetime — distinct from the sliding `samples` window used for the
	// dashboard percentiles. durationBuckets[i] stores the NON-cumulative
	// count for bucket i (1 atomic Add per observation instead of 11);
	// HistogramSnapshot computes the cumulative "le" prefix sums on scrape.
	durationCount   atomic.Uint64
	durationSumMs   atomic.Uint64
	durationBuckets [len(mediationBucketsSeconds)]atomic.Uint64

	mu          sync.Mutex
	samples     []metricSample // circular ring buffer, oldest at sampleHead
	sampleHead  int
	sampleCount int
	rlBucketNs  int64
	rlBuckets   []rateLimitBucket // fixed time-bucket ring for rate-limit counts
}

// mediationBucketsSeconds are the Prometheus histogram upper bounds (seconds)
// for fc_mediation_duration_seconds — the default client_golang latency
// buckets. (+Inf is implicit in the exposition.)
var mediationBucketsSeconds = [...]float64{0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10}

// mediationBucketsMs mirrors mediationBucketsSeconds in whole milliseconds so
// observeDuration compares integers with no float conversion.
var mediationBucketsMs = [...]uint64{5, 10, 25, 50, 100, 250, 500, 1000, 2500, 5000, 10000}

// MediationHistogram is a cumulative-histogram snapshot for Prometheus.
type MediationHistogram struct {
	Bounds     []float64
	Counts     []uint64 // cumulative count of observations <= Bounds[i]
	SumSeconds float64
	Count      uint64
}

// NewPoolMetricsCollector builds a collector with default tuning.
func NewPoolMetricsCollector() *PoolMetricsCollector {
	return NewPoolMetricsCollectorWithConfig(DefaultMetricsConfig())
}

// NewPoolMetricsCollectorWithConfig builds a collector with the supplied
// tuning. Test/bench code uses this to dial windows down to seconds.
func NewPoolMetricsCollectorWithConfig(cfg MetricsConfig) *PoolMetricsCollector {
	if cfg.MaxSamples <= 0 {
		cfg.MaxSamples = 10000
	}
	if cfg.ShortWindow <= 0 {
		cfg.ShortWindow = 5 * time.Minute
	}
	if cfg.LongWindow <= 0 {
		cfg.LongWindow = 30 * time.Minute
	}
	// Size the rate-limit time buckets to cover LongWindow at ~ShortWindow/10
	// resolution (e.g., 30s buckets for 5m/30m -> 61 buckets = ~1 KiB), clamped
	// so short test windows also expire cleanly.
	rlWidth := max(cfg.ShortWindow/10, time.Millisecond)
	rlCount := min(max(int((cfg.LongWindow+rlWidth-1)/rlWidth)+1, 1), 360)
	if int64(rlCount)*int64(rlWidth) < int64(cfg.LongWindow) {
		rlWidth = (cfg.LongWindow + time.Duration(rlCount-1)) / time.Duration(rlCount)
	}
	rlBuckets := make([]rateLimitBucket, rlCount)
	for i := range rlBuckets {
		rlBuckets[i].slot = -1
	}
	return &PoolMetricsCollector{
		cfg:        cfg,
		rlBucketNs: int64(rlWidth),
		rlBuckets:  rlBuckets,
	}
}

// RecordSuccess records a successful delivery. duration_ms = mediator
// wall time, used for latency percentiles.
func (c *PoolMetricsCollector) RecordSuccess(durationMs uint64) {
	c.totalSuccess.Add(1)
	c.addSample(durationMs, true)
}

// RecordFailure records a permanent failure (ERROR_CONFIG / ERROR_CONNECTION).
// Counts toward the failure total and lowers success rate.
func (c *PoolMetricsCollector) RecordFailure(durationMs uint64) {
	c.totalFailure.Add(1)
	c.addSample(durationMs, false)
}

// RecordTransient records a transient error (ERROR_PROCESS — message will
// be retried). Does NOT bump total_failure, but does add a
// non-success sample so windowed success-rate reflects current state.
func (c *PoolMetricsCollector) RecordTransient(durationMs uint64) {
	c.addSample(durationMs, false)
}

// RecordSuppressed records a message ACKed without delivery because its
// group is currently suppressed by the GroupFlushRegistry (R-53: a
// suppressed ACK previously left no pool metric at all, so a flushed pool
// read idle rather than busy-but-suppressed). Does NOT add a latency
// sample — like RecordRateLimited, this isn't a delivery attempt: no HTTP
// call was made and no mediation duration exists to record.
func (c *PoolMetricsCollector) RecordSuppressed() {
	c.totalSuppressed.Add(1)
}

// RecordRateLimited records a rate-limit event (either internal limiter
// or HTTP 429 from destination). Does NOT add a latency sample — these
// aren't delivery attempts.
func (c *PoolMetricsCollector) RecordRateLimited() {
	c.totalRateLimited.Add(1)

	c.mu.Lock()
	slot := time.Now().UnixNano() / c.rlBucketNs
	c.recordRateLimitedAtSlotLocked(slot)
	c.mu.Unlock()
}

func (c *PoolMetricsCollector) recordRateLimitedAtSlotLocked(slot int64) {
	idx := int(slot % int64(len(c.rlBuckets)))
	if idx < 0 {
		idx += len(c.rlBuckets)
	}
	b := &c.rlBuckets[idx]
	if b.slot > slot {
		return
	}
	if b.slot != slot {
		*b = rateLimitBucket{slot: slot}
	}
	b.count++
}

// Reset clears every counter and sample. Test helper.
func (c *PoolMetricsCollector) Reset() {
	c.totalSuccess.Store(0)
	c.totalFailure.Store(0)
	c.totalRateLimited.Store(0)
	c.totalSuppressed.Store(0)
	c.durationCount.Store(0)
	c.durationSumMs.Store(0)
	for i := range c.durationBuckets {
		c.durationBuckets[i].Store(0)
	}
	c.mu.Lock()
	c.sampleHead = 0
	c.sampleCount = 0
	for i := range c.rlBuckets {
		c.rlBuckets[i] = rateLimitBucket{slot: -1}
	}
	c.mu.Unlock()
}

// observeDuration records one mediation into the cumulative histogram.
// Increments only the first matching bucket; HistogramSnapshot sums them.
func (c *PoolMetricsCollector) observeDuration(durationMs uint64) {
	c.durationCount.Add(1)
	c.durationSumMs.Add(durationMs)
	for i, ub := range mediationBucketsMs {
		if durationMs <= ub {
			c.durationBuckets[i].Add(1)
			return
		}
	}
}

// HistogramSnapshot returns the cumulative mediation-latency histogram.
func (c *PoolMetricsCollector) HistogramSnapshot() MediationHistogram {
	counts := make([]uint64, len(c.durationBuckets))
	var cum uint64
	for i := range c.durationBuckets {
		cum += c.durationBuckets[i].Load()
		counts[i] = cum
	}
	bounds := make([]float64, len(mediationBucketsSeconds))
	copy(bounds, mediationBucketsSeconds[:])
	return MediationHistogram{
		Bounds:     bounds,
		Counts:     counts,
		SumSeconds: float64(c.durationSumMs.Load()) / 1000.0,
		Count:      c.durationCount.Load(),
	}
}

func (c *PoolMetricsCollector) addSample(durationMs uint64, success bool) {
	c.observeDuration(durationMs)

	c.mu.Lock()
	defer c.mu.Unlock()
	nowNs := time.Now().UnixNano()
	if c.sampleCount > 0 {
		if last := c.sampleAtLocked(c.sampleCount - 1).tsNs; nowNs < last {
			nowNs = last
		}
	}
	cutoffNs := nowNs - int64(c.cfg.LongWindow)
	// Drop samples older than the long window from the ring head.
	for c.sampleCount > 0 && c.samples[c.sampleHead].tsNs < cutoffNs {
		c.sampleHead++
		if c.sampleHead == len(c.samples) {
			c.sampleHead = 0
		}
		c.sampleCount--
	}
	c.pushSampleLocked(metricSample{tsNs: nowNs, durationMs: durationMs, success: success})
}

// pushSampleLocked appends one sample to the circular ring, growing up to
// cfg.MaxSamples and overwriting the oldest entry once full. Caller holds c.mu.
func (c *PoolMetricsCollector) pushSampleLocked(s metricSample) {
	if c.sampleCount == len(c.samples) {
		if len(c.samples) < c.cfg.MaxSamples {
			newCap := min(max(len(c.samples)*2, 64), c.cfg.MaxSamples)
			grown := make([]metricSample, newCap)
			if c.sampleCount > 0 {
				first := copy(grown, c.samples[c.sampleHead:])
				if first < c.sampleCount {
					copy(grown[first:], c.samples[:c.sampleCount-first])
				}
			}
			c.samples = grown
			c.sampleHead = 0
			c.samples[c.sampleCount] = s
			c.sampleCount++
			return
		}
		// Ring is at MaxSamples: overwrite oldest and advance head.
		c.samples[c.sampleHead] = s
		c.sampleHead++
		if c.sampleHead == len(c.samples) {
			c.sampleHead = 0
		}
		return
	}
	idx := c.sampleHead + c.sampleCount
	if idx >= len(c.samples) {
		idx -= len(c.samples)
	}
	c.samples[idx] = s
	c.sampleCount++
}

// seedSample appends a backdated sample directly into the ring for whitebox tests.
func (c *PoolMetricsCollector) seedSample(ts time.Time, durationMs uint64, success bool) {
	c.mu.Lock()
	c.pushSampleLocked(metricSample{tsNs: ts.UnixNano(), durationMs: durationMs, success: success})
	c.mu.Unlock()
}

// sampleAtLocked returns the i-th oldest sample (0 <= i < sampleCount). Caller
// holds c.mu.
func (c *PoolMetricsCollector) sampleAtLocked(i int) metricSample {
	idx := c.sampleHead + i
	if idx >= len(c.samples) {
		idx -= len(c.samples)
	}
	return c.samples[idx]
}

// CompletionRate estimates the pool's current throughput in deliveries per
// second from the completions recorded within the last window: their count
// over the time since the OLDEST of them, not over the whole window — a
// pool that woke up thirty seconds ago after a quiet hour is running at the
// rate of those thirty seconds, and dividing by the window would report a
// tenth of it. Reports ok=false with no completion in the window at all;
// callers pick their own fallback. Feeds Pool.admissionDelay.
func (c *PoolMetricsCollector) CompletionRate(window time.Duration) (perSec float64, ok bool) {
	n, span := c.CompletionSample(window)
	if n == 0 {
		return 0, false
	}
	return float64(n) / span.Seconds(), true
}

// CompletionSample reports how many completions were recorded within the
// last window and the span they cover (time since the oldest, floored at a
// second: one completion a moment ago is one per second at most, not one per
// nanosecond). n == 0 means nothing completed in the window. Callers that
// need to know whether a rate is trustworthy — not just whether one exists —
// look at n.
func (c *PoolMetricsCollector) CompletionSample(window time.Duration) (n int, span time.Duration) {
	c.mu.Lock()
	nowNs := time.Now().UnixNano()
	cutoffNs := nowNs - int64(window)
	lo, hi := 0, c.sampleCount
	for lo < hi {
		mid := int(uint(lo+hi) >> 1)
		if c.sampleAtLocked(mid).tsNs < cutoffNs {
			lo = mid + 1
		} else {
			hi = mid
		}
	}
	n = c.sampleCount - lo
	var oldestNs int64
	if n > 0 {
		oldestNs = c.sampleAtLocked(lo).tsNs
	}
	c.mu.Unlock()
	if n == 0 {
		return 0, 0
	}
	return n, max(time.Duration(nowNs-oldestNs), time.Second)
}

// Snapshot returns the dashboard-shaped metrics. Safe to call at any
// time; copies are taken under the lock.
func (c *PoolMetricsCollector) Snapshot() common.EnhancedPoolMetrics {
	totalSuccess := c.totalSuccess.Load()
	totalFailure := c.totalFailure.Load()
	totalRateLimited := c.totalRateLimited.Load()
	totalSuppressed := c.totalSuppressed.Load()

	c.mu.Lock()
	nowNs := time.Now().UnixNano()
	shortCutoffNs := nowNs - int64(c.cfg.ShortWindow)
	longCutoffNs := nowNs - int64(c.cfg.LongWindow)
	nowSlot := nowNs / c.rlBucketNs
	shortMinSlot := shortCutoffNs / c.rlBucketNs
	longMinSlot := longCutoffNs / c.rlBucketNs

	// Copy ring in chronological order so percentile sort doesn't reorder live state.
	samples := make([]metricSample, c.sampleCount)
	if c.sampleCount > 0 {
		first := copy(samples, c.samples[c.sampleHead:min(len(c.samples), c.sampleHead+c.sampleCount)])
		if first < c.sampleCount {
			copy(samples[first:], c.samples[:c.sampleCount-first])
		}
	}
	var rateLimited5m, rateLimited30m uint64
	for i := range c.rlBuckets {
		b := c.rlBuckets[i]
		if b.slot < 0 || b.slot > nowSlot {
			continue
		}
		if b.slot >= longMinSlot {
			rateLimited30m += b.count
		}
		if b.slot >= shortMinSlot {
			rateLimited5m += b.count
		}
	}
	c.mu.Unlock()

	short := filterSamples(samples, shortCutoffNs)
	long := filterSamples(samples, longCutoffNs)

	successRate := 1.0
	if total := totalSuccess + totalFailure; total > 0 {
		successRate = float64(totalSuccess) / float64(total)
	}

	last5 := windowedFromSamples(short, c.cfg.ShortWindow)
	last5.RateLimitedCount = rateLimited5m
	last30 := windowedFromSamples(long, c.cfg.LongWindow)
	last30.RateLimitedCount = rateLimited30m

	return common.EnhancedPoolMetrics{
		TotalSuccess:     totalSuccess,
		TotalFailure:     totalFailure,
		TotalRateLimited: totalRateLimited,
		TotalSuppressed:  totalSuppressed,
		SuccessRate:      successRate,
		ProcessingTime:   processingTimeFromSamples(samples),
		Last5Min:         last5,
		Last30Min:        last30,
	}
}

// filterSamples returns the suffix of samples with tsNs >= cutoffNs using
// binary search (samples are in monotonic insert order).
func filterSamples(samples []metricSample, cutoffNs int64) []metricSample {
	lo, hi := 0, len(samples)
	for lo < hi {
		mid := int(uint(lo+hi) >> 1)
		if samples[mid].tsNs < cutoffNs {
			lo = mid + 1
		} else {
			hi = mid
		}
	}
	return samples[lo:]
}

func windowedFromSamples(samples []metricSample, window time.Duration) common.WindowedMetrics {
	var success, failure uint64
	for _, s := range samples {
		if s.success {
			success++
		} else {
			failure++
		}
	}
	total := success + failure
	successRate := 1.0
	if total > 0 {
		successRate = float64(success) / float64(total)
	}
	throughput := 0.0
	if secs := window.Seconds(); secs > 0 {
		throughput = float64(total) / secs
	}
	return common.WindowedMetrics{
		SuccessCount:       success,
		FailureCount:       failure,
		SuccessRate:        successRate,
		ThroughputPerSec:   throughput,
		ProcessingTime:     processingTimeFromSamples(samples),
		WindowStart:        time.Now().Add(-window),
		WindowDurationSecs: uint64(window.Seconds()),
	}
}

// processingTimeFromSamples computes latency aggregates incl. p50/p95/p99.
// Empty input returns the zero value.
func processingTimeFromSamples(samples []metricSample) common.ProcessingTimeMetrics {
	if len(samples) == 0 {
		return common.ProcessingTimeMetrics{}
	}
	durations := make([]uint64, len(samples))
	var sum uint64
	for i, s := range samples {
		durations[i] = s.durationMs
		sum += s.durationMs
	}
	slices.Sort(durations)

	avg := float64(sum) / float64(len(durations))
	return common.ProcessingTimeMetrics{
		AvgMs:       avg,
		MinMs:       durations[0],
		MaxMs:       durations[len(durations)-1],
		P50Ms:       quantile(durations, 0.50),
		P95Ms:       quantile(durations, 0.95),
		P99Ms:       quantile(durations, 0.99),
		SampleCount: uint64(len(durations)),
	}
}

// quantile picks the value at percentile q (0..1) from a sorted slice.
// Uses nearest-rank — close to HdrHistogram's `value_at_quantile`.
func quantile(sorted []uint64, q float64) uint64 {
	if len(sorted) == 0 {
		return 0
	}
	if q <= 0 {
		return sorted[0]
	}
	if q >= 1 {
		return sorted[len(sorted)-1]
	}
	// nearest-rank: ceil(q * n) - 1
	idx := max(int(math.Ceil(q*float64(len(sorted))))-1, 0)
	if idx >= len(sorted) {
		idx = len(sorted) - 1
	}
	return sorted[idx]
}
