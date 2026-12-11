package server

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	mailapi "github.com/flowcatalyst/flowcatalyst-go/internal/platform/mail/api"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humachi"
	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	fncontrol "github.com/flowcatalyst/flowcatalyst-go/internal/functions/control"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/appdocs"
	applicationapi "github.com/flowcatalyst/flowcatalyst-go/internal/platform/application/api"
	appupdateapi "github.com/flowcatalyst/flowcatalyst-go/internal/platform/appupdate/api"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/appusers"
	auditapi "github.com/flowcatalyst/flowcatalyst-go/internal/platform/audit/api"
	authapi "github.com/flowcatalyst/flowcatalyst-go/internal/platform/auth/api"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/auth/bridge"
	clientselectionapi "github.com/flowcatalyst/flowcatalyst-go/internal/platform/auth/clientselection"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/auth/grantstore"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/auth/login"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/auth/loginbackoff"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/client"
	clientapi "github.com/flowcatalyst/flowcatalyst-go/internal/platform/client/api"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/clientlifecycle"
	clientlifecycleapi "github.com/flowcatalyst/flowcatalyst-go/internal/platform/clientlifecycle/api"
	connectionapi "github.com/flowcatalyst/flowcatalyst-go/internal/platform/connection/api"
	corsapi "github.com/flowcatalyst/flowcatalyst-go/internal/platform/cors/api"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/dispatch"
	dispatchjobapi "github.com/flowcatalyst/flowcatalyst-go/internal/platform/dispatchjob/api"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/dispatchjobdescriptor"
	dispatchjobdescriptorapi "github.com/flowcatalyst/flowcatalyst-go/internal/platform/dispatchjobdescriptor/api"
	dispatchpoolapi "github.com/flowcatalyst/flowcatalyst-go/internal/platform/dispatchpool/api"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/docsapi"
	emaildomainapi "github.com/flowcatalyst/flowcatalyst-go/internal/platform/emaildomainmapping/api"
	eventapi "github.com/flowcatalyst/flowcatalyst-go/internal/platform/event/api"
	eventtypeapi "github.com/flowcatalyst/flowcatalyst-go/internal/platform/eventtype/api"
	featureflagapi "github.com/flowcatalyst/flowcatalyst-go/internal/platform/featureflag/api"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/fieldauth"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/fieldidentity"
	fieldidentityapi "github.com/flowcatalyst/flowcatalyst-go/internal/platform/fieldidentity/api"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/fieldidentity/attestation"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/fieldidentity/pin"
	functionapi "github.com/flowcatalyst/flowcatalyst-go/internal/platform/function/api"
	functioncontrol "github.com/flowcatalyst/flowcatalyst-go/internal/platform/function/control"
	functionops "github.com/flowcatalyst/flowcatalyst-go/internal/platform/function/operations"
	functiondomainapi "github.com/flowcatalyst/flowcatalyst-go/internal/platform/functiondomain/api"
	identityproviderapi "github.com/flowcatalyst/flowcatalyst-go/internal/platform/identityprovider/api"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/ingestion"
	ingestionapi "github.com/flowcatalyst/flowcatalyst-go/internal/platform/ingestion/api"
	ingestionruntimeapi "github.com/flowcatalyst/flowcatalyst-go/internal/platform/ingestion/runtimeapi"
	loginattemptapi "github.com/flowcatalyst/flowcatalyst-go/internal/platform/loginattempt/api"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/mailtype"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/meter"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/oauthresource"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/openapispecs"
	passwordresetapi "github.com/flowcatalyst/flowcatalyst-go/internal/platform/passwordreset/api"
	platformconfigapi "github.com/flowcatalyst/flowcatalyst-go/internal/platform/platformconfig/api"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/portalauth"
	portalusersapi "github.com/flowcatalyst/flowcatalyst-go/internal/platform/portalidentity/api"
	principalapi "github.com/flowcatalyst/flowcatalyst-go/internal/platform/principal/api"
	processapi "github.com/flowcatalyst/flowcatalyst-go/internal/platform/process/api"
	processmanagerapi "github.com/flowcatalyst/flowcatalyst-go/internal/platform/processmanager/api"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/pushgw"
	resetapprovalapi "github.com/flowcatalyst/flowcatalyst-go/internal/platform/resetapproval/api"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/role"
	roleapi "github.com/flowcatalyst/flowcatalyst-go/internal/platform/role/api"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/scheduledjob"
	scheduledjobapi "github.com/flowcatalyst/flowcatalyst-go/internal/platform/scheduledjob/api"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/sdksync"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/searchkey"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/serviceaccount"
	serviceaccountapi "github.com/flowcatalyst/flowcatalyst-go/internal/platform/serviceaccount/api"
	serviceaccountops "github.com/flowcatalyst/flowcatalyst-go/internal/platform/serviceaccount/operations"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/apiroute"
	bff "github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/bff"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/encryption"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/httpcompat"
	meapi "github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/me"
	platformmw "github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/middleware"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/ratelimit"
	sdkapi "github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/sdk"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/streamdispatch"
	subscriptionapi "github.com/flowcatalyst/flowcatalyst-go/internal/platform/subscription/api"
	subscriptionops "github.com/flowcatalyst/flowcatalyst-go/internal/platform/subscription/operations"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/usage"
	usageapi "github.com/flowcatalyst/flowcatalyst-go/internal/platform/usage/api"
	webauthnapi "github.com/flowcatalyst/flowcatalyst-go/internal/platform/webauthn/api"
	"github.com/flowcatalyst/go-sdk/usecasepgx"
)

// registerPlatformAPI wires the authenticated platform surface: a chi
// Group carrying the CorrelationID + Authenticator middleware, the huma
// API every aggregate registers against, and the chi-mounted BFF/SDK/me
// endpoints. Returns the huma API so the unauthenticated spec/docs
// handlers (mounted on the parent router by registerSpecRoutes) can
// serve the generated OpenAPI document.
//
// Wrap the platform routes in a chi Group so the middleware applies
// only to platform routes, not to whatever surrounding routes the
// caller (fcdev, fc-server) registered around us (e.g. /health).
// chi requires middleware to be defined before any routes on a given
// mux; the Group creates its own scope so that ordering rule is
// satisfied locally regardless of caller ordering.
func registerPlatformAPI(r chi.Router, cfg EnvCfg, pool *pgxpool.Pool, uow *usecasepgx.UnitOfWork, repos *repoSet, svcs *serviceSet, dispatchSettings dispatch.Settings) huma.API {
	// humaAPI is assigned inside the auth Group below so its routes
	// inherit chi auth middleware. Captured at function scope so the
	// spec/docs handlers (mounted on the parent router OUTSIDE the
	// Group, so they remain unauthenticated for tooling — oasdiff,
	// hey-api codegen, the Hey-API frontend client) can access it.
	var humaAPI huma.API

	// Admin-triggered reset (POST /api/principals/{id}/send-password-reset)
	// shares the public flow's token repo + mailer.
	principalResetEmailer := passwordresetapi.NewPrincipalEmailer(repos.resetTokenRepo, cfg.JWTIssuer, svcs.emailSvc, repos.platformConfigRepo)

	r.Group(func(r chi.Router) {
		r.Use(platformmw.CorrelationID)
		r.Use(platformmw.Authenticator(platformmw.AuthConfig{
			Provider:         svcs.authProvider,
			AllowTestHeaders: cfg.AuthAllowTestHeaders,
			StepUpMaxAge:     cfg.stepUpMaxAge(),
		}))
		// An unsafe request the fc_session cookie authenticated must come
		// from this origin and carry JSON (platformmw.SessionCSRF); bearer
		// callers are not affected. Before the profile gate, so a refused
		// request gets the same answer whatever the caller's roles.
		r.Use(svcs.sessionCSRF)
		// Passkey sign-in is public and mints the fc_session cookie like
		// /auth/login, so it takes the same login-CSRF guard. The huma routes
		// cannot carry chi middleware one by one, hence the path match.
		r.Use(forPaths(svcs.credentialCSRF,
			"/auth/webauthn/authenticate/begin", "/auth/webauthn/authenticate/complete"))
		// A USER with no platform role reaches only their own profile
		// (/auth/*, GET /api/me) — see ProfileOnlyWithoutRole.
		r.Use(platformmw.ProfileOnlyWithoutRole)
		// /auth/me — needs the AuthContext, so mounted INSIDE the auth
		// group. /auth/check-domain + /auth/login + /auth/logout are
		// public (see registerPublicRoutes).
		svcs.loginEP.RegisterAuthenticatedRoutes(r)

		// huma API shared by every aggregate's Register call. Routes
		// register against this; the chi router scope above gives them
		// the same middleware (CorrelationID + Authenticator) as the
		// remaining chi handlers. OpenAPIPath/DocsPath cleared so huma
		// doesn't auto-mount inside the auth Group — we serve the spec
		// from the parent router (registerSpecRoutes).
		humaCfg := apiroute.PlatformAPIConfig("FlowCatalyst Platform API", "dev")
		humaCfg.OpenAPIPath = ""
		humaCfg.DocsPath = ""
		// No /schemas route. This does NOT drop huma's "$schema" field: the
		// link transformer comes from a create hook in huma.DefaultConfig,
		// so responses still carry "$schema" (pointing at the issuer) and the
		// spec still declares it on every response schema (217 in
		// api/openapi.lock.json, read-only in the generated SDK types).
		// Removing the hook would change the lock and every generated SDK, so
		// it is left (docs/platform-bug-fixes.md, F16 follow-up).
		humaCfg.SchemasPath = ""
		humaAPI = humachi.New(r, humaCfg)

		// ── api.State + RegisterRoutes per subdomain ───────────────────
		clientapi.Register(humaAPI, &clientapi.State{
			Repo:          repos.clientRepo,
			Applications:  repos.applicationRepo,
			ClientConfigs: repos.applicationClientConfigRepo,
			UoW:           uow,
		})

		roleapi.Register(humaAPI, &roleapi.State{
			Repo:        repos.roleRepo,
			Permissions: role.NewPermissionRepo(pool),
			Apps:        repos.applicationRepo,
			UoW:         uow,
		})

		applicationapi.Register(humaAPI, &applicationapi.State{
			Repo:              repos.applicationRepo,
			ClientConfigRepo:  repos.applicationClientConfigRepo,
			ClientRepo:        repos.clientRepo,
			Principals:        repos.principalRepo,
			Roles:             repos.roleRepo,
			ServiceAccounts:   repos.serviceAccountRepo,
			OAuthClients:      repos.authRepo.OAuthClients,
			Ingestions:        ingestion.NewRepository(pool),
			UoW:               uow,
			CredentialPublish: cfg.CredentialPublish,
		})

		// The clients an application has an entitlement row for, with their
		// state, for its service account (docs/client-lifecycle-spec.md).
		// The offboardings: an operator's announce, list and cancel, and the
		// application's claim and report (sections 5 to 7).
		clientlifecycleapi.Register(humaAPI, &clientlifecycleapi.State{
			Apps:         repos.applicationRepo,
			States:       clientlifecycle.NewReader(pool),
			Clients:      repos.clientRepo,
			Offboardings: clientlifecycle.NewOffboardingRepository(pool),
			UoW:          uow,
			MinNotice:    time.Duration(cfg.ClientOffboardingMinNoticeDays) * 24 * time.Hour,
		})

		principalapi.Register(humaAPI, principalAPIState(cfg, repos, svcs, uow))

		// An application's own users and invitations, as its service account (F20).
		appusers.Register(humaAPI, &appusers.State{
			Repo:              repos.appUsersRepo,
			Principals:        repos.principalRepo,
			Roles:             repos.roleRepo,
			Apps:              repos.applicationRepo,
			ClientConfigs:     repos.applicationClientConfigRepo,
			Clients:           repos.clientRepo,
			Mappings:          repos.edmRepo,
			IdentityProviders: repos.idpRepo,
			UoW:               uow,
			Invites:           principalResetEmailer,
		})

		portalusersapi.Register(humaAPI, &portalusersapi.State{
			Identities:   repos.portalIdentityRepo,
			Apps:         repos.portalAppRepo,
			Clients:      repos.clientRepo,
			OAuthClients: repos.authRepo.OAuthClients,
			UoW:          uow,
			Invites:      principalResetEmailer,
			IdPs:         repos.idpRepo,
		})

		// Field-worker identity admin surface. The PIN pepper derives from
		// FLOWCATALYST_APP_KEY; without it the Hasher is nil and every PIN
		// operation fails closed (503 FIELD_IDENTITY_UNCONFIGURED).
		fieldidentityapi.Register(humaAPI, &fieldidentityapi.State{
			Ops:      newFieldOps(repos),
			UoW:      uow,
			BaseURL:  cfg.JWTIssuer,
			Verifier: fieldauth.TokenVerifier{Auth: svcs.authSvc},
			// Photos: the processor bounds decodes; FC_FIELD_PHOTOS=off turns
			// the routes off platform-wide.
			Photos:         svcs.fieldPhotos,
			PhotosDisabled: !cfg.FieldPhotos,
		})

		// Phase 8: lost-device reset approval queue (client-admin gated).
		resetapprovalapi.Register(humaAPI, &resetapprovalapi.State{
			Approvals:  repos.resetApprovalRepo,
			Principals: repos.principalRepo,
			Sender:     principalResetEmailer,
		})

		serviceaccountapi.Register(humaAPI, &serviceaccountapi.State{
			Repo:         repos.serviceAccountRepo,
			Principals:   repos.principalRepo,
			OAuthClients: repos.authRepo.OAuthClients,
			Clients:      repos.clientRepo,
			Grants:       repos.principalGrantRepo,
			Roles:        repos.roleRepo,
			UoW:          uow,
			// Admin token mint (POST /{id}/token) reuses the exact
			// client_credentials mint machinery.
			Auth:               svcs.authSvc,
			FlattenPermissions: svcs.oauthTokenEP.FlattenPermissions,
			Audit:              repos.auditRepo,
			CredentialPublish:  cfg.CredentialPublish,
			Publications:       repos.credentialPublishRepo,
			Apps:               repos.applicationRepo,
		})

		authapi.Register(humaAPI, &authapi.State{
			Repo:              repos.authRepo,
			Roles:             repos.roleRepo,
			Applications:      repos.applicationRepo,
			PortalApps:        repos.portalAppRepo,
			UoW:               uow,
			Enc:               svcs.encSvc,
			CredentialPublish: cfg.CredentialPublish,
			Publications:      repos.credentialPublishRepo,
			SigningAlgs:       cfg.SigningAlgs(),
		})

		// OAuth provider routes (all hand-rolled: authservice + encryption)
		// are NOT registered here — the whole /oauth + /.well-known surface
		// lives outside this auth group, in registerPublicRoutes. See the
		// rationale there.

		// OIDC bridge — POST /auth/check-domain, GET /auth/oidc/login,
		// GET /auth/oidc/callback. The bridge resolves the external IDP
		// for an email's domain, drives the redirect dance, and on
		// callback either uses the existing FlowCatalyst Principal or
		// auto-provisions one via the EmailDomainMapping that drove the
		// login. The default SessionWriter just emits JSON; we override
		// here to mint a session-cookie JWT (same path as /auth/login)
		// so a successful SSO round-trip produces a usable browser
		// session.
		// Field-level encryption (FLOWCATALYST_APP_KEY) — nil-safe; the
		// bridge will surface a clear error if a confidential OIDC config
		// needs a secret and the key isn't set. Reuse the service wired in
		// wire_services rather than re-reading the environment: that read is
		// fatal on a malformed key, and this one silently discarded the error
		// (owner ruling 2026-09-08 — a key that cannot decrypt is worse than
		// no key, so it must never be swallowed).
		bridgeClient := bridge.NewBridge(repos.edmRepo, repos.idpRepo, svcs.encSvc)
		// FEDERATED providers authenticate with an assertion signed by the
		// platform key (the one /.well-known/jwks.json publishes).
		bridgeClient.SetAssertionSigner(svcs.authSvc)
		// Issuer-pin migration path (docs/oidc-security-audit.md §1): name
		// every multi-tenant provider whose stored pattern does not pin the
		// tenant. Best-effort, never fails the boot.
		bridge.WarnBroadIssuerPatterns(context.Background(), repos.idpRepo)
		bridge.WarnIdPsWithoutEmailDomains(context.Background(), repos.idpRepo)
		bridge.WarnRoleSyncWithoutAllowList(context.Background(), repos.idpRepo)
		bridge.WarnFederatedWithoutPublicIssuer(context.Background(), repos.idpRepo, cfg.JWTIssuer)
		loginStateRepo := bridge.NewLoginStateRepo(pool)
		bridgeLoginEP := bridge.NewLoginEndpoint(bridgeClient, loginStateRepo, repos.principalRepo, repos.edmRepo,
			repos.roleRepo, repos.authRepo.IdpRoleMappings, uow, repos.authRepo.OAuthClients)
		// Pin the OIDC callback URL to the configured public base instead of
		// deriving it from forwardable X-Forwarded-Proto/Host headers, and
		// give the logout cookie-clear the same Secure attribute the
		// SessionWriter sets below.
		bridgeLoginEP.ExternalBaseURL = cfg.JWTIssuer
		bridgeLoginEP.CookieSecure = !cfg.AuthAllowTestHeaders
		bridgeLoginEP.OnSignOut = svcs.onSignOut
		bridgeLoginEP.SessionEnder = svcs.authProvider
		bridgeLoginEP.RejectUnverifiedEmail = cfg.OIDCRejectUnverifiedEmail
		// SSO logins record USER_LOGIN attempts the same way password/passkey
		// logins do (docs/spec/sso-login-attempts.md), sharing the same
		// backoff-feeding table.
		bridgeLoginEP.LoginAttempts = repos.loginAttemptRepo
		bridgeLoginEP.SessionWriter = func(w http.ResponseWriter, r *http.Request, principalID, returnURL string) {
			// Rotation: end any prior browser session carried on the request
			// before minting its replacement.
			platformmw.EndRequestSessions(r, svcs.authProvider)
			token, err := svcs.authProvider.MintSessionToken(r.Context(), principalID, login.SessionTTL)
			if err != nil {
				http.Error(w, "session mint failed: "+err.Error(), http.StatusInternalServerError)
				return
			}
			http.SetCookie(w, platformmw.SessionCookie(token, !cfg.AuthAllowTestHeaders, login.SessionTTL, false))
			if returnURL != "" {
				http.Redirect(w, r, returnURL, http.StatusFound)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]string{"principalId": principalID})
		}
		// Per-IP rate limit on the public OIDC bridge routes (login start +
		// callback + session/end) — blunts authorization-code probing / DoS
		// without impeding a real interactive login.
		// Portal identity plane (docs/portal-identity-plan.md Phase 2.5 v2):
		// /portal/authorize + check-domain + password login live in
		// portalauth; the bridge serves the portal SSO start and callback
		// sink through the shared machinery.
		portalFlowRepo := portalauth.NewFlowRepo(pool)
		portalAuthState := &portalauth.State{
			OAuthClients:      repos.authRepo.OAuthClients,
			Identities:        repos.portalIdentityRepo,
			Apps:              repos.portalAppRepo,
			IdPs:              repos.idpRepo,
			Flows:             portalFlowRepo,
			AuthCodes:         grantstore.NewAuthorizationCodeRepository(pool),
			PasswordReset:     principalResetEmailer,
			RateLimit:         svcs.rlStore,
			RateLimitPolicies: svcs.rlPolicies,
			Issuer:            cfg.JWTIssuer,
		}
		bridgeLoginEP.Portal = &bridge.PortalBridge{
			Flows:      portalFlowRepo,
			Identities: repos.portalIdentityRepo,
			Clients:    repos.clientRepo,
			Apps:       repos.portalAppRepo,
			IssueCode:  portalAuthState.IssueCode,
			Issuer:     cfg.JWTIssuer,
		}
		oidcGov := ratelimit.NewGovernor(ratelimit.OIDCBridgeGovernorFromEnv())
		r.Group(func(g chi.Router) {
			g.Use(ratelimit.GovernorMiddleware(oidcGov, "Too many authentication requests"))
			bridgeLoginEP.RegisterRoutes(g)
			bridgeLoginEP.RegisterPortalRoutes(g)
			// Portal password login and reset: the login-CSRF guard, as on
			// the platform plane (GET /portal/authorize is a safe method).
			portalAuthState.RegisterRoutes(g.With(svcs.credentialCSRF))
		})

		corsapi.Register(humaAPI, &corsapi.State{
			Repo: repos.corsRepo,
			UoW:  uow,
		})

		connectionapi.Register(humaAPI, &connectionapi.State{
			Repo:     repos.connectionRepo,
			Apps:     repos.applicationRepo,
			Subs:     repos.subscriptionRepo,
			Accounts: repos.serviceAccountRepo,
			UoW:      uow,
		})

		// Ingestions (docs/ingestion-design.md): mounted only when
		// FC_INGESTION_ENABLED is on, so off they answer 404.
		if cfg.IngestionEnabled {
			ingestionapi.Register(humaAPI, &ingestionapi.State{
				Repo: ingestion.NewRepository(pool).WithLease(cfg.IngestionLease),
				Resolver: ingestion.NewResolver(repos.applicationRepo, repos.clientRepo,
					repos.dispatchPoolRepo, repos.connectionRepo, repos.serviceAccountRepo, repos.eventTypeRepo, nil),
				Apps:    repos.applicationRepo,
				Clients: repos.clientRepo,
				Audit:   repos.auditRepo,
				UoW:     uow,
				Configs: repos.platformConfigRepo,
				// Sets keep what each apply was given beside the function artifacts.
				SetArchive: svcs.functionArtifacts,
				Lease:      cfg.IngestionLease,
			})
			ingestionruntimeapi.Register(humaAPI, &ingestionruntimeapi.State{
				Repo:   ingestion.NewRepository(pool).WithLease(cfg.IngestionLease),
				Jobs:   repos.dispatchJobRepo,
				Events: repos.eventRepo,
				Resolver: ingestion.NewResolver(repos.applicationRepo, repos.clientRepo,
					repos.dispatchPoolRepo, repos.connectionRepo, repos.serviceAccountRepo, repos.eventTypeRepo, nil),
				Connections: repos.connectionRepo,
				Config:      platformConfigService(repos, uow),
				// Refused secret fetches are audited; successful ones are
				// security telemetry (owner ruling 2026-10-25).
				Audit: repos.auditRepo,
				Lease: cfg.IngestionLease,
			})
		}

		subscriptionapi.Register(humaAPI, &subscriptionapi.State{
			Repo: repos.subscriptionRepo,
			Creds: subscriptionops.CredentialRepos{
				Accounts: repos.serviceAccountRepo, Connections: repos.connectionRepo, Apps: repos.applicationRepo,
			},
			UoW: uow,
		})

		dispatchpoolapi.Register(humaAPI, &dispatchpoolapi.State{
			Repo: repos.dispatchPoolRepo,
			UoW:  uow,
		})

		dispatchjobdescriptorapi.Register(humaAPI, &dispatchjobdescriptorapi.State{
			Repo: repos.dispatchJobDescriptorRepo,
			UoW:  uow,
			Apps: repos.applicationRepo,
		})

		eventtypeapi.Register(humaAPI, &eventtypeapi.State{
			Repo: repos.eventTypeRepo,
			UoW:  uow,
			Apps: repos.applicationRepo,
		})

		functionapi.Register(humaAPI, &functionapi.State{
			Repo:      repos.functionRepo,
			Apps:      repos.applicationRepo,
			UoW:       uow,
			Artifacts: svcs.functionArtifacts,
			Loader:    svcs.functionLoader,
			Wiring:    svcs.functionWiring,
			Targets: functionops.DescribeTargets{
				Connections: repos.connectionRepo, Accounts: repos.serviceAccountRepo, Pools: repos.dispatchPoolRepo,
			},
			Domains: repos.functionDomainRepo,
			// FC_FUNCTIONS_KEEP_VERSIONS.
			KeepVersions: cfg.FunctionsKeepVersions,
			// FC_FUNCTIONS_TRACE_*.
			Trace: cfg.FunctionsTrace,
		})

		// Phone-app updates (docs/app-updates-design.md section 4): files,
		// publish, reads, rollouts and rollbacks. The public protocol routes
		// are in registerPublicRoutes.
		appupdateapi.Register(humaAPI, &appupdateapi.State{
			Repo: repos.appUpdateRepo, Binaries: repos.appBinaryRepo, Links: repos.appInstallLinkRepo,
			Apps: repos.applicationRepo, UoW: uow, Store: svcs.appUpdateStore,
			MaxFileBytes: cfg.AppUpdatesMaxFileBytes, MaxBinaryBytes: cfg.AppUpdatesMaxBinaryBytes,
			InstallBaseURL: cfg.AppUpdatesInstallBase(),
		})

		// Public routes: domain claims (docs/function-runner-plan.md §8).
		// RouteHostnames feeds the DOMAIN_IN_USE check on delete — a plain
		// hostname-string read against fng_routes, not a dependency on
		// internal/platform/function (see functiondomain/operations/delete.go's
		// doc comment on RouteHostnames for why).
		functiondomainapi.Register(humaAPI, &functiondomainapi.State{
			Repo:           repos.functionDomainRepo,
			UoW:            uow,
			RouteHostnames: repos.functionDomainRepo.ListDistinctRouteHostnames,
		})

		// Control plane (docs/function-runner-plan.md §8.3): the function
		// runner's own surface, gated on platform:function:runner:control
		// (role platform:function-runner) rather than any of the
		// human-facing function permissions above. Registered as an
		// ordinary huma route for the same reason
		// GET /api/dispatch/router-config is (internal/platform/dispatch,
		// dispatch/api.go's doc comment) — one auth story, one spec.
		functioncontrol.Register(humaAPI, &functioncontrol.State{
			Repo:               repos.functionRepo,
			Events:             repos.eventRepo,
			Jobs:               repos.dispatchJobRepo,
			Pools:              repos.dispatchPoolRepo,
			Connections:        repos.connectionRepo,
			ServiceAccounts:    repos.serviceAccountRepo,
			RunnerURLTemplate:  cfg.FunctionsRunnerURL,
			RunnerURLByRuntime: cfg.FunctionsRunnerURLByRuntime,
			// Platform token (POST /control/functions/token): the application's
			// service account, minted exactly as its client_credentials grant.
			Apps: repos.applicationRepo,
			Mint: serviceaccountops.MintDeps{
				Repo: repos.serviceAccountRepo, Principals: repos.principalRepo, Roles: repos.roleRepo,
				Auth: svcs.authSvc, FlattenPermissions: svcs.oauthTokenEP.FlattenPermissions, Audit: repos.auditRepo,
			},
			Artifacts:    svcs.functionArtifacts,
			Creds:        serviceaccount.NewCachedOutboundCredsResolver(repos.serviceAccountRepo, time.Minute),
			AccountCreds: serviceaccount.NewCachedOutboundCredsByIDResolver(repos.serviceAccountRepo, time.Minute),
			Auth:         fncontrol.TokenAuth{Issuer: cfg.JWTIssuer, Audience: cfg.JWTIssuer},
			Listener:     svcs.functionControlListener,
		})

		// SDK self-registration ("sync") endpoints, scoped under
		// /api/applications/{appCode}.
		appDocsRepo := appdocs.NewRepository(pool)
		sdksync.Register(humaAPI, &sdksync.State{
			Apps:           repos.applicationRepo,
			EventTypes:     repos.eventTypeRepo,
			Roles:          repos.roleRepo,
			Subscriptions:  repos.subscriptionRepo,
			Connections:    repos.connectionRepo,
			Clients:        repos.clientRepo,
			Processes:      repos.processRepo,
			DispatchPools:  repos.dispatchPoolRepo,
			Principals:     repos.principalRepo,
			ScheduledJobs:  repos.scheduledJobRepo,
			Specs:          openapispecs.NewRepository(pool),
			AppDocs:        appDocsRepo,
			Push:           pushgw.NewConfigRepo(pool),
			Audit:          repos.auditRepo,
			Meters:         meter.NewRepository(pool),
			MailTypes:      mailtype.NewRepository(pool),
			SearchableKeys: searchkey.NewRepository(pool),
			Resources:      oauthresource.NewRepository(pool),
			IssuerOrigin:   issuerOrigin(cfg.JWTIssuer),
			UoW:            uow,
		})

		// Metering (docs/metering-spec.md): ingest of USAGE rows, the quota check, the reads.
		usageapi.Register(humaAPI, usageState(cfg, pool, uow, repos, svcs))

		// Mail (docs/mail-spec.md): ingest of MAIL rows and the operator's routes.
		mailapi.Register(humaAPI, svcs.mail)

		eventapi.Register(humaAPI, &eventapi.State{
			Repo:    repos.eventRepo,
			Clients: repos.clientRepo,
			Apps:    repos.applicationRepo,
			Stream:  newStreamDispatcher(pool, cfg, repos, dispatchSettings),
		})
		auditapi.Register(humaAPI, &auditapi.State{Repo: repos.auditRepo, ExportSigner: svcs.exportSigner})

		// Documentation (admin-gated): the platform's published pages
		// (embedded docs/published/*.md) + application-synced pages.
		docsapi.Register(humaAPI, &docsapi.State{
			AppDocs: appDocsRepo,
			Apps:    repos.applicationRepo,
		})
		// UoW is required by the operator lifecycle actions (A-01):
		// cancel/complete a FAILED job and resend a group, all of which run
		// through the use-case envelope rather than a bare UPDATE.
		dispatchjobapi.Register(humaAPI, &dispatchjobapi.State{
			Repo: repos.dispatchJobRepo, UoW: uow, Apps: repos.applicationRepo,
			MaxWindowDays: cfg.DispatchJobMaxWindowDays,
			// Labels names each job at read time (subscription name, else the
			// descriptor catalogue's name for its code, else the stored descriptor).
			Labels: dispatchjobdescriptor.Labeler{
				Subscriptions: repos.subscriptionRepo, Descriptors: repos.dispatchJobDescriptorRepo,
			},
			ClientIdentifier: client.NewCachedIdentifierResolver(repos.clientRepo, time.Minute),
			// The sign action builds a delivery exactly as /api/dispatch/process
			// would (same resolvers), minus the send — no verifier needed.
			Plan: dispatchPlanner(repos),
		})

		// The router's own configuration document. An ordinary authenticated
		// route: the router presents a client-credentials bearer like any
		// other caller.
		dispatch.Register(humaAPI, &dispatch.State{
			Documents: dispatch.NewDocumentBuilder(pool, dispatchSettings),
		})

		identityproviderapi.Register(humaAPI, &identityproviderapi.State{
			Repo:       repos.idpRepo,
			Mappings:   repos.edmRepo,
			Principals: repos.principalRepo,
			UoW:        uow,
			Enc:        svcs.encSvc,
		})

		emaildomainapi.Register(humaAPI, &emaildomainapi.State{
			Repo:       repos.edmRepo,
			IDPRepo:    repos.idpRepo,
			Principals: repos.principalRepo,
			UoW:        uow,
		})

		loginattemptapi.Register(humaAPI, &loginattemptapi.State{Repo: repos.loginAttemptRepo})

		platformconfigapi.Register(humaAPI, &platformconfigapi.State{Svc: platformConfigService(repos, uow)})

		featureflagapi.Register(humaAPI, &featureflagapi.State{
			Repo:          repos.featureFlagRepo,
			Watcher:       svcs.featureFlagWatcher,
			Apps:          repos.applicationRepo,
			Clients:       repos.clientRepo,
			ClientConfigs: repos.applicationClientConfigRepo,
			UoW:           uow,
		})

		processapi.Register(humaAPI, &processapi.State{
			Repo: repos.processRepo,
			UoW:  uow,
		})

		scheduledjobapi.Register(humaAPI, &scheduledjobapi.State{
			Repo:      repos.scheduledJobRepo,
			Instances: scheduledjob.NewInstanceRepository(pool),
			UoW:       uow,
		})

		webauthnapi.Register(humaAPI, &webauthnapi.State{
			Service:           svcs.webauthnService,
			Principals:        repos.principalRepo,
			Creds:             repos.webauthnCredRepo,
			UoW:               uow,
			Provider:          svcs.authProvider,
			Mappings:          repos.edmRepo,
			IdentityProviders: repos.idpRepo,
			CookieSecure:      !cfg.AuthAllowTestHeaders,
			SessionTTL:        login.SessionTTL,
			Notifier:          svcs.notifier,
			// Passkey sign-ins record to the same attempt store and share
			// the same (email, IP) backoff budget as password logins.
			LoginAttempts: repos.loginAttemptRepo,
			BackoffPolicy: loginbackoff.PolicyFromEnv(),
		})

		// Shared BFF/SDK endpoints (dashboard + SDK ingest)
		bff.RegisterRoutes(r, &bff.DashboardState{Pool: pool})
		processmanagerapi.RegisterRoutes(r, &processmanagerapi.State{
			Repo:        svcs.processManagerRepo,
			Coordinator: svcs.processManagerCoord,
			Apps:        repos.applicationRepo,
		})
		bff.RegisterFilterOptions(r, &bff.FilterOptionsState{
			Clients:    repos.clientRepo,
			EventTypes: repos.eventTypeRepo,
			Apps:       repos.applicationRepo,
		})
		bff.RegisterEventTypes(r, &bff.EventTypesState{
			Repo: repos.eventTypeRepo,
			UoW:  uow,
			Apps: repos.applicationRepo,
		})
		bff.RegisterRoles(r, &bff.RolesState{
			Roles:        repos.roleRepo,
			Applications: repos.applicationRepo,
			Permissions:  role.NewPermissionRepo(pool),
			UoW:          uow,
		})
		bff.RegisterScheduledJobs(r, &bff.ScheduledJobsState{
			Jobs:         repos.scheduledJobRepo,
			Instances:    scheduledjob.NewInstanceRepository(pool),
			Clients:      repos.clientRepo,
			Applications: repos.applicationRepo,
		})
		bff.RegisterDeveloper(r, &bff.DeveloperState{
			Applications: repos.applicationRepo,
			Specs:        openapispecs.NewRepository(pool),
			EventTypes:   repos.eventTypeRepo,
			UoW:          uow,
			PlatformOpenAPI: func() (json.RawMessage, error) {
				// humaAPI is captured by closure — the OpenAPI() call
				// reflects whatever routes are registered at request time.
				return humaAPI.OpenAPI().MarshalJSON()
			},
		})
		meapi.RegisterRoutes(r, &meapi.State{Principals: repos.principalRepo, Applications: repos.applicationRepo, Clients: repos.clientRepo, AppConfigs: repos.applicationClientConfigRepo})
		clientselectionapi.RegisterRoutes(r, &clientselectionapi.State{
			Principals: repos.principalRepo,
			Clients:    repos.clientRepo,
			Roles:      repos.roleRepo,
			Grants:     repos.principalGrantRepo,
			Auth:       svcs.authSvc,
		})
		sdkapi.RegisterRoutes(r, &sdkapi.DispatchJobsBatchState{Repo: repos.dispatchJobRepo, Apps: repos.applicationRepo, Subs: repos.subscriptionRepo, Clients: repos.clientRepo, Connections: repos.connectionRepo, Principals: repos.principalRepo, Pools: repos.dispatchPoolRepo})
		sdkapi.RegisterAuditRoutes(r, &sdkapi.AuditBatchState{Repo: repos.auditRepo, Apps: repos.applicationRepo, Clients: repos.clientRepo})
	})

	// Accept-and-ignore unknown request-body fields (serde-style leniency) so
	// the SPA's superset payloads stop 400-ing. Must run after every route has
	// registered; keep in sync with the dump-spec tool so the lockfile matches.
	httpcompat.RelaxRequestBodies(humaAPI)
	// The runners' trace batches may grow fields at any depth (older platform, newer runner).
	httpcompat.RelaxRequestBodiesDeep(humaAPI, functioncontrol.TraceLogOperationID, ingestionruntimeapi.PollOperationID, ingestionruntimeapi.ReportOperationID, ingestionruntimeapi.TracesOperationID)

	// Exclude /bff/* from the published OpenAPI spec (the BFF
	// handlers stay mounted and keep serving). Must run after every route
	// has registered.
	httpcompat.StripBFFPaths(humaAPI)

	return humaAPI
}

// forPaths applies mw to requests whose path is exactly one of paths and
// passes every other request straight through.
func forPaths(mw func(http.Handler) http.Handler, paths ...string) func(http.Handler) http.Handler {
	set := make(map[string]bool, len(paths))
	for _, p := range paths {
		set[p] = true
	}
	return func(next http.Handler) http.Handler {
		guarded := mw(next)
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if set[r.URL.Path] {
				guarded.ServeHTTP(w, r)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// newFieldOps builds the field-identity operations over the shared repos. The
// PIN pepper derives from FLOWCATALYST_APP_KEY (and, for hashes made before a
// rotation, from each key in FLOWCATALYST_APP_KEY_PREVIOUS); without it the
// Hasher is nil and every PIN operation fails closed (503
// FIELD_IDENTITY_UNCONFIGURED).
func newFieldOps(repos *repoSet) *fieldidentity.Ops {
	appKey, previous := encryption.AppKeysFromEnv()
	hasher, err := pin.NewHasher(appKey, previous...)
	if err != nil {
		slog.Warn("field identity: PIN operations disabled; set FLOWCATALYST_APP_KEY", "err", err)
	}
	return &fieldidentity.Ops{
		R: repos.fieldRepos, Clients: repos.clientRepo, Apps: repos.applicationRepo, Hasher: hasher,
		Principals: repos.principalRepo, AttestationRoots: fieldAttestationRoots(),
		AttestationStatus: fieldAttestationStatus(),
	}
}

// fieldAttestationRoots is FC_FIELD_ATTESTATION_ROOTS, read once.
var fieldAttestationRoots = sync.OnceValue(readFieldAttestationRoots)

// fieldAttestationStatus is the attestation key status list's cache, shared by
// every field operation and filled by runFieldAttestationStatus; nil when the
// check is off: FC_FIELD_ATTESTATION_STATUS_URL set empty, or no attestation
// roots configured (no chain can then be trusted, so nothing is checked and no
// outbound call is made). docs/field-unlock-keys-spec.md section 6.4.
var fieldAttestationStatus = sync.OnceValue(func() *attestation.StatusCache {
	if fieldAttestationStatusURL() == "" || !fieldAttestationRoots().Configured() {
		return nil
	}
	return attestation.NewStatusCache(envDuration("FC_FIELD_ATTESTATION_STATUS_MAX_AGE", 48*time.Hour))
})

// fieldAttestationStatusURL is FC_FIELD_ATTESTATION_STATUS_URL: Google's list
// when unset, off when set empty.
func fieldAttestationStatusURL() string {
	if v, ok := os.LookupEnv("FC_FIELD_ATTESTATION_STATUS_URL"); ok {
		return strings.TrimSpace(v)
	}
	return attestation.DefaultStatusURL
}

// checkFieldAttestationStatusURL refuses to start with a status list address
// that is not https (FC_FIELD_ATTESTATION_STATUS_URL): the list decides which
// unlock keys are revoked, so it is never fetched in the clear. Nothing is
// checked when the list is off.
func checkFieldAttestationStatusURL() error {
	return checkStatusURL(fieldAttestationStatus() != nil, fieldAttestationStatusURL())
}

// checkStatusURL is checkFieldAttestationStatusURL's rule: with the list on,
// the address must be https.
func checkStatusURL(on bool, rawURL string) error {
	if !on {
		return nil
	}
	if err := attestation.ValidateStatusURL(rawURL); err != nil {
		return fmt.Errorf("FC_FIELD_ATTESTATION_STATUS_URL: %w", err)
	}
	return nil
}

// fieldAttestationSweep checks each freshly fetched status list against the
// registered unlock keys it covers (fieldidentity.Ops.SweepAttestationStatus).
func fieldAttestationSweep(repos *repoSet, uow *usecasepgx.UnitOfWork) func(context.Context, *attestation.StatusList) {
	ops := newFieldOps(repos)
	return func(ctx context.Context, l *attestation.StatusList) {
		n, err := ops.SweepAttestationStatus(ctx, uow, l)
		if err != nil {
			slog.Error("field attestation status list: checking the registered unlock keys failed", "revoked", n, "err", err)
			return
		}
		if n > 0 {
			slog.Info("field attestation status list: unlock keys revoked", "keys", n)
		}
	}
}

// runFieldAttestationStatus keeps the status list's cache fresh until ctx ends
// and hands each good copy to sweep (a no-op when the check is off).
func runFieldAttestationStatus(ctx context.Context, sweep func(context.Context, *attestation.StatusList)) {
	cache := fieldAttestationStatus()
	if cache == nil {
		return
	}
	attestation.RunStatusFetcher(ctx, &http.Client{Timeout: 30 * time.Second}, fieldAttestationStatusURL(), cache,
		envDuration("FC_FIELD_ATTESTATION_STATUS_REFRESH", time.Hour), sweep)
}

// envDuration is a Go duration ("48h") from the environment; unset, empty or
// not a positive duration is def (and logged when set).
func envDuration(name string, def time.Duration) time.Duration {
	v := strings.TrimSpace(os.Getenv(name))
	if v == "" {
		return def
	}
	d, err := time.ParseDuration(v)
	if err != nil || d <= 0 {
		slog.Warn("not a positive duration; using the default", "env", name, "value", v, "default", def)
		return def
	}
	return d
}

// readFieldAttestationRoots reads FC_FIELD_ATTESTATION_ROOTS, a PEM file of the
// root certificates an unlock key's Android key attestation may chain to
// (docs/field-unlock-keys-spec.md section 6.3). Unset, or a file that cannot
// be read, trusts no root: attestation is still parsed and recorded, and no
// client policy may require it.
func readFieldAttestationRoots() *attestation.Roots {
	path := strings.TrimSpace(os.Getenv("FC_FIELD_ATTESTATION_ROOTS"))
	if path == "" {
		return nil
	}
	data, err := os.ReadFile(path) //nolint:gosec // an operator-configured path
	if err != nil {
		slog.Error("field identity: FC_FIELD_ATTESTATION_ROOTS cannot be read; no attestation root is trusted", "err", err)
		return nil
	}
	roots, err := attestation.ParseRootsPEM(data)
	if err != nil {
		slog.Error("field identity: FC_FIELD_ATTESTATION_ROOTS is not a PEM file of certificates; no attestation root is trusted", "err", err)
		return nil
	}
	return roots
}

// usageState is the metering routes' state; the console's Usage pages use the same.
func usageState(cfg EnvCfg, pool *pgxpool.Pool, uow *usecasepgx.UnitOfWork, repos *repoSet, svcs *serviceSet) *usageapi.State {
	return &usageapi.State{
		Apps:          repos.applicationRepo,
		ClientConfigs: repos.applicationClientConfigRepo,
		Clients:       repos.clientRepo,
		Meters:        meter.NewRepository(pool),
		Ledger:        usage.NewLedger(pool, cfg.Usage.WithDefaults().GraceDays),
		Quotas:        usage.NewQuotaRepository(pool),
		Statements:    usage.NewStatements(pool),
		Adjustments:   usage.NewAdjustments(pool),
		UoW:           uow,
		Config:        cfg.Usage,
		ExportSigner:  svcs.exportSigner,
	}
}

// issuerOrigin is the canonical origin of the platform's issuer: no application may declare a
// protected resource on it (docs/mcp-auth-spec.md section 2.1). "" when the issuer is not a URL.
func issuerOrigin(issuer string) string {
	c, err := oauthresource.Canonical(issuer)
	if err != nil {
		return ""
	}
	return oauthresource.Origin(c)
}

// newStreamDispatcher wires the in-process STREAM event dispatcher for event
// ingest (POST /api/events and POST /api/events/batch). Returns nil when no
// database pool is attached (e.g. spec generation) or when FLOWCATALYST_APP_KEY
// is unset (same fail-closed rule as StartScheduler and /api/dispatch/process).
func newStreamDispatcher(pool *pgxpool.Pool, cfg EnvCfg, repos *repoSet, settings dispatch.Settings) *streamdispatch.Dispatcher {
	if pool == nil {
		return nil
	}
	signer, err := newDispatchAuthVerifier()
	if err != nil {
		slog.Warn("stream event dispatcher disabled: cannot derive dispatch-auth secret", "err", err)
		return nil
	}
	pubCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	pub, err := schedulerPublisher(pubCtx, pool, cfg, settings, nil)
	if err != nil {
		slog.Warn("stream event dispatcher disabled: dispatch publisher init failed", "err", err)
		return nil
	}
	provider := streamdispatch.NewPGProvider(pool, repos.eventTypeRepo, repos.dispatchPoolRepo, streamdispatch.DefaultCacheTTL)
	materializer := streamdispatch.NewRepoMaterializer(repos.dispatchJobRepo)
	endpoint := streamdispatch.StreamEndpointFromProcessing(cfg.DispatchProcessingEndpoint)
	return streamdispatch.New(provider, pub, materializer, signer, endpoint)
}
