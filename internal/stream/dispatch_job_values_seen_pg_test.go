//go:build integration

package stream

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/dispatchjob"
)

type valuesRow struct {
	Code, Client, Subscription, Pool, Kind string
	Day                                    string
	// Version is the row's xmin and xmax: unchanged when the row was neither
	// rewritten nor locked.
	Version string
}

func valuesSeen(t *testing.T, pool *pgxpool.Pool) []valuesRow {
	t.Helper()
	rows, err := pool.Query(context.Background(),
		`SELECT code, client_id, subscription_id, dispatch_pool_id, kind, last_seen_on::text, xmin::text || '/' || xmax::text
		   FROM msg_dispatch_job_values_seen ORDER BY code, client_id, subscription_id, dispatch_pool_id, kind`)
	require.NoError(t, err)
	defer rows.Close()
	var out []valuesRow
	for rows.Next() {
		var r valuesRow
		require.NoError(t, rows.Scan(&r.Code, &r.Client, &r.Subscription, &r.Pool, &r.Kind, &r.Day, &r.Version))
		out = append(out, r)
	}
	require.NoError(t, rows.Err())
	return out
}

// putJob seeds an unprojected job in the write table.
func putJob(t *testing.T, pool *pgxpool.Pool, id, code string, client, sub, dpool *string, kind string, at time.Time) {
	t.Helper()
	_, err := pool.Exec(context.Background(),
		`INSERT INTO msg_dispatch_jobs (id, code, target_url, status, client_id, subscription_id, dispatch_pool_id, kind, created_at, updated_at)
		 VALUES ($1, $2, 'http://x', 'PENDING', $3, $4, $5, $6, $7, $7)`, id, code, client, sub, dpool, kind, at)
	require.NoError(t, err)
}

// touchJob makes the job due for projection again, as a status change does.
func touchJob(t *testing.T, pool *pgxpool.Pool, id string) {
	t.Helper()
	_, err := pool.Exec(context.Background(),
		`UPDATE msg_dispatch_jobs SET status = 'QUEUED', updated_at = now() + interval '1 second' WHERE id = $1`, id)
	require.NoError(t, err)
}

// sqlRecorder records every statement a pool sends.
type sqlRecorder struct {
	mu   sync.Mutex
	sqls []string
}

func (c *sqlRecorder) TraceQueryStart(ctx context.Context, _ *pgx.Conn, d pgx.TraceQueryStartData) context.Context {
	c.mu.Lock()
	c.sqls = append(c.sqls, d.SQL)
	c.mu.Unlock()
	return ctx
}
func (c *sqlRecorder) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

func (c *sqlRecorder) reset() {
	c.mu.Lock()
	c.sqls = nil
	c.mu.Unlock()
}

func (c *sqlRecorder) all() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.sqls...)
}

// seedValuesJobs seeds the headline's jobs: two clients, one job with none, two
// subscriptions, two pools, two kinds.
func seedValuesJobs(t *testing.T, pool *pgxpool.Pool, now time.Time) (acme, globex string) {
	t.Helper()
	acme, globex = "clt_vsacmeaaaaa01", "clt_vsglobexbbb01"
	putJob(t, pool, "0VSJOB0000001", "acme:shop:order:placed", &acme, new("sub_vsaaaaaaa001"), new("dpl_vspoolaaa001"), "EVENT", now)
	putJob(t, pool, "0VSJOB0000002", "acme:shop:order:placed", &acme, new("sub_vsaaaaaaa001"), new("dpl_vspoolaaa001"), "EVENT", now)
	putJob(t, pool, "0VSJOB0000003", "globex:crm:lead:created", &globex, new("sub_vsbbbbbbb001"), new("dpl_vspoolbbb001"), "EVENT", now)
	putJob(t, pool, "0VSJOB0000004", "platform:ops:sweep:run", nil, nil, nil, "TASK", now)
	return acme, globex
}

// Headline, through the real projection: the projector's batch records the
// combinations, and DistinctValues answers from them for an anchor and a caller
// confined to one client.
func TestDistinctValues_FromTheProjection(t *testing.T) {
	ctx := context.Background()
	pool := keyDB(t, "vs_head")
	acme, globex := seedValuesJobs(t, pool, time.Now().UTC())
	projectJobs(t, pool, nil)

	repo := dispatchjob.NewRepository(pool)
	since := time.Now().UTC().Add(-24 * time.Hour)
	values := func(scope *[]string, col string) []string {
		t.Helper()
		out, err := repo.DistinctValues(ctx, col, 200, scope, &since, nil)
		require.NoError(t, err)
		return out
	}

	assert.Equal(t, []string{"acme:shop:order:placed", "globex:crm:lead:created", "platform:ops:sweep:run"}, values(nil, "code"))
	assert.Equal(t, []string{acme, globex}, values(nil, "client_id"))
	assert.Equal(t, []string{"dpl_vspoolaaa001", "dpl_vspoolbbb001"}, values(nil, "dispatch_pool_id"))
	assert.Equal(t, []string{"sub_vsaaaaaaa001", "sub_vsbbbbbbb001"}, values(nil, "subscription_id"))
	assert.Equal(t, []string{"EVENT", "TASK"}, values(nil, "kind"))

	// A caller confined to one client gets that client's values plus the
	// no-client job's, and none of the other client's.
	mine := []string{acme}
	assert.Equal(t, []string{"acme:shop:order:placed", "platform:ops:sweep:run"}, values(&mine, "code"))
	assert.Equal(t, []string{acme}, values(&mine, "client_id"))
	assert.Equal(t, []string{"dpl_vspoolaaa001"}, values(&mine, "dispatch_pool_id"))
	assert.Equal(t, []string{"sub_vsaaaaaaa001"}, values(&mine, "subscription_id"))
	assert.Equal(t, []string{"EVENT", "TASK"}, values(&mine, "kind"))
	none := []string{}
	assert.Equal(t, []string{"platform:ops:sweep:run"}, values(&none, "code"), "no clients: only the no-client rows")
	assert.Empty(t, values(&none, "client_id"))
}

// since leaves out a value whose newest job is older than it; until is not
// applied.
func TestDistinctValues_SinceByDay(t *testing.T) {
	ctx := context.Background()
	pool := keyDB(t, "vs_since")
	now := time.Now().UTC()
	old := now.AddDate(0, 0, -10)
	putJob(t, pool, "0VSJOB0000011", "vsold:shop:order:placed", nil, nil, nil, "EVENT", old)
	putJob(t, pool, "0VSJOB0000012", "vsnew:shop:order:placed", nil, nil, nil, "EVENT", now)
	projectJobs(t, pool, nil)

	repo := dispatchjob.NewRepository(pool)
	week := now.AddDate(0, 0, -7)
	got, err := repo.DistinctValues(ctx, "code", 200, nil, &week, nil)
	require.NoError(t, err)
	assert.Equal(t, []string{"vsnew:shop:order:placed"}, got)

	month := now.AddDate(0, 0, -30)
	got, err = repo.DistinctValues(ctx, "code", 200, nil, &month, nil)
	require.NoError(t, err)
	assert.Equal(t, []string{"vsnew:shop:order:placed", "vsold:shop:order:placed"}, got)

	until := now.AddDate(0, 0, -20)
	got, err = repo.DistinctValues(ctx, "code", 200, nil, &month, &until)
	require.NoError(t, err)
	assert.Equal(t, []string{"vsnew:shop:order:placed", "vsold:shop:order:placed"}, got, "until is not applied")
}

// status answers with the seven canonical statuses and sends no statement; no
// other column's statement mentions msg_dispatch_jobs_read.
func TestDistinctValues_StatusSendsNothingAndLookupOnly(t *testing.T) {
	ctx := context.Background()
	base := keyDB(t, "vs_stmt")
	cfg := base.Config().Copy()
	rec := &sqlRecorder{}
	cfg.ConnConfig.Tracer = rec
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	require.NoError(t, err)
	t.Cleanup(pool.Close)
	seedValuesJobs(t, base, time.Now().UTC())
	projectJobs(t, base, nil)

	repo := dispatchjob.NewRepository(pool)
	since := time.Now().UTC().Add(-24 * time.Hour)

	rec.reset()
	got, err := repo.DistinctValues(ctx, "status", 200, nil, &since, nil)
	require.NoError(t, err)
	assert.Equal(t, []string{"CANCELLED", "COMPLETED", "EXPIRED", "FAILED", "PENDING", "PROCESSING", "QUEUED"}, got)
	assert.Empty(t, rec.all(), "status sends no statement")

	for _, col := range []string{"code", "client_id", "dispatch_pool_id", "subscription_id", "kind"} {
		rec.reset()
		scope := []string{"clt_vsacmeaaaaa01"}
		for _, sc := range []*[]string{nil, &scope} {
			_, err := repo.DistinctValues(ctx, col, 200, sc, &since, &since)
			require.NoError(t, err, col)
		}
		sqls := rec.all()
		require.NotEmpty(t, sqls, col)
		for _, q := range sqls {
			assert.NotContains(t, q, "msg_dispatch_jobs_read", col)
			assert.True(t, strings.Contains(q, "msg_dispatch_job_values_seen"), col)
		}
	}
}

// Projecting the same jobs again (a status change) writes nothing to the
// lookup and locks none of its rows; a job on a later day moves the day
// forward once, and an older job never moves it back.
func TestDispatchJobProjection_RecordsValuesSeen(t *testing.T) {
	ctx := context.Background()
	pool := keyDB(t, "vs_proj")
	now := time.Now().UTC()
	seedValuesJobs(t, pool, now)
	projectJobs(t, pool, nil)

	first := valuesSeen(t, pool)
	require.Len(t, first, 3, "one row per combination")
	today := now.Format(time.DateOnly)
	for _, r := range first {
		assert.Equal(t, today, r.Day)
	}
	assert.Equal(t, "", first[2].Client, "no client is ''")
	assert.Equal(t, "TASK", first[2].Kind)

	// A status change of every job: re-projected, nothing recorded.
	for _, id := range []string{"0VSJOB0000001", "0VSJOB0000002", "0VSJOB0000003", "0VSJOB0000004"} {
		touchJob(t, pool, id)
	}
	projectJobs(t, pool, nil)
	assert.Equal(t, first, valuesSeen(t, pool), "a combination already seen that day is neither rewritten nor locked")
	var status string
	require.NoError(t, pool.QueryRow(ctx, `SELECT status FROM msg_dispatch_jobs_read WHERE id = '0VSJOB0000001'`).Scan(&status))
	assert.Equal(t, "QUEUED", status, "the read rows were projected again")

	// An older job of an existing combination: the day does not move back.
	older := now.AddDate(0, 0, -3)
	putJob(t, pool, "0VSJOB0000005", "acme:shop:order:placed", new("clt_vsacmeaaaaa01"), new("sub_vsaaaaaaa001"), new("dpl_vspoolaaa001"), "EVENT", older)
	projectJobs(t, pool, nil)
	assert.Equal(t, first, valuesSeen(t, pool), "an older job never moves the day back")

	// A combination last seen on an earlier day moves forward once, and a new
	// combination arrives beside it.
	_, err := pool.Exec(ctx, `UPDATE msg_dispatch_job_values_seen SET last_seen_on = last_seen_on - 2 WHERE code = 'globex:crm:lead:created'`)
	require.NoError(t, err)
	putJob(t, pool, "0VSJOB0000006", "globex:crm:lead:created", new("clt_vsglobexbbb01"), new("sub_vsbbbbbbb001"), new("dpl_vspoolbbb001"), "EVENT", now)
	putJob(t, pool, "0VSJOB0000007", "acme:shop:invoice:raised", nil, nil, nil, "EVENT", now)
	projectJobs(t, pool, nil)
	after := valuesSeen(t, pool)
	require.Len(t, after, 4)
	assert.Equal(t, "acme:shop:invoice:raised", after[0].Code)
	assert.Equal(t, today, after[0].Day)
	assert.Equal(t, first[0], after[1], "the untouched combination is untouched")
	assert.Equal(t, "globex:crm:lead:created", after[2].Code)
	assert.Equal(t, today, after[2].Day, "seen again: the day moves forward")
	assert.Equal(t, first[2], after[3])
}

// The partition manager prunes the combinations whose jobs have all been
// dropped: those last seen before the oldest month it keeps of
// msg_dispatch_jobs_read.
func TestPartitionManager_PrunesDispatchJobValuesSeen(t *testing.T) {
	ctx := context.Background()
	pool := keyDB(t, "pm_vs")
	now := time.Now().UTC()
	floor := EventTypesSeenFloor(now, 90)
	for code, day := range map[string]time.Time{
		"seen:a:b:gone":    floor.AddDate(0, 0, -1),
		"seen:a:b:edge":    floor,
		"seen:a:b:current": now,
	} {
		_, err := pool.Exec(ctx, `INSERT INTO msg_dispatch_job_values_seen (code, kind, last_seen_on) VALUES ($1, 'EVENT', $2)`, code, day)
		require.NoError(t, err)
	}

	_, _, err := NewPartitionManager(pool).pass(ctx)
	require.NoError(t, err)

	var left []string
	for _, r := range valuesSeen(t, pool) {
		left = append(left, r.Code)
	}
	assert.Equal(t, []string{"seen:a:b:current", "seen:a:b:edge"}, left)
}
