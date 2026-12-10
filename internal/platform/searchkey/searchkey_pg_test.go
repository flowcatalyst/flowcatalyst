//go:build integration

package searchkey_test

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/searchkey"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/searchkey/operations"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/auth"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/platformsink"
	"github.com/flowcatalyst/flowcatalyst-go/internal/testpg"
	"github.com/flowcatalyst/go-sdk/usecase"
	"github.com/flowcatalyst/go-sdk/usecaseop"
	"github.com/flowcatalyst/go-sdk/usecasepgx"
)

func TestMain(m *testing.M) { testpg.RunMain(m) }

func declare(ctx context.Context, t *testing.T, app, key string) error {
	t.Helper()
	pool := testpg.Pool(t)
	_, err := usecaseop.Run(ctx, testpg.NewUoW(t),
		operations.DeclareSearchableKey(searchkey.NewRepository(pool)),
		operations.DeclareCommand{ApplicationCode: app, Key: key}, testpg.TestEC())
	return err
}

func remove(t *testing.T, app, key string) error {
	t.Helper()
	pool := testpg.Pool(t)
	_, err := usecaseop.Run(testpg.AnchorCtx(), testpg.NewUoW(t),
		operations.RemoveSearchableKey(searchkey.NewRepository(pool)),
		operations.RemoveCommand{ApplicationCode: app, Key: key}, testpg.TestEC())
	return err
}

// A second Cache, with its own listener and a one hour ticker, sees a key
// declared (or removed) by another connection within two seconds: the
// notification, not the ticker, refreshes it.
func TestCache_SeesDeclareAndRemoveThroughItsListener(t *testing.T) {
	pool := testpg.ScratchDB(t, "sk_cache")
	ctx, cancel := context.WithCancel(context.Background())
	cache := searchkey.NewCache(pool, nil)
	cache.ReloadInterval = time.Hour
	done := make(chan struct{})
	go func() { defer close(done); cache.Run(ctx) }()
	t.Cleanup(func() { cancel(); <-done })
	select {
	case <-cache.Listening():
	case <-time.After(10 * time.Second):
		t.Fatal("the cache never started listening")
	}
	require.Empty(t, cache.Keys("acme"))

	uow := usecasepgx.New(pool, platformsink.New())
	repo := searchkey.NewRepository(pool)
	_, err := usecaseop.Run(testpg.AnchorCtx(), uow, operations.DeclareSearchableKey(repo),
		operations.DeclareCommand{ApplicationCode: "acme", Key: "order"}, testpg.TestEC())
	require.NoError(t, err)
	require.Eventually(t, func() bool { _, ok := cache.Keys("acme")["order"]; return ok },
		2*time.Second, 20*time.Millisecond, "declared key seen without waiting for the ticker")

	_, err = usecaseop.Run(testpg.AnchorCtx(), uow, operations.RemoveSearchableKey(repo),
		operations.RemoveCommand{ApplicationCode: "acme", Key: "order"}, testpg.TestEC())
	require.NoError(t, err)
	require.Eventually(t, func() bool { _, ok := cache.Keys("acme")["order"]; return !ok },
		2*time.Second, 20*time.Millisecond, "removed key gone without waiting for the ticker")
}

func TestDeclare_Limits(t *testing.T) {
	app := fmt.Sprintf("lim%d", time.Now().UnixNano()%1_000_000_000)
	ctx := testpg.AnchorCtx()
	for i := range searchkey.MaxKeysPerApplication {
		require.NoError(t, declare(ctx, t, app, fmt.Sprintf("k%d", i)))
	}
	testpg.RequireUsecaseError(t, declare(ctx, t, app, "one-too-many"), usecase.KindBusinessRule, "TOO_MANY_KEYS")
	testpg.RequireUsecaseError(t, declare(ctx, t, app, "k0"), usecase.KindConflict, "KEY_EXISTS")

	other := app + "x"
	testpg.RequireUsecaseError(t, declare(ctx, t, other, " padded"), usecase.KindValidation, "INVALID_KEY")
	testpg.RequireUsecaseError(t, declare(ctx, t, other, ""), usecase.KindValidation, "INVALID_KEY")
	testpg.RequireUsecaseError(t, declare(ctx, t, other, string(make([]byte, 101))), usecase.KindValidation, "INVALID_KEY")
	require.NoError(t, declare(ctx, t, other, "x"))
	testpg.RequireUsecaseError(t, remove(t, other, "absent"), usecase.KindNotFound, "KEY_NOT_FOUND")
	require.NoError(t, remove(t, other, "x"))
}

// Declaring needs anchor reach and the event type create permission.
func TestDeclare_RequiresAnchorAndPermission(t *testing.T) {
	app := fmt.Sprintf("auth%d", time.Now().UnixNano()%1_000_000_000)
	client := "clt_skauth0000001"
	notAnchor := testpg.WithAuth(context.Background(), &auth.AuthContext{
		PrincipalID: "prn_optestrunner1", Scope: auth.ScopeClient, Clients: []string{client},
		Permissions: []string{"platform:messaging:event-type:create"},
	})
	testpg.RequireUsecaseError(t, declare(notAnchor, t, app, "k"), usecase.KindAuthorization, "SCOPE_FORBIDDEN")
	noPerm := testpg.WithAuth(context.Background(), &auth.AuthContext{PrincipalID: "prn_optestrunner1", Scope: auth.ScopeAnchor})
	testpg.RequireUsecaseError(t, declare(noPerm, t, app, "k"), usecase.KindAuthorization, "PERMISSION_REQUIRED")
	anchor := testpg.WithAuth(context.Background(), &auth.AuthContext{
		PrincipalID: "prn_optestrunner1", Scope: auth.ScopeAnchor, Permissions: []string{"platform:messaging:event-type:create"},
	})
	assert.NoError(t, declare(anchor, t, app, "k"))
}

// A sync emits one declared or removed event per key touched and one rollup
// with the counts; the key rows carry source API, and a console key survives
// removeUnlisted.
func TestSync_EventsRollupAndSources(t *testing.T) {
	pool := testpg.Pool(t)
	app := fmt.Sprintf("syn%d", time.Now().UnixNano()%1_000_000_000)
	repo := searchkey.NewRepository(pool)
	run := func(remove bool, keys ...string) operations.SearchableKeysSynced {
		ev, err := usecaseop.Run(testpg.AnchorCtx(), testpg.NewUoW(t), operations.SyncSearchableKeys(repo),
			operations.SyncSearchableKeysCommand{ApplicationCode: app, Keys: keys, RemoveUnlisted: remove}, testpg.TestEC())
		require.NoError(t, err)
		return ev
	}
	require.NoError(t, declare(testpg.AnchorCtx(), t, app, "invoice"))

	ev := run(false, "order", "shipment", "invoice")
	assert.Equal(t, [3]uint32{2, 0, 1}, [3]uint32{ev.Created, ev.Removed, ev.Unchanged})
	ev = run(true, "order")
	assert.Equal(t, [3]uint32{0, 1, 1}, [3]uint32{ev.Created, ev.Removed, ev.Unchanged})

	keys, err := repo.ListByApplication(context.Background(), app)
	require.NoError(t, err)
	got := map[string]string{}
	for _, k := range keys {
		got[k.Key] = k.Source
	}
	assert.Equal(t, map[string]string{"order": searchkey.SourceAPI, "invoice": searchkey.SourceUI}, got)

	count := func(typ string) (n int) {
		require.NoError(t, pool.QueryRow(context.Background(),
			`SELECT count(*) FROM msg_events WHERE type = $1 AND subject LIKE $2`, typ, "platform.searchablekey%."+app+"%").Scan(&n))
		return n
	}
	assert.Equal(t, 3, count(operations.KeyDeclaredType), "invoice (console), order, shipment")
	assert.Equal(t, 1, count(operations.KeyRemovedType))
	assert.Equal(t, 2, count(operations.KeysSyncedType))
}

// Two concurrent RemoveUnlisted syncs that both plan to replace the same 10
// keys with 10 distinct new keys cannot double-count those removals and push
// the application over MaxKeysPerApplication.
func TestSync_ConcurrentRemoveUnlistedCannotBypassKeyCap(t *testing.T) {
	pool := testpg.Pool(t)
	app := fmt.Sprintf("race%d", time.Now().UnixNano()%1_000_000_000)
	repo := searchkey.NewRepository(pool)

	initial := make([]string, searchkey.MaxKeysPerApplication)
	for i := range initial {
		initial[i] = fmt.Sprintf("k%02d", i)
	}
	_, err := usecaseop.Run(testpg.AnchorCtx(), testpg.NewUoW(t), operations.SyncSearchableKeys(repo),
		operations.SyncSearchableKeysCommand{ApplicationCode: app, Keys: initial, RemoveUnlisted: true}, testpg.TestEC())
	require.NoError(t, err)

	half := searchkey.MaxKeysPerApplication / 2
	plan := func(prefix string) []string {
		keys := make([]string, 0, searchkey.MaxKeysPerApplication)
		keys = append(keys, initial[:half]...)
		for i := range half {
			keys = append(keys, fmt.Sprintf("%s%02d", prefix, i))
		}
		return keys
	}
	plans := [][]string{plan("a"), plan("b")}

	start := make(chan struct{})
	errs := make([]error, len(plans))
	var wg sync.WaitGroup
	for i, keys := range plans {
		wg.Go(func() {
			<-start
			_, errs[i] = usecaseop.Run(testpg.AnchorCtx(), testpg.NewUoW(t), operations.SyncSearchableKeys(repo),
				operations.SyncSearchableKeysCommand{ApplicationCode: app, Keys: keys, RemoveUnlisted: true}, testpg.TestEC())
		})
	}
	close(start)
	wg.Wait()

	n, err := repo.CountByApplication(context.Background(), app)
	require.NoError(t, err)
	assert.LessOrEqual(t, n, searchkey.MaxKeysPerApplication, "concurrent syncs must never exceed MaxKeysPerApplication")
	succeeded := 0
	for _, e := range errs {
		if e == nil {
			succeeded++
		}
	}
	assert.GreaterOrEqual(t, succeeded, 1, "at least one sync succeeds")
}
