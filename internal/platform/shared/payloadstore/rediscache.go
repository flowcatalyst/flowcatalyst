package payloadstore

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/redis/go-redis/v9"
)

const (
	redisKeyPrefix      = "fc:pl:"
	redisConnectTimeout = 2 * time.Second
	redisOpTimeout      = 250 * time.Millisecond
)

// sharedCacheEntry is one compressed payload to write to the shared hot cache.
type sharedCacheEntry struct {
	id   string
	data []byte
}

// SharedCache is the optional distributed hot cache (Valkey/Redis) sitting in
// front of the object store. It stores compressed payload bytes keyed by
// payload id for a short TTL so delivery callbacks across replicas hit Valkey
// instead of issuing S3 GetObject calls. Every operation is best-effort: errors
// fall back transparently to the object store.
type SharedCache interface {
	Get(ctx context.Context, id string) ([]byte, bool, error)
	SetBatch(ctx context.Context, entries []sharedCacheEntry, ttl time.Duration) error
	Close() error
}

type redisSharedCache struct {
	client *redis.Client
}

// openRedisSharedCache dials url (redis:// or rediss://), confirms liveness
// with PING, and returns a SharedCache. Errors are non-fatal for callers: the
// service logs a warning and runs without the shared cache.
func openRedisSharedCache(ctx context.Context, rawURL string) (SharedCache, error) {
	opts, err := redis.ParseURL(rawURL)
	if err != nil {
		return nil, fmt.Errorf("invalid redis url: %w", err)
	}
	client := redis.NewClient(opts)
	pingCtx, cancel := context.WithTimeout(ctx, redisConnectTimeout)
	defer cancel()
	if err := client.Ping(pingCtx).Err(); err != nil {
		_ = client.Close()
		return nil, fmt.Errorf("redis ping: %w", err)
	}
	return &redisSharedCache{client: client}, nil
}

func (c *redisSharedCache) Get(ctx context.Context, id string) ([]byte, bool, error) {
	opCtx, cancel := context.WithTimeout(ctx, redisOpTimeout)
	defer cancel()
	b, err := c.client.Get(opCtx, redisKeyPrefix+id).Bytes()
	if errors.Is(err, redis.Nil) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	return b, true, nil
}

func (c *redisSharedCache) SetBatch(ctx context.Context, entries []sharedCacheEntry, ttl time.Duration) error {
	if len(entries) == 0 || ttl <= 0 {
		return nil
	}
	opCtx, cancel := context.WithTimeout(ctx, redisOpTimeout)
	defer cancel()
	pipe := c.client.Pipeline()
	for _, e := range entries {
		pipe.Set(opCtx, redisKeyPrefix+e.id, e.data, ttl)
	}
	_, err := pipe.Exec(opCtx)
	return err
}

func (c *redisSharedCache) Close() error {
	return c.client.Close()
}

// putSharedCache writes eligible compressed entries to the shared cache
// (best-effort: errors are counted and logged, never failing ingest or read).
func (s *Service) putSharedCache(ctx context.Context, entries []sharedCacheEntry) {
	if s.sharedCache == nil || s.cfg.RedisCacheTTL <= 0 || len(entries) == 0 {
		return
	}
	eligible := entries[:0]
	for _, e := range entries {
		if len(e.data) <= s.cfg.RedisCacheMaxEntryBytes {
			eligible = append(eligible, e)
		}
	}
	if len(eligible) == 0 {
		return
	}
	if err := s.sharedCache.SetBatch(ctx, eligible, s.cfg.RedisCacheTTL); err != nil {
		sharedCacheErrors.WithLabelValues(opSet).Inc()
		slog.Debug("payload store: shared cache write failed", "count", len(eligible), "err", err)
	}
}

// getSharedCache reads a compressed payload from the shared cache. Any error
// is counted and treated as a miss so callers fall through to the object store.
func (s *Service) getSharedCache(ctx context.Context, id string) ([]byte, bool) {
	if s.sharedCache == nil || s.cfg.RedisCacheTTL <= 0 {
		return nil, false
	}
	b, ok, err := s.sharedCache.Get(ctx, id)
	if err != nil {
		sharedCacheErrors.WithLabelValues(opGet).Inc()
		slog.Debug("payload store: shared cache read failed", "payload_id", id, "err", err)
		return nil, false
	}
	return b, ok
}
