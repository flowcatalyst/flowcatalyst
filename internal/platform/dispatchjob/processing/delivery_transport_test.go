package processing

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/flowcatalyst/flowcatalyst-go/internal/netguard"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/dispatchjob"
)

func TestDeliver_ConcurrentDeliveriesToOneHTTP1TargetReuseConnections(t *testing.T) {
	var newConns atomic.Int64
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ack":true}`))
	}))
	srv.Config.ConnState = func(_ net.Conn, s http.ConnState) {
		if s == http.StateNew {
			newConns.Add(1)
		}
	}
	srv.Start()
	defer srv.Close()

	h := New(nil, nil)
	payload := `{"a":1}`
	const workers, perWorker = 32, 25

	var wg sync.WaitGroup
	var failures atomic.Int64
	for range workers {
		wg.Go(func() {
			for range perWorker {
				job := &dispatchjob.DispatchJob{ID: "dsj_reuse", Code: "t:t:t", TargetURL: srv.URL, DataOnly: true, Payload: &payload}
				if res := h.deliver(context.Background(), job); !res.success {
					failures.Add(1)
				}
			}
		})
	}
	wg.Wait()

	assert.Zero(t, failures.Load(), "every delivery should succeed")
	assert.LessOrEqual(t, newConns.Load(), int64(2*workers),
		"deliveries should reuse idle connections; saw %d new connections for %d deliveries", newConns.Load(), workers*perWorker)
}

func TestNew_BothDeliveryClientsKeepRaisedIdleConnectionLimits(t *testing.T) {
	cases := map[string]*Handler{
		"New":                  New(nil, nil),
		"WithDeliveryPolicies": New(nil, nil).WithDeliveryPolicies(netguard.Default, netguard.Internal),
	}
	for name, h := range cases {
		for cname, c := range map[string]*http.Client{"client": h.client, "fnClient": h.fnClient} {
			tr, ok := c.Transport.(*http.Transport)
			require.True(t, ok, "%s/%s transport", name, cname)
			assert.Equal(t, deliveryMaxIdleConnsPerHost, tr.MaxIdleConnsPerHost, "%s/%s MaxIdleConnsPerHost", name, cname)
			assert.Equal(t, deliveryMaxIdleConns, tr.MaxIdleConns, "%s/%s MaxIdleConns", name, cname)
		}
	}
}

func TestGuardedTransport_KeepsIdleTimeoutAndHTTP2FromDefaultTransport(t *testing.T) {
	tr := guardedTransport(netguard.Default)
	assert.NotZero(t, tr.IdleConnTimeout)
	assert.True(t, tr.ForceAttemptHTTP2)
}
