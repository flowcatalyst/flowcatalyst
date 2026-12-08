package sync_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/flowcatalyst/go-sdk/client"
	"github.com/flowcatalyst/go-sdk/sync"
)

func TestSynchronizerSyncsFlagsCategory(t *testing.T) {
	var gotPath string
	var gotBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &gotBody)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"applicationCode":"orders","created":1,"updated":1,"orphaned":1,"syncedKeys":["locating.enabled","routing.solver"],"revision":"5"}`))
	}))
	defer srv.Close()

	set := sync.ForApplication("orders").
		AddFlag(sync.MakeBoolFlag("locating.enabled", false).
			WithDescription("Enable locating").
			WithGovernance("CLIENT_MANAGED").
			ExposeToClientEnabled()).
		AddFlag(sync.MakeEnumFlag("routing.solver", "standard", "standard", "vroom").
			WithLifecycle("EXPERIMENT").
			WithReviewAfter("2026-09-01"))

	res := sync.NewSynchronizer(client.New(srv.URL)).Sync(context.Background(), set, sync.FlagsOnly())
	require.False(t, res.HasErrors(), res.Errors())
	assert.Equal(t, "/api/applications/orders/flags/sync", gotPath)
	require.NotNil(t, res.Flags)
	assert.Equal(t, uint32(1), res.Flags.Created)
	assert.Equal(t, uint32(1), res.Flags.Updated)
	assert.Equal(t, uint32(1), res.Flags.Deleted)
	assert.Equal(t, []string{"locating.enabled", "routing.solver"}, res.Flags.SyncedCodes)

	items := gotBody["flags"].([]any)
	require.Len(t, items, 2)
	first := items[0].(map[string]any)
	assert.Equal(t, "locating.enabled", first["key"])
	assert.Equal(t, "BOOL", first["valueType"])
	assert.Equal(t, false, first["defaultValue"])
	assert.Equal(t, "CLIENT_MANAGED", first["governance"])
	assert.Equal(t, true, first["exposeToClient"])
}
