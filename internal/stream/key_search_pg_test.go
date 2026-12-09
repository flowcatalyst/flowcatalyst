//go:build integration

package stream

import (
	"context"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/dispatchjob"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/event"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/searchkey"
	skops "github.com/flowcatalyst/flowcatalyst-go/internal/platform/searchkey/operations"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/platformsink"
	"github.com/flowcatalyst/flowcatalyst-go/internal/testpg"
	"github.com/flowcatalyst/go-sdk/usecase"
	"github.com/flowcatalyst/go-sdk/usecaseop"
	"github.com/flowcatalyst/go-sdk/usecasepgx"
)

var keyEventSeq atomic.Int64

// keyDB is a fresh migrated database with the monthly partitions of the last 70
// days on every table a key search touches (a test seeds a record 60 days old).
func keyDB(t *testing.T, name string) *pgxpool.Pool {
	t.Helper()
	pool := testpg.CloneDB(t, testpg.MigratedTemplate(t, "keysearch_template"), "keysearch_"+name, nil)
	m := NewPartitionManager(pool)
	for _, parent := range []string{
		"msg_events", "msg_events_read", "msg_dispatch_jobs", "msg_dispatch_jobs_read",
		"msg_event_search_keys", "msg_dispatch_job_search_keys",
	} {
		_, err := m.ensureBack(context.Background(), parent, time.Now().UTC(), 70)
		require.NoError(t, err)
	}
	return pool
}

// declareKey declares a searchable key through the operation, as an
// administrator would, and reloads the cache.
func declareKey(t *testing.T, pool *pgxpool.Pool, cache *searchkey.Cache, app, key string) {
	t.Helper()
	uow := usecasepgx.New(pool, platformsink.New())
	_, err := usecaseop.Run(testpg.AnchorCtx(), uow,
		skops.DeclareSearchableKey(searchkey.NewRepository(pool)),
		skops.DeclareCommand{ApplicationCode: app, Key: key}, testpg.TestEC())
	require.NoError(t, err)
	require.NoError(t, cache.Reload(context.Background()))
}

// keyEvent seeds an unprojected event with the given context_data JSON.
func keyEvent(t *testing.T, pool *pgxpool.Pool, typ string, client *string, at time.Time, contextData string) string {
	t.Helper()
	id := fmt.Sprintf("0KEY%09d", keyEventSeq.Add(1))
	_, err := pool.Exec(context.Background(),
		`INSERT INTO msg_events (id, type, source, time, client_id, context_data, created_at)
		 VALUES ($1, $2, 'test://keys', $3, $4, $5::jsonb, $3)`, id, typ, at, client, contextData)
	require.NoError(t, err)
	return id
}

func tags(kv ...string) string {
	var parts []string
	for i := 0; i < len(kv); i += 2 {
		parts = append(parts, fmt.Sprintf(`{"key":%q,"value":%q}`, kv[i], kv[i+1]))
	}
	return "[" + strings.Join(parts, ",") + "]"
}

func projectEvents(t *testing.T, pool *pgxpool.Pool, cache *searchkey.Cache) {
	t.Helper()
	p := NewEventProjection(pool).UseSearchKeys(cache)
	for {
		n, err := p.step(context.Background(), 100)
		require.NoError(t, err)
		if n == 0 {
			return
		}
	}
}

func projectJobs(t *testing.T, pool *pgxpool.Pool, cache *searchkey.Cache) {
	t.Helper()
	p := NewDispatchJobProjection(pool).UseSearchKeys(cache)
	for {
		n, err := p.step(context.Background(), 100)
		require.NoError(t, err)
		if n == 0 {
			return
		}
	}
}

func eventIDs(res event.KeyResult) []string {
	var out []string
	for _, e := range res.Events {
		out = append(out, e.ID)
	}
	return out
}

func countRows(t *testing.T, pool *pgxpool.Pool, sql string, args ...any) int {
	t.Helper()
	var n int
	require.NoError(t, pool.QueryRow(context.Background(), sql, args...).Scan(&n))
	return n
}

// Headline: an application declares `order`; the projector indexes it on the
// events of the batch; a search by client, key and value finds exactly the
// event with that value for that client, from the index.
func TestKeySearch_FindsEventsByDeclaredKey(t *testing.T) {
	ctx := context.Background()
	pool := keyDB(t, "events")
	cache := searchkey.NewCache(pool, nil)
	declareKey(t, pool, cache, "acme", "order")
	a, b := "clt_keyacmeaaaaa1", "clt_keyacmebbbbb1"
	now := time.Now().UTC()

	// The matching event carries the pair twice and an undeclared key.
	e1 := keyEvent(t, pool, "acme:shop:order:placed", &a, now, tags("order", "124566", "sku", "ZZ-1", "order", "124566"))
	keyEvent(t, pool, "acme:shop:order:placed", &a, now, tags("order", "999"))
	keyEvent(t, pool, "acme:shop:order:placed", &a, now, "[]")
	keyEvent(t, pool, "acme:shop:order:placed", &b, now, tags("order", "124566"))
	projectEvents(t, pool, cache)

	repo := event.NewRepository(pool)
	res, err := repo.FindByKey(ctx, event.KeyQuery{ClientID: a, Key: "order", Value: "124566"}, nil, event.FilterParams{})
	require.NoError(t, err)
	assert.Equal(t, []string{e1}, eventIDs(res), "exactly the client's event with that value")
	assert.False(t, res.CapReached)
	assert.Nil(t, res.Events[0].Data, "a key search returns events without their data")

	assert.Equal(t, 0, countRows(t, pool, `SELECT count(*) FROM msg_event_search_keys WHERE key = 'sku'`), "an undeclared key produced no row")
	assert.Equal(t, 1, countRows(t, pool, `SELECT count(*) FROM msg_event_search_keys WHERE event_id = $1`, e1), "a duplicate pair is one row")
	assert.Equal(t, 3, countRows(t, pool, `SELECT count(*) FROM msg_event_search_keys`), "three events carried a declared key")

	// The other client's search finds only its own.
	res, err = repo.FindByKey(ctx, event.KeyQuery{ClientID: b, Key: "order", Value: "124566"}, nil, event.FilterParams{})
	require.NoError(t, err)
	assert.Len(t, res.Events, 1)
	assert.NotEqual(t, e1, res.Events[0].ID)
}

// Records with no client (the platform's own events, and an application's
// events that name none) carry keys too, and are found with NoClient. An empty
// client is still refused. A caller confined to some clients finds the
// application's client-less event but not the platform's: the read table's own
// scope rule decides, as on the list.
func TestKeySearch_FindsRecordsWithNoClient(t *testing.T) {
	ctx := context.Background()
	pool := keyDB(t, "noclient")
	cache := searchkey.NewCache(pool, nil)
	declareKey(t, pool, cache, "acme", "order")
	declareKey(t, pool, cache, "platform", "order")
	a := "clt_keyacmeaaaaa1"
	now := time.Now().UTC()

	appEvent := keyEvent(t, pool, "acme:shop:order:placed", nil, now, tags("order", "555"))
	platformEvent := keyEvent(t, pool, "platform:admin:thing:changed", nil, now.Add(-time.Minute), tags("order", "555"))
	keyEvent(t, pool, "acme:shop:order:placed", &a, now, tags("order", "555"))
	projectEvents(t, pool, cache)

	repo := event.NewRepository(pool)
	q := event.KeyQuery{ClientID: searchkey.NoClient, Key: "order", Value: "555"}

	res, err := repo.FindByKey(ctx, q, nil, event.FilterParams{})
	require.NoError(t, err)
	assert.Equal(t, []string{appEvent, platformEvent}, eventIDs(res), "an anchor finds both client-less events, and not the client's")

	scoped := []string{a}
	res, err = repo.FindByKey(ctx, q, &scoped, event.FilterParams{})
	require.NoError(t, err, "no client is not a client outside the caller's scope")
	assert.Equal(t, []string{appEvent}, eventIDs(res), "a scoped caller does not see the platform's own event")

	_, err = repo.FindByKey(ctx, event.KeyQuery{Key: "order", Value: "555"}, nil, event.FilterParams{})
	var uc *usecase.Error
	require.ErrorAs(t, err, &uc)
	assert.Equal(t, "CLIENT_REQUIRED", uc.Code, "the choice must be explicit")

	// A job with no event and no client is found the same way.
	keyJob(t, pool, "0KEYNOCLIENT1", "acme:shop:order:placed", nil, tags("order", "555"))
	projectJobs(t, pool, cache)
	jobs, err := dispatchjob.NewRepository(pool).FindByKey(ctx,
		dispatchjob.KeyQuery{ClientID: searchkey.NoClient, Key: "order", Value: "555"}, nil, dispatchjob.FilterParams{})
	require.NoError(t, err)
	assert.Contains(t, jobIDs(jobs), "0KEYNOCLIENT1")
}

// The caller's other filters narrow the key matches.
func TestKeySearch_OtherFiltersNarrowEvents(t *testing.T) {
	ctx := context.Background()
	pool := keyDB(t, "narrow")
	cache := searchkey.NewCache(pool, nil)
	declareKey(t, pool, cache, "acme", "order")
	a := "clt_keyacmeaaaaa1"
	now := time.Now().UTC()
	placed := keyEvent(t, pool, "acme:shop:order:placed", &a, now, tags("order", "77"))
	cancelled := keyEvent(t, pool, "acme:shop:order:cancelled", &a, now.Add(-time.Minute), tags("order", "77"))
	projectEvents(t, pool, cache)

	repo := event.NewRepository(pool)
	q := event.KeyQuery{ClientID: a, Key: "order", Value: "77"}
	res, err := repo.FindByKey(ctx, q, nil, event.FilterParams{})
	require.NoError(t, err)
	assert.Equal(t, []string{placed, cancelled}, eventIDs(res), "newest first")

	typ := "acme:shop:order:cancelled"
	res, err = repo.FindByKey(ctx, q, nil, event.FilterParams{Type: &typ})
	require.NoError(t, err)
	assert.Equal(t, []string{cancelled}, eventIDs(res))
}

// A caller without access to the client is refused, not given an empty list.
func TestKeySearch_RefusesAClientOutsideTheCallersScope(t *testing.T) {
	ctx := context.Background()
	pool := keyDB(t, "scope")
	cache := searchkey.NewCache(pool, nil)
	declareKey(t, pool, cache, "acme", "order")
	a, b := "clt_keyacmeaaaaa1", "clt_keyacmebbbbb1"
	keyEvent(t, pool, "acme:shop:order:placed", &a, time.Now().UTC(), tags("order", "5"))
	projectEvents(t, pool, cache)

	repo := event.NewRepository(pool)
	q := event.KeyQuery{ClientID: a, Key: "order", Value: "5"}
	_, err := repo.FindByKey(ctx, q, &[]string{b}, event.FilterParams{})
	testpg.RequireUsecaseError(t, err, usecase.KindAuthorization, "SCOPE_FORBIDDEN")

	jobs := dispatchjob.NewRepository(pool)
	_, err = jobs.FindByKey(ctx, q, &[]string{b}, dispatchjob.FilterParams{})
	testpg.RequireUsecaseError(t, err, usecase.KindAuthorization, "SCOPE_FORBIDDEN")

	res, err := repo.FindByKey(ctx, q, &[]string{a, b}, event.FilterParams{})
	require.NoError(t, err)
	assert.Len(t, res.Events, 1, "the caller's own client is searched")

	_, err = repo.FindByKey(ctx, event.KeyQuery{Key: "order", Value: "5"}, nil, event.FilterParams{})
	testpg.RequireUsecaseError(t, err, usecase.KindValidation, "CLIENT_REQUIRED")
}

// Without a range a match 60 days old is found; Since and Until bound it.
func TestKeySearch_RangeBoundsTheMatches(t *testing.T) {
	ctx := context.Background()
	pool := keyDB(t, "range")
	cache := searchkey.NewCache(pool, nil)
	declareKey(t, pool, cache, "acme", "order")
	a := "clt_keyacmeaaaaa1"
	now := time.Now().UTC()
	fresh := keyEvent(t, pool, "acme:shop:order:placed", &a, now, tags("order", "42"))
	old := keyEvent(t, pool, "acme:shop:order:placed", &a, now.AddDate(0, 0, -60), tags("order", "42"))
	projectEvents(t, pool, cache)

	repo := event.NewRepository(pool)
	q := event.KeyQuery{ClientID: a, Key: "order", Value: "42"}
	res, err := repo.FindByKey(ctx, q, nil, event.FilterParams{})
	require.NoError(t, err)
	assert.Equal(t, []string{fresh, old}, eventIDs(res), "no range: the whole retention, a 60 day old match included")

	cut := now.AddDate(0, 0, -30)
	q.Since = &cut
	res, err = repo.FindByKey(ctx, q, nil, event.FilterParams{})
	require.NoError(t, err)
	assert.Equal(t, []string{fresh}, eventIDs(res))

	q.Since, q.Until = nil, &cut
	res, err = repo.FindByKey(ctx, q, nil, event.FilterParams{})
	require.NoError(t, err)
	assert.Equal(t, []string{old}, eventIDs(res))
}

// A value of 201 characters is not indexed; 200 is. An empty value is not.
func TestKeySearch_ValueLengthLimit(t *testing.T) {
	pool := keyDB(t, "valuelen")
	cache := searchkey.NewCache(pool, nil)
	declareKey(t, pool, cache, "acme", "order")
	a := "clt_keyacmeaaaaa1"
	now := time.Now().UTC()
	keyEvent(t, pool, "acme:shop:order:placed", &a, now, tags("order", strings.Repeat("x", 201)))
	ok := keyEvent(t, pool, "acme:shop:order:placed", &a, now, tags("order", strings.Repeat("y", 200)))
	keyEvent(t, pool, "acme:shop:order:placed", &a, now, tags("order", ""))
	// context_data shapes that are not a list of objects yield nothing and do not fail the batch.
	keyEvent(t, pool, "acme:shop:order:placed", &a, now, `{"order":"1"}`)
	keyEvent(t, pool, "acme:shop:order:placed", &a, now, `[1,"order",null]`)
	_, err := pool.Exec(context.Background(),
		`INSERT INTO msg_events (id, type, source, time, client_id, created_at) VALUES ('0KEYNOCTX0001', 'acme:shop:order:placed', 'test://keys', $1, $2, $1)`, now, a)
	require.NoError(t, err)
	projectEvents(t, pool, cache)

	assert.Equal(t, 1, countRows(t, pool, `SELECT count(*) FROM msg_event_search_keys`))
	assert.Equal(t, 1, countRows(t, pool, `SELECT count(*) FROM msg_event_search_keys WHERE event_id = $1`, ok))
}

func keyJob(t *testing.T, pool *pgxpool.Pool, id, code string, client *string, metadata string) {
	t.Helper()
	_, err := pool.Exec(context.Background(),
		`INSERT INTO msg_dispatch_jobs (id, code, target_url, status, client_id, metadata, created_at, updated_at)
		 VALUES ($1, $2, 'http://x', 'PENDING', $3, $4::jsonb, now(), now())`, id, code, client, metadata)
	require.NoError(t, err)
}

func jobIDs(res dispatchjob.KeyResult) []string {
	var out []string
	for _, j := range res.Jobs {
		out = append(out, j.ID)
	}
	return out
}

// A job raised from an event is found through its event; a job with no event is
// found through its own key row; another client's job is not found. Only a job
// with no event is indexed itself, and the other filters narrow the union.
func TestKeySearch_FindsDispatchJobs(t *testing.T) {
	ctx := context.Background()
	pool := keyDB(t, "jobs")
	cache := searchkey.NewCache(pool, nil)
	declareKey(t, pool, cache, "acme", "order")
	a, b := "clt_keyacmeaaaaa1", "clt_keyacmebbbbb1"
	now := time.Now().UTC()

	insertActiveSubscription(t, pool, "sub_keyjobs0001", "key-jobs", "acme:shop:order:placed", nil)
	evA := keyEvent(t, pool, "acme:shop:order:placed", &a, now, tags("order", "124566"))
	evOther := keyEvent(t, pool, "acme:shop:order:placed", &a, now, tags("order", "999"))
	projectEvents(t, pool, cache)
	_, err := pool.Exec(ctx, `UPDATE msg_events SET fanned_out_at = NULL WHERE id IN ($1, $2)`, evA, evOther)
	require.NoError(t, err)
	n, err := NewFanOut(pool).step(ctx, 10)
	require.NoError(t, err)
	require.GreaterOrEqual(t, n, 2, "the two events (and the platform event the declaration emitted) are claimed")

	keyJob(t, pool, "0KEYJOB000001", "acme:shop:order:sync", &a, tags("order", "124566"))
	keyJob(t, pool, "0KEYJOB000002", "acme:shop:order:sync", &b, tags("order", "124566"))
	keyJob(t, pool, "0KEYJOB000003", "acme:shop:order:sync", &a, tags("order", "555"))
	projectJobs(t, pool, cache)

	// The fan-out job carries its event's tags in its metadata but is not itself indexed.
	var fanned string
	require.NoError(t, pool.QueryRow(ctx, `SELECT id FROM msg_dispatch_jobs WHERE event_id = $1`, evA).Scan(&fanned))
	assert.Equal(t, 0, countRows(t, pool, `SELECT count(*) FROM msg_dispatch_job_search_keys WHERE job_id = $1`, fanned),
		"a job raised from an event is found through its event, not indexed itself")
	assert.Equal(t, 3, countRows(t, pool, `SELECT count(*) FROM msg_dispatch_job_search_keys`), "the three event-less jobs")

	jobs := dispatchjob.NewRepository(pool)
	q := dispatchjob.KeyQuery{ClientID: a, Key: "order", Value: "124566"}
	res, err := jobs.FindByKey(ctx, q, nil, dispatchjob.FilterParams{})
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{fanned, "0KEYJOB000001"}, jobIDs(res), "the event's job and the event-less job; not client B's")
	assert.False(t, res.CapReached)

	// Narrowing: by subscription only the fan-out job remains.
	sub := "sub_keyjobs0001"
	res, err = jobs.FindByKey(ctx, q, nil, dispatchjob.FilterParams{SubscriptionID: &sub})
	require.NoError(t, err)
	assert.Equal(t, []string{fanned}, jobIDs(res))

	// Client B's own search finds its job only.
	res, err = jobs.FindByKey(ctx, dispatchjob.KeyQuery{ClientID: b, Key: "order", Value: "124566"}, nil, dispatchjob.FilterParams{})
	require.NoError(t, err)
	assert.Equal(t, []string{"0KEYJOB000002"}, jobIDs(res))
}

// A job is indexed on its first projection only: an update that projects it
// again leaves one set of key rows.
func TestKeySearch_JobIndexedOnFirstProjectionOnly(t *testing.T) {
	ctx := context.Background()
	pool := keyDB(t, "jobsfirst")
	cache := searchkey.NewCache(pool, nil)
	declareKey(t, pool, cache, "acme", "order")
	a := "clt_keyacmeaaaaa1"
	keyJob(t, pool, "0KEYJOB000010", "acme:shop:order:sync", &a, tags("order", "8", "order", "8"))
	projectJobs(t, pool, cache)
	require.Equal(t, 1, countRows(t, pool, `SELECT count(*) FROM msg_dispatch_job_search_keys`), "duplicate pair: one row")

	_, err := pool.Exec(ctx, `UPDATE msg_dispatch_jobs SET status = 'QUEUED', updated_at = now() + interval '1 second' WHERE id = '0KEYJOB000010'`)
	require.NoError(t, err)
	projectJobs(t, pool, cache)
	assert.Equal(t, "QUEUED", func() string {
		var s string
		require.NoError(t, pool.QueryRow(ctx, `SELECT status FROM msg_dispatch_jobs_read WHERE id = '0KEYJOB000010'`).Scan(&s))
		return s
	}(), "the job was projected again")
	assert.Equal(t, 1, countRows(t, pool, `SELECT count(*) FROM msg_dispatch_job_search_keys`), "still one set of key rows")
}

// statementCounter counts the statements a pool runs that mention a table.
type statementCounter struct{ n atomic.Int64 }

func (c *statementCounter) TraceQueryStart(ctx context.Context, _ *pgx.Conn, d pgx.TraceQueryStartData) context.Context {
	if strings.Contains(d.SQL, "INSERT INTO msg_event_search_keys") || strings.Contains(d.SQL, "INSERT INTO msg_dispatch_job_search_keys") {
		c.n.Add(1)
	}
	return ctx
}
func (c *statementCounter) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

// A batch whose applications declare no key runs no key statement at all.
func TestKeySearch_NoDeclaredKeysNoStatement(t *testing.T) {
	base := keyDB(t, "nostmt")
	cfg := base.Config().Copy()
	counter := &statementCounter{}
	cfg.ConnConfig.Tracer = counter
	pool, err := pgxpool.NewWithConfig(context.Background(), cfg)
	require.NoError(t, err)
	t.Cleanup(pool.Close)

	cache := searchkey.NewCache(pool, nil)
	a := "clt_keyacmeaaaaa1"
	now := time.Now().UTC()
	keyJob(t, pool, "0KEYJOB000020", "acme:shop:order:sync", &a, tags("order", "1"))

	// No keys declared at all, and a nil cache.
	keyEvent(t, pool, "acme:shop:order:placed", &a, now, tags("order", "1"))
	projectEvents(t, pool, cache)
	keyEvent(t, pool, "acme:shop:order:placed", &a, now, tags("order", "1"))
	projectEvents(t, pool, nil)
	projectJobs(t, pool, cache)
	assert.Zero(t, counter.n.Load(), "nothing declared: no key insert")

	// A key declared for another application does not apply to this batch.
	declareKey(t, base, cache, "globex", "order")
	keyEvent(t, pool, "acme:shop:order:placed", &a, now, tags("order", "1"))
	projectEvents(t, pool, cache)
	assert.Zero(t, counter.n.Load(), "declared for another application: no key insert")

	// Declared for this one: one statement for the batch of two events.
	declareKey(t, base, cache, "acme", "order")
	keyEvent(t, pool, "acme:shop:order:placed", &a, now, tags("order", "1"))
	keyEvent(t, pool, "acme:shop:order:placed", &a, now, tags("order", "2"))
	projectEvents(t, pool, cache)
	assert.EqualValues(t, 1, counter.n.Load(), "one statement per batch, not one per event")
	assert.Equal(t, 2, countRows(t, base, `SELECT count(*) FROM msg_event_search_keys`))
}

// The partition manager creates the month's partitions of both key tables and
// drops an expired one, like the read tables they follow.
func TestPartitionManager_KeepsKeyTablePartitions(t *testing.T) {
	ctx := context.Background()
	pool := testpg.ScratchDB(t, "pm_keys")
	exists := func(name string) bool {
		return countRows(t, pool, `SELECT count(*) FROM pg_class WHERE relname = $1`, name) == 1
	}
	now := time.Now().UTC()
	far := monthStart(now, 6).Format("2006_01")
	for _, parent := range []string{"msg_event_search_keys", "msg_dispatch_job_search_keys"} {
		_, err := pool.Exec(ctx, fmt.Sprintf(`CREATE TABLE %s_2020_01 PARTITION OF %s FOR VALUES FROM ('2020-01-01') TO ('2020-02-01')`, parent, parent))
		require.NoError(t, err)
		require.False(t, exists(parent+"_"+far))
	}

	m := NewPartitionManager(pool)
	m.Config = PartitionManagerConfig{MonthsForward: 6}
	_, _, err := m.pass(ctx)
	require.NoError(t, err)

	for _, parent := range []string{"msg_event_search_keys", "msg_dispatch_job_search_keys"} {
		for offset := 0; offset <= 6; offset++ {
			name := parent + "_" + monthStart(now, offset).Format("2006_01")
			assert.True(t, exists(name), name)
		}
		assert.False(t, exists(parent+"_2020_01"), parent+" expired partition dropped")
	}
}

func TestDeclaredFor(t *testing.T) {
	declared := searchkey.Declared{"acme": {"order": {}, "ref": {}}, "globex": {"id": {}}}
	apps, keys := declaredFor(declared, map[string]struct{}{"acme": {}, "other": {}})
	assert.ElementsMatch(t, []string{"acme", "acme"}, apps)
	assert.ElementsMatch(t, []string{"order", "ref"}, keys)
	apps, keys = declaredFor(declared, map[string]struct{}{"other": {}})
	assert.Nil(t, apps)
	assert.Nil(t, keys)
	apps, keys = declaredFor(nil, map[string]struct{}{"acme": {}})
	assert.Nil(t, apps)
	assert.Nil(t, keys)
}
