package scheduledjob

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/repocommon"
	"github.com/flowcatalyst/go-sdk/usecase"
)

// InstanceRepository is the read-side repo for msg_scheduled_job_instances
// and msg_scheduled_job_instance_logs. The cron poller in
// internal/platform/scheduler writes these tables directly through the
// pool (no use-case envelope — instances aren't an aggregate, they're
// the history projection of cron firings).
type InstanceRepository struct {
	pool *pgxpool.Pool
}

// NewInstanceRepository wires the repo against the supplied pool.
func NewInstanceRepository(pool *pgxpool.Pool) *InstanceRepository {
	return &InstanceRepository{pool: pool}
}

const instanceSelect = `SELECT id, scheduled_job_id, client_id, job_code, trigger_kind,
    scheduled_for, fired_at, delivered_at, completed_at, status, delivery_attempts,
    delivery_error, completion_status, completion_result, correlation_id, created_at
    FROM msg_scheduled_job_instances`

// List returns instances matching the supplied filters, newest first
// (created_at DESC, id DESC for stable ordering when timestamps tie).
func (r *InstanceRepository) List(ctx context.Context, f InstanceListFilters) ([]ScheduledJobInstance, error) {
	q, args := buildInstanceQuery(instanceSelect, f, true)
	rows, err := r.pool.Query(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("scheduled_job_instance list: %w", err)
	}
	defer rows.Close()
	var out []ScheduledJobInstance
	for rows.Next() {
		inst, err := scanInstance(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *inst)
	}
	return out, rows.Err()
}

// Count returns the total number of instances matching the filters,
// ignoring Limit and Offset (so the caller can render "12 of 1,328").
func (r *InstanceRepository) Count(ctx context.Context, f InstanceListFilters) (int64, error) {
	q, args := buildInstanceQuery(`SELECT COUNT(*) FROM msg_scheduled_job_instances`, f, false)
	var count int64
	if err := r.pool.QueryRow(ctx, q, args...).Scan(&count); err != nil {
		return 0, fmt.Errorf("scheduled_job_instance count: %w", err)
	}
	return count, nil
}

// FindByID loads a single instance. Returns (nil, nil) when not found.
func (r *InstanceRepository) FindByID(ctx context.Context, id string) (*ScheduledJobInstance, error) {
	row := r.pool.QueryRow(ctx, instanceSelect+` WHERE id = $1`, id)
	inst, err := scanInstance(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("scheduled_job_instance find_by_id: %w", err)
	}
	return inst, nil
}

// runningSinceMargin widens the lower created_at bound Running derives from a
// job's last_fired_at: a firing is inserted at or after its slot, and the
// margin covers a clock that is not quite the slot's.
const runningSinceMargin = 5 * time.Minute

// runningSQL selects, of the jobs in $1 (ids), $2 (tracks completion) and $3
// (lower created_at bound of the job's latest firing), those whose latest
// firing is not terminal. $4 (the earliest of the $3 bounds) and $5 (now) are
// known before the scan starts, so partitions outside them are never opened;
// j.since narrows each job's probe.
const runningSQL = `
	SELECT j.id
	  FROM unnest($1::text[], $2::bool[], $3::timestamptz[]) AS j(id, tracks, since)
	 CROSS JOIN LATERAL (
	       SELECT i.status, i.completed_at
	         FROM msg_scheduled_job_instances i
	        WHERE i.scheduled_job_id = j.id
	          AND i.created_at >= j.since
	          AND i.created_at >= $4
	          AND i.created_at <= $5
	        ORDER BY i.created_at DESC
	        LIMIT 1) latest
	 WHERE latest.status IN ('QUEUED', 'IN_FLIGHT')
	    OR (latest.status = 'DELIVERED' AND j.tracks AND latest.completed_at IS NULL)`

// Running reports which of the supplied jobs are running now: the ids whose
// LATEST firing has not reached a terminal state. QUEUED and IN_FLIGHT are
// never terminal; DELIVERED is terminal unless the job tracks completion, and
// then it is running until its completion arrives.
//
// Only the latest firing decides (owner ruling, 2026-12-09: "if the last one
// completed then it should show not running"). An earlier firing whose
// completion never arrived (the receiver restarted mid-run, the callback was
// lost) stays DELIVERED for good; counting any such firing left the "running"
// badge lit on a job whose every later run had completed.
//
// One query for the whole list, and one index probe per job: the newest row of
// (scheduled_job_id, created_at DESC), bounded below by the job's
// last_fired_at so the created_at-partitioned table prunes to the partitions
// that can hold it. (The old check ran once per job and, for a job that does
// not track completion, read every DELIVERED firing the job ever had.)
func (r *InstanceRepository) Running(ctx context.Context, jobs ...*ScheduledJob) (map[string]bool, error) {
	if len(jobs) == 0 {
		return map[string]bool{}, nil
	}
	ids := make([]string, len(jobs))
	tracks := make([]bool, len(jobs))
	since := make([]time.Time, len(jobs))
	var floor time.Time
	for i, j := range jobs {
		ids[i], tracks[i] = j.ID, j.TracksCompletion
		// A cron firing is created at or after its slot, and last_fired_at is
		// the newest slot; a manual firing is created after the job was.
		since[i] = j.CreatedAt
		if j.LastFiredAt != nil {
			since[i] = *j.LastFiredAt
		}
		since[i] = since[i].Add(-runningSinceMargin)
		if i == 0 || since[i].Before(floor) {
			floor = since[i]
		}
	}
	rows, err := r.pool.Query(ctx, runningSQL, ids, tracks, since, floor, time.Now().UTC().Add(runningSinceMargin))
	if err != nil {
		return nil, fmt.Errorf("scheduled_job_instance running: %w", err)
	}
	running, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, fmt.Errorf("scheduled_job_instance running: %w", err)
	}
	out := make(map[string]bool, len(running))
	for _, id := range running {
		out[id] = true
	}
	return out, nil
}

// WriteLog appends a log entry to an instance. id is generated by the
// caller (TSID); created_at defaults to NOW() if zero.
func (r *InstanceRepository) WriteLog(ctx context.Context, log *ScheduledJobInstanceLog) error {
	if log.CreatedAt.IsZero() {
		log.CreatedAt = time.Now().UTC()
	}
	_, err := r.pool.Exec(ctx, `
		INSERT INTO msg_scheduled_job_instance_logs
		    (id, instance_id, scheduled_job_id, client_id, level, message, metadata, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`,
		log.ID, log.InstanceID, log.ScheduledJobID, log.ClientID,
		log.Level, log.Message, log.Metadata, log.CreatedAt)
	if err != nil {
		return fmt.Errorf("scheduled_job_instance_log insert: %w", err)
	}
	return nil
}

// MarkComplete flips an instance to COMPLETED (or FAILED) and stamps the
// optional completion_status / completion_result fields. Idempotent —
// callers may invoke it multiple times if the consumer retries.
func (r *InstanceRepository) MarkComplete(ctx context.Context, instanceID string, status InstanceStatus, completionStatus *string, completionResult []byte) error {
	now := time.Now().UTC()
	_, err := r.pool.Exec(ctx, `
		UPDATE msg_scheduled_job_instances
		   SET status = $2,
		       completion_status = $3,
		       completion_result = $4,
		       completed_at = $5
		 WHERE id = $1`,
		instanceID, string(status), completionStatus, completionResult, now)
	if err != nil {
		return fmt.Errorf("scheduled_job_instance complete: %w", err)
	}
	return nil
}

// execer is the Exec surface shared by the pool and a pgx.Tx.
type execer interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

// Insert writes a fresh instance row. FireNow (MANUAL) starts an instance at
// QUEUED with delivery_attempts=0; the dispatcher loop then advances it. Cron
// firings go through [InstanceRepository.InsertCronTick] instead. Direct
// infrastructure write — instances are the firing-history projection, not an
// aggregate.
func (r *InstanceRepository) Insert(ctx context.Context, inst *ScheduledJobInstance) error {
	return insertInstance(ctx, r.pool, inst)
}

// InsertCronTick claims the (job, scheduled_for) tick and inserts its instance
// in one transaction. It returns inserted=false, writing nothing, when the tick
// was already claimed — by an earlier poll, or by another poller (split brain,
// failover overlap). This is the database guarantee that a tick fires at most
// once; the leader gate alone is not. inst.ScheduledFor must be set.
func (r *InstanceRepository) InsertCronTick(ctx context.Context, inst *ScheduledJobInstance) (inserted bool, err error) {
	if inst.ScheduledFor == nil {
		return false, errors.New("scheduled_job_instance insert_cron_tick: ScheduledFor is required")
	}
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return false, fmt.Errorf("scheduled_job_instance insert_cron_tick: begin: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	tag, err := tx.Exec(ctx, `
		INSERT INTO msg_scheduled_job_ticks (scheduled_job_id, scheduled_for, instance_id)
		VALUES ($1, $2, $3)
		ON CONFLICT (scheduled_job_id, scheduled_for) DO NOTHING`,
		inst.ScheduledJobID, *inst.ScheduledFor, inst.ID)
	if err != nil {
		return false, fmt.Errorf("scheduled_job_instance insert_cron_tick: claim: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return false, nil
	}
	if err := insertInstance(ctx, tx, inst); err != nil {
		return false, err
	}
	if err := tx.Commit(ctx); err != nil {
		return false, fmt.Errorf("scheduled_job_instance insert_cron_tick: commit: %w", err)
	}
	return true, nil
}

// PruneTicks deletes tick claims created before the cutoff. A tick can only be
// re-claimed while its slot is inside the poller's (last_fired_at, now] window,
// so old claims are dead weight.
func (r *InstanceRepository) PruneTicks(ctx context.Context, before time.Time) (int64, error) {
	tag, err := r.pool.Exec(ctx, `DELETE FROM msg_scheduled_job_ticks WHERE created_at < $1`, before)
	if err != nil {
		return 0, fmt.Errorf("scheduled_job_tick prune: %w", err)
	}
	return tag.RowsAffected(), nil
}

func insertInstance(ctx context.Context, db execer, inst *ScheduledJobInstance) error {
	if inst.CreatedAt.IsZero() {
		inst.CreatedAt = time.Now().UTC()
	}
	var completionResult []byte
	if len(inst.CompletionResult) > 0 {
		completionResult = []byte(inst.CompletionResult)
	}
	_, err := db.Exec(ctx, `
		INSERT INTO msg_scheduled_job_instances
		    (id, scheduled_job_id, client_id, job_code, trigger_kind, scheduled_for,
		     fired_at, delivered_at, completed_at, status, delivery_attempts,
		     delivery_error, completion_status, completion_result, correlation_id, created_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16)`,
		inst.ID, inst.ScheduledJobID, inst.ClientID, inst.JobCode, string(inst.TriggerKind),
		inst.ScheduledFor, inst.FiredAt, inst.DeliveredAt, inst.CompletedAt, string(inst.Status),
		inst.DeliveryAttempts, inst.DeliveryError, inst.CompletionStatus, completionResult,
		inst.CorrelationID, inst.CreatedAt)
	if err != nil {
		return fmt.Errorf("scheduled_job_instance insert: %w", err)
	}
	return nil
}

// AbandonedInstance identifies an instance [InstanceRepository.AbandonStuckInFlight] gave up on.
type AbandonedInstance struct {
	ID             string
	ScheduledJobID string
	ClientID       *string
}

// AbandonStuckInFlight recovers instances orphaned IN_FLIGHT (the process died
// between marking the instance and recording the outcome). Any instance that
// has been IN_FLIGHT since before olderThan is moved to DELIVERY_FAILED with
// reason in delivery_error. It is deliberately NOT returned to QUEUED: whether
// the receiver got the call is unknown, and re-sending would break the
// at-most-once-per-tick guarantee. in_flight_at is NULL on rows from before
// it existed; fired_at stands in.
func (r *InstanceRepository) AbandonStuckInFlight(ctx context.Context, olderThan time.Time, reason string) ([]AbandonedInstance, error) {
	rows, err := r.pool.Query(ctx, `
		UPDATE msg_scheduled_job_instances
		   SET status = 'DELIVERY_FAILED', delivery_error = $2
		 WHERE status = 'IN_FLIGHT'
		   AND COALESCE(in_flight_at, fired_at) < $1
		RETURNING id, scheduled_job_id, client_id`, olderThan, reason)
	if err != nil {
		return nil, fmt.Errorf("scheduled_job_instance abandon_stuck: %w", err)
	}
	defer rows.Close()
	var out []AbandonedInstance
	for rows.Next() {
		var a AbandonedInstance
		if err := rows.Scan(&a.ID, &a.ScheduledJobID, &a.ClientID); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// MarkInFlight flips a QUEUED instance to IN_FLIGHT and bumps
// delivery_attempts, just before the dispatcher POSTs.
func (r *InstanceRepository) MarkInFlight(ctx context.Context, instanceID string) error {
	_, err := r.pool.Exec(ctx, `
		UPDATE msg_scheduled_job_instances
		   SET status = 'IN_FLIGHT', delivery_attempts = delivery_attempts + 1,
		       in_flight_at = NOW()
		 WHERE id = $1`, instanceID)
	if err != nil {
		return fmt.Errorf("scheduled_job_instance mark_in_flight: %w", err)
	}
	return nil
}

// MarkDelivered flips an instance to DELIVERED and stamps delivered_at, on a
// 2xx ACK from the target. DELIVERED is terminal unless the job tracks
// completion (then the SDK calls MarkComplete later). Mirrors mark_delivered.
//
// Synchronous SDK runners (Laravel) run the handler AND post the completion
// callback before returning their 2xx, so MarkComplete routinely lands while
// the delivery request is still open. The status flip therefore guards on
// completed_at: a completion that raced ahead keeps its COMPLETED/FAILED
// status, and only delivered_at is stamped.
func (r *InstanceRepository) MarkDelivered(ctx context.Context, instanceID string) error {
	_, err := r.pool.Exec(ctx, `
		UPDATE msg_scheduled_job_instances
		   SET status = CASE WHEN completed_at IS NULL THEN 'DELIVERED' ELSE status END,
		       delivered_at = NOW()
		 WHERE id = $1`, instanceID)
	if err != nil {
		return fmt.Errorf("scheduled_job_instance mark_delivered: %w", err)
	}
	return nil
}

// MarkDeliveryFailed records a failed delivery attempt. When terminal (max
// attempts reached) the instance goes to DELIVERY_FAILED; otherwise it
// returns to QUEUED for the next dispatcher tick to retry. Mirrors
// mark_delivery_failed (status flips to DELIVERY_FAILED or QUEUED).
func (r *InstanceRepository) MarkDeliveryFailed(ctx context.Context, instanceID, errMsg string, terminal bool) error {
	status := "QUEUED"
	if terminal {
		status = "DELIVERY_FAILED"
	}
	_, err := r.pool.Exec(ctx, `
		UPDATE msg_scheduled_job_instances
		   SET status = $2, delivery_error = $3
		 WHERE id = $1`, instanceID, status, errMsg)
	if err != nil {
		return fmt.Errorf("scheduled_job_instance mark_delivery_failed: %w", err)
	}
	return nil
}

// DeferDelivery returns an IN_FLIGHT instance to QUEUED, not to be
// delivered before until, and gives back the attempt MarkInFlight counted:
// the target asked to be called later (429 + Retry-After), which is
// back-pressure, not a failed delivery.
func (r *InstanceRepository) DeferDelivery(ctx context.Context, instanceID string, until time.Time, reason string) error {
	_, err := r.pool.Exec(ctx, `
		UPDATE msg_scheduled_job_instances
		   SET status = 'QUEUED',
		       not_before = $2,
		       delivery_error = $3,
		       delivery_attempts = GREATEST(delivery_attempts - 1, 0)
		 WHERE id = $1`, instanceID, until, reason)
	if err != nil {
		return fmt.Errorf("scheduled_job_instance defer_delivery: %w", err)
	}
	return nil
}

// ListLogs returns up to `limit` log rows for the supplied instance,
// oldest first. A limit of <= 0 falls back to 500.
func (r *InstanceRepository) ListLogs(ctx context.Context, instanceID string, limit int64) ([]ScheduledJobInstanceLog, error) {
	if limit <= 0 {
		limit = 500
	}
	rows, err := r.pool.Query(ctx, `
		SELECT id, instance_id, scheduled_job_id, client_id, level, message, metadata, created_at
		FROM msg_scheduled_job_instance_logs
		WHERE instance_id = $1
		ORDER BY created_at ASC, id ASC
		LIMIT $2`, instanceID, limit)
	if err != nil {
		return nil, fmt.Errorf("scheduled_job_instance_log list: %w", err)
	}
	defer rows.Close()
	var out []ScheduledJobInstanceLog
	for rows.Next() {
		log, err := scanInstanceLog(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *log)
	}
	return out, rows.Err()
}

// buildInstanceQuery composes the WHERE clause + args from filters.
// withPagination controls whether ORDER BY / LIMIT / OFFSET are
// appended — Count callers pass false.
func buildInstanceQuery(base string, fl InstanceListFilters, withPagination bool) (string, []any) {
	var f repocommon.Filter
	f.EqPtr("scheduled_job_id", fl.ScheduledJobID)
	f.EqPtr("client_id", fl.ClientID)
	if fl.Status != nil {
		f.Eq("status", string(*fl.Status))
	}
	if fl.TriggerKind != nil {
		f.Eq("trigger_kind", string(*fl.TriggerKind))
	}
	if fl.From != nil {
		f.Clause("created_at >= $%d", *fl.From)
	}
	if fl.To != nil {
		f.Clause("created_at < $%d", *fl.To)
	}
	if fl.DeliverableAt != nil {
		f.Clause("(not_before IS NULL OR not_before <= $%d)", *fl.DeliverableAt)
	}
	q := base + f.Where()
	if withPagination {
		q += " ORDER BY created_at DESC, id DESC"
		if fl.Limit != nil {
			q += fmt.Sprintf(" LIMIT $%d", f.Arg(*fl.Limit))
		}
		if fl.Offset != nil {
			q += fmt.Sprintf(" OFFSET $%d", f.Arg(*fl.Offset))
		}
	}
	return q, f.Args()
}

// scanInstance reads a row into a ScheduledJobInstance. Works for both
// pgx.Rows and pgx.Row (both expose Scan).
type rowScanner interface {
	Scan(dest ...any) error
}

// scanInstance reads a row. A status or trigger_kind value that isn't one
// of the known constants (junk written before write-boundary validation
// existed, or a hand-edited row) is a loud read error — never
// round-tripped as-is and never coerced to a default, per the X-06 ruling.
// The row id is logged so the bad row can be found and fixed without a
// debugger. Both callers (List, FindByID) already propagate this error, so
// a bad row in List fails the whole list read too.
func scanInstance(rs rowScanner) (*ScheduledJobInstance, error) {
	var (
		inst             ScheduledJobInstance
		status, trigger  string
		completionResult []byte
	)
	if err := rs.Scan(
		&inst.ID, &inst.ScheduledJobID, &inst.ClientID, &inst.JobCode, &trigger,
		&inst.ScheduledFor, &inst.FiredAt, &inst.DeliveredAt, &inst.CompletedAt,
		&status, &inst.DeliveryAttempts, &inst.DeliveryError, &inst.CompletionStatus,
		&completionResult, &inst.CorrelationID, &inst.CreatedAt,
	); err != nil {
		return nil, err
	}
	parsedStatus, ok := ParseInstanceStatus(status)
	if !ok {
		slog.Error("scheduled job instance row has unrecognised status", "id", inst.ID, "status", status)
		return nil, usecase.Internal("CORRUPT_SCHEDULED_JOB_INSTANCE_STATUS",
			fmt.Sprintf("scheduled job instance %s has an unrecognised status", inst.ID), nil)
	}
	parsedTrigger, ok := ParseTriggerKind(trigger)
	if !ok {
		slog.Error("scheduled job instance row has unrecognised trigger kind", "id", inst.ID, "trigger_kind", trigger)
		return nil, usecase.Internal("CORRUPT_SCHEDULED_JOB_INSTANCE_TRIGGER",
			fmt.Sprintf("scheduled job instance %s has an unrecognised trigger kind", inst.ID), nil)
	}
	inst.Status = parsedStatus
	inst.TriggerKind = parsedTrigger
	if len(completionResult) > 0 {
		inst.CompletionResult = json.RawMessage(completionResult)
	}
	return &inst, nil
}

func scanInstanceLog(rs rowScanner) (*ScheduledJobInstanceLog, error) {
	var (
		log      ScheduledJobInstanceLog
		metadata []byte
	)
	if err := rs.Scan(
		&log.ID, &log.InstanceID, &log.ScheduledJobID, &log.ClientID,
		&log.Level, &log.Message, &metadata, &log.CreatedAt,
	); err != nil {
		return nil, err
	}
	if len(metadata) > 0 {
		log.Metadata = json.RawMessage(metadata)
	}
	return &log, nil
}
