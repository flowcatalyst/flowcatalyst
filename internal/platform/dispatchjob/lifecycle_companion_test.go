package dispatchjob_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/dispatchjob"
)

// These tests pin how a transition sent with a companion (Lifecycle.Alongside)
// reads the outcome of its one batch, with no database: which errors mean "the
// server rejected the batch, nothing was committed, write the two separately"
// and which mean "the outcome is unknown, send nothing more". The
// Postgres-backed tests (lifecycle_companion_pg_test.go) show the same
// mechanism against real batches.

const companionSQL = "INSERT INTO companion_probe (x) VALUES ($1)"

// fakeExecutor records every statement the lifecycle sends, in order.
type fakeExecutor struct {
	calls     []string // "batch", "exec:<sql>", "query:<sql>"
	batches   []*pgx.Batch
	results   *fakeBatchResults
	execErr   error   // what the first standalone Exec returns (or all when execErrs is empty)
	execErrs  []error // optional per-call errors for sequential standalone Exec calls
	execCalls int
	queryErr  error    // what a standalone Query returns
	queryIDs  []string // optional ids yielded by a standalone Query
}

func (f *fakeExecutor) Exec(_ context.Context, sql string, _ ...any) (pgconn.CommandTag, error) {
	f.calls = append(f.calls, "exec:"+sql)
	idx := f.execCalls
	f.execCalls++
	if idx < len(f.execErrs) {
		return pgconn.CommandTag{}, f.execErrs[idx]
	}
	return pgconn.CommandTag{}, f.execErr
}

func (f *fakeExecutor) Query(_ context.Context, sql string, _ ...any) (pgx.Rows, error) {
	f.calls = append(f.calls, "query:"+sql)
	if f.queryErr != nil {
		return nil, f.queryErr
	}
	if len(f.queryIDs) > 0 {
		return &stringRows{ids: f.queryIDs}, nil
	}
	return &emptyRows{}, nil
}

func (f *fakeExecutor) SendBatch(_ context.Context, b *pgx.Batch) pgx.BatchResults {
	f.calls = append(f.calls, "batch")
	f.batches = append(f.batches, b)
	return f.results
}

// fakeBatchResults answers the companion's read (first Exec), the transition's
// read (second Exec or Query) and Close with the configured errors.
type fakeBatchResults struct {
	execErr, secondErr, closeErr error
	ids                          []string
	execCalls                    int
	closed                       int
}

func (b *fakeBatchResults) Exec() (pgconn.CommandTag, error) {
	n := b.execCalls
	b.execCalls++
	if n == 0 {
		return pgconn.CommandTag{}, b.execErr
	}
	return pgconn.CommandTag{}, b.secondErr
}

func (b *fakeBatchResults) Query() (pgx.Rows, error) {
	if b.secondErr != nil {
		return &emptyRows{err: b.secondErr}, b.secondErr
	}
	if len(b.ids) > 0 {
		return &stringRows{ids: b.ids}, nil
	}
	return &emptyRows{}, nil
}

func (b *fakeBatchResults) QueryRow() pgx.Row { panic("QueryRow is not used by the lifecycle") }

func (b *fakeBatchResults) Tx() pgx.Tx { return nil }

func (b *fakeBatchResults) Close() error {
	b.closed++
	return b.closeErr
}

// emptyRows is a result with no rows (a refused transition).
type emptyRows struct{ err error }

func (r *emptyRows) Close()                                       {}
func (r *emptyRows) Err() error                                   { return r.err }
func (r *emptyRows) CommandTag() pgconn.CommandTag                { return pgconn.CommandTag{} }
func (r *emptyRows) FieldDescriptions() []pgconn.FieldDescription { return nil }
func (r *emptyRows) Next() bool                                   { return false }
func (r *emptyRows) Scan(...any) error                            { return errors.New("no row") }
func (r *emptyRows) Values() ([]any, error)                       { return nil, errors.New("no row") }
func (r *emptyRows) RawValues() [][]byte                          { return nil }
func (r *emptyRows) Conn() *pgx.Conn                              { return nil }
func (r *emptyRows) TypeMap() *pgtype.Map                         { return nil }

func complete(ex dispatchjob.Executor) error {
	_, err := dispatchjob.NewLifecycle(ex).Alongside("probe row", companionSQL, 1).
		Complete(context.Background(), "job1", time.Now().UTC(), 5)
	return err
}

func TestCompanion_SentInOneBatchBeforeTheTransition(t *testing.T) {
	ex := &fakeExecutor{results: &fakeBatchResults{}}

	require.NoError(t, complete(ex))

	assert.Equal(t, []string{"batch"}, ex.calls, "one round trip, nothing sent alone")
	require.Len(t, ex.batches, 1)
	q := ex.batches[0].QueuedQueries
	require.Len(t, q, 2)
	assert.Equal(t, companionSQL, q[0].SQL, "the companion first")
	assert.Equal(t, []any{1}, q[0].Arguments)
	assert.True(t, strings.HasPrefix(q[1].SQL, "UPDATE msg_dispatch_jobs j SET status = 'COMPLETED'"), q[1].SQL)
	assert.Equal(t, 1, ex.results.closed, "the batch is closed")
}

func TestCompanion_UnknownOutcomeReturnsTheErrorAndSendsNothingMore(t *testing.T) {
	for name, res := range map[string]*fakeBatchResults{
		"first read":  {execErr: io.ErrUnexpectedEOF, secondErr: io.ErrUnexpectedEOF, closeErr: io.ErrUnexpectedEOF},
		"second read": {secondErr: io.ErrUnexpectedEOF, closeErr: io.ErrUnexpectedEOF},
		"close":       {closeErr: context.DeadlineExceeded},
	} {
		t.Run(name, func(t *testing.T) {
			ex := &fakeExecutor{results: res}

			err := complete(ex)

			require.Error(t, err)
			assert.True(t, errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, context.DeadlineExceeded), err)
			assert.Equal(t, []string{"batch"}, ex.calls,
				"a batch that may have committed is not re-run: one SendBatch, no Exec, no Query")
			assert.Equal(t, 1, res.closed, "the batch is closed")
		})
	}
}

func TestCompanion_ServerRejectionWritesTheTwoSeparately(t *testing.T) {
	rejected := &pgconn.PgError{Code: "23502", Message: "null value in column violates not-null constraint"}
	for name, res := range map[string]*fakeBatchResults{
		"first read":  {execErr: rejected, secondErr: rejected, closeErr: rejected},
		"second read": {secondErr: rejected, closeErr: rejected},
		"close only":  {closeErr: rejected},
		// pgx wraps a failed prepare (ErrPreprocessingBatch); the PgError is
		// found through the wrapping.
		"wrapped": {execErr: fmt.Errorf("error preprocessing batch (prepare): %w", rejected)},
		"after a non-server error": {
			execErr: io.ErrUnexpectedEOF, secondErr: rejected,
		},
	} {
		t.Run(name, func(t *testing.T) {
			standalone := errors.New("transition written alone: its own outcome")
			ex := &fakeExecutor{
				results:  res,
				execErrs: []error{errors.New("companion written alone: rejected again"), standalone},
			}

			err := complete(ex)

			require.Len(t, ex.calls, 3, "%v", ex.calls)
			assert.Equal(t, "batch", ex.calls[0])
			assert.Equal(t, "exec:"+companionSQL, ex.calls[1], "the companion alone, first")
			assert.True(t, strings.HasPrefix(ex.calls[2], "exec:UPDATE msg_dispatch_jobs j SET status = 'COMPLETED'"),
				"then the transition alone, though the companion failed again: %s", ex.calls[2])
			assert.Same(t, standalone, err, "the transition's own result is returned")
			assert.Equal(t, 1, res.closed, "the batch is closed before anything else is sent")
		})
	}
}

func TestCompanion_ServerRejectionThenTransitionAppliedAloneReturnsNoError(t *testing.T) {
	rejected := &pgconn.PgError{Code: "23505", Message: "duplicate key"}
	ex := &fakeExecutor{results: &fakeBatchResults{execErr: rejected, secondErr: rejected, closeErr: rejected}}

	require.NoError(t, complete(ex), "the companion is best-effort; the transition alone succeeded")
	assert.Len(t, ex.calls, 3)
}

func TestLifecycleWithoutCompanionSendsTheTransitionAlone(t *testing.T) {
	ex := &fakeExecutor{}

	_, err := dispatchjob.NewLifecycle(ex).Complete(context.Background(), "job1", time.Now().UTC(), 5)

	require.NoError(t, err)
	require.Len(t, ex.calls, 1)
	assert.True(t, strings.HasPrefix(ex.calls[0], "exec:UPDATE msg_dispatch_jobs"), ex.calls[0])
}

func TestAlongsideLeavesTheOriginalLifecycleWithoutCompanion(t *testing.T) {
	ex := &fakeExecutor{results: &fakeBatchResults{}}
	base := dispatchjob.NewLifecycle(ex)
	_ = base.Alongside("probe row", companionSQL, 1)

	_, err := base.Complete(context.Background(), "job1", time.Now().UTC(), 5)

	require.NoError(t, err)
	require.Len(t, ex.calls, 1)
	assert.True(t, strings.HasPrefix(ex.calls[0], "exec:"), "the original sends no batch: %s", ex.calls[0])
}

// stringRows yields one string column per row, for RETURNING j.id tests.
type stringRows struct {
	ids []string
	idx int
}

func (r *stringRows) Close()                                       {}
func (r *stringRows) Err() error                                   { return nil }
func (r *stringRows) CommandTag() pgconn.CommandTag                { return pgconn.CommandTag{} }
func (r *stringRows) FieldDescriptions() []pgconn.FieldDescription { return nil }
func (r *stringRows) Next() bool {
	if r.idx >= len(r.ids) {
		return false
	}
	r.idx++
	return true
}

func (r *stringRows) Scan(dest ...any) error {
	if r.idx == 0 || r.idx > len(r.ids) || len(dest) != 1 {
		return errors.New("bad scan")
	}
	*dest[0].(*string) = r.ids[r.idx-1]
	return nil
}

func (r *stringRows) Values() ([]any, error) {
	if r.idx == 0 || r.idx > len(r.ids) {
		return nil, errors.New("no row")
	}
	return []any{r.ids[r.idx-1]}, nil
}
func (r *stringRows) RawValues() [][]byte { return nil }
func (r *stringRows) Conn() *pgx.Conn     { return nil }
func (r *stringRows) TypeMap() *pgtype.Map {
	return nil
}

func TestCompanion_RunIDsTransitions(t *testing.T) {
	runCases := []struct {
		name      string
		invoke    func(l *dispatchjob.Lifecycle) ([]string, error)
		sqlSubstr string
	}{
		{
			name: "SettleAcked",
			invoke: func(l *dispatchjob.Lifecycle) ([]string, error) {
				return l.SettleAcked(context.Background(), []string{"j1", "j2"}, "settled")
			},
			sqlSubstr: "RETURNING j.id",
		},
		{
			name: "SweepStranded",
			invoke: func(l *dispatchjob.Lifecycle) ([]string, error) {
				return l.SweepStranded(context.Background(), time.Now().UTC(), "reaper")
			},
			sqlSubstr: "RETURNING j.id",
		},
	}

	for _, tc := range runCases {
		t.Run(tc.name+"/sent in one batch", func(t *testing.T) {
			ex := &fakeExecutor{results: &fakeBatchResults{ids: []string{"j1", "j2"}}}
			got, err := tc.invoke(dispatchjob.NewLifecycle(ex).Alongside("probe row", companionSQL, 1))
			require.NoError(t, err)
			assert.Equal(t, []string{"j1", "j2"}, got)
			assert.Equal(t, []string{"batch"}, ex.calls)
			require.Len(t, ex.batches, 1)
			q := ex.batches[0].QueuedQueries
			require.Len(t, q, 2)
			assert.Equal(t, companionSQL, q[0].SQL)
			assert.Contains(t, q[1].SQL, tc.sqlSubstr)
			assert.Equal(t, 1, ex.results.closed)
		})

		t.Run(tc.name+"/unknown outcome does not retry", func(t *testing.T) {
			res := &fakeBatchResults{secondErr: io.ErrUnexpectedEOF, closeErr: io.ErrUnexpectedEOF}
			ex := &fakeExecutor{results: res}
			got, err := tc.invoke(dispatchjob.NewLifecycle(ex).Alongside("probe row", companionSQL, 1))
			require.Error(t, err)
			assert.Nil(t, got)
			assert.True(t, errors.Is(err, io.ErrUnexpectedEOF))
			assert.Equal(t, []string{"batch"}, ex.calls)
			assert.Equal(t, 1, res.closed)
		})

		t.Run(tc.name+"/server rejection falls back to separate writes", func(t *testing.T) {
			rejected := &pgconn.PgError{Code: "23502", Message: "not-null violation"}
			res := &fakeBatchResults{execErr: rejected, secondErr: rejected, closeErr: rejected}
			ex := &fakeExecutor{
				results:  res,
				execErr:  errors.New("companion failed again"),
				queryIDs: []string{"j1"},
			}
			got, err := tc.invoke(dispatchjob.NewLifecycle(ex).Alongside("probe row", companionSQL, 1))
			require.NoError(t, err)
			assert.Equal(t, []string{"j1"}, got)
			require.Len(t, ex.calls, 3)
			assert.Equal(t, "batch", ex.calls[0])
			assert.Equal(t, "exec:"+companionSQL, ex.calls[1])
			assert.True(t, strings.HasPrefix(ex.calls[2], "query:"), ex.calls[2])
			assert.Equal(t, 1, res.closed)
		})
	}
}
