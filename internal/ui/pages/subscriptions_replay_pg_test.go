//go:build integration

package pages

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/application"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/client"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/connection"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/dispatchpool"
	dpops "github.com/flowcatalyst/flowcatalyst-go/internal/platform/dispatchpool/operations"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/eventtype"
	etops "github.com/flowcatalyst/flowcatalyst-go/internal/platform/eventtype/operations"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/serviceaccount"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/subscription"
	subops "github.com/flowcatalyst/flowcatalyst-go/internal/platform/subscription/operations"
	"github.com/flowcatalyst/flowcatalyst-go/internal/testpg"
	"github.com/flowcatalyst/go-sdk/usecaseop"
)

// The replay section against Postgres, through the API's use cases: start
// creates the row, a second start is refused by the table's own guard, cancel
// ends it, and a paused subscription is refused.
func TestSubscriptionReplayPageAgainstPostgres(t *testing.T) {
	ctx := testpg.AnchorCtx()
	pool := testpg.Pool(t)
	subs := subscription.NewRepository(pool)
	pools := dispatchpool.NewRepository(pool)
	ets := eventtype.NewRepository(pool)

	created, err := usecaseop.Run(ctx, testpg.NewUoW(t), dpops.CreateDispatchPool(pools), dpops.CreateCommand{Code: "ui-replay-pool", Name: "UI replay pool", Concurrency: new(int32(2))}, testpg.TestEC())
	require.NoError(t, err)
	etEv, err := usecaseop.Run(ctx, testpg.NewUoW(t), etops.CreateEventType(ets), etops.CreateCommand{Code: "uireplay:sales:order:placed", Name: "UI replay order", Schema: json.RawMessage(`{"type":"object"}`)}, testpg.TestEC())
	require.NoError(t, err)
	_, err = usecaseop.Run(ctx, testpg.NewUoW(t), etops.FinaliseEventTypeSchema(ets), etops.FinaliseSchemaCommand{EventTypeID: etEv.EventTypeID, Version: "1.0"}, testpg.TestEC())
	require.NoError(t, err)

	replays := subscription.NewReplayRepository(pool)
	uow := testpg.NewUoW(t)
	page := &Subscriptions{
		Subs: subs, Ops: SubscriptionOps{
			Repo: subs, UoW: uow,
			Creds: subops.CredentialRepos{Accounts: serviceaccount.NewRepository(pool), Connections: connection.NewRepository(pool), Apps: application.NewRepository(pool)},
		}, Pools: pools,
		Connections: connection.NewRepository(pool), EventTypes: ets, Apps: application.NewRepository(pool),
		Clients: client.NewRepository(pool), Shell: shellForTest(),
		Replays: replays,
		ReplayOps: ReplayOps{
			Subs: subs, Replays: replays, UoW: uow,
			Planner: subops.NewReplayPlanner(pool, subs, subops.ReplayLimits{MaxDays: 7, MaxEvents: 1_000_000}),
		},
	}
	do := func(q req) string {
		t.Helper()
		rec := serveMounted(t, anchorAdmin(), q, page)
		require.Equal(t, http.StatusOK, rec.Code, "%s %s: %s", q.method, q.target, rec.Body.String())
		return rec.Body.String()
	}
	do(req{method: http.MethodPost, target: "/ui/subscriptions/new", datastar: true, form: url.Values{
		"code": {"ui-replay-sub"}, "name": {"UI replay sub"}, "eventTypes": {etEv.EventTypeID}, "endpoint": {"https://hooks.example.com/replay"},
		"queue": {"DEFAULT"}, "dispatchPoolId": {created.PoolID}, "mode": {"IMMEDIATE"}, "maxAgeSeconds": {"600"}, "timeoutSeconds": {"15"}, "delaySeconds": {"0"},
	}})
	all, err := subs.FindWithFilters(context.Background(), nil, nil)
	require.NoError(t, err)
	var s *subscription.Subscription
	for i := range all {
		if all[i].Code == "ui-replay-sub" {
			s = &all[i]
		}
	}
	require.NotNil(t, s)
	base := "/ui/subscriptions/" + s.ID
	rows := func() []string {
		t.Helper()
		r, err := pool.Query(context.Background(), `SELECT status FROM msg_subscription_replays WHERE subscription_id = $1 ORDER BY created_at`, s.ID)
		require.NoError(t, err)
		defer r.Close()
		var out []string
		for r.Next() {
			var st string
			require.NoError(t, r.Scan(&st))
			out = append(out, st)
		}
		require.NoError(t, r.Err())
		return out
	}
	from := time.Now().UTC().Add(-2 * time.Hour).Format(windowMinuteLayout)

	assert.Contains(t, do(req{target: base + "/replay/preview?from=" + from, datastar: true}), "events")
	assert.Contains(t, do(req{target: base + "/replay/preview?from=2020-01-01T00:00", datastar: true}), "may start at most the maximum number of days back")
	assert.Empty(t, rows())

	body := do(req{method: http.MethodPost, target: base + "/replay", datastar: true, form: url.Values{"from": {from}}})
	assert.Equal(t, []string{"PENDING"}, rows())
	assert.Contains(t, body, "Waiting to start")
	assert.Contains(t, body, "Deliveries held")

	body = do(req{method: http.MethodPost, target: base + "/replay", datastar: true, form: url.Values{"from": {from}}})
	assert.Contains(t, body, "already has a replay pending or running")
	assert.Equal(t, []string{"PENDING"}, rows())

	live, err := replays.FindLive(context.Background(), s.ID)
	require.NoError(t, err)
	require.NotNil(t, live)
	body = do(req{method: http.MethodPost, target: base + "/replay/" + string(live.ID) + "/cancel", datastar: true, form: url.Values{}})
	assert.Equal(t, []string{"CANCELLED"}, rows())
	assert.Contains(t, body, "Cancelled")
	assert.NotContains(t, body, "Deliveries held")

	// A DISABLED subscription makes no jobs, so it is not replayed (a PAUSED
	// one is: its replayed jobs are held with the rest).
	_, err = pool.Exec(context.Background(), `UPDATE msg_subscriptions SET status = 'DISABLED' WHERE id = $1`, s.ID)
	require.NoError(t, err)
	body = do(req{method: http.MethodPost, target: base + "/replay", datastar: true, form: url.Values{"from": {from}}})
	assert.Contains(t, body, "the subscription is disabled; enable it first")
	assert.Equal(t, []string{"CANCELLED"}, rows())
}
