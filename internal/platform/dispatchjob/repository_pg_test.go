//go:build integration

package dispatchjob_test

import (
	"context"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/flowcatalyst/flowcatalyst-go/internal/common"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/dispatchjob"
	"github.com/flowcatalyst/flowcatalyst-go/internal/testpg"
	"github.com/flowcatalyst/flowcatalyst-go/internal/tsid"
)

func TestMain(m *testing.M) { testpg.RunMain(m) }

// TestFindWithFilters_TenantScoping pins the SQL-side AccessibleClientIDs
// enforcement on the dispatch-job list — same contract as the event repo: a
// non-anchor's caller-controlled clientId filters narrow within its own
// tenants (plus platform-scoped rows), never across.
func TestFindWithFilters_TenantScoping(t *testing.T) {
	ctx := context.Background()
	pool := testpg.Pool(t)
	repo := dispatchjob.NewRepository(pool)

	const (
		code    = "scopetest:jobs:list" // unique code so assertions see only our rows
		clientA = "clt_scopejob0001"
		clientB = "clt_scopejob0002"
	)
	// FindWithFilters reads the msg_dispatch_jobs_read projection, so seed
	// there directly (the projector isn't running in this unit test). The
	// projection has fewer column defaults than the write table, so the
	// NOT NULL columns are supplied explicitly.
	seed := func(id string, clientID *string) {
		t.Helper()
		_, err := pool.Exec(ctx,
			`INSERT INTO msg_dispatch_jobs_read
			     (id, code, target_url, client_id, kind, protocol, mode, status, max_retries, updated_at)
			 VALUES ($1, $2, 'http://example.invalid/hook', $3,
			         'EVENT', 'HTTP_WEBHOOK', 'IMMEDIATE', 'PENDING', 3, NOW())`,
			id, code, clientID)
		require.NoError(t, err)
	}
	a, b := clientA, clientB
	seed("djscopetest01", &a)  // tenant A
	seed("djscopetest02", &b)  // tenant B
	seed("djscopetest03", nil) // platform-scoped

	ids := func(rows []dispatchjob.DispatchJob) []string {
		out := make([]string, 0, len(rows))
		for i := range rows {
			out = append(out, rows[i].ID)
		}
		return out
	}

	// Anchor (no scoping): all three.
	rows, err := repo.FindWithFilters(ctx, dispatchjob.FilterParams{Codes: []string{code}})
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{"djscopetest01", "djscopetest02", "djscopetest03"}, ids(rows))

	// Non-anchor with access to A: own tenant + platform-scoped, never B.
	accessible := []string{clientA}
	rows, err = repo.FindWithFilters(ctx, dispatchjob.FilterParams{
		Codes: []string{code}, AccessibleClientIDs: &accessible,
	})
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{"djscopetest01", "djscopetest03"}, ids(rows))

	// The attack shape: explicit filter for the OTHER tenant yields nothing.
	rows, err = repo.FindWithFilters(ctx, dispatchjob.FilterParams{
		Codes: []string{code}, ClientIDs: []string{clientB}, AccessibleClientIDs: &accessible,
	})
	require.NoError(t, err)
	assert.Empty(t, ids(rows), "cross-tenant filter must not leak another tenant's jobs")
}

// TestFindWithFilters_CursorPages pins the keyset cursor: pages of the
// (created_at, id) order neither skip nor repeat a row, ties at the same
// instant included, in both directions.
func TestFindWithFilters_CursorPages(t *testing.T) {
	ctx := context.Background()
	pool := testpg.Pool(t)
	repo := dispatchjob.NewRepository(pool)

	const code = "cursortest:jobs:list"
	// a partition always exists for the current month; a fixed date falls out of the window
	base := time.Now().UTC().Truncate(time.Second)
	// Seven jobs; djcur02..04 share one instant (the tie the id breaks).
	at := []time.Duration{0, time.Second, 2 * time.Second, 2 * time.Second, 2 * time.Second, 3 * time.Second, 4 * time.Second}
	var want []string
	for i, d := range at {
		id := fmt.Sprintf("djcur%02d", i)
		_, err := pool.Exec(ctx,
			`INSERT INTO msg_dispatch_jobs_read
			     (id, code, target_url, kind, protocol, mode, status, max_retries, created_at, updated_at)
			 VALUES ($1, $2, 'http://example.invalid/hook', 'EVENT', 'HTTP_WEBHOOK', 'IMMEDIATE', 'PENDING', 3, $3, NOW())`,
			id, code, base.Add(d))
		require.NoError(t, err)
		want = append(want, id)
	}

	walk := func(asc bool) []string {
		var got []string
		var cur *dispatchjob.ListCursor
		for range 10 {
			rows, err := repo.FindWithFilters(ctx, dispatchjob.FilterParams{Codes: []string{code}, Limit: 2, SortAscending: asc, Cursor: cur})
			require.NoError(t, err)
			if len(rows) == 0 {
				return got
			}
			for i := range rows {
				got = append(got, rows[i].ID)
			}
			last := rows[len(rows)-1]
			cur = &dispatchjob.ListCursor{CreatedAt: last.CreatedAt, ID: last.ID}
		}
		t.Fatal("cursor walk did not end")
		return nil
	}

	assert.Equal(t, want, walk(true), "oldest first")
	desc := slices.Clone(want)
	slices.Reverse(desc)
	assert.Equal(t, desc, walk(false), "newest first")
}

// ── X-06: strict enum reads on msg_dispatch_jobs ──────────────────────────
//
// These pin migration 052's four converted parsers (common.ParseDispatchStatus,
// dispatchjob.ParseKind, dispatchjob.ParseRetryStrategy, dispatchjob.ParseErrorType):
// a row whose status/kind/retry_strategy/error_type column holds a value outside
// the known constants must fail the read with a distinct CORRUPT_* error, never
// round-trip that literal string and never silently coerce to a default (PENDING /
// EVENT / exponential / UNKNOWN respectively — the pre-X-06 defaults).

// TestFindByID_CorruptStatusFailsLoudly is the read-boundary pin for status.
func TestFindByID_CorruptStatusFailsLoudly(t *testing.T) {
	ctx := context.Background()
	pool := testpg.Pool(t)
	repo := dispatchjob.NewRepository(pool)

	id := tsid.GenerateUntyped()
	testpg.WithConstraintDropped(t, pool, "msg_dispatch_jobs", "chk_msg_dispatch_jobs_status", func() {
		_, err := pool.Exec(ctx,
			`INSERT INTO msg_dispatch_jobs (id, code, target_url, status)
			 VALUES ($1, 'corrupt:status', 'http://example.invalid/hook', 'NOT_A_REAL_STATUS')`, id)
		require.NoError(t, err)
		t.Cleanup(func() {
			_, _ = pool.Exec(context.Background(), `DELETE FROM msg_dispatch_jobs WHERE id = $1`, id)
		})
	})

	j, err := repo.FindByID(ctx, id)
	require.Error(t, err, "a corrupt status must fail the read, not round-trip it or default to PENDING")
	assert.Nil(t, j)
	assert.Contains(t, err.Error(), "CORRUPT_DISPATCH_JOB_STATUS")
}

// TestFindByID_CorruptKindFailsLoudly is the read-boundary pin for kind.
func TestFindByID_CorruptKindFailsLoudly(t *testing.T) {
	ctx := context.Background()
	pool := testpg.Pool(t)
	repo := dispatchjob.NewRepository(pool)

	id := tsid.GenerateUntyped()
	testpg.WithConstraintDropped(t, pool, "msg_dispatch_jobs", "chk_msg_dispatch_jobs_kind", func() {
		_, err := pool.Exec(ctx,
			`INSERT INTO msg_dispatch_jobs (id, code, target_url, kind)
			 VALUES ($1, 'corrupt:kind', 'http://example.invalid/hook', 'NOT_A_REAL_KIND')`, id)
		require.NoError(t, err)
		t.Cleanup(func() {
			_, _ = pool.Exec(context.Background(), `DELETE FROM msg_dispatch_jobs WHERE id = $1`, id)
		})
	})

	j, err := repo.FindByID(ctx, id)
	require.Error(t, err, "a corrupt kind must fail the read, not round-trip it or default to EVENT")
	assert.Nil(t, j)
	assert.Contains(t, err.Error(), "CORRUPT_DISPATCH_JOB_KIND")
}

// TestFindByID_CorruptRetryStrategyFailsLoudly is the read-boundary pin for
// retry_strategy (nullable — NULL must keep defaulting to exponential; only
// an explicit unrecognised value is corrupt).
func TestFindByID_CorruptRetryStrategyFailsLoudly(t *testing.T) {
	ctx := context.Background()
	pool := testpg.Pool(t)
	repo := dispatchjob.NewRepository(pool)

	id := tsid.GenerateUntyped()
	testpg.WithConstraintDropped(t, pool, "msg_dispatch_jobs", "chk_msg_dispatch_jobs_retry_strategy", func() {
		_, err := pool.Exec(ctx,
			`INSERT INTO msg_dispatch_jobs (id, code, target_url, retry_strategy)
			 VALUES ($1, 'corrupt:retrystrategy', 'http://example.invalid/hook', 'NOT_A_REAL_STRATEGY')`, id)
		require.NoError(t, err)
		t.Cleanup(func() {
			_, _ = pool.Exec(context.Background(), `DELETE FROM msg_dispatch_jobs WHERE id = $1`, id)
		})
	})

	j, err := repo.FindByID(ctx, id)
	require.Error(t, err, "a corrupt retry_strategy must fail the read, not round-trip it or default to exponential")
	assert.Nil(t, j)
	assert.Contains(t, err.Error(), "CORRUPT_DISPATCH_JOB_RETRY_STRATEGY")
}

// TestFindByID_LegacyErrorStatusReadable pins the other half of the ruling:
// 'ERROR' is a known legacy alias (dispatchjob.GroupHoldersSQL still
// matches it, and migration 052's CHECK constraint admits it), so a row
// holding it is NOT corrupt — it reads back as common.DispatchFailed. No
// constraint-drop needed: 'ERROR' is an allowed value, an ordinary write.
func TestFindByID_LegacyErrorStatusReadable(t *testing.T) {
	ctx := context.Background()
	pool := testpg.Pool(t)
	repo := dispatchjob.NewRepository(pool)

	id := tsid.GenerateUntyped()
	_, err := pool.Exec(ctx,
		`INSERT INTO msg_dispatch_jobs (id, code, target_url, status)
		 VALUES ($1, 'legacy:error:status', 'http://example.invalid/hook', 'ERROR')`, id)
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM msg_dispatch_jobs WHERE id = $1`, id)
	})

	j, err := repo.FindByID(ctx, id)
	require.NoError(t, err, "the legacy ERROR status must read cleanly, not be treated as corrupt")
	require.NotNil(t, j)
	assert.Equal(t, common.DispatchFailed, j.Status)
}

// TestFindWithFilters_CorruptStatusFailsTheWholeList pins the ruling's list
// semantics explicitly on the msg_dispatch_jobs_read projection FindWithFilters
// reads: "a list containing the row fails too" — one bad row must not be
// silently skipped or coerced while the rest of the list is returned
// successfully.
func TestFindWithFilters_CorruptStatusFailsTheWholeList(t *testing.T) {
	ctx := context.Background()
	pool := testpg.Pool(t)
	repo := dispatchjob.NewRepository(pool)

	const code = "corrupt:list:status"
	goodID := tsid.GenerateUntyped()
	badID := tsid.GenerateUntyped()

	_, err := pool.Exec(ctx,
		`INSERT INTO msg_dispatch_jobs_read
		     (id, code, target_url, kind, protocol, mode, status, max_retries, updated_at)
		 VALUES ($1, $2, 'http://example.invalid/hook', 'EVENT', 'HTTP_WEBHOOK', 'IMMEDIATE', 'PENDING', 3, NOW())`,
		goodID, code)
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM msg_dispatch_jobs_read WHERE id = $1`, goodID)
	})

	testpg.WithConstraintDropped(t, pool, "msg_dispatch_jobs_read", "chk_msg_dispatch_jobs_read_status", func() {
		_, err := pool.Exec(ctx,
			`INSERT INTO msg_dispatch_jobs_read
			     (id, code, target_url, kind, protocol, mode, status, max_retries, updated_at)
			 VALUES ($1, $2, 'http://example.invalid/hook', 'EVENT', 'HTTP_WEBHOOK', 'IMMEDIATE', 'NOT_A_REAL_STATUS', 3, NOW())`,
			badID, code)
		require.NoError(t, err)
		t.Cleanup(func() {
			_, _ = pool.Exec(context.Background(), `DELETE FROM msg_dispatch_jobs_read WHERE id = $1`, badID)
		})
	})

	rows, err := repo.FindWithFilters(ctx, dispatchjob.FilterParams{Codes: []string{code}})
	require.Error(t, err, "the list read must fail, not silently drop the bad row")
	assert.Nil(t, rows)
	assert.Contains(t, err.Error(), "CORRUPT_DISPATCH_JOB_STATUS")
}

// TestClaimForDelivery_WinsOnceThenLoses pins the atomic-claim contract that
// backs the dispatch-processing duplicate-delivery fix: a PENDING row is
// claimable exactly once. The second call — same job, no status change in
// between — must observe it already flipped to PROCESSING and report false,
// never claim it a second time.
func TestClaimForDelivery_WinsOnceThenLoses(t *testing.T) {
	ctx := context.Background()
	pool := testpg.Pool(t)
	repo := dispatchjob.NewRepository(pool)

	id := tsid.GenerateUntyped()
	_, err := pool.Exec(ctx,
		`INSERT INTO msg_dispatch_jobs (id, code, target_url, status)
		 VALUES ($1, 'claim:test:pending', 'http://example.invalid/hook', 'PENDING')`, id)
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM msg_dispatch_jobs WHERE id = $1`, id)
	})

	job, err := repo.FindByID(ctx, id)
	require.NoError(t, err)
	require.NotNil(t, job)

	won, err := repo.ClaimForDelivery(ctx, id, job.CreatedAt)
	require.NoError(t, err)
	assert.True(t, won, "first claim on a PENDING row must win")

	// Second, immediate call against the same (unchanged) row: the first
	// claim already flipped status to PROCESSING, so this one must lose.
	won, err = repo.ClaimForDelivery(ctx, id, job.CreatedAt)
	require.NoError(t, err)
	assert.False(t, won, "a row already claimed for delivery must not be claimable again")

	// The winning claim actually flipped status + stamped last_attempt_at —
	// not just returned true without writing anything.
	after, err := repo.FindByID(ctx, id)
	require.NoError(t, err)
	require.NotNil(t, after)
	assert.Equal(t, common.DispatchProcessing, after.Status, "a won claim must flip status to PROCESSING")
	require.NotNil(t, after.LastAttemptAt, "a won claim must stamp last_attempt_at")
}

// TestClaimForDelivery_TerminalRowNotClaimable pins the other claimability
// boundary: a row that has already finished (COMPLETED) must never be
// claimed for another delivery, even though nothing else is "in flight" for
// it — the claim is a positive PENDING/QUEUED allow-list, not merely a
// not-PROCESSING check.
func TestClaimForDelivery_TerminalRowNotClaimable(t *testing.T) {
	ctx := context.Background()
	pool := testpg.Pool(t)
	repo := dispatchjob.NewRepository(pool)

	id := tsid.GenerateUntyped()
	_, err := pool.Exec(ctx,
		`INSERT INTO msg_dispatch_jobs (id, code, target_url, status)
		 VALUES ($1, 'claim:test:completed', 'http://example.invalid/hook', 'COMPLETED')`, id)
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM msg_dispatch_jobs WHERE id = $1`, id)
	})

	job, err := repo.FindByID(ctx, id)
	require.NoError(t, err)
	require.NotNil(t, job)

	won, err := repo.ClaimForDelivery(ctx, id, job.CreatedAt)
	require.NoError(t, err)
	assert.False(t, won, "a COMPLETED row must never be claimable for delivery")
}

// TestAttemptsByJob_CorruptErrorTypeFailsLoudly pins the read-boundary
// conversion for dispatchjob.ParseErrorType, applied inside
// Repository.AttemptsByJob: an unrecognised error_type on one attempt fails
// the whole attempts list for that job, never silently coerces to UNKNOWN.
func TestAttemptsByJob_CorruptErrorTypeFailsLoudly(t *testing.T) {
	ctx := context.Background()
	pool := testpg.Pool(t)
	repo := dispatchjob.NewRepository(pool)

	jobID := tsid.GenerateUntyped()
	_, err := pool.Exec(ctx,
		`INSERT INTO msg_dispatch_jobs (id, code, target_url) VALUES ($1, 'corrupt:attempt:errtype', 'http://example.invalid/hook')`, jobID)
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM msg_dispatch_jobs WHERE id = $1`, jobID)
	})

	attemptID := tsid.GenerateUntyped()
	testpg.WithConstraintDropped(t, pool, "msg_dispatch_job_attempts", "chk_msg_dispatch_job_attempts_error_type", func() {
		_, err := pool.Exec(ctx,
			`INSERT INTO msg_dispatch_job_attempts (id, dispatch_job_id, attempt_number, status, error_type)
			 VALUES ($1, $2, 1, 'FAILURE', 'NOT_A_REAL_ERRTYPE')`, attemptID, jobID)
		require.NoError(t, err)
		t.Cleanup(func() {
			_, _ = pool.Exec(context.Background(), `DELETE FROM msg_dispatch_job_attempts WHERE id = $1`, attemptID)
		})
	})

	attempts, err := repo.AttemptsByJob(ctx, jobID)
	require.Error(t, err, "a corrupt error_type must fail the whole attempts read, not silently coerce to UNKNOWN")
	assert.Nil(t, attempts)
	assert.Contains(t, err.Error(), "CORRUPT_DISPATCH_JOB_ATTEMPT_ERROR_TYPE")
}
