//go:build integration

package server

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/dispatchjob"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/event"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/searchkey"
	skops "github.com/flowcatalyst/flowcatalyst-go/internal/platform/searchkey/operations"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/platformsink"
	"github.com/flowcatalyst/flowcatalyst-go/internal/stream"
	"github.com/flowcatalyst/flowcatalyst-go/internal/testpg"
	"github.com/flowcatalyst/go-sdk/usecaseop"
	"github.com/flowcatalyst/go-sdk/usecasepgx"
)

// The server's own stream processor indexes declared searchable keys: a key
// declared through the operation while the server runs reaches the running
// projectors through the cache's notification listener, and an event and a
// job inserted afterwards are findable by key and value. Pins the wiring (the
// cache is constructed and started by StartStreamProcessorWithHealth and given
// to both projectors), not a worker a test builds by hand.
func TestStreamProcessorIndexesDeclaredSearchKeys(t *testing.T) {
	pool := testpg.ScratchDB(t, "sk_server")
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	t.Cleanup(func() {
		cancel()
		<-done
	})
	healths := stream.NewHealthService()
	go func() {
		defer close(done)
		StartStreamProcessorWithHealth(ctx, pool, EnvCfg{StreamEventsEnabled: true, StreamDispatchJobsEnabled: true}, healths)
	}()

	// Declared while the server runs: only the notification can tell it.
	// Retry the wait for the cache's own LISTEN to be up by declaring after a
	// short pause, then insert the records once the declaration is committed.
	time.Sleep(time.Second)
	_, err := usecaseop.Run(testpg.AnchorCtx(), usecasepgx.New(pool, platformsink.New()),
		skops.DeclareSearchableKey(searchkey.NewRepository(pool)),
		skops.DeclareCommand{ApplicationCode: "acme", Key: "order"}, testpg.TestEC())
	require.NoError(t, err)
	time.Sleep(time.Second) // the cache reloads on the notification

	client := "clt_srvkeys000001"
	_, err = pool.Exec(ctx,
		`INSERT INTO msg_events (id, type, source, time, client_id, context_data)
		 VALUES ('0SRVKEY000001', 'acme:shop:order:placed', 'test://keys', now(), $1,
		         '[{"key":"order","value":"124566"},{"key":"sku","value":"ZZ"}]'::jsonb)`, client)
	require.NoError(t, err)
	_, err = pool.Exec(ctx,
		`INSERT INTO msg_dispatch_jobs (id, code, target_url, status, client_id, metadata, created_at, updated_at)
		 VALUES ('0SRVKEYJOB001', 'acme:shop:order:sync', 'http://x', 'PENDING', $1,
		         '[{"key":"order","value":"124566"}]'::jsonb, now(), now())`, client)
	require.NoError(t, err)

	q := event.KeyQuery{ClientID: client, Key: "order", Value: "124566"}
	require.Eventually(t, func() bool {
		res, err := event.NewRepository(pool).FindByKey(ctx, q, nil, event.FilterParams{})
		return err == nil && len(res.Events) == 1 && res.Events[0].ID == "0SRVKEY000001"
	}, 30*time.Second, 200*time.Millisecond, "the server's event projection indexes the declared key")
	require.Eventually(t, func() bool {
		res, err := dispatchjob.NewRepository(pool).FindByKey(ctx, q, nil, dispatchjob.FilterParams{})
		return err == nil && len(res.Jobs) == 1 && res.Jobs[0].ID == "0SRVKEYJOB001"
	}, 30*time.Second, 200*time.Millisecond, "the server's job projection indexes the declared key")

	var n int
	require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM msg_event_search_keys WHERE key = 'sku'`).Scan(&n))
	assert.Zero(t, n, "an undeclared key is not indexed")
	var names []string
	for _, s := range healths.Aggregate().Streams {
		names = append(names, s.Name)
	}
	assert.Contains(t, names, "event_projection")
}
