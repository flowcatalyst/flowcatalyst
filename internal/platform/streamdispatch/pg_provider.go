package streamdispatch

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/flowcatalyst/flowcatalyst-go/internal/common"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/dispatchjob"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/dispatchpool"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/eventtype"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/scheduler"
)

// DefaultCacheTTL is how long STREAM event-type and matching-subscription
// snapshots are cached in memory before refreshing from Postgres.
const DefaultCacheTTL = 5 * time.Second

// PGProvider implements Provider backed by Postgres with short-TTL caches so
// STREAM ingest pays zero per-event DB queries.
type PGProvider struct {
	pool       *pgxpool.Pool
	eventTypes *eventtype.Repository
	holds      *scheduler.HoldCache
	heldPools  *dispatchpool.HeldPoolCache
	poolCodes  *scheduler.PoolCodeResolver
	ttl        time.Duration

	etMu       sync.RWMutex
	streamSet  map[string]struct{}
	etLoadedAt time.Time

	subMu       sync.RWMutex
	subs        []Subscription
	subLoadedAt time.Time
}

// NewPGProvider constructs a Postgres-backed Provider. Any nil cache helper
// is created with ttl (DefaultCacheTTL when ttl <= 0).
func NewPGProvider(
	pool *pgxpool.Pool,
	eventTypes *eventtype.Repository,
	poolRepo *dispatchpool.Repository,
	ttl time.Duration,
) *PGProvider {
	if ttl <= 0 {
		ttl = DefaultCacheTTL
	}
	return &PGProvider{
		pool:       pool,
		eventTypes: eventTypes,
		holds:      scheduler.NewHoldCache(pool, ttl),
		heldPools:  dispatchpool.NewHeldPoolCache(poolRepo, ttl),
		poolCodes:  scheduler.NewPoolCodeResolver(pool, ttl),
		ttl:        ttl,
	}
}

// StreamEventTypes returns the cached set of CURRENT STREAM event-type codes.
func (p *PGProvider) StreamEventTypes(ctx context.Context) (map[string]struct{}, error) {
	p.etMu.RLock()
	if !p.etLoadedAt.IsZero() && time.Since(p.etLoadedAt) < p.ttl {
		out := p.streamSet
		p.etMu.RUnlock()
		return out, nil
	}
	p.etMu.RUnlock()

	p.etMu.Lock()
	defer p.etMu.Unlock()
	if !p.etLoadedAt.IsZero() && time.Since(p.etLoadedAt) < p.ttl {
		return p.streamSet, nil
	}
	codes, err := p.eventTypes.StreamEventTypeCodes(ctx)
	if err != nil {
		if !p.etLoadedAt.IsZero() {
			slog.WarnContext(ctx, "streamdispatch: stream event-type cache refresh failed; serving stale cache", "err", err)
			return p.streamSet, nil
		}
		return nil, err
	}
	p.streamSet = codes
	p.etLoadedAt = time.Now()
	return p.streamSet, nil
}

// MatchingSubscriptions returns the cached set of subscriptions that make
// jobs (loadMatchingSubscriptions).
func (p *PGProvider) MatchingSubscriptions(ctx context.Context) ([]Subscription, error) {
	p.subMu.RLock()
	if !p.subLoadedAt.IsZero() && time.Since(p.subLoadedAt) < p.ttl {
		out := p.subs
		p.subMu.RUnlock()
		return out, nil
	}
	p.subMu.RUnlock()

	p.subMu.Lock()
	defer p.subMu.Unlock()
	if !p.subLoadedAt.IsZero() && time.Since(p.subLoadedAt) < p.ttl {
		return p.subs, nil
	}
	subs, err := loadMatchingSubscriptions(ctx, p.pool)
	if err != nil {
		if !p.subLoadedAt.IsZero() {
			slog.WarnContext(ctx, "streamdispatch: matching subscription cache refresh failed; serving stale cache", "err", err)
			return p.subs, nil
		}
		return nil, err
	}
	p.subs = subs
	p.subLoadedAt = time.Now()
	return p.subs, nil
}

// HeldSubscriptions returns the cached set of held subscription ids
// (scheduler.HoldCache).
func (p *PGProvider) HeldSubscriptions(ctx context.Context) (map[string]struct{}, error) {
	return p.holds.HeldSubscriptionIDs(ctx)
}

// IsPoolHeld reports whether poolID is currently SUSPENDED or ARCHIVED.
func (p *PGProvider) IsPoolHeld(ctx context.Context, poolID string) (bool, error) {
	return p.heldPools.IsHeld(ctx, poolID)
}

// ResolvePoolCode returns the client-namespaced router pool code for a job.
func (p *PGProvider) ResolvePoolCode(ctx context.Context, poolID, clientID string) string {
	return p.poolCodes.Resolve(ctx, poolID, clientID)
}

// loadMatchingSubscriptions loads the subscriptions whose events make jobs
// (owner's ruling 2026-12-10): ACTIVE, or PAUSED (its jobs are made and
// held), and on no connection or one that is not DISABLED. A DISABLED
// subscription, or one on a DISABLED connection, makes none. The rule is
// stream.queryMatchingSubscriptions's.
func loadMatchingSubscriptions(ctx context.Context, pool *pgxpool.Pool) ([]Subscription, error) {
	rows, err := pool.Query(ctx,
		`SELECT s.id, s.client_id, s.application_code, s.target, s.mode, s.data_only,
		        s.connection_id, s.dispatch_pool_id, s.service_account_id, s.max_retries,
		        s.timeout_seconds, s.sequence, s.queue,
		        s.delay_seconds, s.max_age_seconds, e.event_type_code
		   FROM msg_subscriptions s
		   LEFT JOIN msg_subscription_event_types e ON e.subscription_id = s.id
		   LEFT JOIN msg_connections c ON c.id = s.connection_id
		  WHERE s.status IN ('ACTIVE', 'PAUSED')
		    AND (c.status IS NULL OR c.status <> 'DISABLED')
		  ORDER BY s.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	byID := map[string]*Subscription{}
	var order []string
	for rows.Next() {
		var (
			id, target, mode                                               string
			clientID, appCode, connID, dispatchPoolID, saID, queue, etCode *string
			dataOnly                                                       bool
			maxRetries, timeoutSeconds, sequence                           int32
			delaySeconds, maxAgeSeconds                                    int32
		)
		if err := rows.Scan(&id, &clientID, &appCode, &target, &mode, &dataOnly,
			&connID, &dispatchPoolID, &saID, &maxRetries, &timeoutSeconds,
			&sequence, &queue, &delaySeconds, &maxAgeSeconds, &etCode); err != nil {
			return nil, err
		}
		entry, ok := byID[id]
		if !ok {
			entry = &Subscription{
				ID:               id,
				ClientID:         clientID,
				ApplicationCode:  appCode,
				Target:           target,
				Mode:             common.ParseDispatchMode(mode),
				DataOnly:         dataOnly,
				ConnectionID:     connID,
				DispatchPoolID:   dispatchPoolID,
				ServiceAccountID: saID,
				MaxRetries:       maxRetries,
				TimeoutSeconds:   timeoutSeconds,
				Sequence:         sequence,
				Queue:            queue,
				DelaySeconds:     delaySeconds,
				MaxAgeSeconds:    maxAgeSeconds,
			}
			byID[id] = entry
			order = append(order, id)
		}
		if etCode != nil {
			entry.EventTypePatterns = append(entry.EventTypePatterns, *etCode)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := make([]Subscription, 0, len(order))
	for _, id := range order {
		out = append(out, *byID[id])
	}
	return out, nil
}

// RepoMaterializer writes materialized STREAM jobs into msg_dispatch_jobs
// (and msg_payloads when FC_PAYLOAD_TABLE_WRITES is enabled) via the
// dispatch-job repository.
type RepoMaterializer struct {
	repo *dispatchjob.Repository
}

// NewRepoMaterializer wraps repo as a Materializer.
func NewRepoMaterializer(repo *dispatchjob.Repository) *RepoMaterializer {
	return &RepoMaterializer{repo: repo}
}

// Materialize prepares any payload rows outside a transaction and inserts the
// jobs as PENDING via the dispatch-job lifecycle.
func (m *RepoMaterializer) Materialize(ctx context.Context, jobs []dispatchjob.DispatchJob) error {
	if len(jobs) == 0 {
		return nil
	}
	if m.repo.WritesPayloadTable() {
		errs := m.repo.PreparePayloads(ctx, jobs)
		for _, err := range errs {
			if err != nil {
				return fmt.Errorf("prepare materialized payload: %w", err)
			}
		}
	}
	return m.repo.InsertBatch(ctx, jobs)
}
