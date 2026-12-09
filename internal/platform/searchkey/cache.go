package searchkey

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// DefaultReloadInterval is how often the cache reloads whether or not a
// notification arrived: the bound on how stale a node can be when its LISTEN
// connection is down.
const DefaultReloadInterval = 5 * time.Minute

// Declared is a snapshot of the declared keys: application code to its keys.
// A snapshot is immutable once published; callers must not modify it.
type Declared map[string]map[string]struct{}

// Cache holds the declared searchable keys in memory, one per node. The stream
// projectors read it on every batch, so a read is an atomic load and no
// query. It reloads from msg_searchable_keys
//   - at once on a fc_searchable_keys_changed notification (sent inside the
//     transaction of every declare and remove);
//   - every ReloadInterval, which also covers a missed notification; and
//   - after each (re)connect of the LISTEN connection.
//
// The listener mirrors internal/platform/featureflag's Watcher: one dedicated
// connection, reconnecting with exponential backoff (1s..30s).
type Cache struct {
	pool *pgxpool.Pool
	log  *slog.Logger
	// ReloadInterval is the periodic reload; zero is DefaultReloadInterval.
	// Set before Run.
	ReloadInterval time.Duration

	snap atomic.Pointer[Declared]

	// listening is closed (once) when the LISTEN connection is first
	// established.
	listening     chan struct{}
	listeningOnce sync.Once
}

// NewCache builds a cache. Reload once (so the first batches see the keys),
// then run Run in a background goroutine.
func NewCache(pool *pgxpool.Pool, log *slog.Logger) *Cache {
	if log == nil {
		log = slog.Default()
	}
	return &Cache{pool: pool, log: log, listening: make(chan struct{})}
}

// Declared returns the current snapshot (empty before the first load). The
// result is shared and must not be modified.
func (c *Cache) Declared() Declared {
	if c == nil {
		return nil
	}
	if p := c.snap.Load(); p != nil {
		return *p
	}
	return nil
}

// Keys returns the keys declared for an application (nil for none). The result
// is shared and must not be modified.
func (c *Cache) Keys(applicationCode string) map[string]struct{} {
	return c.Declared()[applicationCode]
}

// Listening is closed once the LISTEN connection is established.
func (c *Cache) Listening() <-chan struct{} { return c.listening }

// Reload replaces the snapshot with msg_searchable_keys' current rows. On
// error the previous snapshot stays.
func (c *Cache) Reload(ctx context.Context) error {
	rows, err := NewRepository(c.pool).ListAll(ctx)
	if err != nil {
		return err
	}
	next := make(Declared)
	for _, r := range rows {
		m := next[r.ApplicationCode]
		if m == nil {
			m = make(map[string]struct{})
			next[r.ApplicationCode] = m
		}
		m[r.Key] = struct{}{}
	}
	c.snap.Store(&next)
	return nil
}

func (c *Cache) reloadLogged(ctx context.Context, why string) {
	if err := c.Reload(ctx); err != nil && ctx.Err() == nil {
		c.log.Warn("searchable keys: reload failed; keeping the previous keys", "why", why, "err", err)
	}
}

// Run keeps the cache fresh until ctx is cancelled: the periodic reload in
// this goroutine, the listener in another that Run waits for.
func (c *Cache) Run(ctx context.Context) {
	every := c.ReloadInterval
	if every <= 0 {
		every = DefaultReloadInterval
	}
	var wg sync.WaitGroup
	wg.Go(func() { // exits when ctx is cancelled
		c.listen(ctx)
	})
	defer wg.Wait()

	tick := time.NewTicker(every)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done(): // shutdown
			return
		case <-tick.C: // periodic reload, whatever the listener did
			c.reloadLogged(ctx, "ticker")
		}
	}
}

// listen holds the LISTEN connection for ctx's lifetime, reconnecting with
// backoff on error. Each (re)connect reloads, so a change made while the
// connection was down is not missed.
func (c *Cache) listen(ctx context.Context) {
	backoff := time.Second
	for ctx.Err() == nil {
		err := c.listenOnce(ctx, func() { backoff = time.Second })
		if ctx.Err() != nil {
			return // shutdown
		}
		c.log.Warn("searchable keys: LISTEN failed; reconnecting", "err", err, "retry_in", backoff)
		select {
		case <-ctx.Done(): // shutdown
			return
		case <-time.After(backoff): // reconnect backoff elapsed
		}
		backoff = min(backoff*2, 30*time.Second)
	}
}

func (c *Cache) listenOnce(ctx context.Context, connected func()) error {
	pooled, err := c.pool.Acquire(ctx)
	if err != nil {
		if ctx.Err() != nil {
			return nil
		}
		return err
	}
	// Hijack takes the dedicated LISTEN connection out of the pool so it does not
	// starve query slots and closes cleanly on cancellation.
	conn := pooled.Hijack()
	defer func() { _ = conn.Close(context.WithoutCancel(ctx)) }()

	if _, err := conn.Exec(ctx, "LISTEN "+pgx.Identifier{NotifyChannel}.Sanitize()); err != nil {
		if ctx.Err() != nil {
			return nil
		}
		return err
	}
	connected()
	c.listeningOnce.Do(func() { close(c.listening) })
	// Anything changed before LISTEN took effect is read now.
	c.reloadLogged(ctx, "connected")
	for {
		if _, err := conn.WaitForNotification(ctx); err != nil {
			if ctx.Err() != nil || errors.Is(err, context.Canceled) {
				return nil
			}
			return err
		}
		c.reloadLogged(ctx, "notification")
	}
}
