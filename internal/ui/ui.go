// Package ui mounts the server-rendered UI under /ui: templ components from
// the framework's UI kit (github.com/flowcatalyst/framework/go/ui/kit), Datastar for interaction
// (.../go/ui/ds), served next to the Vue SPA and switched over area by area
// (only with the owner's approval; until then the SPA stays the default).
// Architecture, conventions and the CSRF design: docs/ui/README.md.
package ui

import (
	"context"
	"net/http"
	"time"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/application"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/dispatchjobdescriptor"

	"github.com/go-chi/chi/v5"

	platformauth "github.com/flowcatalyst/flowcatalyst-go/internal/platform/auth"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/ingestion"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/processmanager"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/auth"
	platformmw "github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/middleware"
	"github.com/flowcatalyst/flowcatalyst-go/internal/ui/guard"
	"github.com/flowcatalyst/flowcatalyst-go/internal/ui/pages"
	"github.com/flowcatalyst/flowcatalyst-go/internal/ui/shell"
	"github.com/flowcatalyst/flowcatalyst-go/internal/ui/uiassets"
	"github.com/flowcatalyst/framework/go/ui/compress"
	"github.com/flowcatalyst/framework/go/ui/ds"
	"github.com/flowcatalyst/framework/go/ui/kit"
)

// Config is what the UI needs from the platform wiring.
type Config struct {
	// Authenticate attaches the caller's AuthContext from the fc_session
	// cookie (the platform's Authenticator, configured as for /api).
	Authenticate func(http.Handler) http.Handler
	// CookieSecure must match the Secure flag the session cookie was set with
	// (sign-out clears it with the same attributes).
	CookieSecure bool
	// OnSignOut, when set, is called with the request of every sign-out (before the cookie is
	// cleared), so the push gateway can end the signed-out principal's streams. Optional.
	OnSignOut func(r *http.Request)
	// SessionEnder, when set, ends the server-side session behind the cookie on
	// every sign-out (after OnSignOut, before the cookies are cleared).
	SessionEnder platformmw.SessionEnder
	// TrustedOrigins are extra origins allowed to post to /ui (the public base
	// URL when a proxy rewrites Host). Same-origin requests need nothing here.
	TrustedOrigins []string
	// Version is shown in the user menu.
	Version string
	// DisplayName resolves the signed-in principal's name (optional).
	DisplayName func(ctx context.Context, principalID string) string

	DispatchPools   pages.PoolStore
	DispatchPoolOps pages.PoolCommands
	// Clients backs the client select (search and resolution).
	Clients pages.ClientDirectory

	Connections     pages.ConnectionStore
	ConnectionOps   pages.ConnectionCommands
	ServiceAccounts pages.ServiceAccountDirectory

	EventTypes   pages.EventTypeStore
	EventTypeOps pages.EventTypeCommands
	Applications pages.EventTypeApps

	Subscriptions   pages.SubscriptionStore
	SubscriptionOps pages.SubscriptionCommands
	// SubscriptionReplays and SubscriptionReplayOps back the replay section of the
	// subscription detail; nil hides it.
	SubscriptionReplays   pages.SubscriptionReplays
	SubscriptionReplayOps pages.ReplayCommands

	ApplicationStore pages.ApplicationStore
	ApplicationOps   pages.ApplicationCommands
	LoginClients     pages.LoginClientLookup
	AppDocs          pages.AppDocsLister
	// SearchKeys and SearchKeyOps are the declared searchable keys: the
	// application detail's Searchable keys section, and the keys the events and
	// dispatch jobs pages' Find by key tab offers (with EventKeys and
	// DispatchKeys, their reads). nil leaves the section and the tabs out.
	SearchKeys   pages.KeyDirectory
	SearchKeyOps pages.SearchKeyCommands
	EventKeys    pages.EventKeySearch
	DispatchKeys pages.DispatchJobKeySearch

	ClientStore   pages.ClientStore
	ClientOps     pages.ClientCommands
	ClientConfigs pages.ClientConfigReader
	// ClientOffboardings lists a client's offboardings for the clients page
	// (docs/client-lifecycle-spec.md section 6); nil hides them.
	ClientOffboardings pages.ClientOffboardingReader

	ScheduledJobs         pages.ScheduledJobStore
	ScheduledJobInstances pages.ScheduledJobInstanceStore
	ScheduledJobOps       pages.ScheduledJobCommands

	DispatchJobs   pages.DispatchJobStore
	DispatchJobOps pages.DispatchJobCommands
	// DispatchJobLabels names the jobs the dispatch jobs pages show (one
	// batched read per page); the zero value shows stored descriptors.
	DispatchJobLabels dispatchjobdescriptor.Labeler
	// Descriptors backs the dispatch job descriptors page; DescriptorApps
	// confines an application-scoped caller to its own applications'.
	Descriptors    pages.DescriptorStore
	DescriptorOps  pages.DescriptorCommands
	DescriptorApps dispatchjobdescriptor.ApplicationLookup
	// DispatchJobApps confines an application-scoped caller's sign action.
	DispatchJobApps  *application.Repository
	DispatchJobAudit pages.DispatchJobAudit
	ClientIdentifier func(ctx context.Context, clientID string) (string, bool)
	// DispatchJobMaxWindow is FC_DISPATCH_JOB_MAX_WINDOW_DAYS: the widest
	// created_at window the dispatch jobs page may cover (< 1: the default).
	DispatchJobMaxWindow int
	// DispatchJobPayloadFormBytes caps the payload edit's form: the request
	// cap of the API's edit, twice the largest payload plus 64 KiB
	// (payloadstore.Service.PayloadRequestMaxBytes). < 1: the cap of every
	// other form.
	DispatchJobPayloadFormBytes int64

	Events pages.EventStore

	Processes           pages.ProcessStore
	ProcessOps          pages.ProcessCommands
	ProcessManagers     *processmanager.Repository
	ProcessCoordinator  *processmanager.Coordinator

	// PlatformConfig and PlatformConfigOps back the Configuration page; its
	// application select reads Applications.
	PlatformConfig    pages.ConfigService
	PlatformConfigOps pages.ConfigCommands

	// The Theme and Names settings and a client's Login Branding read and write
	// platform config through PlatformConfig and PlatformConfigOps (their
	// client page reads ClientStore). Docs backs the Documentation pages;
	// DebugEvents and DebugDispatchJobs the raw views.
	Docs              pages.DocsSource
	DebugEvents       pages.RawEventStore
	DebugDispatchJobs pages.RawDispatchJobStore

	// FunctionTrace and FunctionTraceOps back the trace switches and the trace
	// log page of a function (/ui/functions/{id}/traces).
	FunctionTrace    pages.TraceStore
	FunctionTraceOps pages.TraceCommands

	// Functions, FunctionOps and FunctionZones back the functions list and
	// drawer; its pickers read Clients, ClientStore, Applications' store
	// (ApplicationStore) and ServiceAccounts.
	Functions     pages.FunctionStore
	FunctionOps   pages.FunctionCommands
	FunctionZones pages.FunctionZones

	// IngestionEnabled is FC_INGESTION_ENABLED: only then are the ingestion
	// pages mounted and linked from the sidebar. Ingestions and IngestionOps
	// back the ingestions page; its pickers read ApplicationStore, Clients and
	// ClientStore.
	IngestionEnabled bool
	Ingestions       pages.IngestionStore
	IngestionOps     pages.IngestionCommands
	// IngestionLease is FC_INGESTION_LEASE_SECONDS: when a running polled
	// ingestion no runtime holds is shown as not running.
	IngestionLease time.Duration
	// IngestionSecretRefs shows which settings secrets are AWS references.
	IngestionSecretRefs pages.IngestionSecretReferences
	// IngestionTabs and IngestionAudit back the drawer's activity, failures
	// and history panels; IngestionSets and IngestionSetOps the sets pages
	// (who applied is named with DisplayName); IngestionTests and IngestionResolver
	// test connection (IngestionTestSubject reads the form of an unsaved
	// definition: nil leaves that route out).
	IngestionTabs        pages.IngestionTabStore
	IngestionAudit       pages.IngestionAudit
	IngestionSets        pages.IngestionSetStore
	IngestionSetOps      pages.IngestionSetCommands
	IngestionTests       pages.IngestionTestStore
	IngestionResolver    ingestion.Resolver
	IngestionTestSubject func(r *http.Request) (pages.IngestionTestSubject, error)
	// IngestionTraceOps runs the trace switch of the Activity page
	// (/ui/ingestions/{id}/activity), which IngestionTabs also backs.
	IngestionTraceOps pages.IngestionTraceCommands

	// The developer portal reads the applications, their OpenAPI documents and
	// event types; its processes tab reads Processes above. The Developer Users
	// page reads and changes principals (DeveloperUsers, DeveloperUserOps).
	DeveloperApps       pages.DeveloperApps
	DeveloperSpecs      pages.DeveloperSpecs
	DeveloperEventTypes pages.DeveloperEventTypes
	DeveloperUsers      pages.DeveloperUserStore
	DeveloperUserOps    pages.DeveloperUserCommands

	// Users backs the users page (the principal API's handlers); the role
	// picker and the roles filter read UserRoles, the client names and selects
	// ClientStore.
	Users     pages.UserService
	UserRoles pages.UserRoles
	// UserSyntheticDomain resolves the locked email domain used when creating
	// synthetic test users in the Users UI (e.g. "smoke.<anchor-domain>").
	UserSyntheticDomain func(ctx context.Context) string

	// The service accounts page reads the clients, applications and
	// connections through ClientStore, ApplicationStore, Connections and
	// ConnectionOps above.
	ServiceAccountStore pages.ServiceAccountStore
	ServiceAccountOps   pages.ServiceAccountCommands
	ServicePrincipals   pages.ServicePrincipals
	ServiceOAuthClients pages.ServiceOAuthClients
	ServiceAccountRoles pages.ServiceAccountRoles

	// CredentialPublishing is publishing credentials to Parameter Store
	// (docs/credential-publishing.md): the service account, OAuth client and
	// application pages show its controls only while it is configured.
	CredentialPublishing pages.CredentialPublishing

	// Roles, RoleOps and Permissions back the roles and permissions pages; their
	// application filters and selects read Applications.
	Roles       pages.RolesStore
	RoleOps     pages.RolesCommands
	Permissions pages.PermissionCatalogue

	// Portal and PortalOps back the portal apps and portal users pages; their
	// client select reads ClientStore.
	Portal    pages.PortalStore
	PortalOps pages.PortalCommands

	// Field and FieldOps back the field workers, field devices and field
	// policy pages; their client select reads ClientStore. FieldBaseURL is the
	// platform's public base URL, embedded in the enrolment QR payload.
	Field        pages.FieldStore
	FieldOps     pages.FieldCommands
	FieldBaseURL string
	// FieldPhotos is the photo processor and the platform-wide switch
	// (FC_FIELD_PHOTOS) of the field pages.
	FieldPhotos pages.FieldPhotos
	// FieldAttestation says whether unlock-key attestation can be required and
	// whether the attestation key status list is usable (the policy page).
	FieldAttestation pages.FieldAttestation

	// OAuthClients and OAuthClientOps back the OAuth clients page; its pickers
	// read ApplicationStore, ClientStore and Portal. ResetApprovals backs the
	// password reset approvals page.
	OAuthClients   pages.OAuthClientStore
	OAuthClientOps pages.OAuthClientCommands
	// SigningAlgs are the optional signing algorithms this deployment has on.
	SigningAlgs    platformauth.SigningAlgs
	ResetApprovals pages.ResetApprovalService

	// IdentityProviders and EmailDomains back the identity providers and email
	// domain mappings pages; the role allow-list reads Roles above, the
	// primary client select and names Clients and ClientStore.
	IdentityProviders   pages.IdpStore
	IdentityProviderOps pages.IdpCommands
	// IdentityProviderCerts and IdentityProviderCertOps back the client
	// credential section of the identity provider drawer (certificates);
	// IdentityProviderIssuer is the platform issuer a federated credential
	// names. Without the first two the section shows no certificate controls.
	IdentityProviderCerts   pages.IdpCertStore
	IdentityProviderCertOps pages.IdpCertCommands
	IdentityProviderIssuer  string
	EmailDomains            pages.EmailDomainStore
	EmailDomainOps          pages.EmailDomainCommands

	// The audit log and login attempts pages read their repositories; the audit
	// log's filters and labels read Applications' store (ApplicationStore) and
	// ClientStore, the login attempt drawer links through LoginPrincipals. The
	// CORS origins page reads Cors and changes it through CorsOps.
	Audit           pages.AuditStore
	LoginAttempts   pages.LoginAttemptStore
	LoginPrincipals pages.LoginPrincipals
	Cors            pages.CorsStore
	CorsOps         pages.CorsCommands

	// Partitions backs the Partitions page (/ui/partitions); nil leaves it out.
	Partitions pages.PartitionReader

	// Push backs the Push pages (/ui/push/...); nil leaves them out. Its Shell is set by Mount.
	Push *pages.PushConsole

	// Usage backs the Usage pages (/ui/usage/...); nil leaves them out. Its Shell is set by Mount.
	Usage *pages.UsageConsole
	// Mail backs the Mail pages (/ui/mail/...); nil leaves them out. Its Shell is set by Mount.
	Mail *pages.MailConsole
	// FeatureFlags and FeatureFlagOps back /ui/flags, /ui/flags/{appCode}/{key},
	// and the Feature Flags sections on /ui/clients/{id} and /ui/applications/{id|code}.
	FeatureFlags    pages.FeatureFlagStore
	FeatureFlagApps pages.FeatureFlagApps
	FeatureFlagOps  pages.FeatureFlagCommands

	// DashboardStats and OpenAPISync back the dashboard (/ui/dashboard); its
	// event-type and role syncs run EventTypeOps and RoleOps. A nil OpenAPISync
	// leaves the OpenAPI sync out, a nil DashboardStats shows the counts as
	// unavailable.
	DashboardStats pages.DashboardStatsStore
	OpenAPISync    pages.OpenAPISyncer

	// SignInUpstream, when set, mounts the new sign-in pages under /ui/auth
	// (docs/ui/README.md, "Sign-in pages"). It is the platform's router: each
	// step of a sign-in is one in-process call to the public endpoint the
	// current sign-in uses, so the rules are theirs. Nil leaves the pages out.
	SignInUpstream http.Handler

	// FormDestination, when set, lets a sign-in that ends at a registered
	// OAuth client's redirect_uri answer a direct 303 instead of a page that
	// navigates itself: the sign-in documents allow that one origin in their
	// CSP form-action. Nil keeps the page for every destination outside /ui.
	FormDestination pages.FormDestination

	// TwoFactor, when set, mounts the two-factor and passkey sign-in pages
	// (/ui/auth/2fa, /ui/auth/passkey) and the signed-in security page
	// (/ui/auth/security). Mount sets its Shell.
	TwoFactor *pages.AuthMFA
}

// Mount registers /ui and everything under it on r.
func Mount(r chi.Router, cfg Config) error {
	sh := &shell.Shell{DisplayName: cfg.DisplayName, Version: cfg.Version, Flashes: pages.FlashMessages, CookieSecure: cfg.CookieSecure, Features: shell.Features{Ingestion: cfg.IngestionEnabled}}
	// The shell wears the platform's theme as the SPA's does (the sidebar logo,
	// the platform name in the title), read through the platform's router.
	var brand *pages.AppBrand
	if cfg.SignInUpstream != nil {
		brand = &pages.AppBrand{Upstream: cfg.SignInUpstream}
		sh.Branding = brand.Branding
	}
	csrf, err := guard.CSRF(cfg.TrustedOrigins, sh.Deny)
	if err != nil {
		return err
	}
	r.Route("/ui", func(r chi.Router) {
		// Static, public, long-cached: no session needed (the sign-in pages
		// use them too). The handler compresses each file once and keeps it.
		r.Handle("/assets/*", uiassets.Handler())

		// The sign-in pages are what a caller without a session reaches: no
		// session guard, but the same compression, headers and CSRF check.
		if cfg.SignInUpstream != nil {
			r.Group(func(r chi.Router) {
				r.Use(compress.Handler, platformmw.CorrelationID, guard.SecurityHeaders, csrf, withSprite)
				(&pages.SignIn{Upstream: cfg.SignInUpstream, Authenticate: cfg.Authenticate, FormDestination: cfg.FormDestination}).Mount(r)
			})
		}

		// The two-factor and passkey pages are reached from the sign-in, so
		// without a session either (the challenge is held by its own cookie).
		if cfg.TwoFactor != nil {
			cfg.TwoFactor.Shell = sh
			// The login theme, as the SPA's login page shows these steps.
			cfg.TwoFactor.Upstream = cfg.SignInUpstream
			cfg.TwoFactor.FormDestination = cfg.FormDestination
			r.Group(func(r chi.Router) {
				r.Use(compress.Handler, platformmw.CorrelationID, guard.SecurityHeaders, csrf, withSprite)
				cfg.TwoFactor.MountPublic(r)
				(&pages.AuthPasskeys{Upstream: cfg.SignInUpstream}).Mount(r)
			})
		}

		// sessionGuards is the guard chain of every signed-in page. The profile
		// group omits the role-less gate: a user without a platform role may
		// reach their own profile (and the security page it links to) only.
		sessionGuards := func(roleless bool) []func(http.Handler) http.Handler {
			chain := []func(http.Handler) http.Handler{
				// Pages and Datastar streams go out compressed (Brotli or
				// gzip); every guard's own answer too.
				compress.Handler,
				platformmw.CorrelationID,
				cfg.Authenticate,
				guard.SecurityHeaders,
				csrf,
				guard.RequireSession,
			}
			if !roleless {
				chain = append(chain, guard.ProfileOnly(sh.Deny))
			}
			return append(chain, withSprite)
		}

		r.Group(func(r chi.Router) {
			r.Use(sessionGuards(true)...)
			if cfg.TwoFactor != nil {
				cfg.TwoFactor.MountSession(r)
			}
			if cfg.SignInUpstream != nil {
				(&pages.Profile{
					Upstream: cfg.SignInUpstream, Principals: cfg.DeveloperUsers, Credentials: cfg.DeveloperUserOps,
					Security: cfg.TwoFactor, Shell: sh,
				}).Mount(r)
			}
		})

		r.Group(func(r chi.Router) {
			r.Use(sessionGuards(false)...)
			r.Get("/", func(w http.ResponseWriter, r *http.Request) {
				http.Redirect(w, r, sh.Landing(auth.FromContext(r.Context())), http.StatusFound)
			})
			r.Post("/logout", signOut(cfg.CookieSecure, cfg.OnSignOut, cfg.SessionEnder))
			(&pages.Dashboard{Stats: cfg.DashboardStats, EventTypes: cfg.EventTypeOps, Roles: cfg.RoleOps, OpenAPI: cfg.OpenAPISync, Shell: sh}).Mount(r)
			(&pages.DispatchPools{Pools: cfg.DispatchPools, Ops: cfg.DispatchPoolOps, Clients: cfg.Clients, Shell: sh}).Mount(r)
			(&pages.Connections{Connections: cfg.Connections, Ops: cfg.ConnectionOps, Clients: cfg.Clients, ServiceAccounts: cfg.ServiceAccounts, Shell: sh}).Mount(r)
			(&pages.EventTypes{Store: cfg.EventTypes, Ops: cfg.EventTypeOps, Apps: cfg.Applications, Shell: sh}).Mount(r)
			(&pages.Subscriptions{Subs: cfg.Subscriptions, Ops: cfg.SubscriptionOps, Pools: cfg.DispatchPools, Connections: cfg.Connections, ServiceAccounts: cfg.ServiceAccounts, EventTypes: cfg.EventTypes, Apps: cfg.Applications, Clients: cfg.Clients, Replays: cfg.SubscriptionReplays, ReplayOps: cfg.SubscriptionReplayOps, Shell: sh}).Mount(r)
			var flagsPage *pages.FeatureFlagsPage
			if cfg.FeatureFlags != nil {
				flagsPage = &pages.FeatureFlagsPage{
					Store:   cfg.FeatureFlags,
					Ops:     cfg.FeatureFlagOps,
					Apps:    cfg.FeatureFlagApps,
					Clients: cfg.ClientStore,
					Configs: cfg.ClientConfigs,
					Shell:   sh,
				}
				flagsPage.Mount(r)
			}
			var appFlagsReader pages.AppFlagsReader
			var clientFlagsReader pages.ClientFlagsReader
			if flagsPage != nil {
				appFlagsReader = flagsPage
				clientFlagsReader = flagsPage
			}
			(&pages.Applications{Apps: cfg.ApplicationStore, Ops: cfg.ApplicationOps, Logins: cfg.LoginClients, Docs: cfg.AppDocs, Flags: appFlagsReader, Publish: cfg.CredentialPublishing, Keys: cfg.SearchKeys, KeyOps: cfg.SearchKeyOps, Shell: sh}).Mount(r)
			(&pages.ClientsPage{Clients: cfg.ClientStore, Ops: cfg.ClientOps, Apps: cfg.ApplicationStore, Configs: cfg.ClientConfigs, Offboardings: cfg.ClientOffboardings, Flags: clientFlagsReader, Shell: sh}).Mount(r)
			(&pages.ScheduledJobs{Jobs: cfg.ScheduledJobs, Instances: cfg.ScheduledJobInstances, Ops: cfg.ScheduledJobOps, Clients: cfg.ClientStore, Apps: cfg.ApplicationStore, Shell: sh}).Mount(r)
			(&pages.DispatchJobs{Jobs: cfg.DispatchJobs, Ops: cfg.DispatchJobOps, Apps: cfg.DispatchJobApps, Subs: cfg.Subscriptions, Connections: cfg.Connections, Audit: cfg.DispatchJobAudit, Labels: cfg.DispatchJobLabels, Clients: cfg.ClientStore, ClientIdentifier: cfg.ClientIdentifier, MaxWindowDays: cfg.DispatchJobMaxWindow, PayloadFormBytes: cfg.DispatchJobPayloadFormBytes, Keys: cfg.DispatchKeys, KeyDefs: cfg.SearchKeys, KeyApps: cfg.ApplicationStore, Shell: sh}).Mount(r)
			(&pages.Events{Events: cfg.Events, Clients: cfg.ClientStore, Keys: cfg.EventKeys, KeyDefs: cfg.SearchKeys, KeyApps: cfg.ApplicationStore, Shell: sh}).Mount(r)
			(&pages.Processes{Store: cfg.Processes, Ops: cfg.ProcessOps, Shell: sh}).Mount(r)
			(&pages.ProcessRuns{Repo: cfg.ProcessManagers, Coordinator: cfg.ProcessCoordinator, Shell: sh}).Mount(r)
			(&pages.PlatformConfig{Config: cfg.PlatformConfig, Ops: cfg.PlatformConfigOps, Apps: cfg.Applications, ClientIdentifier: cfg.ClientIdentifier, Shell: sh}).Mount(r)
			(&pages.ThemeSettings{Config: cfg.PlatformConfig, Ops: cfg.PlatformConfigOps, Shell: sh, Brand: brand}).Mount(r)
			(&pages.ClientTheme{Clients: cfg.ClientStore, Config: cfg.PlatformConfig, Ops: cfg.PlatformConfigOps, Shell: sh}).Mount(r)
			(&pages.NamesSettings{Config: cfg.PlatformConfig, Ops: cfg.PlatformConfigOps, Shell: sh, Brand: brand}).Mount(r)
			(&pages.Docs{Source: cfg.Docs, Shell: sh}).Mount(r)
			(&pages.DebugEvents{Events: cfg.DebugEvents, Shell: sh}).Mount(r)
			(&pages.DebugDispatchJobs{Jobs: cfg.DebugDispatchJobs, Shell: sh}).Mount(r)
			// The functions area embeds the switches (trace.Switches) in its drawer.
			trace := &pages.FunctionTrace{Store: cfg.FunctionTrace, Ops: cfg.FunctionTraceOps, Shell: sh, Reauth: pages.ReauthWith(cfg.Authenticate)}
			trace.Mount(r)
			(&pages.Functions{Functions: cfg.Functions, Ops: cfg.FunctionOps, Zones: cfg.FunctionZones, Clients: cfg.Clients, ClientNames: cfg.ClientStore, Apps: cfg.ApplicationStore, ServiceAccounts: cfg.ServiceAccounts, Trace: trace, Shell: sh}).Mount(r)
			(&pages.PortalApps{Store: cfg.Portal, Ops: cfg.PortalOps, Clients: cfg.ClientStore, Shell: sh}).Mount(r)
			(&pages.PortalUsers{Store: cfg.Portal, Ops: cfg.PortalOps, Clients: cfg.ClientStore, Shell: sh}).Mount(r)
			(&pages.FieldWorkers{Store: cfg.Field, Ops: cfg.FieldOps, Clients: cfg.ClientStore, Photos: cfg.FieldPhotos, Shell: sh}).Mount(r)
			(&pages.FieldDevices{Store: cfg.Field, Ops: cfg.FieldOps, Clients: cfg.ClientStore, BaseURL: cfg.FieldBaseURL, Shell: sh}).Mount(r)
			(&pages.FieldPolicy{Store: cfg.Field, Ops: cfg.FieldOps, Clients: cfg.ClientStore, Photos: cfg.FieldPhotos, Attestation: cfg.FieldAttestation, Shell: sh}).Mount(r)
			(&pages.OAuthClients{Clients: cfg.OAuthClients, Ops: cfg.OAuthClientOps, Apps: cfg.ApplicationStore, ClientNames: cfg.ClientStore, Portal: cfg.Portal, Publish: cfg.CredentialPublishing, Accounts: cfg.ServiceAccountStore, SigningAlgs: cfg.SigningAlgs, Shell: sh}).Mount(r)
			(&pages.ResetApprovals{Service: cfg.ResetApprovals, Shell: sh}).Mount(r)
			(&pages.IdentityProviders{Store: cfg.IdentityProviders, Ops: cfg.IdentityProviderOps, Roles: cfg.Roles, Clients: cfg.Clients, ClientNames: cfg.ClientStore, Certs: cfg.IdentityProviderCerts, CertOps: cfg.IdentityProviderCertOps, Issuer: cfg.IdentityProviderIssuer, Shell: sh}).Mount(r)
			(&pages.EmailDomains{Store: cfg.EmailDomains, Ops: cfg.EmailDomainOps, IdPs: cfg.IdentityProviders, Clients: cfg.Clients, ClientNames: cfg.ClientStore, Shell: sh}).Mount(r)
			(&pages.AuditLogPage{Store: cfg.Audit, Apps: cfg.ApplicationStore, Clients: cfg.ClientStore, Shell: sh}).Mount(r)
			(&pages.LoginAttempts{Store: cfg.LoginAttempts, Principals: cfg.LoginPrincipals, Shell: sh}).Mount(r)
			if cfg.Partitions != nil {
				(&pages.Partitions{Reader: cfg.Partitions, Shell: sh}).Mount(r)
			}
			if cfg.Push != nil {
				cfg.Push.Shell = sh
				cfg.Push.Mount(r)
			}
			if cfg.Usage != nil {
				cfg.Usage.Shell = sh
				cfg.Usage.Mount(r)
			}
			if cfg.Mail != nil {
				cfg.Mail.Shell = sh
				cfg.Mail.Mount(r)
			}
			(&pages.CorsOrigins{Store: cfg.Cors, Ops: cfg.CorsOps, Shell: sh}).Mount(r)
			if cfg.Descriptors != nil {
				(&pages.DispatchJobDescriptors{Store: cfg.Descriptors, Ops: cfg.DescriptorOps, Apps: cfg.DescriptorApps, Shell: sh}).Mount(r)
			}
			(&pages.RolesPage{Store: cfg.Roles, Ops: cfg.RoleOps, Permissions: cfg.Permissions, Apps: cfg.Applications, Shell: sh}).Mount(r)
			(&pages.PermissionsPage{Catalogue: cfg.Permissions, Apps: cfg.Applications, Shell: sh}).Mount(r)
			(&pages.ServiceAccounts{Accounts: cfg.ServiceAccountStore, Ops: cfg.ServiceAccountOps, Principals: cfg.ServicePrincipals, OAuthClients: cfg.ServiceOAuthClients, Roles: cfg.ServiceAccountRoles, Clients: cfg.ClientStore, Apps: cfg.ApplicationStore, Connections: cfg.Connections, ConnectionOps: cfg.ConnectionOps, Publish: cfg.CredentialPublishing, Shell: sh}).Mount(r)
			(&pages.Users{Users: cfg.Users, Roles: cfg.UserRoles, Clients: cfg.ClientStore, SyntheticDomain: cfg.UserSyntheticDomain, Shell: sh}).Mount(r)
			(&pages.Developer{Apps: cfg.DeveloperApps, Specs: cfg.DeveloperSpecs, EventTypes: cfg.DeveloperEventTypes, Processes: cfg.Processes, Shell: sh}).Mount(r)
			(&pages.DeveloperUsers{Store: cfg.DeveloperUsers, Ops: cfg.DeveloperUserOps, Shell: sh}).Mount(r)
			if cfg.IngestionEnabled {
				(&pages.Ingestions{Store: cfg.Ingestions, Ops: cfg.IngestionOps, Apps: cfg.ApplicationStore, Clients: cfg.Clients, ClientNames: cfg.ClientStore, Shell: sh, Lease: cfg.IngestionLease, SecretRefs: cfg.IngestionSecretRefs}).Mount(r)
				activity := &pages.IngestionActivity{Store: cfg.IngestionTabs, Ops: cfg.IngestionTraceOps, Shell: sh}
				activity.Mount(r)
				(&pages.IngestionTabs{Store: cfg.IngestionTabs, Audit: cfg.IngestionAudit, Page: activity, Shell: sh}).Mount(r)
				(&pages.IngestionSets{Sets: cfg.IngestionSets, Ops: cfg.IngestionSetOps, Names: cfg.DisplayName, Shell: sh}).Mount(r)
				(&pages.IngestionTests{Store: cfg.IngestionTests, Resolver: cfg.IngestionResolver, Subject: cfg.IngestionTestSubject, Shell: sh}).Mount(r)
			}
			(&pages.ClientOptions{Clients: cfg.Clients, Shell: sh}).Mount(r)
		})

		// A wrong-method request (GET to a POST-only action such as /ui/logout)
		// is a 405 here. Left unset, chi falls back to the router's own
		// handler, which serves the SPA shell for a GET.
		r.MethodNotAllowed(func(w http.ResponseWriter, r *http.Request) {
			guard.SecurityHeaders(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				sh.Deny(w, r, http.StatusMethodNotAllowed, "That page does not take this kind of request.")
			})).ServeHTTP(w, r)
		})

		r.NotFound(func(w http.ResponseWriter, r *http.Request) {
			guard.SecurityHeaders(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				sh.Deny(w, r, http.StatusNotFound, "There is no page here (yet). The current UI has everything that has not been ported.")
			})).ServeHTTP(w, r)
		})
	})
	return nil
}

// withSprite makes kit icons reference the served, content-hashed sprite.
func withSprite(next http.Handler) http.Handler {
	sprite := uiassets.SpriteURL()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		next.ServeHTTP(w, r.WithContext(kit.WithSpriteURL(r.Context(), sprite)))
	})
}

// signOut clears the session cookie (the same attributes /auth/logout uses)
// and sends the browser to the login page: a 303 after a native form post,
// a Datastar redirect after an action.
func signOut(secure bool, onSignOut func(r *http.Request), ender platformmw.SessionEnder) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if onSignOut != nil {
			onSignOut(r)
		}
		platformmw.EndRequestSessions(r, ender)
		platformmw.ExpireSessionCookies(w, secure)
		if ds.IsDatastar(r) {
			_ = ds.NewSSE(w, r).Redirect(guard.LoginPath)
			return
		}
		http.Redirect(w, r, guard.LoginPath, http.StatusSeeOther)
	}
}
