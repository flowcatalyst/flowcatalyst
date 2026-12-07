package payloadstore

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// memSharedCache is an in-memory SharedCache for unit tests, recording gets,
// sets, and TTLs, and optionally returning errors.
type memSharedCache struct {
	mu      sync.Mutex
	entries map[string][]byte
	lastTTL time.Duration
	gets    atomic.Int32
	sets    atomic.Int32
	getErr  error
	setErr  error
}

func newMemSharedCache() *memSharedCache {
	return &memSharedCache{entries: map[string][]byte{}}
}

func (m *memSharedCache) Get(_ context.Context, id string) ([]byte, bool, error) {
	m.gets.Add(1)
	if m.getErr != nil {
		return nil, false, m.getErr
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	b, ok := m.entries[id]
	if !ok {
		return nil, false, nil
	}
	return append([]byte(nil), b...), true, nil
}

func (m *memSharedCache) SetBatch(_ context.Context, entries []sharedCacheEntry, ttl time.Duration) error {
	m.sets.Add(1)
	if m.setErr != nil {
		return m.setErr
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.lastTTL = ttl
	for _, e := range entries {
		m.entries[e.id] = append([]byte(nil), e.data...)
	}
	return nil
}

func (m *memSharedCache) Close() error { return nil }

// countingGetStore wraps MemoryStore and counts GetRange calls.
type countingGetStore struct {
	*MemoryStore
	gets atomic.Int32
}

func (c *countingGetStore) GetRange(ctx context.Context, key string, offset, length int64) ([]byte, error) {
	c.gets.Add(1)
	return c.MemoryStore.GetRange(ctx, key, offset, length)
}

// Write-through from Prepare on replica A is served directly from the shared
// cache on replica B with ZERO object-store GetRange calls.
func TestSharedCache_CrossReplicaHitAvoidsObjectStoreGet(t *testing.T) {
	store := &countingGetStore{MemoryStore: NewMemoryStore()}
	shared := newMemSharedCache()

	cfg := DefaultConfig()
	cfg.CoalesceWindow = 0
	writer := newTestService(t, cfg, store).UseSharedCache(shared)
	reader := newTestService(t, cfg, store).UseSharedCache(shared) // separate in-process LRU

	raw := payloadOf(12_000, 7)
	out := writer.Prepare(context.Background(), []Item{{ClientID: "clt_A", CreatedAt: testNow, Data: raw}})
	require.NoError(t, out[0].Err)
	require.True(t, out[0].Row.Offloaded())
	assert.Equal(t, int32(1), shared.sets.Load(), "Prepare writes compressed payload to shared cache")
	assert.Equal(t, DefaultRedisCacheTTL, shared.lastTTL)

	beforeHits := counterValue(sharedCacheHitsTotal)
	got := resolveRow(t, reader, out[0].Row)
	assert.Equal(t, raw, got)
	assert.Equal(t, int32(0), store.gets.Load(), "reader must not hit S3 when shared cache has the payload")
	assert.InDelta(t, 1, counterValue(sharedCacheHitsTotal)-beforeHits, 0)
}

// Payloads whose compressed size exceeds RedisCacheMaxEntryBytes are not
// written to the shared cache and resolve cleanly from the object store.
func TestSharedCache_SkipsEntriesOverMaxEntryBytes(t *testing.T) {
	store := &countingGetStore{MemoryStore: NewMemoryStore()}
	shared := newMemSharedCache()

	cfg := DefaultConfig()
	cfg.Codec = CodecNone // predictable size
	cfg.CoalesceWindow = 0
	cfg.RedisCacheMaxEntryBytes = 8_000
	s := newTestService(t, cfg, store).UseSharedCache(shared)

	small := payloadOf(6_000, 1)
	large := payloadOf(10_000, 2)
	out := s.Prepare(context.Background(), []Item{
		{ClientID: "clt_A", CreatedAt: testNow, Data: small},
		{ClientID: "clt_A", CreatedAt: testNow, Data: large},
	})
	require.NoError(t, out[0].Err)
	require.NoError(t, out[1].Err)

	// Small hits shared cache (0 S3 GETs), large misses shared cache (1 S3 GET).
	assert.Equal(t, small, resolveRow(t, s, out[0].Row))
	assert.Equal(t, int32(0), store.gets.Load())
	assert.Equal(t, large, resolveRow(t, s, out[1].Row))
	assert.Equal(t, int32(1), store.gets.Load())
}

// A corrupted entry in the shared cache fails CRC-32C verification and falls
// through transparently to the object store without failing delivery.
func TestSharedCache_CorruptedEntryFallsBackToObjectStore(t *testing.T) {
	store := &countingGetStore{MemoryStore: NewMemoryStore()}
	shared := newMemSharedCache()

	cfg := DefaultConfig()
	cfg.CoalesceWindow = 0
	s := newTestService(t, cfg, store).UseSharedCache(shared)

	raw := payloadOf(10_000, 3)
	out := s.Prepare(context.Background(), []Item{{ClientID: "clt_A", CreatedAt: testNow, Data: raw}})
	require.NoError(t, out[0].Err)

	// Corrupt the cached bytes in place.
	shared.mu.Lock()
	shared.entries[out[0].Row.ID][0] ^= 0xFF
	shared.mu.Unlock()

	got := resolveRow(t, s, out[0].Row)
	assert.Equal(t, raw, got)
	assert.Equal(t, int32(1), store.gets.Load(), "corrupted cache entry must fall through to S3")
}

// Shared cache errors on both write and read are non-fatal and fall back to
// the object store cleanly.
func TestSharedCache_ErrorsAreNonFatal(t *testing.T) {
	store := &countingGetStore{MemoryStore: NewMemoryStore()}
	shared := newMemSharedCache()
	shared.setErr = errors.New("valkey timeout")
	shared.getErr = errors.New("valkey refused")

	cfg := DefaultConfig()
	cfg.CoalesceWindow = 0
	s := newTestService(t, cfg, store).UseSharedCache(shared)

	setErrsBefore := counterValue(sharedCacheErrors.WithLabelValues(opSet))
	getErrsBefore := counterValue(sharedCacheErrors.WithLabelValues(opGet))

	raw := payloadOf(9_000, 5)
	out := s.Prepare(context.Background(), []Item{{ClientID: "clt_A", CreatedAt: testNow, Data: raw}})
	require.NoError(t, out[0].Err)
	require.True(t, out[0].Row.Offloaded())

	assert.Equal(t, raw, resolveRow(t, s, out[0].Row))
	assert.Equal(t, int32(1), store.gets.Load())
	assert.GreaterOrEqual(t, counterValue(sharedCacheErrors.WithLabelValues(opSet))-setErrsBefore, float64(1))
	assert.GreaterOrEqual(t, counterValue(sharedCacheErrors.WithLabelValues(opGet))-getErrsBefore, float64(1))
}

// On an S3 miss (e.g. after TTL expiry), Resolve backfills the shared cache so
// a fan-out sibling or retry on another replica does not hit S3 again.
func TestSharedCache_BackfillsOnObjectStoreMiss(t *testing.T) {
	store := &countingGetStore{MemoryStore: NewMemoryStore()}
	shared := newMemSharedCache()

	cfg := DefaultConfig()
	cfg.CoalesceWindow = 0
	writer := newTestService(t, cfg, store) // wrote without shared cache
	replicaA := newTestService(t, cfg, store).UseSharedCache(shared)
	replicaB := newTestService(t, cfg, store).UseSharedCache(shared)

	raw := payloadOf(11_000, 9)
	out := writer.Prepare(context.Background(), []Item{{ClientID: "clt_A", CreatedAt: testNow, Data: raw}})
	require.NoError(t, out[0].Err)

	// Replica A misses shared cache -> reads S3 (1 GET) -> backfills shared cache.
	assert.Equal(t, raw, resolveRow(t, replicaA, out[0].Row))
	assert.Equal(t, int32(1), store.gets.Load())

	// Replica B hits the backfilled shared cache -> 0 additional S3 GETs.
	assert.Equal(t, raw, resolveRow(t, replicaB, out[0].Row))
	assert.Equal(t, int32(1), store.gets.Load())
}
