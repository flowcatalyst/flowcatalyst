//go:build integration

package processing_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/dispatchjob"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/dispatchjob/processing"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/scheduler"
	"github.com/flowcatalyst/flowcatalyst-go/internal/testpg"
)

// roundTripTracer records, on a pool of its own, every standalone statement
// and every batch (with the statements queued on it).
type roundTripTracer struct {
	mu         sync.Mutex
	standalone []string
	batches    [][]pgx.QueuedQuery
}

func (r *roundTripTracer) TraceQueryStart(ctx context.Context, _ *pgx.Conn, d pgx.TraceQueryStartData) context.Context {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.standalone = append(r.standalone, d.SQL)
	return ctx
}

func (r *roundTripTracer) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

func (r *roundTripTracer) TraceBatchStart(ctx context.Context, _ *pgx.Conn, d pgx.TraceBatchStartData) context.Context {
	r.mu.Lock()
	defer r.mu.Unlock()
	var qs []pgx.QueuedQuery
	for _, q := range d.Batch.QueuedQueries {
		qs = append(qs, *q)
	}
	r.batches = append(r.batches, qs)
	return ctx
}

func (r *roundTripTracer) TraceBatchQuery(context.Context, *pgx.Conn, pgx.TraceBatchQueryData) {}

func (r *roundTripTracer) TraceBatchEnd(context.Context, *pgx.Conn, pgx.TraceBatchEndData) {}

// batchesFor is the batches with a statement naming jobID among its arguments.
func (r *roundTripTracer) batchesFor(jobID string) [][]pgx.QueuedQuery {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out [][]pgx.QueuedQuery
	for _, b := range r.batches {
		if slices.ContainsFunc(b, func(q pgx.QueuedQuery) bool { return slices.Contains(q.Arguments, any(jobID)) }) {
			out = append(out, b)
		}
	}
	return out
}

// standaloneMatching is the standalone statements containing any of subs.
func (r *roundTripTracer) standaloneMatching(subs ...string) []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []string
	for _, sql := range r.standalone {
		for _, s := range subs {
			if strings.Contains(sql, s) {
				out = append(out, sql)
				break
			}
		}
	}
	return out
}

// tracedHarness mounts the handler on a dedicated pool whose statements the
// returned tracer records.
func tracedHarness(t *testing.T) (string, *scheduler.DispatchAuthService, *roundTripTracer) {
	t.Helper()
	cfg, err := pgxpool.ParseConfig(testpg.Pool(t).Config().ConnString())
	require.NoError(t, err)
	tr := &roundTripTracer{}
	cfg.ConnConfig.Tracer = tr
	pool, err := pgxpool.NewWithConfig(context.Background(), cfg)
	require.NoError(t, err)
	t.Cleanup(pool.Close)

	auth := scheduler.NewDispatchAuthService(testSecret)
	h := processing.New(dispatchjob.NewRepository(pool), auth)
	r := chi.NewRouter()
	h.Mount(r)
	ts := httptest.NewServer(r)
	t.Cleanup(ts.Close)
	return ts.URL, auth, tr
}

const attemptInsert = "INSERT INTO msg_dispatch_job_attempts"

// assertOneRoundTrip checks that the attempt and the status write for jobID
// went as one batch of two statements (the attempt first) and that neither
// was also sent on its own.
func assertOneRoundTrip(t *testing.T, tr *roundTripTracer, jobID, statusSet string) {
	t.Helper()
	batches := tr.batchesFor(jobID)
	require.Len(t, batches, 1, "exactly one batch for the job")
	require.Len(t, batches[0], 2)
	assert.Contains(t, batches[0][0].SQL, attemptInsert, "the attempt rides first")
	assert.Contains(t, batches[0][1].SQL, "UPDATE msg_dispatch_jobs j SET "+statusSet)
	assert.Empty(t, tr.standaloneMatching(attemptInsert, "SET "+statusSet),
		"neither the attempt nor the status write is sent on its own")
}

func TestProcess_SuccessWritesTheAttemptAndCompletionInOneRoundTrip(t *testing.T) {
	pool := testpg.Pool(t)
	base, auth, tr := tracedHarness(t)
	sub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(sub.Close)

	seedJob(t, pool, "djproc_1rt_ok", sub.URL, 3, 0)
	code, out := callProcess(t, base, "djproc_1rt_ok", auth.Sign("djproc_1rt_ok"))

	assert.Equal(t, http.StatusOK, code)
	assert.Equal(t, true, out["ack"])
	status, attempts, _ := jobRow(t, pool, "djproc_1rt_ok")
	assert.Equal(t, "COMPLETED", status)
	assert.EqualValues(t, 1, attempts)
	assert.Equal(t, 1, attemptCount(t, pool, "djproc_1rt_ok"), "exactly one attempt row")
	assertOneRoundTrip(t, tr, "djproc_1rt_ok", "status = 'COMPLETED'")
}

func TestProcess_RetryableFailureWritesTheAttemptAndRetryInOneRoundTrip(t *testing.T) {
	pool := testpg.Pool(t)
	base, auth, tr := tracedHarness(t)
	sub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	t.Cleanup(sub.Close)

	seedJob(t, pool, "djproc_1rt500", sub.URL, 3, 0)
	code, out := callProcess(t, base, "djproc_1rt500", auth.Sign("djproc_1rt500"))

	assert.Equal(t, http.StatusOK, code)
	assert.Equal(t, true, out["ack"])
	status, attempts, scheduled := jobRow(t, pool, "djproc_1rt500")
	assert.Equal(t, "PENDING", status)
	assert.EqualValues(t, 1, attempts)
	require.NotNil(t, scheduled)
	assert.True(t, scheduled.After(time.Now()), "a retry is scheduled")
	assert.Equal(t, 1, attemptCount(t, pool, "djproc_1rt500"), "exactly one attempt row")
	assertOneRoundTrip(t, tr, "djproc_1rt500", "status = 'PENDING'")
}
