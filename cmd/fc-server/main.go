// Command fc-server is the FlowCatalyst unified production server.
//
// Subcommands:
//
//	fc-server reencrypt [--dry-run] [--batch-size N]
//	    move every stored encrypted value to the current FLOWCATALYST_APP_KEY
//	    after a key rotation (docs/key-rotation.md)
//	fc-server signing-keys list | rotate --alg ALG [--immediate] | expire KID
//	    inspect and rotate the JWT signing keyring (docs/jwt-signing-keys.md)
//
// Single binary; every subsystem is independently togglable via
// FC_*_ENABLED env vars so the same image can be deployed as the API
// tier, a worker tier, or both.
// fcdev wraps the same `server.Run` orchestrator with
// embedded-Postgres + dev defaults for local work.
//
// See internal/server/envcfg.go for the full env-var list.
package main

import (
	"context"
	"log/slog"
	"os"
	"os/signal"
	"runtime/debug"
	"syscall"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/flowcatalyst/flowcatalyst-go/internal/consoleredirect"
	"github.com/flowcatalyst/flowcatalyst-go/internal/logging"
	"github.com/flowcatalyst/flowcatalyst-go/internal/migrate"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/seed"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/database"
	"github.com/flowcatalyst/flowcatalyst-go/internal/runtimetune"
	"github.com/flowcatalyst/flowcatalyst-go/internal/server"
)

func main() {
	logging.Init()

	// Operator subcommands run and exit; with no subcommand the server runs.
	if len(os.Args) > 1 && os.Args[1] == "reencrypt" {
		os.Exit(runReencrypt(os.Args[2:], os.Stdout, os.Stderr))
	}
	if len(os.Args) > 1 && os.Args[1] == "signing-keys" {
		os.Exit(runSigningKeys(os.Args[2:], os.Stdout, os.Stderr))
	}

	// A panic anywhere in main's own call tree (config load, DB connect,
	// server.Run's synchronous setup) would otherwise unwind straight past
	// every deferred cleanup and print only a bare Go runtime stack trace —
	// on stderr, same as our JSON logs, but NOT through slog, so it's easy
	// to miss in a log pipeline that filters/parses JSON lines. This
	// guarantees at least one structured, greppable line exists before the
	// process exits, whatever crashed. It can't catch a panic in another
	// goroutine (Go doesn't allow that), but startup and the main loop
	// itself run here.
	defer func() {
		if r := recover(); r != nil {
			slog.Error("fc-server: panic, exiting", "panic", r, "stack", string(debug.Stack()))
			os.Exit(2)
		}
	}()

	cfg := server.LoadEnv()
	if err := cfg.CheckTestHeadersAllowed(os.Getenv("APP_ENV")); err != nil {
		slog.Error("fc-server: refusing to start", "err", err)
		os.Exit(1) //nolint:gocritic // fatal startup refusal; the deferred panic recover is moot
	}
	// Customer webhook targets may not reach loopback, cloud metadata or (by
	// default) private networks. Only the internal policy, used for the
	// deliveries the platform wrote itself (the function runner), is exempt.
	cfg.ApplyDeliveryPolicy()

	// GOMAXPROCS under a 1-CPU quota, and a higher GC target (plus a soft
	// memory limit from the cgroup) when the router or scheduler runs.
	runtimetune.ApplyFromEnv(cfg.RouterEnabled || cfg.SchedulerEnabled)

	slog.Info("starting fc-server",
		"platform", cfg.PlatformEnabled,
		"router", cfg.RouterEnabled,
		"scheduler", cfg.SchedulerEnabled,
		"stream", cfg.StreamEnabled,
		"outbox", cfg.OutboxEnabled,
		"push", cfg.PushEnabled,
		"mcp", cfg.MCPEnabled,
		"standby", cfg.StandbyEnabled,
		"api_port", cfg.APIPort,
		"metrics_port", cfg.MetricsPort,
	)

	rootCtx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// The platform database is only needed by subsystems that read/write
	// Postgres. A standalone router-only deployment
	// needs no database — it reads its config from the platform API
	// and processes the queue — so skip the connect/migrate/seed entirely. The
	// router path in server.Run never dereferences the pool, so a nil pool is
	// safe. MCP also dials the platform over HTTP rather than the pool.
	needsDB := cfg.PlatformEnabled || cfg.StreamEnabled || cfg.SchedulerEnabled ||
		cfg.ScheduledJobEnabled || cfg.OutboxEnabled || cfg.PushEnabled

	var pool *pgxpool.Pool
	if needsDB {
		// AWS Secrets Manager DB mode: when DB_SECRET_ARN + DB_HOST are set (and no
		// explicit FC_DATABASE_URL/DATABASE_URL), resolve the connection from the
		// secret.
		if dbURL, ok, err := server.ResolveDBSecretURL(rootCtx); err != nil {
			slog.Error("resolve DB secret failed", "err", err)
			os.Exit(1) //nolint:gocritic // fatal startup error before the run loop; the deferred cancel is moot as the process is exiting
		} else if ok {
			cfg.DatabaseURL = dbURL
			slog.Info("resolved database URL from AWS Secrets Manager")
		}

		// DB-secret rotation: when SM mode + DB_SECRET_REFRESH_INTERVAL_MS != 0,
		// poll for rotated creds and inject them into new connections (no restart).
		dbCfg := database.Config{URL: cfg.DatabaseURL}
		var beforeConnect func(context.Context, *pgx.ConnConfig) error
		if refresher, err := server.NewDBSecretRefresher(rootCtx); err != nil {
			slog.Error("DB secret refresher init failed", "err", err)
			os.Exit(1)
		} else if refresher != nil {
			beforeConnect = refresher.BeforeConnect
			go refresher.Run(rootCtx)
			slog.Info("DB secret rotation enabled")
		}

		p, err := database.NewPoolWithBeforeConnect(rootCtx, dbCfg, beforeConnect)
		if err != nil {
			slog.Error("postgres connect failed", "err", err)
			os.Exit(1)
		}
		defer p.Close()
		pool = p
		slog.Info("postgres connected")

		if err := migrate.Run(rootCtx, pool); err != nil {
			slog.Error("migrations failed", "err", err)
			os.Exit(1)
		}
		slog.Info("migrations applied")

		if err := seed.NewSeeder(pool).Run(rootCtx); err != nil {
			slog.Error("seed failed", "err", err)
			os.Exit(1)
		}
		slog.Info("seed complete")
	} else {
		slog.Info("no database-backed subsystem enabled; skipping postgres connect/migrate/seed",
			"router", cfg.RouterEnabled, "mcp", cfg.MCPEnabled)
	}

	// SIGTERM / SIGINT → cancel rootCtx → server.Run drains.
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt, syscall.SIGTERM)
	go func() {
		<-stop
		slog.Info("shutdown signal received")
		cancel()
	}()

	// Redirect legacy root/SPA URLs (/, /dashboard, /auth/login, ...) to /ui
	// when the platform API is enabled. A router-only or worker-only instance
	// must NOT install this fallback, otherwise hitting "/" redirects to a /ui
	// surface that instance does not mount (the router's own UI/API lives under
	// the /router prefix).
	runOpts := server.RunOptions{}
	if cfg.PlatformEnabled {
		runOpts.Fallback = consoleredirect.Handler()
		runOpts.IsAPIPath = consoleredirect.IsAPIPath
	}

	if err := server.Run(rootCtx, pool, cfg, runOpts); err != nil {
		slog.Error("fc-server exited with error", "err", err)
		os.Exit(1)
	}
}
