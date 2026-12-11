package server

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	mailapi "github.com/flowcatalyst/flowcatalyst-go/internal/platform/mail/api"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/imageproc"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/auth/sessiontoken"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/flowcatalyst/flowcatalyst-go/internal/envutil"
	"github.com/flowcatalyst/flowcatalyst-go/internal/functions/budget"
	"github.com/flowcatalyst/flowcatalyst-go/internal/functions/engine"
	"github.com/flowcatalyst/flowcatalyst-go/internal/functions/runtimes"
	"github.com/flowcatalyst/flowcatalyst-go/internal/ids"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/appupdate"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/auth/authservice"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/auth/clientmetadata"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/auth/grantstore"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/auth/login"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/auth/loginbackoff"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/auth/mfatoken"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/auth/oauthapi"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/auth/provider"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/auth/twofa"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/branding"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/featureflag"
	pfs "github.com/flowcatalyst/flowcatalyst-go/internal/platform/filesign"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/function/artifact"
	functioncontrol "github.com/flowcatalyst/flowcatalyst-go/internal/platform/function/control"
	functionops "github.com/flowcatalyst/flowcatalyst-go/internal/platform/function/operations"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/mfa"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/notify"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/oauthresource"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/processmanager"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/email"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/encryption"
	platformmw "github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/middleware"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/payloadstore"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/ratelimit"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/versioncache"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/webauthn"
	"github.com/flowcatalyst/flowcatalyst-go/internal/sqlc/dbq"
)

// serviceSet bundles the shared services WirePlatform threads through the
// public and authenticated route registrations. Field names match the
// original wire.go locals so the wiring code reads as `svcs.<old name>`.
type serviceSet struct {
	// mail is the mail routes' state (docs/mail-spec.md), shared by the API and the public
	// provider callbacks.
	mail *mailapi.State

	// fieldPhotos is the one image processor of the field-worker photos (the
	// admin API, the console and the device protocol share its decode slots).
	fieldPhotos  *imageproc.Processor
	authProvider *provider.Provider
	authSvc      *authservice.AuthService
	encSvc       *encryption.Service
	// signingKeysBackground reloads (and, here, rotates) the JWT keyring; nil
	// with configuration-held keys. Run starts it.
	signingKeysBackground func(context.Context)
	rlStore               ratelimit.Store
	rlPolicies            ratelimit.Policies
	oauthTokenIPGov       *ratelimit.Governor
	oauthTokenClientGov   *ratelimit.Governor
	oauthTokenEP          *oauthapi.State
	webauthnService       *webauthn.Service
	emailSvc              email.Service
	platformName          func(context.Context) string
	mfaSvc                *mfa.Service
	mfaTokens             *mfatoken.Issuer
	notifier              *notify.Notifier
	twofaPolicy           twofa.Policy
	loginEP               *login.Endpoint
	principalVersions     *versioncache.Reader
	functionArtifacts     artifact.Store
	// appUpdateStore holds phone-app update files and appUpdateKeys signs
	// their manifests (docs/app-updates-design.md sections 7 and 9).
	appUpdateStore artifact.Store
	appUpdateKeys  *appupdate.Keyring
	// exportSigner optionally signs platform exports (fc-file-sig/v1 classical or
	// PQ hybrid) and serves /.well-known/file-signing-keys.json. Nil when unconfigured.
	exportSigner *pfs.ExportSigner
	// payloads packs, stores and resolves the payloads of events and
	// dispatch jobs (docs/payload-offload-design.md), per the FC_PAYLOAD_*
	// configuration. Built here so a bad value fails startup, and handed to
	// the event and dispatch-job repositories (whose reads of one record
	// resolve an offloaded payload through it, and whose writers store
	// payload rows through it when FC_PAYLOAD_TABLE_WRITES is on) and to the
	// platform sink (WirePlatform).
	payloads *payloadstore.Service
	// functionControlListener fans out NOTIFY fng_desired to the control
	// plane's held long-polls (docs/function-runner-plan.md §8.3). Started
	// by run.go via PlatformHandles.FunctionControlListener; nil only when
	// buildServices was handed a nil pool.
	functionControlListener *functioncontrol.Listener
	// featureFlagWatcher fans out NOTIFY fc_flags_changed to SSE watch streams.
	// Started by run.go via PlatformHandles.FeatureFlagWatcher; nil only when
	// buildServices was handed a nil pool.
	featureFlagWatcher *featureflag.Watcher
	// functionLoader reads a published artifact's fc_describe document the
	// way the runner will (plan §3, §8.2 WP4 task 2): the platform's own
	// tiny, no-capability wazero engine, built once here and shared by
	// every publish.
	functionLoader *runtimes.Loader
	// functionWiring bundles the repositories + FC_FUNCTIONS_RUNNER_URL
	// template the promote wiring reconciliation (WP8) composes against.
	functionWiring      functionops.WiringDeps
	processManagerRepo  *processmanager.Repository
	processManagerCoord *processmanager.Coordinator
	// sessionCSRF guards unsafe requests authenticated by the fc_session
	// cookie (platformmw.SessionCSRF); the authenticated group runs it right
	// after the Authenticator.
	sessionCSRF func(http.Handler) http.Handler
	// credentialCSRF guards the public routes that sign a browser in or set
	// its credentials (platformmw.CredentialCSRF): login CSRF.
	credentialCSRF func(http.Handler) http.Handler
	// onSignOut is called with the request of every sign-out (push.go): it ends the signed-out
	// principal's push streams.
	onSignOut func(*http.Request)
}

// functionDescribeMemoryLimitBytes / functionDescribeMemoryReserveBytes size
// the platform's own tiny engine for reading fc_describe at publish (plan
// §3: "at publish it instantiates the module with no capabilities to read
// its manifest... That is safe because the module is sandboxed"). Far more
// than any describe call needs; reserve 0 because this engine hosts nothing
// else (plan §8.2 WP4 task 2: "its own small budget (e.g. 256 MiB, reserve
// 0)").
const (
	functionDescribeMemoryLimitBytes   = 256 << 20
	functionDescribeMemoryReserveBytes = 0
)

// defaultFunctionArtifactDir is the file-store root used when
// FC_FUNCTIONS_ARTIFACT_STORE is unset (docs/function-runner-plan.md §8.4).
// A deployed environment is expected to set FC_FUNCTIONS_ARTIFACT_STORE to
// an s3:// URL; this is only the fallback for a boot with neither set.
// fc-dev wiring its own state directory in here is a later work package
// (§12.1 WP9) — out of WP3's scope.
const defaultFunctionArtifactDir = "/var/lib/flowcatalyst/functions/artifacts"

// defaultAppUpdatesDir is the update file store when FC_APP_UPDATES_STORE is
// unset; a deployment sets an s3:// URL.
const defaultAppUpdatesDir = "/var/lib/flowcatalyst/app-updates"

func buildServices(cfg EnvCfg, pool *pgxpool.Pool, repos *repoSet) (*serviceSet, error) {
	svcs := &serviceSet{}
	svcs.fieldPhotos = imageproc.NewProcessor(imageproc.Limits{
		MaxBytes: cfg.FieldPhotoMaxBytes, MaxPixels: cfg.FieldPhotoMaxPixels, MaxSide: imageproc.DefaultLimits().MaxSide,
	}, cfg.FieldPhotoConcurrency)

	// Session + refresh-token lifetimes are package-level settings read at
	// issue time; set them before any route that mints either is wired.
	login.SessionTTL = time.Duration(cfg.SessionTTLSecs) * time.Second
	grantstore.RefreshTokenTTL = time.Duration(cfg.RefreshTokenTTLSecs) * time.Second

	// ── Auth provider (claims projection + session JWTs) and the hand-rolled
	// OAuth token service (/oauth/token) ───────────────────────────────
	authProvider, authSvc, keysBG, err := newAuthCore(cfg, pool, repos.principalRepo, repos.roleRepo, true)
	if err != nil {
		return nil, err
	}
	svcs.signingKeysBackground = keysBG
	svcs.authProvider = authProvider
	svcs.authSvc = authSvc
	// Sign-out ends the principal's push streams (the gateway listens for it wherever it runs).
	svcs.onSignOut = pushSignOut(authProvider, pool)
	// encSvc verifies confidential client secrets (decrypt + compare).
	svcs.encSvc, err = encryption.FromEnv()
	if err != nil {
		return nil, fmt.Errorf("encryption init: %w", err)
	}
	// SECRET platform-config values are encrypted at rest. Convert any rows
	// written before that (idempotent).
	repos.platformConfigRepo.WithEncryption(svcs.encSvc)
	if n, err := repos.platformConfigRepo.EncryptLegacySecrets(context.Background()); err != nil {
		return nil, fmt.Errorf("platform config: encrypt legacy secrets: %w", err)
	} else if n > 0 {
		slog.Info("platform config: encrypted legacy plaintext secrets", "count", n)
	}
	// Distributed rate-limit store: Redis when FC_REDIS_URL is reachable,
	// else Postgres, else Noop (FC_RATE_LIMIT_DISABLE=1). Throttles
	// /oauth/{token,authorize} per-client_id (+ per-IP via middleware).
	svcs.rlStore = ratelimit.Build(context.Background(), pool)
	svcs.rlPolicies = ratelimit.PoliciesFromEnv()
	// In-memory per-instance governors layered in front of the distributed
	// store on /oauth/token (defence-in-depth). They shed a local flood
	// before the network
	// round-trip; the distributed store remains the cluster-wide ceiling.
	svcs.oauthTokenIPGov = ratelimit.NewGovernor(ratelimit.OAuthTokenIPGovernorFromEnv())
	svcs.oauthTokenClientGov = ratelimit.NewGovernor(ratelimit.OAuthTokenClientGovernorFromEnv())

	// Principal version cache: backs GET /api/principals/{id}/version, which
	// SDKs (e.g. the Laravel SDK's opt-in revocation check) poll to catch a
	// role/permission change before the caller's access token naturally
	// expires. Same Redis instance/env var as the rate-limit store above;
	// degrades to DB-only (still correct, just uncached) when unset/down.
	versionStore := versioncache.Build(context.Background())
	repos.principalRepo.VersionCache = versionStore
	svcs.principalVersions = versioncache.NewReader(
		versionStore,
		envutil.Int("FC_PRINCIPAL_VERSION_CACHE_SIZE", 10_000),
		time.Duration(envutil.Int("FC_PRINCIPAL_VERSION_CACHE_TTL_SECS", 30))*time.Second,
		func(ctx context.Context, principalID string) (time.Time, error) {
			return repos.principalRepo.LookupVersion(ctx, ids.PrincipalID(principalID))
		},
	)
	if cfg.OAuthClientMetadataDocuments && cfg.OAuthClientMetadataAllowLoopback {
		slog.Warn("FC_OAUTH_CLIENT_METADATA_ALLOW_LOOPBACK is on: client metadata documents may be fetched over http from this machine; development only")
	}
	svcs.oauthTokenEP = &oauthapi.State{
		// Records rotation-overlap secret use for the client drawer's status line.
		OAuthClientWrites: repos.authRepo.OAuthClients,
		// Persists the lazy migration of a verified client secret to its
		// hashed:v1: form.
		SecretRewrites:           repos.authRepo.OAuthClients,
		OAuthClients:             repos.authRepo.OAuthClients,
		Principals:               repos.principalRepo,
		RevokeAnyClient:          !cfg.OAuthRevokeEnforceClient,
		IntrospectClientAuthOnly: cfg.OAuthIntrospectClientAuthOnly,
		PortalIdentities:         repos.portalIdentityRepo,
		PortalApps:               repos.portalAppRepo,
		Auth:                     svcs.authSvc,
		FcdevRefreshTTL:          time.Duration(cfg.FcdevLoginRefreshTTLSecs) * time.Second,
		AuthCodes:                grantstore.NewAuthorizationCodeRepository(pool),
		RefreshTokens:            grantstore.NewRefreshTokenRepository(pool),
		PendingAuth:              grantstore.NewPendingAuthRepository(pool),
		AccessTokens:             authProvider.AccessTokens(),
		ValidateOpaqueToken:      authProvider.ValidateOpaqueAccessToken,
		Encryption:               svcs.encSvc,
		BaseURL:                  cfg.JWTIssuer,
		Resources:                oauthresource.NewRepository(pool),
		ClientMetadata: clientmetadata.New(clientmetadata.Config{
			Enabled:        cfg.OAuthClientMetadataDocuments,
			Hosts:          cfg.OAuthClientMetadataHosts,
			AllowLoopback:  cfg.OAuthClientMetadataAllowLoopback,
			PlatformOrigin: issuerOrigin(cfg.JWTIssuer),
		}),
		Consents:                     grantstore.NewConsentRepository(pool),
		LoginAttempts:                repos.loginAttemptRepo,
		Mappings:                     repos.edmRepo,
		IdentityProviders:            repos.idpRepo,
		RateLimit:                    svcs.rlStore,
		RateLimitPolicies:            svcs.rlPolicies,
		ClientGovernor:               svcs.oauthTokenClientGov,
		DeveloperCredentialSSOMaxAge: time.Duration(max(cfg.DeveloperCredentialSSOMaxAgeDays, 0)) * 24 * time.Hour,
		// /oauth/authorize treats an invalid/absent session as
		// redirect-to-login, so it validates the session cookie itself
		// (it's mounted outside the rejecting auth middleware).
		ValidateSession: func(vctx context.Context, token string, oldName bool) (string, time.Time, bool) {
			c, err := authProvider.ValidateSessionToken(vctx, token)
			// Only a session token is an SSO session; an API access token is not.
			if err != nil || c == nil || !sessiontoken.IsSessionToken(c) {
				return "", time.Time{}, false
			}
			// A planted old-name cookie holding a post-upgrade token is no session.
			if !platformmw.SessionCookieAccepted(oldName, c) {
				return "", time.Time{}, false
			}
			// A session issued before the principal's sessions were invalidated
			// (password change/reset, 2FA reset, deactivation) is no sign-in, nor is
			// one for a principal that is gone or deactivated: the same verdict the
			// cookie authenticator reaches (middleware.authContextFromClaims).
			pr, perr := repos.principalRepo.FindByID(vctx, ids.PrincipalID(c.Subject))
			if perr != nil || pr == nil || !pr.Active || !pr.SessionValidAt(c.IssuedAt) {
				return "", time.Time{}, false
			}
			return c.Subject, c.IssuedAt, true
		},
		// Flatten roles → permission ceiling for the granted "scope" claim and
		// requested-scope narrowing on /oauth/token.
		FlattenPermissions: authProvider.FlattenPermissions,
		// Narrows a minted ID token's "roles" claim to an app-scoped OAuth
		// client's own application(s).
		FilterRolesForApplications: authProvider.FilterRolesForApplications,
		// A service account authenticating via client_credentials is its
		// day-to-day use — the liveness signal an operator reads before
		// revoking. Best-effort; a failed stamp must not fail the token.
		TouchServiceAccountUsed: func(ctx context.Context, serviceAccountID string) {
			_ = repos.serviceAccountRepo.TouchLastUsed(ctx, serviceAccountID)
		},
	}

	// ── Webauthn service ───────────────────────────────────────────────
	// go-webauthn matches the browser's origin against RPOrigins by exact
	// scheme+host (no wildcard/subdomain support), so every allowed origin must
	// be listed verbatim. RPID is the registrable parent domain (e.g.
	// inhanceapps.com) and validly covers any subdomain origin. Origins come from
	// FC_WEBAUTHN_ORIGINS (comma-separated, the deploy env's name); the singular
	// FC_WEBAUTHN_RP_ORIGIN is kept as a fallback for older configs.
	svcs.webauthnService, err = webauthn.NewService(webauthn.Config{
		// Read once at startup: the passkey prompt shows this. A platform-name
		// change takes effect on next restart (the library fixes RPDisplayName at
		// construction); the live-read paths (2FA issuer, emails) update instantly.
		RPDisplayName: branding.PlatformName(context.Background(), repos.platformConfigRepo),
		RPID:          envOr("FC_WEBAUTHN_RP_ID", "localhost"),
		RPOrigins:     webauthnOrigins(),
	}, repos.webauthnCredRepo, repos.webauthnCeremonyRepo)
	if err != nil {
		return nil, fmt.Errorf("webauthn service init: %w", err)
	}

	// Email + 2FA services. emailSvc is shared by the MFA challenge mailer and
	// the password-reset mailer. mfaSvc carries TOTP/email-PIN/recovery-code/
	// trusted-device logic; TOTP secrets are encrypted with encSvc (TOTP
	// degrades gracefully if no key). mfaTokens signs the short-lived
	// pending/enroll tokens with a secret derived from the app key (see
	// newMFATokenIssuer); the session middleware refuses them.
	svcs.emailSvc = email.FromEnv()
	// Resolve the configurable platform/brand name live for the authenticator-app
	// issuer and security emails (re-read per use, so a change applies instantly).
	svcs.platformName = branding.Provider(repos.platformConfigRepo)
	mfaCfg := mfa.DefaultConfig()
	mfaCfg.PlatformName = svcs.platformName
	svcs.mfaSvc = mfa.NewService(mfa.NewRepository(pool), svcs.encSvc, svcs.emailSvc, mfaCfg)
	svcs.mfaTokens, err = newMFATokenIssuer(cfg, authProvider.Issuer())
	if err != nil {
		return nil, err
	}
	svcs.notifier = notify.New(svcs.emailSvc).WithName(svcs.platformName)
	svcs.twofaPolicy = twofa.Policy{Mappings: repos.edmRepo, IDPs: repos.idpRepo}

	// Login-CSRF guard for the public sign-in and credential routes
	// (provenance when a browser states it, JSON-only for everyone). Built
	// before the login endpoint, which applies it to /auth/login and the
	// /auth/2fa/* steps that finish a login.
	svcs.credentialCSRF, err = platformmw.CredentialCSRF(publicOrigins(cfg.JWTIssuer))
	if err != nil {
		return nil, fmt.Errorf("credential CSRF guard: %w", err)
	}

	// Public auth surface: SPA login + cookie acquisition. MUST live
	// outside the bearer-token middleware — a stale fc_session cookie from
	// a previous run would otherwise 401 the request before the SPA could
	// re-authenticate. Registered in registerPublicRoutes; the
	// authenticated /auth/me half registers inside the platform group.
	svcs.loginEP = login.New(login.Config{
		CredentialGuard:   svcs.credentialCSRF,
		SignInLimit:       ratelimit.GovernorMiddleware(ratelimit.NewGovernor(ratelimit.PasswordLoginGovernorFromEnv()), "Too many sign-in attempts"),
		CheckDomainGuard:  ratelimit.IPLimitMiddleware(svcs.rlStore, ratelimit.BucketCheckDomainIP, svcs.rlPolicies.CheckDomainIP),
		OnSignOut:         svcs.onSignOut,
		Provider:          authProvider,
		Principals:        repos.principalRepo,
		Mappings:          repos.edmRepo,
		IdentityProviders: repos.idpRepo,
		CookieSecure:      !cfg.AuthAllowTestHeaders,
		LoginAttempts:     repos.loginAttemptRepo,
		BackoffPolicy:     loginbackoff.PolicyFromEnv(),
		// /auth/refresh shares the OAuth refresh-token store + access-token
		// signer so a token issued via either path rotates identically.
		RefreshTokens: svcs.oauthTokenEP.RefreshTokens,
		Auth:          svcs.authSvc,
		// 2FA: challenge/enroll endpoints. (A passkey does not exempt the
		// password path, so no webauthn dependency here.)
		MFA:       svcs.mfaSvc,
		MFATokens: svcs.mfaTokens,
		Notifier:  svcs.notifier,
		Audit:     repos.auditRepo,
	})

	// Function-runner artifact store (docs/function-runner-plan.md §8.4):
	// file:// or s3://, per FC_FUNCTIONS_ARTIFACT_STORE.
	svcs.functionArtifacts, err = artifact.FromURL(context.Background(), cfg.FunctionsArtifactStore, defaultFunctionArtifactDir)
	if err != nil {
		return nil, fmt.Errorf("function artifact store init: %w", err)
	}

	// App updates (docs/app-updates-design.md): their own content-addressed
	// store, and the keyring that signs manifests. A keyring that cannot be
	// read is logged, not fatal: the update routes then answer 500 (or 503
	// with no key at all), and the rest of the platform runs.
	svcs.appUpdateStore, err = artifact.FromURL(context.Background(), cfg.AppUpdatesStore, defaultAppUpdatesDir)
	if err != nil {
		return nil, fmt.Errorf("app update store init: %w", err)
	}
	// Payload storage (docs/payload-offload-design.md, section 4): a value
	// that does not parse, a configuration section 4 refuses, or a store URL
	// that cannot be used stops the server, like the artifact stores.
	if cfg.payloadErr != nil {
		return nil, fmt.Errorf("payload configuration: %w", cfg.payloadErr)
	}
	var payloadDB dbq.DBTX
	if pool != nil {
		payloadDB = pool
	}
	svcs.payloads, err = payloadstore.New(context.Background(), cfg.Payload, payloadDB)
	if err != nil {
		return nil, fmt.Errorf("payload store init: %w", err)
	}
	// The readers and writers of event data and job payloads (section 10):
	// the repositories are built before the services, so they are given the
	// service here, before anything serves.
	if repos != nil {
		if repos.eventRepo != nil {
			repos.eventRepo.UsePayloads(svcs.payloads)
		}
		if repos.dispatchJobRepo != nil {
			repos.dispatchJobRepo.UsePayloads(svcs.payloads)
		}
	}

	svcs.appUpdateKeys, err = appupdate.ParseKeySpec(cfg.AppUpdatesSigningKeys, cfg.AppUpdatesDefaultKeyID, nil)
	if err != nil {
		return nil, err
	}
	if svcs.appUpdateKeys.Configured() {
		if err := svcs.appUpdateKeys.Validate(context.Background()); err != nil {
			slog.Error("app updates: a signing key cannot be used; manifests will not be served", "err", err)
		}
	} else {
		slog.Info("app updates: no signing key configured (FC_APP_UPDATES_SIGNING_KEYS); the update routes answer 503")
	}

	svcs.exportSigner, err = pfs.NewExportSigner(pfs.ExportSignerConfig{
		Issuer:           cfg.JWTIssuer,
		ClassicalKeyPath: cfg.ExportSigningKeyPath,
		ClassicalKeyPEM:  cfg.ExportSigningKeyPEM,
		ClassicalKeyID:   cfg.ExportSigningKeyID,
		MLDSAKeyPath:     cfg.ExportSigningMLDSAKeyPath,
		MLDSAKeyPEM:      cfg.ExportSigningMLDSAKeyPEM,
		MLDSAKeyID:       cfg.ExportSigningMLDSAKeyID,
		PreviousJWKSPath: cfg.ExportSigningPreviousJWKSPath,
		PreviousJWKSJSON: cfg.ExportSigningPreviousJWKS,
	})
	if err != nil {
		return nil, fmt.Errorf("export signing init: %w", err)
	}
	if svcs.exportSigner != nil {
		slog.Info("export signing enabled", "hybrid", svcs.exportSigner.Hybrid())
	}

	// The platform's own tiny engine for reading a published artifact's
	// fc_describe document at publish time (plan §3, §8.2 WP4 task 2) —
	// built ONCE here, no capabilities, a small dedicated budget distinct
	// from the runner's own (internal/server/functions.go): this engine
	// only ever instantiates one no-capability instance per publish call.
	functionBudget, err := budget.New(functionDescribeMemoryLimitBytes, functionDescribeMemoryReserveBytes)
	if err != nil {
		return nil, fmt.Errorf("function describe budget init: %w", err)
	}
	functionEngine, err := engine.New(context.Background(), engine.Config{Budget: functionBudget})
	if err != nil {
		return nil, fmt.Errorf("function describe engine init: %w", err)
	}
	svcs.functionLoader = runtimes.NewLoader(functionEngine)

	if pool != nil {
		svcs.processManagerRepo = processmanager.NewRepository(pool)
		svcs.processManagerCoord = &processmanager.Coordinator{
			Repo: svcs.processManagerRepo,
			Sink: &processmanager.PlatformDispatchSink{Lifecycle: repos.dispatchJobRepo.Lifecycle()},
		}
	}

	// Promote wiring deps (WP8, plan §8.5): the repositories + runner URL
	// template SetAlias/DeleteAlias/DeleteFunction reconcile against.
	svcs.functionWiring = functionops.WiringDeps{
		Subscriptions:      repos.subscriptionRepo,
		ScheduledJobs:      repos.scheduledJobRepo,
		DispatchPools:      repos.dispatchPoolRepo,
		ServiceAccounts:    repos.serviceAccountRepo,
		Connections:        repos.connectionRepo,
		ProcessManagers:    svcs.processManagerRepo,
		RunnerURLTemplate:  cfg.FunctionsRunnerURL,
		RunnerURLByRuntime: cfg.FunctionsRunnerURLByRuntime,
	}

	// Function control-plane NOTIFY listener (docs/function-runner-plan.md
	// §8.3): fans out `NOTIFY fng_desired` to held long-polls. Built here
	// (Run is started by the caller — see run.go's PlatformHandles.
	// FunctionControlListener) so it shares this process's pool like every
	// other service; a nil pool (no database) leaves it unusable, matching
	// how the rest of buildServices behaves under FC_PLATFORM_ENABLED with
	// no DB configured.
	if pool != nil {
		svcs.functionControlListener = functioncontrol.NewListener(pool, nil)
		svcs.featureFlagWatcher = featureflag.NewWatcher(pool, nil)
	}

	// Cookie-session request guard for the authenticated group (provenance +
	// JSON-only for unsafe requests the fc_session cookie authenticates). The
	// public base URL is trusted for a proxy that rewrites Host, as for /ui.
	svcs.sessionCSRF, err = platformmw.SessionCSRF(publicOrigins(cfg.JWTIssuer))
	if err != nil {
		return nil, fmt.Errorf("session CSRF guard: %w", err)
	}

	return svcs, nil
}
