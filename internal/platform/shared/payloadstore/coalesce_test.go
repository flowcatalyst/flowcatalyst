package payloadstore

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// countingStore wraps an ObjectStore and counts Put calls, optionally blocking
// inside Put for testing cancellation and concurrency.
type countingStore struct {
	ObjectStore
	puts      atomic.Int32
	putDelay  time.Duration
	putHook   func(key string, data []byte)
	failAfter int32 // 0 = never fail
	failErr   error
}

func (c *countingStore) Put(ctx context.Context, key string, data []byte) error {
	n := c.puts.Add(1)
	if c.putHook != nil {
		c.putHook(key, data)
	}
	if c.putDelay > 0 {
		select {
		case <-time.After(c.putDelay):
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	if c.failAfter > 0 && n >= c.failAfter {
		return c.failErr
	}
	return c.ObjectStore.Put(ctx, key, data)
}

// Concurrent single-item Prepare calls for the same client coalesce into a
// single S3 segment PutObject, with contiguous ranges that each resolve back
// to the caller's exact payload.
func TestCoalesce_SameClientSharesOneSegment(t *testing.T) {
	mem := NewMemoryStore()
	store := &countingStore{ObjectStore: mem}
	cfg := DefaultConfig()
	cfg.CoalesceWindow = 40 * time.Millisecond
	s := newTestService(t, cfg, store)

	const n = 20
	payloads := make([][]byte, n)
	out := make([][]Prepared, n)
	start := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(n)
	for i := range n {
		payloads[i] = payloadOf(6000+i*13, byte(i))
		go func(i int) {
			defer wg.Done()
			<-start
			out[i] = s.Prepare(context.Background(), []Item{{
				ClientID:  "clt_A",
				CreatedAt: testNow,
				Data:      payloads[i],
			}})
		}(i)
	}
	close(start)
	wg.Wait()

	assert.Equal(t, int32(1), store.puts.Load(), "all %d concurrent calls should share one segment Put", n)
	assert.Len(t, mem.Keys(), 1)

	segKey := mem.Keys()[0]
	for i := range n {
		require.Len(t, out[i], 1)
		require.NoError(t, out[i][0].Err)
		require.True(t, out[i][0].Row.Offloaded())
		assert.Equal(t, segKey, out[i][0].Row.Ref.Key)
		assert.Equal(t, payloads[i], resolveRow(t, s, out[i][0].Row))
	}
}

// Concurrent calls for different clients never share a segment: each client
// gets its own prefix and object key.
func TestCoalesce_IsolatesClients(t *testing.T) {
	mem := NewMemoryStore()
	store := &countingStore{ObjectStore: mem}
	cfg := DefaultConfig()
	cfg.CoalesceWindow = 40 * time.Millisecond
	s := newTestService(t, cfg, store)

	clients := []string{"clt_A", "clt_B", "clt_C"}
	const perClient = 5
	start := make(chan struct{})
	var wg sync.WaitGroup
	results := make([]Prepared, len(clients)*perClient)
	items := make([][]byte, len(clients)*perClient)

	for ci, clt := range clients {
		for j := range perClient {
			idx := ci*perClient + j
			items[idx] = payloadOf(7000+idx, byte(idx))
			wg.Add(1)
			go func(idx int, clt string) {
				defer wg.Done()
				<-start
				results[idx] = s.Prepare(context.Background(), []Item{{
					ClientID:  clt,
					CreatedAt: testNow,
					Data:      items[idx],
				}})[0]
			}(idx, clt)
		}
	}
	close(start)
	wg.Wait()

	assert.Equal(t, int32(len(clients)), store.puts.Load(), "one coalesced segment per client")
	keysByClient := map[string]map[string]bool{}
	for ci, clt := range clients {
		keysByClient[clt] = map[string]bool{}
		for j := range perClient {
			idx := ci*perClient + j
			require.NoError(t, results[idx].Err)
			require.True(t, results[idx].Row.Offloaded())
			assert.Contains(t, results[idx].Row.Ref.Key, "v1/"+clt+"/")
			keysByClient[clt][results[idx].Row.Ref.Key] = true
			assert.Equal(t, items[idx], resolveRow(t, s, results[idx].Row))
		}
		assert.Len(t, keysByClient[clt], 1)
	}
}

// Reaching CoalesceMaxItems flushes immediately without waiting for the window.
func TestCoalesce_FlushesEarlyOnItemCap(t *testing.T) {
	mem := NewMemoryStore()
	store := &countingStore{ObjectStore: mem}
	cfg := DefaultConfig()
	cfg.CoalesceWindow = 500 * time.Millisecond // long enough to prove early flush
	cfg.CoalesceMaxItems = 4
	s := newTestService(t, cfg, store)

	t0 := time.Now()
	start := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(4)
	for i := range 4 {
		go func(i int) {
			defer wg.Done()
			<-start
			out := s.Prepare(context.Background(), []Item{{ClientID: "clt_A", CreatedAt: testNow, Data: payloadOf(6000, byte(i))}})
			require.NoError(t, out[0].Err)
			require.True(t, out[0].Row.Offloaded())
		}(i)
	}
	close(start)
	wg.Wait()

	assert.Less(t, time.Since(t0), 250*time.Millisecond, "should flush immediately on hitting maxItems")
	assert.Equal(t, int32(1), store.puts.Load())
}

// Reaching CoalesceMaxBytes splits into a fresh segment without waiting for the
// window.
func TestCoalesce_FlushesEarlyOnByteCap(t *testing.T) {
	mem := NewMemoryStore()
	store := &countingStore{ObjectStore: mem}
	cfg := DefaultConfig()
	cfg.Codec = CodecNone // predictable encoded size
	cfg.CoalesceWindow = 500 * time.Millisecond
	cfg.CoalesceMaxBytes = 12_000
	s := newTestService(t, cfg, store)

	t0 := time.Now()
	start := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(2)
	for i := range 2 {
		go func(i int) {
			defer wg.Done()
			<-start
			out := s.Prepare(context.Background(), []Item{{ClientID: "clt_A", CreatedAt: testNow, Data: payloadOf(7000, byte(i))}})
			require.NoError(t, out[0].Err)
			require.True(t, out[0].Row.Offloaded())
		}(i)
	}
	close(start)
	wg.Wait()

	// The two 7 KB items exceed 12 KB combined: the first flushes early when
	// the second arrives, and the second waits for the window (or flushes on
	// its own). Verify both are persisted in 2 segments.
	assert.Equal(t, int32(2), store.puts.Load())
	assert.GreaterOrEqual(t, time.Since(t0), 400*time.Millisecond)
}

// One caller cancelling its context stops waiting immediately without aborting
// the coalesced PutObject for its peer.
func TestCoalesce_CallerCancelDoesNotFailPeer(t *testing.T) {
	mem := NewMemoryStore()
	store := &countingStore{ObjectStore: mem, putDelay: 60 * time.Millisecond}
	cfg := DefaultConfig()
	cfg.CoalesceWindow = 25 * time.Millisecond
	s := newTestService(t, cfg, store)

	cctx, cancel := context.WithCancel(context.Background())
	peerData := payloadOf(7000, 2)
	var peerOut, cancelOut []Prepared
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		cancelOut = s.Prepare(cctx, []Item{{ClientID: "clt_A", CreatedAt: testNow, Data: payloadOf(7000, 1)}})
	}()
	go func() {
		defer wg.Done()
		peerOut = s.Prepare(context.Background(), []Item{{ClientID: "clt_A", CreatedAt: testNow, Data: peerData}})
	}()
	time.Sleep(5 * time.Millisecond)
	cancel()
	wg.Wait()

	// Cancelled caller fell back inline (since 7000 <= InlineMaxBytes), while
	// peer succeeded and got an offloaded reference that resolves cleanly.
	require.Len(t, cancelOut, 1)
	require.NoError(t, cancelOut[0].Err)
	assert.False(t, cancelOut[0].Row.Offloaded())

	require.Len(t, peerOut, 1)
	require.NoError(t, peerOut[0].Err)
	require.True(t, peerOut[0].Row.Offloaded())
	assert.Equal(t, peerData, resolveRow(t, s, peerOut[0].Row))
}

// When a coalesced segment Put fails, every caller sharing it applies the normal
// fallback (inline up to InlineMaxBytes, ErrStoreUnavailable above).
func TestCoalesce_StoreFailureNotifiesAllCallers(t *testing.T) {
	store := &failingStore{err: errors.New("s3 down")}
	cfg := DefaultConfig()
	cfg.InlineMaxBytes = 10_000
	cfg.MaxBytes = 50_000
	cfg.CoalesceWindow = 30 * time.Millisecond
	s := newTestService(t, cfg, store)

	var smallOut, largeOut []Prepared
	start := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		<-start
		smallOut = s.Prepare(context.Background(), []Item{{ClientID: "clt_A", Data: payloadOf(6000, 1)}})
	}()
	go func() {
		defer wg.Done()
		<-start
		largeOut = s.Prepare(context.Background(), []Item{{ClientID: "clt_A", Data: payloadOf(20_000, 2)}})
	}()
	close(start)
	wg.Wait()

	assert.Equal(t, int32(1), store.puts.Load(), "both callers shared the single failed Put attempt")
	require.NoError(t, smallOut[0].Err)
	assert.False(t, smallOut[0].Row.Offloaded(), "small payload fell back inline")
	assert.ErrorIs(t, largeOut[0].Err, ErrStoreUnavailable)
}

// CoalesceWindow=0 disables coalescing: each Prepare writes immediately.
func TestCoalesce_DisabledWhenWindowZero(t *testing.T) {
	mem := NewMemoryStore()
	store := &countingStore{ObjectStore: mem}
	cfg := DefaultConfig()
	cfg.CoalesceWindow = 0
	s := newTestService(t, cfg, store)
	assert.Nil(t, s.coalescer)

	for i := range 3 {
		out := s.Prepare(context.Background(), []Item{{ClientID: "clt_A", Data: payloadOf(6000, byte(i))}})
		require.NoError(t, out[0].Err)
		require.True(t, out[0].Row.Offloaded())
	}
	assert.Equal(t, int32(3), store.puts.Load(), fmt.Sprintf("puts=%d", store.puts.Load()))
}
