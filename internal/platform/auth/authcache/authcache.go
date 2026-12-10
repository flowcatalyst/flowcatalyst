// Package authcache caches live principal authority, role permissions, and
// opaque access token records in-process with a short TTL and invalidates them
// across replicas via PostgreSQL LISTEN/NOTIFY (channel "fc_auth_invalidate").
//
// Write paths (principal mutations, role mutations, opaque token revocations)
// emit pg_notify inside their database transaction so PostgreSQL delivers the
// invalidation atomically upon COMMIT (never on rollback). Every replica holds
// one dedicated hijacked LISTEN connection that evicts matching entries within
// milliseconds; on reconnect the cache clears itself so no notification missed
// during a blip can linger, and the TTL (default 30s) bounds staleness even if
// the listener is never started.
package authcache

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Channel is the PostgreSQL LISTEN/NOTIFY channel used for auth cache
// invalidation across platform replicas.
const Channel = "fc_auth_invalidate"

// DefaultTTL is the default in-process cache lifetime when caching is enabled.
const DefaultTTL = 30 * time.Second

// Execer is the minimal database interface accepted by Notify* helpers — both
// pgx.Tx and *pgxpool.Pool satisfy it.
type Execer interface {
	Exec(ctx context.Context, sql string, arguments ...any) (pgconn.CommandTag, error)
}

// NotifyPrincipal emits a principal invalidation event on Channel. When called
// inside a transaction, PostgreSQL delivers it only if the transaction commits.
func NotifyPrincipal(ctx context.Context, db Execer, principalID string) error {
	if db == nil || principalID == "" {
		return nil
	}
	_, err := db.Exec(ctx, `SELECT pg_notify($1, $2)`, Channel, "p:"+principalID)
	return err
}

// NotifyRole emits a role invalidation event on Channel.
func NotifyRole(ctx context.Context, db Execer, roleName string) error {
	if db == nil || roleName == "" {
		return nil
	}
	_, err := db.Exec(ctx, `SELECT pg_notify($1, $2)`, Channel, "r:"+roleName)
	return err
}

// NotifyTokenHash emits an opaque access token invalidation event on Channel.
func NotifyTokenHash(ctx context.Context, db Execer, tokenHash string) error {
	if db == nil || tokenHash == "" {
		return nil
	}
	_, err := db.Exec(ctx, `SELECT pg_notify($1, $2)`, Channel, "t:"+tokenHash)
	return err
}

// NotifyFamily emits a refresh/access token-family invalidation event on Channel.
func NotifyFamily(ctx context.Context, db Execer, tokenFamily string) error {
	if db == nil || tokenFamily == "" {
		return nil
	}
	_, err := db.Exec(ctx, `SELECT pg_notify($1, $2)`, Channel, "f:"+tokenFamily)
	return err
}

// Authority is the cached live authorization snapshot for a principal.
type Authority struct {
	PrincipalID        string
	PrincipalType      string
	Active             bool
	Scope              string
	Clients            []string
	ClientClaims       []string // OAuth wire form ("*" or "id:identifier")
	Roles              []string
	Applications       []string
	AllApplications    bool
	Permissions        []string
	Email              string
	Name               string
	SessionsValidAfter *time.Time
}

func (a *Authority) clone() *Authority {
	if a == nil {
		return nil
	}
	cp := *a
	cp.Clients = slices.Clone(a.Clients)
	cp.ClientClaims = slices.Clone(a.ClientClaims)
	cp.Roles = slices.Clone(a.Roles)
	cp.Applications = slices.Clone(a.Applications)
	cp.Permissions = slices.Clone(a.Permissions)
	if a.SessionsValidAfter != nil {
		t := *a.SessionsValidAfter
		cp.SessionsValidAfter = &t
	}
	return &cp
}

// TokenRecord is the cached metadata of a live opaque access token.
type TokenRecord struct {
	TokenHash     string
	PrincipalID   string
	OAuthClientID string
	TokenFamily   string
	ScopeMask     []string
	CreatedAt     time.Time
	ExpiresAt     time.Time
}

func (r *TokenRecord) clone() *TokenRecord {
	if r == nil {
		return nil
	}
	cp := *r
	cp.ScopeMask = slices.Clone(r.ScopeMask)
	return &cp
}

type cachedAuthority struct {
	val       *Authority
	expiresAt time.Time
}

type cachedRole struct {
	perms     []string
	found     bool
	expiresAt time.Time
}

type cachedToken struct {
	val       *TokenRecord
	expiresAt time.Time
}

// Cache holds bounded-TTL in-process maps for principal authority, role
// permissions, and opaque token handles. A nil *Cache or one constructed with
// ttl <= 0 acts as a disabled no-op cache.
type Cache struct {
	ttl time.Duration
	log *slog.Logger
	now func() time.Time

	mu         sync.RWMutex
	principals map[string]cachedAuthority
	roles      map[string]cachedRole
	tokens     map[string]cachedToken

	listening     chan struct{}
	listeningOnce sync.Once
}

// New builds a Cache with the given entry TTL. ttl <= 0 disables caching.
func New(ttl time.Duration, log *slog.Logger) *Cache {
	if log == nil {
		log = slog.Default()
	}
	return &Cache{
		ttl:        ttl,
		log:        log,
		now:        func() time.Time { return time.Now().UTC() },
		principals: make(map[string]cachedAuthority),
		roles:      make(map[string]cachedRole),
		tokens:     make(map[string]cachedToken),
		listening:  make(chan struct{}),
	}
}

// Enabled reports whether the cache stores entries.
func (c *Cache) Enabled() bool {
	return c != nil && c.ttl > 0
}

// Listening is closed once the LISTEN connection is first established.
func (c *Cache) Listening() <-chan struct{} {
	if c == nil {
		ch := make(chan struct{})
		close(ch)
		return ch
	}
	return c.listening
}

// GetAuthority returns the cached Authority for principalID if present and fresh.
func (c *Cache) GetAuthority(principalID string) (*Authority, bool) {
	if !c.Enabled() || principalID == "" {
		return nil, false
	}
	c.mu.RLock()
	entry, ok := c.principals[principalID]
	c.mu.RUnlock()
	if !ok || !c.now().Before(entry.expiresAt) {
		return nil, false
	}
	return entry.val.clone(), true
}

// SetAuthority stores a principal's Authority snapshot in the cache.
func (c *Cache) SetAuthority(a *Authority) {
	if !c.Enabled() || a == nil || a.PrincipalID == "" {
		return
	}
	exp := c.now().Add(c.ttl)
	c.mu.Lock()
	c.principals[a.PrincipalID] = cachedAuthority{val: a.clone(), expiresAt: exp}
	c.mu.Unlock()
}

// GetRole returns cached permissions for roleName. hit is false on cache miss or
// expiry; when hit is true, found distinguishes an existing role from a cached
// negative lookup.
func (c *Cache) GetRole(roleName string) (perms []string, found bool, hit bool) {
	if !c.Enabled() || roleName == "" {
		return nil, false, false
	}
	c.mu.RLock()
	entry, ok := c.roles[roleName]
	c.mu.RUnlock()
	if !ok || !c.now().Before(entry.expiresAt) {
		return nil, false, false
	}
	return slices.Clone(entry.perms), entry.found, true
}

// SetRole caches a role's permissions (or its absence when found is false).
func (c *Cache) SetRole(roleName string, perms []string, found bool) {
	if !c.Enabled() || roleName == "" {
		return
	}
	exp := c.now().Add(c.ttl)
	c.mu.Lock()
	c.roles[roleName] = cachedRole{perms: slices.Clone(perms), found: found, expiresAt: exp}
	c.mu.Unlock()
}

// GetToken returns a cached opaque access token record if present, fresh, and
// not past the token's own ExpiresAt.
func (c *Cache) GetToken(tokenHash string) (*TokenRecord, bool) {
	if !c.Enabled() || tokenHash == "" {
		return nil, false
	}
	now := c.now()
	c.mu.RLock()
	entry, ok := c.tokens[tokenHash]
	c.mu.RUnlock()
	if !ok || !now.Before(entry.expiresAt) || !now.Before(entry.val.ExpiresAt) {
		return nil, false
	}
	return entry.val.clone(), true
}

// SetToken stores an opaque access token record, clamped to its own ExpiresAt.
func (c *Cache) SetToken(rec *TokenRecord) {
	if !c.Enabled() || rec == nil || rec.TokenHash == "" {
		return
	}
	now := c.now()
	if !now.Before(rec.ExpiresAt) {
		return
	}
	exp := now.Add(c.ttl)
	if rec.ExpiresAt.Before(exp) {
		exp = rec.ExpiresAt
	}
	c.mu.Lock()
	c.tokens[rec.TokenHash] = cachedToken{val: rec.clone(), expiresAt: exp}
	c.mu.Unlock()
}

// EvictPrincipal drops principalID's cached authority and any cached opaque
// tokens belonging to that principal.
func (c *Cache) EvictPrincipal(principalID string) {
	if c == nil || principalID == "" {
		return
	}
	c.mu.Lock()
	delete(c.principals, principalID)
	for hash, tok := range c.tokens {
		if tok.val != nil && tok.val.PrincipalID == principalID {
			delete(c.tokens, hash)
		}
	}
	c.mu.Unlock()
}

// EvictRole drops roleName's cached permissions and every cached principal
// holding that role.
func (c *Cache) EvictRole(roleName string) {
	if c == nil || roleName == "" {
		return
	}
	c.mu.Lock()
	delete(c.roles, roleName)
	for pid, entry := range c.principals {
		if entry.val != nil && slices.Contains(entry.val.Roles, roleName) {
			delete(c.principals, pid)
		}
	}
	c.mu.Unlock()
}

// EvictTokenHash drops a single opaque access token handle from the cache.
func (c *Cache) EvictTokenHash(tokenHash string) {
	if c == nil || tokenHash == "" {
		return
	}
	c.mu.Lock()
	delete(c.tokens, tokenHash)
	c.mu.Unlock()
}

// EvictFamily drops all cached opaque access tokens sharing tokenFamily.
func (c *Cache) EvictFamily(tokenFamily string) {
	if c == nil || tokenFamily == "" {
		return
	}
	c.mu.Lock()
	for hash, tok := range c.tokens {
		if tok.val != nil && tok.val.TokenFamily == tokenFamily {
			delete(c.tokens, hash)
		}
	}
	c.mu.Unlock()
}

// Clear evicts all cached entries.
func (c *Cache) Clear() {
	if c == nil {
		return
	}
	c.mu.Lock()
	clear(c.principals)
	clear(c.roles)
	clear(c.tokens)
	c.mu.Unlock()
}

// ApplyNotification processes one payload received on Channel.
func (c *Cache) ApplyNotification(payload string) {
	if c == nil {
		return
	}
	switch {
	case strings.HasPrefix(payload, "p:"):
		c.EvictPrincipal(payload[2:])
	case strings.HasPrefix(payload, "r:"):
		c.EvictRole(payload[2:])
	case strings.HasPrefix(payload, "t:"):
		c.EvictTokenHash(payload[2:])
	case strings.HasPrefix(payload, "f:"):
		c.EvictFamily(payload[2:])
	default:
		c.Clear()
	}
}

// pruneExpired removes entries past their TTL so inactive principals/tokens do
// not accumulate in memory.
func (c *Cache) pruneExpired() {
	if !c.Enabled() {
		return
	}
	now := c.now()
	c.mu.Lock()
	for k, v := range c.principals {
		if !now.Before(v.expiresAt) {
			delete(c.principals, k)
		}
	}
	for k, v := range c.roles {
		if !now.Before(v.expiresAt) {
			delete(c.roles, k)
		}
	}
	for k, v := range c.tokens {
		if !now.Before(v.expiresAt) {
			delete(c.tokens, k)
		}
	}
	c.mu.Unlock()
}

// Run keeps the cache fresh until ctx is cancelled: one dedicated LISTEN
// connection on Channel (with exponential reconnect backoff 1s..30s) plus a
// periodic memory sweeper for expired entries. Clears the cache on every
// (re)connect so no change made while disconnected can stay stale.
func (c *Cache) Run(ctx context.Context, pool *pgxpool.Pool) {
	if !c.Enabled() || pool == nil {
		c.listeningOnce.Do(func() { close(c.listening) })
		return
	}
	var wg sync.WaitGroup
	wg.Go(func() {
		c.listen(ctx, pool)
	})
	defer wg.Wait()

	sweepEvery := max(c.ttl*2, time.Minute)
	tick := time.NewTicker(sweepEvery)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			c.pruneExpired()
		}
	}
}

func (c *Cache) listen(ctx context.Context, pool *pgxpool.Pool) {
	backoff := time.Second
	for ctx.Err() == nil {
		err := c.listenOnce(ctx, pool, func() { backoff = time.Second })
		if ctx.Err() != nil {
			return
		}
		c.log.Warn("auth cache: LISTEN failed; reconnecting", "channel", Channel, "err", err, "retry_in", backoff)
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
		backoff = min(backoff*2, 30*time.Second)
	}
}

func (c *Cache) listenOnce(ctx context.Context, pool *pgxpool.Pool, connected func()) error {
	pooled, err := pool.Acquire(ctx)
	if err != nil {
		if ctx.Err() != nil {
			return nil
		}
		return err
	}
	// Hijack takes the dedicated LISTEN connection out of the pool so it does not
	// occupy a query slot and closes cleanly on cancellation.
	conn := pooled.Hijack()
	defer func() { _ = conn.Close(context.WithoutCancel(ctx)) }()

	if _, err := conn.Exec(ctx, "LISTEN "+pgx.Identifier{Channel}.Sanitize()); err != nil {
		if ctx.Err() != nil {
			return nil
		}
		return err
	}
	// Clear anything populated before LISTEN was established (or while
	// disconnected) so missed notifications cannot leave stale entries.
	c.Clear()
	connected()
	c.listeningOnce.Do(func() { close(c.listening) })
	for {
		n, err := conn.WaitForNotification(ctx)
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, context.Canceled) {
				return nil
			}
			return err
		}
		c.ApplyNotification(n.Payload)
	}
}
