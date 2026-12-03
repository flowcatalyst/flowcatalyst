//go:build integration

package dispatchjob_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/dispatchjob"
	"github.com/flowcatalyst/flowcatalyst-go/internal/testpg"
	"github.com/flowcatalyst/flowcatalyst-go/internal/tsid"
)

// claimedJob creates a job through the lifecycle and claims it for delivery
// (PROCESSING, as the delivery callback holds it).
func claimedJob(t *testing.T, pool *pgxpool.Pool) (string, time.Time) {
	t.Helper()
	ctx := context.Background()
	j := dispatchjob.DispatchJob{
		ID:                 tsid.GenerateUntyped(),
		Kind:               dispatchjob.KindEvent,
		Code:               "recording:attempt:evt",
		TargetURL:          "http://example.invalid/hook",
		Protocol:           dispatchjob.ProtocolHTTPWebhook,
		PayloadContentType: "application/json",
		TimeoutSeconds:     30,
		MaxRetries:         3,
		RetryStrategy:      dispatchjob.RetryExponentialBackoff,
		CreatedAt:          time.Now().UTC().Truncate(time.Microsecond),
	}
	lc := dispatchjob.NewLifecycle(pool)
	_, err := lc.CreateBatch(ctx, []dispatchjob.DispatchJob{j})
	require.NoError(t, err)
	won, err := lc.ClaimForDelivery(ctx, j.ID, j.CreatedAt)
	require.NoError(t, err)
	require.True(t, won)
	return j.ID, j.CreatedAt
}

// attemptColumns is a job's attempt rows as stored, less the columns that
// differ between two writes of the same attempt (its id, its job, created_at).
func attemptColumns(t *testing.T, pool *pgxpool.Pool, jobID string) []map[string]any {
	t.Helper()
	rows, err := pool.Query(context.Background(),
		`SELECT to_jsonb(a) - 'id' - 'dispatch_job_id' - 'created_at' FROM msg_dispatch_job_attempts a
		  WHERE dispatch_job_id = $1 ORDER BY attempt_number`, jobID)
	require.NoError(t, err)
	defer rows.Close()
	var out []map[string]any
	for rows.Next() {
		var raw []byte
		require.NoError(t, rows.Scan(&raw))
		var m map[string]any
		require.NoError(t, json.Unmarshal(raw, &m))
		out = append(out, m)
	}
	require.NoError(t, rows.Err())
	return out
}

func successfulAttempt() *dispatchjob.Attempt {
	a := dispatchjob.NewAttempt(1)
	a.Request = &dispatchjob.RequestSummary{
		Signature: true,
		Timestamp: "2026-12-03T10:00:00.000Z",
		Headers:   []string{"Content-Type", "X-FlowCatalyst-Signature"},
		Target:    "http://example.invalid/hook",
	}
	body := `{"ok":true}`
	a.CompleteSuccess(200, &body)
	return a
}

func TestRecordingAttemptMarkCompletedWritesTheJobAndTheAttemptAsRecordAttemptWould(t *testing.T) {
	ctx := context.Background()
	pool := testpg.Pool(t)
	repo := dispatchjob.NewRepository(pool)
	viaBatch, viaBatchCreated := claimedJob(t, pool)
	viaRecord, _ := claimedJob(t, pool)
	a := successfulAttempt()

	require.NoError(t, repo.RecordingAttempt(viaBatch, a).MarkCompleted(ctx, viaBatch, viaBatchCreated, 42))
	require.NoError(t, repo.RecordAttempt(ctx, viaRecord, a))

	job, err := repo.FindByID(ctx, viaBatch)
	require.NoError(t, err)
	assert.Equal(t, "COMPLETED", string(job.Status))
	assert.EqualValues(t, 1, job.AttemptCount, "attempt_count incremented")

	stored := attemptColumns(t, pool, viaBatch)
	require.Len(t, stored, 1, "exactly one attempt row")
	assert.EqualValues(t, 1, stored[0]["attempt_number"])
	assert.Equal(t, "SUCCESS", stored[0]["status"])
	assert.EqualValues(t, 200, stored[0]["response_code"])
	assert.NotNil(t, stored[0]["request_info"])
	assert.Equal(t, attemptColumns(t, pool, viaRecord), stored,
		"the batched attempt row is the row RecordAttempt writes for the same attempt")

	read, err := repo.AttemptsByJob(ctx, viaBatch)
	require.NoError(t, err)
	require.Len(t, read, 1)
	assert.Equal(t, *a.Request, *read[0].Request)
}

func TestRecordingAttemptRecordsTheAttemptWhenTheTransitionIsRefused(t *testing.T) {
	ctx := context.Background()
	pool := testpg.Pool(t)
	repo := dispatchjob.NewRepository(pool)
	id, createdAt := claimedJob(t, pool)
	require.NoError(t, repo.MarkCompleted(ctx, id, createdAt, 5))
	before, err := repo.FindByID(ctx, id)
	require.NoError(t, err)

	// A late callback for a job already COMPLETED: the transition is refused.
	err = repo.RecordingAttempt(id, successfulAttempt()).MarkCompleted(ctx, id, createdAt, 7)

	require.NoError(t, err, "a refused transition is not an error")
	after, err := repo.FindByID(ctx, id)
	require.NoError(t, err)
	assert.Equal(t, before.Status, after.Status)
	assert.Equal(t, before.AttemptCount, after.AttemptCount)
	assert.Equal(t, before.UpdatedAt, after.UpdatedAt, "the job is untouched")
	assert.Len(t, attemptColumns(t, pool, id), 1, "the attempt is still recorded, as before")
}
