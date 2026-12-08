package scheduler

import (
	"context"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/dispatch"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/dispatchqueue"
)

// DestinationResolver resolves a claimed job's destination queue — the one
// place both publishers compute (tenant, priority) and compose it into a name.
//
// Extracted so the two cannot independently drift on where a job goes. The
// queue name a job is published to and the name the served router-config
// document advertises are composed by the same function from the same
// settings, so a dev/prod disagreement about queue TYPE can never become a
// disagreement about queue IDENTITY.
type DestinationResolver struct {
	tenants    *PoolCodeResolver
	priorities *SubscriptionPriorityCache
	settings   dispatch.Settings
}

// NewDestinationResolver wires the resolver.
func NewDestinationResolver(tenants *PoolCodeResolver, priorities *SubscriptionPriorityCache, settings dispatch.Settings) *DestinationResolver {
	return &DestinationResolver{tenants: tenants, priorities: priorities, settings: settings}
}

// Destination is the composed queue name item publishes to.
//
// The tenant is the job's client identifier, or the reserved platform tenant
// for a client-less or unresolved job.
//
// The priority resolves in this order (docs/spec/dispatch-job-priority.md
// R4): the job's OWN queue when it names a recognised value (job wins, even
// over a subscription that disagrees — T6); else the raising subscription's,
// through today's cache, when the job has a subscription_id; else DEFAULT.
// Unrecognised text in either place, no subscription, an unresolvable one,
// or nothing set anywhere all read as DEFAULT — never an error and never a
// dropped job.
func (r *DestinationResolver) Destination(ctx context.Context, item PublishItem) (string, error) {
	tenant := dispatchqueue.TenantPlatform
	if identifier := r.tenants.ClientIdentifier(ctx, item.ClientID); identifier != nil {
		tenant = *identifier
	}
	var jobQueue *string
	if item.Queue != "" {
		jobQueue = &item.Queue
	}
	priority, ok := dispatchqueue.ForJob(jobQueue)
	if !ok {
		priority = r.priorities.PriorityFor(ctx, item.SubscriptionID)
	}
	return dispatchqueue.ComposeName(r.settings.Prefix, tenant, priority, r.settings.SQS)
}

type prioritySnapshot struct {
	priorities map[string]dispatchqueue.Priority // subscription id → resolved priority
	refreshed  time.Time
}

// SubscriptionPriorityCache caches msg_subscriptions.queue — resolved to its
// dispatch priority — by subscription id, so a publish resolves a job's
// priority without a query or string parse per job. A claimed job carries only
// subscription_id, and the claim query is deliberately join-free.
//
// Refreshed on the same cadence as the pool-code cache: both cache a
// slow-moving configuration read consulted on every publish, where a stale
// read costs at most one TTL of misrouted priority, never a locked join.
type SubscriptionPriorityCache struct {
	pool *pgxpool.Pool
	ttl  time.Duration

	refreshMu sync.Mutex
	snap      atomic.Pointer[prioritySnapshot]
}

// NewSubscriptionPriorityCache wires the cache.
func NewSubscriptionPriorityCache(pool *pgxpool.Pool, ttl time.Duration) *SubscriptionPriorityCache {
	c := &SubscriptionPriorityCache{pool: pool, ttl: ttl}
	c.snap.Store(&prioritySnapshot{
		priorities: make(map[string]dispatchqueue.Priority),
		refreshed:  time.Now().Add(-2 * ttl), // force an initial refresh
	})
	return c
}

// PriorityFor is the priority a job raised from subscriptionID publishes at.
// Never fails: a refresh failure serves the stale cache, and every unusable
// value reads as DEFAULT. Failing here would strand every job on the
// offending subscription rather than routing it to the normal lane.
func (c *SubscriptionPriorityCache) PriorityFor(ctx context.Context, subscriptionID string) dispatchqueue.Priority {
	if subscriptionID == "" {
		return dispatchqueue.PriorityDefault
	}
	s, err := c.current(ctx)
	if err != nil {
		slog.Warn("subscription priority cache refresh failed; resolving from stale cache", "err", err)
	}
	if p, ok := s.priorities[subscriptionID]; ok {
		return p
	}
	return dispatchqueue.PriorityDefault
}

func (c *SubscriptionPriorityCache) current(ctx context.Context) (*prioritySnapshot, error) {
	s := c.snap.Load()
	if c.ttl > 0 && time.Since(s.refreshed) < c.ttl {
		return s, nil
	}
	c.refreshMu.Lock()
	defer c.refreshMu.Unlock()
	s = c.snap.Load()
	if c.ttl > 0 && time.Since(s.refreshed) < c.ttl {
		return s, nil
	}
	next, err := c.load(ctx)
	if err != nil {
		return s, err
	}
	c.snap.Store(next)
	return next, nil
}

func (c *SubscriptionPriorityCache) load(ctx context.Context) (*prioritySnapshot, error) {
	rows, err := c.pool.Query(ctx, `SELECT id, queue FROM msg_subscriptions`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	priorities := make(map[string]dispatchqueue.Priority)
	for rows.Next() {
		var id string
		var queue *string
		if err := rows.Scan(&id, &queue); err != nil {
			return nil, err
		}
		priorities[id] = dispatchqueue.ForPublishing(queue)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	slog.Debug("subscription priority cache refreshed", "subscriptions", len(priorities))
	return &prioritySnapshot{priorities: priorities, refreshed: time.Now()}, nil
}
