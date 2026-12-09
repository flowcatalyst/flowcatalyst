package sync_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	gosync "sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/flowcatalyst/go-sdk/client"
	"github.com/flowcatalyst/go-sdk/sync"
)

const skPath = "/api/applications/orders/searchable-keys/sync"

func keysSet(keys ...string) *sync.DefinitionSet {
	set := sync.ForApplication("orders")
	for _, k := range keys {
		set.AddSearchableKey(k)
	}
	return set
}

func TestSearchableKeysSyncSendsKeysAndReportsCounts(t *testing.T) {
	var mu gosync.Mutex
	var calls []call
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		mu.Lock()
		calls = append(calls, call{path: r.URL.Path, query: r.URL.RawQuery, body: map[string]any{"raw": string(raw)}})
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"applicationCode":"orders","created":1,"updated":0,"deleted":3,"unchanged":1,"syncedCodes":["order","shipment"]}`))
	}))
	defer srv.Close()
	s := sync.NewSynchronizer(client.New(srv.URL))

	// removeUnlisted on.
	out := s.Sync(context.Background(), keysSet("order", "shipment"), sync.WithRemoveUnlisted())
	require.False(t, out.HasErrors(), out.Errors())
	require.Len(t, calls, 1)
	assert.Equal(t, skPath, calls[0].path)
	assert.Equal(t, "removeUnlisted=true", calls[0].query)
	assert.JSONEq(t, `{"keys":["order","shipment"]}`, calls[0].body["raw"].(string))
	require.NotNil(t, out.SearchableKeys)
	assert.Equal(t, uint32(1), out.SearchableKeys.Created)
	assert.Equal(t, uint32(3), out.SearchableKeys.Deleted)
	assert.Equal(t, []string{"order", "shipment"}, out.SearchableKeys.SyncedCodes)

	// removeUnlisted off: no query.
	_ = s.Sync(context.Background(), keysSet("order", "shipment"), sync.DefaultOptions())
	require.Len(t, calls, 2)
	assert.Empty(t, calls[1].query)
}

func TestSearchableKeysNoRequestWhenEmptyOrOff(t *testing.T) {
	srv, calls := recordingPlatform(t, nil)
	s := sync.NewSynchronizer(client.New(srv.URL))

	out := s.Sync(context.Background(), keysSet(), sync.DefaultOptions())
	assert.Nil(t, out.SearchableKeys)

	opts := sync.DefaultOptions()
	opts.SyncSearchableKeys = false
	out = s.Sync(context.Background(), keysSet("order"), opts)
	assert.Nil(t, out.SearchableKeys)

	assert.Empty(t, calls(), "no keys or category off: no request")
}

func TestSearchableKeysDuplicatesSentOnce(t *testing.T) {
	srv, calls := recordingPlatform(t, nil)
	s := sync.NewSynchronizer(client.New(srv.URL))

	// Through the builder, and through the exported field set by hand.
	_ = s.Sync(context.Background(), keysSet("order", "shipment", "order"), sync.SearchableKeysOnly())
	hand := &sync.DefinitionSet{ApplicationCode: "orders", SearchableKeys: []string{"a", "b", "a"}}
	_ = s.Sync(context.Background(), hand, sync.SearchableKeysOnly())

	got := calls()
	require.Len(t, got, 2)
	assert.Equal(t, []any{"order", "shipment"}, got[0].body["keys"])
	assert.Equal(t, []any{"a", "b"}, got[1].body["keys"])
}

func TestSearchableKeysFailureSurfacesLikeEventTypes(t *testing.T) {
	for _, status := range []int{http.StatusBadRequest, http.StatusInternalServerError} {
		t.Run(strconv.Itoa(status), func(t *testing.T) {
			var paths []string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				paths = append(paths, r.URL.Path)
				if strings.HasSuffix(r.URL.Path, "/searchable-keys/sync") || strings.HasSuffix(r.URL.Path, "/event-types/sync") {
					w.WriteHeader(status)
					_, _ = w.Write([]byte(`{"error":"X","message":"nope"}`))
					return
				}
				_, _ = w.Write([]byte(`{"applicationCode":"orders"}`))
			}))
			defer srv.Close()
			s := sync.NewSynchronizer(client.New(srv.URL, client.WithRetry(1, 0)))

			et := s.Sync(context.Background(), sync.ForApplication("orders").
				AddEventType(sync.MakeEventType("orders:a:b:c", "C")), sync.EventTypesOnly())
			sk := s.Sync(context.Background(), keysSet("order"), sync.SearchableKeysOnly())

			require.True(t, et.HasErrors())
			require.True(t, sk.HasErrors())
			assert.Equal(t, map[string]string{"searchable_keys": sk.SearchableKeys.Error}, sk.Errors())
			// Same error type and text as an event-types failure (only the
			// path inside the message differs).
			assert.Contains(t, sk.SearchableKeys.Error, strconv.Itoa(status))
			assert.Equal(t,
				strings.ReplaceAll(et.EventTypes.Error, "event-types", "searchable-keys"),
				sk.SearchableKeys.Error)
		})
	}
}

func TestSearchableKeysRunAfterEventTypes(t *testing.T) {
	srv, calls := recordingPlatform(t, nil)
	set := keysSet("order").
		AddRole(sync.MakeRole("admin")).
		AddEventType(sync.MakeEventType("orders:sales:order:placed", "Order placed")).
		AddDispatchPool(sync.MakeDispatchPool("orders-pool", "Orders"))
	out := sync.NewSynchronizer(client.New(srv.URL)).Sync(context.Background(), set, sync.DefaultOptions())
	require.False(t, out.HasErrors(), out.Errors())

	var paths []string
	for _, c := range calls() {
		paths = append(paths, c.path)
	}
	base := "/api/applications/orders/"
	assert.Equal(t, []string{base + "roles/sync", base + "event-types/sync", skPath, base + "dispatch-pools/sync"}, paths)
}
