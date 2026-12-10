package stream

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/flowcatalyst/flowcatalyst-go/internal/common"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/dispatchjob"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/platformevents"
	"github.com/flowcatalyst/flowcatalyst-go/internal/tsid"
)

// FanOut matches each new event against the active subscriptions and
// inserts a dispatch job per match.
//
// Subscription set is loaded with a small projection query and cached
// locally; the cache TTL controls how stale subscription edits can be
// before fanout picks them up. Cache stays in this package to keep this
// loop independent of the platform layer.
//
// At-least-once semantics: dispatch-job inserts and `fanned_out_at`
// stamps land in one transaction. FOR UPDATE SKIP LOCKED on the claim
// makes it safe to run multiple stream nodes against the same DB.
type FanOut struct {
	pool            *pgxpool.Pool
	subscriptionTTL time.Duration

	cacheMu       sync.Mutex
	subs          []cachedSubscription
	lastCacheLoad time.Time
}

// FanOutConfig tunes the subscription cache.
type FanOutConfig struct {
	// SubscriptionTTL controls how long the cached subscription set is
	// reused before being refetched. Default 5s.
	SubscriptionTTL time.Duration
}

// DefaultFanOutConfig returns the standard defaults.
func DefaultFanOutConfig() FanOutConfig {
	return FanOutConfig{SubscriptionTTL: 5 * time.Second}
}

// NewFanOut wires the fan-out processor.
func NewFanOut(pool *pgxpool.Pool) *FanOut {
	return NewFanOutWithConfig(pool, DefaultFanOutConfig())
}

// NewFanOutWithConfig wires the fan-out processor with an explicit config.
func NewFanOutWithConfig(pool *pgxpool.Pool, cfg FanOutConfig) *FanOut {
	if cfg.SubscriptionTTL <= 0 {
		cfg.SubscriptionTTL = 5 * time.Second
	}
	return &FanOut{pool: pool, subscriptionTTL: cfg.SubscriptionTTL}
}

// Projector returns the configured Projector ready to Run.
func (f *FanOut) Projector(cfg ProjectorConfig) *Projector {
	return &Projector{
		Name: "event_fan_out",
		Pool: f.pool,
		Cfg:  cfg,
		Step: f.step,
	}
}

func (f *FanOut) step(ctx context.Context, batchSize int) (int, error) {
	subs, err := f.subscriptions(ctx)
	if err != nil {
		return 0, fmt.Errorf("load subscriptions: %w", err)
	}

	// Fast path: no active subscriptions. Stamp events as fanned-out
	// without opening a long transaction.
	if len(subs) == 0 {
		tag, err := f.pool.Exec(ctx,
			`WITH batch AS (
			    SELECT id, created_at
			      FROM msg_events
			     WHERE fanned_out_at IS NULL
			     ORDER BY created_at
			     LIMIT $1
			 )
			 UPDATE msg_events e
			    SET fanned_out_at = NOW()
			   FROM batch b
			  WHERE e.id = b.id AND e.created_at = b.created_at`, batchSize)
		if err != nil {
			return 0, fmt.Errorf("stamp no-subs: %w", err)
		}
		return int(tag.RowsAffected()), nil
	}

	tx, err := f.pool.Begin(ctx)
	if err != nil {
		return 0, fmt.Errorf("begin: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	claimed, err := claimUnfannedEvents(ctx, tx, batchSize)
	if err != nil {
		return 0, fmt.Errorf("claim: %w", err)
	}
	if len(claimed) == 0 {
		return 0, nil
	}

	jobs := buildJobs(claimed, subs)
	if len(jobs) > 0 {
		if err := insertJobsInTx(ctx, tx, jobs); err != nil {
			return 0, fmt.Errorf("insert jobs: %w", err)
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return 0, fmt.Errorf("commit: %w", err)
	}
	return len(claimed), nil
}

// ── Event claim ──────────────────────────────────────────────────────────

// claimedEvent carries just the columns fanout needs from msg_events.
type claimedEvent struct {
	ID        string
	EventType string
	Source    string
	Subject   *string
	// Data is the event's own data column, for an event of the legacy shape;
	// nil for one with a PayloadID, whose data is not selected.
	Data json.RawMessage
	// PayloadID is the event's msg_payloads row (docs/payload-offload-design.md,
	// section 3.1); every job it raises points at the same row.
	PayloadID     *string
	CorrelationID *string
	MessageGroup  *string
	ClientID      *string
	CreatedAt     time.Time
	// ContextData is the event's key/value tags (msg_events.context_data,
	// a JSON array of {key,value}) — copied verbatim onto each raised job's
	// metadata, which has the same shape, so a job shows the same
	// "additional data" its event does (2026-09-22). nil when the event
	// has none.
	ContextData json.RawMessage
	// Audience is the code of the one application the event is addressed to
	// (msg_events.audience_application_code; docs/client-lifecycle-spec.md
	// section 4.3); nil for an event every matching subscription receives.
	Audience *string
}

// claimUnfannedEvents stamps `fanned_out_at` and returns the claimed
// rows in one shot via a single CTE.
func claimUnfannedEvents(ctx context.Context, tx pgx.Tx, batchSize int) ([]claimedEvent, error) {
	rows, err := tx.Query(ctx,
		`WITH batch AS (
		    SELECT id, created_at
		      FROM msg_events
		     WHERE fanned_out_at IS NULL
		     ORDER BY created_at
		     LIMIT $1
		     FOR UPDATE SKIP LOCKED
		 )
		 UPDATE msg_events e
		    SET fanned_out_at = NOW()
		   FROM batch b
		  WHERE e.id = b.id AND e.created_at = b.created_at
		 RETURNING e.id, e.type, e.source, e.subject,
		           CASE WHEN e.payload_id IS NULL THEN e.data END,
		           e.correlation_id, e.message_group, e.client_id, e.created_at,
		           e.context_data, e.payload_id, e.audience_application_code`,
		batchSize)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []claimedEvent
	for rows.Next() {
		var e claimedEvent
		var data, contextData []byte
		if err := rows.Scan(&e.ID, &e.EventType, &e.Source, &e.Subject, &data,
			&e.CorrelationID, &e.MessageGroup, &e.ClientID, &e.CreatedAt,
			&contextData, &e.PayloadID, &e.Audience); err != nil {
			return nil, err
		}
		if len(data) > 0 {
			e.Data = data
		}
		if len(contextData) > 0 {
			e.ContextData = contextData
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// ── Subscription cache ───────────────────────────────────────────────────

// cachedSubscription is the minimal field set fanout needs. Loaded by
// `loadMatchingSubscriptions` and refreshed every SubscriptionTTL.
type cachedSubscription struct {
	ID               string
	ClientID         *string
	Target           string
	Mode             common.DispatchMode
	DataOnly         bool
	DispatchPoolID   *string
	ServiceAccountID *string
	MaxRetries       int32
	TimeoutSeconds   int32
	Sequence         int32
	// Queue is the subscription's raw stored dispatch priority — copied
	// verbatim onto a raised job's own queue column (R2). nil when the
	// subscription has none set.
	Queue             *string
	EventTypePatterns []string
	// DelaySeconds and MaxAgeSeconds are the subscription's delivery delay and
	// age limit; fan-out makes them absolute against the event's created_at
	// (the job's not_before / expires_at). Zero or less = none.
	DelaySeconds  int32
	MaxAgeSeconds int32
	// ApplicationCode is the application that owns the subscription (set by
	// the subscription sync only); nil for one made in the console.
	ApplicationCode *string
}

func (s *cachedSubscription) matchesEventType(code string) bool {
	for _, p := range s.EventTypePatterns {
		if patternMatches(p, code) {
			return true
		}
	}
	return false
}

// matchesAudience: an event addressed to one application reaches only that
// application's own subscriptions; an event without an audience, every one.
// Only the subscription sync sets a subscription's application code, and it
// requires the caller to reach that application, so no other application can
// make a subscription that receives an addressed event.
func (s *cachedSubscription) matchesAudience(audience *string) bool {
	if audience == nil {
		return true
	}
	return s.ApplicationCode != nil && *s.ApplicationCode == *audience
}

func (s *cachedSubscription) matchesClient(eventClient *string) bool {
	if s.ClientID == nil {
		return true
	}
	if eventClient == nil {
		return false
	}
	return *s.ClientID == *eventClient
}

// patternMatches is the `:`-separated wildcard match. Segment
// count must agree; `*` matches a single segment.
func patternMatches(pattern, code string) bool {
	return common.MatchEventTypePattern(pattern, code)
}

// subscriptions returns the current cache, refreshing if stale.
func (f *FanOut) subscriptions(ctx context.Context) ([]cachedSubscription, error) {
	f.cacheMu.Lock()
	defer f.cacheMu.Unlock()
	if time.Since(f.lastCacheLoad) < f.subscriptionTTL {
		return f.subs, nil
	}
	subs, err := loadMatchingSubscriptions(ctx, f.pool)
	if err != nil {
		// Keep the stale cache rather than failing the cycle.
		if !f.lastCacheLoad.IsZero() {
			return f.subs, nil
		}
		return nil, err
	}
	f.subs = subs
	f.lastCacheLoad = time.Now()
	return f.subs, nil
}

func loadMatchingSubscriptions(ctx context.Context, pool *pgxpool.Pool) ([]cachedSubscription, error) {
	return queryMatchingSubscriptions(ctx, pool, "")
}

// loadMatchingSubscription is the subscription with this id when it makes
// jobs (queryMatchingSubscriptions), or nil when there is none or it makes
// none. It reads on q so a caller holding a transaction reads on it.
func loadMatchingSubscription(ctx context.Context, q subscriptionQuerier, id string) (*cachedSubscription, error) {
	subs, err := queryMatchingSubscriptions(ctx, q, id)
	if err != nil || len(subs) == 0 {
		return nil, err
	}
	return &subs[0], nil
}

// subscriptionQuerier is what the subscription loaders read through: a pool or
// a transaction.
type subscriptionQuerier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

// queryMatchingSubscriptions loads the subscriptions whose events make jobs, or
// only the one with this id when onlyID is not empty (owner's ruling
// 2026-12-10): ACTIVE, or PAUSED (its jobs are made, and the scheduler's
// HoldCache holds them), on no connection or one that is not DISABLED. A
// DISABLED subscription, or one on a DISABLED connection, makes none. The rule
// is streamdispatch.loadMatchingSubscriptions's.
func queryMatchingSubscriptions(ctx context.Context, q subscriptionQuerier, onlyID string) ([]cachedSubscription, error) {
	rows, err := q.Query(ctx,
		`SELECT s.id, s.client_id, s.application_code, s.target, s.mode, s.data_only,
		        s.dispatch_pool_id, s.service_account_id, s.max_retries,
		        s.timeout_seconds, s.sequence, s.queue,
		        s.delay_seconds, s.max_age_seconds, e.event_type_code
		   FROM msg_subscriptions s
		   LEFT JOIN msg_subscription_event_types e ON e.subscription_id = s.id
		   LEFT JOIN msg_connections c ON c.id = s.connection_id
		  WHERE s.status IN ('ACTIVE', 'PAUSED')
		    AND (c.status IS NULL OR c.status <> 'DISABLED')
		    AND ($1::text = '' OR s.id = $1::text)
		  ORDER BY s.id`, onlyID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	byID := map[string]*cachedSubscription{}
	var order []string
	for rows.Next() {
		var (
			id, target, mode                                       string
			clientID, appCode, dispatchPoolID, saID, queue, etCode *string
			dataOnly                                               bool
			maxRetries, timeoutSeconds, sequence                   int32
			delaySeconds, maxAgeSeconds                            int32
		)
		if err := rows.Scan(&id, &clientID, &appCode, &target, &mode, &dataOnly,
			&dispatchPoolID, &saID, &maxRetries, &timeoutSeconds,
			&sequence, &queue, &delaySeconds, &maxAgeSeconds, &etCode); err != nil {
			return nil, err
		}
		entry, ok := byID[id]
		if !ok {
			entry = &cachedSubscription{
				ID:               id,
				ClientID:         clientID,
				ApplicationCode:  appCode,
				Target:           target,
				Mode:             common.ParseDispatchMode(mode),
				DataOnly:         dataOnly,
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
	out := make([]cachedSubscription, 0, len(order))
	for _, id := range order {
		out = append(out, *byID[id])
	}
	return out, nil
}

// ── Dispatch job assembly + insert ───────────────────────────────────────

// newJob is the subset of msg_dispatch_jobs columns fanout sets (other columns
// take the table default: kind='EVENT', retry_strategy='exponential', etc.). The
// type is the dispatch-job lifecycle's: the lifecycle owns the INSERT.
type newJob = dispatchjob.FanOutJob

func buildJobs(events []claimedEvent, subs []cachedSubscription) []newJob {
	var jobs []newJob
	for _, e := range events {
		for i := range subs {
			s := &subs[i]
			if !s.matchesEventType(e.EventType) {
				continue
			}
			if !s.matchesClient(e.ClientID) {
				continue
			}
			if !s.matchesAudience(e.Audience) {
				continue
			}
			// The platform's own events reach an application's subscription
			// only addressed to it (docs/client-lifecycle-spec.md section 4.5).
			if !platformevents.ApplicationMayReceive(s.ApplicationCode, e.EventType, e.Audience) {
				continue
			}
			// The payload by the event row's own shape (section 3.1): an
			// event with a payload_id raises jobs pointing at its payload row
			// and holding no payload of their own; a legacy one copies its
			// data, and "null" when it has none, as it always has.
			payload := "null"
			if len(e.Data) > 0 {
				payload = string(e.Data)
			}
			if e.PayloadID != nil {
				payload = ""
			}
			jobs = append(jobs, newJob{
				// 13-char untyped TSID — `msg_dispatch_jobs.id` is
				// VARCHAR(13). Using a typed prefix (`djb_...`) overflows
				// the column.
				ID:             tsid.GenerateUntyped(),
				Code:           e.EventType,
				Source:         e.Source,
				Subject:        e.Subject,
				EventID:        e.ID,
				CorrelationID:  e.CorrelationID,
				TargetURL:      s.Target,
				Payload:        payload,
				PayloadID:      e.PayloadID,
				DataOnly:       s.DataOnly,
				ServiceAcctID:  s.ServiceAccountID,
				ClientID:       e.ClientID,
				SubscriptionID: s.ID,
				Mode:           dispatchModeStr(s.Mode),
				DispatchPoolID: s.DispatchPoolID,
				// The subscription's view of the event's group: ordering, and
				// a BLOCK_ON_ERROR hold, are per subscriber (see
				// dispatchjob.SubscriptionMessageGroup).
				MessageGroup:   dispatchjob.SubscriptionMessageGroup(s.ID, e.MessageGroup),
				Sequence:       s.Sequence,
				TimeoutSeconds: s.TimeoutSeconds,
				MaxRetries:     s.MaxRetries,
				IdempotencyKey: fmt.Sprintf("%s:%s", e.ID, s.ID),
				CreatedAt:      e.CreatedAt,
				Queue:          s.Queue,
				// No descriptor: the console names a fanned-out job by its
				// subscription when it shows it (dispatchjobdescriptor.Labeler),
				// so the name is not repeated on every job row.
				Descriptor: nil,
				Metadata:   e.ContextData,
				NotBefore:  offsetFrom(e.CreatedAt, s.DelaySeconds),
				ExpiresAt:  offsetFrom(e.CreatedAt, s.MaxAgeSeconds),
			})
		}
	}
	return jobs
}

// offsetFrom is t plus seconds, or nil when seconds is zero or less (the
// subscription sets no delay / no age limit).
func offsetFrom(t time.Time, seconds int32) *time.Time {
	if seconds <= 0 {
		return nil
	}
	at := t.Add(time.Duration(seconds) * time.Second)
	return &at
}

// dispatchModeStr renders the subscription's mode for the job row. Each mode
// is spelled out: a default arm that swallowed IMMEDIATE along with anything
// unrecognised would silently rewrite an explicit choice the day the default
// changed.
func dispatchModeStr(m common.DispatchMode) string {
	switch m {
	case common.DispatchImmediate:
		return "IMMEDIATE"
	case common.DispatchBlockOnError:
		return "BLOCK_ON_ERROR"
	case common.DispatchNextOnError:
		return "NEXT_ON_ERROR"
	default:
		return string(common.DefaultDispatchMode)
	}
}

// insertJobsInTx writes the fanout-produced jobs, as PENDING through the
// dispatch-job lifecycle, in the same transaction that stamped fanned_out_at.
func insertJobsInTx(ctx context.Context, tx pgx.Tx, jobs []newJob) error {
	_, err := dispatchjob.NewLifecycle(tx).CreateFanOut(ctx, jobs)
	return err
}
