package server

import (
	"context"
	"log/slog"
	"net/http"
	"time"

	mailapi "github.com/flowcatalyst/flowcatalyst-go/internal/platform/mail/api"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	appupdatepublic "github.com/flowcatalyst/flowcatalyst-go/internal/platform/appupdate/public"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/auth/grantstore"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/client"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/cors"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/dispatchjob"
	dispatchprocessing "github.com/flowcatalyst/flowcatalyst-go/internal/platform/dispatchjob/processing"
	dispatchsettled "github.com/flowcatalyst/flowcatalyst-go/internal/platform/dispatchjob/settled"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/dispatchpool"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/fieldauth"
	passwordresetapi "github.com/flowcatalyst/flowcatalyst-go/internal/platform/passwordreset/api"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/publicapi"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/scheduler"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/serviceaccount"
	platformmw "github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/middleware"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/ratelimit"
	sdkfs "github.com/flowcatalyst/go-sdk/filesign"
	"github.com/flowcatalyst/go-sdk/usecasepgx"
)

// registerPublicRoutes mounts everything that must live OUTSIDE the
// bearer-token middleware: the SPA login surface, pre-sign-in read-only
// endpoints, the password-reset flow, and the whole OAuth/OIDC provider
// surface (/oauth/* plus the /.well-known documents).
func registerPublicRoutes(r chi.Router, cfg EnvCfg, pool *pgxpool.Pool, uow *usecasepgx.UnitOfWork, repos *repoSet, svcs *serviceSet) {
	// Public auth surface: SPA login + cookie acquisition. MUST live
	// outside the bearer-token middleware below — a stale fc_session
	// cookie from a previous run would otherwise 401 the request before
	// the SPA could re-authenticate.
	svcs.loginEP.RegisterPublicRoutes(r)

	// The mail providers' callbacks (docs/mail-spec.md section 8): authenticated by the provider's
	// signature, so outside the bearer-token middleware.
	if svcs.mail != nil {
		mailapi.MountCallbacks(r, svcs.mail, platformmw.CorrelationID)
	}

	// Public read-only endpoints the SPA hits before sign-in
	// (login-theme branding, platform feature flags). Mounted outside
	// the auth middleware for the same reason as the login surface.
	// The client resolver turns the ?client=<identifier> branding hint
	// (passed through /oauth/authorize) into the client whose theme
	// overrides the platform one.
	publicapi.New(repos.platformConfigRepo).
		WithIngestion(cfg.IngestionEnabled).
		WithClientResolver(func(ctx context.Context, identifier string) (string, error) {
			c, err := repos.clientRepo.FindByIdentifier(ctx, identifier)
			if err != nil || c == nil {
				return "", err
			}
			return string(c.ID), nil
		}).
		RegisterRoutes(r)

	// Unauthenticated password-reset flow (request/validate/confirm). Public
	// like /auth/login. Email is delivered via the SMTP_* env (SendGrid in
	// prod); when SMTP isn't configured the message is logged instead. Delivery
	// is best-effort — a send failure never fails the request.
	// emailSvc is the shared mailer constructed with the 2FA services.
	//
	// Every route here takes the credential guard (login CSRF): confirm sets
	// a password and an INVITE confirm signs the browser in; the two request
	// routes mint tokens and send mail. GET validate is a safe method.
	passwordresetapi.RegisterRoutes(r.With(svcs.credentialCSRF), &passwordresetapi.State{
		RateLimit:         svcs.rlStore,
		RateLimitPolicies: svcs.rlPolicies,
		Principals:        repos.principalRepo,
		PortalIdentities:  repos.portalIdentityRepo,
		Tokens:            repos.resetTokenRepo,
		UoW:               uow,
		ExternalBaseURL:   cfg.JWTIssuer,
		Emailer:           passwordresetapi.NewEmailer(svcs.emailSvc, repos.platformConfigRepo),
		// Post-reset hygiene: refresh tokens minted under the old
		// credential are revoked (matches change-password).
		RefreshTokens: grantstore.NewRefreshTokenRepository(pool),
		// 2FA hand-off: clear-on-reset_2fa, revoke remembered devices, and
		// return enrollment_required when the domain compels a second factor.
		MFA:       svcs.mfaSvc,
		MFATokens: svcs.mfaTokens,
		Policy:    svcs.twofaPolicy,
		Notifier:  svcs.notifier,
		// A registered passkey is a strong factor alongside TOTP: such a user's
		// link is confirmed with a passkey assertion.
		Passkeys: passwordresetapi.WebAuthnFactor{Service: svcs.webauthnService, UoW: uow},
		// Phase 8: a self-service reset with no strong factor queues for
		// client-admin approval and notifies them, instead of issuing a token
		// (FC_PASSWORD_RESET_REQUIRE_STRONG_FACTOR, opt-in, default off).
		Approvals:                   repos.resetApprovalRepo,
		ClientAdmins:                repos.principalRepo,
		RequireStrongFactorForReset: cfg.PasswordResetRequireStrongFactor,
		// Create-your-password sign-in: a completed INVITE confirm mints the
		// same fc_session cookie completeLogin does. Same provider + secure
		// flag as svcs.loginEP (see wire_services.go) — deliberately kept in
		// lockstep.
		Sessions:     svcs.authProvider,
		CookieSecure: !cfg.AuthAllowTestHeaders,
	})

	// Field-worker device protocol (/field/*): authenticated by the DPoP proof
	// and PIN, never by the platform bearer middleware, behind a per-IP governor.
	// A page on an origin of the platform's CORS origins table (the console's
	// CORS Origins page) may call it from a browser: the same table and rule
	// as the push gateway's /api/push/*, with the protocol's own methods and
	// headers (fieldauth.CORSRule), never with credentials. The CORS rule is
	// outermost, so a governor 429 still carries it and the page can read its
	// Retry-After.
	fieldGov := ratelimit.NewGovernor(ratelimit.FieldGovernorFromEnv())
	fieldCORS := cors.Middleware(cors.NewOrigins(repos.corsRepo, nil), fieldauth.CORSRule)
	(&fieldauth.State{
		Ops: newFieldOps(repos), UoW: uow, Auth: svcs.authSvc, BaseURL: cfg.JWTIssuer,
		RateLimit: svcs.rlStore, Limits: svcs.rlPolicies,
		Photos: svcs.fieldPhotos, PhotosDisabled: !cfg.FieldPhotos,
	}).Mount(r, fieldCORS, platformmw.CorrelationID, ratelimit.GovernorMiddleware(fieldGov, "Too many requests"))

	// Expo Updates protocol (/app-updates/*, docs/app-updates-design.md): the
	// manifest and asset routes phones call before anyone signs in. Integrity
	// comes from the manifest's signature; each route has its own per-IP
	// governor (a manifest is small and rare per phone, an update is many
	// assets). No CORS: the callers are native clients.
	// The install page and binary download of an install link (section 14)
	// are as public, each with its own governor.
	manifestGov := ratelimit.NewGovernor(ratelimit.AppUpdatesManifestGovernorFromEnv())
	assetGov := ratelimit.NewGovernor(ratelimit.AppUpdatesAssetGovernorFromEnv())
	installGov := ratelimit.NewGovernor(ratelimit.AppUpdatesInstallGovernorFromEnv())
	downloadGov := ratelimit.NewGovernor(ratelimit.AppUpdatesDownloadGovernorFromEnv())
	governed := func(g *ratelimit.Governor) []func(http.Handler) http.Handler {
		return []func(http.Handler) http.Handler{platformmw.CorrelationID, ratelimit.GovernorMiddleware(g, "Too many requests")}
	}
	(&appupdatepublic.Server{
		Repo: repos.appUpdateRepo, Store: svcs.appUpdateStore, Keys: svcs.appUpdateKeys, AssetBase: cfg.AppUpdatesAssetBaseURL,
		Links: repos.appInstallLinkRepo, InstallBase: cfg.AppUpdatesInstallBase(),
	}).Mount(r, appupdatepublic.Middlewares{
		Manifest: governed(manifestGov), Asset: governed(assetGov), Install: governed(installGov), Download: governed(downloadGov),
	})

	// The OAuth/OIDC provider surface is mounted OUTSIDE the bearer-token
	// middleware in its entirety. These endpoints ARE the authentication
	// system; putting them behind the platform's API-credential middleware
	// gains nothing and actively breaks callers:
	//
	//   - Every one of them authenticates its own caller — client_secret
	//     basic/post on token/introspect/revoke, the access token itself on
	//     userinfo — or is unauthenticated by design (discovery, JWKS). None
	//     reads the AuthContext, so the middleware contributes no protection.
	//   - Authenticator hard-fails an explicit Authorization: Bearer it won't
	//     accept, before the handler runs. That 401s the RFC-mandated call
	//     shape: /oauth/userinfo is invoked WITH the access token as a bearer,
	//     and an ordinary (non-APIAccess) OIDC client holds a token_use=identity
	//     token, which the middleware rejects outright. Same foot-gun for a
	//     refresh_token call that leaves a stale bearer attached, or a JWKS
	//     fetch from a client that blanket-attaches credentials.
	//
	// /oauth/authorize additionally needs this placement because an absent or
	// expired session must redirect to login rather than 401; it validates the
	// session cookie itself.
	//
	// CorrelationID is applied here so these routes keep the X-Correlation-ID
	// echo they had inside the auth group; only Authenticator is dropped.
	r.Group(func(r chi.Router) {
		r.Use(platformmw.CorrelationID)

		svcs.oauthTokenEP.RegisterAuthorizeRoutes(r.With(ratelimit.IPLimitMiddleware(svcs.rlStore, ratelimit.BucketOAuthAuthorizeIP, svcs.rlPolicies.OAuthAuthorizeIP)))
		svcs.oauthTokenEP.RegisterTokenRoutes(r.With(
			ratelimit.GovernorMiddleware(svcs.oauthTokenIPGov, "rate limit exceeded for this IP"),
			ratelimit.IPLimitMiddleware(svcs.rlStore, ratelimit.BucketOAuthTokenIP, svcs.rlPolicies.OAuthTokenIP),
		))
		svcs.oauthTokenEP.RegisterIntrospectRoutes(r.With(ratelimit.OptInIPLimitMiddleware(svcs.rlStore, ratelimit.BucketOAuthIntrospectIP, svcs.rlPolicies.OAuthIntrospectIP)))
		svcs.oauthTokenEP.RegisterRevokeRoutes(r.With(ratelimit.OptInIPLimitMiddleware(svcs.rlStore, ratelimit.BucketOAuthRevokeIP, svcs.rlPolicies.OAuthRevokeIP)))
		svcs.oauthTokenEP.RegisterUserinfoRoutes(r)
		svcs.oauthTokenEP.RegisterDiscoveryRoutes(r)
		if svcs.exportSigner != nil {
			h := svcs.exportSigner.JWKSHandler()
			r.Method(http.MethodGet, sdkfs.WellKnownKeysPath, h)
			r.Method(http.MethodHead, sdkfs.WellKnownKeysPath, h)
		}
	})

	// POST /api/dispatch/process — the message router's delivery callback.
	// MUST be outside the bearer middleware: the router authenticates with the
	// scheduler's HMAC job token (verified inside the handler), not a platform
	// JWT. Skipped only when the dispatch-auth secret can't be derived (no
	// FLOWCATALYST_APP_KEY) — same fail-closed condition as StartScheduler.
	if verifier, err := newDispatchAuthVerifier(); err == nil {
		procHandler := dispatchprocessing.New(repos.dispatchJobRepo, verifier).
			WithDeliveryCredsResolver(dispatchDeliveryCredsResolver(repos)).
			// clientCode in the envelope + the X-FlowCatalyst-Client header
			// (docs/spec/webhook-client-code.md). A dedicated cache, not the
			// scheduler's PoolCodeResolver: that resolver is constructed
			// inside StartScheduler (internal/server/subsystems.go), a
			// separate goroutine with its own fail-closed startup gate, and
			// carries pool-code baggage this endpoint has no use for.
			// Same TTL policy as dispatchDeliveryCredsResolver's SA cache
			// above; see client.NewCachedIdentifierResolver for the
			// permanent-hit/bounded-miss policy.
			WithClientCodeResolver(client.NewCachedIdentifierResolver(repos.clientRepo, time.Minute)).
			// A job of a SUSPENDED or ARCHIVED pool already on the queue is
			// handed back to PENDING, undelivered (the scheduler holds the
			// rest, on its PausedCacheTTL). Refreshed every 5s: one small read.
			WithPoolHeldResolver(dispatchpool.NewHeldPoolCache(repos.dispatchPoolRepo, 5*time.Second).IsHeld).
			// A job of a function's subscription goes to the platform's own
			// runner and is delivered through the internal delivery policy.
			WithFunctionTargetResolver(dispatchprocessing.NewFunctionTargetResolver(repos.subscriptionRepo.FindByID))
		if pool != nil {
			pausedCache := scheduler.NewPausedConnectionCache(pool, 5*time.Second)
			procHandler = procHandler.WithConnectionPausedResolver(func(ctx context.Context, subscriptionID string) (bool, error) {
				paused, err := pausedCache.PausedSubscriptionIDs(ctx)
				if err != nil {
					return false, err
				}
				_, ok := paused[subscriptionID]
				return ok, nil
			})
		}
		procHandler.Mount(r)

		// POST /api/dispatch/settled — the router→platform settled-message
		// hook (A-01). Same placement and the same reason as /process above:
		// outside the bearer middleware, authenticated per job by the
		// scheduler's HMAC token the router already holds. Without this the
		// router ACKs a failed group's untried siblings and nothing marks
		// them, so they strand at QUEUED/PROCESSING forever.
		dispatchsettled.New(repos.dispatchJobRepo, verifier).Mount(r)
	} else {
		slog.Warn("dispatch-processing callback not mounted: cannot derive dispatch-auth secret", "err", err)
	}
}

// dispatchPlanner is the "sign" action's planner (the API's and the /ui
// page's): it builds a delivery exactly as /api/dispatch/process would (same
// resolvers), minus the send — no verifier needed.
func dispatchPlanner(repos *repoSet) func(ctx context.Context, job *dispatchjob.DispatchJob) (*dispatchprocessing.DeliveryPlan, error) {
	return dispatchprocessing.New(repos.dispatchJobRepo, nil).
		WithDeliveryCredsResolver(dispatchDeliveryCredsResolver(repos)).
		WithClientCodeResolver(client.NewCachedIdentifierResolver(repos.clientRepo, time.Minute)).
		Plan
}

// deliveryConfigTTL / deliveryConfigCacheMax bound the memo over the
// subscription, connection and application lookups of the delivery
// credentials resolver.
const (
	deliveryConfigTTL      = time.Minute
	deliveryConfigCacheMax = 4096
)

// dispatchDeliveryCredsResolver wires newDeliveryCredsResolver (see its doc
// for the resolution order) to the repositories. Every lookup is memoised for
// 60s: the two credential lookups, and the subscription, connection and
// application hops in front of them. For an operator that means a changed
// subscription connection or service-account override, or a connection's
// changed service account, takes up to a minute to affect signing — as a
// rotated secret already does. Each call of this function builds its own
// caches (the delivery handler and the "sign" preview planner each have one),
// so the preview can lag a delivery by up to a minute after a change, as it
// already can for secrets.
func dispatchDeliveryCredsResolver(repos *repoSet) dispatchprocessing.DeliveryCredsResolver {
	return newDeliveryCredsResolver(deliveryCredsDeps{
		subscription:       cachedLookup(deliveryConfigTTL, deliveryConfigCacheMax, repos.subscriptionRepo.FindByID),
		connection:         cachedLookup(deliveryConfigTTL, deliveryConfigCacheMax, repos.connectionRepo.FindByID),
		application:        cachedLookup(deliveryConfigTTL, deliveryConfigCacheMax, repos.applicationRepo.FindByCode),
		byServiceAccountID: serviceaccount.NewCachedOutboundCredsByIDResolver(repos.serviceAccountRepo, time.Minute),
		byApplicationID:    serviceaccount.NewCachedOutboundCredsResolver(repos.serviceAccountRepo, time.Minute),
	})
}
