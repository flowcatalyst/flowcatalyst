package server

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/flowcatalyst/flowcatalyst-go/internal/common"
	"github.com/flowcatalyst/flowcatalyst-go/internal/envutil"
	"github.com/flowcatalyst/flowcatalyst-go/internal/mcp"
	"github.com/flowcatalyst/flowcatalyst-go/internal/outbox"
	outboxmongo "github.com/flowcatalyst/flowcatalyst-go/internal/outbox/mongo"
	outboxmysql "github.com/flowcatalyst/flowcatalyst-go/internal/outbox/mysql"
	outboxpg "github.com/flowcatalyst/flowcatalyst-go/internal/outbox/postgres"
	outboxsqlite "github.com/flowcatalyst/flowcatalyst-go/internal/outbox/sqlite"
	platformauth "github.com/flowcatalyst/flowcatalyst-go/internal/platform/auth"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/auth/accesstokenstore"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/auth/bridge"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/auth/payload"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/auth/sessionstore"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/client"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/dispatch"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/fieldidentity"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/loginattempt"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/mfa"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/passwordreset"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/portalauth"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/resetapproval"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/scheduledjob"
	sjscheduler "github.com/flowcatalyst/flowcatalyst-go/internal/platform/scheduledjob/scheduler"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/scheduler"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/searchkey"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/serviceaccount"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/encryption"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/payloadstore"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/platformsink"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/ratelimit"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/usage"
	usageops "github.com/flowcatalyst/flowcatalyst-go/internal/platform/usage/operations"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/webauthn"
	"github.com/flowcatalyst/flowcatalyst-go/internal/router"
	"github.com/flowcatalyst/flowcatalyst-go/internal/standby"
	"github.com/flowcatalyst/flowcatalyst-go/internal/stream"
	"github.com/flowcatalyst/go-sdk/usecasepgx"

	// Queue backend registrations needed by router.
	_ "github.com/flowcatalyst/flowcatalyst-go/internal/queue/nats"
	_ "github.com/flowcatalyst/flowcatalyst-go/internal/queue/postgres"
	_ "github.com/flowcatalyst/flowcatalyst-go/internal/queue/sqs"
)

// StartScheduler runs the dispatch-job scheduler (poller + dispatcher +
// stale recovery). Blocks until ctx is cancelled.
//
// Leader-gated: the per-message-group FIFO dispatcher is in-process only, so
// within-group ordering requires a single active scheduler. Concurrent
// SKIP-LOCKED claims across replicas would let two nodes dispatch the same
// group's jobs out of order.
//
// The dispatcher publishes claimed jobs to the queue the router consumes
// from — see schedulerPublisher. In dev / single-tenant mode that is the
// built-in Postgres broker; only when no broker can be resolved does it
// fall back to the noop publisher (with a loud warning).
//
// Fail-closed: the dispatch-auth HMAC secret is derived from
// FLOWCATALYST_APP_KEY; without it the scheduler refuses to start rather
// than signing with a known literal.
func StartScheduler(ctx context.Context, sharedPool *pgxpool.Pool, cfg EnvCfg, settings dispatch.Settings) {
	secret, _, err := dispatchAuthSecrets()
	if err != nil {
		slog.Error("scheduler disabled: cannot derive dispatch-auth secret; set FLOWCATALYST_APP_KEY", "err", err)
		return
	}
	scfg := schedulerConfig(cfg)
	// The scheduler gets its own pool so it never competes with API requests for
	// connections. Closed after the scheduler (and its publisher) have stopped.
	pool, err := newSchedulerPool(ctx, sharedPool, schedulerPoolSize(cfg, scfg))
	if err != nil {
		slog.Error("scheduler disabled: cannot open its database pool", "err", err)
		return
	}
	if pool != nil {
		defer pool.Close()
	}
	var poolCodes *scheduler.PoolCodeResolver
	if pool != nil {
		poolCodes = scheduler.NewPoolCodeResolver(pool, scfg.HoldCacheTTL)
	}
	pub, err := schedulerPublisher(ctx, pool, cfg, settings, poolCodes)
	if err != nil {
		slog.Error("scheduler disabled: cannot build dispatch publisher", "err", err)
		return
	}
	if c, ok := pub.(interface{ Stop() }); ok {
		defer c.Stop()
	}
	s := scheduler.New(scfg, pool, pub, secret)
	s.SetPoolCodeResolver(poolCodes)
	s.IsLeader = newLeaderGate(ctx, cfg, "scheduler")
	s.Run(ctx)
	slog.Info("scheduler stopped")
}

// schedulerPoolsOpened counts the dedicated scheduler pools opened (tests).
var schedulerPoolsOpened atomic.Int64

// schedulerPoolSize is the scheduler pool's MaxConns: the override when set,
// else one connection per dispatcher lane (its QUEUED update) plus two — the
// poller's claim and the hold-back query.
func schedulerPoolSize(cfg EnvCfg, scfg scheduler.Config) int {
	if cfg.SchedulerDBMaxConnections > 0 {
		return cfg.SchedulerDBMaxConnections
	}
	return scfg.Dispatchers + 2
}

// newSchedulerPool opens the scheduler's own pool with the shared pool's
// connection settings (URL, credentials hook, lifetimes), MaxConns = size and the
// scheduler's planner settings (scheduler.PoolRuntimeParams).
// A nil shared pool (no database) yields nil, which the scheduler already
// handles with its noop publisher.
func newSchedulerPool(ctx context.Context, shared *pgxpool.Pool, size int) (*pgxpool.Pool, error) {
	if shared == nil {
		return nil, nil
	}
	pc := shared.Config().Copy()
	// The scheduler's planner settings go on THIS pool's copy of the connection
	// config only (Copy gives it its own RuntimeParams map): the shared pool and
	// every other pool must keep Postgres's defaults.
	if pc.ConnConfig.RuntimeParams == nil {
		pc.ConnConfig.RuntimeParams = map[string]string{}
	}
	maps.Copy(pc.ConnConfig.RuntimeParams, scheduler.PoolRuntimeParams)
	pc.MaxConns = int32(size) //nolint:gosec // a small configured pool size
	if pc.MinConns > pc.MaxConns {
		pc.MinConns = pc.MaxConns
	}
	p, err := pgxpool.NewWithConfig(ctx, pc)
	if err != nil {
		return nil, err
	}
	schedulerPoolsOpened.Add(1)
	return p, nil
}

// startSchedulerIfEnabled launches the scheduler (and with it its own pool)
// only when enabled.
func startSchedulerIfEnabled(ctx context.Context, wg *sync.WaitGroup, pool *pgxpool.Pool, cfg EnvCfg, settings dispatch.Settings) bool {
	if !cfg.SchedulerEnabled {
		return false
	}
	wg.Go(func() { StartScheduler(ctx, pool, cfg, settings) })
	return true
}

// schedulerConfig is the scheduler's defaults with the environment's overrides
// (FC_SCHEDULER_BUFFER_CAPACITY / _DISPATCHERS / _BATCH_SIZE) and the processing
// endpoint applied. Non-positive values keep the default.
func schedulerConfig(cfg EnvCfg) scheduler.Config {
	scfg := scheduler.DefaultConfig()
	scfg.ProcessingEndpoint = cfg.DispatchProcessingEndpoint
	if cfg.SchedulerBufferCapacity > 0 {
		scfg.BufferCapacity = cfg.SchedulerBufferCapacity
	}
	if cfg.SchedulerDispatchers > 0 {
		scfg.Dispatchers = cfg.SchedulerDispatchers
	}
	if cfg.SchedulerBatchSize > 0 {
		scfg.BatchSize = cfg.SchedulerBatchSize
	}
	return scfg
}

// schedulerPublisher builds the publisher the dispatcher hands claimed jobs to.
//
// The queue TYPE is the only dev/prod difference, and it comes from the
// dispatch settings rather than from which subsystem happens to be enabled:
// FC_DISPATCH_QUEUE_TYPE=SQS publishes to per-(tenant, priority) SQS FIFO
// queues, created lazily on first use; anything else publishes to the built-in
// Postgres broker — the same queue_messages table the router's own Postgres
// consumers claim from, with one row-queue per (tenant, priority).
//
// Both publishers resolve destinations through the SAME resolver, so they
// cannot drift on where a job goes; the names they compose are the names the
// served router-config document advertises.
//
// Falls back to the noop publisher (with a loud warning) only when there is no
// database to publish to either. Claimed jobs then drain into the void and are
// recovered by stale recovery, so make that impossible to miss in the logs.
func schedulerPublisher(ctx context.Context, pool *pgxpool.Pool, cfg EnvCfg, settings dispatch.Settings, poolCodes *scheduler.PoolCodeResolver) (scheduler.DispatchPublisher, error) {
	if pool == nil {
		slog.Warn("scheduler running with NOOP publisher: no database pool, so dispatch jobs will be " +
			"claimed but NOT delivered; do not enable FC_SCHEDULER_ENABLED in production like this")
		return scheduler.NoopDispatchPublisher{}, nil
	}
	scfg := scheduler.DefaultConfig()
	if poolCodes == nil {
		poolCodes = scheduler.NewPoolCodeResolver(pool, scfg.HoldCacheTTL)
	}
	destinations := scheduler.NewDestinationResolver(
		poolCodes,
		scheduler.NewSubscriptionPriorityCache(pool, scfg.HoldCacheTTL),
		settings,
	)
	if settings.SQS {
		pub, err := scheduler.NewSQSDispatchPublisher(ctx, settings, destinations)
		if err != nil {
			return nil, fmt.Errorf("sqs dispatch publisher: %w", err)
		}
		slog.Info("scheduler: dispatch jobs published to SQS FIFO queues",
			"prefix", settings.Prefix, "region", settings.SQSRegion)
		return pub, nil
	}
	pub, err := scheduler.NewPostgresDispatchPublisher(ctx, pool, destinations)
	if err != nil {
		return nil, fmt.Errorf("postgres dispatch publisher: %w", err)
	}
	slog.Info("scheduler: dispatch jobs published to the built-in postgres broker")
	return pub, nil
}

// dispatchAuthSecrets derives the HMAC keys for dispatch-job auth tokens from
// FLOWCATALYST_APP_KEY via HKDF-SHA256 with a purpose-bound info string:
// current from the current key (the scheduler signs with it), previous from
// each key in FLOWCATALYST_APP_KEY_PREVIOUS (the callbacks still accept them).
// Deriving (rather than reusing the raw key) keeps the field-encryption key
// and this signing key cryptographically independent while adding no new
// secret to operate. Accepting the previous keys is what makes the app key
// rotatable here: a job signed under the old key, still on the queue or
// signed by a tier not yet redeployed, keeps verifying instead of answering
// 401 until stale recovery, over and over.
func dispatchAuthSecrets() (current string, previous []string, err error) {
	appKey, prevKeys := encryption.AppKeysFromEnv()
	if appKey == "" {
		return "", nil, errors.New("FLOWCATALYST_APP_KEY is not set")
	}
	cur, prev, err := encryption.DeriveKeys(appKey, prevKeys, "fc-dispatch-auth")
	if err != nil {
		return "", nil, err
	}
	for _, p := range prev {
		previous = append(previous, hex.EncodeToString(p))
	}
	return hex.EncodeToString(cur), previous, nil
}

// newDispatchAuthVerifier is the job-token verifier for the dispatch callback
// endpoints: current and previous derived secrets.
func newDispatchAuthVerifier() (*scheduler.DispatchAuthService, error) {
	cur, prev, err := dispatchAuthSecrets()
	if err != nil {
		return nil, err
	}
	return scheduler.NewDispatchAuthService(cur, prev...), nil
}

// StartScheduledJobScheduler runs the scheduled-job cron + dispatch engine
// (poller + dispatcher). Leader-gated: when standby is enabled only the lock
// holder fires, because the loops intentionally have no SELECT … FOR UPDATE
// SKIP LOCKED claim (single-active-replica by design). Blocks
// until ctx is cancelled.
func StartScheduledJobScheduler(ctx context.Context, pool *pgxpool.Pool, cfg EnvCfg) {
	isLeader := newLeaderGate(ctx, cfg, "scheduled-job")
	jobs := scheduledjob.NewRepository(pool)
	instances := scheduledjob.NewInstanceRepository(pool)
	svc := sjscheduler.NewService(sjscheduler.ConfigFromEnv(), jobs, instances, isLeader,
		serviceaccount.NewCachedOutboundCredsResolver(serviceaccount.NewRepository(pool), time.Minute))
	svc.Run(ctx)
}

// newLeaderGate returns an IsLeader predicate for a leader-only background
// subsystem. When standby is disabled it always returns true (single
// instance). When enabled it runs a dedicated Redis election on a
// subsystem-suffixed lock key, so it elects independently of the router's own
// election (sharing the router's exact key with a different instance id would
// starve this gate). The election is stopped when ctx is cancelled.
func newLeaderGate(ctx context.Context, cfg EnvCfg, subsystem string) func() bool {
	if !cfg.StandbyEnabled {
		return func() bool { return true }
	}
	ecfg := common.NewLeaderElectionConfig(cfg.StandbyRedisURL)
	ecfg.Enabled = true
	ecfg.LockKey = cfg.StandbyLockKey + ":" + subsystem
	// Election failures fail CLOSED (never leader): standby is enabled, so
	// other replicas exist, and an un-gated fallback would let every replica
	// go active simultaneously — violating exactly the single-active
	// invariant (per-message-group FIFO ordering) this gate exists to
	// protect. A node that can't elect sits out until it can.
	el, err := standby.New(ecfg)
	if err != nil {
		slog.Error("leader election init failed; failing closed (never leader)", "subsystem", subsystem, "err", err)
		return func() bool { return false }
	}
	if err := el.Start(ctx); err != nil {
		slog.Error("leader election start failed; failing closed (never leader)", "subsystem", subsystem, "err", err)
		return func() bool { return false }
	}
	go func() { //nolint:gosec // G118: shutdown drain: parent ctx is already done, so a fresh Background context is required
		<-ctx.Done()
		shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = el.Stop(shutCtx)
	}()
	return el.IsLeader
}

// StartStreamProcessor runs the CQRS projections (events + dispatch
// jobs) + fan-out + partition manager. Each sub-projection has its own
// env toggle and defaults to ON when FC_STREAM_PROCESSOR_ENABLED=true.
// Blocks until ctx is cancelled, at which point all child loops drain
// and the function returns.
func StartStreamProcessor(ctx context.Context, pool *pgxpool.Pool, cfg EnvCfg) {
	StartStreamProcessorWithHealth(ctx, pool, cfg, nil)
}

// StartStreamProcessorWithHealth is the variant that takes an externally
// owned HealthService. Each enabled projection registers a Health on
// the service before starting. Callers (fc-server) can hand the same
// service to the router so /monitoring/stream-health reflects live state.
func StartStreamProcessorWithHealth(ctx context.Context, pool *pgxpool.Pool, cfg EnvCfg, healths *stream.HealthService) {
	pcfg := stream.DefaultProjectorConfig()

	// One leader gate for the whole stream processor (projections + fan-out +
	// partition manager). The
	// fan-out and the downstream dispatch scheduler must be single-active to
	// preserve within-message-group ordering: concurrent SKIP-LOCKED claims
	// across replicas, combined with an in-process-only per-group FIFO, would
	// let a later event's dispatch job become deliverable before an earlier
	// same-group event's. When standby is disabled this is always-leader.
	streamLeader := newLeaderGate(ctx, cfg, "stream")

	var wg sync.WaitGroup
	launch := func(name string, run func(context.Context)) {
		wg.Go(func() {
			run(ctx)
		})
		slog.Info("stream subsystem started", "name", name)
	}

	registerProjector := func(name string, p *stream.Projector) *stream.Projector {
		p.IsLeader = streamLeader
		if healths != nil {
			h := stream.NewHealth(name)
			p.Health = h
			healths.Register(h)
		}
		return p
	}

	// projCfg derives a per-projection config from the base config. BatchSize
	// precedence: per-projection env var > global
	// FC_STREAM_BATCH_SIZE > the per-projection default (events/dispatch
	// 100, fan-out 200).
	projCfg := func(batchEnv string, defaultBatch int) stream.ProjectorConfig {
		c := pcfg
		c.BatchSize = defaultBatch
		if cfg.StreamBatchSize > 0 {
			c.BatchSize = cfg.StreamBatchSize
		}
		if b := envInt(batchEnv, 0); b > 0 {
			c.BatchSize = b
		}
		return c
	}

	// The declared searchable keys (migration 180) the two projections index
	// into msg_event_search_keys and msg_dispatch_job_search_keys. Loaded once
	// before they start, so their first batches see the keys; then kept fresh by
	// a notification listener and a five-minute reload (searchkey.Cache.Run).
	var searchKeys *searchkey.Cache
	if cfg.StreamEventsEnabled || cfg.StreamDispatchJobsEnabled {
		searchKeys = searchkey.NewCache(pool, slog.Default())
		if err := searchKeys.Reload(ctx); err != nil {
			slog.Warn("searchable keys: first load failed; the periodic reload will retry", "err", err)
		}
		launch("searchable_keys_cache", searchKeys.Run)
	}
	if cfg.StreamEventsEnabled {
		p := registerProjector("event_projection",
			stream.NewEventProjection(pool).UseSearchKeys(searchKeys).Projector(projCfg("FC_STREAM_EVENTS_BATCH_SIZE", 100)))
		launch("event_projection", p.Run)
	}
	if cfg.StreamDispatchJobsEnabled {
		p := registerProjector("dispatch_job_projection",
			stream.NewDispatchJobProjection(pool).UseSearchKeys(searchKeys).Projector(projCfg("FC_STREAM_DISPATCH_JOBS_BATCH_SIZE", 100)))
		launch("dispatch_job_projection", p.Run)
	}
	if cfg.StreamFanOutEnabled {
		// FC_STREAM_FAN_OUT_SUBS_REFRESH_SECS tunes the subscription cache TTL
		// (default 5s).
		foCfg := stream.DefaultFanOutConfig()
		if cfg.StreamFanOutSubsRefreshSecs > 0 {
			foCfg.SubscriptionTTL = time.Duration(cfg.StreamFanOutSubsRefreshSecs) * time.Second
		}
		p := registerProjector("event_fan_out",
			stream.NewFanOutWithConfig(pool, foCfg).Projector(projCfg("FC_STREAM_FAN_OUT_BATCH_SIZE", 200)))
		launch("event_fan_out", p.Run)

		// Subscription event replay (internal/stream/replay.go) raises the jobs
		// fan-out would have raised for older events, so it runs wherever
		// fan-out does and on the same election.
		rw := stream.NewReplayWorker(pool)
		rw.IsLeader = streamLeader
		if healths != nil {
			h := stream.NewHealth("subscription_replay")
			rw.Health = h
			healths.Register(h)
		}
		launch("subscription_replay", rw.Run)
	}
	if cfg.StreamPartitionsEnabled {
		// The whole stream processor is leader-gated on one election
		// (streamLeader): the fan-out
		// must be single-active for message-group ordering, and the partition
		// manager does DDL (CREATE/DROP) that only the leader should run.
		pm := stream.NewPartitionManager(pool)
		pm.Config = stream.PartitionManagerConfig{
			MonthsForward:             cfg.StreamPartitionMonthsForward,
			RetentionDays:             cfg.StreamPartitionRetentionDays,
			ScheduledJobRetentionDays: cfg.StreamPartitionScheduledJobRetentionDays,
			UsageRetentionDays:        cfg.Usage.WithDefaults().RetentionDays,
			MailRetentionDays:         cfg.Mail.WithDefaults().RetentionDays,
			TickInterval:              time.Duration(cfg.StreamPartitionTickHours) * time.Hour,
		}
		pm.IsLeader = streamLeader
		// A file payload store is cleaned here, on the same cutoff plus the
		// slack of docs/payload-offload-design.md, section 7; the S3 store
		// is not (its bucket's lifecycle rule expires it), and OpenExpirer
		// builds no S3 client. This process must see the directory the
		// writers use.
		if exp, err := payloadstore.OpenExpirer(ctx, cfg.Payload.Store); err != nil {
			slog.Warn("partition manager: the payload store will not be cleaned", "err", err)
		} else if exp != nil {
			pm.PayloadStore = exp
		}
		if healths != nil {
			h := stream.NewHealth("partition_manager")
			pm.Health = h
			healths.Register(h)
		}
		launch("partition_manager", pm.Run)
	}
	// The usage statement close job (docs/metering-spec.md section 6), on the same election.
	if closer := usageCloser(ctx, pool, cfg, streamLeader); closer != nil {
		launch("usage_statement_close", closer.Run)
	}
	// The mail sender (docs/mail-spec.md section 5.1), on the same election.
	if sender := mailSender(ctx, pool, cfg, streamLeader); sender != nil {
		launch("mail_sender", sender.Run)
	}

	wg.Wait()
	slog.Info("stream processor stopped")
}

// StartOutboxProcessor runs the consumer-app SDK outbox poller. The backend
// is selected by FC_OUTBOX_BACKEND: "postgres" (default) reuses the shared
// pool; "mysql" (or "mariadb") dials FC_OUTBOX_MYSQL_URL; "mongo" dials
// FC_OUTBOX_MONGO_URI; "sqlite" opens FC_OUTBOX_SQLITE_PATH. Blocks until ctx
// is cancelled.
//
// The processor is leader-gated (newLeaderGate): when standby is enabled only
// the leader polls — the Mongo backend has no atomic claim, so a single
// active poller avoids double-claims.
func StartOutboxProcessor(ctx context.Context, pool *pgxpool.Pool, cfg EnvCfg) {
	if cfg.OutboxPlatformURL == "" {
		slog.Error("outbox processor enabled but FC_OUTBOX_PLATFORM_URL / FC_OUTBOX_API_URL not set; skipping")
		return
	}

	repo, closeRepo, err := buildOutboxRepo(ctx, pool, cfg)
	if err != nil {
		slog.Error("outbox backend init failed", "backend", cfg.OutboxBackend, "err", err)
		return
	}
	if closeRepo != nil {
		defer closeRepo()
	}
	if err := repo.InitSchema(ctx); err != nil {
		slog.Error("outbox init schema failed", "err", err)
		return
	}

	pcfg := outbox.DefaultConfig()
	pcfg.PlatformURL = cfg.OutboxPlatformURL
	pcfg.AuthToken = cfg.OutboxPlatformAuthToken
	if cfg.OutboxBatchSize > 0 {
		pcfg.BatchSize = cfg.OutboxBatchSize
	}
	if cfg.OutboxMaxInFlight > 0 {
		pcfg.MaxInFlight = int64(cfg.OutboxMaxInFlight)
	}
	if cfg.OutboxPollIntervalMS > 0 {
		pcfg.PollInterval = time.Duration(cfg.OutboxPollIntervalMS) * time.Millisecond
	}
	if cfg.OutboxMaxRequestBytes > 0 {
		pcfg.MaxRequestBytes = cfg.OutboxMaxRequestBytes
	}
	if cfg.OutboxMaxConcurrentGroups > 0 {
		pcfg.MaxConcurrentGroups = cfg.OutboxMaxConcurrentGroups
	}
	pcfg.BlockOnError = cfg.OutboxBlockOnError

	p := outbox.NewProcessor(pcfg, repo)
	p.IsLeader = newLeaderGate(ctx, cfg, "outbox")

	// Operational state-machine admin API (pause/resume/unblock/skip groups),
	// localhost-only, when FC_OUTBOX_ADMIN_PORT is set.
	if cfg.OutboxAdminPort > 0 {
		addr := fmt.Sprintf("127.0.0.1:%d", cfg.OutboxAdminPort)
		adminSrv := &http.Server{Addr: addr, Handler: p.AdminHandler(), ReadHeaderTimeout: 5 * time.Second}
		go func() {
			slog.Info("outbox admin API listening", "addr", addr)
			if err := adminSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
				slog.Error("outbox admin listener exited", "err", err)
			}
		}()
		go func() { //nolint:gosec // G118: shutdown drain: parent ctx is already done, so a fresh Background context is required
			<-ctx.Done()
			shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_ = adminSrv.Shutdown(shutdownCtx)
		}()
	}

	slog.Info("outbox processor started", "platform_url", cfg.OutboxPlatformURL, "backend", cfg.OutboxBackend)
	p.Run(ctx)
	slog.Info("outbox processor stopped")
}

// buildOutboxRepo selects the outbox backend. Returns an optional cleanup
// func (non-nil for MySQL, Mongo and SQLite, which own their connection).
func buildOutboxRepo(ctx context.Context, pool *pgxpool.Pool, cfg EnvCfg) (outbox.Repository, func(), error) {
	switch strings.ToLower(strings.TrimSpace(cfg.OutboxBackend)) {
	case "mongo", "mongodb":
		if cfg.OutboxMongoURI == "" {
			return nil, nil, fmt.Errorf("FC_OUTBOX_BACKEND=mongo requires FC_OUTBOX_MONGO_URI")
		}
		repo, err := outboxmongo.Connect(ctx, cfg.OutboxMongoURI, cfg.OutboxMongoDB)
		if err != nil {
			return nil, nil, err
		}
		return repo, func() {
			cctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_ = repo.Close(cctx)
		}, nil
	case "mysql", "mariadb":
		if cfg.OutboxMySQLURL == "" {
			return nil, nil, fmt.Errorf("FC_OUTBOX_BACKEND=mysql requires FC_OUTBOX_MYSQL_URL (or FC_OUTBOX_DB_URL)")
		}
		repo, err := outboxmysql.Open(ctx, cfg.OutboxMySQLURL)
		if err != nil {
			return nil, nil, err
		}
		return repo, func() { _ = repo.Close() }, nil
	case "sqlite", "sqlite3":
		if cfg.OutboxSQLitePath == "" {
			return nil, nil, fmt.Errorf("FC_OUTBOX_BACKEND=sqlite requires FC_OUTBOX_SQLITE_PATH (or FC_OUTBOX_DB_URL)")
		}
		repo, err := outboxsqlite.Open(ctx, cfg.OutboxSQLitePath)
		if err != nil {
			return nil, nil, err
		}
		return repo, func() { _ = repo.Close() }, nil
	case "", "postgres", "postgresql":
		return outboxpg.New(pool), nil, nil
	default:
		return nil, nil, fmt.Errorf("unknown FC_OUTBOX_BACKEND %q (want postgres|mysql|mongo|sqlite)", cfg.OutboxBackend)
	}
}

// StartMCP runs the read-only MCP HTTP server on its own port.
// Defaults to localhost dial when MCPPlatformURL is empty so that
// fcdev's --mcp just-works against the in-process platform listener.
//
// Blocks until ctx is cancelled.
func StartMCP(ctx context.Context, cfg EnvCfg) {
	// Run refuses to boot on this condition; checked again here so no other
	// caller can start the listener unauthenticated on a wide bind.
	if err := cfg.CheckMCPListen(); err != nil {
		slog.Error("mcp not started", "err", err)
		return
	}
	platformURL := cfg.MCPPlatformURL
	if platformURL == "" {
		platformURL = fmt.Sprintf("http://localhost:%d", cfg.APIPort)
	}
	// Build the MCP server from resolved config: client_id+secret →
	// client_credentials token manager; secret-only → static bearer; neither →
	// unauthenticated (localhost in-process).
	mcfg := mcp.Config{
		BaseURL:      platformURL,
		ClientID:     cfg.MCPClientID,
		ClientSecret: cfg.MCPClientSecret,
	}
	// When no creds came from the env, fall back to the fcdev-bootstrapped
	// credentials file (~/.cache/flowcatalyst-dev/mcp-credentials.json) so
	// `fcdev start --mcp` authenticates via client_credentials like the
	// standalone `fcdev mcp` — otherwise the in-process tools 403 against the
	// auth-gated platform. The bootstrap runs before StartMCP, so the file
	// exists by now. BaseURL stays the local listener.
	if mcfg.ClientID == "" && mcfg.ClientSecret == "" {
		if fileCfg := mcp.LoadConfig(); fileCfg.ClientID != "" || fileCfg.ClientSecret != "" {
			mcfg.ClientID = fileCfg.ClientID
			mcfg.ClientSecret = fileCfg.ClientSecret
		}
	}
	srv := mcp.New(mcfg)

	r := chi.NewRouter()
	// streamable-HTTP: POST + GET(SSE) + DELETE. FC_MCP_AUTH_TOKEN, when set,
	// is required of every caller (Run refuses a non-loopback bind without it).
	r.Handle("/mcp", mcp.RequireBearerToken(cfg.MCPAuthToken, srv.HTTPHandler()))
	r.Get("/health", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})

	addr := fmt.Sprintf("%s:%d", cfg.MCPBind, cfg.MCPPort)
	httpSrv := &http.Server{Addr: addr, Handler: r, ReadHeaderTimeout: 5 * time.Second}
	errCh := make(chan error, 1)
	go func() {
		slog.Info("mcp listening", "addr", addr, "platform_url", platformURL)
		if err := httpSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
	}()

	select {
	case <-ctx.Done():
	case err := <-errCh:
		slog.Error("mcp listener exited", "err", err)
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = httpSrv.Shutdown(shutdownCtx)
	slog.Info("mcp stopped")
}

// StartRouter runs the SQS message router in-process. Shares the
// internal/router/Server with the standalone cmd/fc-router binary —
// the cmd binary keeps the HTTP listener + signal handler, this
// launcher just hosts the wiring inside fc-server.
//
// pool is unused today: the router reads its pool definitions from
// FLOWCATALYST_CONFIG_URL, and queue backends (Postgres/SQS) are
// constructed per-pool inside the router. The signature keeps pool in
// case a future co-tenanted Postgres queue backend wants to share it.
func StartRouter(ctx context.Context, _ *pgxpool.Pool, cfg EnvCfg) {
	rcfg := router.ServerConfig{
		DevMode:             cfg.RouterDevMode,
		ConfigURL:           cfg.RouterConfigURL,
		ConfigPollInterval:  time.Duration(cfg.RouterConfigIntervalSec) * time.Second,
		NotifyWebhookURL:    cfg.RouterNotifyWebhookURL,
		NotifyMinSeverity:   cfg.RouterNotifyMinSeverity,
		NotifyBatchInterval: time.Duration(cfg.RouterNotifyBatchIntervalSec) * time.Second,
		DrainTimeout:        time.Duration(cfg.RouterDrainTimeoutSec) * time.Second,
		StandbyEnabled:      cfg.StandbyEnabled,
		StandbyRedisURL:     cfg.StandbyRedisURL,
		StandbyLockKey:      cfg.StandbyLockKey,
	}
	srv, err := router.NewServer(rcfg)
	if err != nil {
		slog.Error("router init failed", "err", err)
		return
	}
	if err := srv.Run(ctx); err != nil {
		slog.Error("router run failed", "err", err)
	}
}

// rateLimitPruneMargin is extra retention on top of the longest rate-limit
// window, so a replica whose clock trails the one that wrote a row can still
// count it. Cheap insurance: the excess is a few minutes of events.
const rateLimitPruneMargin = 10 * time.Minute

// loginAttemptsRetentionYears is how long iam_login_attempts partitions are
// kept (owner ruling X-03) before the housekeeping sweep below drops them —
// as whole partitions, never row DELETEs.
const loginAttemptsRetentionYears = 3

// StartPurger runs the periodic housekeeping loop that drops expired
// rows from the ephemeral auth tables: oauth_oidc_payloads
// (access/refresh tokens), oauth_oidc_login_states (the in-flight OIDC
// bridge state), webauthn_ceremonies (in-flight registration /
// authentication challenges), and portal_login_flows (parked
// /portal/authorize chains — only consumed rows are deleted inline, so
// abandoned logins rely on this sweep), plus expired email PINs, expired
// trusted devices, expired password-reset tokens and reset-approval requests
// ended more than 90 days ago. It also reaps iam_rate_limit_events,
// which is append-only and has no other reaper, and maintains the
// iam_login_attempts quarterly partitions (migration 049): ensuring the
// current and next quarter's partitions exist, and dropping partitions
// entirely older than loginAttemptsRetentionYears — a schema-level drop,
// never a row DELETE. Always-on; no env toggle.
//
// Cadence: every minute. Idempotent — each purge is a DELETE WHERE
// expires_at < NOW(), and the partition-maintenance calls are themselves
// idempotent (CREATE TABLE IF NOT EXISTS / a bounded DROP TABLE), so running
// them on the same tick as everything else costs a few cheap catalog
// lookups, not a separate cadence. Failures are logged and the loop keeps
// going.
func StartPurger(ctx context.Context, pool *pgxpool.Pool) {
	payloadRepo := payload.NewRepository(pool)
	loginStateRepo := bridge.NewLoginStateRepo(pool)
	ceremonyRepo := webauthn.NewCeremonyRepository(pool)
	portalFlowRepo := portalauth.NewFlowRepo(pool)
	mfaRepo := mfa.NewRepository(pool)
	resetTokenRepo := passwordreset.NewRepository(pool)
	resetApprovalRepo := resetapproval.NewRepository(pool)
	loginAttemptRepo := loginattempt.NewRepository(pool)
	fieldRepos := fieldidentity.NewRepos(pool)
	fieldSessions, fieldUnlockKeys := fieldRepos.Sessions, fieldRepos.UnlockKeys
	// Sign-in history retention for field workers; <= 0 keeps it forever.
	fieldLoginRetentionDays := envutil.Int("FC_FIELD_LOGIN_ATTEMPT_RETENTION_DAYS", 90)

	// The rate-limit reaper targets the Postgres events table specifically,
	// rather than whatever store ratelimit.Build selected: Redis expires its
	// own keys via TTL, so its Prune is a no-op, and constructing the store
	// here would open a second Redis connection to call it. Pruning
	// unconditionally also clears rows left behind by a deployment that
	// previously ran without FC_REDIS_URL. Retention is the longest configured
	// window plus a margin — any row older than that provably cannot affect a
	// count, since every check reads occurred_at > now() - window.
	rlEvents := ratelimit.NewPostgresStore(pool)
	rlRetention := ratelimit.PoliciesFromEnv().MaxWindow() + rateLimitPruneMargin

	// Clears OAuth secret-rotation overlaps once their window has closed, so a
	// superseded secret isn't retained at rest. Verification already refuses an
	// expired previous ref, so this is hygiene, not enforcement.
	oauthClients := platformauth.NewRepository(pool).OAuthClients

	// Browser sessions and opaque access tokens past their expiry
	// (iam_sessions, iam_access_tokens): expired rows are already refused on
	// lookup, so this only bounds table size.
	sessions := sessionstore.New(pool)
	accessTokens := accesstokenstore.New(pool)

	tick := time.NewTicker(time.Minute)
	defer tick.Stop()
	slog.Info("auth purger started")
	for {
		select {
		case <-ctx.Done():
			slog.Info("auth purger stopped")
			return
		case <-tick.C:
			if n, err := payloadRepo.PurgeExpired(ctx); err != nil {
				slog.Warn("oauth payload purge failed", "err", err)
			} else if n > 0 {
				slog.Debug("oauth payload purge", "removed", n)
			}
			if n, err := sessions.DeleteExpired(ctx); err != nil {
				slog.Warn("session purge failed", "err", err)
			} else if n > 0 {
				slog.Debug("session purge", "removed", n)
			}
			if n, err := accessTokens.DeleteExpired(ctx); err != nil {
				slog.Warn("access token purge failed", "err", err)
			} else if n > 0 {
				slog.Debug("access token purge", "removed", n)
			}
			if n, err := loginStateRepo.PurgeExpired(ctx); err != nil {
				slog.Warn("oidc login state purge failed", "err", err)
			} else if n > 0 {
				slog.Debug("oidc login state purge", "removed", n)
			}
			if n, err := ceremonyRepo.PurgeExpired(ctx); err != nil {
				slog.Warn("webauthn ceremony purge failed", "err", err)
			} else if n > 0 {
				slog.Debug("webauthn ceremony purge", "removed", n)
			}
			if n, err := portalFlowRepo.PurgeExpired(ctx); err != nil {
				slog.Warn("portal login flow purge failed", "err", err)
			} else if n > 0 {
				slog.Debug("portal login flow purge", "removed", n)
			}
			if n, err := mfaRepo.PurgeExpiredEmailPins(ctx); err != nil {
				slog.Warn("mfa email pin purge failed", "err", err)
			} else if n > 0 {
				slog.Debug("mfa email pin purge", "removed", n)
			}
			if n, err := mfaRepo.PurgeExpiredTrustedDevices(ctx); err != nil {
				slog.Warn("mfa trusted device purge failed", "err", err)
			} else if n > 0 {
				slog.Debug("mfa trusted device purge", "removed", n)
			}
			if n, err := resetTokenRepo.PurgeExpired(ctx); err != nil {
				slog.Warn("password reset token purge failed", "err", err)
			} else if n > 0 {
				slog.Debug("password reset token purge", "removed", n)
			}
			if n, err := resetApprovalRepo.PurgeExpired(ctx); err != nil {
				slog.Warn("reset approval purge failed", "err", err)
			} else if n > 0 {
				slog.Debug("reset approval purge", "removed", n)
			}
			// Field-worker plane: expired nonces, used/expired enrolment codes
			// older than a day, sessions expired or revoked over 30 days ago.
			if nonces, codes, sessions, err := fieldSessions.Purge(ctx); err != nil {
				slog.Warn("field identity purge failed", "err", err)
			} else if nonces+codes+sessions > 0 {
				slog.Debug("field identity purge", "nonces", nonces, "enrolmentCodes", codes, "sessions", sessions)
			}
			if challenges, keys, err := fieldUnlockKeys.Purge(ctx, time.Now().UTC(), time.Now().UTC().Add(-30*24*time.Hour)); err != nil {
				slog.Warn("field unlock key purge failed", "err", err)
			} else if challenges+keys > 0 {
				slog.Debug("field unlock key purge", "challenges", challenges, "revokedKeys", keys)
			}
			if n, err := fieldSessions.PurgeLoginAttempts(ctx, fieldLoginRetentionDays); err != nil {
				slog.Warn("field login attempt purge failed", "err", err)
			} else if n > 0 {
				slog.Debug("field login attempt purge", "removed", n, "retentionDays", fieldLoginRetentionDays)
			}
			if n, err := rlEvents.Prune(ctx, rlRetention); err != nil {
				slog.Warn("rate-limit event prune failed", "err", err)
			} else if n > 0 {
				slog.Debug("rate-limit event prune", "removed", n, "retention", rlRetention)
			}
			if n, err := oauthClients.PurgeLapsedPreviousSecrets(ctx); err != nil {
				slog.Warn("lapsed oauth previous-secret purge failed", "err", err)
			} else if n > 0 {
				slog.Debug("lapsed oauth previous-secret purge", "cleared", n)
			}
			// Current quarter too, not just next: a long gap between the
			// migration applying and the server first starting (or a
			// clock that's drifted) shouldn't leave inserts with nowhere
			// to land but the DEFAULT partition.
			now := time.Now().UTC()
			if err := loginAttemptRepo.EnsureQuarterlyPartition(ctx, now); err != nil {
				slog.Warn("login-attempts partition ensure failed", "err", err)
			}
			if err := loginAttemptRepo.EnsureQuarterlyPartition(ctx, now.AddDate(0, 3, 0)); err != nil {
				slog.Warn("login-attempts partition ensure failed", "err", err)
			}
			if names, err := loginAttemptRepo.DropPartitionsOlderThan(ctx, now.AddDate(-loginAttemptsRetentionYears, 0, 0)); err != nil {
				slog.Warn("login-attempts partition drop failed", "err", err)
			} else if len(names) > 0 {
				slog.Debug("login-attempts old partitions dropped", "partitions", names)
			}
		}
	}
}

// usageCloser builds the statement close job. Its events go through the platform sink with the
// payload store the API uses (FC_PAYLOAD_*), so this process writes them as the API would. Nil
// when the payload store cannot be opened: the job then does not run here (logged).
func usageCloser(ctx context.Context, pool *pgxpool.Pool, cfg EnvCfg, leader func() bool) *usageops.Closer {
	payloads, err := payloadstore.New(ctx, cfg.Payload, pool)
	if err != nil {
		slog.Error("usage close job: payload store not available, statements will not close here", "err", err)
		return nil
	}
	return &usageops.Closer{
		Statements: usage.NewStatements(pool),
		Clients:    client.NewRepository(pool),
		UoW:        usecasepgx.New(pool, platformsink.New().UsePayloads(payloads)),
		Config:     cfg.Usage,
		IsLeader:   leader,
	}
}
