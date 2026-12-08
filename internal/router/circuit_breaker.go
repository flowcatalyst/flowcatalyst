package router

import (
	"errors"
	"sync"
	"sync/atomic"
	"time"
)

// CircuitState is the three-state lifecycle.
type CircuitState int32

const (
	// CircuitClosed allows all requests; failures tallied in a sliding window.
	CircuitClosed CircuitState = iota
	// CircuitOpen rejects all requests until ResetTimeout elapses since the
	// last failure, then the next Allow transitions to HalfOpen.
	CircuitOpen
	// CircuitHalfOpen allows trial requests; SuccessThreshold consecutive
	// successes close it, any failure re-opens it.
	CircuitHalfOpen
)

// ErrCircuitOpen is returned by Allow when the breaker is open.
var ErrCircuitOpen = errors.New("circuit breaker open")

// BreakerConfig tunes the failure-RATE thresholds: trip when the failure
// rate over a sliding window reaches a threshold, given a minimum number of
// buffered calls — NOT a raw failure count.
type BreakerConfig struct {
	// FailureRateThreshold trips the breaker when the windowed failure rate
	// reaches it (0.0–1.0). Default 0.5.
	FailureRateThreshold float64
	// MinCalls is the minimum buffered calls before the rate is evaluated.
	// Default 10.
	MinCalls int
	// SuccessThreshold is the consecutive half-open successes needed to close.
	// Default 3.
	SuccessThreshold int
	// ResetTimeout is how long after the last failure an Open breaker waits
	// before allowing a half-open trial. Default 5s.
	ResetTimeout time.Duration
	// BufferSize is the sliding-window length in samples. Default 100.
	BufferSize int
}

// DefaultBreakerConfig returns the standard defaults.
func DefaultBreakerConfig() BreakerConfig {
	return BreakerConfig{
		FailureRateThreshold: 0.5,
		MinCalls:             10,
		SuccessThreshold:     3,
		ResetTimeout:         5 * time.Second,
		BufferSize:           100,
	}
}

// CircuitBreaker is a per-endpoint failure-rate state machine. A single mutex
// guards the state, sliding window, half-open success count, and last-failure
// time; the cumulative counters, stateAtomic, allSuccessFull and lastActivity
// are independent atomics so the steady-state Closed healthy path (Allow and
// RecordSuccess once the ring is full of successes) is completely lock-free.
type CircuitBreaker struct {
	cfg BreakerConfig

	successes      atomic.Uint64 // cumulative successes (metrics)
	failures       atomic.Uint64 // cumulative failures (metrics)
	lastActivity   atomic.Int64  // unix nano of the most recent Allow/Record*; for Evict
	stateAtomic    atomic.Int32  // mirrors state, written under mu
	allSuccessFull atomic.Bool   // true iff Closed && count == len(window) && windowFailures == 0

	mu                sync.Mutex
	state             CircuitState
	window            []bool // ring buffer, len == BufferSize; true=success
	head              int
	count             int
	windowFailures    int // number of false entries currently in window
	halfOpenSuccesses int
	lastFailureNano   int64
}

// breakerActivityGranularity coalesces lastActivity atomic stores on the hot
// path: 1 ms is fine enough for short Evict windows while cutting cross-core
// cache-line invalidation writes by >95% under high throughput.
const breakerActivityGranularity = int64(time.Millisecond)

// NewCircuitBreaker builds a fresh breaker in Closed state.
func NewCircuitBreaker(cfg BreakerConfig) *CircuitBreaker {
	bs := max(cfg.BufferSize, 1)
	cb := &CircuitBreaker{cfg: cfg, state: CircuitClosed, window: make([]bool, bs)}
	cb.stateAtomic.Store(int32(CircuitClosed))
	cb.lastActivity.Store(time.Now().UnixNano())
	return cb
}

func (cb *CircuitBreaker) touchActivity(nowNs int64) {
	if prev := cb.lastActivity.Load(); nowNs-prev >= breakerActivityGranularity {
		cb.lastActivity.Store(nowNs)
	}
}

// State returns the current stored state (no transition — Open→HalfOpen
// happens only in Allow).
func (cb *CircuitBreaker) State() CircuitState {
	return CircuitState(cb.stateAtomic.Load())
}

// ResetTimeout returns the configured open→half-open wait. The mediator uses it
// to set the defer delay when it returns a circuit-open outcome.
func (cb *CircuitBreaker) ResetTimeout() time.Duration { return cb.cfg.ResetTimeout }

// Allow reports whether a request is permitted. Open transitions to HalfOpen
// once ResetTimeout has elapsed since the last failure.
func (cb *CircuitBreaker) Allow() error {
	nowNs := time.Now().UnixNano()
	cb.touchActivity(nowNs)
	if CircuitState(cb.stateAtomic.Load()) == CircuitClosed {
		return nil
	}
	cb.mu.Lock()
	defer cb.mu.Unlock()
	switch cb.state {
	case CircuitOpen:
		if cb.lastFailureNano != 0 && nowNs-cb.lastFailureNano >= int64(cb.cfg.ResetTimeout) {
			cb.state = CircuitHalfOpen
			cb.stateAtomic.Store(int32(CircuitHalfOpen))
			cb.halfOpenSuccesses = 0
			return nil
		}
		return ErrCircuitOpen
	case CircuitClosed, CircuitHalfOpen:
		fallthrough
	default: // Closed, HalfOpen
		return nil
	}
}

// RecordSuccess records a successful request. In HalfOpen, SuccessThreshold
// consecutive successes close the breaker and clear the window.
func (cb *CircuitBreaker) RecordSuccess() {
	cb.successes.Add(1)
	cb.touchActivity(time.Now().UnixNano())
	// When the breaker is Closed and the entire sliding window is already full
	// of successes, pushing another true is a mathematical no-op; skip the lock.
	if cb.allSuccessFull.Load() {
		return
	}
	cb.mu.Lock()
	defer cb.mu.Unlock()
	cb.pushLocked(true)
	if cb.state == CircuitHalfOpen {
		cb.halfOpenSuccesses++
		if cb.halfOpenSuccesses >= cb.cfg.SuccessThreshold {
			cb.state = CircuitClosed
			cb.stateAtomic.Store(int32(CircuitClosed))
			cb.clearWindowLocked()
			cb.halfOpenSuccesses = 0
		}
	}
	if cb.state == CircuitClosed && cb.count == len(cb.window) && cb.windowFailures == 0 {
		cb.allSuccessFull.Store(true)
	}
}

// RecordFailure records a failure. In Closed it trips the breaker when the
// windowed failure rate reaches the threshold (with at least MinCalls
// buffered); in HalfOpen any failure immediately re-opens.
func (cb *CircuitBreaker) RecordFailure() {
	cb.failures.Add(1)
	nowNs := time.Now().UnixNano()
	cb.lastActivity.Store(nowNs)
	cb.mu.Lock()
	defer cb.mu.Unlock()
	cb.allSuccessFull.Store(false)
	cb.lastFailureNano = nowNs
	cb.pushLocked(false)
	switch cb.state {
	case CircuitClosed:
		if cb.count >= cb.cfg.MinCalls && cb.failureRateLocked() >= cb.cfg.FailureRateThreshold {
			cb.state = CircuitOpen
			cb.stateAtomic.Store(int32(CircuitOpen))
		}
	case CircuitHalfOpen:
		cb.state = CircuitOpen
		cb.stateAtomic.Store(int32(CircuitOpen))
		cb.halfOpenSuccesses = 0
	case CircuitOpen:
		// stay open
	}
}

func (cb *CircuitBreaker) pushLocked(ok bool) {
	if cb.count == len(cb.window) {
		if !cb.window[cb.head] {
			cb.windowFailures--
		}
	} else {
		cb.count++
	}
	cb.window[cb.head] = ok
	if !ok {
		cb.windowFailures++
	}
	cb.head++
	if cb.head == len(cb.window) {
		cb.head = 0
	}
}

func (cb *CircuitBreaker) failureRateLocked() float64 {
	if cb.count == 0 {
		return 0
	}
	return float64(cb.windowFailures) / float64(cb.count)
}

func (cb *CircuitBreaker) clearWindowLocked() {
	cb.head = 0
	cb.count = 0
	cb.windowFailures = 0
	cb.allSuccessFull.Store(false)
}

// Reset forces the breaker back to Closed and clears the window + counters.
func (cb *CircuitBreaker) Reset() {
	cb.successes.Store(0)
	cb.failures.Store(0)
	cb.lastActivity.Store(time.Now().UnixNano())
	cb.mu.Lock()
	cb.state = CircuitClosed
	cb.stateAtomic.Store(int32(CircuitClosed))
	cb.clearWindowLocked()
	cb.halfOpenSuccesses = 0
	cb.lastFailureNano = 0
	cb.mu.Unlock()
}

// BreakerStats is a snapshot for metrics export.
type BreakerStats struct {
	State          CircuitState
	Successes      uint64
	Failures       uint64
	RecentFailures int // failures currently in the sliding window
}

// Stats returns a snapshot (reports the stored state; no transition).
func (cb *CircuitBreaker) Stats() BreakerStats {
	cb.mu.Lock()
	st := cb.state
	rf := cb.windowFailures
	cb.mu.Unlock()
	return BreakerStats{
		State:          st,
		Successes:      cb.successes.Load(),
		Failures:       cb.failures.Load(),
		RecentFailures: rf,
	}
}

// BreakerRegistry is a per-endpoint URL → breaker map backed by sync.Map so
// hot-path Get calls are lock-free after warm-up.
type BreakerRegistry struct {
	cfg BreakerConfig
	m   sync.Map // string -> *CircuitBreaker
}

// NewBreakerRegistry constructs an empty registry.
func NewBreakerRegistry(cfg BreakerConfig) *BreakerRegistry {
	return &BreakerRegistry{cfg: cfg}
}

// Get returns the breaker for a target URL, creating one on first use.
func (r *BreakerRegistry) Get(url string) *CircuitBreaker {
	if v, ok := r.m.Load(url); ok {
		return v.(*CircuitBreaker)
	}
	cb := NewCircuitBreaker(r.cfg)
	actual, _ := r.m.LoadOrStore(url, cb)
	return actual.(*CircuitBreaker)
}

// Snapshot returns all breakers' stats, keyed by URL.
func (r *BreakerRegistry) Snapshot() map[string]BreakerStats {
	out := make(map[string]BreakerStats)
	r.m.Range(func(k, v any) bool {
		out[k.(string)] = v.(*CircuitBreaker).Stats()
		return true
	})
	return out
}

// Evict drops breakers whose last Allow/RecordSuccess/RecordFailure happened
// more than maxIdle ago. Returns the eviction count. Prevents
// unbounded growth when many short-lived endpoint URLs flow through the
// router. Safe to call concurrently with normal traffic.
func (r *BreakerRegistry) Evict(maxIdle time.Duration) int {
	if maxIdle <= 0 {
		return 0
	}
	cutoff := time.Now().Add(-maxIdle).UnixNano()
	evicted := 0
	r.m.Range(func(k, v any) bool {
		cb := v.(*CircuitBreaker)
		if cb.lastActivity.Load() < cutoff && r.m.CompareAndDelete(k, v) {
			evicted++
		}
		return true
	})
	return evicted
}

// Reset clears a single breaker's state (by URL key). Returns false if the
// URL has no registered breaker.
func (r *BreakerRegistry) Reset(url string) bool {
	v, ok := r.m.Load(url)
	if !ok {
		return false
	}
	v.(*CircuitBreaker).Reset()
	return true
}

// ResetAll clears every registered breaker. Returns the number reset.
func (r *BreakerRegistry) ResetAll() int {
	n := 0
	r.m.Range(func(_, v any) bool {
		v.(*CircuitBreaker).Reset()
		n++
		return true
	})
	return n
}

// Len reports the number of active breakers in the registry.
func (r *BreakerRegistry) Len() int {
	n := 0
	r.m.Range(func(_, _ any) bool {
		n++
		return true
	})
	return n
}
