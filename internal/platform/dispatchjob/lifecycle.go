package dispatchjob

// lifecycle.go is the ONE owner of msg_dispatch_jobs.status.
//
// Every production INSERT into the table and every write of its status
// column lives in this file (and is policed by lifecycle_enforce_test.go).
// Fan-out, API ingest, the delivery callback, the scheduler, stale recovery,
// the reaper, the settled hook and the operator actions all call it.
//
// Inside it exactly two private primitives decide whether a job is PENDING:
//
//   - enterPending: the single place a job becomes (or is refreshed as)
//     PENDING — create, retry, deferral, hold, settled-return, reaper sweep,
//     stale recovery, operator requeue.
//   - leavePending: the single place a job stops being PENDING — the
//     scheduler's mark-QUEUED, the callback's claim-for-delivery, and the
//     callback's terminal outcomes (which may find the job still PENDING).
//
// Both are thin faces of one statement builder (transition): ONE UPDATE per
// call, ALWAYS naming the statuses it may move FROM in its WHERE, ALWAYS
// stamping updated_at, ALWAYS RETURNING the columns the caller needs. Transitions that don't touch PENDING on either side (the
// PROCESSING lease takeover, operator cancel/complete from FAILED) go through
// the same builder directly (passThrough) so the status column still has one
// owner.
//
// A transition that matches no row is not an error. It is counted
// (fc_dispatch_job_transition_refused_total{transition}) and logged at debug
// with the status the job was found in, so a late callback finding a settled
// job is visible rather than silent.
//
// Every statement touches msg_dispatch_jobs ONLY. (A queue table that mirrored the
// PENDING jobs was tried — migrations 066/067 — and retired by 068: a small table
// that swings between empty and very full is the planner's worst case, and every
// statement that joined to it was planned as a scan when its statistics said it
// was empty.) The scheduler claims PENDING jobs with a plain read and keeps its own
// claimed jobs out of the next claim with an in-memory set.
//
// The lifecycle accepts whatever executor the caller owns: the platform pool,
// the scheduler's own pool, or a transaction (fan-out and the operator use
// cases run inside one with other writes). It adds and removes no transaction.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/flowcatalyst/flowcatalyst-go/internal/common"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/payloadstore"
)

// Executor is what the lifecycle runs its statements on: satisfied by
// *pgxpool.Pool and by pgx.Tx.
type Executor interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	SendBatch(ctx context.Context, b *pgx.Batch) pgx.BatchResults
}

// Lifecycle is the sole writer of msg_dispatch_jobs. Cheap to construct; bind
// it to another executor (typically a transaction) with In.
type Lifecycle struct {
	ex Executor
	// companion, when set (Alongside), is sent with every transition in one
	// round trip. Nil for a lifecycle from NewLifecycle or In.
	companion *companion
}

// companion is a statement of another table sent in the same round trip as a
// transition (see Alongside). what names it in logs, e.g. "delivery attempt".
type companion struct {
	sql  string
	args []any
	what string
}

// NewLifecycle binds a lifecycle to an executor (pool or transaction).
func NewLifecycle(ex Executor) *Lifecycle { return &Lifecycle{ex: ex} }

// In returns the same lifecycle bound to another executor — the way a caller
// that already holds a transaction passes it in.
func (l *Lifecycle) In(ex Executor) *Lifecycle { return &Lifecycle{ex: ex} }

// Alongside returns a copy of the lifecycle that sends the statement sql (with
// args) in the same round trip as its transition: the two go as one batch,
// which the server runs as one implicit transaction. what names the statement
// in logs (e.g. "delivery attempt"). The statement must not write
// msg_dispatch_jobs.
//
// The companion is sent with EVERY transition run through the returned
// lifecycle, so use the returned value for exactly one transition. (Creation
// and the payload edits do not carry it.) Use it only on a pool-bound
// lifecycle, never one bound to a caller's transaction: a rejected companion
// would abort that transaction.
//
// When the server rejects the batch, nothing of it was committed, and the two
// are written separately, as they were before the batch: the companion
// best-effort (a failure is logged, never returned), then the transition,
// whose result is returned (see runWithCompanion).
func (l *Lifecycle) Alongside(what, sql string, args ...any) *Lifecycle {
	return &Lifecycle{ex: l.ex, companion: &companion{sql: sql, args: args, what: what}}
}

// JobRow is what every transition RETURNs: the columns a caller needs to
// identify and order the job. Status is the status the row now has.
type JobRow struct {
	ID             string
	CreatedAt      time.Time
	MessageGroup   *string
	Sequence       int32
	ScheduledFor   *time.Time
	SubscriptionID *string
	DispatchPoolID *string
	ClientID       *string
	Mode           string
	Queue          *string
	UpdatedAt      time.Time
	Status         string
}

const returningID = ` RETURNING j.id`

// jobRowCols are the columns of a JobRow, unqualified.
const jobRowCols = `id, created_at, message_group, sequence, scheduled_for,
	subscription_id, dispatch_pool_id, client_id, mode, queue, updated_at, status`

// insertReturningCols is returningCols for an INSERT, which has no alias.
const insertReturningCols = ` RETURNING ` + jobRowCols

func scanJobRow(row pgx.CollectableRow) (JobRow, error) {
	var r JobRow
	err := row.Scan(&r.ID, &r.CreatedAt, &r.MessageGroup, &r.Sequence, &r.ScheduledFor,
		&r.SubscriptionID, &r.DispatchPoolID, &r.ClientID, &r.Mode, &r.Queue, &r.UpdatedAt, &r.Status)
	return r, err
}

// ── the transition table ────────────────────────────────────────────────

// Status groups. The status values are literals in the statement text (they are
// constants of the statement, not inputs): the planner then sees the value, and
// the plain (status, ...) index of migration 067 is chosen on its own merits
// whatever the table statistics say.
var (
	// LiveStatuses are the statuses a job is still in the machine in. IN_PROGRESS
	// is the legacy alias of PROCESSING (see common.ParseDispatchStatus).
	liveStatuses = []common.DispatchStatus{common.DispatchPending, common.DispatchQueued, common.DispatchProcessing, "IN_PROGRESS"}
	// SettledStatuses (documentation + tests): no callback may move these.
	// ERROR is the legacy alias of FAILED.
	SettledStatuses = []common.DispatchStatus{common.DispatchCompleted, common.DispatchFailed, common.DispatchCancelled, common.DispatchExpired, "ERROR"}
)

// Transition names a lifecycle transition: its metric label, the statuses it
// may move FROM (nil = any), and the status it moves TO. The wrappers below
// build their SQL from these, so this table is the single statement of the
// lifecycle (lifecycle_table_pg_test.go verifies it against a real database).
type Transition struct {
	Name string
	From []common.DispatchStatus
	To   common.DispatchStatus
}

// The transitions. A wrapper below exists for each.
var (
	TCreate           = Transition{"create", nil, common.DispatchPending}
	TRetry            = Transition{"retry", liveStatuses, common.DispatchPending}
	TDefer            = Transition{"defer", liveStatuses, common.DispatchPending}
	THold             = Transition{"hold", liveStatuses, common.DispatchPending}
	TSettleAcked      = Transition{"settle_acked", []common.DispatchStatus{common.DispatchQueued, common.DispatchProcessing}, common.DispatchPending}
	TSweepStranded    = Transition{"sweep_stranded", []common.DispatchStatus{common.DispatchQueued, common.DispatchProcessing}, common.DispatchPending}
	TStaleQueued      = Transition{"stale_queued", []common.DispatchStatus{common.DispatchQueued}, common.DispatchPending}
	TStaleProcessing  = Transition{"stale_processing", []common.DispatchStatus{common.DispatchProcessing}, common.DispatchPending}
	TRequeue          = Transition{"requeue", RequeueableStatuses, common.DispatchPending}
	TRedrive          = Transition{"redrive_completed", []common.DispatchStatus{common.DispatchCompleted}, common.DispatchPending}
	TRequeueInFlight  = Transition{"requeue_in_flight", InFlightStatuses, common.DispatchPending}
	TMarkQueued       = Transition{"mark_queued", []common.DispatchStatus{common.DispatchPending}, common.DispatchQueued}
	TClaimForDelivery = Transition{"claim_for_delivery", []common.DispatchStatus{common.DispatchPending, common.DispatchQueued}, common.DispatchProcessing}
	TReclaimStale     = Transition{"reclaim_stale_delivery", []common.DispatchStatus{common.DispatchProcessing}, common.DispatchProcessing}
	TComplete         = Transition{"complete", liveStatuses, common.DispatchCompleted}
	TFail             = Transition{"fail", liveStatuses, common.DispatchFailed}
	TOperatorCancel   = Transition{"operator_cancel", CancellableStatuses, common.DispatchCancelled}
	TOperatorComplete = Transition{"operator_complete", []common.DispatchStatus{common.DispatchFailed}, common.DispatchCompleted}
	// TExpire settles a live job that the delivery callback reached after its
	// expires_at (its subscription's maxAgeSeconds, or an SDK create's own
	// expiresAt): it is not delivered.
	TExpire = Transition{"expire", liveStatuses, common.DispatchExpired}
	// TAwaitNotBefore keeps a QUEUED job the delivery callback handed back to
	// the router (its not_before is still ahead) visibly alive: it stamps
	// updated_at, so stale recovery does not republish a job whose message
	// the router is holding.
	TAwaitNotBefore    = Transition{"await_not_before", []common.DispatchStatus{common.DispatchQueued}, common.DispatchQueued}
	allTransitionNames = []Transition{
		TCreate, TRetry, TDefer, THold, TSettleAcked, TSweepStranded, TStaleQueued,
		TStaleProcessing, TRequeue, TRedrive, TRequeueInFlight, TMarkQueued, TClaimForDelivery, TReclaimStale, TComplete, TFail,
		TOperatorCancel, TOperatorComplete, TExpire, TAwaitNotBefore,
	}
)

// Transitions lists every lifecycle transition (documentation and tests).
func Transitions() []Transition { return append([]Transition(nil), allTransitionNames...) }

// ── statement building ──────────────────────────────────────────────────

// changes accumulates the SET list beyond the status. Parameters are numbered
// from $1; the selector's parameters follow.
type changes struct {
	sets []string
	args []any
}

func (c *changes) set(col string, val any) *changes {
	c.args = append(c.args, val)
	c.sets = append(c.sets, fmt.Sprintf("%s = $%d", col, len(c.args)))
	return c
}

// raw sets a column from a parameter-free SQL expression.
func (c *changes) raw(col, expr string) *changes {
	c.sets = append(c.sets, col+" = "+expr)
	return c
}

func (c *changes) has(col string) bool {
	for _, s := range c.sets {
		if strings.HasPrefix(s, col+" = ") {
			return true
		}
	}
	return false
}

// selector says WHICH rows a transition applies to. Built once the change
// parameters are numbered (first = the next free $n).
type selector func(first int) selection

type selection struct {
	with  string // optional "WITH ... " prefix
	from  string // optional FROM clause of the UPDATE
	where string
	args  []any
	// expect is how many rows the caller expects the transition to move; 0 for
	// a sweep (matching nothing is its normal outcome). The shortfall is the
	// refusal count.
	expect int
	// opaqueStatus writes the status guard so the planner cannot use it as an index
	// condition (`j.status || '' = 'X'`). For a selector that already pins every row
	// by primary key: a sargable `status = 'PENDING'` lets the planner walk the
	// status index instead — and when the statistics say PENDING is absent (the
	// active partition analysed before a burst) it believes that costs one row, and
	// reads every PENDING job (6 s at 200,000).
	opaqueStatus bool
	// key, when the selector names one job, lets a refusal log the status the
	// job was found in.
	key *jobKey
}

type jobKey struct {
	id        string
	createdAt time.Time
}

// byKey selects one job by (id, created_at) — created_at lets the
// created_at-partitioned table prune to the row's own partition.
func byKey(id string, createdAt time.Time) selector {
	return func(n int) selection {
		return selection{
			where:        fmt.Sprintf("j.id = $%d AND j.created_at = $%d", n, n+1),
			args:         []any{id, createdAt},
			expect:       1,
			key:          &jobKey{id, createdAt},
			opaqueStatus: true,
		}
	}
}

// byIDs selects a list of jobs by id (no created_at is known: scans by id
// across partitions).
func byIDs(ids []string) selector {
	return func(n int) selection {
		return selection{
			where:        fmt.Sprintf("j.id = ANY($%d::text[])", n),
			args:         []any{ids},
			expect:       len(ids),
			opaqueStatus: true,
		}
	}
}

// byClaims selects the rows a scheduler claim read, optimistically: each (id,
// created_at) pair only while the job is still PENDING at the version (updated_at)
// the claim saw. The access path is the primary key for every pair whatever the
// statistics say: a LATERAL subquery (OFFSET 0 keeps the planner from flattening
// it into a join it might run as a scan) looks each pair up by (id, created_at) alone
// — a status test inside it lets the planner walk the status index instead — and the
// version and status are checked on what it returns; the UPDATE joins the few matches back by the same key.
//
// The version is checked a second time in the UPDATE's own WHERE, on the row being
// updated. Under READ COMMITTED an UPDATE that has to wait for a row lock (the
// delivery callback rescheduling the job to PENDING at a NEW updated_at) re-evaluates
// only its own WHERE against the new row version; the lateral read the old snapshot
// and is not re-run, so without this the job would be marked QUEUED at its new
// version with no message behind it. It is a correlated sub-query, not a join
// clause (`j.updated_at = pk.v`): as a join clause the planner turned the join into
// a hash join over a scan of the whole job table.
func byClaims(ids []string, createdAts, updatedAts []time.Time) selector {
	return func(n int) selection {
		return selection{
			with: fmt.Sprintf(`WITH pk AS (
    SELECT p.id, p.created_at, c.v
      FROM unnest($%d::text[], $%d::timestamptz[], $%d::timestamptz[]) AS c(id, created_at, v)
     CROSS JOIN LATERAL (
          SELECT id, created_at, updated_at, status FROM msg_dispatch_jobs
           WHERE id = c.id AND created_at = c.created_at
           OFFSET 0) p
     WHERE p.updated_at = c.v AND p.status = 'PENDING'
) `, n, n+1, n+2),
			from: "pk",
			where: "j.id = pk.id AND j.created_at = pk.created_at" +
				" AND j.updated_at = (SELECT k.v FROM pk k WHERE k.id = j.id AND k.created_at = j.created_at LIMIT 1)",
			args:         []any{ids, createdAts, updatedAts},
			expect:       len(ids),
			opaqueStatus: true,
		}
	}
}

// staleBefore selects the jobs whose updated_at is older than cutoff (a
// predicate sweep; the status guard is the transition's own FROM).
func staleBefore(cutoff time.Time) selector {
	return func(n int) selection {
		return selection{where: fmt.Sprintf("j.updated_at < $%d", n), args: []any{cutoff}}
	}
}

// strandedSiblings selects QUEUED/PROCESSING members of a BLOCK_ON_ERROR
// message group whose head is terminally failed (the reaper's sweep). A
// PROCESSING row updated more recently than liveBefore is presumed to be a
// genuine in-flight delivery and left alone; QUEUED rows have no such window.
func strandedSiblings(liveBefore time.Time) selector {
	return func(n int) selection {
		return selection{
			with: fmt.Sprintf(`WITH stranded AS (
    SELECT s.id, s.created_at
      FROM msg_dispatch_jobs s
      JOIN msg_dispatch_jobs h
        ON h.message_group = s.message_group
       -- Both terminal-failure statuses, matching GroupHoldersSQL
       -- exactly. 'ERROR' is the legacy value that predates the current status
       -- set; the poller still treats it as holding its group, so a sweep that
       -- recognised only 'FAILED' would leave siblings behind an ERROR head held
       -- at claim time but never reset here.
       AND h.status IN ('FAILED', 'ERROR')
       AND (h.sequence, h.created_at, h.id) < (s.sequence, s.created_at, s.id)
     WHERE s.mode = 'BLOCK_ON_ERROR'
       AND s.message_group IS NOT NULL
       AND s.status IN ('QUEUED', 'PROCESSING')
       AND (s.status <> 'PROCESSING' OR s.updated_at < $%d::timestamptz)
) `, n),
			from: "stranded st",
			// The liveness test is repeated on the row being updated: a sibling that was
			// QUEUED (exempt) when the CTE read its snapshot may be claimed for delivery
			// while the UPDATE waits on its row lock, and READ COMMITTED re-evaluates
			// only this WHERE against the new version.
			where: fmt.Sprintf("j.id = st.id AND j.created_at = st.created_at AND (j.status <> 'PROCESSING' OR j.updated_at < $%d::timestamptz)", n),
			args:  []any{liveBefore},
		}
	}
}

func statusList(ss []common.DispatchStatus) string {
	q := make([]string, len(ss))
	for i, s := range ss {
		q[i] = "'" + string(s) + "'"
	}
	return strings.Join(q, ", ")
}

// buildTransition renders the one UPDATE a transition issues. returning is the
// optional RETURNING clause ("" for count-only Exec transitions, returningID
// when the caller needs the moved ids).
func buildTransition(t Transition, sel selector, ch *changes, returning string) (string, []any, selection) {
	if ch == nil {
		ch = &changes{}
	}
	// Every transition stamps updated_at: the database clock unless the caller
	// supplied the value it already uses for the same instant.
	sets := append([]string{"status = '" + string(t.To) + "'"}, ch.sets...)
	if !ch.has("updated_at") {
		sets = append(sets, "updated_at = NOW()")
	}
	s := sel(len(ch.args) + 1)
	var b strings.Builder
	b.WriteString(s.with)
	b.WriteString("UPDATE msg_dispatch_jobs j SET ")
	b.WriteString(strings.Join(sets, ", "))
	if s.from != "" {
		b.WriteString(" FROM " + s.from)
	}
	b.WriteString(" WHERE " + s.where)
	switch len(t.From) {
	case 0:
	case 1:
		if s.opaqueStatus {
			b.WriteString(" AND j.status || '' = '" + string(t.From[0]) + "'")
		} else {
			b.WriteString(" AND j.status = '" + string(t.From[0]) + "'")
		}
	default:
		if s.opaqueStatus {
			b.WriteString(" AND j.status || '' IN (" + statusList(t.From) + ")")
		} else {
			b.WriteString(" AND j.status IN (" + statusList(t.From) + ")")
		}
	}
	b.WriteString(returning)
	args := make([]any, 0, len(ch.args)+len(s.args))
	args = append(args, ch.args...)
	args = append(args, s.args...)
	return b.String(), args, s
}

// Statement is one transition's rendered SQL, for plan tests.
type Statement struct {
	Name string
	SQL  string
	Args []any
}

// StaleRecoveryStatements renders the two stale-recovery statements for a
// cutoff, so the scheduler's plan test can EXPLAIN exactly what runs.
func StaleRecoveryStatements(cutoff time.Time) []Statement {
	q, qa, _ := buildTransition(TStaleQueued, staleBefore(cutoff), staleQueuedChanges(), "")
	p, pa, _ := buildTransition(TStaleProcessing, staleBefore(cutoff), staleProcessingChanges(StaleProcessingReason), "")
	return []Statement{{TStaleQueued.Name, q, qa}, {TStaleProcessing.Name, p, pa}}
}

// StrandedStatement renders the reaper's sweep statement, for plan tests.
func StrandedStatement(liveBefore time.Time) Statement {
	q, qa, _ := buildTransition(TSweepStranded, strandedSiblings(liveBefore), new(changes).raw("scheduled_for", "NULL").set("last_error", "reaper"), returningID)
	return Statement{TSweepStranded.Name, q, qa}
}

// MarkQueuedStatement renders mark-QUEUED for the given claimed pairs, for plan tests.
func MarkQueuedStatement(ids []string, createdAts, updatedAts []time.Time) Statement {
	q, qa, _ := buildTransition(TMarkQueued, byClaims(ids, createdAts, updatedAts), new(changes).raw("queued_at", "NOW()"), "")
	return Statement{TMarkQueued.Name, q, qa}
}

// runCount executes a count-only transition via Exec (no RETURNING) and does
// the refusal accounting. A lifecycle with a companion (Alongside) sends the
// companion with it in one batch.
func (l *Lifecycle) runCount(ctx context.Context, t Transition, sel selector, ch *changes) (int64, error) {
	sql, args, s := buildTransition(t, sel, ch, "")
	if l.companion != nil {
		return l.runCountWithCompanion(ctx, t, sql, args, s)
	}
	return l.runCountAlone(ctx, t, sql, args, s)
}

func (l *Lifecycle) runCountAlone(ctx context.Context, t Transition, sql string, args []any, s selection) (int64, error) {
	tag, err := l.ex.Exec(ctx, sql, args...)
	if err != nil {
		return 0, err
	}
	moved := tag.RowsAffected()
	l.countRefused(ctx, t, s, int(moved))
	return moved, nil
}

// runIDs executes a transition that needs the moved ids (RETURNING j.id) and
// does the refusal accounting. A lifecycle with a companion (Alongside) sends
// the companion with it in one batch.
func (l *Lifecycle) runIDs(ctx context.Context, t Transition, sel selector, ch *changes) ([]string, error) {
	sql, args, s := buildTransition(t, sel, ch, returningID)
	if l.companion != nil {
		return l.runIDsWithCompanion(ctx, t, sql, args, s)
	}
	return l.runIDsAlone(ctx, t, sql, args, s)
}

func (l *Lifecycle) runIDsAlone(ctx context.Context, t Transition, sql string, args []any, s selection) ([]string, error) {
	rows, err := l.ex.Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	out, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, err
	}
	l.countRefused(ctx, t, s, len(out))
	return out, nil
}

// runIDsWithCompanion is the RETURNING-id sibling of runCountWithCompanion:
// sends the companion and the transition in one batch, falling back to two
// separate writes only when the server rejected the batch (*pgconn.PgError).
func (l *Lifecycle) runIDsWithCompanion(ctx context.Context, t Transition, sql string, args []any, s selection) ([]string, error) {
	c := l.companion
	b := &pgx.Batch{}
	b.Queue(c.sql, c.args...)
	b.Queue(sql, args...)
	br := l.ex.SendBatch(ctx, b)
	_, execErr := br.Exec()
	rows, queryErr := br.Query()
	var (
		out        []string
		collectErr error
	)
	if queryErr == nil {
		out, collectErr = pgx.CollectRows(rows, pgx.RowTo[string])
	} else if rows != nil {
		rows.Close()
	}
	// Close always: the connection is held until then. It reports the first
	// error of the batch, or the commit's.
	closeErr := br.Close()

	// first is the first error any read reported; rejection the first that
	// carries the server's rejection.
	var first, rejection error
	for _, err := range []error{execErr, queryErr, collectErr, closeErr} {
		if err == nil {
			continue
		}
		if first == nil {
			first = err
		}
		if _, ok := errors.AsType[*pgconn.PgError](err); ok && rejection == nil {
			rejection = err
		}
	}
	switch {
	case first == nil:
		l.countRefused(ctx, t, s, len(out))
		return out, nil
	case rejection == nil:
		return nil, first
	}

	var jobID string
	if s.key != nil {
		jobID = s.key.id
	}
	slog.WarnContext(ctx, "dispatch job: one-round-trip write rejected; writing separately",
		"transition", t.Name, "job_id", jobID, "what", c.what, "err", rejection)
	if _, err := l.ex.Exec(ctx, c.sql, c.args...); err != nil {
		slog.WarnContext(ctx, "dispatch job: companion write failed",
			"transition", t.Name, "job_id", jobID, "what", c.what, "err", err)
	}
	return l.runIDsAlone(ctx, t, sql, args, s)
}

// runCountWithCompanion sends the companion and the transition as one batch:
// one round trip, run by the server as one implicit transaction. The outcomes:
//
//   - Everything succeeded: the transition's affected row count is returned.
//   - The server rejected something (one of the errors is a *pgconn.PgError, whichever
//     read reported it: pgx can report a statement's rejection on an earlier
//     read, e.g. a failed prepare, on every read after it, and again on Close):
//     the implicit transaction was rolled back, so nothing of the batch was
//     committed. The two are then written separately, as before the batch: the
//     companion alone, best-effort (a failure is logged, never returned), then
//     the transition alone, whose result is returned.
//   - Any other error (the network, the context ending): whether the batch
//     committed is unknown, so the error is returned and nothing more is sent.
//     Re-running the transition is not safe: retry and defer move a live job
//     to PENDING, itself a live status, so one that did commit would be
//     applied twice. The caller already treats a failed status write as
//     "outcome unwritten".
func (l *Lifecycle) runCountWithCompanion(ctx context.Context, t Transition, sql string, args []any, s selection) (int64, error) {
	c := l.companion
	b := &pgx.Batch{}
	b.Queue(c.sql, c.args...)
	b.Queue(sql, args...)
	br := l.ex.SendBatch(ctx, b)
	_, execErr := br.Exec()
	tag, transitionErr := br.Exec()
	// Close always: the connection is held until then. It reports the first
	// error of the batch, or the commit's.
	closeErr := br.Close()

	// first is the first error any read reported; rejection the first that
	// carries the server's rejection.
	var first, rejection error
	for _, err := range []error{execErr, transitionErr, closeErr} {
		if err == nil {
			continue
		}
		if first == nil {
			first = err
		}
		if _, ok := errors.AsType[*pgconn.PgError](err); ok && rejection == nil {
			rejection = err
		}
	}
	switch {
	case first == nil:
		moved := tag.RowsAffected()
		l.countRefused(ctx, t, s, int(moved))
		return moved, nil
	case rejection == nil:
		return 0, first
	}

	// The job, when the transition names one, so the logs say which.
	var jobID string
	if s.key != nil {
		jobID = s.key.id
	}
	slog.WarnContext(ctx, "dispatch job: one-round-trip write rejected; writing separately",
		"transition", t.Name, "job_id", jobID, "what", c.what, "err", rejection)
	if _, err := l.ex.Exec(ctx, c.sql, c.args...); err != nil {
		slog.WarnContext(ctx, "dispatch job: companion write failed",
			"transition", t.Name, "job_id", jobID, "what", c.what, "err", err)
	}
	return l.runCountAlone(ctx, t, sql, args, s)
}

func (l *Lifecycle) countRefused(ctx context.Context, t Transition, s selection, moved int) {
	if s.expect <= moved {
		return
	}
	refused := s.expect - moved
	transitionRefused.WithLabelValues(t.Name).Add(float64(refused))
	if s.key != nil && slog.Default().Enabled(ctx, slog.LevelDebug) {
		var found *string
		rows, err := l.ex.Query(ctx, `SELECT status FROM msg_dispatch_jobs WHERE id = $1 AND created_at = $2`, s.key.id, s.key.createdAt)
		if err == nil {
			if st, err := pgx.CollectOneRow(rows, pgx.RowTo[string]); err == nil {
				found = &st
			}
		}
		slog.Debug("dispatch job transition refused", "transition", t.Name, "id", s.key.id, "found_status", found)
	}
}

// enterPending is THE place a job becomes (or is refreshed as) PENDING.
func (l *Lifecycle) enterPending(ctx context.Context, t Transition, sel selector, ch *changes) (int64, error) {
	if t.To != common.DispatchPending {
		panic("dispatchjob: enterPending used for transition " + t.Name + " that does not end PENDING")
	}
	return l.runCount(ctx, t, sel, ch)
}

// enterPendingIDs is enterPending for callers that need the moved job ids.
func (l *Lifecycle) enterPendingIDs(ctx context.Context, t Transition, sel selector, ch *changes) ([]string, error) {
	if t.To != common.DispatchPending {
		panic("dispatchjob: enterPendingIDs used for transition " + t.Name + " that does not end PENDING")
	}
	return l.runIDs(ctx, t, sel, ch)
}

// leavePending is THE place a job stops being PENDING.
func (l *Lifecycle) leavePending(ctx context.Context, t Transition, sel selector, ch *changes) (int64, error) {
	leaves := false
	for _, s := range t.From {
		if s == common.DispatchPending {
			leaves = true
		}
	}
	if !leaves || t.To == common.DispatchPending {
		panic("dispatchjob: leavePending used for transition " + t.Name + " that does not leave PENDING")
	}
	return l.runCount(ctx, t, sel, ch)
}

// passThrough is for transitions that involve PENDING on neither side.
func (l *Lifecycle) passThrough(ctx context.Context, t Transition, sel selector, ch *changes) (int64, error) {
	for _, s := range t.From {
		if s == common.DispatchPending {
			panic("dispatchjob: passThrough used for transition " + t.Name + " that involves PENDING")
		}
	}
	if t.To == common.DispatchPending {
		panic("dispatchjob: passThrough used for transition " + t.Name + " that ends PENDING")
	}
	return l.runCount(ctx, t, sel, ch)
}

// ── creation (enters PENDING) ───────────────────────────────────────────

type insCol struct {
	name string
	// expr: "" = the next positional parameter; an expression containing %d =
	// a parameter-bearing expression (%d becomes the parameter number); any
	// other expression is a literal that consumes no parameter.
	expr string
}

// insertPending is THE place a job is inserted: always as PENDING, one
// statement per job queued on one batch, ON CONFLICT (id, created_at) DO
// NOTHING (the composite PK partitioning introduced), RETURNING the inserted
// rows (a conflicting id returns none).
//
// payloads, when not nil, holds for each row the msg_payloads row to insert
// with it (nil for none): that job's statement inserts the payload row too,
// and only when the job row was inserted, so a conflicting id leaves no
// payload row behind (docs/payload-offload-design.md, section 6). The
// payload row is stored under created_at, the job's.
func (l *Lifecycle) insertPending(ctx context.Context, t Transition, cols []insCol, rows [][]any, payloads []*payloadstore.Row, createdAt []time.Time) ([]JobRow, error) {
	if len(rows) == 0 {
		return nil, nil
	}
	names := make([]string, len(cols))
	vals := make([]string, len(cols))
	p := 0
	for i, c := range cols {
		names[i] = c.name
		switch {
		case c.name == "status":
			vals[i] = "'PENDING'"
		case c.expr == "":
			p++
			vals[i] = fmt.Sprintf("$%d", p)
		case !strings.Contains(c.expr, "%d"):
			vals[i] = c.expr // a literal: consumes no parameter
		default:
			p++
			vals[i] = fmt.Sprintf(c.expr, p)
		}
	}
	insert := "INSERT INTO msg_dispatch_jobs (" + strings.Join(names, ", ") + ")\n VALUES (" +
		strings.Join(vals, ", ") + ")\n ON CONFLICT (id, created_at) DO NOTHING"
	sql := insert + insertReturningCols
	// The same insert with its payload row: the payload row's five columns
	// are the parameters after the job's.
	withPayload := fmt.Sprintf("WITH j AS (\n%s%s\n), p AS (\n INSERT INTO msg_payloads (id, created_at, data, ref, size)\n"+
		" SELECT $%d::varchar, $%d::timestamptz, $%d::text, $%d::text, $%d::integer FROM j\n)\nSELECT %s FROM j",
		insert, insertReturningCols, p+1, p+2, p+3, p+4, p+5, jobRowCols)
	batch := &pgx.Batch{}
	for i, r := range rows {
		if payloads != nil && payloads[i] != nil {
			row := *payloads[i]
			row.CreatedAt = createdAt[i]
			batch.Queue(withPayload, append(append([]any(nil), r...), row.InsertArgs()...)...)
			continue
		}
		batch.Queue(sql, r...)
	}
	br := l.ex.SendBatch(ctx, batch)
	defer br.Close()
	var out []JobRow
	for range rows {
		rs, err := br.Query()
		if err != nil {
			return nil, err
		}
		got, err := pgx.CollectRows(rs, scanJobRow)
		if err != nil {
			return nil, err
		}
		out = append(out, got...)
	}
	l.countRefused(ctx, t, selection{expect: len(rows)}, len(out))
	return out, nil
}

// CreateBatch inserts full-envelope jobs as PENDING (API ingest). The status
// on the entities is ignored: a job is born PENDING.
//
// A job with a NewPayload (prepared by Repository.PreparePayloads, outside
// any transaction) is written in the new shape (docs/payload-offload-design.md,
// section 3.1): payload_id names that row, the payload column is NULL, and
// the payload row is inserted, under the job's created_at, by the same
// statement. Any other job is written as before, its payload in the payload
// column.
func (l *Lifecycle) CreateBatch(ctx context.Context, jobs []DispatchJob) ([]JobRow, error) {
	now := time.Now().UTC()
	rows := make([][]any, 0, len(jobs))
	var payloads []*payloadstore.Row
	createdAt := make([]time.Time, 0, len(jobs))
	for i, j := range jobs {
		if j.CreatedAt.IsZero() {
			j.CreatedAt = now
		}
		payload, payloadID := j.Payload, (*string)(nil)
		if j.NewPayload != nil {
			if payloads == nil {
				payloads = make([]*payloadstore.Row, len(jobs))
			}
			payloads[i] = j.NewPayload
			payload, payloadID = nil, &j.NewPayload.ID
		}
		createdAt = append(createdAt, j.CreatedAt)
		rows = append(rows, []any{
			j.ID, j.ExternalID, j.Source, string(j.Kind), j.Code, j.Subject, j.EventID,
			j.CorrelationID, metadataJSON(j.Metadata), j.TargetURL, string(j.Protocol), payload,
			j.PayloadContentType, j.DataOnly, j.ServiceAccountID, j.ClientID,
			j.SubscriptionID, string(j.Mode), j.DispatchPoolID, j.MessageGroup,
			j.Sequence, j.TimeoutSeconds, j.SchemaID, j.MaxRetries,
			string(j.RetryStrategy), j.ScheduledFor, j.ExpiresAt, j.AttemptCount,
			j.LastAttemptAt, j.CompletedAt, j.DurationMillis, j.LastError,
			j.IdempotencyKey, j.Queue, j.Descriptor, j.ConnectionID, j.CreatedAt, now,
			payloadID,
		})
	}
	return l.insertPending(ctx, TCreate, createBatchCols, rows, payloads, createdAt)
}

var createBatchCols = []insCol{
	{"id", ""},
	{"external_id", ""},
	{"source", ""},
	{"kind", ""},
	{"code", ""},
	{"subject", ""},
	{"event_id", ""},
	{"correlation_id", ""},
	{"metadata", "$%d::jsonb"},
	{"target_url", ""},
	{"protocol", ""},
	{"payload", ""},
	{"payload_content_type", ""},
	{"data_only", ""},
	{"service_account_id", ""},
	{"client_id", ""},
	{"subscription_id", ""},
	{"mode", ""},
	{"dispatch_pool_id", ""},
	{"message_group", ""},
	{"sequence", ""},
	{"timeout_seconds", ""},
	{"schema_id", ""},
	{"status", ""},
	{"max_retries", ""},
	{"retry_strategy", ""},
	{"scheduled_for", ""},
	{"expires_at", ""},
	{"attempt_count", ""},
	{"last_attempt_at", ""},
	{"completed_at", ""},
	{"duration_millis", ""},
	{"last_error", ""},
	{"idempotency_key", ""},
	{"queue", ""},
	{"descriptor", ""},
	{"connection_id", ""},
	{"created_at", ""},
	{"updated_at", ""},
	{"payload_id", ""},
}

// FanOutJob is the subset of columns the stream fan-out sets; everything else
// takes the table default (kind='EVENT', retry_strategy='exponential', ...).
type FanOutJob struct {
	ID            string
	Code          string
	Source        string
	Subject       *string
	EventID       string
	CorrelationID *string
	TargetURL     string
	// Payload is the job's own payload, for a job raised by an event of the
	// legacy shape. Ignored (the payload column is NULL) when PayloadID is
	// set.
	Payload string
	// PayloadID is the raising event's msg_payloads row, for an event of the
	// new shape (docs/payload-offload-design.md, section 3.1): the job points
	// at it, under the event's created_at, which is the job's.
	PayloadID      *string
	DataOnly       bool
	ServiceAcctID  *string
	ClientID       *string
	SubscriptionID string
	Mode           string
	DispatchPoolID *string
	MessageGroup   *string
	Sequence       int32
	TimeoutSeconds int32
	MaxRetries     int32
	IdempotencyKey string
	CreatedAt      time.Time
	// Descriptor is the stored descriptor (the fan-out no longer writes one:
	// the console names a fanned-out job by its subscription at read time);
	// Metadata the raising event's context_data, verbatim. nil when absent.
	Descriptor *string
	Metadata   json.RawMessage
	// Queue is the raising subscription's queue value, copied verbatim — nil
	// when the subscription has none set.
	Queue *string
	// NotBefore and ExpiresAt are the raising subscription's delaySeconds and
	// maxAgeSeconds, made absolute against CreatedAt at fan-out so a later
	// edit of the subscription does not move jobs already raised. nil = none.
	NotBefore *time.Time
	ExpiresAt *time.Time
}

// CreateFanOut inserts the fan-out's jobs as PENDING. Run it on the
// transaction that stamps fanned_out_at (l.In(tx)).
func (l *Lifecycle) CreateFanOut(ctx context.Context, jobs []FanOutJob) ([]JobRow, error) {
	rows := make([][]any, 0, len(jobs))
	for _, j := range jobs {
		var meta *string
		if len(j.Metadata) > 0 {
			s := string(j.Metadata)
			meta = &s
		}
		var payload *string
		if j.PayloadID == nil {
			payload = &j.Payload
		}
		rows = append(rows, []any{
			j.ID, j.Code, j.Source, j.Subject, j.EventID, j.CorrelationID,
			j.TargetURL, payload, j.DataOnly, j.ServiceAcctID,
			j.ClientID, j.SubscriptionID, j.Mode, j.DispatchPoolID,
			j.MessageGroup, j.Sequence, j.TimeoutSeconds,
			j.MaxRetries, j.IdempotencyKey, j.Queue, j.Descriptor,
			meta, j.NotBefore, j.ExpiresAt, j.CreatedAt, j.CreatedAt, j.PayloadID,
		})
	}
	return l.insertPending(ctx, TCreate, fanOutCols, rows, nil, nil)
}

var fanOutCols = []insCol{
	{"id", ""},
	{"code", ""},
	{"source", ""},
	{"subject", ""},
	{"event_id", ""},
	{"correlation_id", ""},
	{"target_url", ""},
	{"protocol", "'HTTP_WEBHOOK'"},
	{"payload", ""},
	{"data_only", ""},
	{"service_account_id", ""},
	{"client_id", ""},
	{"subscription_id", ""},
	{"mode", ""},
	{"dispatch_pool_id", ""},
	{"message_group", ""},
	{"sequence", ""},
	{"timeout_seconds", ""},
	{"status", ""},
	{"max_retries", ""},
	{"idempotency_key", ""},
	{"queue", ""},
	{"descriptor", ""},
	{"metadata", "COALESCE($%d::jsonb, '[]'::jsonb)"},
	{"not_before", ""},
	{"expires_at", ""},
	{"created_at", ""},
	{"updated_at", ""},
	{"payload_id", ""},
}

// ── the delivery callback's outcomes ────────────────────────────────────

// ClaimForDelivery atomically claims a job for ONE delivery attempt (PENDING
// or QUEUED -> PROCESSING). Reports whether this caller won: false means a
// delivery of the job is already in flight, or the job is settled.
func (l *Lifecycle) ClaimForDelivery(ctx context.Context, id string, createdAt time.Time) (bool, error) {
	now := time.Now().UTC()
	moved, err := l.leavePending(ctx, TClaimForDelivery, byKey(id, createdAt),
		new(changes).set("last_attempt_at", now).set("updated_at", now))
	return moved == 1, err
}

// ReclaimStaleDelivery takes over a delivery whose attempt died with its
// process (PROCESSING -> PROCESSING with a fresh claim time), only when the
// current claim was made before claimedBefore.
func (l *Lifecycle) ReclaimStaleDelivery(ctx context.Context, id string, createdAt, claimedBefore time.Time) (bool, error) {
	now := time.Now().UTC()
	claimedBefore = claimedBefore.UTC()
	moved, err := l.passThrough(ctx, TReclaimStale, func(n int) selection {
		s := byKey(id, createdAt)(n)
		s.where += fmt.Sprintf(" AND COALESCE(j.last_attempt_at, j.updated_at) < $%d", n+2)
		s.args = append(s.args, claimedBefore)
		return s
	}, new(changes).set("last_attempt_at", now).set("updated_at", now))
	return moved == 1, err
}

// Complete records a successful delivery: -> COMPLETED, stamping completed_at
// and the end-to-end duration, and counting the delivery as an attempt
// (attempt_count is the number of attempts made, F31). Only from a live
// status: a settled job is never overwritten by a late callback.
func (l *Lifecycle) Complete(ctx context.Context, id string, createdAt time.Time, durationMillis int64) (bool, error) {
	now := time.Now().UTC()
	moved, err := l.leavePending(ctx, TComplete, byKey(id, createdAt),
		new(changes).set("completed_at", now).set("duration_millis", durationMillis).set("updated_at", now).
			raw("attempt_count", "j.attempt_count + 1"))
	return moved == 1, err
}

// Fail records a terminal failure: -> FAILED, stamping last_error,
// completed_at and the duration, and counting the failed delivery as an
// attempt (F31). Only from a live status.
func (l *Lifecycle) Fail(ctx context.Context, id string, createdAt time.Time, lastError *string, durationMillis int64) (bool, error) {
	now := time.Now().UTC()
	moved, err := l.leavePending(ctx, TFail, byKey(id, createdAt),
		new(changes).set("completed_at", now).set("duration_millis", durationMillis).
			set("last_error", lastError).set("updated_at", now).raw("attempt_count", "j.attempt_count + 1"))
	return moved == 1, err
}

// Expire records that the job was reached after its expires_at: -> EXPIRED,
// stamping completed_at and last_error (why), WITHOUT counting an attempt —
// nothing was sent. Only from a live status.
func (l *Lifecycle) Expire(ctx context.Context, id string, createdAt time.Time, reason string) (bool, error) {
	now := time.Now().UTC()
	moved, err := l.leavePending(ctx, TExpire, byKey(id, createdAt),
		new(changes).set("completed_at", now).set("last_error", reason).set("updated_at", now))
	return moved == 1, err
}

// FailUndelivered records a terminal failure the delivery callback found
// before sending anything: -> FAILED, stamping completed_at and last_error
// (why), WITHOUT counting an attempt, as Expire does. Only from a live status.
// Used for a job whose payload cannot be produced (PAYLOAD_MISSING,
// docs/payload-offload-design.md section 7): retrying cannot bring it back.
func (l *Lifecycle) FailUndelivered(ctx context.Context, id string, createdAt time.Time, reason string) (bool, error) {
	now := time.Now().UTC()
	moved, err := l.leavePending(ctx, TFail, byKey(id, createdAt),
		new(changes).set("completed_at", now).set("last_error", reason).set("updated_at", now))
	return moved == 1, err
}

// AwaitNotBefore stamps updated_at on a QUEUED job whose delivery the
// callback has just deferred to its not_before (the router holds the
// message). A job still PENDING — the router delivered it before the
// scheduler's mark-QUEUED ran — is deliberately left alone: moving its
// updated_at would refuse that optimistic mark and leave the job PENDING with
// a message on the queue, to be published a second time. That outcome is the
// normal one, so it is not counted as a refusal.
func (l *Lifecycle) AwaitNotBefore(ctx context.Context, id string, createdAt time.Time) (bool, error) {
	moved, err := l.passThrough(ctx, TAwaitNotBefore, func(n int) selection {
		s := byKey(id, createdAt)(n)
		s.expect = 0
		return s
	}, nil)
	return moved == 1, err
}

// Retry bumps attempt_count, stamps last_error and scheduled_for and puts the
// job back to PENDING for the poller to pick up once due. Only from a live
// status.
func (l *Lifecycle) Retry(ctx context.Context, id string, createdAt, scheduledFor time.Time, lastError *string) (bool, error) {
	moved, err := l.enterPending(ctx, TRetry, byKey(id, createdAt),
		new(changes).raw("attempt_count", "j.attempt_count + 1").set("scheduled_for", scheduledFor).
			set("last_error", lastError).raw("last_attempt_at", "NOW()"))
	return moved == 1, err
}

// Defer puts a job back to PENDING with a future scheduled_for WITHOUT
// bumping attempt_count: cooperative back-pressure (ack=false, HTTP 429) is a
// "try again later", not a delivery failure. Only from a live status.
func (l *Lifecycle) Defer(ctx context.Context, id string, createdAt, scheduledFor time.Time) (bool, error) {
	moved, err := l.enterPending(ctx, TDefer, byKey(id, createdAt),
		new(changes).set("scheduled_for", scheduledFor.UTC()))
	return moved == 1, err
}

// Hold puts a job back to PENDING because an earlier job of its
// BLOCK_ON_ERROR group is holding the group. Same effect as Defer, its own
// transition so a refusal is attributable.
func (l *Lifecycle) Hold(ctx context.Context, id string, createdAt, scheduledFor time.Time) (bool, error) {
	moved, err := l.enterPending(ctx, THold, byKey(id, createdAt),
		new(changes).set("scheduled_for", scheduledFor.UTC()))
	return moved == 1, err
}

// ── the scheduler ───────────────────────────────────────────────────────

// MarkQueued moves the published jobs PENDING -> QUEUED, optimistically on the
// row version (updated_at) the claim read. Every transition stamps
// updated_at, so any move at all changes the version; a job that was
// delivered, processed and rescheduled before this ran is left alone rather
// than stranded QUEUED with no message on the queue. Returns rows moved.
func (l *Lifecycle) MarkQueued(ctx context.Context, ids []string, createdAts, updatedAts []time.Time) (int64, error) {
	return l.leavePending(ctx, TMarkQueued, byClaims(ids, createdAts, updatedAts),
		new(changes).raw("queued_at", "NOW()"))
}

// ── recovery ────────────────────────────────────────────────────────────

// StaleProcessingReason is recorded in last_error on a PROCESSING job stale
// recovery returns to PENDING, so an operator can tell why it was
// re-dispatched.
const StaleProcessingReason = "stale recovery: PROCESSING with no outcome recorded; returned to PENDING"

func staleQueuedChanges() *changes { return new(changes) }

func staleProcessingChanges(reason string) *changes { return new(changes).set("last_error", reason) }

// RecoverStaleQueued returns QUEUED jobs not touched since cutoff to PENDING.
// Both sweeps read the status prefix of idx_dispatch_jobs_status_group (status,
// message_group, sequence, created_at, id) — migration 067 — and filter
// updated_at on the heap.
func (l *Lifecycle) RecoverStaleQueued(ctx context.Context, cutoff time.Time) (int64, error) {
	return l.enterPending(ctx, TStaleQueued, staleBefore(cutoff), staleQueuedChanges())
}

// RecoverStaleProcessing returns PROCESSING jobs not touched since cutoff to
// PENDING, recording StaleProcessingReason.
func (l *Lifecycle) RecoverStaleProcessing(ctx context.Context, cutoff time.Time) (int64, error) {
	return l.enterPending(ctx, TStaleProcessing, staleBefore(cutoff), staleProcessingChanges(StaleProcessingReason))
}

// SettleAcked is the router -> platform settled-message hook: resets the
// given ids to PENDING, recording reason in last_error, scoped to
// QUEUED/PROCESSING so a row a concurrent path already advanced is left alone
// (idempotent: a duplicate hook call is harmless, counted as refused). Returns
// the ids actually reset. No created_at is known (the router only has ids), so
// this scans by id across partitions.
func (l *Lifecycle) SettleAcked(ctx context.Context, ids []string, reason string) ([]string, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	return l.enterPendingIDs(ctx, TSettleAcked, byIDs(ids),
		new(changes).raw("scheduled_for", "NULL").set("last_error", reason))
}

// SweepStranded is the reaper backstop: resets to PENDING any QUEUED/PROCESSING
// job whose message group is headed by a terminally FAILED job under
// BLOCK_ON_ERROR (see strandedSiblings). Returns the ids reset.
func (l *Lifecycle) SweepStranded(ctx context.Context, liveBefore time.Time, reason string) ([]string, error) {
	return l.enterPendingIDs(ctx, TSweepStranded, strandedSiblings(liveBefore),
		new(changes).raw("scheduled_for", "NULL").set("last_error", reason))
}

// ── operator actions ────────────────────────────────────────────────────

// Requeue is the operator's reset: a job that is not in flight and not
// delivered back to PENDING for a fresh delivery cycle (RequeueableStatuses:
// PENDING, FAILED, CANCELLED, EXPIRED) — clears scheduled_for (immediate
// eligibility), zeroes attempt_count (a full retry budget again), clears the
// terminal stamps and last_error. QUEUED and PROCESSING are refused in SQL (a
// delivery is under way: resetting it may deliver twice; see RequeueInFlight),
// and so is COMPLETED (see Redrive). Reports whether a row was reset.
func (l *Lifecycle) Requeue(ctx context.Context, id string, createdAt time.Time) (bool, error) {
	moved, err := l.enterPending(ctx, TRequeue, byKey(id, createdAt), resetForRetry())
	return moved == 1, err
}

// RequeueInFlight is the operator's reset of a job in flight (QUEUED or
// PROCESSING) back to PENDING, with the same reset as Requeue, for a job the
// operator judges stuck. A delivery still under way may then land as well as
// the new one. A separate transition so that the in-flight guard sits in SQL
// and an ordinary requeue can never reach it.
func (l *Lifecycle) RequeueInFlight(ctx context.Context, id string, createdAt time.Time) (bool, error) {
	moved, err := l.enterPending(ctx, TRequeueInFlight, byKey(id, createdAt), resetForRetry())
	return moved == 1, err
}

// Redrive is the operator's re-delivery of a job that already COMPLETED: back
// to PENDING with the same reset as Requeue. A separate transition so that the
// COMPLETED guard sits in SQL and an ordinary requeue can never reach it.
func (l *Lifecycle) Redrive(ctx context.Context, id string, createdAt time.Time) (bool, error) {
	moved, err := l.enterPending(ctx, TRedrive, byKey(id, createdAt), resetForRetry())
	return moved == 1, err
}

// resetForRetry is the operator's fresh delivery cycle. It also clears
// expires_at: an expiry governs automatic delivery, and an operator who
// requeues a job (EXPIRED ones included — they are requeueable) is asking for
// it to be delivered now; keeping the old expiry would expire it again on
// arrival. not_before is kept: it is a delay from the job's creation, normally
// long past.
func resetForRetry() *changes {
	return new(changes).raw("scheduled_for", "NULL").raw("attempt_count", "0").
		raw("completed_at", "NULL").raw("duration_millis", "NULL").raw("last_error", "NULL").
		raw("expires_at", "NULL")
}

// OperatorCancel moves an unfinished (PENDING, QUEUED, PROCESSING) or FAILED
// (or legacy ERROR) job to CANCELLED (CancellableStatuses). The status check is
// in the SQL: reports false (and changes nothing) when the job is in any other
// status. Once CANCELLED, mark-QUEUED and claim-for-delivery refuse it, and so
// do complete and fail, so a delivery already under way cannot move it on.
func (l *Lifecycle) OperatorCancel(ctx context.Context, id string, createdAt time.Time) (bool, error) {
	now := time.Now().UTC()
	moved, err := l.leavePending(ctx, TOperatorCancel, byKey(id, createdAt),
		new(changes).set("completed_at", now).set("updated_at", now))
	return moved == 1, err
}

// EditableStatuses are the statuses an operator may rewrite a job's payload in:
// the job is not being delivered (PENDING, not yet claimed) or has settled
// failed (FAILED, and its legacy alias ERROR) and is waiting for an operator's
// retry. QUEUED and PROCESSING are refused: the delivery handler reads the job
// once, before it claims it, so an edit made while a delivery is under way
// could neither take effect nor be told apart from one that did.
var EditableStatuses = []common.DispatchStatus{common.DispatchPending, common.DispatchFailed, "ERROR"}

// EditPayload replaces a job's payload (and, when contentType is non-nil, its
// content type) WITHOUT changing its status or attempt count: the operator
// retries it afterwards with the ordinary requeue. The status guard is in the
// SQL; reports false (and changes nothing) when the job is in any other
// status. updated_at moves, so the scheduler's optimistic mark-QUEUED of a
// claim that read the old payload is refused and the job is claimed again, and
// the stream projector re-projects the row.
//
// This is the legacy shape: the payload goes in the payload column, and
// payload_id is cleared, because a reader prefers payload_id
// (docs/payload-offload-design.md, section 10) and a job of the new shape
// would otherwise keep reading its old payload row. The row it pointed at is
// left as it is (the event and the other jobs may share it).
func (l *Lifecycle) EditPayload(ctx context.Context, id string, createdAt time.Time, payload string, contentType *string) (bool, error) {
	tag, err := l.ex.Exec(ctx,
		`UPDATE msg_dispatch_jobs SET payload = $3, payload_id = NULL, payload_content_type = COALESCE($4, payload_content_type), updated_at = NOW()
		  WHERE id = $1 AND created_at = $2 AND status || '' IN (`+statusList(EditableStatuses)+`)`,
		id, createdAt, payload, contentType)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}

// EditPayloadRow is EditPayload in the new shape (docs/payload-offload-design.md,
// section 3.1): the new payload is row, a msg_payloads row of the job's own
// prepared before the transaction (it may be offloaded), inserted under the
// job's created_at by the same statement that re-points the job at it and
// clears its payload column. The guard is EditPayload's (the status, and
// updated_at moving, so a claim that read the old payload is refused); when
// it refuses, no payload row is inserted. The event and the other jobs that
// shared the job's previous payload row keep it, and the row stays.
func (l *Lifecycle) EditPayloadRow(ctx context.Context, id string, createdAt time.Time, row payloadstore.Row, contentType *string) (bool, error) {
	row.CreatedAt = createdAt
	args := append([]any{id, createdAt, contentType}, row.InsertArgs()...)
	rows, err := l.ex.Query(ctx,
		`WITH j AS (
		     UPDATE msg_dispatch_jobs SET payload = NULL, payload_id = $4, payload_content_type = COALESCE($3, payload_content_type), updated_at = NOW()
		      WHERE id = $1 AND created_at = $2 AND status || '' IN (`+statusList(EditableStatuses)+`)
		     RETURNING 1
		 ), p AS (
		     INSERT INTO msg_payloads (id, created_at, data, ref, size)
		     SELECT $4::varchar, $5::timestamptz, $6::text, $7::text, $8::integer FROM j
		 )
		 SELECT count(*)::int FROM j`,
		args...)
	if err != nil {
		return false, err
	}
	n, err := pgx.CollectExactlyOneRow(rows, pgx.RowTo[int])
	if err != nil {
		return false, err
	}
	return n == 1, nil
}

// OperatorComplete moves a FAILED job to COMPLETED (handled out of band). Same
// guard as OperatorCancel.
func (l *Lifecycle) OperatorComplete(ctx context.Context, id string, createdAt time.Time) (bool, error) {
	now := time.Now().UTC()
	moved, err := l.passThrough(ctx, TOperatorComplete, byKey(id, createdAt),
		new(changes).set("completed_at", now).set("updated_at", now))
	return moved == 1, err
}
