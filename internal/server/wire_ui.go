package server

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/url"
	"runtime/debug"
	"time"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/subscription"
	subscriptionops "github.com/flowcatalyst/flowcatalyst-go/internal/platform/subscription/operations"

	"github.com/danielgtaylor/huma/v2"
	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/flowcatalyst/flowcatalyst-go/internal/ids"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/appdocs"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/client"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/clientlifecycle"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/dispatchjobdescriptor"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/docsapi"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/ingestion"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/meter"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/openapispecs"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/partitioninfo"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/role"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/scheduledjob"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/searchkey"
	platformmw "github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/middleware"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/usage"
	usageops "github.com/flowcatalyst/flowcatalyst-go/internal/platform/usage/operations"
	"github.com/flowcatalyst/flowcatalyst-go/internal/ui"
	"github.com/flowcatalyst/flowcatalyst-go/internal/ui/pages"
	"github.com/flowcatalyst/go-sdk/usecasepgx"
)

// registerUI mounts the server-rendered UI under /ui (internal/ui,
// docs/ui/README.md) beside the SPA, which stays the default. It reuses the
// API group's authentication exactly (the same Authenticator configuration,
// so the fc_session cookie and, in dev, the test headers behave the same) and
// adds the UI's own CSRF, session and role guards. Handlers read the
// repositories directly, with the API handlers' permission checks.
func registerUI(r chi.Router, humaAPI huma.API, cfg EnvCfg, pool *pgxpool.Pool, uow *usecasepgx.UnitOfWork, repos *repoSet, svcs *serviceSet) error {
	sjInstances := scheduledjob.NewInstanceRepository(pool)
	ingestionRepo := ingestion.NewRepository(pool).WithLease(cfg.IngestionLease)
	replayRepo := subscription.NewReplayRepository(pool)
	searchKeys := searchkey.NewRepository(pool)
	ingestionResolver := ingestion.NewResolver(repos.applicationRepo, repos.clientRepo,
		repos.dispatchPoolRepo, repos.connectionRepo, repos.serviceAccountRepo, repos.eventTypeRepo, nil)
	oauthOps := pages.OAuthClientOps{Repo: repos.authRepo.OAuthClients, PortalApps: repos.portalAppRepo, UoW: uow, CredentialPublish: cfg.CredentialPublish, SigningAlgs: cfg.SigningAlgs()}
	return ui.Mount(r, ui.Config{
		// The new sign-in pages (/ui/auth/*) call the public auth endpoints of
		// this same router in-process.
		SigningAlgs:     cfg.SigningAlgs(),
		SignInUpstream:  r,
		FormDestination: formDestination(repos.authRepo.OAuthClients),

		// The two-factor pages are the HTML of the login endpoint's own
		// second-factor flow (the rules, the cookies and the session are its).
		TwoFactor: &pages.AuthMFA{
			Flow: svcs.loginEP.TwoFactor(), Principals: repos.principalRepo,
			Passkeys: repos.webauthnCredRepo, PasskeyOps: pages.PasskeyOps{Repo: repos.webauthnCredRepo, UoW: uow},
		},

		Authenticate: platformmw.Authenticator(platformmw.AuthConfig{
			Provider:         svcs.authProvider,
			AllowTestHeaders: cfg.AuthAllowTestHeaders,
			StepUpMaxAge:     cfg.stepUpMaxAge(),
		}),
		// The session cookie's Secure flag follows the same switch at login.
		CookieSecure:   !cfg.AuthAllowTestHeaders,
		OnSignOut:      svcs.onSignOut,
		SessionEnder:   svcs.authProvider,
		TrustedOrigins: publicOrigins(cfg.JWTIssuer),
		Version:        buildVersion(),
		DisplayName: func(ctx context.Context, principalID string) string {
			p, err := repos.principalRepo.FindByID(ctx, ids.PrincipalID(principalID))
			if err != nil || p == nil {
				return ""
			}
			// The principal's name (what /auth/login returns), then the
			// identity's first/last name (which falls back to the email).
			if p.Name != "" {
				return p.Name
			}
			if p.UserIdentity != nil {
				return p.UserIdentity.DisplayName()
			}
			return ""
		},
		Partitions: partitioninfo.NewReader(pool),
		Push:       pushConsole(pool, repos),
		Usage: &pages.UsageConsole{
			Quotas: usageops.Quotas{Quotas: usage.NewQuotaRepository(pool), Meters: meter.NewRepository(pool), Clients: repos.clientRepo},
			UoW:    uow,
			API:    usageState(cfg, pool, uow, repos, svcs),
		},
		Mail:            mailConsole(svcs),
		FeatureFlags:    repos.featureFlagRepo,
		FeatureFlagApps: repos.applicationRepo,
		FeatureFlagOps:  pages.FeatureFlagOps{Repo: repos.featureFlagRepo, ClientConfigs: repos.applicationClientConfigRepo, UoW: uow},
		DashboardStats:  pages.DashboardCounts{Pool: pool},
		OpenAPISync: pages.OpenAPISyncOps{
			Apps: repos.applicationRepo, Specs: openapispecs.NewRepository(pool), UoW: uow,
			// The live document, marshalled on demand (the huma API reflects
			// the routes registered at request time), as the BFF's sync does.
			Spec: func() (json.RawMessage, error) { return humaAPI.OpenAPI().MarshalJSON() },
		},
		DispatchPools:   repos.dispatchPoolRepo,
		DispatchPoolOps: pages.PoolOps{Repo: repos.dispatchPoolRepo, UoW: uow},
		Clients:         repos.clientRepo,
		Connections:     repos.connectionRepo,
		ConnectionOps:   pages.ConnectionOps{Repo: repos.connectionRepo, Apps: repos.applicationRepo, Subs: repos.subscriptionRepo, Accounts: repos.serviceAccountRepo, UoW: uow},
		ServiceAccounts: repos.serviceAccountRepo,
		EventTypes:      repos.eventTypeRepo,
		EventTypeOps:    pages.EventTypeOps{Repo: repos.eventTypeRepo, UoW: uow},
		Applications:    repos.applicationRepo,
		Subscriptions:   repos.subscriptionRepo,
		SubscriptionOps: pages.SubscriptionOps{
			Repo: repos.subscriptionRepo, UoW: uow,
			Creds: subscriptionops.CredentialRepos{Accounts: repos.serviceAccountRepo, Connections: repos.connectionRepo, Apps: repos.applicationRepo},
		},
		SubscriptionReplays:   replayRepo,
		SubscriptionReplayOps: pages.ReplayOps{Subs: repos.subscriptionRepo, Replays: replayRepo, UoW: uow, Planner: subscriptionops.NewReplayPlanner(pool, repos.subscriptionRepo, subscriptionops.ReplayLimits{MaxDays: cfg.SubscriptionReplayMaxDays, MaxEvents: int64(cfg.SubscriptionReplayMaxEvents)})},
		ApplicationStore:      repos.applicationRepo,
		ApplicationOps: pages.ApplicationOps{
			Repo: repos.applicationRepo, ServiceAccounts: repos.serviceAccountRepo, Principals: repos.principalRepo,
			OAuthClients: repos.authRepo.OAuthClients, Roles: repos.roleRepo, Ingestions: ingestionRepo, UoW: uow,
			CredentialPublish: cfg.CredentialPublish,
		},
		LoginClients: repos.authRepo.OAuthClients,
		AppDocs:      appdocs.NewRepository(pool),
		// The declared searchable keys: the application page manages them and the
		// events and dispatch jobs pages offer them (read through the repository,
		// not the stream processor's cache, which a console node may not run).
		SearchKeys:   searchKeys,
		SearchKeyOps: pages.SearchKeyOps{Repo: searchKeys, UoW: uow},
		EventKeys:    repos.eventRepo,
		DispatchKeys: repos.dispatchJobRepo,
		ClientStore:  repos.clientRepo,
		ClientOps: pages.ClientOps{
			Repo: repos.clientRepo, Apps: repos.applicationRepo, Configs: repos.applicationClientConfigRepo, UoW: uow,
		},
		ClientConfigs:         repos.applicationClientConfigRepo,
		ClientOffboardings:    clientlifecycle.NewOffboardingRepository(pool),
		ScheduledJobs:         repos.scheduledJobRepo,
		ScheduledJobInstances: sjInstances,
		ScheduledJobOps:       pages.ScheduledJobOps{Repo: repos.scheduledJobRepo, Instances: sjInstances, UoW: uow},
		DispatchJobs:          repos.dispatchJobRepo,
		DispatchJobAudit:      repos.auditRepo,
		DispatchJobApps:       repos.applicationRepo,
		DispatchJobLabels: dispatchjobdescriptor.Labeler{
			Subscriptions: repos.subscriptionRepo, Descriptors: repos.dispatchJobDescriptorRepo,
		},
		Descriptors:          repos.dispatchJobDescriptorRepo,
		DescriptorOps:        pages.DescriptorOps{Repo: repos.dispatchJobDescriptorRepo, Apps: repos.applicationRepo, UoW: uow},
		DescriptorApps:       repos.applicationRepo,
		DispatchJobOps:       pages.DispatchJobOps{Repo: repos.dispatchJobRepo, UoW: uow, Planner: dispatchPlanner(repos)},
		ClientIdentifier:     client.NewCachedIdentifierResolver(repos.clientRepo, time.Minute),
		DispatchJobMaxWindow: cfg.DispatchJobMaxWindowDays,
		Events:               repos.eventRepo,
		Processes:            repos.processRepo,
		ProcessOps:           pages.ProcessOps{Repo: repos.processRepo, UoW: uow},
		ProcessManagers:      svcs.processManagerRepo,
		ProcessCoordinator:   svcs.processManagerCoord,
		DeveloperApps:        repos.applicationRepo,
		DeveloperSpecs:       openapispecs.NewRepository(pool),
		DeveloperEventTypes:  repos.eventTypeRepo,
		DeveloperUsers:       repos.principalRepo,
		DeveloperUserOps:     pages.DeveloperUserOps{Repo: repos.principalRepo, Roles: repos.roleRepo, UoW: uow},
		PlatformConfig:       platformConfigService(repos, uow),
		PlatformConfigOps:    pages.ConfigOps{Repo: repos.platformConfigRepo, UoW: uow},
		Docs:                 &docsapi.State{AppDocs: appdocs.NewRepository(pool), Apps: repos.applicationRepo},
		DebugEvents:          repos.eventRepo,
		DebugDispatchJobs:    repos.dispatchJobRepo,
		Functions:            repos.functionRepo,
		FunctionZones:        repos.functionDomainRepo,
		FunctionOps: pages.FunctionOps{
			Repo: repos.functionRepo, Apps: repos.applicationRepo, Wiring: svcs.functionWiring, Domains: repos.functionDomainRepo,
			Artifacts: svcs.functionArtifacts, UoW: uow,
		},
		FunctionTrace:    pages.TraceReader{Repository: repos.functionRepo, Limits: cfg.FunctionsTrace},
		FunctionTraceOps: pages.TraceOps{Repo: repos.functionRepo, UoW: uow, Limits: cfg.FunctionsTrace},

		// The payload edit's form carries one payload, up to the largest
		// accepted (docs/payload-offload-design.md, section 8).
		DispatchJobPayloadFormBytes: svcs.payloads.PayloadRequestMaxBytes(),

		IngestionEnabled:    cfg.IngestionEnabled,
		Ingestions:          ingestionRepo,
		IngestionLease:      cfg.IngestionLease,
		IngestionSecretRefs: pages.IngestionSecretRefReader{Configs: repos.platformConfigRepo},
		IngestionOps:        pages.IngestionOps{Repo: ingestionRepo, Resolver: ingestionResolver, UoW: uow},
		IngestionTabs:       ingestionRepo,
		IngestionTraceOps:   pages.IngestionTraceOps{Repo: ingestionRepo, UoW: uow},
		IngestionAudit:      repos.auditRepo,
		IngestionSets:       pages.IngestionSetReader{Repository: ingestionRepo, Archive: svcs.functionArtifacts},
		IngestionSetOps:     pages.IngestionSetOps{Repo: ingestionRepo, Resolver: ingestionResolver, Archive: svcs.functionArtifacts, UoW: uow},
		IngestionTests:      ingestionRepo,
		IngestionResolver:   ingestionResolver,

		Users:               principalAPIState(cfg, repos, svcs, uow),
		UserRoles:           repos.roleRepo,
		UserSyntheticDomain: syntheticDomainResolver(cfg.SyntheticEmailDomain, cfg.JWTIssuer, repos.authRepo.AnchorDomains),

		ServiceAccountStore: repos.serviceAccountRepo,
		ServiceAccountOps: pages.ServiceAccountOps{
			Repo: repos.serviceAccountRepo, Principals: repos.principalRepo, OAuthClients: repos.authRepo.OAuthClients,
			Clients: repos.clientRepo, Grants: repos.principalGrantRepo, Roles: repos.roleRepo, Applications: repos.applicationRepo, UoW: uow,
			Auth: svcs.authSvc, FlattenPermissions: svcs.oauthTokenEP.FlattenPermissions, Audit: repos.auditRepo,
			CredentialPublish: cfg.CredentialPublish,
		},
		ServicePrincipals:   repos.principalRepo,
		ServiceOAuthClients: repos.authRepo.OAuthClients,
		ServiceAccountRoles: repos.roleRepo,

		Roles:       repos.roleRepo,
		RoleOps:     pages.RolesOps{Repo: repos.roleRepo, UoW: uow},
		Permissions: pages.PermissionStore{Roles: repos.roleRepo, Catalog: role.NewPermissionRepo(pool)},

		Portal:    pages.PortalReader{Identities: repos.portalIdentityRepo, PortalApps: repos.portalAppRepo},
		PortalOps: pages.PortalOps{Identities: repos.portalIdentityRepo, Apps: repos.portalAppRepo, Clients: repos.clientRepo, OAuthClients: repos.authRepo.OAuthClients, UoW: uow},

		Field:        pages.FieldReader{Repos: repos.fieldRepos, Apps: repos.applicationRepo},
		FieldOps:     pages.FieldOps{Ops: newFieldOps(repos), UoW: uow},
		FieldBaseURL: cfg.JWTIssuer,
		FieldPhotos:  pages.FieldPhotos{Processor: svcs.fieldPhotos, Off: !cfg.FieldPhotos},
		FieldAttestation: pages.FieldAttestation{
			RootsConfigured: fieldAttestationRoots().Configured(), Status: fieldAttestationStatus(),
		},

		OAuthClients:   repos.authRepo.OAuthClients,
		OAuthClientOps: oauthOps,
		CredentialPublishing: pages.CredentialPublishOps{
			Cfg: cfg.CredentialPublish, Repo: repos.credentialPublishRepo, Accounts: repos.serviceAccountRepo, Principals: repos.principalRepo,
			OAuthClients: repos.authRepo.OAuthClients, Apps: repos.applicationRepo, OAuth: oauthOps, UoW: uow,
		},
		ResetApprovals: resetApprovalState(cfg, repos, svcs),

		IdentityProviders:   repos.idpRepo,
		IdentityProviderOps: pages.IdpOps{Repo: repos.idpRepo, Mappings: repos.edmRepo, Principals: repos.principalRepo, Enc: svcs.encSvc, UoW: uow},

		IdentityProviderCerts:   repos.idpRepo,
		IdentityProviderCertOps: pages.IdpOps{Repo: repos.idpRepo, Mappings: repos.edmRepo, Principals: repos.principalRepo, Enc: svcs.encSvc, UoW: uow},
		IdentityProviderIssuer:  cfg.JWTIssuer,
		EmailDomains:            repos.edmRepo,
		EmailDomainOps:          pages.EmailDomainOps{Repo: repos.edmRepo, IDPs: repos.idpRepo, Principals: repos.principalRepo, UoW: uow},

		Audit:           repos.auditRepo,
		LoginAttempts:   repos.loginAttemptRepo,
		LoginPrincipals: repos.principalRepo,
		Cors:            repos.corsRepo,
		CorsOps:         pages.CorsOps{Repo: repos.corsRepo, UoW: uow},
	})
}

// buildVersion is the main module's version from the build info ("dev" for
// a local build).
func buildVersion() string {
	if bi, ok := debug.ReadBuildInfo(); ok && bi.Main.Version != "" && bi.Main.Version != "(devel)" {
		return bi.Main.Version
	}
	return "dev"
}

// publicOrigins trusts the configured public base URL (FC_JWT_ISSUER /
// FC_EXTERNAL_BASE_URL) for cookie-session posts (/ui and the API's
// SessionCSRF), for proxies that rewrite Host. A value that is not an
// http(s) URL is left out, with a warning, rather than failing the
// platform's boot.
func publicOrigins(base string) []string {
	u, err := url.Parse(base)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		slog.Warn("public base URL is not an http(s) URL; cookie-session posts are accepted from the request's own host only", "value", base)
		return nil
	}
	return []string{u.Scheme + "://" + u.Host}
}
