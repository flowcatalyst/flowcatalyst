//go:build integration

package dispatchjob

// Internal (package dispatchjob) so a test can drive run with a changes the
// public transitions never build. The package's TestMain is in
// repository_pg_test.go (package dispatchjob_test, same test binary).

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/flowcatalyst/flowcatalyst-go/internal/testpg"
	"github.com/flowcatalyst/flowcatalyst-go/internal/tsid"
)

// processingJob creates a job through the lifecycle and claims it for
// delivery, so it is PROCESSING as the delivery callback finds it.
func processingJob(t *testing.T, pool *pgxpool.Pool) (string, time.Time) {
	t.Helper()
	ctx := context.Background()
	j := DispatchJob{
		ID:                 tsid.GenerateUntyped(),
		Kind:               KindEvent,
		Code:               "companion:test:evt",
		TargetURL:          "http://example.invalid/hook",
		Protocol:           ProtocolHTTPWebhook,
		PayloadContentType: "application/json",
		TimeoutSeconds:     30,
		MaxRetries:         3,
		RetryStrategy:      RetryExponentialBackoff,
		CreatedAt:          time.Now().UTC().Truncate(time.Microsecond),
	}
	lc := NewLifecycle(pool)
	rows, err := lc.CreateBatch(ctx, []DispatchJob{j})
	require.NoError(t, err)
	require.Len(t, rows, 1)
	won, err := lc.ClaimForDelivery(ctx, j.ID, j.CreatedAt)
	require.NoError(t, err)
	require.True(t, won)
	return j.ID, j.CreatedAt
}

type jobState struct {
	Status       string
	AttemptCount int32
	UpdatedAt    time.Time
	RetryPolicy  *string
}

func readJob(t *testing.T, pool *pgxpool.Pool, id string) jobState {
	t.Helper()
	var s jobState
	require.NoError(t, pool.QueryRow(context.Background(),
		`SELECT status, attempt_count, updated_at, retry_strategy FROM msg_dispatch_jobs WHERE id = $1`, id).
		Scan(&s.Status, &s.AttemptCount, &s.UpdatedAt, &s.RetryPolicy))
	return s
}

func attemptRows(t *testing.T, pool *pgxpool.Pool, jobID string) int {
	t.Helper()
	var n int
	require.NoError(t, pool.QueryRow(context.Background(),
		`SELECT count(*) FROM msg_dispatch_job_attempts WHERE dispatch_job_id = $1`, jobID).Scan(&n))
	return n
}

// attemptCompanion is the real attempt insert for jobID, as RecordingAttempt
// builds it.
func attemptCompanion(jobID string) (string, []any) {
	a := NewAttempt(1)
	a.CompleteSuccess(200, nil)
	return attemptInsertStatement(attemptInsertParams(jobID, a))
}

func TestCompanionAndTransitionBothAppliedInOneBatch(t *testing.T) {
	ctx := context.Background()
	pool := testpg.Pool(t)
	id, createdAt := processingJob(t, pool)
	sql, args := attemptCompanion(id)

	ok, err := NewLifecycle(pool).Alongside("delivery attempt", sql, args...).Complete(ctx, id, createdAt, 12)

	require.NoError(t, err)
	assert.True(t, ok)
	assert.Equal(t, "COMPLETED", readJob(t, pool, id).Status)
	assert.Equal(t, 1, attemptRows(t, pool, id), "the companion's row is written with the transition")
}

func TestCompanionRejectedByTheServerStillAppliesTheTransition(t *testing.T) {
	ctx := context.Background()
	pool := testpg.Pool(t)
	id, createdAt := processingJob(t, pool)

	// dispatch_job_id is NOT NULL: the server rejects the companion at execution.
	ok, err := NewLifecycle(pool).Alongside("delivery attempt",
		`INSERT INTO msg_dispatch_job_attempts (id, dispatch_job_id, created_at) VALUES ($1, NULL, NOW())`,
		tsid.GenerateUntyped()).
		Complete(ctx, id, createdAt, 12)

	require.NoError(t, err, "the companion is best-effort")
	assert.True(t, ok)
	j := readJob(t, pool, id)
	assert.Equal(t, "COMPLETED", j.Status, "the transition was written alone")
	assert.EqualValues(t, 1, j.AttemptCount)
}

func TestTransitionRejectedByTheServerReturnsItsErrorAndTheCompanionIsWrittenOnce(t *testing.T) {
	ctx := context.Background()
	pool := testpg.Pool(t)
	id, createdAt := processingJob(t, pool)
	before := readJob(t, pool, id)
	sql, args := attemptCompanion(id)

	// chk_msg_dispatch_jobs_retry_strategy rejects the UPDATE at execution,
	// after the companion's INSERT has run in the same implicit transaction.
	_, err := NewLifecycle(pool).Alongside("delivery attempt", sql, args...).
		run(ctx, TComplete, byKey(id, createdAt), new(changes).set("retry_strategy", "not-a-strategy"))

	pgErr, isPg := errors.AsType[*pgconn.PgError](err)
	require.True(t, isPg, "the transition's own rejection is returned: %v", err)
	assert.Equal(t, "23514", pgErr.Code, "check_violation")
	assert.Equal(t, before, readJob(t, pool, id), "the job row is unchanged")
	assert.Equal(t, 1, attemptRows(t, pool, id),
		"the companion was rolled back with the batch, then written alone: exactly one row")
}

// TestPgxBatchReportsARejectedSecondStatementAndRollsBackTheFirst pins the
// pgx (v5) and server behaviour runWithCompanion relies on: in a two-statement
// batch whose second statement the server rejects at execution, the first
// read succeeds, the rejection (a *pgconn.PgError) is reported by the second
// read and again by Close, and the first statement's write is not committed
// (the batch is one implicit transaction).
func TestPgxBatchReportsARejectedSecondStatementAndRollsBackTheFirst(t *testing.T) {
	ctx := context.Background()
	pool := testpg.Pool(t)
	id, createdAt := processingJob(t, pool)
	sql, args := attemptCompanion(id)
	upd, updArgs, _ := buildTransition(TComplete, byKey(id, createdAt), new(changes).set("retry_strategy", "not-a-strategy"))

	b := &pgx.Batch{}
	b.Queue(sql, args...)
	b.Queue(upd, updArgs...)
	br := pool.SendBatch(ctx, b)
	_, execErr := br.Exec()
	rows, queryErr := br.Query()
	if queryErr == nil {
		_, queryErr = pgx.CollectRows(rows, scanJobRow)
	}
	closeErr := br.Close()

	require.NoError(t, execErr, "the first statement's own read succeeds")
	_, isPg := errors.AsType[*pgconn.PgError](queryErr)
	assert.True(t, isPg, "the second read reports the rejection: %v", queryErr)
	_, isPg = errors.AsType[*pgconn.PgError](closeErr)
	assert.True(t, isPg, "Close reports it again: %v", closeErr)
	assert.Equal(t, 0, attemptRows(t, pool, id), "the first statement was rolled back")
	assert.Equal(t, "PROCESSING", readJob(t, pool, id).Status)
}

// TestPgxBatchReportsARejectedFirstStatementOnEveryRead is the other order: a
// first statement rejected at execution is reported by the first read, by
// every read after it, and by Close; the second statement does not run.
func TestPgxBatchReportsARejectedFirstStatementOnEveryRead(t *testing.T) {
	ctx := context.Background()
	pool := testpg.Pool(t)
	id, createdAt := processingJob(t, pool)
	upd, updArgs, _ := buildTransition(TComplete, byKey(id, createdAt), nil)

	b := &pgx.Batch{}
	b.Queue(`INSERT INTO msg_dispatch_job_attempts (id, dispatch_job_id, created_at) VALUES ($1, NULL, NOW())`, tsid.GenerateUntyped())
	b.Queue(upd, updArgs...)
	br := pool.SendBatch(ctx, b)
	_, execErr := br.Exec()
	_, queryErr := br.Query()
	closeErr := br.Close()

	for name, err := range map[string]error{"first read": execErr, "second read": queryErr, "close": closeErr} {
		_, isPg := errors.AsType[*pgconn.PgError](err)
		assert.True(t, isPg, "%s reports the rejection: %v", name, err)
	}
	assert.Equal(t, "PROCESSING", readJob(t, pool, id).Status, "the second statement did not run")
}

// TestPgxBatchReportsAFailedPrepareOfTheSecondStatementOnTheFirstRead: a
// statement the server cannot prepare (here an unknown column in the second)
// fails the whole batch before anything runs, and pgx reports it on the FIRST
// read, wrapped (ErrPreprocessingBatch) around the *pgconn.PgError.
func TestPgxBatchReportsAFailedPrepareOfTheSecondStatementOnTheFirstRead(t *testing.T) {
	ctx := context.Background()
	pool := testpg.Pool(t)
	id, _ := processingJob(t, pool)
	sql, args := attemptCompanion(id)

	b := &pgx.Batch{}
	b.Queue(sql, args...)
	b.Queue(`UPDATE msg_dispatch_jobs SET no_such_column = 1 WHERE id = $1`, id)
	br := pool.SendBatch(ctx, b)
	_, execErr := br.Exec()
	closeErr := br.Close()

	_, isPg := errors.AsType[*pgconn.PgError](execErr)
	assert.True(t, isPg, "the first read reports the second statement's failed prepare: %v", execErr)
	var pre pgx.ErrPreprocessingBatch
	assert.ErrorAs(t, execErr, &pre)
	_, isPg = errors.AsType[*pgconn.PgError](closeErr)
	assert.True(t, isPg, "Close reports it again: %v", closeErr)
	assert.Equal(t, 0, attemptRows(t, pool, id), "nothing ran")
}
