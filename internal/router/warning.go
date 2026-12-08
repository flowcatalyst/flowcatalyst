package router

import (
	"context"
	"log/slog"
	"sync"
	"time"
)

// WarningServiceConfig tunes retention + acknowledgement behaviour.
type WarningServiceConfig struct {
	// MaxWarningAge auto-clears any warning older than this. Default:
	// 8 hours.
	MaxWarningAge time.Duration
	// MaxWarnings caps the in-memory set; when full, the oldest 10% are
	// evicted by created_at order.
	MaxWarnings int
	// AutoAcknowledgeAge auto-acks any warning older than this: it stops
	// driving health while staying in history for the rest of MaxWarningAge.
	// Acknowledging does not hide a warning, it stops it shouting.
	//
	// It must be meaningfully SHORTER than MaxWarningAge. It used to default to
	// the same 8 hours, so the cleanup pass that acknowledged a warning deleted
	// it in the same sweep for being 8 hours old — nothing could ever observe
	// the acknowledged state, and one stale CRITICAL held the router Degraded
	// for a full 8 hours.
	AutoAcknowledgeAge time.Duration

	// InfoWarningAge auto-clears INFO-severity warnings after this instead of
	// MaxWarningAge (X-04). INFO covers routine/expected conditions, which
	// tend to recur far more often than real WARNING+ signals; without a
	// shorter TTL a chatty INFO source can occupy a large share of the bounded
	// MaxWarnings store and, via evictOldestLocked's oldest-10% eviction,
	// crowd out warnings operators actually need to see. Default: 1 hour.
	InfoWarningAge time.Duration
}

// DefaultWarningServiceConfig returns the standard defaults.
func DefaultWarningServiceConfig() WarningServiceConfig {
	return WarningServiceConfig{
		MaxWarningAge:      8 * time.Hour,
		MaxWarnings:        1000,
		AutoAcknowledgeAge: time.Hour,
		InfoWarningAge:     time.Hour,
	}
}

// WarningService is the in-memory warning store.
//
// The store is bounded (MaxWarnings) and self-cleaning (cleanup()
// auto-acks aged warnings + drops very old ones). If a Notifier is
// attached, every add fires off a non-blocking webhook send.
//
// Designed to be cheap to read concurrently (RWMutex) and to keep
// add() bounded by O(MaxWarnings) on overflow (the eviction sort
// runs only on overflow, not every add).
type WarningService struct {
	cfg WarningServiceConfig

	mu        sync.RWMutex
	warnings  map[string]Warning
	order     []string // insertion-order IDs (FIFO) for O(toRemove) eviction
	orderHead int

	notifyMu sync.RWMutex
	notifier *Notifier
}

// NewWarningService builds a service. Pass a zero-value Config to use defaults.
func NewWarningService(cfg WarningServiceConfig) *WarningService {
	if cfg.MaxWarningAge <= 0 {
		cfg.MaxWarningAge = 8 * time.Hour
	}
	if cfg.MaxWarnings <= 0 {
		cfg.MaxWarnings = 1000
	}
	if cfg.AutoAcknowledgeAge <= 0 {
		// Not MaxWarningAge: that is the setting that made auto-acknowledge
		// unobservable in the first place (see the field comment).
		cfg.AutoAcknowledgeAge = time.Hour
	}
	if cfg.InfoWarningAge <= 0 {
		cfg.InfoWarningAge = time.Hour
	}
	return &WarningService{
		cfg:      cfg,
		warnings: make(map[string]Warning),
	}
}

// NoopWarningService returns a service with default config. Used as the
// default when no explicit service is wired.
func NoopWarningService() *WarningService { return NewWarningService(WarningServiceConfig{}) }

// SetNotifier attaches a Notifier; subsequent Add calls also enqueue a
// webhook send. Pass nil to detach.
func (s *WarningService) SetNotifier(n *Notifier) {
	s.notifyMu.Lock()
	defer s.notifyMu.Unlock()
	s.notifier = n
}

// Add records a new warning and returns its id. Forwards to the
// attached notifier (if any) via Notifier.Add, which applies its own
// severity floor (WARNING by default — see Notifier.SetMinSeverity) so an
// INFO-severity warning lands here (and on /warnings, health counts,
// acknowledgement) without also reaching the webhook. Evicts the oldest 10%
// if the store is at capacity.
func (s *WarningService) Add(category WarningCategory, severity WarningSeverity, message, source string) string {
	w := NewWarning(category, severity, message, source)

	s.mu.Lock()
	if len(s.warnings) >= s.cfg.MaxWarnings {
		s.evictOldestLocked()
	}
	s.warnings[w.ID] = w
	s.order = append(s.order, w.ID)
	s.mu.Unlock()

	s.notifyMu.RLock()
	n := s.notifier
	s.notifyMu.RUnlock()
	if n != nil {
		n.Add(w)
	}
	return w.ID
}

// All returns a snapshot of every stored warning, in undefined order.
func (s *WarningService) All() []Warning {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]Warning, 0, len(s.warnings))
	for _, w := range s.warnings {
		out = append(out, w)
	}
	return out
}

// BySeverity returns warnings with the given severity.
func (s *WarningService) BySeverity(severity WarningSeverity) []Warning {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []Warning
	for _, w := range s.warnings {
		if w.Severity == severity {
			out = append(out, w)
		}
	}
	return out
}

// ByCategory returns warnings with the given category.
func (s *WarningService) ByCategory(category WarningCategory) []Warning {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []Warning
	for _, w := range s.warnings {
		if w.Category == category {
			out = append(out, w)
		}
	}
	return out
}

// Unacknowledged returns every warning whose Acknowledged flag is false.
func (s *WarningService) Unacknowledged() []Warning {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []Warning
	for _, w := range s.warnings {
		if !w.Acknowledged {
			out = append(out, w)
		}
	}
	return out
}

// Active returns every unacknowledged warning younger than maxAgeMinutes.
// Used by HealthService for its warning-count thresholds.
func (s *WarningService) Active(maxAgeMinutes int64) []Warning {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []Warning
	for _, w := range s.warnings {
		if !w.Acknowledged && w.AgeMinutes() <= maxAgeMinutes {
			out = append(out, w)
		}
	}
	return out
}

// Critical returns warnings with Critical severity (acknowledged or not).
func (s *WarningService) Critical() []Warning { return s.BySeverity(WarningCritical) }

// Acknowledge flips a single warning. Returns false if no warning has that id.
func (s *WarningService) Acknowledge(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	w, ok := s.warnings[id]
	if !ok {
		return false
	}
	now := time.Now().UTC()
	w.Acknowledged = true
	w.AcknowledgedAt = &now
	s.warnings[id] = w
	return true
}

// AcknowledgeMatching acks every unacknowledged warning where predicate
// returns true. Returns the count acknowledged.
func (s *WarningService) AcknowledgeMatching(predicate func(Warning) bool) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now().UTC()
	count := 0
	for id, w := range s.warnings {
		if !w.Acknowledged && predicate(w) {
			w.Acknowledged = true
			w.AcknowledgedAt = &now
			s.warnings[id] = w
			count++
		}
	}
	return count
}

// AutoAcknowledgeOld acks any warning older than the configured threshold.
func (s *WarningService) AutoAcknowledgeOld() int {
	limit := int64(s.cfg.AutoAcknowledgeAge.Minutes())
	return s.AcknowledgeMatching(func(w Warning) bool { return w.AgeMinutes() > limit })
}

// ClearOlderThan removes every warning older than `age`, regardless of
// severity. Not used by Cleanup (which is severity-aware via ClearAged);
// kept as a blunt uniform-cutoff tool for callers that want one. Returns
// removed count.
func (s *WarningService) ClearOlderThan(age time.Duration) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	limit := int64(age.Minutes())
	removed := 0
	for id, w := range s.warnings {
		if w.AgeMinutes() > limit {
			delete(s.warnings, id)
			removed++
		}
	}
	if removed > 0 {
		s.compactOrderLocked()
		slog.Info("warning service: cleared old warnings", "removed", removed)
	}
	return removed
}

// ClearAcknowledged drops every acknowledged warning.
func (s *WarningService) ClearAcknowledged() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	removed := 0
	for id, w := range s.warnings {
		if w.Acknowledged {
			delete(s.warnings, id)
			removed++
		}
	}
	if removed > 0 {
		s.compactOrderLocked()
	}
	return removed
}

// Remove drops a warning by id. Returns true if it was present.
func (s *WarningService) Remove(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.warnings[id]; !ok {
		return false
	}
	delete(s.warnings, id)
	return true
}

// Count returns the total number of stored warnings.
func (s *WarningService) Count() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.warnings)
}

// UnacknowledgedCount returns the count of unacknowledged warnings.
func (s *WarningService) UnacknowledgedCount() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	n := 0
	for _, w := range s.warnings {
		if !w.Acknowledged {
			n++
		}
	}
	return n
}

// CriticalCount returns the count of unacknowledged critical warnings.
// HealthService treats any non-zero result as a Degraded trigger.
func (s *WarningService) CriticalCount() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	n := 0
	for _, w := range s.warnings {
		if w.Severity == WarningCritical && !w.Acknowledged {
			n++
		}
	}
	return n
}

// HasCritical reports whether any unacknowledged critical warning exists.
func (s *WarningService) HasCritical() bool { return s.CriticalCount() > 0 }

// Cleanup auto-acks old warnings and drops very old ones. Idempotent;
// call from a periodic ticker (LifecycleManager or a dedicated goroutine).
//
// Eviction is severity-aware (ClearAged), not a flat MaxWarningAge cutoff:
// INFO-severity warnings age out on the shorter InfoWarningAge.
func (s *WarningService) Cleanup() {
	s.AutoAcknowledgeOld()
	s.ClearAged()
}

// ClearAged removes every warning past its severity's retention window:
// INFO-severity warnings older than cfg.InfoWarningAge, everything else
// older than cfg.MaxWarningAge (X-04). Returns the removed count. Driven by
// Cleanup(); exported so callers can force a sweep (tests, operator tooling)
// without waiting on the auto-ack pass.
func (s *WarningService) ClearAged() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	maxLimit := int64(s.cfg.MaxWarningAge.Minutes())
	infoLimit := int64(s.cfg.InfoWarningAge.Minutes())
	removed := 0
	for id, w := range s.warnings {
		limit := maxLimit
		if w.Severity == WarningInfo {
			limit = infoLimit
		}
		if w.AgeMinutes() > limit {
			delete(s.warnings, id)
			removed++
		}
	}
	if removed > 0 {
		s.compactOrderLocked()
		slog.Info("warning service: cleared aged warnings", "removed", removed)
	}
	return removed
}

// RunCleanupLoop drives Cleanup on a ticker until ctx is cancelled.
// Convenience wrapper for callers that want the service self-maintaining.
func (s *WarningService) RunCleanupLoop(ctx context.Context, interval time.Duration) {
	if interval <= 0 {
		interval = 5 * time.Minute
	}
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.Cleanup()
		}
	}
}

// evictOldestLocked removes the oldest 10% of stored warnings in O(toRemove)
// using the insertion-order queue without allocating or sorting. Caller must
// hold s.mu (write).
func (s *WarningService) evictOldestLocked() {
	toRemove := len(s.warnings) / 10
	if toRemove == 0 {
		return
	}
	removed := 0
	for s.orderHead < len(s.order) && removed < toRemove {
		id := s.order[s.orderHead]
		s.order[s.orderHead] = ""
		s.orderHead++
		if _, ok := s.warnings[id]; ok {
			delete(s.warnings, id)
			removed++
		}
	}
	if s.orderHead > 0 && (s.orderHead == len(s.order) || s.orderHead*2 >= len(s.order)) {
		rem := copy(s.order, s.order[s.orderHead:])
		clear(s.order[rem:])
		s.order = s.order[:rem]
		s.orderHead = 0
	}
}

// compactOrderLocked drops tombstoned IDs from s.order when dead entries exceed
// half the slice, keeping memory bounded after bulk clears. Caller holds s.mu.
func (s *WarningService) compactOrderLocked() {
	live := len(s.warnings)
	if live == 0 {
		clear(s.order)
		s.order = s.order[:0]
		s.orderHead = 0
		return
	}
	if len(s.order)-s.orderHead <= live*2 {
		return
	}
	dst := 0
	for i := s.orderHead; i < len(s.order); i++ {
		id := s.order[i]
		if _, ok := s.warnings[id]; ok {
			s.order[dst] = id
			dst++
		}
	}
	clear(s.order[dst:])
	s.order = s.order[:dst]
	s.orderHead = 0
}
