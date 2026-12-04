// Package pushgw is the platform's push gateway (docs/push-gateway-spec.md): the framework's
// go/push module hosted inside fc-server, configured for many applications. The module is the
// framework's (hub, relay, log, stream tokens, wire); this package supplies what is the
// platform's: the database-backed providers of rules, ticket keys and limits (Store), the
// authenticator that maps platform credentials to the module's (Authenticator), the CORS rule
// for the push routes, and the revocation channels that end streams.
package pushgw

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/danielgtaylor/huma/v2/adapters/humachi"
	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/flowcatalyst/framework/go/database"
	"github.com/flowcatalyst/framework/go/fw"
	"github.com/flowcatalyst/framework/go/locks"
	"github.com/flowcatalyst/framework/go/locks/dblock"
	"github.com/flowcatalyst/framework/go/metrics"
	"github.com/flowcatalyst/framework/go/partitions"
	"github.com/flowcatalyst/framework/go/push"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/application"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/client"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/apiroute"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/httpcompat"
	platformmw "github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/middleware"
)

// BasePath is where fc-server mounts the gateway's routes: POST /api/push/subscriptions,
// GET /api/push/stream and GET /api/push/keys. A reader's baseUrl is "{platform}/api".
const BasePath = "/api"

// Mount is the path pattern the gateway's handler serves on a chi router.
const Mount = BasePath + "/push/*"

// applicationName names the embedded framework application (its log lines and metrics).
const applicationName = "push-gateway"

// Config is what Start needs.
type Config struct {
	// Pool is the platform's pool: the providers' tables, the revocation channels.
	Pool *pgxpool.Pool
	// DatabaseURL is the platform database the framework application opens its own pool on (the
	// outbox, the A1 log and its partitions, the relay lock), as its database instance main.
	DatabaseURL string
	// Env holds the module's settings in the framework's environment names (PUSH_STREAM_SECRET,
	// PUSH_DRIVER, ...; see [Environment]).
	Env map[string]string
	// RedisURL is the Redis (or Valkey) server of the A2 driver, used when PUSH_DRIVER is redis.
	RedisURL string
	// DBPoolMax bounds the pool the framework application opens on DatabaseURL (default 10): the
	// module cannot be handed the platform's pool, so the gateway has a second, small one.
	DBPoolMax int
	// Authenticator maps platform credentials to the module's. Required.
	Authenticator *Authenticator
	// Origins lists the allowed CORS origins; nil answers no CORS headers.
	Origins OriginSource
	// Logger is the gateway's logger (default slog.Default()).
	Logger *slog.Logger
	// Clock is for tests (default the system clock).
	Clock fw.Clock
}

// Gateway is the running gateway.
type Gateway struct {
	run     *fw.Running
	pushes  *push.Pushes
	store   *Store
	handler http.Handler
	metrics *metrics.Registry
	ingest  *Ingestor
	env     map[string]string
	streams *streamCounter
}

// Start builds and starts the gateway: the embedded framework application (configuration from
// cfg.Env, the platform database, locks on it, and with the postgres driver the partition manager
// of the log's table), the module with the multi-application providers read from the platform
// tables, and the loops and health of the module. It returns once the hub
// follows the log. Mount [Gateway.Handler] at [Mount]; call [Gateway.Drain] when the HTTP server
// begins to shut down and [Gateway.Shutdown] after it has.
func Start(ctx context.Context, cfg Config) (*Gateway, error) {
	if cfg.Pool == nil || cfg.DatabaseURL == "" || cfg.Authenticator == nil {
		return nil, errors.New("pushgw: Start needs Pool, DatabaseURL and Authenticator")
	}
	log := cfg.Logger
	if log == nil {
		log = slog.Default()
	}
	dbEnv, err := instanceEnv(cfg.DatabaseURL, cfg.DBPoolMax)
	if err != nil {
		return nil, fmt.Errorf("push gateway: %w", err)
	}
	// The settings come from the environment. The one configuration file names the database
	// instance "main": the partition manager takes its tables' databases from the configured
	// instances, and an instance exists only when a file names it. Its URL, password and pool size
	// are environment values, so the file holds no secret; it is read by Start and removed after.
	configDir, err := instanceConfigDir()
	if err != nil {
		return nil, fmt.Errorf("push gateway: %w", err)
	}
	defer func() { _ = os.RemoveAll(configDir) }()
	env := maps.Clone(cfg.Env)
	if env == nil {
		env = map[string]string{}
	}
	maps.Copy(env, dbEnv)
	opts := []fw.Option{
		fw.WithEnvironment(env),
		fw.WithConfigDir(configDir),
		fw.WithLogger(log.With("component", "push-gateway")),
		fw.WithOutput(io.Discard, os.Stderr),
	}
	if cfg.Clock != nil {
		opts = append(opts, fw.WithClock(cfg.Clock))
	}
	app := fw.New(applicationName, opts...)
	dbd := database.Declare(app)
	ld := locks.Declare(app)
	// the platform's migrations own the tables (104: fw_push_outbox, fw_push_log, fw_lock; 136:
	// fw_push_log partitioned, fw_push_log_head, fw_partition_*). The gateway applies no framework
	// migration: the push module and the lock store declare no set, and the set the partition
	// manager declares is never run (database.Migrate is not called).
	partsDecl := partitions.Declare(app)
	pd := push.DeclareWith(app, push.ExternalMigrations(), push.OptionalTicketKey())

	g := &Gateway{store: NewStore(cfg.Pool, log), env: cfg.Env, streams: newStreamCounter()}
	clock := cfg.Clock
	if clock == nil {
		clock = fw.SystemClock()
	}
	run, err := app.Start(ctx, func(ctx context.Context, b *fw.Boot) (fw.Serve, error) {
		// the pool is opened, pinged, health-checked (database:main) and closed at shutdown
		dbs, err := database.Connect(ctx, b, dbd)
		if err != nil {
			return nil, err
		}
		db, ok := dbs.Default()
		if !ok {
			return nil, errors.New("the database instance main is not configured")
		}
		lk, err := locks.Build(ctx, b, ld, locks.WithStore("main", func(context.Context, *fw.Boot) (locks.Store, error) {
			return dblock.NewStore(db), nil
		}))
		if err != nil {
			return nil, err
		}
		if err := g.store.Reload(ctx); err != nil {
			return nil, fmt.Errorf("load rules and keys: %w", err)
		}
		popts := []push.Option{
			push.Authenticate(cfg.Authenticator),
			push.BasePath(BasePath),
			push.MultiApplication(g.store, g.store, push.AppLimitsFrom(g.store)),
		}
		switch push.Driver(cfg.Env["PUSH_DRIVER"]) {
		case push.DriverRedis:
			rc, err := redisClient(cfg.RedisURL)
			if err != nil {
				return nil, err
			}
			b.OnShutdown("push-gateway:redis", func(context.Context) error { return rc.Close() })
			popts = append(popts, push.RedisLog(func(context.Context, *fw.Boot, string) (push.Log, error) {
				return push.NewRedisStreamLog(rc, ""), nil
			}))
		case "", push.DriverPostgres:
			// the A1 log, fw_push_log, is partitioned by day: the partition manager creates the
			// partitions now and ahead and drops a day 24 hours after it ended, one task at a time
			// (push contract amendment 18). The module refuses to start without it.
			parts, err := partitions.Build(ctx, b, partsDecl, dbs,
				partitions.WithTable(push.LogTable()), partitions.WithLocks(lk))
			if err != nil {
				return nil, err
			}
			popts = append(popts, push.LogPartitions(parts))
		case push.DriverPlatform:
			// keeps no log here: the module refuses it beside MultiApplication (a gateway does
			// not publish through another)
		}
		g.metrics = b.Metrics()
		g.pushes, err = pd.Build(ctx, b, db, lk, popts...)
		if err != nil {
			return nil, err
		}
		h, err := g.pushes.Handler()
		if err != nil {
			return nil, err
		}
		g.handler = h

		// the caches follow the tables, and the revocation channels end streams, for as long as the
		// gateway runs
		loopCtx, stopLoops := context.WithCancel(context.WithoutCancel(ctx))
		loopsDone := make(chan struct{}, loopCount)
		var loopsStarted atomic.Bool
		b.OnStarted("push-gateway:loops", func(context.Context) error {
			loopsStarted.Store(true)
			go func() { g.store.run(loopCtx); loopsDone <- struct{}{} }()
			go func() { runEnds(loopCtx, log, cfg.Pool, g.pushes); loopsDone <- struct{}{} }()
			go func() { g.runPrune(loopCtx, log, cfg.Pool); loopsDone <- struct{}{} }()
			go func() { g.runStats(loopCtx, log, cfg.Pool, clock); loopsDone <- struct{}{} }()
			return nil
		})
		b.OnShutdown("push-gateway:loops", func(context.Context) error {
			stopLoops()
			if loopsStarted.Load() { // a start that failed before this action never ran them
				for range loopCount {
					<-loopsDone
				}
			}
			return nil
		})
		return fw.ServeFunc(func(ctx context.Context) error { <-ctx.Done(); return nil }), nil
	})
	if err != nil {
		return nil, fmt.Errorf("push gateway: %w", err)
	}
	g.run = run

	// a field worker's tickets are narrowed to its token's application; CORS is outermost
	g.handler = g.streams.wrap(fieldScope(g.handler))
	if cfg.Origins != nil {
		g.handler = NewCORS(cfg.Origins).Wrap(g.handler)
	}
	g.ingest = g.newIngestor(cfg.Pool)
	return g, nil
}

// instanceEnv returns the settings of the framework database instance main for the platform
// database URL raw: DATABASE_INSTANCES_MAIN_URL, DATABASE_INSTANCES_MAIN_POOL_MAX and, when the URL
// carries a password, DATABASE_INSTANCES_MAIN_PASSWORD. The framework declares the instance's url
// as a plain string and its password as a secret, so the password (of the user info, or pgx's
// password query parameter) is taken out of the URL and given as the secret, which wins over the
// URL; the user name stays in the URL. The pool size is the URL's own pgx pool_max_conns when it has
// one, else max (10 when not positive); the instance's pool.max wins over the URL's parameter. An
// error never repeats the URL, which may hold the password.
func instanceEnv(raw string, max int) (map[string]string, error) {
	u, err := url.Parse(strings.TrimPrefix(raw, "jdbc:"))
	if err != nil || u.Opaque != "" {
		return nil, errors.New("the database URL does not parse as a URL")
	}
	env := map[string]string{}
	if u.User != nil {
		if pw, ok := u.User.Password(); ok {
			env["DATABASE_INSTANCES_MAIN_PASSWORD"] = pw
			u.User = url.User(u.User.Username())
		}
	}
	q := u.Query()
	if q.Has("password") { // pgx lets the parameter win over the user info, and so does this
		env["DATABASE_INSTANCES_MAIN_PASSWORD"] = q.Get("password")
		q.Del("password")
		u.RawQuery = q.Encode()
	}
	env["DATABASE_INSTANCES_MAIN_URL"] = u.String()

	if v := q.Get("pool_max_conns"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil {
			return nil, fmt.Errorf("the database URL's pool_max_conns is not a number: %q", v)
		}
		max = n
	} else if max <= 0 {
		max = 10
	}
	env["DATABASE_INSTANCES_MAIN_POOL_MAX"] = strconv.Itoa(max)
	return env, nil
}

// instanceConfig is the gateway's one configuration file: it names the framework database
// instance main. The URL is a placeholder that DATABASE_INSTANCES_MAIN_URL replaces.
const instanceConfig = "database:\n  instances:\n    main:\n      url: set-by-DATABASE_INSTANCES_MAIN_URL\n"

// instanceConfigDir writes [instanceConfig] as application.yaml into a new temporary directory and
// returns the directory; the caller removes it.
func instanceConfigDir() (string, error) {
	dir, err := os.MkdirTemp("", "flowcatalyst-push-gateway-config")
	if err != nil {
		return "", fmt.Errorf("the configuration directory: %w", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "application.yaml"), []byte(instanceConfig), 0o600); err != nil {
		_ = os.RemoveAll(dir)
		return "", fmt.Errorf("the configuration file: %w", err)
	}
	return dir, nil
}

// RedisClient opens the Redis client of the A2 driver from FC_REDIS_URL (the console reads the log
// through it too).
func RedisClient(url string) (*redis.Client, error) { return redisClient(url) }

func redisClient(url string) (*redis.Client, error) {
	if url == "" {
		return nil, errors.New("PUSH_DRIVER is redis but FC_REDIS_URL is not set")
	}
	opts, err := redis.ParseURL(url)
	if err != nil {
		return nil, fmt.Errorf("FC_REDIS_URL: %w", err)
	}
	return redis.NewClient(opts), nil
}

// Handler serves the gateway's routes under [BasePath], behind the CORS rule: mount it at [Mount]
// without stripping the prefix.
func (g *Gateway) Handler() http.Handler { return g.handler }

// Pushes returns the module, for publishing (PublishBatchAlone), tickets and EndStreams.
func (g *Gateway) Pushes() *push.Pushes { return g.pushes }

// Store returns the providers' cache (tests and the sync endpoint reload it).
func (g *Gateway) Store() *Store { return g.store }

// Ready reports whether the gateway is started and not shutting down: the hub follows the log.
func (g *Gateway) Ready() bool { return g.run.Ready() }

// Health runs the module's health checks.
func (g *Gateway) Health(ctx context.Context) fw.HealthReport { return g.run.Health(ctx) }

// Drain begins the drain: every open stream ends at once (reason drain, the clients reconnect to
// another task) and a subscribe or a listen is 503. Call it when the HTTP server begins to shut
// down, before it waits for its connections: a stream is a connection that never finishes.
func (g *Gateway) Drain() { g.pushes.Drain() }

// Shutdown stops the loops and closes what the gateway opened. Call it after the HTTP server has
// stopped.
func (g *Gateway) Shutdown() error { return g.run.Shutdown() }

// newIngestor builds the ingest endpoint's state: the platform pool for the transaction, the
// module for the write, the store for the limits, and the framework registry's counters.
func (g *Gateway) newIngestor(pool *pgxpool.Pool) *Ingestor {
	in := &Ingestor{
		Pool: pool, Apps: application.NewRepository(pool), Clients: client.NewRepository(pool),
		Store: g.store, Pushes: func() *push.Pushes { return g.pushes },
	}
	if n, err := strconv.Atoi(g.env["PUSH_MAX_DATA_BYTES"]); err == nil && n > 0 {
		in.DefaultMaxData = min(n, push.MaxDataBytes)
	}
	if g.metrics != nil {
		in.Items, _ = g.metrics.Counter("fc_push_ingest_items_total", "Pushes of ingest requests by application and result.", "application", "result")
		in.Rejected, _ = g.metrics.Counter("fc_push_ingest_rejected_total", "Pushes (or whole batches) ingest refused, by application and code.", "application", "code")
	}
	return in
}

// Ingestor returns the ingest endpoint's state (tests drive it directly).
func (g *Gateway) Ingestor() *Ingestor { return g.ingest }

// Metrics returns the framework registry holding the module's fw_push_* and the gateway's
// fc_push_* series, for the host's Prometheus listener.
func (g *Gateway) Metrics() *metrics.Registry { return g.metrics }

// retention is push.retention as the gateway reads it for the ingest ids: the module's value when
// it parses as a Go duration, else its default of 24 hours.
func (g *Gateway) retention() time.Duration {
	if d, err := time.ParseDuration(g.env["PUSH_RETENTION"]); err == nil && d >= 10*time.Minute {
		return d
	}
	return 24 * time.Hour
}

// runPrune deletes, every few minutes, what the gateway only needs for a while: the push ids of
// ingest (push.retention) and the DPoP proofs past their window. Not leader-gated: bounded,
// idempotent deletes, safe under several tasks.
func (g *Gateway) runPrune(ctx context.Context, log *slog.Logger, pool *pgxpool.Pool) {
	t := time.NewTicker(pruneEvery)
	defer t.Stop()
	for {
		now := time.Now()
		if _, err := PruneIngestIDs(ctx, pool, g.retention(), now); err != nil && ctx.Err() == nil {
			log.Warn("push gateway: pruning the ingest ids failed", "err", err)
		}
		if _, err := (PGReplayGuard{Pool: pool}).Prune(ctx, now); err != nil && ctx.Err() == nil {
			log.Warn("push gateway: pruning the DPoP proofs failed", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

const pruneEvery = 5 * time.Minute

// loopCount is the background loops of a started gateway: the caches, the revocation channels,
// the pruning and the stats row.
const loopCount = 4

// IngestHandler serves POST /api/push/batch (spec 6.2) behind authn, which attaches the caller's
// AuthContext (the platform's bearer authenticator; only an Authorization: Bearer token counts,
// cookies are dropped): mount it at [IngestPath]. It is a small huma
// API of its own, served by the push component, so that a gateway running without the platform
// API (FC_PLATFORM_ENABLED=false) serves ingest too, and a load balancer that sends /api/push/*
// to the gateway service sends it there.
func (g *Gateway) IngestHandler(authn func(http.Handler) http.Handler) http.Handler {
	httpcompat.Init()
	mux := chi.NewRouter()
	mux.Use(platformmw.CorrelationID)
	cfg := apiroute.PlatformAPIConfig("FlowCatalyst Push Gateway API", "dev")
	cfg.OpenAPIPath, cfg.DocsPath, cfg.SchemasPath = "", "", ""
	api := humachi.New(mux, cfg)
	g.ingest.Register(api)
	httpcompat.RelaxRequestBodies(api)
	var h http.Handler = mux
	if authn != nil {
		h = authn(h)
	}
	// ingest is for servers: it never authenticates by the console's session cookie
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Header.Del("Cookie")
		h.ServeHTTP(w, r)
	})
}
