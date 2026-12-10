package flags_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/flowcatalyst/go-sdk/client"
	"github.com/flowcatalyst/go-sdk/flags"
)

func TestSync(t *testing.T) {
	var gotPath, gotAuth string
	var gotBody flags.SyncFlagsRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotAuth = r.Header.Get("Authorization")
		raw, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		require.NoError(t, json.Unmarshal(raw, &gotBody))
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"applicationCode":"orders","created":2,"updated":0,"orphaned":0,"syncedKeys":["locating.enabled","routing.solver"],"revision":"1"}`))
	}))
	defer srv.Close()

	fc := flags.New(client.New(srv.URL, client.WithToken("tok-123")))
	res, err := fc.Sync(context.Background(), "orders", &flags.SyncFlagsRequest{
		Flags: []flags.SyncFlagInput{
			{Key: "locating.enabled", ValueType: flags.ValueBool, DefaultValue: false, Governance: flags.GovernanceClientManaged},
			{Key: "routing.solver", ValueType: flags.ValueEnum, AllowedValues: []string{"standard", "vroom"}, DefaultValue: "standard"},
		},
	})
	require.NoError(t, err)
	assert.Equal(t, "/api/applications/orders/flags/sync", gotPath)
	assert.Equal(t, "Bearer tok-123", gotAuth)
	require.Len(t, gotBody.Flags, 2)
	assert.Equal(t, false, gotBody.Flags[0].DefaultValue)
	assert.Equal(t, uint32(2), res.Created)
	assert.Equal(t, "1", res.Revision)
}

func TestFetchSnapshotAndConditional304(t *testing.T) {
	var seenINM []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/api/applications/orders/flags/snapshot", r.URL.Path)
		inm := r.Header.Get("If-None-Match")
		seenINM = append(seenINM, inm)
		if inm == `"7"` {
			w.Header().Set("ETag", `"7"`)
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("ETag", `"7"`)
		_, _ = w.Write([]byte(`{
			"application": "orders",
			"revision": "7",
			"flags": [
				{
					"key": "locating.enabled",
					"valueType": "BOOL",
					"killed": false,
					"defaultValue": false,
					"salt": "s1",
					"clientOverrides": {
						"clt_01": { "clientIdentifier": "acme", "value": true, "locked": true }
					}
				}
			]
		}`))
	}))
	defer srv.Close()

	fc := flags.New(client.New(srv.URL, client.WithToken("tok")))

	snap, changed, err := fc.FetchSnapshot(context.Background(), "orders", "")
	require.NoError(t, err)
	require.True(t, changed)
	require.NotNil(t, snap)
	assert.Equal(t, "7", snap.Revision)
	require.Len(t, snap.Flags, 1)
	assert.Equal(t, false, snap.Flags[0].DefaultValue)
	assert.Equal(t, true, snap.Flags[0].ClientOverrides["clt_01"].Value)
	assert.Equal(t, "acme", snap.Flags[0].ClientOverrides["clt_01"].ClientIdentifier)

	// Conditional fetch with unchanged revision returns (nil, false, nil).
	snap2, changed2, err := fc.FetchSnapshot(context.Background(), "orders", "7")
	require.NoError(t, err)
	assert.False(t, changed2)
	assert.Nil(t, snap2)
	assert.Equal(t, []string{"", `"7"`}, seenINM)
}

func TestWatchSSE(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/api/applications/orders/flags/watch", r.URL.Path)
		assert.Equal(t, "text/event-stream", r.Header.Get("Accept"))
		assert.Equal(t, "Bearer tok", r.Header.Get("Authorization"))
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		fl, _ := w.(http.Flusher)
		_, _ = fmt.Fprint(w, "event: rev\ndata: {\"revision\":\"3\"}\n\n")
		fl.Flush()
		_, _ = fmt.Fprint(w, ": keepalive\n\n")
		fl.Flush()
		_, _ = fmt.Fprint(w, "event: rev\ndata: {\"revision\":\"4\"}\n\n")
		fl.Flush()
		<-r.Context().Done()
	}))
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	var revs []string
	fc := flags.New(client.New(srv.URL, client.WithToken("tok")))
	err := fc.Watch(ctx, "orders", func(rev string) {
		revs = append(revs, rev)
		if len(revs) == 2 {
			cancel()
		}
	})
	require.NoError(t, err)
	assert.Equal(t, []string{"3", "4"}, revs)
}

func TestClientOverrideSetAndDeleteWithOnBehalfOf(t *testing.T) {
	var putOBO, delOBO string
	var gotPutBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/api/applications/orders/flags/locating.enabled/clients/acme", r.URL.Path)
		switch r.Method {
		case http.MethodPut:
			putOBO = r.Header.Get(client.OnBehalfOfHeader)
			raw, _ := io.ReadAll(r.Body)
			require.NoError(t, json.Unmarshal(raw, &gotPutBody))
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"ffo_01","flagId":"ffg_01","clientId":"clt_01","clientIdentifier":"acme","value":false,"subRules":[],"locked":false,"version":1}`))
		case http.MethodDelete:
			delOBO = r.Header.Get(client.OnBehalfOfHeader)
			w.WriteHeader(http.StatusNoContent)
		}
	}))
	defer srv.Close()

	fc := flags.New(client.New(srv.URL, client.WithToken("tok")))
	ctx := client.WithOnBehalfOf(context.Background(), "alice@acme.com")

	ov, err := fc.SetClientOverride(ctx, "orders", "locating.enabled", "acme", &flags.SetClientOverrideRequest{
		Value: false,
	})
	require.NoError(t, err)
	assert.Equal(t, "alice@acme.com", putOBO)
	assert.Equal(t, false, gotPutBody["value"])
	assert.Equal(t, false, ov.Value)

	err = fc.DeleteClientOverride(ctx, "orders", "locating.enabled", "acme")
	require.NoError(t, err)
	assert.Equal(t, "alice@acme.com", delOBO)
}

func TestWatchIdleTimeoutTerminatesStalledStream(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		fl, _ := w.(http.Flusher)
		_, _ = fmt.Fprint(w, "event: rev\ndata: {\"revision\":\"1\"}\n\n")
		fl.Flush()
		// Stall indefinitely until client closes/cancels.
		<-r.Context().Done()
	}))
	defer srv.Close()

	fc := flags.New(client.New(srv.URL, client.WithToken("tok")))
	fc.IdleTimeout = 80 * time.Millisecond

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	var revs []string
	start := time.Now()
	err := fc.Watch(ctx, "orders", func(rev string) {
		revs = append(revs, rev)
	})
	elapsed := time.Since(start)
	assert.ErrorIs(t, err, flags.ErrWatchIdleTimeout)
	assert.Equal(t, []string{"1"}, revs)
	assert.Less(t, elapsed, time.Second)
}

func TestWatchIdleTimeoutResetsOnKeepalive(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		fl, _ := w.(http.Flusher)
		for range 4 {
			_, _ = fmt.Fprint(w, ": keepalive\n\n")
			fl.Flush()
			select {
			case <-r.Context().Done():
				return
			case <-time.After(35 * time.Millisecond):
			}
		}
		_, _ = fmt.Fprint(w, "event: rev\ndata: {\"revision\":\"9\"}\n\n")
		fl.Flush()
		<-r.Context().Done()
	}))
	defer srv.Close()

	fc := flags.New(client.New(srv.URL, client.WithToken("tok")))
	fc.IdleTimeout = 100 * time.Millisecond

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	var got string
	err := fc.Watch(ctx, "orders", func(rev string) {
		got = rev
		cancel()
	})
	require.NoError(t, err)
	assert.Equal(t, "9", got)
}
