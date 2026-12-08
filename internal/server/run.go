package server

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/auth/bridge"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/encryption"
	platformmw "github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/middleware"
	"github.com/flowcatalyst/flowcatalyst-go/internal/secretref"

	platformsink "github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/platformsink"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humachi"
	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/flowcatalyst/flowcatalyst-go/internal/oauthtoken"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/dispatch"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/dispatchjob"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/function"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/ingestion"
	"github.com/flowcatalyst/flowcatalyst-go/internal/router"
	routerapi "github.com/flowcatalyst/flowcatalyst-go/internal/router/api"
	"github.com/flowcatalyst/flowcatalyst-go/internal/stream"
)

// RunOptions lets the caller (fc-server / fcdev) extend the unified
// HTTP server without forking it. ExtraAPIRoutes runs after platform +
// router are mounted; Fallback runs as the NotFound handler (used to
// redirect legacy root/SPA URLs to /ui and return JSON 404s on API paths).
type RunOptions struct {
	ExtraAPIRoutes func(r chi.Router)
	Fallback       http.Handler
	// IsAPIPath reports whether a path belongs to an API surface rather than
	// to browser routes (consoleredirect.IsAPIPath): a GET that matches an API
	// route registered for another method then stays a 405 instead of reaching
	// the fallback. Nil: no path is.
	IsAPIPath func(path string) bool
	// FunctionRunner overrides the function runner's configuration (fc-dev
	// passes in-process credentials); nil reads FC_FUNCTIONS_* from the env.
	FunctionRunner *FunctionRunnerConfig
}

// Run is the single orchestrator that fc-server and fcdev both call.
// Responsibilities:
//   - build the API chi mux + huma API
//   - wire the platform aggregates (when cfg.PlatformEnabled)
//   - mount the router HTTP surface under cfg.RouterHTTPPrefix (when cfg.RouterEnabled)
//   - spawn background subsystems (scheduler, stream, outbox, router engine, mcp, purger)
//   - bridge stream.HealthService → router StreamHealthProvider so the
//     dashboard reflects live projection state when co-tenanted
//   - bind the API + metrics + (optional) MCP listeners
//   - block until ctx is cancelled, then drain and return
//
// Run never panics; it returns the first listener error or nil on
// graceful shutdown.
func Run(ctx context.Context, pool *pgxpool.Pool, cfg EnvCfg, opts RunOptions) error {
	// Derive a runCtx so a listener failure can cut subsystems off
	// before the caller's defer pool.Close() / pg.Stop() fires. Without
	// this the subsystem goroutines outlive the pool and spew
	// "closed pool" errors during shutdown.
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	bridge.SetIssuerPatternStrict(cfg.OIDCIssuerPatternStrict)
	bridge.SetIssuerPatternRequirePinned(cfg.OIDCIssuerPatternRequirePinned)
	bridge.SetRoleSyncRequireAllowList(cfg.OIDCRoleSyncRequireAllowlist)
	platformmw.SetSessionCookieSecure(!cfg.AuthAllowTestHeaders)
	if err := platformmw.SetSessionSameSite(cfg.SessionCookieSameSite); err != nil {
		return err
	}
	if err := cfg.CheckIngestionLease(); err != nil {
		return err
	}
	if err := cfg.CheckTrustedProxyHops(); err != nil {
		return err
	}
	if err := cfg.CheckCredentialPublish(); err != nil {
		return err
	}
	logClientAddrRule(cfg.HTTPTrustedProxyHops)
	// An MCP listener reachable from the network with no caller token would
	// hand the platform's reads to anyone who can connect. The server does
	// not start in that state (owner ruling 2026-11-12).
	if err := cfg.CheckMCPListen(); err != nil {
		return err
	}
	// Build the secret-reference resolver now (no AWS client is created until a
	// reference resolves) so a loose FC_SECRET_REFERENCE_ALLOW entry is
	// warned about at boot.
	_ = secretref.Default()
	// A malformed FLOWCATALYST_APP_KEY or FLOWCATALYST_APP_KEY_PREVIOUS entry
	// is fatal on every tier, not only where the encryption service happens to
	// be built: the dispatch-auth and PIN keys derive from the same values.
	if _, err := encryption.FromEnv(); err != nil {
		return fmt.Errorf("app key: %w", err)
	}

	// Always build a stream HealthService — empty when stream is off so
	// the router's StreamHealthProvider reports zero streams gracefully.
	streamHealth := stream.NewHealthService()

	// Dispatch queue settings are resolved ONCE, here, before any subsystem
	// starts: a deployment that asks for SQS queues without the prefix (or
	// without an addressable account/region) is misconfigured, and must fail
	// loudly at boot rather than compose meaningless queue names at runtime.
	// The same value feeds the served router-config document and the
	// scheduler's publisher, so the two can never disagree about queue type.
	dispatchSettings, err := dispatch.ResolveSettings(
		cfg.DispatchQueueType, cfg.DispatchQueueURL, cfg.DispatchQueueRegion,
		cfg.DispatchQueuePrefix, cfg.DatabaseURL)
	if err != nil {
		return fmt.Errorf("dispatch queue settings: %w", err)
	}

	r := chi.NewRouter()
	useEdgeMiddleware(r, cfg.HTTPTrustedProxyHops)
	r.Use(middleware.Recoverer)
	r.Get("/health", healthHandler)

	var routerSrv *router.Server
	var routerErr error
	var platformAuth func(http.Handler) http.Handler
	var platformHandles PlatformHandles

	if cfg.PlatformEnabled {
		var err error
		platformHandles, err = WirePlatform(r, pool, cfg, dispatchSettings)
		if err != nil {
			return fmt.Errorf("platform wiring: %w", err)
		}
		platformAuth = platformHandles.Authenticate
		// The payload store's health (docs/payload-offload-design.md,
		// sections 7 and 13): on the API listener beside /health, and in the
		// metrics listener's /ready. Never a readiness or liveness failure.
		r.Get(PayloadStoreHealthPath, payloadStoreHealth(platformHandles.Payloads))
		runningPayloads.Store(platformHandles.Payloads)
		defer runningPayloads.Store(nil)
		slog.Info("platform API wired")
	}

	// The debug surface's gate (nil: not mounted). See newDebugGate.
	var debugGate func(http.Handler) http.Handler
	if cfg.DebugEndpointsEnabled {
		debugGate = newDebugGate(resolveRouterAuth(), platformAuth)
		if debugGate == nil {
			slog.Warn("FC_DEBUG_ENDPOINTS_ENABLED is set but nothing here can authenticate a caller " +
				"(no router Basic auth, no platform API in this process); the debug endpoints are NOT mounted")
		}
	}

	// Per-message pprof labels are read only through the debug endpoints.
	router.SetProfilerLabels(debugGate != nil)

	var routerState *routerapi.State
	if cfg.RouterEnabled {
		routerSrv, routerErr = newRouterServer(cfg, pool)
		if routerErr != nil {
			return fmt.Errorf("router init: %w", routerErr)
		}
		prefix := cfg.RouterHTTPPrefix
		if prefix == "" {
			prefix = "/router"
		}
		routerState = MountRouterHTTP(r, prefix, routerSrv, streamHealth, cfg, debugGate)
		slog.Info("router HTTP mounted", "prefix", prefix)
		if debugGate != nil {
			slog.Info("debug endpoints mounted (authenticated)", "path", prefix+"/debug/")
		}
	} else if debugGate != nil {
		// No router in this process: the same surface (pprof, expvar, a dump
		// of every goroutine) at /debug on the API listener.
		routerapi.MountDebug(r, &routerapi.State{}, debugGate)
		slog.Info("debug endpoints mounted (authenticated)", "path", "/debug/")
	}

	// SIGQUIT writes the router dump (workers, held groups, every stack) to
	// stderr and keeps running; a second one within 5s dumps and exits.
	stopSIGQUIT := installSIGQUITDump(func(w io.Writer) { routerapi.WriteDump(w, routerState) })
	defer stopSIGQUIT()

	// The push gateway (FC_PUSH_ENABLED): the framework's push module under /api/push/*. Started
	// before the listeners bind and before the fallback is mounted, so its routes are served from
	// the first request and the SPA fallback never swallows them. Its shutdown is ordered below:
	// the drain before the HTTP server's, the stop after it.
	pushGW, err := startPushIfEnabled(ctx, r, pool, cfg, platformHandles)
	if err != nil {
		return fmt.Errorf("push gateway: %w", err)
	}
	if pushGW != nil {
		runningPushGateway.Store(pushGW)
		defer func() {
			runningPushGateway.Store(nil)
			if err := pushGW.Shutdown(); err != nil {
				slog.Warn("push gateway shutdown", "err", err)
			}
		}()
	}

	if opts.ExtraAPIRoutes != nil {
		opts.ExtraAPIRoutes(r)
	}
	if opts.Fallback != nil {
		mountFallback(r, opts.Fallback, opts.IsAPIPath)
	}

	// ── Listeners: BIND before any subsystem starts ───────────────────────
	// The router fetches its configuration document over HTTP, and in a
	// co-tenanted process (fcdev, or a single-binary deployment) that document
	// is served by this very listener. Binding first means the router's first
	// fetch finds an open port instead of connection-refused — the kernel
	// accepts as soon as Listen returns, and Serve below picks the connection
	// up. Serving still starts after the subsystems, so nothing is answered
	// before its dependencies are running.
	apiSrv := &http.Server{
		Addr:              listenAddrs(cfg.APIBind, cfg.APIPort)[0],
		Handler:           r,
		ReadHeaderTimeout: 10 * time.Second,
		Protocols:         cleartextHTTP2Protocols(),
	}
	metricsSrv := &http.Server{
		Addr:              listenAddrs(cfg.APIBind, cfg.MetricsPort)[0],
		Handler:           metricsRouter(cfg, pushGatherers(pushGW)...),
		ReadHeaderTimeout: 5 * time.Second,
	}
	if cfg.AuthAllowTestHeaders && cfg.APIBind != BindLoopback {
		slog.Warn("test-header authentication is enabled and the API is not bound to loopback only: "+
			"this instance is reachable from the network and the default dev administrator credentials are public",
			"bind", cmp.Or(cfg.APIBind, "all interfaces"), "api_port", cfg.APIPort)
	}
	if cfg.PlatformEnabled {
		if err := checkFieldAttestationStatusURL(); err != nil {
			return err
		}
	}
	apiLns, err := openListeners(cfg.APIBind, cfg.APIPort)
	if err != nil {
		return fmt.Errorf("api listener: %w", err)
	}
	metricsLns, err := openListeners(cfg.APIBind, cfg.MetricsPort)
	if err != nil {
		closeAll(apiLns)
		return fmt.Errorf("metrics listener: %w", err)
	}

	// ── Background subsystems ─────────────────────────────────────────────
	var wg sync.WaitGroup
	if cfg.PlatformEnabled {
		if platformHandles.SigningKeys != nil {
			platformHandles.SigningKeys(ctx)
		}
		go StartPurger(ctx, pool)
		// The attestation key status list for unlock keys under REQUIRED,
		// fetched in the background (no request waits on it); off unless
		// attestation roots are configured.
		go runFieldAttestationStatus(ctx, platformHandles.FieldAttestationSweep)

		// A-01 backstop. The router→platform settled hook
		// (POST /api/dispatch/settled) is the fast path for marking the
		// untried siblings a BLOCK_ON_ERROR group leaves behind; this sweep
		// catches what the hook misses — a dropped call, or a router that
		// died between the ACK and the callback. Without it those rows sit
		// at QUEUED/PROCESSING forever, which is the failure A-01 exists to
		// close, so the hook alone is not sufficient.
		//
		// Gated with the purger (platform housekeeping over the platform's
		// own tables) rather than with the scheduler: the rows are stranded
		// whether or not this process happens to be the one dispatching.
		// Not leader-gated — each sweep is a conditional UPDATE guarded on
		// status IN (QUEUED, PROCESSING), so concurrent instances are safe.
		go dispatchjob.RunReaper(ctx, dispatchjob.NewRepository(pool),
			dispatchjob.DefaultReaperInterval, dispatchjob.DefaultProcessingLiveAfter)

		// Idempotency keys of SDK-created dispatch jobs past
		// dispatchjob.JobKeysRetention (migration 099). Not leader-gated:
		// bounded, idempotent deletes, as the reaper above.
		go dispatchjob.RunJobKeyRetention(ctx, dispatchjob.NewRepository(pool), 10*time.Minute)

		// Function trace-log retention (docs/function-trace-design.md section
		// 1, decision 8): a sweep of records past
		// FC_FUNCTIONS_TRACE_RETENTION_DAYS across all functions every
		// FC_FUNCTIONS_TRACE_PRUNE_INTERVAL_MINUTES, and of each function with
		// a live window every 10 minutes. Not leader-gated: bounded DELETEs of
		// rows that are past retention, idempotent under concurrent replicas
		// (the same posture as the reaper above).
		go function.RunTraceRetention(ctx, function.NewRepository(pool), cfg.FunctionsTrace,
			function.DefaultTracePruneDelay, cfg.FunctionsTrace.PruneInterval)

		// Ingestion runtime records past retention (metrics and failures 30
		// days, test requests a day, expired leases, runtimes unseen for 7
		// days). Gated with the platform housekeeping, not the scheduler, and
		// not leader-gated: bounded idempotent deletes, as the trace-log
		// retention above.
		if cfg.IngestionEnabled {
			go ingestion.RunRetention(ctx, ingestion.NewRepository(pool),
				ingestion.DefaultRetentionDelay, ingestion.DefaultRetentionInterval)
			// fc_ingestion_unheld: the live polled ingestions no runtime has
			// held for a lease and two minutes, recounted every minute. A
			// read on every replica, not leader-gated.
			go ingestion.RunUnheldGauge(ctx, ingestion.NewRepository(pool), cfg.IngestionLease, ingestion.UnheldInterval)
		}

		// Function control plane's NOTIFY fng_desired fan-out
		// (docs/function-runner-plan.md §8.3). Not leader-gated: every
		// platform process LISTENs and fans out to its own in-process
		// waiters only, so running it on every replica is correct, not
		// just harmless.
		if platformHandles.FunctionControlListener != nil {
			go platformHandles.FunctionControlListener.Run(ctx)
		}
		if platformHandles.FeatureFlagWatcher != nil {
			go platformHandles.FeatureFlagWatcher.Run(ctx)
		}
	}
	if startSchedulerIfEnabled(ctx, &wg, pool, cfg, dispatchSettings) {
		slog.Info("scheduler started")
	}
	if cfg.ScheduledJobEnabled {
		wg.Go(func() { StartScheduledJobScheduler(ctx, pool, cfg) })
		slog.Info("scheduled-job scheduler started")
	}
	if cfg.PlatformEnabled && cfg.CredentialPublish.Enabled() {
		publisher, err := newCredentialPublisher(ctx, pool, cfg)
		if err != nil {
			return fmt.Errorf("credential publishing: %w", err)
		}
		wg.Go(func() { publisher.Run(ctx) })
		slog.Info("credential publisher started", "store", cfg.CredentialPublish.Store, "prefix", cfg.CredentialPublish.Prefix)
	}
	if cfg.StreamEnabled {
		wg.Go(func() {
			StartStreamProcessorWithHealth(ctx, pool, cfg, streamHealth)
		})
		slog.Info("stream processor started")
	}
	if cfg.OutboxEnabled {
		wg.Go(func() { StartOutboxProcessor(ctx, pool, cfg) })
		slog.Info("outbox processor started")
	}
	if cfg.RouterEnabled {
		wg.Go(func() {
			if err := routerSrv.Run(ctx); err != nil {
				slog.Warn("router run failed", "err", err)
			}
		})
		slog.Info("router engine started")
	}
	if cfg.MCPEnabled {
		wg.Go(func() { StartMCP(ctx, cfg) })
		slog.Info("mcp started")
	}
	fnCfg := opts.FunctionRunner
	if fnCfg == nil {
		c := LoadFunctionRunnerEnv(cfg)
		fnCfg = &c
	}
	if fnCfg.Enabled {
		wg.Go(func() { StartFunctionRunner(ctx, *fnCfg) })
		slog.Info("function runner started")
	}

	// ── Serve on the already-bound listeners ──────────────────────────────
	listenErr := make(chan error, len(apiLns)+len(metricsLns))
	serveAll(apiSrv, apiLns, "api", listenErr)
	serveAll(metricsSrv, metricsLns, "metrics", listenErr)

	var runErr error
	select {
	case <-ctx.Done():
		slog.Info("shutdown signal received")
	case err := <-listenErr:
		slog.Error("listener exited", "err", err)
		runErr = err
	}

	// Streams are connections that never finish, so the push gateway ends them all (and refuses
	// new ones with 503) as the drain begins; the clients reconnect to another task. Without this
	// the HTTP server below would wait out its whole timeout for them.
	if pushGW != nil {
		pushGW.Drain()
	}

	// Cancel every subsystem ctx BEFORE pool.Close() / pg.Stop() can fire
	// in the parent's defer chain — otherwise projectors keep polling a
	// closed pool and we spew "closed pool" errors during shutdown.
	cancel()

	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer shutdownCancel()
	_ = apiSrv.Shutdown(shutdownCtx)
	_ = metricsSrv.Shutdown(shutdownCtx)
	wg.Wait()
	slog.Info("server stopped")
	return runErr
}

// MountRouterHTTP nests the router API + dashboard + Prometheus under
// the supplied prefix. Authentication is BasicAuth (env-driven). The
// router engine itself must be started separately — this only wires
// the HTTP surface that reads its state.
//
// debugGate, when non-nil, also mounts the debug surface (pprof, expvar, the
// router dump) at <prefix>/debug behind it; see newDebugGate. Returns the
// router API state, which the SIGQUIT dump reads.
func MountRouterHTTP(r chi.Router, prefix string, srv *router.Server, streamHealth *stream.HealthService, cfg EnvCfg, debugGate func(http.Handler) http.Handler) *routerapi.State {
	state := routerapi.FromServer(srv)
	if streamHealth != nil {
		state.StreamHealth = streamHealthBridge{svc: streamHealth}
	}
	r.Route(prefix, func(sub chi.Router) {
		// BasicAuth on the router prefix. Disabled when no creds set.
		sub.Use(routerapi.BasicAuthMiddleware(resolveRouterAuth()))
		humaCfg := huma.DefaultConfig("FlowCatalyst Router API", routerapi.Version)
		// Nest the spec under the prefix so external tooling can grab
		// the OpenAPI doc at <prefix>/openapi.json.
		// Drop huma's $schema link injection (the wire contract never emits it), matching
		// the platform API config in wire.go.
		humaCfg.SchemasPath = ""
		api := humachi.New(sub, humaCfg)
		routerapi.Register(api, state)
		routerapi.MountDashboard(sub)
		sub.Mount("/metrics", routerapi.PrometheusHandler(state))
		if debugGate != nil {
			routerapi.MountDebug(sub, state, debugGate)
		}
	})
	return state
}

// resolveRouterAuth reads the router HTTP BasicAuth config, accepting the legacy
// AUTH_BASIC_USERNAME / AUTH_BASIC_PASSWORD names as aliases for
// FC_ROUTER_AUTH_USER / FC_ROUTER_AUTH_PASS. AUTH_MODE=NONE (case-insensitive)
// forces auth off regardless of creds; any other value (incl. BASIC or unset)
// uses the resolved creds — an empty username disables auth.
// (The router HTTP surface supports basic/none
// only; OIDC modes are not honoured here.)
func resolveRouterAuth() routerapi.BasicAuthConfig {
	if strings.EqualFold(strings.TrimSpace(os.Getenv("AUTH_MODE")), "NONE") {
		return routerapi.BasicAuthConfig{}
	}
	return routerapi.BasicAuthConfig{
		Username: envFirst("FC_ROUTER_AUTH_USER", "AUTH_BASIC_USERNAME", ""),
		Password: envFirst("FC_ROUTER_AUTH_PASS", "AUTH_BASIC_PASSWORD", ""),
	}
}

// streamHealthBridge adapts the in-process stream.HealthService into
// the routerapi.StreamHealthProvider surface. Conversion is per-call so
// the router always sees fresh counters.
type streamHealthBridge struct{ svc *stream.HealthService }

func (b streamHealthBridge) Aggregate() routerapi.StreamHealthAggregate {
	agg := b.svc.Aggregate()
	streams := make([]routerapi.StreamHealth, 0, len(agg.Streams))
	for _, s := range agg.Streams {
		streams = append(streams, routerapi.StreamHealth{
			Name:           s.Name,
			Status:         string(s.Status),
			Running:        s.Running,
			Healthy:        s.Healthy,
			BatchSequence:  s.BatchSequence,
			ErrorCount:     s.ErrorCount,
			LastPollTimeMs: s.LastPollTimeMs,
		})
	}
	return routerapi.StreamHealthAggregate{
		Healthy:          agg.Healthy,
		TotalStreams:     agg.TotalStreams,
		HealthyStreams:   agg.HealthyStreams,
		UnhealthyStreams: agg.UnhealthyStreams,
		Streams:          streams,
	}
}

func (b streamHealthBridge) IsLive() bool  { return b.svc.IsLive() }
func (b streamHealthBridge) IsReady() bool { return b.svc.IsReady() }

// newRouterServer wraps router.NewServer with the env-driven router config.
//
// There is ONE code path, dev and prod alike: the router learns its queues and
// pools from the config URL it polls, and nothing else. In dev that URL points
// at this platform's own served document, which names Postgres-backed queues
// instead of SQS ones — the dev/prod difference is the queue TYPE inside one
// document, not a separate branch here. Without a config URL the router starts
// with no queues and no pools at all; FC_DEFAULT_BROKER no longer changes that.
func newRouterServer(cfg EnvCfg, pool *pgxpool.Pool) (*router.Server, error) {
	rcfg := router.ServerConfig{
		DevMode:              cfg.RouterDevMode,
		ConfigURL:            cfg.RouterConfigURL,
		ConfigPollInterval:   time.Duration(cfg.RouterConfigIntervalSec) * time.Second,
		NotifyWebhookURL:     cfg.RouterNotifyWebhookURL,
		NotifyMinSeverity:    cfg.RouterNotifyMinSeverity,
		NotifyBatchInterval:  time.Duration(cfg.RouterNotifyBatchIntervalSec) * time.Second,
		DrainTimeout:         time.Duration(cfg.RouterDrainTimeoutSec) * time.Second,
		SynthPoolIdleAge:     time.Duration(cfg.RouterSynthPoolIdleSecs) * time.Second,
		DeferralMaxDelay:     time.Duration(cfg.RouterDeferralMaxDelaySecs) * time.Second,
		DeferralBudget:       cfg.RouterDeferralBudget,
		StrictRouting:        cfg.RouterStrictRouting,
		HTTP2ReadIdleTimeout: time.Duration(cfg.RouterHTTP2ReadIdleSecs) * time.Second,
		HTTP2PingTimeout:     time.Duration(cfg.RouterHTTP2PingTimeoutSecs) * time.Second,
		StandbyEnabled:       cfg.StandbyEnabled,
		StandbyRedisURL:      cfg.StandbyRedisURL,
		StandbyLockKey:       cfg.StandbyLockKey,
		// ALB self-registration: register on leader-gain / non-standby start,
		// deregister on leader-loss / drain. No-op unless FC_ALB_ENABLED + the
		// target group ARN + instance IP are set.
		Traffic: router.TrafficConfig{
			Enabled:                    cfg.ALBEnabled,
			TargetGroupARN:             cfg.ALBTargetGroupARN,
			InstanceIP:                 cfg.ALBInstanceIP,
			Port:                       int32(cfg.ALBPort),
			Region:                     cfg.ALBRegion,
			DeregistrationDelaySeconds: int64(cfg.ALBDeregDelaySec),
		},
	}
	srv, err := router.NewServer(rcfg)
	if err != nil {
		return nil, err
	}
	// F29: a client, dispatch pool or subscription written by this process
	// nudges the router's config watcher, so a new client's dispatch queue is
	// consumed within about a second rather than at the next poll.
	platformsink.SetRouterConfigHook(srv.NudgeConfig)

	// A-01: report the untried siblings ackBuffered ACKs off the broker when a
	// BLOCK_ON_ERROR head fails terminally, so the platform can mark the group
	// pending instead of leaving those job rows stranded at QUEUED/PROCESSING.
	// Set BEFORE any Reconfigure below, so every pool — configured and
	// synthesised alike — is built holding it.
	//
	// Left nil when no platform URL is configured: that is a standalone router
	// with nothing to report to, and it must behave exactly as it did before
	// this feature existed. The platform-side reaper is the backstop in both
	// cases, so a missing URL degrades the recovery latency (to the reaper's
	// 2-minute sweep) rather than breaking it.
	if cfg.RouterPlatformURL != "" {
		srv.Manager.SetSettledReporter(router.NewHTTPSettledReporter(
			router.SettledReporterConfig{Endpoint: cfg.RouterPlatformURL},
		))
		slog.Info("router: settled-message hook enabled", "platform_url", cfg.RouterPlatformURL)
	}

	// The router authenticates to its own platform to fetch the config
	// document. Refused here, at the composition root, rather than failing on
	// the first fetch: a half-configured credential is a deployment mistake,
	// and the router would otherwise 401 against its own platform every
	// attempt, for ever, with only a warning to show for it.
	haveID := strings.TrimSpace(cfg.RouterClientID) != ""
	haveSecret := strings.TrimSpace(cfg.RouterClientSecret) != ""
	switch {
	case haveID != haveSecret:
		return nil, errors.New(
			"FC_ROUTER_CLIENT_ID and FC_ROUTER_CLIENT_SECRET must be set together (one without the other " +
				"cannot authenticate to the platform's router-config document)")
	case haveID && strings.TrimSpace(cfg.RouterPlatformURL) == "":
		return nil, errors.New(
			"FC_ROUTER_CLIENT_ID/SECRET need FC_ROUTER_PLATFORM_URL: the credential belongs to one platform, " +
				"and a comma-separated FLOWCATALYST_CONFIG_URL may list third-party config services the " +
				"credential must never be sent to")
	case haveID && srv.ConfigSource != nil:
		srv.ConfigSource.SetCredentials(
			oauthtoken.New(cfg.RouterPlatformURL, cfg.RouterClientID, cfg.RouterClientSecret, nil),
			cfg.RouterPlatformURL)
		slog.Info("router: config document fetched with client credentials",
			"platform_url", cfg.RouterPlatformURL, "client_id", cfg.RouterClientID)
	}

	_ = pool // the router's consumers open their own connections per queue
	return srv, nil
}
