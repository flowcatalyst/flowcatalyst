package stream

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Replay statuses as stored in msg_subscription_replays.status
// (internal/platform/subscription: ReplayStatus).
const (
	replayPending   = "PENDING"
	replayRunning   = "RUNNING"
	replayCompleted = "COMPLETED"
	replayCancelled = "CANCELLED"
	replayFailed    = "FAILED"
)

const (
	defaultReplayBatchSize    = 500
	defaultReplayPoll         = 3 * time.Second
	defaultReplaySettle       = 10 * time.Second
	defaultReplayRetryBase    = 5 * time.Second
	maxReplayRetryBackoff     = 5 * time.Minute
	maxReplayConsecutiveFails = 10
	// maxReplayStartWait is how long a replay may wait for older events to be
	// fanned out and projected before it gives up. Its subscription's
	// deliveries are held from the request on, so a stalled fan-out or
	// projector must not hold them without end.
	maxReplayStartWait = 10 * time.Minute
)

// ReplayWorker raises dispatch jobs for the events a subscription missed, for
// the replays operators request (internal/platform/subscription, operations
// RequestSubscriptionReplay). It replays one subscription's events from the
// requested start to the request's to_at: fan-out matched each of them once,
// against the subscriptions active at that moment, and live fan-out covers
// everything after to_at.
//
// An event that already has a job for the subscription, in any status, is
// skipped: redelivering a delivered event is the dispatch-job requeue, not a
// replay. The jobs are built by fan-out's own buildJobs (client, audience and
// platform-event rules included) and written by its insertJobsInTx.
//
// The replay row is the saved position: a batch commits its jobs, its counters
// and the position together, so a restart or a change of leader resumes after
// the last committed event and neither repeats nor misses one. While a replay
// is PENDING or RUNNING its subscription's deliveries are held (the
// scheduler's HoldCache), so replayed older events are delivered
// before newer ones.
//
// Leader-gated on the stream leader and one replay at a time: each Tick does
// one unit of work (a start, or one batch) on the oldest replay that can
// progress.
type ReplayWorker struct {
	Pool *pgxpool.Pool
	// IsLeader gates each tick; nil means always-leader (single instance).
	IsLeader func() bool
	Health   *Health
	// BatchSize is the events one batch reads (default 500).
	BatchSize int
	// PollInterval is the wait when there is nothing to do (default 3s).
	PollInterval time.Duration
	// Settle is how long after to_at a replay waits to start, so the
	// scheduler's replay-hold cache (scheduler.DefaultReplayHoldCacheTTL = 5s)
	// and in-flight ingest transactions have settled (default 10s).
	Settle time.Duration
	// RetryBase is the first wait after a failed batch; it doubles with each
	// consecutive failure, up to five minutes (default 5s).
	RetryBase time.Duration
	// Now is the clock; nil means time.Now.
	Now func() time.Time

	// retryAt is when a failed replay may be tried again. Owned by the Run
	// goroutine (or the test calling Tick).
	retryAt map[string]time.Time
	// afterBatch, when set, is called after each committed batch (tests).
	afterBatch func()
}

// NewReplayWorker wires the worker with its defaults.
func NewReplayWorker(pool *pgxpool.Pool) *ReplayWorker {
	return &ReplayWorker{Pool: pool}
}

func (w *ReplayWorker) now() time.Time {
	if w.Now != nil {
		return w.Now().UTC()
	}
	return time.Now().UTC()
}

func (w *ReplayWorker) batchSize() int {
	if w.BatchSize > 0 {
		return w.BatchSize
	}
	return defaultReplayBatchSize
}

func (w *ReplayWorker) poll() time.Duration {
	if w.PollInterval > 0 {
		return w.PollInterval
	}
	return defaultReplayPoll
}

func (w *ReplayWorker) settle() time.Duration {
	if w.Settle != 0 {
		return w.Settle
	}
	return defaultReplaySettle
}

func (w *ReplayWorker) retryBase() time.Duration {
	if w.RetryBase != 0 {
		return w.RetryBase
	}
	return defaultReplayRetryBase
}

func (w *ReplayWorker) leader() bool {
	return w.IsLeader == nil || w.IsLeader()
}

// Run ticks until ctx is cancelled: straight on again after a tick that made
// progress, after PollInterval when idle or failed. A failure never spins the
// loop: it returns without progress and backs off per replay.
func (w *ReplayWorker) Run(ctx context.Context) {
	if w.Health != nil {
		w.Health.SetRunning(true)
		defer w.Health.SetRunning(false)
	}
	for ctx.Err() == nil {
		progressed := false
		if w.leader() {
			var err error
			progressed, err = w.Tick(ctx)
			switch {
			case err != nil && ctx.Err() == nil:
				slog.Warn("subscription replay tick failed", "err", err)
				if w.Health != nil {
					w.Health.RecordError()
				}
			case progressed && w.Health != nil:
				w.Health.AddProcessed(1)
			}
		}
		if progressed {
			continue
		}
		select {
		case <-ctx.Done(): // shutdown
			slog.Info("subscription replay worker stopped")
			return
		case <-time.After(w.poll()): // idle poll
		}
	}
}

// Tick does one unit of work on the oldest live replay that can progress and
// reports whether it did: a replay started or finished, or a batch committed.
// A replay that cannot start yet (its to_at has not settled, or an older event
// is still unfanned or unprojected) stays PENDING and does not block a later
// one.
func (w *ReplayWorker) Tick(ctx context.Context) (bool, error) {
	rows, err := w.Pool.Query(ctx,
		`SELECT id, status FROM msg_subscription_replays
		  WHERE status IN ('PENDING', 'RUNNING')
		  ORDER BY created_at, id`)
	if err != nil {
		return false, fmt.Errorf("list live replays: %w", err)
	}
	type live struct{ id, status string }
	var lives []live
	for rows.Next() {
		var l live
		if err := rows.Scan(&l.id, &l.status); err != nil {
			rows.Close()
			return false, err
		}
		lives = append(lives, l)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return false, err
	}

	for _, l := range lives {
		if until, ok := w.retryAt[l.id]; ok && w.now().Before(until) {
			continue
		}
		var progressed bool
		var err error
		if l.status == replayPending {
			progressed, err = w.start(ctx, l.id)
		} else {
			progressed, err = w.batch(ctx, l.id)
		}
		if err != nil {
			w.recordFailure(ctx, l.id, err)
			return false, fmt.Errorf("replay %s: %w", l.id, err)
		}
		if progressed {
			delete(w.retryAt, l.id)
			return true, nil
		}
	}
	return false, nil
}

// replayRow is the part of a replay row the worker reads.
type replayRow struct {
	id             string
	subscriptionID string
	clientID       *string
	fromAt, toAt   time.Time
	status         string
	eventTypes     []string
	expiredBefore  *time.Time
	positionType   *string
	positionAt     *time.Time
	positionID     *string
}

const replayRowColumns = `id, subscription_id, client_id, from_at, to_at, status, event_types,
	expired_before, position_type, position_created_at, position_id`

func scanReplayRow(row pgx.Row) (*replayRow, error) {
	var r replayRow
	err := row.Scan(&r.id, &r.subscriptionID, &r.clientID, &r.fromAt, &r.toAt, &r.status, &r.eventTypes,
		&r.expiredBefore, &r.positionType, &r.positionAt, &r.positionID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return &r, err
}

// start moves a PENDING replay to RUNNING once its window has settled: to_at
// plus Settle has passed, and no event older than to_at is still unfanned or
// unprojected (an unfanned one would raise its job after the replay had
// looked, an unprojected one is not yet in the read table the replay reads).
// Until then it stays PENDING; false means that, or that the replay is no longer
// PENDING.
func (w *ReplayWorker) start(ctx context.Context, id string) (bool, error) {
	rep, err := scanReplayRow(w.Pool.QueryRow(ctx,
		`SELECT `+replayRowColumns+` FROM msg_subscription_replays WHERE id = $1`, id))
	if err != nil || rep == nil || rep.status != replayPending {
		return false, err
	}
	now := w.now()
	if now.Before(rep.toAt.Add(w.settle())) {
		return false, nil
	}
	var unfanned, unprojected *time.Time
	if err := w.Pool.QueryRow(ctx,
		`SELECT (SELECT min(created_at) FROM msg_events WHERE fanned_out_at IS NULL),
		        (SELECT min(created_at) FROM msg_events WHERE projected_at IS NULL)`).
		Scan(&unfanned, &unprojected); err != nil {
		return false, fmt.Errorf("start gate: %w", err)
	}
	if (unfanned != nil && unfanned.Before(rep.toAt)) || (unprojected != nil && unprojected.Before(rep.toAt)) {
		if now.After(rep.toAt.Add(maxReplayStartWait)) {
			return true, w.finish(ctx, id, replayFailed,
				"events older than the replay were still waiting to be fanned out or projected after 10 minutes; check the stream processor and request the replay again")
		}
		return false, nil
	}

	sub, err := loadMatchingSubscription(ctx, w.Pool, rep.subscriptionID)
	if err != nil {
		return false, fmt.Errorf("load subscription: %w", err)
	}
	if sub == nil {
		return true, w.finish(ctx, id, replayCancelled, "the subscription is disabled, or its connection is, or it is gone")
	}
	types, err := ResolveReplayEventTypes(ctx, w.Pool, sub.EventTypePatterns, sub.ClientID)
	if err != nil {
		return false, err
	}
	expiredBefore := ReplayExpiredBefore(now, sub.MaxAgeSeconds, rep.fromAt)
	skippedExpired := int64(0)
	if expiredBefore != nil {
		upper := *expiredBefore
		if upper.After(rep.toAt) {
			upper = rep.toAt
		}
		err := CountReplayEventsBounded(ctx, w.Pool.Begin, func(q ReplayQuerier) error {
			n, err := CountReplayEvents(ctx, q, types, sub.ClientID, rep.fromAt, upper, 0)
			skippedExpired = n
			return err
		})
		switch {
		case errors.Is(err, ErrReplayCountTimeout):
			skippedExpired = -1
		case err != nil:
			return false, err
		}
	}

	tx, err := w.Pool.Begin(ctx)
	if err != nil {
		return false, fmt.Errorf("begin: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	locked, err := scanReplayRow(tx.QueryRow(ctx,
		`SELECT `+replayRowColumns+` FROM msg_subscription_replays WHERE id = $1 FOR UPDATE`, id))
	if err != nil || locked == nil || locked.status != replayPending {
		return false, err
	}
	if _, err := tx.Exec(ctx,
		`UPDATE msg_subscription_replays
		    SET status = 'RUNNING', event_types = $2, expired_before = $3,
		        skipped_expired = $4, started_at = $5, updated_at = NOW()
		  WHERE id = $1`, id, types, expiredBefore, skippedExpired, now); err != nil {
		return false, fmt.Errorf("start: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return false, fmt.Errorf("commit start: %w", err)
	}
	return true, nil
}

// finish ends a live replay with the status and the reason, when there is one.
func (w *ReplayWorker) finish(ctx context.Context, id, status, reason string) error {
	_, err := w.Pool.Exec(ctx,
		`UPDATE msg_subscription_replays
		    SET status = $2, last_error = NULLIF($3, ''), finished_at = $4, updated_at = NOW()
		  WHERE id = $1 AND status IN ('PENDING', 'RUNNING')`, id, status, reason, w.now())
	return err
}

// batch raises the jobs for the next BatchSize events of a RUNNING replay in
// one READ COMMITTED transaction, with the counters and position. False means
// the replay is no longer RUNNING (cancelled since the tick listed it).
func (w *ReplayWorker) batch(ctx context.Context, id string) (bool, error) {
	tx, err := w.Pool.Begin(ctx)
	if err != nil {
		return false, fmt.Errorf("begin: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	rep, err := scanReplayRow(tx.QueryRow(ctx,
		`SELECT `+replayRowColumns+` FROM msg_subscription_replays WHERE id = $1 FOR UPDATE`, id))
	if err != nil || rep == nil || rep.status != replayRunning {
		return false, err
	}

	sub, err := loadMatchingSubscription(ctx, tx, rep.subscriptionID)
	if err != nil {
		return false, fmt.Errorf("load subscription: %w", err)
	}
	if sub == nil {
		if _, err := tx.Exec(ctx,
			`UPDATE msg_subscription_replays
			    SET status = 'CANCELLED', last_error = 'the subscription is disabled, or its connection is, or it is gone',
			        finished_at = $2, updated_at = NOW()
			  WHERE id = $1`, id, w.now()); err != nil {
			return false, err
		}
		return true, tx.Commit(ctx)
	}

	lower := rep.fromAt
	if rep.expiredBefore != nil && rep.expiredBefore.After(lower) {
		lower = *rep.expiredBefore
	}
	size := w.batchSize()

	// Find the next events: the current type after the position, then each
	// following type, until one yields events or the types run out.
	typeIdx := 0
	var afterAt *time.Time
	var afterID *string
	if rep.positionType != nil {
		typeIdx = slices.Index(rep.eventTypes, *rep.positionType)
		if typeIdx < 0 {
			return false, fmt.Errorf("position type %q is not among the replay's event types", *rep.positionType)
		}
		afterAt, afterID = rep.positionAt, rep.positionID
	}
	var events []claimedEvent
	for ; typeIdx < len(rep.eventTypes); typeIdx++ {
		events, err = readReplayEvents(ctx, tx, rep.eventTypes[typeIdx], lower, rep.toAt, sub.ClientID, afterAt, afterID, size)
		if err != nil {
			return false, fmt.Errorf("read events: %w", err)
		}
		if len(events) > 0 {
			break
		}
		afterAt, afterID = nil, nil
	}

	var jobsCreated, skippedExisting, skippedExpired int64
	if len(events) > 0 {
		eventIDs := make([]string, len(events))
		for i, e := range events {
			eventIDs[i] = e.ID
		}
		existing, err := existingJobEvents(ctx, tx, sub.ID, events[0].CreatedAt, events[len(events)-1].CreatedAt, eventIDs)
		if err != nil {
			return false, fmt.Errorf("existing jobs: %w", err)
		}
		now := w.now()
		var fresh []newJob
		for _, j := range buildJobs(events, []cachedSubscription{*sub}) {
			switch {
			case existing[j.EventID]:
				skippedExisting++
			case j.ExpiresAt != nil && !j.ExpiresAt.After(now):
				skippedExpired++
			default:
				fresh = append(fresh, j)
			}
		}
		if len(fresh) > 0 {
			if err := insertJobsInTx(ctx, tx, fresh); err != nil {
				return false, fmt.Errorf("insert jobs: %w", err)
			}
		}
		jobsCreated = int64(len(fresh))
	}

	// The next position: after the last event read, or at the start of the next
	// type when this one is exhausted (it returned fewer than a full batch).
	status := replayRunning
	var posType *string
	var posAt *time.Time
	var posID *string
	var finishedAt *time.Time
	switch {
	case len(events) == size:
		last := events[len(events)-1]
		typ := rep.eventTypes[typeIdx]
		posType, posAt, posID = &typ, &last.CreatedAt, &last.ID
	case typeIdx+1 < len(rep.eventTypes):
		typ := rep.eventTypes[typeIdx+1]
		posType = &typ
	default:
		status = replayCompleted
		t := w.now()
		finishedAt = &t
		if typeIdx < len(rep.eventTypes) {
			typ := rep.eventTypes[typeIdx]
			posType = &typ
		}
	}
	if _, err := tx.Exec(ctx,
		`UPDATE msg_subscription_replays
		    SET status = $2, position_type = $3, position_created_at = $4, position_id = $5,
		        events_read = events_read + $6, jobs_created = jobs_created + $7,
		        skipped_existing = skipped_existing + $8,
		        skipped_expired = CASE WHEN skipped_expired < 0 THEN skipped_expired
		                               ELSE skipped_expired + $9 END,
		        failures = 0, last_error = NULL, finished_at = $10, updated_at = NOW()
		  WHERE id = $1`,
		id, status, posType, posAt, posID, int64(len(events)), jobsCreated, skippedExisting,
		skippedExpired, finishedAt); err != nil {
		return false, fmt.Errorf("update replay: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return false, fmt.Errorf("commit: %w", err)
	}
	if w.afterBatch != nil {
		w.afterBatch()
	}
	return true, nil
}

// readReplayEvents is the next size events of one type created in
// [lower, upper) (those of clientID when it is not nil), in (created_at, id)
// order after the position, with the columns fan-out reads from msg_events.
// The ids come from msg_events_read, whose (type, created_at) index answers it
// with an equality on type; the join to msg_events is on its (id, created_at)
// key.
func readReplayEvents(
	ctx context.Context, tx pgx.Tx, typ string, lower, upper time.Time, clientID *string,
	afterAt *time.Time, afterID *string, size int,
) ([]claimedEvent, error) {
	from := lower
	if afterAt != nil && afterAt.After(from) {
		from = *afterAt
	}
	rows, err := tx.Query(ctx,
		`WITH ids AS (
		    SELECT r.id, r.created_at FROM msg_events_read r
		     WHERE r.type = $1 AND r.created_at >= $2 AND r.created_at < $3
		       AND ($4::text IS NULL OR r.client_id = $4::text)
		       AND ($5::timestamptz IS NULL OR (r.created_at, r.id) > ($5::timestamptz, $6::text))
		     ORDER BY r.created_at, r.id
		     LIMIT $7
		 )
		 SELECT e.id, e.type, e.source, e.subject,
		        CASE WHEN e.payload_id IS NULL THEN e.data END,
		        e.correlation_id, e.message_group, e.client_id, e.created_at,
		        e.context_data, e.payload_id, e.audience_application_code
		   FROM ids
		   JOIN msg_events e ON e.id = ids.id AND e.created_at = ids.created_at
		  ORDER BY e.created_at, e.id`,
		typ, from, upper, clientID, afterAt, afterID, size)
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

// existingJobEvents is the subset of eventIDs in [lo, hi] (a fan-out job
// carries its event's created_at) that already have a job for the subscription,
// in any status. Filtering by event_id = ANY($4) alongside the partition-pruning
// created_at BETWEEN $2 AND $3 avoids scanning unrelated jobs of the same
// subscription (e.g. from higher-volume event types) across a wide batch window.
//
// The write table's jobs the projector has not yet copied come first, then the
// read table. The order matters: the projector upserts the read row and stamps
// projected_at in one transaction, so a job is in the read table from its first
// projection on; one this reads as unprojected is covered by the first query,
// and one it does not see as unprojected has been projected, so the second
// query sees it. Reading the read table first would miss a job projected
// between the two.
func existingJobEvents(ctx context.Context, tx pgx.Tx, subscriptionID string, lo, hi time.Time, eventIDs []string) (map[string]bool, error) {
	out := map[string]bool{}
	for _, sql := range []string{
		`SELECT event_id FROM msg_dispatch_jobs
		  WHERE subscription_id = $1 AND created_at BETWEEN $2 AND $3
		    AND event_id = ANY($4)
		    AND (` + jobDirtySQL + `)`,
		`SELECT event_id FROM msg_dispatch_jobs_read
		  WHERE subscription_id = $1 AND created_at BETWEEN $2 AND $3
		    AND event_id = ANY($4)`,
	} {
		rows, err := tx.Query(ctx, sql, subscriptionID, lo, hi, eventIDs)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var eventID *string
			if err := rows.Scan(&eventID); err != nil {
				rows.Close()
				return nil, err
			}
			if eventID != nil {
				out[*eventID] = true
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// recordFailure counts a failed unit of work against the replay and schedules
// the retry with a doubling backoff; the tenth consecutive failure ends the
// replay FAILED, which releases the subscription's hold. A cancelled context is
// a shutdown, not a failure.
func (w *ReplayWorker) recordFailure(ctx context.Context, id string, cause error) {
	if ctx.Err() != nil {
		return
	}
	var failures int
	err := w.Pool.QueryRow(ctx,
		`UPDATE msg_subscription_replays
		    SET failures = failures + 1, last_error = $2, updated_at = NOW(),
		        status = CASE WHEN failures + 1 >= $3 THEN 'FAILED' ELSE status END,
		        finished_at = CASE WHEN failures + 1 >= $3 THEN NOW() ELSE finished_at END
		  WHERE id = $1 AND status IN ('PENDING', 'RUNNING')
		RETURNING failures`, id, cause.Error(), maxReplayConsecutiveFails).Scan(&failures)
	if err != nil {
		if !errors.Is(err, pgx.ErrNoRows) {
			slog.Warn("subscription replay: recording a failure failed", "replay", id, "err", err)
		}
		return
	}
	if failures >= maxReplayConsecutiveFails {
		slog.Error("subscription replay failed", "replay", id, "err", cause)
		delete(w.retryAt, id)
		return
	}
	backoff := w.retryBase() << min(failures-1, 16)
	if backoff <= 0 || backoff > maxReplayRetryBackoff {
		backoff = maxReplayRetryBackoff
	}
	if w.retryAt == nil {
		w.retryAt = map[string]time.Time{}
	}
	w.retryAt[id] = w.now().Add(backoff)
}
