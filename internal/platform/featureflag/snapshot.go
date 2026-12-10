package featureflag

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/flowcatalyst/flowcatalyst-go/internal/ids"
	"github.com/flowcatalyst/flowcatalyst-go/internal/sqlc/dbq"
	"github.com/flowcatalyst/go-sdk/usecase"
)

// NotifyChannel is the PostgreSQL LISTEN/NOTIFY channel fired inside the
// committing transaction of every feature-flag or client-override write.
const NotifyChannel = "fc_flags_changed"

// Default SSE /flags/watch stream concurrency limits per platform process.
const (
	DefaultMaxWatchStreams       = 1000
	DefaultMaxWatchStreamsPerApp = 100
)

// Snapshot is the compact, revisioned runtime ruleset delivered to an
// application by GET /api/applications/{appCode}/flags/snapshot. Wire field
// names match docs/contracts/flags.md and flowcatalyst-framework/go/flags.
type Snapshot struct {
	Application string              `json:"application,omitempty"`
	Revision    string              `json:"revision"`
	Flags       []SnapshotFlagState `json:"flags"`
}

// SnapshotFlagState is the runtime evaluation state for one flag.
// DefaultValue intentionally omits `omitempty` so an explicit boolean `false`
// override is never dropped on serialization.
type SnapshotFlagState struct {
	Key             string                            `json:"key"`
	ValueType       ValueType                         `json:"valueType"`
	Killed          bool                              `json:"killed"`
	DefaultValue    any                               `json:"defaultValue"`
	Salt            string                            `json:"salt,omitempty"`
	Rules           []Rule                            `json:"rules,omitempty"`
	ClientOverrides map[string]SnapshotClientOverride `json:"clientOverrides,omitempty"`
}

// SnapshotClientOverride is one active, enabled client's override inside a
// snapshot. Value intentionally omits `omitempty` so `false` is never dropped.
type SnapshotClientOverride struct {
	ClientIdentifier string `json:"clientIdentifier,omitempty"`
	Locked           bool   `json:"locked,omitempty"`
	Value            any    `json:"value"`
	SubRules         []Rule `json:"subRules,omitempty"`
}

// BuildSnapshot builds the compact revisioned Snapshot for one application
// inside a single REPEATABLE READ READ ONLY transaction so revision, flags,
// and enabled client overrides are always mutually consistent.
// Client overrides are filtered to clients that are ACTIVE in tnt_clients AND
// enabled for the application in app_client_configs, with clientIdentifier
// attached for O(1) alias evaluation on the consumer side.
func (r *Repository) BuildSnapshot(ctx context.Context, appID ids.ApplicationID, appCode string) (*Snapshot, error) {
	tx, err := r.pool.BeginTx(ctx, pgx.TxOptions{
		IsoLevel:   pgx.RepeatableRead,
		AccessMode: pgx.ReadOnly,
	})
	if err != nil {
		return nil, fmt.Errorf("feature_flags BuildSnapshot begin tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	q := r.q.WithTx(tx)

	revVal, err := q.FeatureFlagRevisionGet(ctx, appID)
	rev := "0"
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return nil, fmt.Errorf("feature_flags BuildSnapshot revision: %w", err)
	}
	if err == nil {
		rev = strconv.FormatInt(revVal, 10)
	}

	flagRows, err := q.FeatureFlagListByApp(ctx, appID)
	if err != nil {
		return nil, fmt.Errorf("feature_flags BuildSnapshot flags: %w", err)
	}
	flags, err := rowsToFlags(flagRows)
	if err != nil {
		return nil, err
	}

	ovRows, err := q.FeatureFlagOverrideListEnabledForAppSnapshot(ctx, appID)
	if err != nil {
		return nil, fmt.Errorf("feature_flags BuildSnapshot overrides: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("feature_flags BuildSnapshot commit: %w", err)
	}

	ovByFlag := make(map[ids.FeatureFlagID]map[string]SnapshotClientOverride, len(flags))
	for _, row := range ovRows {
		val, err := decodeOptionalFlagValue(row.Value)
		if err != nil {
			slog.Error("feature flag override has corrupt value in snapshot", "id", row.ID, "err", err)
			return nil, usecase.Internal("CORRUPT_FEATURE_FLAG_OVERRIDE_VALUE",
				fmt.Sprintf("feature flag override %s has corrupt value", row.ID), err)
		}
		subRules, err := decodeRules(row.SubRules)
		if err != nil {
			slog.Error("feature flag override has corrupt sub_rules in snapshot", "id", row.ID, "err", err)
			return nil, usecase.Internal("CORRUPT_FEATURE_FLAG_OVERRIDE_SUB_RULES",
				fmt.Sprintf("feature flag override %s has corrupt sub_rules", row.ID), err)
		}
		m := ovByFlag[row.FlagID]
		if m == nil {
			m = make(map[string]SnapshotClientOverride)
			ovByFlag[row.FlagID] = m
		}
		var subRulesOut []Rule
		if len(subRules) > 0 {
			subRulesOut = subRules
		}
		m[string(row.ClientID)] = SnapshotClientOverride{
			ClientIdentifier: row.ClientIdentifier,
			Locked:           row.Locked,
			Value:            val,
			SubRules:         subRulesOut,
		}
	}

	states := make([]SnapshotFlagState, 0, len(flags))
	for i := range flags {
		f := &flags[i]
		var rulesOut []Rule
		if len(f.Rules) > 0 {
			rulesOut = f.Rules
		}
		states = append(states, SnapshotFlagState{
			Key:             f.Key,
			ValueType:       f.ValueType,
			Killed:          f.Killed,
			DefaultValue:    f.DefaultOverride,
			Salt:            f.Salt,
			Rules:           rulesOut,
			ClientOverrides: ovByFlag[f.ID],
		})
	}
	return &Snapshot{
		Application: appCode,
		Revision:    rev,
		Flags:       states,
	}, nil
}

// Watcher fans out PostgreSQL `NOTIFY fc_flags_changed, '<application_id>'`
// wake-ups to every in-process SSE watch handler. One dedicated LISTEN
// connection per platform process (never one LISTEN connection per request),
// mirroring internal/platform/function/control/listener.go.
//
// On each NOTIFY, Watcher fetches the application's latest revision once and
// caches it in memory so N connected SSE streams for the same app do not issue
// N identical DB queries simultaneously.
type Watcher struct {
	pool *pgxpool.Pool
	q    *dbq.Queries
	log  *slog.Logger

	mu        sync.Mutex
	nextID    uint64
	totalSubs int
	maxGlobal int
	maxPerApp int
	subs      map[ids.ApplicationID]map[uint64]chan struct{} // appID -> subID -> buffered(1) wakeup chan; owned by Watcher, removed by unsubscribe
	revs      map[ids.ApplicationID]string                   // appID -> latest revision fetched once per NOTIFY
	onReady   func()
}

// NewWatcher builds a Watcher. Call Run(ctx) in a background goroutine to
// start LISTENing; until Run starts (or during a Postgres blip), subscribers
// simply rely on their own keepalive/recheck timer.
func NewWatcher(pool *pgxpool.Pool, log *slog.Logger) *Watcher {
	if log == nil {
		log = slog.Default()
	}
	var q *dbq.Queries
	if pool != nil {
		q = dbq.New(pool)
	}
	return &Watcher{
		pool:      pool,
		q:         q,
		log:       log,
		maxGlobal: DefaultMaxWatchStreams,
		maxPerApp: DefaultMaxWatchStreamsPerApp,
		subs:      make(map[ids.ApplicationID]map[uint64]chan struct{}),
		revs:      make(map[ids.ApplicationID]string),
	}
}

// SetLimits updates the global and per-application active subscriber caps
// enforced by TrySubscribe. Non-positive values keep the default limits.
func (w *Watcher) SetLimits(maxGlobal, maxPerApp int) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if maxGlobal > 0 {
		w.maxGlobal = maxGlobal
	}
	if maxPerApp > 0 {
		w.maxPerApp = maxPerApp
	}
}

// Subscribe registers a wake-up channel for appID and returns an unsubscribe
// function that MUST be called when the stream exits. Notifications coalesce
// in a 1-element buffered channel so slow readers never block the LISTEN loop.
func (w *Watcher) Subscribe(appID ids.ApplicationID) (<-chan struct{}, func()) {
	ch, unsub, _ := w.subscribe(appID, false)
	return ch, unsub
}

// TrySubscribe registers a wake-up channel for appID if both the global and
// per-application active stream caps permit it. Returns (nil, nil, false) when
// either cap would be exceeded.
func (w *Watcher) TrySubscribe(appID ids.ApplicationID) (<-chan struct{}, func(), bool) {
	return w.subscribe(appID, true)
}

func (w *Watcher) subscribe(appID ids.ApplicationID, enforceLimits bool) (<-chan struct{}, func(), bool) {
	ch := make(chan struct{}, 1)
	w.mu.Lock()
	if enforceLimits {
		maxGlobal := w.maxGlobal
		if maxGlobal <= 0 {
			maxGlobal = DefaultMaxWatchStreams
		}
		maxPerApp := w.maxPerApp
		if maxPerApp <= 0 {
			maxPerApp = DefaultMaxWatchStreamsPerApp
		}
		if w.totalSubs >= maxGlobal || len(w.subs[appID]) >= maxPerApp {
			w.mu.Unlock()
			return nil, nil, false
		}
	}
	w.nextID++
	id := w.nextID
	m := w.subs[appID]
	if m == nil {
		m = make(map[uint64]chan struct{})
		w.subs[appID] = m
	}
	m[id] = ch
	w.totalSubs++
	w.mu.Unlock()

	var once sync.Once
	unsub := func() {
		once.Do(func() {
			w.mu.Lock()
			if m := w.subs[appID]; m != nil {
				if _, existed := m[id]; existed {
					delete(m, id)
					w.totalSubs--
				}
				if len(m) == 0 {
					delete(w.subs, appID)
					delete(w.revs, appID)
				}
			}
			w.mu.Unlock()
		})
	}
	return ch, unsub, true
}

// CachedRevision returns the latest revision cached by the LISTEN loop for
// appID, avoiding a per-subscriber DB query storm on NOTIFY.
func (w *Watcher) CachedRevision(appID ids.ApplicationID) (string, bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	rev, ok := w.revs[appID]
	return rev, ok
}

func (w *Watcher) hasSubscribers(appID ids.ApplicationID) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return len(w.subs[appID]) > 0
}

func (w *Watcher) subscribedApps() []ids.ApplicationID {
	w.mu.Lock()
	defer w.mu.Unlock()
	apps := make([]ids.ApplicationID, 0, len(w.subs))
	for appID := range w.subs {
		apps = append(apps, appID)
	}
	return apps
}

func (w *Watcher) refreshRevision(ctx context.Context, appID ids.ApplicationID) {
	if w.q == nil || !w.hasSubscribers(appID) {
		return
	}
	qCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	revVal, err := w.q.FeatureFlagRevisionGet(qCtx, appID)
	rev := "0"
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		w.mu.Lock()
		delete(w.revs, appID)
		w.mu.Unlock()
		return
	}
	if err == nil {
		rev = strconv.FormatInt(revVal, 10)
	}
	w.mu.Lock()
	if len(w.subs[appID]) > 0 {
		w.revs[appID] = rev
	}
	w.mu.Unlock()
}

func (w *Watcher) refreshAllSubscribed(ctx context.Context) {
	w.mu.Lock()
	clear(w.revs)
	w.mu.Unlock()
	for _, appID := range w.subscribedApps() {
		w.refreshRevision(ctx, appID)
	}
}

// wake notifies every subscriber registered for appID.
func (w *Watcher) wake(appID ids.ApplicationID) {
	w.mu.Lock()
	m := w.subs[appID]
	chans := make([]chan struct{}, 0, len(m))
	for _, ch := range m {
		chans = append(chans, ch)
	}
	w.mu.Unlock()
	for _, ch := range chans {
		select {
		case ch <- struct{}{}:
		default: // already queued a wake-up
		}
	}
}

// wakeAll notifies every active subscriber across all applications (called
// after a LISTEN reconnect so no subscriber misses a revision bump that
// happened while the connection was down).
func (w *Watcher) wakeAll() {
	w.mu.Lock()
	var chans []chan struct{}
	for _, m := range w.subs {
		for _, ch := range m {
			chans = append(chans, ch)
		}
	}
	w.mu.Unlock()
	for _, ch := range chans {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

// Run holds one dedicated LISTEN fc_flags_changed connection for ctx's
// lifetime, reconnecting with exponential backoff (1s..30s) on error.
func (w *Watcher) Run(ctx context.Context) {
	backoff := time.Second
	connectedBefore := false
	for ctx.Err() == nil {
		err := w.listenOnce(ctx, func() {
			backoff = time.Second
			if connectedBefore {
				w.refreshAllSubscribed(ctx)
				w.wakeAll()
			}
			connectedBefore = true
			if w.onReady != nil {
				w.onReady()
			}
		})
		if ctx.Err() != nil {
			return // shutdown
		}
		w.log.Warn("feature flags: LISTEN fc_flags_changed failed; reconnecting",
			"err", err, "retry_in", backoff)
		select {
		case <-ctx.Done(): // shutdown
			return
		case <-time.After(backoff): // reconnect backoff elapsed
		}
		backoff = min(backoff*2, 30*time.Second)
	}
}

func (w *Watcher) listenOnce(ctx context.Context, ready func()) error {
	pooled, err := w.pool.Acquire(ctx)
	if err != nil {
		if ctx.Err() != nil {
			return nil
		}
		return err
	}
	// Hijack takes the dedicated LISTEN connection out of the pool so it does
	// not starve query slots and cleanly closes on cancellation.
	conn := pooled.Hijack()
	defer func() { _ = conn.Close(context.WithoutCancel(ctx)) }()

	if _, err := conn.Exec(ctx, "LISTEN "+pgx.Identifier{NotifyChannel}.Sanitize()); err != nil {
		if ctx.Err() != nil {
			return nil
		}
		return err
	}
	if ready != nil {
		ready()
	}
	for {
		n, err := conn.WaitForNotification(ctx)
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, context.Canceled) {
				return nil
			}
			return err
		}
		if n.Payload != "" {
			appID := ids.ApplicationID(n.Payload)
			w.refreshRevision(ctx, appID)
			w.wake(appID)
		}
	}
}
