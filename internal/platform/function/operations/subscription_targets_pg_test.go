//go:build integration

package operations_test

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/flowcatalyst/flowcatalyst-go/internal/functions/runtimes"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/connection"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/dispatchpool"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/function/operations"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/subscription"
	"github.com/flowcatalyst/flowcatalyst-go/internal/testpg"
	"github.com/flowcatalyst/go-sdk/usecase"
	"github.com/flowcatalyst/go-sdk/usecasepgx"
)

// subDescribe is a describe with one webhook endpoint and one subscription to
// it, the subscription's extra members (pool, connection) spliced in.
func subDescribe(eventType, extra string) string {
	if extra != "" {
		extra = "," + extra
	}
	return fmt.Sprintf(`{"abi":1,"endpoints":[{"path":"/on-order","auth":"webhook"}],"subscriptions":[{"eventType":%q,"path":"/on-order"%s}]}`, eventType, extra)
}

// publishJS publishes a JS artifact whose describe is describe.
func (f *testFunctionFixture) publishJS(describe string) (operations.PublishResult, error) {
	f.t.Helper()
	return f.tryPublish(putArtifactBytes(f.t, f.artifacts, jsArtifact(describe)), runtimes.JS)
}

// promote publishes describe, marks it ready and makes it live.
func (f *testFunctionFixture) promote(describe string) (operations.PutAliasResult, error) {
	f.t.Helper()
	res, err := f.publishJS(describe)
	require.NoError(f.t, err)
	f.markReady(res.Version.Number)
	return f.putAlias("live", res.Version.Number)
}

func (f *testFunctionFixture) bootstrapPersist(persist func(ctx context.Context, tx *usecasepgx.DbTx) error) {
	f.t.Helper()
	tx, err := f.pool.Begin(context.Background())
	require.NoError(f.t, err)
	require.NoError(f.t, persist(context.Background(), usecasepgx.WrapTxForBootstrap(tx)))
	require.NoError(f.t, tx.Commit(context.Background()))
}

func (f *testFunctionFixture) seedPool(code string, edit func(*dispatchpool.DispatchPool)) *dispatchpool.DispatchPool {
	f.t.Helper()
	p := dispatchpool.New(code, code)
	if edit != nil {
		edit(p)
	}
	f.bootstrapPersist(func(ctx context.Context, tx *usecasepgx.DbTx) error {
		return dispatchpool.NewRepository(f.pool).Persist(ctx, p, tx)
	})
	return p
}

func (f *testFunctionFixture) seedConnection(code, accountID string, edit func(*connection.Connection)) *connection.Connection {
	f.t.Helper()
	c := connection.New(code, code, accountID)
	if edit != nil {
		edit(c)
	}
	f.bootstrapPersist(func(ctx context.Context, tx *usecasepgx.DbTx) error {
		return connection.NewRepository(f.pool).Persist(ctx, c, tx)
	})
	return c
}

func (f *testFunctionFixture) onlySubscription() subscription.Subscription {
	f.t.Helper()
	subs, err := subscription.NewRepository(f.pool).FindByFunctionID(context.Background(), f.fn.ID)
	require.NoError(f.t, err)
	require.Len(f.t, subs, 1)
	return subs[0]
}

// A subscription without a connection is signed by the account the function
// verifies deliveries with: its own when it sets one (the runner then
// verifies with that account only), else its application's oldest active
// account. Before, it was always the application's, so every delivery to a
// function with an account of its own failed verification.
func TestWiring_SubscriptionCarriesTheFunctionsVerifier(t *testing.T) {
	t.Parallel()
	f := newTestFunctionFixture(t, "app_optwirever001", "optwireverapp", "ver-fn")
	appSA := f.seedActiveServiceAccount("optwireverapp-sa")
	_, err := f.promote(subDescribe("optwireverapp:orders:order:created", ""))
	require.NoError(t, err)
	sub := f.onlySubscription()
	require.NotNil(t, sub.ServiceAccountID)
	assert.Equal(t, appSA.ID, *sub.ServiceAccountID)

	own := f.seedActiveServiceAccount("optwireverapp-own")
	_, err = f.pool.Exec(context.Background(), `UPDATE fng_functions SET service_account_id = $1 WHERE id = $2`, own.ID, f.fn.ID)
	require.NoError(t, err)
	_, err = f.promote(subDescribe("optwireverapp:orders:order:created", ""))
	require.NoError(t, err)
	sub = f.onlySubscription()
	require.NotNil(t, sub.ServiceAccountID)
	assert.Equal(t, own.ID, *sub.ServiceAccountID, "the function's own verifier signs")
}

// A subscription may name its pool and its connection (owner's ruling
// 2026-12-10): the subscription goes through them, the connection's account
// signs (the subscription carries none of its own), and the function's own
// pool is not made when nothing needs it. Dropping them again moves the
// subscription back to the function's pool and its verifier.
func TestWiring_SubscriptionNamesItsPoolAndConnection(t *testing.T) {
	t.Parallel()
	f := newTestFunctionFixture(t, "app_optwirepc0001", "optwirepcapp", "pc-fn")
	sa := f.seedActiveServiceAccount("optwirepcapp-sa")
	pool := f.seedPool("optwirepc-value", nil)
	conn := f.seedConnection("optwirepc-value", sa.ID, func(c *connection.Connection) { c.ApplicationCode = &f.appCode })

	got, err := f.promote(subDescribe("optwirepcapp:orders:order:created", `"pool":"optwirepc-value","connection":"optwirepc-value"`))
	require.NoError(t, err)
	assert.Empty(t, got.Wiring.DispatchPoolCode, "no schedule and no subscription without a pool: the function's own pool is not made")
	own, err := dispatchpool.NewRepository(f.pool).FindByCode(context.Background(), f.fn.DispatchPoolCode(), nil)
	require.NoError(t, err)
	assert.Nil(t, own)

	sub := f.onlySubscription()
	require.NotNil(t, sub.DispatchPoolID)
	assert.Equal(t, pool.ID, *sub.DispatchPoolID)
	require.NotNil(t, sub.DispatchPoolCode)
	assert.Equal(t, pool.Code, *sub.DispatchPoolCode)
	require.NotNil(t, sub.ConnectionID)
	assert.Equal(t, conn.ID, *sub.ConnectionID)
	assert.Nil(t, sub.ServiceAccountID, "the connection's account signs")

	_, err = f.promote(subDescribe("optwirepcapp:orders:order:created", ""))
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = f.pool.Exec(context.Background(), `DELETE FROM msg_dispatch_pools WHERE code = $1`, f.fn.DispatchPoolCode())
	})
	sub = f.onlySubscription()
	assert.Nil(t, sub.ConnectionID)
	require.NotNil(t, sub.ServiceAccountID)
	assert.Equal(t, sa.ID, *sub.ServiceAccountID)
	require.NotNil(t, sub.DispatchPoolCode)
	assert.Equal(t, f.fn.DispatchPoolCode(), *sub.DispatchPoolCode)
}

// The refusals, at publish: an unknown pool or connection, an archived pool,
// another application's pool, a connection whose account the function may
// not sign as, and one that signs as another account than the function
// verifies with. A SUSPENDED pool and a DISABLED connection are accepted:
// they hold and stop the subscription.
func TestPublish_SubscriptionPoolAndConnectionRefusals(t *testing.T) {
	t.Parallel()
	f := newTestFunctionFixture(t, "app_optpubspc0001", "optpubspcapp", "spc-fn")
	sa := f.seedActiveServiceAccount("optpubspcapp-sa")
	other := f.seedActiveServiceAccount("optpubspcapp-other")
	otherAppID := "app_optpubspcoth1"
	seedApplication(t, f.pool, otherAppID, "optpubspcother")
	f.seedPool("optpubspc-archived", func(p *dispatchpool.DispatchPool) { p.Status = dispatchpool.StatusArchived })
	f.seedPool("optpubspc-theirs", func(p *dispatchpool.DispatchPool) { p.ApplicationID = &otherAppID })
	f.seedPool("optpubspc-suspended", func(p *dispatchpool.DispatchPool) { p.Status = dispatchpool.StatusSuspended })
	f.seedConnection("optpubspc-other-signer", other.ID, nil)
	f.seedConnection("optpubspc-disabled", sa.ID, func(c *connection.Connection) { c.Status = connection.StatusDisabled })
	theirSA := seedForeignAccount(t, f, otherAppID, "optpubspc-foreign")
	f.seedConnection("optpubspc-foreign", theirSA, nil)

	et := "optpubspcapp:orders:order:created"
	for _, c := range []struct {
		extra string
		kind  usecase.Kind
		code  string
	}{
		{`"pool":"optpubspc-nosuch"`, usecase.KindValidation, operations.SubscriptionPoolNotFound},
		{`"pool":"optpubspc-archived"`, usecase.KindConflict, operations.SubscriptionPoolArchived},
		{`"pool":"optpubspc-theirs"`, usecase.KindAuthorization, operations.DispatchPoolNotAllowed},
		{`"connection":"optpubspc-nosuch"`, usecase.KindValidation, operations.SubscriptionConnectionNotFound},
		{`"connection":"optpubspc-foreign"`, usecase.KindAuthorization, operations.DispatchSignerNotAllowed},
		{`"connection":"optpubspc-other-signer"`, usecase.KindConflict, operations.SubscriptionSignerMismatch},
	} {
		_, err := f.publishJS(subDescribe(et, c.extra))
		testpg.RequireUsecaseError(t, err, c.kind, c.code)
		assert.Contains(t, err.Error(), "subscription "+et+" /on-order", "the refusal names the subscription")
	}
	_, err := f.publishJS(subDescribe(et, `"pool":"optpubspc-suspended","connection":"optpubspc-disabled"`))
	require.NoError(t, err)

	// A shape problem is a describe problem.
	ue := usecase.AsError(func() error { _, err := f.publishJS(subDescribe(et, `"pool":"Not A Code"`)); return err }())
	require.NotNil(t, ue)
	assert.Equal(t, "DESCRIBE_INVALID", ue.Code)
}

// seedForeignAccount seeds an active service account of another application.
func seedForeignAccount(t *testing.T, f *testFunctionFixture, appID, code string) string {
	t.Helper()
	g := *f
	g.appID = appID
	return g.seedActiveServiceAccount(code).ID
}

// A pool or connection deleted between publish and promote fails the promote
// atomically: nothing is wired.
func TestWiring_TargetGoneSincePublishFailsThePromote(t *testing.T) {
	t.Parallel()
	f := newTestFunctionFixture(t, "app_optwiregone01", "optwiregoneapp", "gone-fn")
	f.seedActiveServiceAccount("optwiregoneapp-sa")
	p := f.seedPool("optwiregone-pool", nil)
	res, err := f.publishJS(subDescribe("optwiregoneapp:orders:order:created", `"pool":"optwiregone-pool"`))
	require.NoError(t, err)
	f.markReady(res.Version.Number)
	_, err = f.pool.Exec(context.Background(), `DELETE FROM msg_dispatch_pools WHERE id = $1`, p.ID)
	require.NoError(t, err)

	_, err = f.putAlias("live", res.Version.Number)
	testpg.RequireUsecaseError(t, err, usecase.KindValidation, operations.SubscriptionPoolNotFound)
	subs, err := subscription.NewRepository(f.pool).FindByFunctionID(context.Background(), f.fn.ID)
	require.NoError(t, err)
	assert.Empty(t, subs)
}

// A promote never resets a subscription's status: an operator's pause or
// disable survives it, and so does ACTIVE.
func TestWiring_PromoteKeepsTheOperatorsStatus(t *testing.T) {
	t.Parallel()
	for _, status := range []subscription.Status{subscription.StatusActive, subscription.StatusPaused, subscription.StatusDisabled} {
		t.Run(string(status), func(t *testing.T) {
			t.Parallel()
			seed := "keep" + strings.ToLower(string(status)[:3])
			f := newTestFunctionFixture(t, "app_o"+seed+"00001", "optwire"+seed+"app", "keep-fn")
			f.seedActiveServiceAccount("optwire" + seed + "app-sa")
			t.Cleanup(func() {
				_, _ = f.pool.Exec(context.Background(), `DELETE FROM msg_dispatch_pools WHERE code = $1`, f.fn.DispatchPoolCode())
			})
			et := "optwire" + seed + "app:orders:order:created"
			_, err := f.promote(subDescribe(et, ""))
			require.NoError(t, err)
			sub := f.onlySubscription()
			_, err = f.pool.Exec(context.Background(), `UPDATE msg_subscriptions SET status = $2 WHERE id = $1`, sub.ID, string(status))
			require.NoError(t, err)

			// A new version that changes the subscription's mode: an update in place.
			got, err := f.promote(subDescribe(et, `"mode":"IMMEDIATE"`))
			require.NoError(t, err)
			assert.Equal(t, 1, got.Wiring.SubscriptionsUpdated)
			after := f.onlySubscription()
			assert.Equal(t, sub.ID, after.ID)
			assert.Equal(t, status, after.Status)
			assert.EqualValues(t, "IMMEDIATE", after.Mode)
		})
	}
}
