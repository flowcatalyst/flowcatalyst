package server

import (
	"cmp"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/flowcatalyst/flowcatalyst-go/internal/functions/runtimes"
	"github.com/flowcatalyst/flowcatalyst-go/internal/mcp"
	"github.com/flowcatalyst/flowcatalyst-go/internal/netguard"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/appupdate"
	platformauth "github.com/flowcatalyst/flowcatalyst-go/internal/platform/auth"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/credentialpublish"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/dispatchjob"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/function"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/imageproc"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/ingestion"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/mail"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/clientaddr"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/payloadstore"
	subscriptionops "github.com/flowcatalyst/flowcatalyst-go/internal/platform/subscription/operations"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/usage"
)

// EnvCfg captures every env-driven knob fc-server reads: the
// FC_*_ENABLED + DB resolution surface, plus the
// aliased TS variable names for compatibility with existing ECS task
// definitions.
type EnvCfg struct {
	APIPort     int
	MetricsPort int
	// APIBind is where the API and metrics listeners bind (FC_API_BIND).
	// Empty: all interfaces (fc-server's behaviour). "loopback": 127.0.0.1 and
	// [::1]. Anything else: a host or IP to listen on.
	APIBind string

	DatabaseURL string
	JWTIssuer   string
	// SyntheticEmailDomain overrides the locked email domain used by the Users
	// UI when creating synthetic test users (FC_SYNTHETIC_EMAIL_DOMAIN, e.g.
	// "smoke.acme.example"). When unset, derived as "smoke.<anchor-domain>".
	SyntheticEmailDomain string

	// Subsystem toggles.
	PlatformEnabled     bool
	RouterEnabled       bool
	SchedulerEnabled    bool // dispatch-job scheduler (internal/platform/scheduler)
	ScheduledJobEnabled bool // scheduled-job cron + dispatch engine
	StreamEnabled       bool
	OutboxEnabled       bool
	MCPEnabled          bool
	// PushEnabled runs the push gateway (docs/push-gateway-spec.md): the framework's push module
	// serving /api/push/* from this process. Its settings are FC_PUSH_* (see PushEnvironment).
	PushEnabled bool

	// Router HTTP mount prefix on the unified API listener. Default
	// /router. fc-router (when it exists) ignores this and mounts at root.
	RouterHTTPPrefix string

	// DispatchProcessingEndpoint is the callback URL the scheduler stamps
	// into each dispatch message's mediation_target. The router POSTs
	// {messageId} here and THIS platform endpoint performs the actual
	// webhook delivery + status transitions (POST /api/dispatch/process).
	// Empty → derived from the local API listener at load time. On ECS the
	// router is a separate task, so the deployment must point this at the
	// platform (DISPATCH_SCHEDULER_PROCESSING_ENDPOINT in the task defs).
	DispatchProcessingEndpoint string

	// Dispatch scheduler engine sizing (FC_SCHEDULER_BUFFER_CAPACITY,
	// FC_SCHEDULER_DISPATCHERS, FC_SCHEDULER_BATCH_SIZE). 0 = the scheduler
	// default (1000 / 10 / 500); a non-positive or unparseable value also means
	// the default.
	SchedulerBufferCapacity int
	SchedulerDispatchers    int
	SchedulerBatchSize      int
	// SchedulerDBMaxConnections sizes the scheduler's own connection pool
	// (FC_SCHEDULER_DB_MAX_CONNECTIONS). 0 = dispatchers + 2.
	SchedulerDBMaxConnections int

	// Token and session lifetimes, in seconds. Always positive: an unset,
	// unparseable, or non-positive value falls back to the default.
	//   SessionTTLSecs      — session cookie + session JWT (OIDC_SESSION_TTL, default 24h)
	//   AccessTokenTTLSecs  — access tokens (FC_JWT_ACCESS_TOKEN_TTL_SECS / OIDC_ACCESS_TOKEN_TTL, default 1h)
	//   RefreshTokenTTLSecs — refresh-token family absolute cap (OIDC_REFRESH_TOKEN_TTL, default 7d)
	SessionTTLSecs      int
	AccessTokenTTLSecs  int
	RefreshTokenTTLSecs int
	// FcdevLoginRefreshTTLSecs is the absolute lifetime of an `fcdev login`
	// session (FC_FCDEV_LOGIN_REFRESH_TTL_SECS, default 7d); independent of
	// RefreshTokenTTLSecs.
	FcdevLoginRefreshTTLSecs int
	// AuthCacheTTLSecs is the in-process TTL (in seconds) of the authcache
	// (principal authority, role permissions, opaque access token handles),
	// invalidated immediately across replicas via PG LISTEN/NOTIFY
	// (FC_AUTH_CACHE_TTL_SECS, default 30; 0 disables caching).
	AuthCacheTTLSecs int

	// Dispatch queue naming + addressing. The platform composes one queue per
	// (tenant, priority) and advertises them in the router-config document it
	// serves; these say what type those queues are and how to address them.
	//   DispatchQueueType   — FC_DISPATCH_QUEUE_TYPE (alias DISPATCH_QUEUE_TYPE):
	//                         "SQS" deployed, anything else (incl. unset) names
	//                         Postgres-backed queues, as fcdev runs.
	//   DispatchQueueURL    — FC_DISPATCH_QUEUE_URL (alias DISPATCH_QUEUE_URL):
	//                         read ONLY to derive the AWS account and region;
	//                         the single queue it names is itself unused.
	//   DispatchQueueRegion — FC_DISPATCH_QUEUE_REGION (alias
	//                         DISPATCH_QUEUE_REGION): overrides the region
	//                         parsed from the URL.
	//   DispatchQueuePrefix — FC_DISPATCH_QUEUE_PREFIX (new name, no alias):
	//                         the "FC-{env}" prefix every composed queue name
	//                         starts with. Required when the type is SQS — a
	//                         blank prefix there is a startup error, never a
	//                         queue literally named "FC-{env}-...".
	DispatchQueueType   string
	DispatchQueueURL    string
	DispatchQueueRegion string
	DispatchQueuePrefix string

	// MCPPort is the listener for the MCP subsystem. Default 8090.
	MCPPort int

	// MCPBind is the bind host for the MCP listener. Default 127.0.0.1
	// (localhost-only): the MCP server is an agent-facing surface, not a
	// public API. Set FC_MCP_BIND=0.0.0.0 to expose it (e.g. in a container);
	// that requires FC_MCP_AUTH_TOKEN, or the server refuses to start.
	MCPBind string

	// Stream processor — per-projection sub-toggles (default true when
	// StreamEnabled is on, so the top-level flag is enough on its own).
	StreamEventsEnabled       bool
	StreamDispatchJobsEnabled bool
	StreamFanOutEnabled       bool
	StreamPartitionsEnabled   bool
	StreamBatchSize           int
	// Fan-out subscription cache TTL in seconds
	// (FC_STREAM_FAN_OUT_SUBS_REFRESH_SECS; 0 = use the 5s default).
	StreamFanOutSubsRefreshSecs int
	// Partition manager tuning (months forward, retention, tick cadence).
	// 0 = use the package default (3 / 90 / 24h).
	StreamPartitionMonthsForward int
	StreamPartitionRetentionDays int
	// ClientOffboardingMinNoticeDays is the minimum notice of a client's
	// offboarding (FC_CLIENT_OFFBOARDING_MIN_NOTICE_DAYS; 0 = the default 30,
	// docs/client-lifecycle-spec.md decision D5).
	ClientOffboardingMinNoticeDays int
	// StreamPartitionScheduledJobRetentionDays is the shorter retention for
	// the scheduled-job history tables (0 → the manager's 30-day default).
	StreamPartitionScheduledJobRetentionDays int
	StreamPartitionTickHours                 int

	// Usage is the metering configuration (docs/metering-spec.md section 10):
	// FC_USAGE_RETENTION_DAYS (ledger and counter partitions, default 400),
	// FC_USAGE_STATEMENT_GRACE_DAYS (default 3) and FC_USAGE_CLOSE_INTERVAL
	// (default 10m). Unset or unreadable values take the defaults.
	Usage usage.Config

	// Mail is the platform's mail configuration (docs/mail-spec.md, FC_MAIL_*; the providers are
	// read by provider.FromEnv where they are used).
	Mail mail.Config

	// Outbox processor (FC_OUTBOX_BACKEND: postgres, the default, on the
	// platform's own pool; mysql/mariadb, mongo or sqlite on the database
	// their URL names). `fcdev outbox` is the standalone poller.
	OutboxPlatformURL       string
	OutboxPlatformAuthToken string
	OutboxBatchSize         int
	OutboxMaxInFlight       int
	OutboxPollIntervalMS    int
	// OutboxMaxRequestBytes is the largest request the outbox processor sends
	// (FC_OUTBOX_MAX_REQUEST_BYTES; <= 0: outbox.DefaultMaxRequestBytes, 8 MiB).
	OutboxMaxRequestBytes int
	// OB7 max concurrent message groups (0 = use default 10). OB4 block-on-error
	// (default true): stop a group on a failing item, releasing the rest to
	// re-run in order behind it.
	OutboxMaxConcurrentGroups int
	OutboxBlockOnError        bool
	// OutboxAdminPort serves the operational state-machine admin API
	// (pause/resume/unblock/skip message groups) on 127.0.0.1:<port>. 0 = off.
	OutboxAdminPort int
	// Backend selection: "postgres" (default, shared pool), "mongo", or "sqlite".
	OutboxBackend    string
	OutboxMongoURI   string
	OutboxMongoDB    string
	OutboxSQLitePath string
	// OutboxMySQLURL is the MySQL / MariaDB database of FC_OUTBOX_BACKEND=mysql
	// (FC_OUTBOX_MYSQL_URL, or FC_OUTBOX_DB_URL): a mysql:// URL or a Go DSN.
	OutboxMySQLURL string

	// Router — used when FC_ROUTER_ENABLED=true. Mirrors the env vars
	// the standalone cmd/fc-router binary reads.
	RouterConfigURL        string
	RouterDevMode          bool
	RouterNotifyWebhookURL string
	RouterDrainTimeoutSec  int
	// RouterSynthPoolIdleSecs is the idle TTL (router.ServerConfig.SynthPoolIdleAge)
	// after which a synthesised per-client fallback pool with no routed
	// message is stopped and removed. 0 → the router package's 1h default.
	RouterSynthPoolIdleSecs int
	// RouterDeferralMaxDelaySecs / RouterDeferralBudget are the backpressure
	// deferral knobs (router.ServerConfig.DeferralMaxDelay / DeferralBudget):
	// the longest a full pool asks the broker to hold a message it handed
	// back, and how many such messages one queue may have out before its
	// consumer stops polling into full pools. 0 → the router package's
	// defaults (1h, 15000).
	RouterDeferralMaxDelaySecs int
	RouterDeferralBudget       int
	// RouterStrictRouting is FC_ROUTER_STRICT_ROUTING (R-13/R-16): a message
	// with an empty pool_code, an empty/absent dispatch_mode, or an ordered
	// mode with no message_group_id is malformed — ACKed instead of falling
	// back to DEFAULT-POOL / DefaultDispatchMode / the shared "" group.
	RouterStrictRouting bool
	// RouterHTTP2ReadIdleSecs / RouterHTTP2PingTimeoutSecs tune the delivery
	// client's HTTP/2 connection health check
	// (router.ServerConfig.HTTP2ReadIdleTimeout / HTTP2PingTimeout): ping a
	// connection after this much read silence, close it if the ping goes
	// unanswered. 0 → the router package's defaults (30s / 15s).
	RouterHTTP2ReadIdleSecs    int
	RouterHTTP2PingTimeoutSecs int

	// RouterNotifyMinSeverity is FC_NOTIFY_MIN_SEVERITY (X-04): the floor
	// below which the notifier drops a warning instead of webhooking it —
	// one of INFO/WARNING/ERROR/CRITICAL. Empty (the default) leaves the
	// router package's own WARNING floor in place; router.NewServer guards
	// against an invalid value the same way, so a typo here can only ever
	// leave the default floor standing, never open it wider by accident.
	RouterNotifyMinSeverity string

	// RouterNotifyBatchIntervalSec is FC_NOTIFY_BATCH_INTERVAL_SECONDS (alias
	// NOTIFICATION_BATCH_INTERVAL, the name the deployed task sets): how long
	// the router's warning notifier holds non-critical warnings before
	// flushing a batch to the webhook. 0 → the router package's default.
	RouterNotifyBatchIntervalSec int
	// RouterConfigIntervalSec is FC_ROUTER_CONFIG_INTERVAL_SECONDS (alias
	// FLOWCATALYST_CONFIG_INTERVAL): how often the router re-fetches
	// FLOWCATALYST_CONFIG_URL. 0 → the router package's 300s default.
	RouterConfigIntervalSec int

	// RouterClientID / RouterClientSecret are the OAuth client_credentials the
	// router authenticates to ITS OWN platform with, to fetch the
	// router-config document. Set together or not at all, and only alongside
	// RouterPlatformURL — which names the platform the credential belongs to,
	// so "which of several config URLs gets the token" is never positional.
	// Unset means every config URL is fetched unauthenticated, exactly as
	// before; a platform-served URL then answers 401 on every attempt.
	RouterClientID     string
	RouterClientSecret string

	// RouterPlatformURL is the platform base URL the router reports settled
	// BLOCK_ON_ERROR groups to (A-01, POST /api/dispatch/settled). Empty
	// disables the hook entirely, which is the correct default for a
	// standalone router with no platform behind it — the reaper on the
	// platform side is the backstop either way. Shares the FLOWCATALYST_URL /
	// FC_API_BASE_URL names the outbox and MCP subsystems already use for the
	// same destination.
	RouterPlatformURL string

	// ALB self-registration (router). When ALBEnabled, the router registers
	// this instance's IP with the target group on leader-gain (or non-standby
	// start) and deregisters on leader-loss / shutdown. Configured via FC_ALB_*.
	ALBEnabled        bool
	ALBTargetGroupARN string
	ALBInstanceIP     string // FC_ALB_TARGET_ID / FC_ALB_INSTANCE_IP — the target id (IP) for RegisterTargets
	ALBPort           int
	ALBRegion         string
	ALBDeregDelaySec  int

	// Standby / HA.
	StandbyEnabled  bool
	StandbyRedisURL string
	StandbyLockKey  string

	// JWT signing.
	JWTSigningKeyPath string
	// JWTPreviousPublicKey is the validation-only previous public key for
	// zero-downtime key rotation (FLOWCATALYST_JWT_PREVIOUS_PUBLIC_KEY),
	// PEM-normalized; empty when unset or not a real PEM — it's optional,
	// so a missing or unparseable value must NOT stop the platform booting.
	JWTPreviousPublicKey string
	// JWTMLDSAKeyPath (FC_JWT_MLDSA_KEY_PATH) is the optional ML-DSA-65
	// ID-token signing key file (PKCS#8 seed PEM); see LoadMLDSAKey for the
	// inline env alternatives. Unset everywhere = no post-quantum ID tokens.
	JWTMLDSAKeyPath string
	// JWTMLDSAPreviousPublicKey (FLOWCATALYST_JWT_MLDSA_PREVIOUS_PUBLIC_KEY)
	// is the retired ML-DSA public key published during a rotation.
	JWTMLDSAPreviousPublicKey string
	// JWTMLDSAEnabled (FC_JWT_MLDSA_ENABLED, default false) turns ML-DSA-65
	// on for this deployment. Off, no ML-DSA-65 key is generated, loaded,
	// published or advertised, a configured ML-DSA key is ignored, and an
	// OAuth client cannot be set to ML-DSA-65; rows already in
	// jwt_signing_keys are left as they are. On, the keyring keeps an
	// ML-DSA-65 key (or the configured one is loaded).
	JWTMLDSAEnabled bool
	// JWTAccessTokenAlg (FC_JWT_ACCESS_TOKEN_ALG) is the platform default
	// algorithm for access tokens: RS256 (default), EdDSA or ML-DSA-65. An
	// OAuth client's access_token_signed_response_alg overrides it. Platform
	// verifiers accept all three; switch only once every SDK that verifies
	// your access tokens supports the algorithm. Any other value stops startup.
	JWTAccessTokenAlg string

	// File export signing (fc-file-sig/v1, strictly opt-in). When
	// ExportSigningKeyPath and ExportSigningKeyPEM are both empty, platform
	// export signing is disabled and /.well-known/file-signing-keys.json is not
	// mounted. Adding an ML-DSA-65 key enables post-quantum hybrid signatures.
	ExportSigningKeyPath          string
	ExportSigningKeyPEM           string
	ExportSigningKeyID            string
	ExportSigningMLDSAKeyPath     string
	ExportSigningMLDSAKeyPEM      string
	ExportSigningMLDSAKeyID       string
	ExportSigningPreviousJWKSPath string
	ExportSigningPreviousJWKS     string

	// MCP — the read-only MCP server proxies into the platform. URL is
	// where it dials the platform itself; for fcdev it's the local
	// listener (http://localhost:<APIPort>).
	MCPPlatformURL string
	// MCPAuthToken (FC_MCP_AUTH_TOKEN): bearer token every request to the MCP
	// HTTP endpoint must carry. Required when MCPBind is not loopback.
	MCPAuthToken    string
	MCPClientID     string
	MCPClientSecret string

	// AuthAllowTestHeaders enables the X-FC-Test-Principal dev fallback
	// in the platform Authenticator middleware. Defaults to false in
	// production. fcdev flips it on for the local embedded-PG flow.
	AuthAllowTestHeaders bool

	// AuthStepUpMaxAgeSecs (FC_AUTH_STEPUP_MAX_AGE_SECS, default 900): how
	// recent a browser session's sign-in must be to add or remove a sign-in
	// method (passkey, 2FA factor, recovery codes). Older sessions get 403
	// REAUTH_REQUIRED. 0 disables the check.
	AuthStepUpMaxAgeSecs int

	// DeveloperCredentialSSOMaxAgeDays (FC_DEVELOPER_CREDENTIAL_SSO_MAX_AGE_DAYS,
	// default 0 = off): a developer client_credentials request for an SSO-managed
	// user whose last interactive sign-in is older than this many days (or who has
	// never signed in) is refused as for an inactive principal. While 0, such a
	// request is allowed and logged once per principal per process when the last
	// sign-in is over 30 days old.
	DeveloperCredentialSSOMaxAgeDays int

	// OAuthRevokeEnforceClient (FC_OAUTH_REVOKE_ENFORCE_CLIENT, default true):
	// /oauth/revoke only revokes tokens issued to the authenticated client.
	OAuthRevokeEnforceClient bool
	// OAuthIntrospectClientAuthOnly (FC_OAUTH_INTROSPECT_CLIENT_AUTH_ONLY,
	// default false): /oauth/introspect refuses Bearer authentication.
	OAuthIntrospectClientAuthOnly bool

	// OAuthClientMetadataDocuments (FC_OAUTH_CLIENT_METADATA_DOCUMENTS, default
	// off): a client_id that is an https URL names a Client ID Metadata
	// Document (docs/mcp-auth-spec.md section 4). Off, such a client is unknown.
	OAuthClientMetadataDocuments bool
	// OAuthClientMetadataHosts (FC_OAUTH_CLIENT_METADATA_HOSTS, comma-separated
	// host patterns; empty = any public host): the hosts a document may come from.
	OAuthClientMetadataHosts []string
	// OAuthClientMetadataAllowLoopback (FC_OAUTH_CLIENT_METADATA_ALLOW_LOOPBACK,
	// default off, development only): a document may be fetched over http from
	// a loopback host.
	OAuthClientMetadataAllowLoopback bool

	// OIDCRejectUnverifiedEmail (FC_OIDC_REJECT_UNVERIFIED_EMAIL, default
	// false): refuse an SSO login when the IdP sends email_verified=false.
	OIDCRejectUnverifiedEmail bool
	// OIDCIssuerPatternStrict (FC_OIDC_ISSUER_PATTERN_STRICT, default false):
	// multi-tenant issuer patterns must match the whole issuer.
	OIDCIssuerPatternStrict bool
	// OIDCIssuerPatternRequirePinned (FC_OIDC_ISSUER_PATTERN_REQUIRE_PINNED,
	// default false): a multi-tenant IdP whose issuer pattern does not pin the
	// issuer (anchored ^…$, exact issuers only — see
	// identityprovider.CheckIssuerPattern) refuses every sign-in. Off, such a
	// legacy pattern still works and is warned about (log + console); new
	// broad patterns are refused at save either way.
	OIDCIssuerPatternRequirePinned bool
	// OIDCRoleSyncRequireAllowlist (FC_OIDC_ROLE_SYNC_REQUIRE_ALLOWLIST,
	// default false): a sign-in through an identity provider that serves a
	// client or partner domain, syncs roles and has no allow-list grants no
	// roles. Off, such a provider (saved before the rule) keeps granting any
	// mapped role and is warned about; new ones are refused at save either way.
	OIDCRoleSyncRequireAllowlist bool

	// PasswordResetRequireStrongFactor (FC_PASSWORD_RESET_REQUIRE_STRONG_FACTOR,
	// default false — owner ruling 2026-11-09): true sends a self-service
	// password reset for a user with no authenticator app and no passkey to
	// the client-admin approval queue instead of emailing a link. Off, such a
	// user gets the emailed link. A user WITH one confirms the link with it
	// either way.
	PasswordResetRequireStrongFactor bool

	// HTTPTrustedProxyHops (FC_HTTP_TRUSTED_PROXY_HOPS, default 1) is the
	// number of proxies we run in front of the server: 0 = none (the
	// connection's peer, X-Forwarded-For ignored), N = take the Nth
	// X-Forwarded-For entry from the right. See package clientaddr.
	HTTPTrustedProxyHops int

	// httpTrustedProxyHopsErr is set by LoadEnv when the variable is not a
	// non-negative integer; CheckTrustedProxyHops reports it at startup.
	httpTrustedProxyHopsErr error

	// SessionCookieSameSite is the SameSite mode of the fc_session cookie
	// (FC_SESSION_COOKIE_SAME_SITE: lax (default) | strict | none).
	SessionCookieSameSite string

	// DebugEndpointsEnabled mounts the debug surface (net/http/pprof, expvar,
	// the router dump) under <RouterHTTPPrefix>/debug, or /debug when the
	// router is off (FC_DEBUG_ENDPOINTS_ENABLED). Off by default; fcdev
	// turns it on. Always authenticated: router Basic auth when configured,
	// otherwise an anchor principal's platform bearer or session; with
	// neither available it is not mounted at all.
	DebugEndpointsEnabled bool

	// FunctionsArtifactStore is the function-runner artifact store URL
	// (FC_FUNCTIONS_ARTIFACT_STORE): "file:///abs/path", "s3://bucket/prefix",
	// or empty for the file-store default under a sensible data directory —
	// see internal/platform/function/artifact.FromURL and
	// defaultFunctionArtifactDir in wire_services.go. docs/function-runner-plan.md §8.4.
	FunctionsArtifactStore string

	// App updates (docs/app-updates-design.md): AppUpdatesStore is the update
	// file store URL (FC_APP_UPDATES_STORE: file:///abs/path, s3://bucket/prefix,
	// empty for the file store at defaultAppUpdatesDir); AppUpdatesSigningKeys
	// the keyring (FC_APP_UPDATES_SIGNING_KEYS: keyid=file:/path|env:NAME|
	// aws-sm://...|aws-ps://..., comma-separated) and AppUpdatesDefaultKeyID
	// its default (FC_APP_UPDATES_DEFAULT_KEY_ID); AppUpdatesAssetBaseURL makes
	// asset URLs absolute (FC_APP_UPDATES_ASSET_BASE_URL; empty: relative to the
	// manifest URL); AppUpdatesMaxFileBytes caps one file
	// (FC_APP_UPDATES_MAX_FILE_BYTES, default 64 MiB). AppUpdatesMaxBinaryBytes
	// caps one app binary (FC_APP_UPDATES_MAX_BINARY_BYTES, default 512 MiB)
	// and AppUpdatesInstallBaseURL is the address install links are given
	// under (FC_APP_UPDATES_INSTALL_BASE_URL; empty: the platform's external
	// base URL, AppUpdatesInstallBase).
	AppUpdatesStore          string
	AppUpdatesSigningKeys    string
	AppUpdatesDefaultKeyID   string
	AppUpdatesAssetBaseURL   string
	AppUpdatesMaxFileBytes   int64
	AppUpdatesMaxBinaryBytes int64
	AppUpdatesInstallBaseURL string

	// Payload is the payload storage configuration
	// (docs/payload-offload-design.md, section 4): FC_PAYLOAD_STORE,
	// FC_PAYLOAD_OFFLOAD_MIN_BYTES, FC_PAYLOAD_INLINE_MAX_BYTES,
	// FC_PAYLOAD_MAX_BYTES, FC_PAYLOAD_CODEC, FC_PAYLOAD_CACHE_BYTES,
	// FC_PAYLOAD_TABLE_WRITES (the writers' switch, section 10) and
	// FC_INGEST_BATCH_MAX_BYTES (the batch routes' request cap, section 8),
	// with the defaults of payloadstore.DefaultConfig for those unset (zero
	// IngestBatchMaxBytes is its default, 16 MiB). A config built
	// by hand (zero) is valid: no store, nothing offloaded, the legacy shape
	// written. payloadErr is set by LoadEnv when a value is not a number, a
	// codec or a boolean; buildServices refuses to start on it, and on a
	// value payloadstore.Config.Validate refuses.
	Payload    payloadstore.Config
	payloadErr error

	// CredentialPublish is the credential publishing setting
	// (FC_CREDENTIAL_PUBLISH*, docs/credential-publishing.md); zero when
	// publishing is not configured. credentialPublishErr is set by LoadEnv
	// when it is configured wrongly, and CheckCredentialPublish refuses to
	// start on it.
	CredentialPublish    credentialpublish.Config
	credentialPublishErr error

	// FieldPhotos is the platform-wide switch for field-worker photos
	// (FC_FIELD_PHOTOS, default on; docs/field-worker-photo-spec.md section 11);
	// FieldPhotoMaxBytes, FieldPhotoMaxPixels and FieldPhotoConcurrency are
	// the upload limits (FC_FIELD_PHOTO_MAX_BYTES 10 MiB,
	// FC_FIELD_PHOTO_MAX_PIXELS 25 million, FC_FIELD_PHOTO_CONCURRENCY 2).
	FieldPhotos           bool
	FieldPhotoMaxBytes    int64
	FieldPhotoMaxPixels   int64
	FieldPhotoConcurrency int

	// FunctionsKeepVersions is how many UNTAGGED versions (not pointed at by
	// any alias) a function keeps; older ones are deleted, with their
	// artifacts, after each publish (FC_FUNCTIONS_KEEP_VERSIONS; non-positive
	// or unparseable = function.DefaultKeepVersions, 20).
	FunctionsKeepVersions int

	// FunctionsTrace holds the function trace-log settings
	// (FC_FUNCTIONS_TRACE_MAX_MINUTES, FC_FUNCTIONS_TRACE_HTTP_MAX_MINUTES,
	// FC_FUNCTIONS_TRACE_RETENTION_DAYS, FC_FUNCTIONS_TRACE_INDEFINITE_MAX_DAYS,
	// FC_FUNCTIONS_TRACE_PRUNE_MAX_ROWS, FC_FUNCTIONS_TRACE_PRUNE_INTERVAL_MINUTES;
	// non-positive or unparseable = the function.DefaultTrace* defaults,
	// 60 / 15 / 30 / 7 / 5,000,000 / 60).
	FunctionsTrace function.TraceLimits

	// DispatchJobMaxWindowDays is the widest created_at window a dispatch-job
	// list-shaped read (list, list-raw, filter-options, the requeue-by-filter
	// preview and run) may cover (FC_DISPATCH_JOB_MAX_WINDOW_DAYS; non-positive
	// or unparseable = dispatchjob.DefaultMaxWindowDays, 31). A read that names
	// no time bound is held to the last 24 hours.
	DispatchJobMaxWindowDays int

	// SubscriptionReplayMaxDays is how far back a subscription replay may start
	// (FC_SUBSCRIPTION_REPLAY_MAX_DAYS; non-positive or unparseable =
	// subscriptionops.DefaultReplayMaxDays, 7). SubscriptionReplayMaxEvents is
	// the most candidate events one replay may cover
	// (FC_SUBSCRIPTION_REPLAY_MAX_EVENTS; default 1,000,000): a replay holds its
	// subscription's deliveries until it finishes, and a held backlog that large
	// slows every scheduler poll.
	SubscriptionReplayMaxDays   int
	SubscriptionReplayMaxEvents int

	// IngestionEnabled mounts the ingestion routes (FC_INGESTION_ENABLED,
	// default false; fcdev default true) and tells the SPA, through
	// GET /api/config/platform, to show the ingestion pages. Off: the routes
	// answer 404. The permissions, roles and tables exist either way.
	IngestionEnabled bool

	// IngestionLease is how long a polled ingestion's lease lasts without
	// being renewed by its runtime's poll (FC_INGESTION_LEASE_SECONDS;
	// non-positive or unparseable = ingestion.DefaultLease, 3 minutes). Below
	// ingestion.MinLease (120 seconds) the server refuses to start
	// (CheckIngestionLease).
	IngestionLease time.Duration

	// FunctionsRunnerURL is the function runner's base URL
	// (FC_FUNCTIONS_RUNNER_URL), templated with "{pool}" so one platform can
	// address several runner deployments (one per pool in production; fc-dev
	// runs a single in-process runner). Promote wiring (WP8,
	// docs/function-runner-plan.md §8.5) substitutes "{pool}" and appends
	// "/fn/<address><path>" to build a subscription/scheduled-job delivery
	// target. Defaults to the fc-dev/single-runner loopback address.
	FunctionsRunnerURL string
	// FunctionsRunnerURLByRuntime holds the per-runtime overrides
	// FC_FUNCTIONS_RUNNER_URL_<RT> (RT = the runtime tag upper-cased, e.g.
	// FC_FUNCTIONS_RUNNER_URL_JVM), keyed by lower-case tag, same "{pool}"
	// templating. A runtime without one is addressed at FunctionsRunnerURL.
	FunctionsRunnerURLByRuntime map[string]string
}

// runnerURLByRuntimePrefix prefixes the per-runtime runner URL variables.
const runnerURLByRuntimePrefix = "FC_FUNCTIONS_RUNNER_URL_"

// loadRunnerURLsByRuntime reads every FC_FUNCTIONS_RUNNER_URL_<RT> from the
// environment. A suffix that is not a valid runtime tag, or an empty value, is
// logged and ignored rather than silently routing nowhere.
func loadRunnerURLsByRuntime(environ []string) map[string]string {
	var out map[string]string
	for _, kv := range environ {
		name, val, ok := strings.Cut(kv, "=")
		if !ok || !strings.HasPrefix(name, runnerURLByRuntimePrefix) {
			continue
		}
		tag := strings.ToLower(strings.TrimPrefix(name, runnerURLByRuntimePrefix))
		val = strings.TrimSpace(val)
		if !runtimes.ValidTag(tag) || val == "" {
			slog.Warn("ignoring runner URL override: needs a valid runtime tag suffix and a non-empty value", "env", name)
			continue
		}
		if out == nil {
			out = map[string]string{}
		}
		out[tag] = val
	}
	return out
}

func LoadEnv() EnvCfg {
	c := EnvCfg{
		APIPort:     envIntAlias("FC_API_PORT", "PORT", 8080),
		MetricsPort: envInt("FC_METRICS_PORT", 9090),
		APIBind:     strings.TrimSpace(os.Getenv("FC_API_BIND")),

		DatabaseURL:          ResolveDatabaseURL(),
		JWTIssuer:            envFirst("FC_JWT_ISSUER", "FC_EXTERNAL_BASE_URL", "EXTERNAL_BASE_URL", "http://localhost:8080"),
		SyntheticEmailDomain: strings.TrimSpace(os.Getenv("FC_SYNTHETIC_EMAIL_DOMAIN")),

		PlatformEnabled:     envBoolAlias("FC_PLATFORM_ENABLED", "PLATFORM_ENABLED", true),
		RouterEnabled:       envBoolAlias("FC_ROUTER_ENABLED", "MESSAGE_ROUTER_ENABLED", false),
		SchedulerEnabled:    envBoolAlias("FC_SCHEDULER_ENABLED", "DISPATCH_SCHEDULER_ENABLED", false),
		ScheduledJobEnabled: envBoolAlias("FC_SCHEDULED_JOB_ENABLED", "SCHEDULED_JOB_SCHEDULER_ENABLED", false),
		StreamEnabled:       envBoolAlias("FC_STREAM_PROCESSOR_ENABLED", "STREAM_PROCESSOR_ENABLED", false),
		OutboxEnabled:       envBoolAlias("FC_OUTBOX_ENABLED", "OUTBOX_PROCESSOR_ENABLED", false),
		MCPEnabled:          envBool("FC_MCP_ENABLED", false),
		PushEnabled:         envBool("FC_PUSH_ENABLED", false),

		RouterHTTPPrefix: envOr("FC_ROUTER_HTTP_PREFIX", "/router"),
		MCPPort:          envInt("FC_MCP_PORT", 8090),
		MCPBind:          envOr("FC_MCP_BIND", "127.0.0.1"),

		// Stream sub-toggles default ON so FC_STREAM_PROCESSOR_ENABLED=true
		// is sufficient to bring up the whole stream pipeline.
		StreamEventsEnabled:       envBool("FC_STREAM_EVENTS_ENABLED", true),
		StreamDispatchJobsEnabled: envBool("FC_STREAM_DISPATCH_JOBS_ENABLED", true),
		StreamFanOutEnabled:       envBool("FC_STREAM_FAN_OUT_ENABLED", true),
		// Toggle renamed to FC_STREAM_PARTITION_MANAGER_ENABLED; the old
		// FC_STREAM_PARTITIONS_ENABLED stays as a back-compat alias.
		StreamPartitionsEnabled:                  envBoolAlias("FC_STREAM_PARTITION_MANAGER_ENABLED", "FC_STREAM_PARTITIONS_ENABLED", true),
		StreamBatchSize:                          envInt("FC_STREAM_BATCH_SIZE", 0),
		StreamFanOutSubsRefreshSecs:              envInt("FC_STREAM_FAN_OUT_SUBS_REFRESH_SECS", 0),
		StreamPartitionMonthsForward:             envInt("FC_STREAM_PARTITION_MONTHS_FORWARD", 0),
		StreamPartitionRetentionDays:             envInt("FC_STREAM_PARTITION_RETENTION_DAYS", 0),
		ClientOffboardingMinNoticeDays:           envInt("FC_CLIENT_OFFBOARDING_MIN_NOTICE_DAYS", 0),
		StreamPartitionScheduledJobRetentionDays: envInt("FC_STREAM_PARTITION_RETENTION_DAYS_SCHEDULED_JOBS", 0),
		StreamPartitionTickHours:                 envInt("FC_STREAM_PARTITION_TICK_HOURS", 0),
		Usage:                                    loadUsageConfig(),
		Mail:                                     mail.LoadConfig(os.Getenv),

		// FC_OUTBOX_API_URL / FC_OUTBOX_TOKEN and FC_API_BASE_URL /
		// FC_API_TOKEN are legacy outbox-processor names honoured so existing
		// deployments drop in; FC_OUTBOX_PLATFORM_* + FLOWCATALYST_URL
		// kept as aliases.
		OutboxPlatformURL:         envFirst("FC_OUTBOX_PLATFORM_URL", "FC_OUTBOX_API_URL", "FC_API_BASE_URL", "FLOWCATALYST_URL", "", ""),
		OutboxPlatformAuthToken:   envFirst("FC_OUTBOX_PLATFORM_AUTH_TOKEN", "FC_OUTBOX_TOKEN", "FC_API_TOKEN", "", ""),
		OutboxBatchSize:           envInt("FC_OUTBOX_BATCH_SIZE", 0),
		OutboxMaxInFlight:         envInt("FC_OUTBOX_MAX_IN_FLIGHT", 0),
		OutboxPollIntervalMS:      envInt("FC_OUTBOX_POLL_INTERVAL_MS", 0),
		OutboxMaxRequestBytes:     envInt("FC_OUTBOX_MAX_REQUEST_BYTES", 0),
		OutboxMaxConcurrentGroups: envIntAlias("FC_OUTBOX_MAX_CONCURRENT_GROUPS", "FC_MAX_CONCURRENT_GROUPS", 0),
		OutboxBlockOnError:        envBool("FC_OUTBOX_BLOCK_ON_ERROR", true),
		OutboxAdminPort:           envInt("FC_OUTBOX_ADMIN_PORT", 0),
		// FC_OUTBOX_DB_TYPE is a legacy outbox-processor var name,
		// honoured as an alias so an existing outbox env drops in unchanged
		// (values: postgres|mongo|sqlite).
		OutboxBackend:    envFirst("FC_OUTBOX_BACKEND", "FC_OUTBOX_DB_TYPE", "postgres"),
		OutboxMongoURI:   envFirst("FC_OUTBOX_MONGO_URI", "FC_OUTBOX_DB_URL", "", ""),
		OutboxMongoDB:    envOr("FC_OUTBOX_MONGO_DB", "flowcatalyst"),
		OutboxSQLitePath: envFirst("FC_OUTBOX_SQLITE_PATH", "FC_OUTBOX_DB_URL", "", ""),
		OutboxMySQLURL:   envFirst("FC_OUTBOX_MYSQL_URL", "FC_OUTBOX_DB_URL", "", ""),

		RouterConfigURL:              os.Getenv("FLOWCATALYST_CONFIG_URL"),
		RouterDevMode:                envBool("FLOWCATALYST_DEV_MODE", false),
		RouterNotifyWebhookURL:       os.Getenv("FC_NOTIFY_WEBHOOK_URL"),
		RouterDrainTimeoutSec:        envInt("FC_DRAIN_TIMEOUT_SECONDS", 60),
		RouterSynthPoolIdleSecs:      envInt("FC_ROUTER_SYNTH_POOL_IDLE_SECS", 0),
		RouterDeferralMaxDelaySecs:   envInt("FC_ROUTER_DEFERRAL_MAX_DELAY_SECONDS", 0),
		RouterDeferralBudget:         envInt("FC_ROUTER_DEFERRAL_BUDGET", 0),
		RouterStrictRouting:          envBool("FC_ROUTER_STRICT_ROUTING", false),
		RouterHTTP2ReadIdleSecs:      envInt("FC_ROUTER_HTTP2_READ_IDLE_TIMEOUT_SECONDS", 0),
		RouterHTTP2PingTimeoutSecs:   envInt("FC_ROUTER_HTTP2_PING_TIMEOUT_SECONDS", 0),
		RouterNotifyMinSeverity:      envOr("FC_NOTIFY_MIN_SEVERITY", ""),
		RouterNotifyBatchIntervalSec: envIntAlias("FC_NOTIFY_BATCH_INTERVAL_SECONDS", "NOTIFICATION_BATCH_INTERVAL", 0),
		RouterConfigIntervalSec:      envIntAlias("FC_ROUTER_CONFIG_INTERVAL_SECONDS", "FLOWCATALYST_CONFIG_INTERVAL", 0),
		RouterPlatformURL:            envFirst("FC_ROUTER_PLATFORM_URL", "FC_API_BASE_URL", "FLOWCATALYST_URL", "", ""),
		RouterClientID:               envOr("FC_ROUTER_CLIENT_ID", ""),
		RouterClientSecret:           envOr("FC_ROUTER_CLIENT_SECRET", ""),

		ALBEnabled:        envBool("FC_ALB_ENABLED", false),
		ALBTargetGroupARN: os.Getenv("FC_ALB_TARGET_GROUP_ARN"),
		ALBInstanceIP:     envFirst("FC_ALB_TARGET_ID", "FC_ALB_INSTANCE_IP", "", ""),
		ALBPort:           envInt("FC_ALB_TARGET_PORT", 8080),
		ALBRegion:         os.Getenv("FC_ALB_REGION"), // empty → AWS SDK default region chain
		ALBDeregDelaySec:  envInt("FC_ALB_DEREGISTRATION_DELAY_SECONDS", 0),

		StandbyEnabled:  envBoolAlias("FC_STANDBY_ENABLED", "STANDBY_ENABLED", false),
		StandbyRedisURL: envFirst("FC_STANDBY_REDIS_URL", "REDIS_URL", "", "redis://127.0.0.1:6379"),
		StandbyLockKey:  envOr("FC_STANDBY_LOCK_KEY", "fc:server:leader"),

		JWTSigningKeyPath:             os.Getenv("FC_JWT_SIGNING_KEY_PATH"),
		JWTPreviousPublicKey:          normalizedPreviousPublicKey(),
		JWTMLDSAKeyPath:               os.Getenv("FC_JWT_MLDSA_KEY_PATH"),
		JWTMLDSAPreviousPublicKey:     normalizedPEMEnv("FLOWCATALYST_JWT_MLDSA_PREVIOUS_PUBLIC_KEY"),
		JWTMLDSAEnabled:               envBool("FC_JWT_MLDSA_ENABLED", false),
		JWTAccessTokenAlg:             os.Getenv("FC_JWT_ACCESS_TOKEN_ALG"),
		ExportSigningKeyPath:          os.Getenv("FC_EXPORT_SIGNING_KEY_PATH"),
		ExportSigningKeyPEM:           os.Getenv("FC_EXPORT_SIGNING_KEY"),
		ExportSigningKeyID:            os.Getenv("FC_EXPORT_SIGNING_KEY_ID"),
		ExportSigningMLDSAKeyPath:     os.Getenv("FC_EXPORT_SIGNING_MLDSA_KEY_PATH"),
		ExportSigningMLDSAKeyPEM:      os.Getenv("FC_EXPORT_SIGNING_MLDSA_KEY"),
		ExportSigningMLDSAKeyID:       os.Getenv("FC_EXPORT_SIGNING_MLDSA_KEY_ID"),
		ExportSigningPreviousJWKSPath: os.Getenv("FC_EXPORT_SIGNING_PREVIOUS_JWKS_PATH"),
		ExportSigningPreviousJWKS:     os.Getenv("FC_EXPORT_SIGNING_PREVIOUS_JWKS"),
		AuthAllowTestHeaders:          envBool("FC_AUTH_ALLOW_TEST_HEADERS", false),

		AuthStepUpMaxAgeSecs:             envInt("FC_AUTH_STEPUP_MAX_AGE_SECS", 900),
		DeveloperCredentialSSOMaxAgeDays: envInt("FC_DEVELOPER_CREDENTIAL_SSO_MAX_AGE_DAYS", 0),

		OAuthRevokeEnforceClient:      envBool("FC_OAUTH_REVOKE_ENFORCE_CLIENT", true),
		OAuthIntrospectClientAuthOnly: envBool("FC_OAUTH_INTROSPECT_CLIENT_AUTH_ONLY", false),

		OAuthClientMetadataDocuments:     envBool("FC_OAUTH_CLIENT_METADATA_DOCUMENTS", false),
		OAuthClientMetadataHosts:         envHostList("FC_OAUTH_CLIENT_METADATA_HOSTS"),
		OAuthClientMetadataAllowLoopback: envBool("FC_OAUTH_CLIENT_METADATA_ALLOW_LOOPBACK", false),

		OIDCRejectUnverifiedEmail: envBool("FC_OIDC_REJECT_UNVERIFIED_EMAIL", false),
		OIDCIssuerPatternStrict:   envBool("FC_OIDC_ISSUER_PATTERN_STRICT", false),

		OIDCIssuerPatternRequirePinned:   envBool("FC_OIDC_ISSUER_PATTERN_REQUIRE_PINNED", false),
		OIDCRoleSyncRequireAllowlist:     envBool("FC_OIDC_ROLE_SYNC_REQUIRE_ALLOWLIST", false),
		PasswordResetRequireStrongFactor: envBool("FC_PASSWORD_RESET_REQUIRE_STRONG_FACTOR", false),

		SessionCookieSameSite: envOr("FC_SESSION_COOKIE_SAME_SITE", "lax"),

		DebugEndpointsEnabled: envBool("FC_DEBUG_ENDPOINTS_ENABLED", false),

		IngestionEnabled: envBool("FC_INGESTION_ENABLED", false),
		IngestionLease:   time.Duration(positiveOr(envInt("FC_INGESTION_LEASE_SECONDS", 0), int(ingestion.DefaultLease/time.Second))) * time.Second,

		MCPPlatformURL:  envFirst("FLOWCATALYST_URL", "FC_MCP_PLATFORM_URL", "", ""),
		MCPAuthToken:    mcp.AuthTokenFromEnv(),
		MCPClientID:     os.Getenv("FLOWCATALYST_CLIENT_ID"),
		MCPClientSecret: os.Getenv("FLOWCATALYST_CLIENT_SECRET"),

		// DISPATCH_SCHEDULER_PROCESSING_ENDPOINT is the name the ECS task
		// definitions set (worker + platform).
		SchedulerBufferCapacity:   envInt("FC_SCHEDULER_BUFFER_CAPACITY", 0),
		SchedulerDispatchers:      envInt("FC_SCHEDULER_DISPATCHERS", 0),
		SchedulerBatchSize:        envInt("FC_SCHEDULER_BATCH_SIZE", 0),
		SchedulerDBMaxConnections: envInt("FC_SCHEDULER_DB_MAX_CONNECTIONS", 0),

		DispatchProcessingEndpoint: envFirst("FC_DISPATCH_PROCESSING_ENDPOINT", "DISPATCH_SCHEDULER_PROCESSING_ENDPOINT", ""),

		// OIDC_* are the names the ECS task definitions set; the FC_* name
		// wins where one exists.
		DispatchQueueType:   envFirst("FC_DISPATCH_QUEUE_TYPE", "DISPATCH_QUEUE_TYPE", ""),
		DispatchQueueURL:    envFirst("FC_DISPATCH_QUEUE_URL", "DISPATCH_QUEUE_URL", ""),
		DispatchQueueRegion: envFirst("FC_DISPATCH_QUEUE_REGION", "DISPATCH_QUEUE_REGION", ""),
		DispatchQueuePrefix: envOr("FC_DISPATCH_QUEUE_PREFIX", ""),

		SessionTTLSecs:      positiveOr(envInt("OIDC_SESSION_TTL", 0), 24*60*60),
		AccessTokenTTLSecs:  positiveOr(envIntAlias("FC_JWT_ACCESS_TOKEN_TTL_SECS", "OIDC_ACCESS_TOKEN_TTL", 0), 60*60),
		RefreshTokenTTLSecs: positiveOr(envInt("OIDC_REFRESH_TOKEN_TTL", 0), 7*24*60*60),

		FcdevLoginRefreshTTLSecs: positiveOr(envInt("FC_FCDEV_LOGIN_REFRESH_TTL_SECS", 0), 7*24*60*60),
		AuthCacheTTLSecs:         envInt("FC_AUTH_CACHE_TTL_SECS", 30),

		AppUpdatesStore:          envOr("FC_APP_UPDATES_STORE", ""),
		AppUpdatesSigningKeys:    envOr("FC_APP_UPDATES_SIGNING_KEYS", ""),
		AppUpdatesDefaultKeyID:   envOr("FC_APP_UPDATES_DEFAULT_KEY_ID", ""),
		AppUpdatesAssetBaseURL:   envOr("FC_APP_UPDATES_ASSET_BASE_URL", ""),
		AppUpdatesMaxFileBytes:   int64(positiveOr(envInt("FC_APP_UPDATES_MAX_FILE_BYTES", 0), appupdate.DefaultMaxFileBytes)),
		AppUpdatesMaxBinaryBytes: int64(positiveOr(envInt("FC_APP_UPDATES_MAX_BINARY_BYTES", 0), appupdate.DefaultMaxBinaryBytes)),
		AppUpdatesInstallBaseURL: envOr("FC_APP_UPDATES_INSTALL_BASE_URL", ""),
		FieldPhotos:              envBool("FC_FIELD_PHOTOS", true),
		FieldPhotoMaxBytes:       int64(positiveOr(envInt("FC_FIELD_PHOTO_MAX_BYTES", 0), int(imageproc.DefaultLimits().MaxBytes))),
		FieldPhotoMaxPixels:      int64(positiveOr(envInt("FC_FIELD_PHOTO_MAX_PIXELS", 0), int(imageproc.DefaultLimits().MaxPixels))),
		FieldPhotoConcurrency:    positiveOr(envInt("FC_FIELD_PHOTO_CONCURRENCY", 0), 2),
		FunctionsArtifactStore:   envOr("FC_FUNCTIONS_ARTIFACT_STORE", ""),
		FunctionsRunnerURL:       envOr("FC_FUNCTIONS_RUNNER_URL", "http://127.0.0.1:8095"),
		FunctionsKeepVersions:    positiveOr(envInt("FC_FUNCTIONS_KEEP_VERSIONS", 0), function.DefaultKeepVersions),
		FunctionsTrace: function.TraceLimits{
			MaxMinutes:     positiveOr(envInt("FC_FUNCTIONS_TRACE_MAX_MINUTES", 0), function.DefaultTraceMaxMinutes),
			HTTPMaxMinutes: positiveOr(envInt("FC_FUNCTIONS_TRACE_HTTP_MAX_MINUTES", 0), function.DefaultTraceHTTPMaxMinutes),
			RetentionDays:  positiveOr(envInt("FC_FUNCTIONS_TRACE_RETENTION_DAYS", 0), function.DefaultTraceRetentionDays),

			IndefiniteMaxDays: positiveOr(envInt("FC_FUNCTIONS_TRACE_INDEFINITE_MAX_DAYS", 0), function.DefaultTraceIndefiniteMaxDays),
			PruneMaxRows:      positiveOr(envInt("FC_FUNCTIONS_TRACE_PRUNE_MAX_ROWS", 0), function.DefaultTracePruneMaxRows),
			PruneInterval: time.Duration(positiveOr(envInt("FC_FUNCTIONS_TRACE_PRUNE_INTERVAL_MINUTES", 0),
				int(function.DefaultTracePruneInterval/time.Minute))) * time.Minute,
		},

		FunctionsRunnerURLByRuntime: loadRunnerURLsByRuntime(os.Environ()),

		DispatchJobMaxWindowDays: positiveOr(envInt("FC_DISPATCH_JOB_MAX_WINDOW_DAYS", 0), dispatchjob.DefaultMaxWindowDays),

		SubscriptionReplayMaxDays:   positiveOr(envInt("FC_SUBSCRIPTION_REPLAY_MAX_DAYS", 0), subscriptionops.DefaultReplayMaxDays),
		SubscriptionReplayMaxEvents: positiveOr(envInt("FC_SUBSCRIPTION_REPLAY_MAX_EVENTS", 0), subscriptionops.DefaultReplayMaxEvents),
	}
	// Default the dispatch callback to the local API listener: the router
	// consumes a queued job and POSTs {messageId} here for delivery.
	if c.DispatchProcessingEndpoint == "" {
		c.DispatchProcessingEndpoint = fmt.Sprintf("http://localhost:%d/api/dispatch/process", c.APIPort)
	}
	c.HTTPTrustedProxyHops, c.httpTrustedProxyHopsErr = parseTrustedProxyHops(os.Getenv("FC_HTTP_TRUSTED_PROXY_HOPS"))
	c.Payload, c.payloadErr = parsePayloadConfig(os.Getenv)
	c.CredentialPublish, c.credentialPublishErr = credentialpublish.ConfigFromEnv()
	return c
}

// parsePayloadConfig reads the FC_PAYLOAD_* variables over
// payloadstore.DefaultConfig. Unlike most numeric knobs here, a value that is
// not a whole number (or, for the codec, not zstd or none; for
// FC_PAYLOAD_TABLE_WRITES, not a boolean) is an error, not the default: these
// decide where payloads are kept and how large they may be. The ranges are
// payloadstore.Config.Validate's.
func parsePayloadConfig(getenv func(string) string) (payloadstore.Config, error) {
	c := payloadstore.DefaultConfig()
	c.Store = strings.TrimSpace(getenv("FC_PAYLOAD_STORE"))
	var errs []error
	num := func(name string, set func(int64)) {
		v := strings.TrimSpace(getenv(name))
		if v == "" {
			return
		}
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s=%q is not a whole number of bytes", name, v))
			return
		}
		set(n)
	}
	// A value too large for an int is left to Validate's range check.
	clampInt := func(n int64) int { return int(min(n, int64(math.MaxInt32)+1)) }
	num("FC_PAYLOAD_OFFLOAD_MIN_BYTES", func(n int64) { c.OffloadMinBytes = clampInt(n) })
	num("FC_PAYLOAD_INLINE_MAX_BYTES", func(n int64) {
		if n <= 0 {
			errs = append(errs, fmt.Errorf("FC_PAYLOAD_INLINE_MAX_BYTES=%d must be positive", n))
			return
		}
		c.InlineMaxBytes = clampInt(n)
	})
	num("FC_PAYLOAD_MAX_BYTES", func(n int64) {
		if n <= 0 {
			errs = append(errs, fmt.Errorf("FC_PAYLOAD_MAX_BYTES=%d must be positive", n))
			return
		}
		c.MaxBytes = clampInt(n)
	})
	num("FC_PAYLOAD_CACHE_BYTES", func(n int64) { c.CacheBytes = n })
	num("FC_PAYLOAD_COALESCE_WINDOW_MS", func(n int64) {
		if n < 0 {
			errs = append(errs, fmt.Errorf("FC_PAYLOAD_COALESCE_WINDOW_MS=%d is negative", n))
			return
		}
		if n > payloadstore.MaxCoalesceWindow.Milliseconds() {
			errs = append(errs, fmt.Errorf("FC_PAYLOAD_COALESCE_WINDOW_MS=%d exceeds max %d", n, payloadstore.MaxCoalesceWindow.Milliseconds()))
			return
		}
		c.CoalesceWindow = time.Duration(n) * time.Millisecond
	})
	num("FC_PAYLOAD_COALESCE_MAX_BYTES", func(n int64) {
		if n <= 0 {
			errs = append(errs, fmt.Errorf("FC_PAYLOAD_COALESCE_MAX_BYTES=%d must be positive", n))
			return
		}
		c.CoalesceMaxBytes = clampInt(n)
	})
	num("FC_PAYLOAD_COALESCE_MAX_ITEMS", func(n int64) {
		if n <= 0 {
			errs = append(errs, fmt.Errorf("FC_PAYLOAD_COALESCE_MAX_ITEMS=%d must be positive", n))
			return
		}
		c.CoalesceMaxItems = clampInt(n)
	})
	for _, k := range []string{"FC_PAYLOAD_REDIS_URL", "FC_REDIS_URL", "REDIS_URL"} {
		if v := strings.TrimSpace(getenv(k)); v != "" {
			c.RedisCacheURL = v
			break
		}
	}
	num("FC_PAYLOAD_REDIS_CACHE_TTL_SECONDS", func(n int64) {
		if n < 0 {
			errs = append(errs, fmt.Errorf("FC_PAYLOAD_REDIS_CACHE_TTL_SECONDS=%d is negative", n))
			return
		}
		maxSec := int64(payloadstore.MaxRedisCacheTTL / time.Second)
		if n > maxSec {
			errs = append(errs, fmt.Errorf("FC_PAYLOAD_REDIS_CACHE_TTL_SECONDS=%d exceeds max %d", n, maxSec))
			return
		}
		c.RedisCacheTTL = time.Duration(n) * time.Second
	})
	num("FC_PAYLOAD_REDIS_CACHE_MAX_ENTRY_BYTES", func(n int64) {
		if n <= 0 {
			errs = append(errs, fmt.Errorf("FC_PAYLOAD_REDIS_CACHE_MAX_ENTRY_BYTES=%d must be positive", n))
			return
		}
		c.RedisCacheMaxEntryBytes = clampInt(n)
	})
	// The batch routes' request cap (section 8); Validate refuses one smaller
	// than twice the largest payload.
	num("FC_INGEST_BATCH_MAX_BYTES", func(n int64) {
		if n <= 0 {
			errs = append(errs, fmt.Errorf("FC_INGEST_BATCH_MAX_BYTES=%d must be positive", n))
			return
		}
		c.IngestBatchMaxBytes = n
	})
	if v := strings.TrimSpace(getenv("FC_PAYLOAD_CODEC")); v != "" {
		codec, err := payloadstore.ParseCodec(v)
		if err != nil {
			errs = append(errs, fmt.Errorf("FC_PAYLOAD_CODEC: %w", err))
		} else {
			c.Codec = codec
		}
	}
	// The writers' switch (section 10): a value that is not a boolean stops
	// the server rather than writing a shape nobody chose.
	if v := strings.TrimSpace(getenv("FC_PAYLOAD_TABLE_WRITES")); v != "" {
		switch strings.ToLower(v) {
		case "1", "true", "yes", "on":
			c.TableWrites = true
		case "0", "false", "no", "off":
			c.TableWrites = false
		default:
			errs = append(errs, fmt.Errorf("FC_PAYLOAD_TABLE_WRITES=%q is not a boolean (true or false)", v))
		}
	}
	return c, errors.Join(errs...)
}

// parseTrustedProxyHops reads FC_HTTP_TRUSTED_PROXY_HOPS: empty is the default,
// anything else must be a non-negative integer.
func parseTrustedProxyHops(v string) (int, error) {
	v = strings.TrimSpace(v)
	if v == "" {
		return clientaddr.DefaultTrustedProxyHops, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 0 {
		return clientaddr.DefaultTrustedProxyHops, fmt.Errorf("FC_HTTP_TRUSTED_PROXY_HOPS=%q is not a non-negative integer (0 = no proxy, 1 = one load balancer, 2 = CDN plus load balancer)", v)
	}
	return n, nil
}

// CheckTrustedProxyHops refuses a FC_HTTP_TRUSTED_PROXY_HOPS value that is not
// a non-negative integer. Run calls it before anything starts. A config built
// by hand (hops 0) is valid.
// AppUpdatesInstallBase is the address install links are handed out under:
// FC_APP_UPDATES_INSTALL_BASE_URL, else the platform's external base URL.
func (c EnvCfg) AppUpdatesInstallBase() string {
	return cmp.Or(strings.TrimRight(c.AppUpdatesInstallBaseURL, "/"), strings.TrimRight(c.JWTIssuer, "/"))
}

// CheckCredentialPublish refuses an invalid FC_CREDENTIAL_PUBLISH* setup: the
// server does not fall back to "not publishing" when the operator asked for it.
func (c EnvCfg) CheckCredentialPublish() error {
	if c.credentialPublishErr != nil {
		return fmt.Errorf("credential publishing: %w", c.credentialPublishErr)
	}
	return nil
}

func (c EnvCfg) CheckTrustedProxyHops() error {
	return c.httpTrustedProxyHopsErr
}

// ResolveDatabaseURL implements the three-mode database resolution.
// 1. FC_DATABASE_URL / DATABASE_URL — full connection string (preferred).
// 2. DB_HOST + DB_NAME + DB_USERNAME + DB_PASSWORD — explicit credentials.
// 3. (TODO) AWS Secrets Manager via DB_SECRET_ARN — deferred.
func ResolveDatabaseURL() string {
	if v := envFirst("FC_DATABASE_URL", "DATABASE_URL", "", ""); v != "" {
		return v
	}
	host := os.Getenv("DB_HOST")
	if host == "" {
		// No DB config found. Default to local dev for ergonomics —
		// fc-server logs + dies in main() if the connection fails.
		return "postgresql://postgres@localhost:5432/flowcatalyst"
	}
	name := envOr("DB_NAME", "flowcatalyst")
	port := envOr("DB_PORT", "5432")
	username := envOr("DB_USERNAME", "postgres")
	password := os.Getenv("DB_PASSWORD")
	hostPort := host
	if !strings.Contains(host, ":") {
		hostPort = host + ":" + port
	}
	if password == "" {
		return "postgresql://" + username + "@" + hostPort + "/" + name
	}
	return "postgresql://" + username + ":" + url.QueryEscape(password) + "@" + hostPort + "/" + name
}

// normalizedPreviousPublicKey reads FLOWCATALYST_JWT_PREVIOUS_PUBLIC_KEY,
// normalizes the SSM/env PEM (same \n mangling as the private key), and
// drops it unless it's a real PEM. (The current key's public half is
// derived from the signing key.)
func normalizedPreviousPublicKey() string {
	return normalizedPEMEnv("FLOWCATALYST_JWT_PREVIOUS_PUBLIC_KEY")
}

// normalizedPEMEnv reads an optional PEM env var, normalized, or "" unless it
// is a real PEM.
func normalizedPEMEnv(name string) string {
	v := NormalizePEM(os.Getenv(name))
	if !strings.Contains(v, "-----BEGIN") {
		return ""
	}
	return v
}

// ── helpers ──────────────────────────────────────────────────────────────

func envOr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

// webauthnOrigins returns the allowed WebAuthn origins. It reads
// FC_WEBAUTHN_ORIGINS (comma-separated — go-webauthn needs every origin listed
// verbatim since it matches by exact scheme+host), falling back to the legacy
// singular FC_WEBAUTHN_RP_ORIGIN, then a localhost default for dev. Blank
// entries are dropped so a trailing comma can't inject an empty origin.
func webauthnOrigins() []string {
	raw := envFirst("FC_WEBAUTHN_ORIGINS", "FC_WEBAUTHN_RP_ORIGIN", "http://localhost:8080")
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if t := strings.TrimSpace(p); t != "" {
			out = append(out, t)
		}
	}
	return out
}

func envFirst(keys ...string) string {
	// Last argument is the default; everything else is a key in priority order.
	def := keys[len(keys)-1]
	for _, k := range keys[:len(keys)-1] {
		if k == "" {
			continue
		}
		if v := os.Getenv(k); v != "" {
			return v
		}
	}
	return def
}

func positiveOr(n, def int) int {
	if n > 0 {
		return n
	}
	return def
}

// loadUsageConfig reads the metering settings; an unreadable duration takes the default.
func loadUsageConfig() usage.Config {
	c := usage.Config{
		RetentionDays: envInt("FC_USAGE_RETENTION_DAYS", 0),
		GraceDays:     envInt("FC_USAGE_STATEMENT_GRACE_DAYS", -1),
	}
	if d, err := time.ParseDuration(os.Getenv("FC_USAGE_CLOSE_INTERVAL")); err == nil {
		c.CloseInterval = d
	}
	return c.WithDefaults()
}

func envInt(key string, def int) int {
	if v := os.Getenv(key); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			return n
		}
	}
	return def
}

func envIntAlias(key, alias string, def int) int {
	if v := os.Getenv(key); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			return n
		}
	}
	if v := os.Getenv(alias); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			return n
		}
	}
	return def
}

func envBool(key string, def bool) bool {
	if v := os.Getenv(key); v != "" {
		switch strings.ToLower(strings.TrimSpace(v)) {
		case "1", "true", "yes", "on":
			return true
		case "0", "false", "no", "off":
			return false
		}
	}
	return def
}

// envHostList reads a comma-separated list of host patterns, lower-cased, the
// empty ones dropped.
func envHostList(key string) []string {
	var out []string
	for h := range strings.SplitSeq(os.Getenv(key), ",") {
		if h = strings.ToLower(strings.TrimSpace(h)); h != "" {
			out = append(out, h)
		}
	}
	return out
}

func envBoolAlias(key, alias string, def bool) bool {
	if v := os.Getenv(key); v != "" {
		return envBool(key, def)
	}
	return envBool(alias, def)
}

// ApplyDeliveryPolicy exempts the function runner, which a function's
// subscriptions and schedules point at, from the outbound delivery guard
// (internal/netguard). The runner is normally on loopback or a private
// address, which the guard otherwise refuses. The exemption goes on
// netguard.Internal only, which is used for deliveries the platform wrote
// itself; customer-supplied URLs (netguard.Default) must not be able to name it.
// The dispatch-processing endpoint needs no exemption: only the message
// router dials it, and the router applies no policy (owner decision #56).
// Call it once, after the config is final (fc-dev adjusts these URLs after
// LoadEnv).
func (c EnvCfg) ApplyDeliveryPolicy() {
	p := netguard.Internal
	p.AllowURL(c.FunctionsRunnerURL)
	for _, u := range c.FunctionsRunnerURLByRuntime {
		p.AllowURL(u)
	}
}

// CheckIngestionLease refuses an ingestion lease shorter than
// ingestion.MinLease (FC_INGESTION_LEASE_SECONDS below 120). A runtime polls
// every minute and stops a single-owner route before its lease would end, so
// a shorter lease stops routes at the first slow poll, and at 60 seconds or
// less the runtime refuses every single-owner ingestion. Run calls it before
// anything starts, so fc-server and fcdev both fail at boot. Zero (a config
// built by hand) is the default lease, as everywhere the lease is read.
func (c EnvCfg) CheckIngestionLease() error {
	if c.IngestionLease > 0 && c.IngestionLease < ingestion.MinLease {
		return fmt.Errorf("FC_INGESTION_LEASE_SECONDS=%d is too short: a lease is at least %d seconds (the runtime polls every minute and must stop a single-owner route before its lease ends)",
			int(c.IngestionLease/time.Second), int(ingestion.MinLease/time.Second))
	}
	return nil
}

// CheckTestHeadersAllowed refuses the X-FC-Test-Principal identity-spoof
// fallback outside local/test environments. fc-server calls it at startup so
// a stray FC_AUTH_ALLOW_TEST_HEADERS=true in a production environment fails
// loudly instead of silently disabling authentication. appEnv is the APP_ENV
// value. (fcdev sets the flag in code and does not go through fc-server.)
func (c EnvCfg) CheckTestHeadersAllowed(appEnv string) error {
	if !c.AuthAllowTestHeaders {
		return nil
	}
	switch strings.ToLower(strings.TrimSpace(appEnv)) {
	case "local", "test":
		return nil
	}
	return fmt.Errorf("FC_AUTH_ALLOW_TEST_HEADERS=true bypasses authentication and is only permitted when APP_ENV is local or test (APP_ENV=%q)", appEnv)
}

// stepUpMaxAge is AuthStepUpMaxAgeSecs as a duration; zero or negative disables the rule.
func (c EnvCfg) stepUpMaxAge() time.Duration {
	if c.AuthStepUpMaxAgeSecs <= 0 {
		return 0
	}
	return time.Duration(c.AuthStepUpMaxAgeSecs) * time.Second
}

// CheckMCPListen refuses an MCP HTTP listener on a non-loopback bind address
// when no FC_MCP_AUTH_TOKEN is configured. Nil when MCP is disabled. The
// server does not start on this error, and neither does `fcdev mcp --http`.
func (c EnvCfg) CheckMCPListen() error {
	if !c.MCPEnabled {
		return nil
	}
	return mcp.CheckHTTPBind(net.JoinHostPort(c.MCPBind, strconv.Itoa(c.MCPPort)), c.MCPAuthToken)
}

// SigningAlgs are the optional signing algorithms this deployment has turned on.
func (c EnvCfg) SigningAlgs() platformauth.SigningAlgs {
	return platformauth.SigningAlgs{MLDSA65: c.JWTMLDSAEnabled}
}

// MLDSAEnabledFromEnv reads FC_JWT_MLDSA_ENABLED, for commands that do not
// load the whole EnvCfg (fc-server signing-keys).
func MLDSAEnabledFromEnv() bool { return envBool("FC_JWT_MLDSA_ENABLED", false) }
