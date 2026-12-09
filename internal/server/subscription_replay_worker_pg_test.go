//go:build integration

package server

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/flowcatalyst/flowcatalyst-go/internal/stream"
	"github.com/flowcatalyst/flowcatalyst-go/internal/testpg"
)

// The stream processor runs the subscription replay worker: a replay
// requested through the console is picked up and finished by the server, not
// only by a worker a test constructs. (The worker's own behaviour is covered in
// internal/stream; this pins the wiring.)
func TestStreamProcessorRunsTheReplayWorker(t *testing.T) {
	pool := testpg.Pool(t)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	t.Cleanup(func() {
		cancel()
		<-done
	})

	const sub, replay = "sub_srvreplay0001", "srp_srvreplay0001"
	_, err := pool.Exec(ctx,
		`INSERT INTO msg_subscriptions (id, code, name, target, status, mode, source)
		 VALUES ($1, $1, $1, 'https://hooks.acme.test/replay', 'ACTIVE', 'IMMEDIATE', 'UI')`, sub)
	require.NoError(t, err)
	_, err = pool.Exec(ctx,
		`INSERT INTO msg_subscription_event_types (subscription_id, event_type_code)
		 VALUES ($1, 'acme:srvreplay:order:created')`, sub)
	require.NoError(t, err)
	// Requested a minute ago, so its settle time has passed; it has no events
	// to raise, which is enough to see the worker start and finish it.
	_, err = pool.Exec(ctx,
		`INSERT INTO msg_subscription_replays (id, subscription_id, from_at, to_at, status)
		 VALUES ($1, $2, NOW() - interval '1 day', NOW() - interval '1 minute', 'PENDING')`, replay, sub)
	require.NoError(t, err)

	healths := stream.NewHealthService()
	go func() {
		defer close(done)
		StartStreamProcessorWithHealth(ctx, pool, EnvCfg{StreamFanOutEnabled: true}, healths)
	}()

	require.Eventually(t, func() bool {
		var status string
		if err := pool.QueryRow(ctx, `SELECT status FROM msg_subscription_replays WHERE id = $1`, replay).Scan(&status); err != nil {
			return false
		}
		return status == "COMPLETED"
	}, 30*time.Second, 250*time.Millisecond, "the server's replay worker finishes a pending replay")

	var names []string
	for _, s := range healths.Aggregate().Streams {
		names = append(names, s.Name)
	}
	require.Contains(t, names, "subscription_replay")
}
