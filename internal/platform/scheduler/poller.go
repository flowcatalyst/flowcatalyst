package scheduler

import (
	"context"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/flowcatalyst/flowcatalyst-go/internal/common"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/dispatchjob"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/dispatchpool"
)

// defaultMessageGroup is the grouping key for jobs without a
// message_group.
const defaultMessageGroup = "default"

// claimTimeout bounds one claim (the claim statement plus the hold-back lookup).
// The claim holds no locks and no transaction across a publish, so this only
// guards a stalled database. A var only so tests can shorten it.
var claimTimeout = 30 * time.Second

// finishTimeout bounds the mark-QUEUED UPDATE a lane runs after a publish. It
// runs detached from the lane's context (see lane.process).
var finishTimeout = 10 * time.Second

type holdSnapshot struct {
	held            map[string]struct{} // subscription ids (statusSubs ∪ replaySubs)
	heldSlice       []string            // immutable, non-nil
	conns           map[string]struct{} // connection ids not ACTIVE
	connsSlice      []string            // immutable, non-nil
	statusSubs      map[string]struct{} // subscriptions held by their own or their connection's status
	replaySubs      map[string]struct{} // subscriptions with PENDING/RUNNING replays
	statusRefreshed time.Time
	replayRefreshed time.Time
}

// heldSubscriptionsSQL is every subscription whose jobs wait (owner's ruling
// 2026-12-10): one that is not ACTIVE (PAUSED holds its jobs; a DISABLED one
// makes none, and those it made before are held, not deleted), or whose
// connection is not ACTIVE (the same two rules, a connection's).
const heldSubscriptionsSQL = `SELECT s.id FROM msg_subscriptions s
  LEFT JOIN msg_connections c ON c.id = s.connection_id
 WHERE s.status <> 'ACTIVE' OR c.status <> 'ACTIVE'`

// heldConnectionsSQL is every connection whose own jobs wait: PAUSED or
// DISABLED. A job that names its own connection (a function's fn.dispatch,
// an SDK job with a connectionId, an ingestion's target) has no subscription.
const heldConnectionsSQL = `SELECT id FROM msg_connections WHERE status <> 'ACTIVE'`

// HoldCache caches what the claim holds back: the ids of the subscriptions
// whose deliveries are held, and the ids of the connections whose own jobs
// are (a job that names its own connection, as a function's fn.dispatch does,
// has no subscription). The poller filters jobs matching either; those jobs
// sit in PENDING until the hold ends. A subscription is held when it is not
// ACTIVE (PAUSED or DISABLED), when its connection is not ACTIVE, or while it
// has a replay PENDING or RUNNING (msg_subscription_replays), so the replayed
// older events are delivered before newer ones. A connection is held when it
// is PAUSED or DISABLED. Live replay holds refresh on replayTTL (capped at
// DefaultReplayHoldCacheTTL = 5s) so the scheduler sees a newly requested
// replay well within stream.ReplayWorker's 10s settle window, while
// slow-moving statuses stay on ttl.
type HoldCache struct {
	pool      *pgxpool.Pool
	ttl       time.Duration
	replayTTL time.Duration

	refreshMu sync.Mutex
	snap      atomic.Pointer[holdSnapshot]
}

// NewHoldCache wires the cache. Live replay holds refresh at most every
// DefaultReplayHoldCacheTTL (or ttl when ttl is shorter, including 0 for
// uncached reads).
func NewHoldCache(pool *pgxpool.Pool, ttl time.Duration) *HoldCache {
	replayTTL := min(ttl, DefaultReplayHoldCacheTTL)
	c := &HoldCache{pool: pool, ttl: ttl, replayTTL: replayTTL}
	c.snap.Store(&holdSnapshot{
		held:       make(map[string]struct{}),
		heldSlice:  []string{},
		conns:      make(map[string]struct{}),
		connsSlice: []string{},
		statusSubs: make(map[string]struct{}),
		replaySubs: make(map[string]struct{}),
	})
	return c
}

// WithReplayHoldTTL overrides the refresh interval for live subscription replay
// holds (msg_subscription_replays).
func (c *HoldCache) WithReplayHoldTTL(ttl time.Duration) *HoldCache {
	c.replayTTL = ttl
	return c
}

// HeldSubscriptionIDs returns the cached set of held subscriptions (by status,
// their connection's status, or a live replay), refreshing if stale.
func (c *HoldCache) HeldSubscriptionIDs(ctx context.Context) (map[string]struct{}, error) {
	s, err := c.current(ctx)
	if err != nil {
		return nil, err
	}
	return cloneIDSet(s.held), nil
}

// IsSubscriptionHeld reports whether the subscription is in the held set,
// refreshing if stale, without copying the set.
func (c *HoldCache) IsSubscriptionHeld(ctx context.Context, subscriptionID string) (bool, error) {
	s, err := c.current(ctx)
	if err != nil {
		return false, err
	}
	_, held := s.held[subscriptionID]
	return held, nil
}

// HeldConnectionIDs returns the ids of the PAUSED and DISABLED connections,
// refreshing if stale.
func (c *HoldCache) HeldConnectionIDs(ctx context.Context) (map[string]struct{}, error) {
	s, err := c.current(ctx)
	if err != nil {
		return nil, err
	}
	return cloneIDSet(s.conns), nil
}

// HeldSlices returns immutable, non-nil slices of the held subscription and
// held connection ids from one snapshot, avoiding per-claim map clones.
func (c *HoldCache) HeldSlices(ctx context.Context) (subs, conns []string, err error) {
	s, err := c.current(ctx)
	if err != nil {
		return nil, nil, err
	}
	return s.heldSlice, s.connsSlice, nil
}

func cloneIDSet(src map[string]struct{}) map[string]struct{} {
	out := make(map[string]struct{}, len(src))
	for k := range src {
		out[k] = struct{}{}
	}
	return out
}

func (c *HoldCache) stale(s *holdSnapshot, now time.Time) (statusStale, replayStale bool) {
	statusStale = c.ttl <= 0 || s.statusRefreshed.IsZero() || now.Sub(s.statusRefreshed) >= c.ttl
	replayStale = c.replayTTL <= 0 || s.replayRefreshed.IsZero() || now.Sub(s.replayRefreshed) >= c.replayTTL
	return statusStale, replayStale
}

func (c *HoldCache) current(ctx context.Context) (*holdSnapshot, error) {
	now := time.Now()
	if s := c.snap.Load(); s != nil {
		if ss, rs := c.stale(s, now); !ss && !rs {
			return s, nil
		}
	}
	c.refreshMu.Lock()
	defer c.refreshMu.Unlock()
	now = time.Now()
	s := c.snap.Load()
	statusStale, replayStale := c.stale(s, now)
	if !statusStale && !replayStale {
		return s, nil
	}
	statusSubs, conns, connsSlice, statusRefreshed := s.statusSubs, s.conns, s.connsSlice, s.statusRefreshed
	if statusStale {
		var err error
		statusSubs, _, err = scanIDSet(ctx, c.pool, heldSubscriptionsSQL)
		if err != nil {
			return nil, err
		}
		conns, connsSlice, err = scanIDSet(ctx, c.pool, heldConnectionsSQL)
		if err != nil {
			return nil, err
		}
		statusRefreshed = now
	}
	replaySubs, replayRefreshed := s.replaySubs, s.replayRefreshed
	if replayStale {
		var err error
		replaySubs, _, err = scanIDSet(ctx, c.pool,
			`SELECT subscription_id FROM msg_subscription_replays
			  WHERE status IN ('PENDING', 'RUNNING')`)
		if err != nil {
			return nil, err
		}
		replayRefreshed = now
	}
	held, heldSlice := unionIDSets(statusSubs, replaySubs)
	next := &holdSnapshot{
		held:            held,
		heldSlice:       heldSlice,
		conns:           conns,
		connsSlice:      connsSlice,
		statusSubs:      statusSubs,
		replaySubs:      replaySubs,
		statusRefreshed: statusRefreshed,
		replayRefreshed: replayRefreshed,
	}
	c.snap.Store(next)
	slog.Debug("hold cache refreshed",
		"held_subscriptions", len(held), "held_connections", len(conns), "replay_holds", len(replaySubs))
	return next, nil
}

func unionIDSets(a, b map[string]struct{}) (map[string]struct{}, []string) {
	out := make(map[string]struct{}, len(a)+len(b))
	slice := make([]string, 0, len(a)+len(b))
	for id := range a {
		out[id] = struct{}{}
		slice = append(slice, id)
	}
	for id := range b {
		if _, dup := out[id]; !dup {
			out[id] = struct{}{}
			slice = append(slice, id)
		}
	}
	return out, slice
}

func scanIDSet(ctx context.Context, pool *pgxpool.Pool, sql string) (map[string]struct{}, []string, error) {
	rows, err := pool.Query(ctx, sql)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	out := make(map[string]struct{})
	slice := []string{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, nil, err
		}
		if _, dup := out[id]; !dup {
			out[id] = struct{}{}
			slice = append(slice, id)
		}
	}
	return out, slice, rows.Err()
}

// PendingJobPoller is the claiming half of the dispatch scheduler: it claims
// PENDING jobs ready to dispatch, applies the status and block-on-error
// hold-backs, and hands the rest to the lanes (lane.go), which publish them and
// mark them QUEUED. The poller never waits for a publish; it blocks only when
// BufferCapacity jobs are already in flight.
//
//	poller (leader only) --claim--> lanes[hash(group) % N] --SendMessageBatch--> broker
//	   ^  permits (BufferCapacity)        |  bulk UPDATE status='QUEUED'
//	   +----------- released -------------+
//
// The claim is one plain SELECT of the PENDING jobs in msg_dispatch_jobs (no lock,
// no transaction, no write). A claimed job stays PENDING in the table and is kept
// out of the next claim by the in-memory in-flight id set (the claim's `id <>
// ALL($4)`); "releasing" a job is just removing its id from that set, and a job
// whose process died is simply still PENDING. A double publish
// is acceptable — the router drops a copy whose original is in its pipeline and
// the delivery callback is idempotent — a reordering is not; lane.go holds the
// rule that prevents one.
// permitPool bounds the jobs in flight between claim and lane completion, with
// atomic batch release and acquire: a lane returning N permits frees all N
// before waking the poller, so the poller wakes to claim up to N rows in one
// query rather than waking on the first permit and firing a LIMIT 1 micro-claim.
type permitPool struct {
	mu    sync.Mutex
	used  int
	cap   int
	freed chan struct{} // buffered(1), coalesced wakeup after release
}

func newPermitPool(capacity int) *permitPool {
	return &permitPool{cap: capacity, freed: make(chan struct{}, 1)}
}

func (pp *permitPool) acquireUpTo(ctx context.Context, limit int) (int, error) {
	for {
		pp.mu.Lock()
		if free := pp.cap - pp.used; free > 0 {
			take := min(free, limit)
			pp.used += take
			used := pp.used
			pp.mu.Unlock()
			schedMetrics.bufferInUse.Set(float64(used))
			return take, nil
		}
		pp.mu.Unlock()
		select {
		case <-pp.freed:
		case <-ctx.Done():
			return 0, ctx.Err()
		}
	}
}

func (pp *permitPool) release(n int) {
	if n <= 0 {
		return
	}
	pp.mu.Lock()
	pp.used -= n
	used := pp.used
	pp.mu.Unlock()
	schedMetrics.bufferInUse.Set(float64(used))
	select {
	case pp.freed <- struct{}{}:
	default:
	}
}

func (pp *permitPool) inUse() int {
	pp.mu.Lock()
	defer pp.mu.Unlock()
	return pp.used
}

type PendingJobPoller struct {
	cfg        Config
	pool       *pgxpool.Pool
	lc         *dispatchjob.Lifecycle
	dispatcher *MessageGroupDispatcher
	holdCache  *HoldCache
	// poolCodes composes each job's published pool code from its
	// dispatch_pool_id + client_id. Same refresh cadence as holdCache.
	poolCodes *PoolCodeResolver
	// IsLeader gates claiming: when non-nil and false, the poller idles.
	// Within-group ordering needs a single active scheduler (the in-flight set
	// and the lanes are in-process), so concurrent claims across replicas would
	// publish a group's jobs out of order. nil = always run (standby disabled).
	// Set by Scheduler.Run.
	IsLeader func() bool

	// starveWarnedAt is when warnIfStarved last logged; only the claiming
	// goroutine touches it.
	starveWarnedAt time.Time

	// permits bounds the jobs in the engine: held from just before a claim
	// until the lane has finished with the job.
	permits *permitPool
	// inflight holds the ids of every job handed to a lane and not yet finished.
	inflight *inflightSet
	// claimGeneration orders claims against failures; see lane.go.
	claimGeneration atomic.Uint64
	// rr spreads ungrouped jobs over the lanes.
	rr atomic.Uint64
	// laneFailed is set by a lane that left a job unpublished (or failed to mark
	// it); the poll loop backs off once on seeing it.
	laneFailed atomic.Bool
	lanes      []*lane

	// Seams. The defaults talk to Postgres and the dispatcher; tests replace them.
	claimRows func(ctx context.Context, limit int, heldSubs, heldGroups, inFlight, heldConns, heldPools []string) ([]dispatchClaim, error)
	// holdBack returns each candidate group's earliest holder; last is each
	// candidate group's LAST candidate in the claim (only a holder positioned before
	// a candidate matters, which bounds the lookup).
	holdBack      func(ctx context.Context, last map[string]jobKey) (map[string]jobKey, error)
	heldSlices    func(ctx context.Context) (subs, conns []string, err error)
	heldPoolSlice func(ctx context.Context) ([]string, error)
	heldSubIDs    func(ctx context.Context) (map[string]struct{}, error)
	// heldConnIDs: the PAUSED and DISABLED connections' ids, for jobs naming their own
	// connection. nil is "none" (test engines that do not model it).
	heldConnIDs func(ctx context.Context) (map[string]struct{}, error)
	// heldPoolIDs: the SUSPENDED and ARCHIVED dispatch pools' ids; their jobs
	// wait PENDING (dispatchpool.HeldStatuses). nil is "none".
	heldPoolIDs func(ctx context.Context) (map[string]struct{}, error)
	poolCode    func(ctx context.Context, poolID, clientID string) string
	publish     func(ctx context.Context, toks []DispatchJobToken) (unpublished []string)
	markQueued  func(ctx context.Context, ids []string, createdAts, updatedAts []time.Time) (int64, error)
	// held remembers the groups a claim recently found held back.
	held *heldGroups

	// hookGenSnapshot, when set, runs between a claim's generation increment and
	// its in-flight snapshot — the one window the ordering rule depends on. Tests
	// use it to land a lane's failure handling exactly there.
	hookGenSnapshot func()
	// hookReleased, when set, runs in a lane just before it removes a settled batch
	// from the in-flight set — the last moment a later claim still excludes it.
	hookReleased func()
	// hookSettle, when set, runs in a lane between removing a batch's ids from the
	// in-flight set and reading the generation for its poison marks — the window
	// the second half of the ordering rule depends on.
	hookSettle func()
}

// NewPendingJobPoller wires the poller. The pool-code resolver shares
// holdCache's TTL: both cache slow-moving config read on every claim.
func NewPendingJobPoller(cfg Config, pool *pgxpool.Pool, dispatcher *MessageGroupDispatcher, holdCache *HoldCache) *PendingJobPoller {
	p := newPoller(cfg)
	p.pool = pool
	p.lc = dispatchjob.NewLifecycle(pool)
	p.dispatcher = dispatcher
	p.holdCache = holdCache
	p.poolCodes = NewPoolCodeResolver(pool, cfg.HoldCacheTTL)
	p.claimRows = func(ctx context.Context, limit int, heldSubs, heldGroups, inFlight, heldConns, heldPools []string) ([]dispatchClaim, error) {
		return queryClaim(ctx, p.lc, limit, heldSubs, heldGroups, inFlight, heldConns, heldPools)
	}
	p.holdBack = func(ctx context.Context, last map[string]jobKey) (map[string]jobKey, error) {
		return blockedGroups(ctx, pool, last)
	}
	p.heldSlices = holdCache.HeldSlices
	p.heldPoolSlice = dispatchpool.NewHeldPoolCache(dispatchpool.NewRepository(pool), cfg.HoldCacheTTL).IDSlice
	p.poolCode = p.poolCodes.Resolve
	p.publish = dispatcher.PublishClaim
	p.markQueued = p.updateQueued
	return p
}

// SetPoolCodeResolver replaces the poller's pool-code cache so it can share one
// PoolCodeResolver instance with DestinationResolver instead of caching and
// querying msg_dispatch_pools / tnt_clients twice.
func (p *PendingJobPoller) SetPoolCodeResolver(r *PoolCodeResolver) {
	if r == nil {
		return
	}
	p.poolCodes = r
	p.poolCode = r.Resolve
}

// newPoller builds the engine around a normalised config, without the
// database-backed seams.
func newPoller(cfg Config) *PendingJobPoller {
	cfg = cfg.normalized()
	p := &PendingJobPoller{
		cfg:      cfg,
		permits:  newPermitPool(cfg.BufferCapacity),
		inflight: newInflightSet(),
		held:     newHeldGroups(heldGroupTTL, heldGroupCap),
	}
	p.lanes = make([]*lane, cfg.Dispatchers)
	for i := range p.lanes {
		p.lanes[i] = newLane(p, i)
	}
	return p
}

// batchLimit is the most rows one claim may ask for.
func (p *PendingJobPoller) batchLimit() int {
	return min(p.cfg.BatchSize, p.cfg.BufferCapacity)
}

// acquireUpTo takes between 1 and limit permits, blocking only while zero are
// free.
func (p *PendingJobPoller) acquireUpTo(ctx context.Context, limit int) (int, error) {
	return p.permits.acquireUpTo(ctx, limit)
}

// release returns n permits atomically before waking a waiting poller.
func (p *PendingJobPoller) release(n int) {
	p.permits.release(n)
}

// permitsInUse reports how many permits are currently held.
func (p *PendingJobPoller) permitsInUse() int {
	return p.permits.inUse()
}

// Run drives the poller and its lanes until ctx is cancelled, then waits for the
// lanes to finish the batch each is sending.
func (p *PendingJobPoller) Run(ctx context.Context) {
	slog.Info("dispatch job poller starting",
		"interval", p.cfg.PollInterval, "batch_size", p.cfg.BatchSize,
		"buffer_capacity", p.cfg.BufferCapacity, "dispatchers", p.cfg.Dispatchers)
	wg := p.startLanes(ctx)
	defer func() {
		wg.Wait()
		slog.Info("dispatch job poller stopped")
	}()
	for ctx.Err() == nil {
		if p.IsLeader != nil && !p.IsLeader() {
			sleepCtx(ctx, p.cfg.PollInterval) // only the leader claims
			continue
		}
		res := p.claimOnce(ctx)
		if ctx.Err() != nil {
			return
		}
		if res.err != nil {
			slog.Warn("poll error", "err", res.err)
		}
		// Back off when looping at once would spin on the same rows: a short
		// claim (the backlog is drained), a claim that submitted nothing (all
		// held), an error, or a lane that could not publish — a failing broker
		// leaves its rows PENDING, so without this it is retried in a hot loop.
		failed := p.laneFailed.Swap(false)
		if res.err != nil || res.claimed < res.want || res.submitted == 0 || failed {
			sleepCtx(ctx, p.cfg.PollInterval)
		}
	}
}

// sleepCtx waits d or until ctx ends.
func sleepCtx(ctx context.Context, d time.Duration) {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
	case <-ctx.Done():
	}
}

// claimResult is what one claim did. want is the permits it held, claimed the
// rows the query returned, submitted the jobs handed to lanes (the rest were
// held back and stay PENDING).
type claimResult struct {
	want, claimed, submitted int
	err                      error
}

// claimOnce is one pass of the poller: take permits (blocking while the buffer is
// full), claim up to that many rows, hand the dispatchable ones to the lanes,
// give back the permits it did not use.
func (p *PendingJobPoller) claimOnce(ctx context.Context) claimResult {
	want, err := p.acquireUpTo(ctx, p.batchLimit())
	if err != nil {
		return claimResult{err: err}
	}
	start := time.Now()
	res := p.claimHeld(ctx, want)
	p.release(want - res.submitted)
	res.want = want
	if res.err == nil || ctx.Err() == nil {
		schedMetrics.observePoll(start, res.err)
	}
	return res
}

// claimHeld claims up to want rows while holding want permits; it submits the
// dispatchable ones (each keeps a permit, released by its lane), restores the
// rest (held, withheld) to the queue so they are claimed again, and leaves the
// caller to release the permits.
func (p *PendingJobPoller) claimHeld(ctx context.Context, want int) claimResult {
	if p.IsLeader != nil && !p.IsLeader() {
		return claimResult{} // leadership lost while waiting for permits
	}
	ctx, cancel := context.WithTimeout(ctx, claimTimeout)
	defer cancel()

	// The excluded sets go INTO the claim query (never nil: `<> ALL(NULL)` is
	// NULL, which would exclude every row). Prefer the zero-alloc slice seams
	// unless a test installed the map-returning seams.
	var heldSubIDs, heldConns []string
	if p.heldSubIDs == nil && p.heldConnIDs == nil && p.heldSlices != nil {
		var err error
		heldSubIDs, heldConns, err = p.heldSlices(ctx)
		if err != nil {
			return claimResult{err: err}
		}
	} else {
		heldSubIDs = []string{}
		if p.heldSubIDs != nil {
			subs, err := p.heldSubIDs(ctx)
			if err != nil {
				return claimResult{err: err}
			}
			heldSubIDs = make([]string, 0, len(subs))
			for id := range subs {
				heldSubIDs = append(heldSubIDs, id)
			}
		}
		heldConns = []string{}
		if p.heldConnIDs != nil {
			pc, err := p.heldConnIDs(ctx)
			if err != nil {
				return claimResult{err: err}
			}
			heldConns = make([]string, 0, len(pc))
			for id := range pc {
				heldConns = append(heldConns, id)
			}
		}
	}
	schedMetrics.heldSubscriptions.Set(float64(len(heldSubIDs)))
	schedMetrics.heldConnections.Set(float64(len(heldConns)))

	// And the held (SUSPENDED / ARCHIVED) pools: their jobs wait, unclaimed.
	heldPools := []string{}
	if p.heldPoolIDs == nil && p.heldPoolSlice != nil {
		var err error
		heldPools, err = p.heldPoolSlice(ctx)
		if err != nil {
			return claimResult{err: err}
		}
	} else if p.heldPoolIDs != nil {
		hp, err := p.heldPoolIDs(ctx)
		if err != nil {
			return claimResult{err: err}
		}
		heldPools = make([]string, 0, len(hp))
		for id := range hp {
			heldPools = append(heldPools, id)
		}
	}

	// The generation is incremented BEFORE the in-flight set is snapshotted, and the
	// snapshot BEFORE the claim statement runs. That order is what the ordering
	// rule in lane.go rests on: a lane that fails a job removes it from the set,
	// then reads the counter; a claim whose generation exceeds that reading took its
	// snapshot after the removal, so it returns the job again, in order — and a
	// claim that excluded the job (its snapshot still held it) has a generation at
	// or below the poison mark.
	gen := p.claimGeneration.Add(1)
	if p.hookGenSnapshot != nil {
		p.hookGenSnapshot()
	}
	snap := p.inflight.snapshot()

	claimStart := time.Now()
	claims, err := p.claimRows(ctx, want, heldSubIDs, p.held.active(time.Now()), snap.ids, heldConns, heldPools)
	schedMetrics.claimDuration.Observe(time.Since(claimStart).Seconds())
	if err != nil {
		return claimResult{err: err}
	}
	if len(claims) == 0 {
		return claimResult{}
	}
	schedMetrics.claimed.Add(float64(len(claims)))
	if len(claims) >= want {
		schedMetrics.fullBatches.Inc()
	}

	// The claim excludes this process's in-flight ids, so it cannot return one; a row
	// that does is dropped (and counted) rather than published twice.
	var already int
	claims, already = p.inflight.filterNotInFlight(claims)
	if already > 0 {
		schedMetrics.alreadyInFlight.Add(float64(already))
	}
	if len(claims) == 0 {
		return claimResult{}
	}

	// What stays in Go is the blocked-group / BLOCK_ON_ERROR hold-back, which is
	// positional (a job waits behind an EARLIER failed sibling) and so stays out
	// of SQL. Only BLOCK_ON_ERROR jobs are ever held back (IMMEDIATE and
	// NEXT_ON_ERROR keep flowing), so build the lookup map ONLY for groups that
	// actually have a BLOCK_ON_ERROR candidate in this claim — skipping the
	// GroupHoldersSQL round-trip altogether when none do.
	var last map[string]jobKey
	for _, c := range claims {
		if common.ParseDispatchMode(c.mode) != common.DispatchBlockOnError {
			continue
		}
		if last == nil {
			last = make(map[string]jobKey)
		}
		g := messageGroupKey(c.group)
		if g == defaultMessageGroup {
			last[g] = unboundedKey // the ungrouped bucket mixes positions of unrelated rows
		} else {
			last[g] = c.key() // claims arrive in position order within a group
		}
	}
	dispatchable := claims
	if len(last) > 0 {
		blocked, err := p.holdBack(ctx, last)
		if err != nil {
			return claimResult{claimed: len(claims), err: err}
		}
		if len(blocked) > 0 {
			// A FAILED/ERROR sibling (or one sitting out a retry backoff) holds back this
			// group's BLOCK_ON_ERROR jobs; IMMEDIATE and NEXT_ON_ERROR keep flowing.
			dispatchable = filterByDispatchMode(claims, blocked)
			// Remember the groups just found held, so the next claims skip them instead of
			// filling their batch with the same held rows over and over.
			if len(dispatchable) < len(claims) {
				kept := make(map[string]struct{}, len(dispatchable))
				for _, c := range dispatchable {
					kept[c.id] = struct{}{}
				}
				heldSet := make(map[string]struct{})
				for _, c := range claims {
					if _, ok := kept[c.id]; !ok && c.group != "" {
						heldSet[c.group] = struct{}{}
					}
				}
				p.held.addAll(heldSet, time.Now())
			}
		}
	}
	schedMetrics.heldGroups.Set(float64(p.held.size()))
	// A claim that excluded a doomed in-flight job of a group must not submit the
	// group's jobs: they are behind it (see lane.go). They stay PENDING.
	var withheld int
	dispatchable, withheld = p.inflight.filterNotDoomed(snap, dispatchable)
	// What was claimed and not submitted — held back, or withheld — simply stays
	// PENDING and is claimed again, in order (it was never in the in-flight set).
	schedMetrics.withheldDoomed.Add(float64(withheld))
	held := len(claims) - len(dispatchable) - withheld
	schedMetrics.skippedHeld.Add(float64(held))
	if held > 0 {
		slog.Debug("message group blocked, holding ordered jobs", "held", held, "dispatching", len(dispatchable))
	}
	if len(dispatchable) == 0 {
		p.warnIfStarved(len(claims), want, held, len(heldSubIDs))
		return claimResult{claimed: len(claims)}
	}

	jobs := make([]laneJob, len(dispatchable))
	for i, c := range dispatchable {
		jobs[i] = laneJob{
			gen:       gen,
			createdAt: c.createdAt,
			updatedAt: c.updatedAt,
			tok: DispatchJobToken{
				JobID:        c.id,
				MessageGroup: c.group,
				Mode:         c.mode,
				PoolCode:     p.poolCode(ctx, c.poolID, c.clientID),
				// Carried unresolved: the publisher turns them into the
				// destination queue (tenant from the client, priority from the
				// subscription), which the pool code says nothing about.
				ClientID:       c.clientID,
				SubscriptionID: c.subID,
				// The job's OWN priority claim — takes precedence over the
				// subscription's at publish time (R4). "" when unset.
				Queue: c.queue,
			},
		}
	}
	// In the set BEFORE the first send: a lane may finish a job (and remove it)
	// the instant it receives it.
	p.inflight.add(jobs)
	for _, j := range jobs {
		// Never blocks: the permits bound the jobs in the engine to
		// BufferCapacity, which is every lane channel's capacity.
		p.lanes[p.laneFor(j.tok.MessageGroup)].in <- j
	}
	return claimResult{claimed: len(claims), submitted: len(jobs)}
}

// laneFor picks the lane for a message group: a stable FNV-1a-32 hash, so one
// group is always published by one lane, in claim order. Ungrouped jobs carry no
// ordering and are spread round-robin.
func (p *PendingJobPoller) laneFor(group string) int {
	if group == "" {
		return int(p.rr.Add(1) % uint64(len(p.lanes)))
	}
	var h uint32 = 2166136261
	for i := 0; i < len(group); i++ {
		h ^= uint32(group[i])
		h *= 16777619
	}
	return int(h % uint32(len(p.lanes)))
}

// queryClaim is the default claimRows: the lifecycle's claim of the job table
// (one plain SELECT), in delivery order.
func queryClaim(ctx context.Context, lc *dispatchjob.Lifecycle, limit int, heldSubs, heldGroups, inFlight, heldConns, heldPools []string) ([]dispatchClaim, error) {
	rows, err := lc.ClaimPending(ctx, limit, heldSubs, heldGroups, inFlight, heldConns, heldPools)
	if err != nil {
		return nil, err
	}
	claims := make([]dispatchClaim, len(rows))
	for i, r := range rows {
		c := dispatchClaim{
			id: r.ID, mode: r.Mode, sequence: r.Sequence,
			createdAt: r.CreatedAt, updatedAt: r.UpdatedAt,
		}
		if r.SubscriptionID != nil {
			c.subID = *r.SubscriptionID
		}
		if r.MessageGroup != nil {
			c.group = *r.MessageGroup
		}
		if r.DispatchPoolID != nil {
			c.poolID = *r.DispatchPoolID
		}
		if r.ClientID != nil {
			c.clientID = *r.ClientID
		}
		if r.Queue != nil {
			c.queue = *r.Queue
		}
		claims[i] = c
	}
	return claims, nil
}

// updateQueued is the default markQueued: one bulk UPDATE (the dispatch-job
// lifecycle's MarkQueued) on the scheduler's own pooled connection, no transaction. It is optimistic on the row version the claim
// read: a row is updated only if it is still PENDING AND its updated_at is the
// one the claim saw. The status guard alone is not enough — the router can
// deliver, and the callback process the job and reschedule it back to PENDING
// (retry, deferral, BLOCK_ON_ERROR hold), before this runs; setting QUEUED then
// would strand a job that has no message in the queue until the stale sweep.
// Every status transition on the table stamps updated_at, so any move at all
// changes the version. The statement reads each (id, created_at) pair by primary key.
func (p *PendingJobPoller) updateQueued(ctx context.Context, ids []string, createdAts, updatedAts []time.Time) (int64, error) {
	return p.lc.MarkQueued(ctx, ids, createdAts, updatedAts)
}

// starveWarnEvery rate-limits the starvation warning.
const starveWarnEvery = time.Minute

// warnIfStarved logs when a FULL claim submitted nothing. That is the signature
// of starvation: the LIMIT window is filled with rows that are held back behind
// a failed sibling, so nothing behind them is ever reached, and without this it
// is completely silent.
// Held-subscription rows no longer count — the claim query excludes them — so
// the held figure is the size of the excluded set, for context. At most once
// per starveWarnEvery.
func (p *PendingJobPoller) warnIfStarved(claimed, want, held, heldSubscriptions int) {
	if claimed < want || !p.starveWarnDue(time.Now()) {
		return
	}
	slog.Warn("dispatch poller claimed a full batch and submitted none of it; jobs behind it may be starved",
		"claimed", claimed,
		"held_skipped", held,
		"held_subscriptions_excluded", heldSubscriptions)
}

// starveWarnDue reports whether a starvation warning may be logged at now, and
// records it when so.
func (p *PendingJobPoller) starveWarnDue(now time.Time) bool {
	if !p.starveWarnedAt.IsZero() && now.Sub(p.starveWarnedAt) < starveWarnEvery {
		return false
	}
	p.starveWarnedAt = now
	return true
}

// dispatchClaim is one PENDING job returned by the claim. group, subID,
// poolID and clientID are "" when the column is NULL. createdAt is the job's
// created_at and updatedAt the job's version (updated_at) at the claim.
//
// poolID and clientID are the INPUTS to pool-code resolution, not the code
// itself: the job carries dispatch_pool_id, while the code lives on
// msg_dispatch_pools and the client identifier on tnt_clients. They are
// resolved through PoolCodeResolver rather than joined, so the claim stays a
// read of msg_dispatch_jobs alone.
type dispatchClaim struct {
	id, subID, group, mode, poolID, clientID, queue string
	sequence                                        int32
	createdAt, updatedAt                            time.Time
}

// key is the claim's position in its group's delivery order — the same
// (sequence, created_at, id) the claim query sorts by.
func (c dispatchClaim) key() jobKey {
	return jobKey{sequence: c.sequence, createdAt: c.createdAt, id: c.id}
}

// jobKey totally orders the jobs of one message group. "Earlier" has to be a
// real comparison rather than mere set membership: a group is held back by a
// job IN FRONT of the candidate, and a group that held itself back — the
// backed-off job blocked by its own presence — would never dispatch again.
type jobKey struct {
	sequence  int32
	createdAt time.Time
	id        string
}

// before reports whether k comes before other in delivery order.
func (k jobKey) before(other jobKey) bool {
	if k.sequence != other.sequence {
		return k.sequence < other.sequence
	}
	if !k.createdAt.Equal(other.createdAt) {
		return k.createdAt.Before(other.createdAt)
	}
	return k.id < other.id
}

// messageGroupKey maps a claim's message_group to its grouping key: jobs
// without a group bucket under "default".
func messageGroupKey(group string) string {
	if group == "" {
		return defaultMessageGroup
	}
	return group
}

// groupByMessageGroup buckets claims by grouping key. The poll query's
// (message_group, sequence, created_at) order is preserved within each
// group — that order is what the dispatcher's per-group FIFO relies on.
func groupByMessageGroup(claims []dispatchClaim) map[string][]dispatchClaim {
	grouped := make(map[string][]dispatchClaim)
	for _, c := range claims {
		key := messageGroupKey(c.group)
		grouped[key] = append(grouped[key], c)
	}
	return grouped
}

// filterByDispatchMode keeps the claims whose mode allows dispatch given
// the blocked groups. Only BLOCK_ON_ERROR — "strict FIFO; a failed job
// blocks the group until resolved" — is held back by a failed sibling.
// IMMEDIATE carries no ordering at all, and NEXT_ON_ERROR is ordered but
// explicitly "the group moves on" past a failure, so neither is blocked.
// Unknown modes parse leniently to IMMEDIATE and therefore dispatch.
// filterByDispatchMode applies the BLOCK_ON_ERROR hold-back: a job waits while
// an EARLIER job in its group is holding the group up.
//
// Holding means the earlier job has not got through and is not going to on its
// own right now — it failed, or it is sitting out a retry backoff. Both keep
// their place at the front of the group: a backed-off job is still the next
// message that must be delivered, so nothing behind it may go past while it
// waits. Delivering its successors and letting it rejoin afterwards is exactly
// the reordering BLOCK_ON_ERROR exists to prevent.
//
// The comparison is POSITIONAL, not set membership. "This group contains a
// backed-off job" would include the backed-off job itself once its backoff
// expired, and the group would never move again.
//
// IMMEDIATE and NEXT_ON_ERROR keep flowing — neither promises to stop for a
// sibling.
func filterByDispatchMode(claims []dispatchClaim, holders map[string]jobKey) []dispatchClaim {
	kept := make([]dispatchClaim, 0, len(claims))
	for _, c := range claims {
		if common.ParseDispatchMode(c.mode) == common.DispatchBlockOnError {
			if holder, ok := holders[messageGroupKey(c.group)]; ok && holder.before(c.key()) {
				continue
			}
		}
		kept = append(kept, c)
	}
	return kept
}

// pgxQuerier is the one method blockedGroups needs; a pool or a transaction.
type pgxQuerier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

// blockedGroups returns, for each candidate group, the EARLIEST job holding it
// — one batch query per poll (dispatchjob.GroupHoldersSQL): a FAILED/ERROR job
// or a PENDING job with a future scheduled_for, both from
// msg_dispatch_jobs. A NULL message_group can never block: `= ANY` never
// matches NULL, so a failed ungrouped job does not hold back the "default"
// bucket. Preserve that exactly — only a row whose message_group is literally
// 'default' blocks ungrouped jobs.
func blockedGroups(ctx context.Context, q pgxQuerier, last map[string]jobKey) (map[string]jobKey, error) {
	holders := make(map[string]jobKey)
	if len(last) == 0 {
		return holders, nil
	}
	groups := make([]string, 0, len(last))
	seqs := make([]int32, 0, len(last))
	created := make([]time.Time, 0, len(last))
	ids := make([]string, 0, len(last))
	for g, k := range last {
		groups, seqs, created, ids = append(groups, g), append(seqs, k.sequence), append(created, k.createdAt), append(ids, k.id)
	}
	rows, err := q.Query(ctx, dispatchjob.GroupHoldersSQL, dispatchjob.GroupHoldingStatuses, groups, seqs, created, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var g string
		var k jobKey
		if err := rows.Scan(&g, &k.sequence, &k.createdAt, &k.id); err != nil {
			return nil, err
		}
		holders[g] = k
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return holders, nil
}

// unboundedKey sorts after every real job: the lookup bound for a group whose
// candidates give no meaningful position.
var unboundedKey = jobKey{sequence: 1<<31 - 1, createdAt: time.Date(9999, 1, 1, 0, 0, 0, 0, time.UTC), id: "~"}

// DispatchJobToken is the value the poller hands the dispatcher. It
// carries just enough to publish to the queue without re-reading the
// job row.
type DispatchJobToken struct {
	JobID        string
	MessageGroup string
	TargetURL    string
	// PoolCode is the RESOLVED, client-namespaced code (see PoolCodeResolver):
	// {clientIdentifier}-{poolCode} for a client-owned pool,
	// platform-{poolCode} for a platform-level one,
	// {clientIdentifier}-DEFAULT-POOL when the job has no pool, and
	// platform-DEFAULT-POOL when it has neither (poolcode.go; the router
	// merges config documents by code, so a bare platform code could collide
	// with another source's pool). Carrying it is what puts a
	// subscription's configured concurrency and rate limit into force.
	//
	// Treat it as opaque — never split it back apart.
	PoolCode string
	// Mode is the job's raw dispatch mode. The router needs it to decide
	// whether the message group is ordered: an absent mode parses to IMMEDIATE,
	// which sends the message down the concurrent path and silently discards
	// the FIFO guarantee the group exists to provide.
	Mode string
	// ClientID and SubscriptionID are the job's own foreign keys, carried
	// unresolved for the publisher to turn into a destination queue: the
	// client gives the tenant segment, the subscription the priority. Both may
	// be empty — a client-less job publishes under the platform tenant, and a
	// job with no subscription at the DEFAULT priority.
	ClientID       string
	SubscriptionID string
	// Queue is the job's OWN stored priority claim (msg_dispatch_jobs.queue,
	// raw and unresolved, "" when unset). Takes precedence over the
	// subscription's at publish time (docs/spec/dispatch-job-priority.md R4).
	Queue string
}

// Held-group memory (claimHeld): groups a claim just found held are skipped by the
// next claims' walk for heldGroupTTL, so a batch-full of held rows at the head of
// the order does not fill every claim and starve the groups behind it.
var (
	heldGroupTTL = 5 * time.Second
	heldGroupCap = 10_000
)

type heldGroups struct {
	mu     sync.Mutex
	ttl    time.Duration
	cap    int
	expiry map[string]time.Time
}

func newHeldGroups(ttl time.Duration, capacity int) *heldGroups {
	return &heldGroups{ttl: ttl, cap: capacity, expiry: make(map[string]time.Time)}
}

// add remembers group as held from now; over the cap the oldest entry is dropped.
func (h *heldGroups) add(group string, now time.Time) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.expiry[group] = now.Add(h.ttl)
	h.evictOverCapLocked()
}

// addAll remembers every group in groups as held from now under one lock hold.
func (h *heldGroups) addAll(groups map[string]struct{}, now time.Time) {
	if len(groups) == 0 {
		return
	}
	exp := now.Add(h.ttl)
	h.mu.Lock()
	defer h.mu.Unlock()
	for g := range groups {
		h.expiry[g] = exp
	}
	h.evictOverCapLocked()
}

func (h *heldGroups) evictOverCapLocked() {
	for len(h.expiry) > h.cap {
		var oldest string
		var at time.Time
		for g, e := range h.expiry {
			if oldest == "" || e.Before(at) {
				oldest, at = g, e
			}
		}
		delete(h.expiry, oldest)
	}
}

// active lists the groups still remembered at now (never nil), forgetting the rest.
func (h *heldGroups) active(now time.Time) []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := make([]string, 0, len(h.expiry))
	for g, e := range h.expiry {
		if !e.After(now) {
			delete(h.expiry, g)
			continue
		}
		out = append(out, g)
	}
	return out
}

func (h *heldGroups) size() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.expiry)
}
