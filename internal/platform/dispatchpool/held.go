package dispatchpool

import (
	"context"
	"sync"
	"sync/atomic"
	"time"
)

// A pool's status governs delivery (owner ruling 2026-11-09):
//
//   - SUSPENDED: nothing in the pool is delivered; its jobs WAIT (they are not
//     dropped). The scheduler leaves them PENDING, unclaimed, and the delivery
//     callback hands back, to PENDING, any already on the queue when the pool
//     was suspended. Resuming the pool lets them flow again, in order.
//   - ARCHIVED: no new job may name the pool (refused where a job or a
//     subscription is created); jobs that already name it wait like a
//     suspended pool's.
//
// Both are "held": HeldStatuses. The router is told nothing new — the
// router-config document still lists every pool, so codes a job already
// carries keep resolving to their own concurrency and rate limit.

// HeldStatuses are the pool statuses whose jobs are not delivered.
var HeldStatuses = []Status{StatusSuspended, StatusArchived}

// IsHeld reports whether a pool in status s delivers nothing.
func (s Status) IsHeld() bool { return s == StatusSuspended || s == StatusArchived }

type heldPoolSnapshot struct {
	ids       map[string]struct{}
	slice     []string // immutable, non-nil
	refreshed time.Time
}

// HeldPoolCache caches the ids of the held pools (SUSPENDED or ARCHIVED),
// refreshed every ttl. Read on every scheduler claim and every delivery
// callback, so a status change takes effect within ttl.
type HeldPoolCache struct {
	repo *Repository
	ttl  time.Duration

	refreshMu sync.Mutex
	snap      atomic.Pointer[heldPoolSnapshot]
}

// NewHeldPoolCache wires the cache. ttl <= 0 refreshes on every read.
func NewHeldPoolCache(repo *Repository, ttl time.Duration) *HeldPoolCache {
	c := &HeldPoolCache{repo: repo, ttl: ttl}
	c.snap.Store(&heldPoolSnapshot{ids: map[string]struct{}{}, slice: []string{}})
	return c
}

// IDs returns a copy of the held pool ids, refreshing if stale. A refresh
// failure is returned (the caller decides; the scheduler skips the claim, the
// callback answers 503 so the router keeps the message).
func (c *HeldPoolCache) IDs(ctx context.Context) (map[string]struct{}, error) {
	s, err := c.current(ctx)
	if err != nil {
		return nil, err
	}
	out := make(map[string]struct{}, len(s.ids))
	for k := range s.ids {
		out[k] = struct{}{}
	}
	return out, nil
}

// IDSlice returns an immutable slice of the held pool ids (never nil),
// refreshing if stale. Callers must not mutate the returned slice.
func (c *HeldPoolCache) IDSlice(ctx context.Context) ([]string, error) {
	s, err := c.current(ctx)
	if err != nil {
		return nil, err
	}
	return s.slice, nil
}

// IsHeld reports whether the pool with this id is SUSPENDED or ARCHIVED.
func (c *HeldPoolCache) IsHeld(ctx context.Context, poolID string) (bool, error) {
	s, err := c.current(ctx)
	if err != nil {
		return false, err
	}
	_, held := s.ids[poolID]
	return held, nil
}

func (c *HeldPoolCache) current(ctx context.Context) (*heldPoolSnapshot, error) {
	if s := c.snap.Load(); c.ttl > 0 && !s.refreshed.IsZero() && time.Since(s.refreshed) < c.ttl {
		return s, nil
	}
	c.refreshMu.Lock()
	defer c.refreshMu.Unlock()
	if s := c.snap.Load(); c.ttl > 0 && !s.refreshed.IsZero() && time.Since(s.refreshed) < c.ttl {
		return s, nil
	}
	ids, err := c.repo.HeldIDs(ctx)
	if err != nil {
		return nil, err
	}
	set := make(map[string]struct{}, len(ids))
	slice := make([]string, 0, len(ids))
	for _, id := range ids {
		set[id] = struct{}{}
		slice = append(slice, id)
	}
	next := &heldPoolSnapshot{ids: set, slice: slice, refreshed: time.Now()}
	c.snap.Store(next)
	return next, nil
}
