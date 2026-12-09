package server

import (
	"context"
	"strings"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/dispatch"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/scheduler"
)

// The ECS task definitions set these deployment names; LoadEnv must honour
// them, with the FC_* name winning where one exists.
func TestLoadEnv_DeployedAliases(t *testing.T) {
	t.Run("defaults", func(t *testing.T) {
		for _, k := range []string{
			"FC_API_PORT", "PORT",
			"FC_DISPATCH_PROCESSING_ENDPOINT", "DISPATCH_SCHEDULER_PROCESSING_ENDPOINT",
			"OIDC_SESSION_TTL", "FC_JWT_ACCESS_TOKEN_TTL_SECS", "OIDC_ACCESS_TOKEN_TTL", "OIDC_REFRESH_TOKEN_TTL",
		} {
			t.Setenv(k, "")
		}
		c := LoadEnv()
		if c.DispatchProcessingEndpoint != "http://localhost:8080/api/dispatch/process" {
			t.Errorf("DispatchProcessingEndpoint = %q", c.DispatchProcessingEndpoint)
		}
		if c.SessionTTLSecs != 86400 || c.AccessTokenTTLSecs != 3600 || c.RefreshTokenTTLSecs != 604800 {
			t.Errorf("TTLs = %d/%d/%d, want 86400/3600/604800", c.SessionTTLSecs, c.AccessTokenTTLSecs, c.RefreshTokenTTLSecs)
		}
	})

	t.Run("deployed names", func(t *testing.T) {
		t.Setenv("FC_DISPATCH_PROCESSING_ENDPOINT", "")
		t.Setenv("DISPATCH_SCHEDULER_PROCESSING_ENDPOINT", "http://fc-platform:8080/api/dispatch/process")
		t.Setenv("OIDC_SESSION_TTL", "28800")
		t.Setenv("FC_JWT_ACCESS_TOKEN_TTL_SECS", "")
		t.Setenv("OIDC_ACCESS_TOKEN_TTL", "1800")
		t.Setenv("OIDC_REFRESH_TOKEN_TTL", "2592000")
		c := LoadEnv()
		if c.DispatchProcessingEndpoint != "http://fc-platform:8080/api/dispatch/process" {
			t.Errorf("DispatchProcessingEndpoint = %q", c.DispatchProcessingEndpoint)
		}
		if c.SessionTTLSecs != 28800 || c.AccessTokenTTLSecs != 1800 || c.RefreshTokenTTLSecs != 2592000 {
			t.Errorf("TTLs = %d/%d/%d, want 28800/1800/2592000", c.SessionTTLSecs, c.AccessTokenTTLSecs, c.RefreshTokenTTLSecs)
		}
	})

	t.Run("FC name wins", func(t *testing.T) {
		t.Setenv("FC_DISPATCH_PROCESSING_ENDPOINT", "http://a/api/dispatch/process")
		t.Setenv("DISPATCH_SCHEDULER_PROCESSING_ENDPOINT", "http://b/api/dispatch/process")
		t.Setenv("FC_JWT_ACCESS_TOKEN_TTL_SECS", "600")
		t.Setenv("OIDC_ACCESS_TOKEN_TTL", "1800")
		c := LoadEnv()
		if c.DispatchProcessingEndpoint != "http://a/api/dispatch/process" {
			t.Errorf("DispatchProcessingEndpoint = %q", c.DispatchProcessingEndpoint)
		}
		if c.AccessTokenTTLSecs != 600 {
			t.Errorf("AccessTokenTTLSecs = %d, want 600", c.AccessTokenTTLSecs)
		}
	})

	t.Run("non-positive falls back", func(t *testing.T) {
		t.Setenv("OIDC_SESSION_TTL", "0")
		t.Setenv("FC_JWT_ACCESS_TOKEN_TTL_SECS", "-5")
		t.Setenv("OIDC_ACCESS_TOKEN_TTL", "")
		t.Setenv("OIDC_REFRESH_TOKEN_TTL", "nope")
		c := LoadEnv()
		if c.SessionTTLSecs != 86400 || c.AccessTokenTTLSecs != 3600 || c.RefreshTokenTTLSecs != 604800 {
			t.Errorf("TTLs = %d/%d/%d, want defaults", c.SessionTTLSecs, c.AccessTokenTTLSecs, c.RefreshTokenTTLSecs)
		}
	})
}

// The fcdev login lifetime is its own knob, independent of
// OIDC_REFRESH_TOKEN_TTL (deployments set that one to 30 days).
func TestLoadEnv_FcdevLoginRefreshTTL(t *testing.T) {
	t.Setenv("OIDC_REFRESH_TOKEN_TTL", "2592000")
	t.Setenv("FC_FCDEV_LOGIN_REFRESH_TTL_SECS", "")
	if c := LoadEnv(); c.FcdevLoginRefreshTTLSecs != 604800 || c.RefreshTokenTTLSecs != 2592000 {
		t.Errorf("default = %d (global %d), want 604800 independent of the global TTL", c.FcdevLoginRefreshTTLSecs, c.RefreshTokenTTLSecs)
	}
	t.Setenv("FC_FCDEV_LOGIN_REFRESH_TTL_SECS", "86400")
	if c := LoadEnv(); c.FcdevLoginRefreshTTLSecs != 86400 {
		t.Errorf("set = %d, want 86400", c.FcdevLoginRefreshTTLSecs)
	}
	for _, bad := range []string{"0", "-3", "soon"} {
		t.Setenv("FC_FCDEV_LOGIN_REFRESH_TTL_SECS", bad)
		if c := LoadEnv(); c.FcdevLoginRefreshTTLSecs != 604800 {
			t.Errorf("%q = %d, want the 7d default", bad, c.FcdevLoginRefreshTTLSecs)
		}
	}
}

// The deployed router task sets NOTIFICATION_BATCH_INTERVAL and
// FLOWCATALYST_CONFIG_INTERVAL (in seconds); LoadEnv must honour both, with
// the FC_* name winning where set, and leave 0 (router default) when unset.
func TestLoadEnv_RouterIntervalAliases(t *testing.T) {
	t.Run("unset leaves router defaults", func(t *testing.T) {
		for _, k := range []string{
			"FC_NOTIFY_BATCH_INTERVAL_SECONDS", "NOTIFICATION_BATCH_INTERVAL",
			"FC_ROUTER_CONFIG_INTERVAL_SECONDS", "FLOWCATALYST_CONFIG_INTERVAL",
		} {
			t.Setenv(k, "")
		}
		c := LoadEnv()
		if c.RouterNotifyBatchIntervalSec != 0 || c.RouterConfigIntervalSec != 0 {
			t.Errorf("intervals = %d/%d, want 0/0", c.RouterNotifyBatchIntervalSec, c.RouterConfigIntervalSec)
		}
	})
	t.Run("deployed names", func(t *testing.T) {
		t.Setenv("FC_NOTIFY_BATCH_INTERVAL_SECONDS", "")
		t.Setenv("NOTIFICATION_BATCH_INTERVAL", "300")
		t.Setenv("FC_ROUTER_CONFIG_INTERVAL_SECONDS", "")
		t.Setenv("FLOWCATALYST_CONFIG_INTERVAL", "120")
		c := LoadEnv()
		if c.RouterNotifyBatchIntervalSec != 300 || c.RouterConfigIntervalSec != 120 {
			t.Errorf("intervals = %d/%d, want 300/120", c.RouterNotifyBatchIntervalSec, c.RouterConfigIntervalSec)
		}
	})
	t.Run("FC name wins", func(t *testing.T) {
		t.Setenv("FC_NOTIFY_BATCH_INTERVAL_SECONDS", "45")
		t.Setenv("NOTIFICATION_BATCH_INTERVAL", "300")
		t.Setenv("FC_ROUTER_CONFIG_INTERVAL_SECONDS", "60")
		t.Setenv("FLOWCATALYST_CONFIG_INTERVAL", "120")
		c := LoadEnv()
		if c.RouterNotifyBatchIntervalSec != 45 || c.RouterConfigIntervalSec != 60 {
			t.Errorf("intervals = %d/%d, want 45/60", c.RouterNotifyBatchIntervalSec, c.RouterConfigIntervalSec)
		}
	})
}

// The dispatch scheduler's engine sizing is overridable from the environment;
// unset, zero, negative or unparseable values keep the defaults.
func TestSchedulerConfig_EnvOverrides(t *testing.T) {
	keys := []string{"FC_SCHEDULER_BUFFER_CAPACITY", "FC_SCHEDULER_DISPATCHERS", "FC_SCHEDULER_BATCH_SIZE"}
	t.Run("defaults", func(t *testing.T) {
		for _, k := range keys {
			t.Setenv(k, "")
		}
		c := schedulerConfig(LoadEnv())
		if c.BufferCapacity != 1000 || c.Dispatchers != 10 || c.BatchSize != 500 || c.LaneBatch != 100 {
			t.Errorf("config = %d/%d/%d/%d, want 1000/10/500/100", c.BufferCapacity, c.Dispatchers, c.BatchSize, c.LaneBatch)
		}
	})
	t.Run("overrides", func(t *testing.T) {
		t.Setenv("FC_SCHEDULER_BUFFER_CAPACITY", "5000")
		t.Setenv("FC_SCHEDULER_DISPATCHERS", "24")
		t.Setenv("FC_SCHEDULER_BATCH_SIZE", "250")
		c := schedulerConfig(LoadEnv())
		if c.BufferCapacity != 5000 || c.Dispatchers != 24 || c.BatchSize != 250 {
			t.Errorf("config = %d/%d/%d, want 5000/24/250", c.BufferCapacity, c.Dispatchers, c.BatchSize)
		}
	})
	t.Run("bad values keep defaults", func(t *testing.T) {
		t.Setenv("FC_SCHEDULER_BUFFER_CAPACITY", "-1")
		t.Setenv("FC_SCHEDULER_DISPATCHERS", "0")
		t.Setenv("FC_SCHEDULER_BATCH_SIZE", "lots")
		c := schedulerConfig(LoadEnv())
		if c.BufferCapacity != 1000 || c.Dispatchers != 10 || c.BatchSize != 500 {
			t.Errorf("config = %d/%d/%d, want the defaults", c.BufferCapacity, c.Dispatchers, c.BatchSize)
		}
	})
}

func TestSchedulerPool_SizingAndOverride(t *testing.T) {
	scfg := scheduler.DefaultConfig()
	if got := schedulerPoolSize(EnvCfg{}, scfg); got != 12 {
		t.Errorf("default pool size = %d, want dispatchers+2 = 12", got)
	}
	scfg.Dispatchers = 24
	if got := schedulerPoolSize(EnvCfg{}, scfg); got != 26 {
		t.Errorf("pool size = %d, want 26", got)
	}
	if got := schedulerPoolSize(EnvCfg{SchedulerDBMaxConnections: 40}, scfg); got != 40 {
		t.Errorf("override pool size = %d, want 40", got)
	}
	t.Setenv("FC_SCHEDULER_DB_MAX_CONNECTIONS", "17")
	if got := schedulerPoolSize(LoadEnv(), scfg); got != 17 {
		t.Errorf("env override pool size = %d, want 17", got)
	}
	t.Setenv("FC_SCHEDULER_DB_MAX_CONNECTIONS", "-3")
	if got := schedulerPoolSize(LoadEnv(), scfg); got != 26 {
		t.Errorf("bad override pool size = %d, want the default 26", got)
	}
}

// The scheduler's pool copies the shared pool's connection settings and takes its
// own size; a disabled scheduler opens none. (pgxpool connects lazily, so no
// database is needed.)
func TestSchedulerPool_OwnPoolOnlyWhenEnabled(t *testing.T) {
	ctx := context.Background()
	shared, err := pgxpool.New(ctx, "postgres://u:p@127.0.0.1:1/db?pool_max_conns=50&pool_max_conn_lifetime=7m")
	if err != nil {
		t.Fatal(err)
	}
	defer shared.Close()

	before := schedulerPoolsOpened.Load()
	var wg sync.WaitGroup
	if startSchedulerIfEnabled(ctx, &wg, shared, EnvCfg{SchedulerEnabled: false}, dispatch.Settings{}) {
		t.Fatal("a disabled scheduler must not start")
	}
	wg.Wait()
	if schedulerPoolsOpened.Load() != before {
		t.Error("a disabled scheduler opened a pool")
	}

	p, err := newSchedulerPool(ctx, shared, 12)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	if p == shared {
		t.Fatal("the scheduler must get its own pool")
	}
	pc, sc := p.Config(), shared.Config()
	if pc.MaxConns != 12 || sc.MaxConns != 50 {
		t.Errorf("max conns scheduler/shared = %d/%d, want 12/50", pc.MaxConns, sc.MaxConns)
	}
	if pc.ConnConfig.Host != sc.ConnConfig.Host || pc.MaxConnLifetime != sc.MaxConnLifetime {
		t.Error("the scheduler pool must carry the shared pool's connection settings")
	}
	if p2, err := newSchedulerPool(ctx, nil, 12); p2 != nil || err != nil {
		t.Error("no shared pool (no database) means no scheduler pool")
	}
}

func TestLoadRunnerURLsByRuntime(t *testing.T) {
	got := loadRunnerURLsByRuntime([]string{
		"PATH=/bin",
		"FC_FUNCTIONS_RUNNER_URL=http://default",
		"FC_FUNCTIONS_RUNNER_URL_JVM=http://jvm-{pool}:8097",
		"FC_FUNCTIONS_RUNNER_URL_ECHO= http://echo ",
		"FC_FUNCTIONS_RUNNER_URL_X=http://too-short-tag",
		"FC_FUNCTIONS_RUNNER_URL_COMPONENT=",
	})
	want := map[string]string{"jvm": "http://jvm-{pool}:8097", "echo": "http://echo"}
	if len(got) != len(want) || got["jvm"] != want["jvm"] || got["echo"] != want["echo"] {
		t.Fatalf("got %v, want %v", got, want)
	}
	if loadRunnerURLsByRuntime([]string{"PATH=/bin"}) != nil {
		t.Fatal("no overrides must be nil")
	}
}

// FC_FUNCTIONS_KEEP_VERSIONS bounds the untagged versions a function keeps;
// non-positive or unparseable values fall back to the default (20).
func TestLoadEnv_FunctionsKeepVersions(t *testing.T) {
	t.Setenv("FC_FUNCTIONS_KEEP_VERSIONS", "")
	if c := LoadEnv(); c.FunctionsKeepVersions != 20 {
		t.Errorf("default = %d, want 20", c.FunctionsKeepVersions)
	}
	t.Setenv("FC_FUNCTIONS_KEEP_VERSIONS", "7")
	if c := LoadEnv(); c.FunctionsKeepVersions != 7 {
		t.Errorf("set = %d, want 7", c.FunctionsKeepVersions)
	}
	for _, bad := range []string{"0", "-3", "many"} {
		t.Setenv("FC_FUNCTIONS_KEEP_VERSIONS", bad)
		if c := LoadEnv(); c.FunctionsKeepVersions != 20 {
			t.Errorf("%q = %d, want the default 20", bad, c.FunctionsKeepVersions)
		}
	}
}

// The function trace-log settings fall back to 60 / 15 / 30 when unset,
// non-positive or unparseable.
func TestLoadEnv_FunctionsTrace(t *testing.T) {
	for _, k := range []string{"FC_FUNCTIONS_TRACE_MAX_MINUTES", "FC_FUNCTIONS_TRACE_HTTP_MAX_MINUTES", "FC_FUNCTIONS_TRACE_RETENTION_DAYS"} {
		t.Setenv(k, "")
	}
	if c := LoadEnv(); c.FunctionsTrace.MaxMinutes != 60 || c.FunctionsTrace.HTTPMaxMinutes != 15 || c.FunctionsTrace.RetentionDays != 30 {
		t.Errorf("defaults = %+v, want 60/15/30", c.FunctionsTrace)
	}
	t.Setenv("FC_FUNCTIONS_TRACE_MAX_MINUTES", "120")
	t.Setenv("FC_FUNCTIONS_TRACE_HTTP_MAX_MINUTES", "5")
	t.Setenv("FC_FUNCTIONS_TRACE_RETENTION_DAYS", "7")
	if c := LoadEnv(); c.FunctionsTrace.MaxMinutes != 120 || c.FunctionsTrace.HTTPMaxMinutes != 5 || c.FunctionsTrace.RetentionDays != 7 {
		t.Errorf("set = %+v, want 120/5/7", c.FunctionsTrace)
	}
	for _, bad := range []string{"0", "-3", "many"} {
		t.Setenv("FC_FUNCTIONS_TRACE_MAX_MINUTES", bad)
		t.Setenv("FC_FUNCTIONS_TRACE_HTTP_MAX_MINUTES", bad)
		t.Setenv("FC_FUNCTIONS_TRACE_RETENTION_DAYS", bad)
		if c := LoadEnv(); c.FunctionsTrace.MaxMinutes != 60 || c.FunctionsTrace.HTTPMaxMinutes != 15 || c.FunctionsTrace.RetentionDays != 30 {
			t.Errorf("%q = %+v, want the defaults", bad, c.FunctionsTrace)
		}
	}
}

// FC_DISPATCH_JOB_MAX_WINDOW_DAYS bounds the created_at window a dispatch-job
// list-shaped read may cover; non-positive or unparseable values fall back to
// the default (31).
func TestLoadEnv_DispatchJobMaxWindowDays(t *testing.T) {
	t.Setenv("FC_DISPATCH_JOB_MAX_WINDOW_DAYS", "")
	if c := LoadEnv(); c.DispatchJobMaxWindowDays != 31 {
		t.Errorf("default = %d, want 31", c.DispatchJobMaxWindowDays)
	}
	t.Setenv("FC_DISPATCH_JOB_MAX_WINDOW_DAYS", "7")
	if c := LoadEnv(); c.DispatchJobMaxWindowDays != 7 {
		t.Errorf("set = %d, want 7", c.DispatchJobMaxWindowDays)
	}
	for _, bad := range []string{"0", "-3", "many"} {
		t.Setenv("FC_DISPATCH_JOB_MAX_WINDOW_DAYS", bad)
		if c := LoadEnv(); c.DispatchJobMaxWindowDays != 31 {
			t.Errorf("%q = %d, want the default 31", bad, c.DispatchJobMaxWindowDays)
		}
	}
}

// FC_SUBSCRIPTION_REPLAY_MAX_DAYS and FC_SUBSCRIPTION_REPLAY_MAX_EVENTS bound a
// subscription replay; non-positive or unparseable values fall back to the
// defaults (7 days, 1,000,000 events).
func TestLoadEnv_SubscriptionReplayLimits(t *testing.T) {
	t.Setenv("FC_SUBSCRIPTION_REPLAY_MAX_DAYS", "")
	t.Setenv("FC_SUBSCRIPTION_REPLAY_MAX_EVENTS", "")
	if c := LoadEnv(); c.SubscriptionReplayMaxDays != 7 || c.SubscriptionReplayMaxEvents != 1_000_000 {
		t.Errorf("defaults = %d / %d, want 7 / 1000000", c.SubscriptionReplayMaxDays, c.SubscriptionReplayMaxEvents)
	}
	t.Setenv("FC_SUBSCRIPTION_REPLAY_MAX_DAYS", "3")
	t.Setenv("FC_SUBSCRIPTION_REPLAY_MAX_EVENTS", "250000")
	if c := LoadEnv(); c.SubscriptionReplayMaxDays != 3 || c.SubscriptionReplayMaxEvents != 250000 {
		t.Errorf("set = %d / %d, want 3 / 250000", c.SubscriptionReplayMaxDays, c.SubscriptionReplayMaxEvents)
	}
	for _, bad := range []string{"0", "-3", "many"} {
		t.Setenv("FC_SUBSCRIPTION_REPLAY_MAX_DAYS", bad)
		t.Setenv("FC_SUBSCRIPTION_REPLAY_MAX_EVENTS", bad)
		if c := LoadEnv(); c.SubscriptionReplayMaxDays != 7 || c.SubscriptionReplayMaxEvents != 1_000_000 {
			t.Errorf("%q = %d / %d, want the defaults", bad, c.SubscriptionReplayMaxDays, c.SubscriptionReplayMaxEvents)
		}
	}
}

func TestCheckTestHeadersAllowed(t *testing.T) {
	off := EnvCfg{}
	on := EnvCfg{AuthAllowTestHeaders: true}
	for _, env := range []string{"", "production", "staging", "prod"} {
		if err := off.CheckTestHeadersAllowed(env); err != nil {
			t.Errorf("flag off must always pass (APP_ENV=%q): %v", env, err)
		}
		if err := on.CheckTestHeadersAllowed(env); err == nil {
			t.Errorf("flag on must be refused for APP_ENV=%q", env)
		}
	}
	for _, env := range []string{"local", "test", " Local ", "TEST"} {
		if err := on.CheckTestHeadersAllowed(env); err != nil {
			t.Errorf("flag on must pass for APP_ENV=%q: %v", env, err)
		}
	}
}

// Ingestion is off unless FC_INGESTION_ENABLED turns it on.
func TestLoadEnv_IngestionEnabled(t *testing.T) {
	t.Setenv("FC_INGESTION_ENABLED", "")
	if c := LoadEnv(); c.IngestionEnabled {
		t.Error("ingestion must be off by default")
	}
	t.Setenv("FC_INGESTION_ENABLED", "true")
	if c := LoadEnv(); !c.IngestionEnabled {
		t.Error("FC_INGESTION_ENABLED=true must turn it on")
	}
}

// A lease below two minutes is a startup configuration error; unset and
// unparseable are the default, and two minutes is allowed.
func TestCheckIngestionLease(t *testing.T) {
	for _, tc := range []struct {
		env     string
		refused bool
	}{{"", false}, {"abc", false}, {"0", false}, {"120", false}, {"180", false}, {"119", true}, {"60", true}} {
		t.Setenv("FC_INGESTION_LEASE_SECONDS", tc.env)
		err := LoadEnv().CheckIngestionLease()
		if (err != nil) != tc.refused {
			t.Errorf("FC_INGESTION_LEASE_SECONDS=%q: err = %v, want refused %v", tc.env, err, tc.refused)
		}
	}
	if err := (EnvCfg{}).CheckIngestionLease(); err != nil {
		t.Errorf("a config built without a lease uses the default: %v", err)
	}
}

// The password-reset approval queue is opt-in (owner ruling 2026-11-09), and
// so is refusing sign-ins through a legacy broad issuer pattern.
func TestLoadEnv_IdentityOptIns(t *testing.T) {
	t.Setenv("FC_PASSWORD_RESET_REQUIRE_STRONG_FACTOR", "")
	t.Setenv("FC_OIDC_ISSUER_PATTERN_REQUIRE_PINNED", "")
	c := LoadEnv()
	if c.PasswordResetRequireStrongFactor || c.OIDCIssuerPatternRequirePinned {
		t.Errorf("defaults: reset rule %v, require pinned %v; want both off", c.PasswordResetRequireStrongFactor, c.OIDCIssuerPatternRequirePinned)
	}
	t.Setenv("FC_PASSWORD_RESET_REQUIRE_STRONG_FACTOR", "true")
	t.Setenv("FC_OIDC_ISSUER_PATTERN_REQUIRE_PINNED", "true")
	c = LoadEnv()
	if !c.PasswordResetRequireStrongFactor || !c.OIDCIssuerPatternRequirePinned {
		t.Error("set to true: both must be on")
	}
}

func TestTrustedProxyHopsConfig(t *testing.T) {
	for _, tc := range []struct {
		env     string
		want    int
		refused bool
	}{{"", 1, false}, {"0", 0, false}, {"1", 1, false}, {"2", 2, false}, {"-1", 0, true}, {"abc", 0, true}, {"1.5", 0, true}} {
		t.Setenv("FC_HTTP_TRUSTED_PROXY_HOPS", tc.env)
		c := LoadEnv()
		err := c.CheckTrustedProxyHops()
		if tc.refused {
			if err == nil || !strings.Contains(err.Error(), "FC_HTTP_TRUSTED_PROXY_HOPS") || !strings.Contains(err.Error(), tc.env) {
				t.Errorf("FC_HTTP_TRUSTED_PROXY_HOPS=%q: err = %v, want a refusal naming the variable and the value", tc.env, err)
			}
			continue
		}
		if err != nil || c.HTTPTrustedProxyHops != tc.want {
			t.Errorf("FC_HTTP_TRUSTED_PROXY_HOPS=%q: hops %d err %v, want %d", tc.env, c.HTTPTrustedProxyHops, err, tc.want)
		}
	}
	if err := (EnvCfg{}).CheckTrustedProxyHops(); err != nil {
		t.Errorf("a config built by hand is valid: %v", err)
	}
}
