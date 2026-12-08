package scheduler

import (
	"context"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/dispatchqueue"
)

// DefaultPoolCode and DefaultPoolSuffix live with the rest of the dispatch
// naming rules, shared with the router-config document builder so a stamped
// code and the document can never disagree.
const (
	DefaultPoolCode   = dispatchqueue.DefaultPoolCode
	DefaultPoolSuffix = dispatchqueue.DefaultPoolSuffix
)

// platformDefaultPoolCode is precomputed once for the wholly unresolvable case.
const platformDefaultPoolCode = dispatchqueue.TenantPlatform + DefaultPoolSuffix

// poolCodeSnapshot is an immutable point-in-time view of the pools and clients
// tables, published atomically so concurrent lanes and the poller read without
// locks or per-job string composition.
type poolCodeSnapshot struct {
	pools          map[string]string // dispatch pool id → pre-composed pool code
	clients        map[string]string // client id → identifier
	clientDefaults map[string]string // client id → "{identifier}-DEFAULT-POOL"
	refreshed      time.Time
}

// PoolCodeResolver composes the pool code a dispatch job publishes.
//
// It exists because the code cannot be read off the job: msg_dispatch_jobs
// carries dispatch_pool_id and client_id, while the code lives on
// msg_dispatch_pools and the client identifier on tnt_clients. Resolving by
// join is deliberately avoided — the claim query runs FOR UPDATE SKIP LOCKED,
// and joining would extend row locking to the joined table unless written as
// FOR UPDATE OF msg_dispatch_jobs, putting a join in the hot claim path for
// data that changes almost never.
//
// Both maps refresh on the same cadence as the paused-connection cache. Pools
// and clients are few and change rarely, so a stale read costs at most one TTL
// of routing to the previous code.
type PoolCodeResolver struct {
	pool *pgxpool.Pool
	ttl  time.Duration

	refreshMu sync.Mutex
	snap      atomic.Pointer[poolCodeSnapshot]
}

// NewPoolCodeResolver wires the resolver.
func NewPoolCodeResolver(pool *pgxpool.Pool, ttl time.Duration) *PoolCodeResolver {
	r := &PoolCodeResolver{pool: pool, ttl: ttl}
	r.snap.Store(&poolCodeSnapshot{
		pools:          make(map[string]string),
		clients:        make(map[string]string),
		clientDefaults: make(map[string]string),
		refreshed:      time.Now().Add(-2 * ttl), // force an initial refresh
	})
	return r
}

// Resolve returns the pool code to publish for a job, per the ruled chain:
//
//	pool set, pool has a client identifier   → {clientIdentifier}-{poolCode}
//	pool set, pool is platform-level         → platform-{poolCode}
//	no pool, job's client resolves           → {clientIdentifier}-DEFAULT-POOL
//	neither                                  → platform-DEFAULT-POOL
//
// Platform-level pools carry the platform- prefix rather than going out bare,
// and the wholly unresolvable case lands on the platform tenant's default pool
// rather than the bare global one — so it self-synthesises through the
// router's -DEFAULT-POOL suffix rule exactly like every other tenant's
// fallback. See dispatchqueue.ComposePoolCode for why an unprefixed platform
// pool is unsafe once several config sources are merged.
//
// Namespacing is required because msg_dispatch_pools is unique on
// (code, client_id) — two clients may each own a pool coded FAST with different
// concurrency — while the router keys pools by code alone and treats one code
// with differing settings as a conflict to reject rather than two pools. Flat
// codes would merge two clients' traffic into whichever config won.
//
// The composition happens HERE, at publish time, never at routing time: the
// router then routes by the code it is handed and needs to know nothing about
// clients, which is what confines this to the scheduler.
//
// A resolution failure is never fatal. An unknown pool id (deleted pool) falls
// through to the client's default pool, and an unknown client to the global one,
// so a job always publishes a routable code rather than being dropped.
func (r *PoolCodeResolver) Resolve(ctx context.Context, poolID, clientID string) string {
	s, err := r.current(ctx)
	if err != nil {
		// Serve whatever is cached: routing a job to the previous code is far
		// better than stalling the claim on a lookup failure.
		slog.Warn("pool code cache refresh failed; resolving from stale cache", "err", err)
	}

	if poolID != "" {
		if code, ok := s.pools[poolID]; ok && code != "" {
			return code
		}
	}
	if clientID != "" {
		if def, ok := s.clientDefaults[clientID]; ok {
			return def
		}
	}
	return platformDefaultPoolCode
}

// ClientIdentifier returns the client's identifier, or nil when clientID is
// empty or unresolved — from the SAME cached tnt_clients snapshot Resolve
// reads, so a claimed job's tenant costs no second query. A claimed job
// carries only client_id, never the identifier itself.
func (r *PoolCodeResolver) ClientIdentifier(ctx context.Context, clientID string) *string {
	if clientID == "" {
		return nil
	}
	s, err := r.current(ctx)
	if err != nil {
		slog.Warn("pool code cache refresh failed; resolving client identifier from stale cache", "err", err)
	}
	if identifier, ok := s.clients[clientID]; ok && identifier != "" {
		return &identifier
	}
	return nil
}

func (r *PoolCodeResolver) current(ctx context.Context) (*poolCodeSnapshot, error) {
	s := r.snap.Load()
	if r.ttl > 0 && time.Since(s.refreshed) < r.ttl {
		return s, nil
	}
	r.refreshMu.Lock()
	defer r.refreshMu.Unlock()
	s = r.snap.Load()
	if r.ttl > 0 && time.Since(s.refreshed) < r.ttl {
		return s, nil
	}
	next, err := r.load(ctx)
	if err != nil {
		return s, err
	}
	r.snap.Store(next)
	return next, nil
}

func (r *PoolCodeResolver) load(ctx context.Context) (*poolCodeSnapshot, error) {
	pools := make(map[string]string)
	rows, err := r.pool.Query(ctx,
		`SELECT id, code, client_identifier FROM msg_dispatch_pools`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var id, code string
		var identifier *string
		if err := rows.Scan(&id, &code, &identifier); err != nil {
			rows.Close()
			return nil, err
		}
		if code != "" {
			pools[id] = dispatchqueue.ComposePoolCode(code, identifier)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}

	clients := make(map[string]string)
	clientDefaults := make(map[string]string)
	crows, err := r.pool.Query(ctx, `SELECT id, identifier FROM tnt_clients`)
	if err != nil {
		return nil, err
	}
	for crows.Next() {
		var id, identifier string
		if err := crows.Scan(&id, &identifier); err != nil {
			crows.Close()
			return nil, err
		}
		clients[id] = identifier
		if identifier != "" {
			clientDefaults[id] = identifier + DefaultPoolSuffix
		}
	}
	crows.Close()
	if err := crows.Err(); err != nil {
		return nil, err
	}

	slog.Debug("pool code cache refreshed", "pools", len(pools), "clients", len(clients))
	return &poolCodeSnapshot{
		pools:          pools,
		clients:        clients,
		clientDefaults: clientDefaults,
		refreshed:      time.Now(),
	}, nil
}

// IsDefaultPoolCode reports whether code names a fallback pool — the global
// DEFAULT-POOL or any per-tenant {identifier}-DEFAULT-POOL. This is the only
// permitted structural read of a composed code.
func IsDefaultPoolCode(code string) bool { return dispatchqueue.IsDefaultPoolCode(code) }
