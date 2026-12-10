//go:build integration

package event_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/event"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/searchkey"
	"github.com/flowcatalyst/flowcatalyst-go/internal/testpg"
)

// A client-scoped caller querying NoClient must neither have hidden platform:*
// events crowd out visible client-less application events nor observe
// CapReached = true solely because of hidden platform:* events.
func TestFindByKey_NoClientScopedExcludesPlatformBeforeCap(t *testing.T) {
	ctx := context.Background()
	pool := testpg.Pool(t)
	repo := event.NewRepository(pool)

	now := time.Now().UTC().Truncate(time.Microsecond)
	keyVal := fmt.Sprintf("m2-%d", now.UnixNano())
	onlyPlatformVal := fmt.Sprintf("m2p-%d", now.UnixNano())

	seed := func(id, app, typ, val string, at time.Time) {
		t.Helper()
		_, err := pool.Exec(ctx,
			`INSERT INTO msg_events_read (id, spec_version, type, source, time, created_at, application, subdomain, aggregate)
			 VALUES ($1, '1.0', $2, 'test://m2', $3, $3, $4, 'sub', 'agg')`,
			id, typ, at, app)
		require.NoError(t, err)
		_, err = pool.Exec(ctx,
			`INSERT INTO msg_event_search_keys (client_id, key, value, created_at, event_id)
			 VALUES ('', 'order', $1, $2, $3)`,
			val, at, id)
		require.NoError(t, err)
	}

	// Two newer platform:* events and one older non-platform application event.
	p1 := fmt.Sprintf("0M2P1%08d", now.UnixNano()%100_000_000)
	p2 := fmt.Sprintf("0M2P2%08d", now.UnixNano()%100_000_000)
	appEv := fmt.Sprintf("0M2A1%08d", now.UnixNano()%100_000_000)
	seed(p1, "platform", "platform:admin:user:updated", keyVal, now.Add(-1*time.Minute))
	seed(p2, "platform", "platform:admin:user:updated", keyVal, now.Add(-2*time.Minute))
	seed(appEv, "acme", "acme:shop:order:placed", keyVal, now.Add(-3*time.Minute))

	// Three platform-only events (no non-platform events at all).
	for i := range 3 {
		id := fmt.Sprintf("0M2O%d%08d", i, now.UnixNano()%100_000_000)
		seed(id, "platform", "platform:admin:role:updated", onlyPlatformVal, now.Add(-time.Duration(i+1)*time.Minute))
	}

	// Anchor sees platform events and hits the cap of 2.
	anchorRes, err := repo.FindByKey(ctx, event.KeyQuery{
		ClientID: searchkey.NoClient, Key: "order", Value: keyVal, Limit: 2,
	}, nil, event.FilterParams{})
	require.NoError(t, err)
	assert.True(t, anchorRes.CapReached, "anchor sees all 3 rows so cap of 2 is reached")
	assert.Len(t, anchorRes.Events, 2)

	// Client-scoped caller sees the older non-platform event (not crowded out)
	// and CapReached is false.
	scoped := []string{"clt_m2scoped00001"}
	scopedRes, err := repo.FindByKey(ctx, event.KeyQuery{
		ClientID: searchkey.NoClient, Key: "order", Value: keyVal, Limit: 2,
	}, &scoped, event.FilterParams{})
	require.NoError(t, err)
	assert.False(t, scopedRes.CapReached, "hidden platform events must not trigger CapReached")
	require.Len(t, scopedRes.Events, 1)
	assert.Equal(t, appEv, scopedRes.Events[0].ID)

	// Client-scoped caller querying a value present only on 3 platform events
	// sees empty results and CapReached == false (no side-channel leak).
	leakRes, err := repo.FindByKey(ctx, event.KeyQuery{
		ClientID: searchkey.NoClient, Key: "order", Value: onlyPlatformVal, Limit: 2,
	}, &scoped, event.FilterParams{})
	require.NoError(t, err)
	assert.False(t, leakRes.CapReached, "platform-only matches must not leak CapReached")
	assert.Empty(t, leakRes.Events)
}
