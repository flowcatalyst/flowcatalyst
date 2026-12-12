// Package auth provides the authenticated-request context and the
// permission-check helpers used by every write handler.
//
// Conventions (see docs/conventions.md §1):
//   - CanRead<Resource>(ctx)   for GET
//   - CanCreate/Update/Delete  for the specific verbs
//   - CanWrite<Resource>       for any of create/update/delete
//   - RequireAnchor(ctx)       for anchor-only endpoints (reach, not authority)
//
// The check functions return a usecase.Error (Kind=Authorization) on
// failure so handlers can httperror.Write(err) without branching.
//
// Permission strings are the 4-segment `platform:<context>:<resource>:<action>`
// identifiers that are actually stored in iam_role_permissions and pinned by
// the SDK — byte-identical to seed/permissions.go.
// HasPermission matches them with `*` segment wildcards, so a role holding
// `platform:messaging:*:*` (or the super-admin `platform:*:*:*`) satisfies a
// concrete check. (The earlier short logical names like "READ_EVENT_TYPES"
// never matched any stored permission, locking out every non-anchor principal.)
package auth

import (
	"context"
	"slices"
	"strings"

	"github.com/flowcatalyst/go-sdk/usecase"
)

// Scope is the principal's top-level scope.
type Scope string

const (
	ScopeAnchor  Scope = "ANCHOR"
	ScopePartner Scope = "PARTNER"
	ScopeClient  Scope = "CLIENT"
)

// Permission identifiers used by the typed checks below. These MUST match
// seed/permissions.go — the stored iam_role_permissions rows reference
// exactly these strings.
const (
	// EventType (messaging context)
	permEventTypeView   = "platform:messaging:event-type:view"
	permEventTypeCreate = "platform:messaging:event-type:create"
	permEventTypeUpdate = "platform:messaging:event-type:update"
	permEventTypeDelete = "platform:messaging:event-type:delete"
	permEventTypeSync   = "platform:messaging:event-type:sync"
	permEventTypeManage = "platform:messaging:event-type:manage"
	// Connection (messaging)
	permConnectionView   = "platform:messaging:connection:view"
	permConnectionCreate = "platform:messaging:connection:create"
	permConnectionUpdate = "platform:messaging:connection:update"
	permConnectionDelete = "platform:messaging:connection:delete"
	permConnectionSync   = "platform:messaging:connection:sync"
	permConnectionManage = "platform:messaging:connection:manage"
	// Subscription (messaging)
	permSubscriptionView   = "platform:messaging:subscription:view"
	permSubscriptionCreate = "platform:messaging:subscription:create"
	permSubscriptionUpdate = "platform:messaging:subscription:update"
	permSubscriptionDelete = "platform:messaging:subscription:delete"
	permSubscriptionSync   = "platform:messaging:subscription:sync"
	permSubscriptionManage = "platform:messaging:subscription:manage"
	// DispatchPool (messaging)
	permDispatchPoolView   = "platform:messaging:dispatch-pool:view"
	permDispatchPoolCreate = "platform:messaging:dispatch-pool:create"
	permDispatchPoolUpdate = "platform:messaging:dispatch-pool:update"
	permDispatchPoolDelete = "platform:messaging:dispatch-pool:delete"
	permDispatchPoolSync   = "platform:messaging:dispatch-pool:sync"
	permDispatchPoolManage = "platform:messaging:dispatch-pool:manage"
	// DispatchJobDescriptor (messaging): the display names of dispatch job
	// codes (internal/platform/dispatchjobdescriptor).
	permDispatchJobDescriptorView   = "platform:messaging:dispatch-job-descriptor:view"
	permDispatchJobDescriptorCreate = "platform:messaging:dispatch-job-descriptor:create"
	permDispatchJobDescriptorUpdate = "platform:messaging:dispatch-job-descriptor:update"
	permDispatchJobDescriptorDelete = "platform:messaging:dispatch-job-descriptor:delete"
	// Process (messaging)
	permProcessView   = "platform:messaging:process:view"
	permProcessCreate = "platform:messaging:process:create"
	permProcessUpdate = "platform:messaging:process:update"
	permProcessDelete = "platform:messaging:process:delete"
	permProcessSync   = "platform:messaging:process:sync"
	// Client (admin)
	permAdminClientView       = "platform:admin:client:view"
	permAdminClientCreate     = "platform:admin:client:create"
	permAdminClientUpdate     = "platform:admin:client:update"
	permAdminClientDelete     = "platform:admin:client:delete"
	permAdminClientActivate   = "platform:admin:client:activate"
	permAdminClientSuspend    = "platform:admin:client:suspend"
	permAdminClientDeactivate = "platform:admin:client:deactivate"
	// Families that were anchor-only with no permission gate until the anchor
	// bypass was withdrawn. Every code here already existed in the seed.
	permOAuthClientView             = "platform:auth:oauth-client:view"
	permOAuthClientCreate           = "platform:auth:oauth-client:create"
	permOAuthClientUpdate           = "platform:auth:oauth-client:update"
	permOAuthClientDelete           = "platform:auth:oauth-client:delete"
	permOAuthClientRegenerateSecret = "platform:auth:oauth-client:regenerate-secret"
	permIdpView                     = "platform:iam:idp:view"
	permIdpCreate                   = "platform:iam:idp:create"
	permIdpUpdate                   = "platform:iam:idp:update"
	permIdpDelete                   = "platform:iam:idp:delete"
	permAnchorDomainView            = "platform:admin:anchor-domain:view"
	permAnchorDomainCreate          = "platform:admin:anchor-domain:create"
	permAnchorDomainUpdate          = "platform:admin:anchor-domain:update"
	permAnchorDomainDelete          = "platform:admin:anchor-domain:delete"
	permClientAuthConfigView        = "platform:auth:client-auth-config:view"
	permClientAuthConfigCreate      = "platform:auth:client-auth-config:create"
	permClientAuthConfigUpdate      = "platform:auth:client-auth-config:update"
	permClientAuthConfigDelete      = "platform:auth:client-auth-config:delete"
	permEmailDomainMappingView      = "platform:iam:email-domain-mapping:view"
	permEmailDomainMappingCreate    = "platform:iam:email-domain-mapping:create"
	permEmailDomainMappingUpdate    = "platform:iam:email-domain-mapping:update"
	permEmailDomainMappingDelete    = "platform:iam:email-domain-mapping:delete"
	permAdminConfigView             = "platform:admin:config:view"
	permAdminConfigUpdate           = "platform:admin:config:update"
	permAdminConfigReveal           = "platform:admin:config:reveal"
	permCorsOriginView              = "platform:admin:cors-origin:view"
	permCorsOriginCreate            = "platform:admin:cors-origin:create"
	permCorsOriginDelete            = "platform:admin:cors-origin:delete"
	permLoginAttemptView            = "platform:admin:login-attempt:view"
	permAppOpenApiView              = "platform:developer:application-openapi:view"
	// Application (admin)
	permApplicationView   = "platform:admin:application:view"
	permApplicationCreate = "platform:admin:application:create"
	permApplicationUpdate = "platform:admin:application:update"
	permApplicationDelete = "platform:admin:application:delete"

	permApplicationEnableClient  = "platform:admin:application:enable-client"
	permApplicationDisableClient = "platform:admin:application:disable-client"
	// Role (iam)
	permRoleView   = "platform:iam:role:view"
	permRoleCreate = "platform:iam:role:create"
	permRoleUpdate = "platform:iam:role:update"
	permRoleDelete = "platform:iam:role:delete"
	permRoleManage = "platform:iam:role:manage"
	// Application-service permissions. These are held by SDK service
	// accounts so an application can self-register its own resources via
	// the /api/applications/{appCode}/{resource}/sync endpoints. They sit
	// in the dedicated application-service context (not messaging/iam).
	permAppSvcEventTypeView      = "platform:application-service:event-type:view"
	permAppSvcEventTypeCreate    = "platform:application-service:event-type:create"
	permAppSvcEventTypeUpdate    = "platform:application-service:event-type:update"
	permAppSvcEventTypeDelete    = "platform:application-service:event-type:delete"
	permAppSvcRoleCreate         = "platform:application-service:role:create"
	permAppSvcRoleUpdate         = "platform:application-service:role:update"
	permAppSvcRoleDelete         = "platform:application-service:role:delete"
	permAppSvcProcessSync        = "platform:application-service:process:sync"
	permAppSvcConfigView         = "platform:application-service:config:view"
	permAppSvcConfigUpdate       = "platform:application-service:config:update"
	permAppSvcConfigReveal       = "platform:application-service:config:reveal"
	permAppSvcSubscriptionCreate = "platform:application-service:subscription:create"
	permAppSvcSubscriptionUpdate = "platform:application-service:subscription:update"
	permAppSvcSubscriptionDelete = "platform:application-service:subscription:delete"
	permAppSvcConnectionCreate   = "platform:application-service:connection:create"
	permAppSvcConnectionUpdate   = "platform:application-service:connection:update"
	permAppSvcConnectionDelete   = "platform:application-service:connection:delete"
	permAppSvcScheduledJobSync   = "platform:application-service:scheduled-job:sync"
	// permAppSvcScheduledJobFire lets an application's service account look up
	// and fire its own applications' scheduled jobs (and nothing broader).
	permAppSvcScheduledJobFire = "platform:application-service:scheduled-job:fire"
	// permAppSvcScheduledJobInstanceWrite is the SDK's report on a firing it
	// received (log line, completion), confined to its own applications' jobs.
	permAppSvcScheduledJobInstanceWrite = "platform:application-service:scheduled-job-instance:write"
	permAppSvcDocsSync                  = "platform:application-service:docs:sync"
	permAppSvcPushSync                  = "platform:application-service:push:sync"
	permAppSvcMetersSync                = "platform:application-service:meters:sync"
	permAppSvcMailTypesSync             = "platform:application-service:mail-types:sync"
	permAdminMailView                   = "platform:admin:mail:view"
	permAdminMailManage                 = "platform:admin:mail:manage"
	permAppSvcResourcesSync             = "platform:application-service:resources:sync"
	permAppSvcUsageCheck                = "platform:application-service:usage:check"
	permAppSvcUsageView                 = "platform:application-service:usage:view"
	permAdminUsageView                  = "platform:admin:usage:view"
	permAdminUsageManage                = "platform:admin:usage:manage"
	permAdminUsageAdjust                = "platform:admin:usage:adjust"
	permAppSvcFlagsSync                 = "platform:application-service:flags:sync"
	permAppSvcFlagsRead                 = "platform:application-service:flags:read"
	permAppSvcFlagsClientOverride       = "platform:application-service:flags:client-override"
	permAdminPushManage                 = "platform:admin:push:manage"
	permAdminPushView                   = "platform:admin:push:view"
	permAdminFlagsView                  = "platform:admin:flags:view"
	permAdminFlagsManage                = "platform:admin:flags:manage"
	permAppSvcApplicationView           = "platform:application-service:application:view"
	permAppSvcAppOpenApiSync            = "platform:application-service:application-openapi:sync"
	// Scoped reads and user/invitation administration for an application's
	// own admin pages (F20). Each is a narrow grant: a caller admitted only by
	// it is confined to the applications it is bound to by the handler.
	permAppSvcRoleView         = "platform:application-service:role:view"
	permAppSvcPermissionView   = "platform:application-service:permission:view"
	permAppSvcEventView        = "platform:application-service:event:view"
	permAppSvcDispatchJobView  = "platform:application-service:dispatch-job:view"
	permAppSvcUserView         = "platform:application-service:user:view"
	permAppSvcUserCreate       = "platform:application-service:user:create"
	permAppSvcInvitationView   = "platform:application-service:invitation:view"
	permAppSvcInvitationManage = "platform:application-service:invitation:manage"
	// The messaging view permissions the event and dispatch-job reads were
	// always gated on (unconfined by application).
	permMessagingEventView       = "platform:messaging:event:view"
	permMessagingDispatchJobView = "platform:messaging:dispatch-job:view"
	// Developer (application OpenAPI documents)
	permAppOpenApiSync   = "platform:developer:application-openapi:sync"
	permAppOpenApiManage = "platform:developer:application-openapi:manage"
	// Developer (self-service client_credentials API credential)
	permDeveloperAPICredentialManage = "platform:developer:api-credential:manage"
	// ServiceAccount (iam)
	permServiceAccountView   = "platform:iam:service-account:view"
	permServiceAccountCreate = "platform:iam:service-account:create"
	permServiceAccountUpdate = "platform:iam:service-account:update"
	permServiceAccountDelete = "platform:iam:service-account:delete"
	// Platform documentation (embedded docs/*.md served at /api/docs)
	permDocsView = "platform:admin:docs:view"
	// User / Principal (iam)
	permPortalUserView   = "platform:iam:portal-user:view"
	permPortalUserManage = "platform:iam:portal-user:manage"

	// Field-worker identity plane (docs/field-worker-identity-p1-spec.md).
	permFieldWorkerView   = "platform:iam:field-worker:view"
	permFieldWorkerManage = "platform:iam:field-worker:manage"
	// permFieldWorkerImpersonate: act as a worker (canImpersonate, sign-in codes).
	permFieldWorkerImpersonate = "platform:iam:field-worker:impersonate"
	permFieldDeviceView        = "platform:iam:field-device:view"
	permFieldDeviceManage      = "platform:iam:field-device:manage"
	permFieldTokenIntrospect   = "platform:iam:field-token:introspect"
	// permFieldPolicyLock: lock members of a client's field policy against
	// its applications' overrides; held by the platform administrator roles
	// only (docs/field-policy-application-overrides.md section 3).
	permFieldPolicyLock = "platform:iam:field-policy:lock"
	// permFieldPolicySharedWorkers: enable or disable per-application shared
	// field worker accounts; held by the platform administrator roles only.
	permFieldPolicySharedWorkers = "platform:iam:field-policy:shared-workers"

	permUserView        = "platform:iam:user:view"
	permUserCreate      = "platform:iam:user:create"
	permUserUpdate      = "platform:iam:user:update"
	permUserDelete      = "platform:iam:user:delete"
	permUserManage      = "platform:iam:user:manage"
	permUserAssignRoles = "platform:iam:user:assign-roles"
	// Changing a user's tier or client reach (owner ruling 2026-10-25).
	permUserManageAccess = "platform:iam:user:manage-access"
	// Clearing a user's 2FA (docs/auth-hardening-plan.md 8a).
	permUserReset2FA = "platform:iam:user:reset-2fa"
	// ScheduledJob (messaging)
	permScheduledJobView   = "platform:messaging:scheduled-job:view"
	permScheduledJobCreate = "platform:messaging:scheduled-job:create"
	permScheduledJobUpdate = "platform:messaging:scheduled-job:update"
	permScheduledJobDelete = "platform:messaging:scheduled-job:delete"
	permScheduledJobFire   = "platform:messaging:scheduled-job:fire"
	permScheduledJobSync   = "platform:messaging:scheduled-job:sync"
	permScheduledJobManage = "platform:messaging:scheduled-job:manage"
	// Function (function runner — docs/function-runner-plan.md §8.2): the
	// function subdomain, four segments like every platform permission
	// (platform:function:<resource>:<action>), so platform:*:*:* covers them.
	permFunctionView          = "platform:function:function:view"
	permFunctionManage        = "platform:function:function:manage"
	permFunctionPublish       = "platform:function:version:publish"
	permFunctionPromote       = "platform:function:alias:promote"
	permFunctionSecretManage  = "platform:function:secret:manage"
	permFunctionVersionInvoke = "platform:function:version:invoke"
	// permFunctionDomainManage and permFunctionRouteManage gate the public
	// routes surface (docs/function-runner-plan.md §8, "public routes"):
	// claiming a hostname zone, and pointing a route at a function. Claims
	// and routes are operator actions, not part of the ordinary
	// function-manage grant.
	permFunctionDomainManage = "platform:function:domain:manage"
	permFunctionRouteManage  = "platform:function:route:manage"
	// permFunctionRunnerControl gates the control-plane routes
	// (/control/functions/… — docs/function-runner-plan.md §8.3, WP5): a
	// deployed runner's own credential, never granted to a human role.
	permFunctionRunnerControl = "platform:function:runner:control"
	// permFunctionTrace* gate function trace logs
	// (docs/function-trace-design.md section 1): manage switches contexts on
	// and off, view reads records with request/response bodies withheld,
	// view-bodies reads the bodies and is also required to enable `http`.
	permFunctionTraceManage     = "platform:function:trace:manage"
	permFunctionTraceView       = "platform:function:trace:view"
	permFunctionTraceViewBodies = "platform:function:trace:view-bodies"
	// permFunctionTraceIndefinite switches a declared context on "until
	// switched off" (still capped at FC_FUNCTIONS_TRACE_INDEFINITE_MAX_DAYS).
	permFunctionTraceIndefinite = "platform:function:trace:indefinite"
	// App updates (docs/app-updates-design.md section 10): over-the-air
	// updates of an application's phone apps.
	permAppUpdateView    = "platform:app-update:update:view"
	permAppUpdatePublish = "platform:app-update:update:publish"
	permAppUpdateRollout = "platform:app-update:rollout:manage"
	// permAppInstallLinkManage gates the links people install a phone app's
	// binaries through (section 14): operators only, never an application's
	// service account.
	permAppInstallLinkManage = "platform:app-update:install-link:manage"
	// Ingestion (docs/ingestion-design.md section 4): the ingestion
	// subdomain, four segments like every platform permission.
	permIngestionView    = "platform:ingestion:ingestion:view"
	permIngestionCreate  = "platform:ingestion:ingestion:create"
	permIngestionUpdate  = "platform:ingestion:ingestion:update"
	permIngestionDelete  = "platform:ingestion:ingestion:delete"
	permIngestionPromote = "platform:ingestion:ingestion:promote"
	permIngestionTest    = "platform:ingestion:ingestion:test"
	// PermIngestionRoute is exported because the ingestion operations apply
	// it per source kind (a kind that declares it needs it), not per route.
	PermIngestionRoute       = "platform:ingestion:ingestion:route"
	permIngestionSetApply    = "platform:ingestion:set:apply"
	permIngestionRuntimeOper = "platform:ingestion:runtime:operate"
	// PermIngestionRuntimeIdentity gates saving an SQS or S3 source without
	// a credential, which the runtime fleet then reads with its own AWS
	// identity. Exported: the ingestion operations apply it per source.
	PermIngestionRuntimeIdentity = "platform:ingestion:ingestion:runtime-identity"
	// PermIngestionBindSecrets gates saving a definition that names secrets
	// and points them somewhere new (another host, other secrets): naming a
	// secret makes the runtime present it to the host the definition names.
	PermIngestionBindSecrets = "platform:ingestion:ingestion:bind-secrets"
	// permIngestionTrace* gate ingestion traces
	// (docs/ingestion-trace-design.md section 1, decision 8): manage switches
	// tracing on and off, view reads a record's metadata, view-bodies reads
	// headers, query strings, bodies, payload excerpts and error text and is
	// also required to switch tracing on.
	permIngestionTraceManage     = "platform:ingestion:trace:manage"
	permIngestionTraceView       = "platform:ingestion:trace:view"
	permIngestionTraceViewBodies = "platform:ingestion:trace:view-bodies"
	// Super-admin wildcard.
	permSuperAdmin = "platform:*:*:*"
)

// AuthContext carries the authenticated principal across the request.
// Attached to the request context by the auth middleware; handlers and
// use cases retrieve it via FromContext.
type AuthContext struct {
	PrincipalID string
	Email       string
	Scope       Scope
	// Clients is the set of tenant IDs this principal can access.
	Clients []string
	// Roles is the set of role codes assigned to this principal.
	Roles []string
	// Applications is the explicit set of application IDs this principal may
	// access (the iam_principal_application_access bindings). Ignored when
	// AllApplications is true.
	Applications []string
	// AllApplications grants access to every application (present and future) —
	// the application-axis analogue of the anchor client tier. When true the
	// principal is not restricted to Applications. Stored on the principal (not
	// derived from Scope), so an anchor-tier service account can still be
	// pinned to a single application.
	AllApplications bool
	// Permissions is the flattened set of permission codes from all roles.
	Permissions []string
	// PrincipalType is "USER" or "SERVICE" when known: session cookies are
	// always USER; bearers carry the token's "type" claim. Empty (legacy
	// tokens, dev test headers) = unknown, which the profile-only gate
	// treats as exempt.
	PrincipalType string
}

// PrincipalTypeUser marks an interactive human principal.
const PrincipalTypeUser = "USER"

// PrincipalTypeService marks a service account's principal (a bearer token
// minted by client_credentials for a service account).
const PrincipalTypeService = "SERVICE"

// IsRoleless reports a USER principal holding no platform role and no
// permission — someone who authenticated (an SSO JIT provision, a revoked
// admin) but was never given platform access. Such users may reach only
// their own profile (see middleware.ProfileOnlyWithoutRole).
func (a *AuthContext) IsRoleless() bool {
	return a != nil && a.PrincipalType == PrincipalTypeUser && len(a.Roles) == 0 && len(a.Permissions) == 0
}

// The boolean methods below are nil-receiver-safe and fail closed: an
// unauthenticated request (FromContext returns nil) has no scope, no
// tenants, and no permissions. Handlers still owe a Can*/Require* check
// for the 401/403 envelope — the guards here only ensure a missed check
// degrades to "no access" instead of a nil-deref panic.

// IsAnchor reports whether the principal has anchor scope.
func (a *AuthContext) IsAnchor() bool { return a != nil && a.Scope == ScopeAnchor }

// IsSuperAdmin reports whether the principal holds the super-admin wildcard
// permission (platform:*:*:*) — used
// by handlers (e.g. SDK openapi sync) that gate on the admin-all grant.
func (a *AuthContext) IsSuperAdmin() bool { return a.HasPermission(permSuperAdmin) }

// CanAccessClient reports whether the principal has access to a specific tenant.
func (a *AuthContext) CanAccessClient(clientID string) bool {
	if a == nil {
		return false
	}
	if a.IsAnchor() {
		return true
	}
	return slices.Contains(a.Clients, clientID)
}

// IsApplicationScoped reports whether the principal is restricted to an explicit
// set of applications (i.e. it does NOT hold all-applications access). An
// application-scoped principal — e.g. an application service account — may only
// act on applications in its Applications list, even at anchor tier.
func (a *AuthContext) IsApplicationScoped() bool {
	return a != nil && !a.AllApplications
}

// CanAccessApplication reports whether the principal may act on the application
// with the given id. True when it holds all-applications access, or when the id
// is in its explicit Applications list. This is the application-axis analogue of
// CanAccessClient and is the single rule resource-level authorization uses to
// confine app-scoped principals (e.g. application service accounts) to their own
// application(s).
func (a *AuthContext) CanAccessApplication(applicationID string) bool {
	if a == nil {
		return false
	}
	if a.AllApplications {
		return true
	}
	return slices.Contains(a.Applications, applicationID)
}

// HasPermission reports whether the principal carries a permission that
// satisfies code. A held permission may contain `*` segment wildcards
// (e.g. a role granting `platform:messaging:*:*`, or super-admin
// `platform:*:*:*`); such a permission matches any concrete code with the
// same segment count whose non-wildcard segments are equal.
func (a *AuthContext) HasPermission(code string) bool {
	if a == nil {
		return false
	}
	for _, p := range a.Permissions {
		if permissionMatches(p, code) {
			return true
		}
	}
	return false
}

// Grants reports whether any permission pattern in held satisfies required
// (wildcard-aware, via permissionMatches). Exposed so the token-mint path can
// narrow a requested OAuth scope down to a principal's permission ceiling
// using the exact same matching rule that enforcement uses — a requested
// permission is granted only if the ceiling already authorizes it, so a scope
// request can never escalate beyond the principal's roles.
func Grants(held []string, required string) bool {
	for _, p := range held {
		if permissionMatches(p, required) {
			return true
		}
	}
	return false
}

// permissionMatches reports whether a held permission pattern satisfies the
// required permission. Segment counts must match; each held segment must be
// "*" or equal the required segment.
func permissionMatches(held, required string) bool {
	if held == required {
		return true
	}
	h := strings.Split(held, ":")
	r := strings.Split(required, ":")
	if len(h) != len(r) {
		return false
	}
	for i := range h {
		if h[i] != "*" && h[i] != r[i] {
			return false
		}
	}
	return true
}

// ctxKey is the private context key for AuthContext.
type ctxKey struct{}

// WithContext attaches an AuthContext to ctx. The auth middleware calls this.
func WithContext(ctx context.Context, a *AuthContext) context.Context {
	return context.WithValue(ctx, ctxKey{}, a)
}

// FromContext retrieves the AuthContext, or nil if none is attached.
func FromContext(ctx context.Context) *AuthContext {
	v, _ := ctx.Value(ctxKey{}).(*AuthContext)
	return v
}

// NewExecutionContext builds a usecase.ExecutionContext seeded from the
// principal on ctx. When the request is unauthenticated the principal id is
// empty — the use case's Authorize phase rejects that before anything is
// committed, so handlers can build the context without a nil check. This is
// the single seam through which write handlers derive the execution context
// for usecaseop.Run.
func NewExecutionContext(ctx context.Context) usecase.ExecutionContext {
	principalID := ""
	if a := FromContext(ctx); a != nil {
		principalID = a.PrincipalID
	}
	return usecase.NewExecutionContext(principalID)
}

// ── Check helpers ──────────────────────────────────────────────────────────

// RequireAnchor errors if the principal is not anchor-scoped.
func RequireAnchor(a *AuthContext) error {
	if a == nil {
		return usecase.Authorization("UNAUTHENTICATED", "authentication required")
	}
	if !a.IsAnchor() {
		return usecase.Authorization("ANCHOR_REQUIRED", "anchor scope required")
	}
	return nil
}

// RequireUserAdmin authorizes a user-management action on a principal owned by
// targetClientID. can is the permission check for the operation
// (CanCreatePrincipals, CanUpdatePrincipals, ...). Anchors pass for any target.
// A non-anchor caller (e.g. a client-administrator) must both hold that
// permission AND be able to access the target user's client — so a
// CLIENT/PARTNER-scoped admin is confined to their own client(s) by
// CanAccessClient. A nil targetClientID means a platform/no-client user, which
// only an anchor may manage (matching the rule that platform admins are
// OIDC-federated and not client-administered).
func RequireUserAdmin(a *AuthContext, targetClientID *string, can func(*AuthContext) error) error {
	if a == nil {
		return usecase.Authorization("UNAUTHENTICATED", "authentication required")
	}
	// An anchor's reach covers every target, but it still needs the
	// permission from its roles — reach is not authority.
	if a.IsAnchor() {
		return can(a)
	}
	if targetClientID == nil {
		return usecase.Authorization("ANCHOR_REQUIRED", "anchor scope required for platform users")
	}
	if !a.CanAccessClient(*targetClientID) {
		return usecase.Authorization("SCOPE_FORBIDDEN", "no access to this user's client")
	}
	return can(a)
}

// CanViewDashboardStats gates the dashboard's aggregate counts: a view over
// clients and applications, so either family's view permission grants it.
//
// It replaces the former IsAdmin ("anchor OR the super-admin wildcard"), which
// was the last place scope stood in for authority. Its only real caller was
// this one route.
func CanViewDashboardStats(a *AuthContext) error {
	return requireAny(a, permAdminClientView, permApplicationView)
}

// CanAccessScope reports whether the caller may access a resource owned by the
// given client (nil clientID = platform-level → anchor/super-admin only). The
// boolean form of CheckScopeAccess, for filtering list results.
func CanAccessScope(a *AuthContext, clientID *string) bool {
	if a == nil {
		return false
	}
	if clientID != nil {
		return a.CanAccessClient(*clientID)
	}
	return a.IsAnchor() || a.IsSuperAdmin()
}

// FilterClientScoped returns the items visible to a under the standard
// list rule: platform-scoped items (nil client id) are visible to any
// caller holding the read permission the handler already checked;
// client-scoped items additionally require CanAccessClient. Not every
// list uses this rule — principal's is inverted (non-anchors must NOT
// see platform users) — so only adopt it where the hand-rolled loop had
// the exact `cid == nil || CanAccessClient(*cid)` shape.
func FilterClientScoped[T any](a *AuthContext, items []T, clientID func(*T) *string) []T {
	out := make([]T, 0, len(items))
	for i := range items {
		if cid := clientID(&items[i]); cid == nil || a.CanAccessClient(*cid) {
			out = append(out, items[i])
		}
	}
	return out
}

// CheckScopeAccess enforces per-resource scope on a by-id operation, on top of
// the coarse Can* permission check: a client/tenant-scoped resource (clientID
// non-nil) requires the caller can access that client; a platform-level
// resource (clientID nil) requires anchor or super-admin. Without this a
// non-anchor principal holding e.g. "update subscriptions" could mutate another
// tenant's resource by guessing its id.
func CheckScopeAccess(a *AuthContext, clientID *string) error {
	if a == nil {
		return usecase.Authorization("UNAUTHENTICATED", "authentication required")
	}
	if CanAccessScope(a, clientID) {
		return nil
	}
	if clientID != nil {
		return usecase.Authorization("SCOPE_FORBIDDEN", "no access to this resource's client")
	}
	return usecase.Authorization("SCOPE_FORBIDDEN", "anchor scope required for this resource")
}

// requirePermission is the generic helper.
//
// Permission only — scope is NOT authority. An anchor-scoped principal used to
// pass every permission gate here, which fused the two axes: scope says which
// tenants a principal may act for, and its roles say what it may do. Fused,
// every provisioned service account (all anchor-scoped) held every admin
// permission its role never granted, and anchor staff carrying a read-only role
// could write. The bootstrap admin is unaffected: it holds the super-admin
// wildcard, which HasPermission matches.
func requirePermission(a *AuthContext, perm string) error {
	if a == nil {
		return usecase.Authorization("UNAUTHENTICATED", "authentication required")
	}
	if a.HasPermission(perm) {
		return nil
	}
	return usecase.Authorization("PERMISSION_REQUIRED", "permission required: "+perm)
}

// CanWritePermission is the public alias used by ad-hoc handlers (e.g.
// SDK batch ingest) where the permission name isn't covered by a typed
// Can* helper. Callers pass the full 4-segment permission string.
func CanWritePermission(a *AuthContext, perm string) error { return requirePermission(a, perm) }

// requireAny returns nil if the principal has ANY of perms. Permission only,
// for the same reason as requirePermission: anchor scope is reach, not
// authority.
func requireAny(a *AuthContext, perms ...string) error {
	if a == nil {
		return usecase.Authorization("UNAUTHENTICATED", "authentication required")
	}
	if slices.ContainsFunc(perms, a.HasPermission) {
		return nil
	}
	return usecase.Authorization("PERMISSION_REQUIRED", "one of: "+joinPerms(perms))
}

func joinPerms(p []string) string {
	var out strings.Builder
	for i, s := range p {
		if i > 0 {
			out.WriteString(", ")
		}
		out.WriteString(s)
	}
	return out.String()
}

// ── Event and dispatch-job reads (F20) ────────────────────────────────────

// CanReadEvents is the coarse guard on the event read endpoints. Admits the
// messaging view permission (as always) and the application-service view an
// application's service account holds. A caller admitted only by the second is
// confined by the handler to the events of the applications it is bound to
// (CanReadAllEvents false).
func CanReadEvents(a *AuthContext) error {
	return requireAny(a, permMessagingEventView, permAppSvcEventView)
}

// CanReadAllEvents reports whether the principal reads events without the
// per-application confinement: it holds the messaging view permission.
func CanReadAllEvents(a *AuthContext) bool {
	return a != nil && a.HasPermission(permMessagingEventView)
}

// CanReadDispatchJobs is CanReadEvents for dispatch jobs.
func CanReadDispatchJobs(a *AuthContext) error {
	return requireAny(a, permMessagingDispatchJobView, permAppSvcDispatchJobView)
}

// The dispatch-job write actions each have their own permission (they were all
// gated on dispatch-job:view until the split). redrive-completed is the
// dangerous one — it re-delivers jobs that already succeeded — and is never
// implied by the others.
const (
	// DispatchJobRequeuePerm: requeue by ids, requeue by filter and its preview.
	DispatchJobRequeuePerm = "platform:messaging:dispatch-job:requeue"
	// DispatchJobRedriveCompletedPerm: additionally required by a requeue that
	// sets redriveCompleted (re-delivering COMPLETED jobs).
	DispatchJobRedriveCompletedPerm = "platform:messaging:dispatch-job:redrive-completed"
	// DispatchJobCancelPerm: POST /dispatch-jobs/{id}/cancel.
	DispatchJobCancelPerm = "platform:messaging:dispatch-job:cancel"
	// DispatchJobCompletePerm: POST /dispatch-jobs/{id}/complete.
	DispatchJobCompletePerm = "platform:messaging:dispatch-job:complete"
	// DispatchJobEditPayloadPerm: PUT /dispatch-jobs/{id}/payload.
	DispatchJobEditPayloadPerm = "platform:messaging:dispatch-job:edit-payload"
)

// CanReadAllDispatchJobs reports whether the principal reads dispatch jobs
// without the per-application confinement: it holds the messaging view
// permission.
func CanReadAllDispatchJobs(a *AuthContext) bool {
	return a != nil && a.HasPermission(permMessagingDispatchJobView)
}

// ── Application user and invitation administration (F20) ──────────────────

// CanReadApplicationUsers guards the application-scoped user reads: the
// application-service user:view an application's service account holds, or the
// IAM user view. The route confines either to the application in its path.
func CanReadApplicationUsers(a *AuthContext) error {
	return requireAny(a, permAppSvcUserView, permUserView)
}

// CanInviteApplicationUsers guards creating (inviting) a user for an
// application: the application-service user:create or the IAM user create.
func CanInviteApplicationUsers(a *AuthContext) error {
	return requireAny(a, permAppSvcUserCreate, permUserCreate)
}

// CanReadApplicationInvitations guards listing pending invitations.
func CanReadApplicationInvitations(a *AuthContext) error {
	return requireAny(a, permAppSvcInvitationView, permAppSvcInvitationManage, permUserView)
}

// CanManageApplicationInvitations guards resending and revoking an invitation.
func CanManageApplicationInvitations(a *AuthContext) error {
	return requireAny(a, permAppSvcInvitationManage, permUserCreate)
}

// ── EventType permission checks ───────────────────────────────────────────
// CanReadEventTypes is the coarse guard on the event-type read endpoints.
// Admits the messaging view permission, and the application-service view an
// SDK service account holds. A caller admitted only by the second is confined
// by the handler to the event types of the applications it is bound to.
func CanReadEventTypes(a *AuthContext) error {
	return requireAny(a, permEventTypeView, permAppSvcEventTypeView)
}

// CanReadAllEventTypes reports whether the principal reads event types without
// the per-application confinement (it holds the messaging view permission).
func CanReadAllEventTypes(a *AuthContext) bool {
	return a != nil && a.HasPermission(permEventTypeView)
}

// CanAddEventTypeSchema guards adding a schema version to an event type.
// Adding a version updates the event type, so the messaging grant is update
// (not any of create/update/delete). The application-service create/update an
// SDK service account holds are kept as they were (the SDK pushes its event
// schemas this way). A caller admitted only by the latter is confined by the
// handler to the event types of the applications it is bound to.
func CanAddEventTypeSchema(a *AuthContext) error {
	return requireAny(a, permEventTypeUpdate, permAppSvcEventTypeCreate, permAppSvcEventTypeUpdate)
}

// CanWriteAllEventTypes reports whether the principal versions event types
// without the per-application confinement: it holds the messaging update
// permission.
func CanWriteAllEventTypes(a *AuthContext) bool {
	return a != nil && a.HasPermission(permEventTypeUpdate)
}
func CanCreateEventTypes(a *AuthContext) error { return requirePermission(a, permEventTypeCreate) }
func CanUpdateEventTypes(a *AuthContext) error { return requirePermission(a, permEventTypeUpdate) }
func CanDeleteEventTypes(a *AuthContext) error { return requirePermission(a, permEventTypeDelete) }

// CanSyncEventTypes guards POST /api/applications/{appCode}/event-types/sync.
// Admits admin sync/manage plus the
// application-service create/update/delete permissions an SDK service
// account holds. Per-application scope is enforced inside the use case.
func CanSyncEventTypes(a *AuthContext) error {
	return requireAny(a,
		permEventTypeSync, permEventTypeManage,
		permAppSvcEventTypeCreate, permAppSvcEventTypeUpdate, permAppSvcEventTypeDelete)
}

// CanSyncPlatformEventTypes guards the anchor-only "Sync Platform Events"
// (POST /bff/event-types/sync-platform), which rewrites the platform's own
// event-type catalogue: anchor reach, then the event-type sync (or manage)
// permission. Anchor scope alone is reach, not authority.
func CanSyncPlatformEventTypes(a *AuthContext) error {
	if err := RequireAnchor(a); err != nil {
		return err
	}
	return requireAny(a, permEventTypeSync, permEventTypeManage)
}

func CanWriteEventTypes(a *AuthContext) error {
	return requireAny(a, permEventTypeCreate, permEventTypeUpdate, permEventTypeDelete)
}

// ── Connection permissions ───────────────────────────────────────────────
func CanReadConnections(a *AuthContext) error { return requirePermission(a, permConnectionView) }

func CanCreateConnections(a *AuthContext) error { return requirePermission(a, permConnectionCreate) }

func CanUpdateConnections(a *AuthContext) error { return requirePermission(a, permConnectionUpdate) }

func CanDeleteConnections(a *AuthContext) error { return requirePermission(a, permConnectionDelete) }

func CanWriteConnections(a *AuthContext) error {
	return requireAny(a, permConnectionCreate, permConnectionUpdate, permConnectionDelete)
}

// ── Subscription permissions ─────────────────────────────────────────────
func CanReadSubscriptions(a *AuthContext) error { return requirePermission(a, permSubscriptionView) }

func CanCreateSubscriptions(a *AuthContext) error {
	return requirePermission(a, permSubscriptionCreate)
}

func CanUpdateSubscriptions(a *AuthContext) error {
	return requirePermission(a, permSubscriptionUpdate)
}

func CanDeleteSubscriptions(a *AuthContext) error {
	return requirePermission(a, permSubscriptionDelete)
}

func CanWriteSubscriptions(a *AuthContext) error {
	return requireAny(a, permSubscriptionCreate, permSubscriptionUpdate, permSubscriptionDelete)
}

// ── Dispatch pool permissions ────────────────────────────────────────────
func CanReadDispatchPools(a *AuthContext) error { return requirePermission(a, permDispatchPoolView) }

func CanCreateDispatchPools(a *AuthContext) error {
	return requirePermission(a, permDispatchPoolCreate)
}

func CanUpdateDispatchPools(a *AuthContext) error {
	return requirePermission(a, permDispatchPoolUpdate)
}

func CanDeleteDispatchPools(a *AuthContext) error {
	return requirePermission(a, permDispatchPoolDelete)
}

func CanWriteDispatchPools(a *AuthContext) error {
	return requireAny(a, permDispatchPoolCreate, permDispatchPoolUpdate, permDispatchPoolDelete)
}

// ── Dispatch job descriptor permissions ─────────────────────────────────
func CanReadDispatchJobDescriptors(a *AuthContext) error {
	return requirePermission(a, permDispatchJobDescriptorView)
}

func CanCreateDispatchJobDescriptors(a *AuthContext) error {
	return requirePermission(a, permDispatchJobDescriptorCreate)
}

func CanUpdateDispatchJobDescriptors(a *AuthContext) error {
	return requirePermission(a, permDispatchJobDescriptorUpdate)
}

func CanDeleteDispatchJobDescriptors(a *AuthContext) error {
	return requirePermission(a, permDispatchJobDescriptorDelete)
}

// ── Process permissions ──────────────────────────────────────────────────
func CanReadProcesses(a *AuthContext) error   { return requirePermission(a, permProcessView) }
func CanCreateProcesses(a *AuthContext) error { return requirePermission(a, permProcessCreate) }
func CanUpdateProcesses(a *AuthContext) error { return requirePermission(a, permProcessUpdate) }
func CanDeleteProcesses(a *AuthContext) error { return requirePermission(a, permProcessDelete) }
func CanWriteProcesses(a *AuthContext) error {
	return requireAny(a, permProcessCreate, permProcessUpdate, permProcessDelete)
}

// ── Application permissions ──────────────────────────────────────────────
// CanReadApplications is the coarse guard on the application read endpoints.
// Admits the admin view permission, and the application-service view an SDK
// service account holds. The second is a narrower grant: a caller admitted
// only by it must also pass CanReadApplication for the application in hand.
func CanReadApplications(a *AuthContext) error {
	return requireAny(a, permApplicationView, permAppSvcApplicationView)
}

// CanReadAllApplications reports whether the principal may read applications
// without the per-application confinement, i.e. it holds the admin view
// permission. List endpoints use it to decide whether to filter.
func CanReadAllApplications(a *AuthContext) bool {
	return a != nil && a.HasPermission(permApplicationView)
}

// CanReadApplication is the resource-level rule for one application. The admin
// view permission reads any application, exactly as before the
// application-service grant existed. A principal that holds only the
// application-service view may read the applications it is bound to and no
// others (CanAccessApplication).
func CanReadApplication(a *AuthContext, applicationID string) error {
	if err := CanReadApplications(a); err != nil {
		return err
	}
	if CanReadAllApplications(a) || a.CanAccessApplication(applicationID) {
		return nil
	}
	return usecase.Authorization("APPLICATION_ACCESS_REQUIRED", "not authorised for this application")
}

func CanCreateApplications(a *AuthContext) error { return requirePermission(a, permApplicationCreate) }

func CanUpdateApplications(a *AuthContext) error { return requirePermission(a, permApplicationUpdate) }

func CanDeleteApplications(a *AuthContext) error { return requirePermission(a, permApplicationDelete) }

func CanWriteApplications(a *AuthContext) error {
	return requireAny(a, permApplicationCreate, permApplicationUpdate, permApplicationDelete)
}

// ── Role permissions ─────────────────────────────────────────────────────
func CanReadRoles(a *AuthContext) error { return requirePermission(a, permRoleView) }

// CanReadRolesConfined guards the /api/roles read routes (F21): the IAM role
// view, and the application-service role:view an application's service account
// holds. A caller admitted only by the second is confined by the handler to the
// roles of the applications it is bound to (CanReadAllRoles false).
func CanReadRolesConfined(a *AuthContext) error {
	return requireAny(a, permRoleView, permAppSvcRoleView)
}

// CanReadAllRoles reports whether the principal reads roles without the
// per-application confinement: it holds the IAM role view permission.
func CanReadAllRoles(a *AuthContext) bool { return a != nil && a.HasPermission(permRoleView) }

// CanReadPermissionCatalog guards the permission catalog reads: the IAM role
// view, and the application-service permission:view. The second is confined to
// the permissions of the caller's own applications (CanReadAllPermissions false).
func CanReadPermissionCatalog(a *AuthContext) error {
	return requireAny(a, permRoleView, permAppSvcPermissionView)
}

// CanReadAllPermissions reports whether the principal reads the whole permission
// catalog: it holds the IAM role view permission.
func CanReadAllPermissions(a *AuthContext) bool { return a != nil && a.HasPermission(permRoleView) }
func CanCreateRoles(a *AuthContext) error       { return requirePermission(a, permRoleCreate) }
func CanUpdateRoles(a *AuthContext) error       { return requirePermission(a, permRoleUpdate) }
func CanDeleteRoles(a *AuthContext) error       { return requirePermission(a, permRoleDelete) }
func CanWriteRoles(a *AuthContext) error {
	return requireAny(a, permRoleCreate, permRoleUpdate, permRoleDelete)
}

// CanSyncRoles guards POST /api/applications/{appCode}/roles/sync.
// Admits the iam manage/create/update/delete tier plus
// the application-service create/update/delete permissions an SDK service
// account holds. Per-application scope is enforced inside the use case.
func CanSyncRoles(a *AuthContext) error {
	return requireAny(a,
		permRoleManage, permRoleCreate, permRoleUpdate, permRoleDelete,
		permAppSvcRoleCreate, permAppSvcRoleUpdate, permAppSvcRoleDelete)
}

// CanSyncSubscriptions guards POST /api/applications/{appCode}/subscriptions/sync.
// Admits admin sync/manage plus the
// application-service create/update/delete permissions an SDK service account
// holds. Per-application scope is enforced inside the use case.
func CanSyncSubscriptions(a *AuthContext) error {
	return requireAny(a,
		permSubscriptionSync, permSubscriptionManage,
		permAppSvcSubscriptionCreate, permAppSvcSubscriptionUpdate, permAppSvcSubscriptionDelete)
}

// CanSyncConnections guards POST /api/applications/{appCode}/connections/sync.
// Admits admin sync/manage plus the
// application-service create/update/delete permissions an SDK service account
// holds. Per-application (and per-client) scope is enforced inside the use case.
func CanSyncConnections(a *AuthContext) error {
	return requireAny(a,
		permConnectionSync, permConnectionManage,
		permAppSvcConnectionCreate, permAppSvcConnectionUpdate, permAppSvcConnectionDelete)
}

// CanSyncPrincipals guards POST /api/applications/{appCode}/principals/sync.
// Admits admin-tier IAM user manage/create/update/
// delete or assign-roles (no application-service grant — users are global).
func CanSyncPrincipals(a *AuthContext) error {
	return requireAny(a,
		permUserManage, permUserCreate, permUserUpdate, permUserDelete, permUserAssignRoles)
}

// CanSyncScheduledJobs guards POST /api/applications/{appCode}/scheduled-jobs/sync.
// Admits the application-service
// scheduled-job sync permission plus admin sync/manage. The handler
// additionally enforces target-client access (or anchor for platform-scoped).
func CanSyncScheduledJobs(a *AuthContext) error {
	return requireAny(a,
		permAppSvcScheduledJobSync, permScheduledJobSync, permScheduledJobManage)
}

// CanReportScheduledJobInstances guards the runner's reports on a firing:
// POST /api/scheduled-jobs/instances/{instanceId}/log and /complete. Admits the
// messaging scheduled-job create/update/delete grants (as before), and the
// application-service scheduled-job-instance:write an SDK service account
// holds. A caller admitted only by the latter is confined by the handler to the
// instances of its own applications' jobs (CanReportScheduledJobInstance).
func CanReportScheduledJobInstances(a *AuthContext) error {
	return requireAny(a,
		permScheduledJobCreate, permScheduledJobUpdate, permScheduledJobDelete,
		permAppSvcScheduledJobInstanceWrite)
}

// CanReportScheduledJobInstance is the resource-level rule for one firing of a
// job owned by applicationID (nil: a job of no application). A holder of a
// messaging scheduled-job write grant reports on any firing, as before. A
// caller holding only the application-service grant reports only on firings of
// jobs of an application it is bound to (CanAccessApplication), the rule
// sdksync's requireAppAccess applies to the SDK's syncs.
func CanReportScheduledJobInstance(a *AuthContext, applicationID *string) error {
	if err := CanReportScheduledJobInstances(a); err != nil {
		return err
	}
	if a.HasPermission(permScheduledJobCreate) || a.HasPermission(permScheduledJobUpdate) ||
		a.HasPermission(permScheduledJobDelete) {
		return nil
	}
	if applicationID != nil && a.CanAccessApplication(*applicationID) {
		return nil
	}
	return usecase.Authorization("APPLICATION_ACCESS_REQUIRED", "not authorised for this scheduled job's application")
}

// CanFireScheduledJobsAny is the coarse guard for POST /api/scheduled-jobs/{id}/fire:
// the messaging fire grant, or the application-service fire grant an SDK
// service account holds. A caller admitted only by the latter is confined by
// CanFireScheduledJob to its own applications' jobs.
func CanFireScheduledJobsAny(a *AuthContext) error {
	return requireAny(a, permScheduledJobFire, permAppSvcScheduledJobFire)
}

// CanFireScheduledJob is the resource-level rule for firing one job owned by
// applicationID (nil: a job of no application). The messaging fire grant fires
// any job. A caller holding only the application-service fire grant fires only
// jobs of an application it is bound to (CanAccessApplication); a job of no
// application is refused.
func CanFireScheduledJob(a *AuthContext, applicationID *string) error {
	if err := CanFireScheduledJobsAny(a); err != nil {
		return err
	}
	if a.HasPermission(permScheduledJobFire) {
		return nil
	}
	if applicationID != nil && a.CanAccessApplication(*applicationID) {
		return nil
	}
	return usecase.Authorization("APPLICATION_ACCESS_REQUIRED", "not authorised for this scheduled job's application")
}

// CanLookUpScheduledJobs is the coarse guard for the single-job reads
// (GET /api/scheduled-jobs/{id} and /by-code/{code}): the messaging view grant,
// or an application-service grant (fire, or the existing scheduled-job:sync)
// that lets an SDK service account look up its own applications' jobs.
func CanLookUpScheduledJobs(a *AuthContext) error {
	return requireAny(a, permScheduledJobView, permAppSvcScheduledJobFire, permAppSvcScheduledJobSync)
}

// CanLookUpScheduledJob is the resource-level rule for reading one job owned by
// applicationID (nil: no application). It reports whether the caller may see
// the job at all: true for the messaging view grant; for a caller admitted only
// by an application-service grant, true only for a job of an application it is
// bound to. On false the handler answers 404 so another application's job is
// not revealed.
func CanLookUpScheduledJob(a *AuthContext, applicationID *string) bool {
	if a.HasPermission(permScheduledJobView) {
		return true
	}
	return applicationID != nil && a.CanAccessApplication(*applicationID)
}

// CanSyncProcesses guards POST /api/applications/{appCode}/processes/sync.
// Admits admin process:sync or the
// application-service process:sync permission an SDK service account holds.
func CanSyncProcesses(a *AuthContext) error {
	return requireAny(a, permProcessSync, permAppSvcProcessSync)
}

// CanSyncDispatchPools guards POST /api/applications/{appCode}/dispatch-pools/sync.
// Admits the messaging dispatch-pool sync/manage permission. The built-in
// application-service role holds the sync permission (F19), so an application's
// service account can sync its own pools. Pools are global rows matched by
// code, so the permission alone is not the confinement: the handler
// (requireAppAccess) limits the caller to its bound applications and the use
// case (SyncDispatchPools) to pools that application owns.
func CanSyncDispatchPools(a *AuthContext) error {
	return requireAny(a, permDispatchPoolSync, permDispatchPoolManage)
}

// CanSyncApplicationOpenAPI guards POST /api/applications/{appCode}/openapi/sync.
// Admits developer sync/manage plus the application-service sync permission an
// SDK service account holds. Per-application scope is enforced by the handler
// (requireAppAccess), so a service account can publish only the document of an
// application it is bound to.
func CanSyncApplicationOpenAPI(a *AuthContext) error {
	return requireAny(a, permAppOpenApiSync, permAppOpenApiManage, permAppSvcAppOpenApiSync)
}

// CanManageOwnDeveloperCredential guards the self-service developer
// client_credentials endpoints (set/rotate/revoke). Coarse permission at the
// controller; the use case's Authorize phase enforces the resource-level
// rule (caller may only target themselves, unless they're a user-admin
// acting on someone else's credential via the Developer Users admin page).
func CanManageOwnDeveloperCredential(a *AuthContext) error {
	return requirePermission(a, permDeveloperAPICredentialManage)
}

// ── Service account permissions ──────────────────────────────────────────
func CanReadServiceAccounts(a *AuthContext) error {
	return requirePermission(a, permServiceAccountView)
}

func CanCreateServiceAccounts(a *AuthContext) error {
	return requirePermission(a, permServiceAccountCreate)
}

func CanUpdateServiceAccounts(a *AuthContext) error {
	return requirePermission(a, permServiceAccountUpdate)
}

func CanDeleteServiceAccounts(a *AuthContext) error {
	return requirePermission(a, permServiceAccountDelete)
}

// CanProvisionApplicationServiceAccount guards
// POST /api/applications/{id}/provision-service-account (and the /ui button):
// anchor reach, service-account:create (it creates a service account and
// issues its credential) and application:update (it rewrites the
// application's service-account link), as Java and Rust gate it. It was
// anchor-only, so any anchor principal, an application's own service account
// included, could provision an account for any application and take its
// client secret.
func CanProvisionApplicationServiceAccount(a *AuthContext) error {
	if err := anchorWith(a, permServiceAccountCreate); err != nil {
		return err
	}
	return requirePermission(a, permApplicationUpdate)
}

// CanEnableApplicationForClient gates enabling an application for a client
// (both the application-side and client-side routes): anchor reach and
// application:enable-client. Application-scoped callers are additionally
// confined per application by the handler (RequireApplicationReach-style).
func CanEnableApplicationForClient(a *AuthContext) error {
	return anchorWith(a, permApplicationEnableClient)
}

// CanDisableApplicationForClient is the disable counterpart.
func CanDisableApplicationForClient(a *AuthContext) error {
	return anchorWith(a, permApplicationDisableClient)
}

// CanReplaceClientApplications gates the bulk replace of a client's enabled
// applications, which can both enable and disable: it needs both permissions.
func CanReplaceClientApplications(a *AuthContext) error {
	if err := CanEnableApplicationForClient(a); err != nil {
		return err
	}
	return requirePermission(a, permApplicationDisableClient)
}

// CanProvisionApplicationLoginClient gates provisioning a login OAuth client
// for an application: anchor reach and application:update.
func CanProvisionApplicationLoginClient(a *AuthContext) error {
	return anchorWith(a, permApplicationUpdate)
}

// RequireApplicationConfinement refuses an application-scoped caller (no
// all-applications access) that cannot access applicationID.
func RequireApplicationConfinement(a *AuthContext, applicationID string) error {
	if a.IsApplicationScoped() && !a.CanAccessApplication(applicationID) {
		return usecase.Authorization("APPLICATION_ACCESS_REQUIRED",
			"not authorised for this application")
	}
	return nil
}

// RequireAllApplications refuses an application-scoped caller outright, for
// operations that touch every application at once.
func RequireAllApplications(a *AuthContext) error {
	if a.IsApplicationScoped() {
		return usecase.Authorization("APPLICATION_ACCESS_REQUIRED",
			"all-applications access required")
	}
	return nil
}

func CanWriteServiceAccounts(a *AuthContext) error {
	return requireAny(a, permServiceAccountCreate, permServiceAccountUpdate, permServiceAccountDelete)
}

// ── Reach + authority ────────────────────────────────────────────────────

// anchorWith is the gate for a platform-owner route: anchor reach first, then
// the permission its roles must grant.
//
// These families were anchor-only and carried NO permission gate, which was
// invisible while anchor scope satisfied every gate. With that bypass gone,
// "anchor" alone would have meant any anchor principal — a read-only staff
// role, a provisioned service account — could write here.
func anchorWith(a *AuthContext, perm string) error {
	if err := RequireAnchor(a); err != nil {
		return err
	}
	return requirePermission(a, perm)
}

// ── Client (tenant) permissions ──────────────────────────────────────────
// Anchor-only by convention — tenant management is platform-owner work.
func CanReadClients(a *AuthContext) error   { return anchorWith(a, permAdminClientView) }
func CanCreateClients(a *AuthContext) error { return anchorWith(a, permAdminClientCreate) }
func CanUpdateClients(a *AuthContext) error { return anchorWith(a, permAdminClientUpdate) }
func CanDeleteClients(a *AuthContext) error { return anchorWith(a, permAdminClientDelete) }
func CanWriteClients(a *AuthContext) error {
	if err := RequireAnchor(a); err != nil {
		return err
	}
	return requireAny(a, permAdminClientCreate, permAdminClientUpdate, permAdminClientDelete)
}

// Lifecycle transitions have their own codes rather than folding into update:
// suspending a client stops its traffic, which is an operational act a
// role may grant without granting edits.
func CanActivateClients(a *AuthContext) error   { return anchorWith(a, permAdminClientActivate) }
func CanSuspendClients(a *AuthContext) error    { return anchorWith(a, permAdminClientSuspend) }
func CanDeactivateClients(a *AuthContext) error { return anchorWith(a, permAdminClientDeactivate) }

// ── OAuth client (auth) ──────────────────────────────────────────────────
func CanReadOAuthClients(a *AuthContext) error   { return anchorWith(a, permOAuthClientView) }
func CanCreateOAuthClients(a *AuthContext) error { return anchorWith(a, permOAuthClientCreate) }
func CanUpdateOAuthClients(a *AuthContext) error { return anchorWith(a, permOAuthClientUpdate) }
func CanDeleteOAuthClients(a *AuthContext) error { return anchorWith(a, permOAuthClientDelete) }

// CanRotateOAuthClientSecrets covers rotate, regenerate and revoke-previous:
// all three mint or withdraw a credential, which is the act the
// regenerate-secret code names.
func CanRotateOAuthClientSecrets(a *AuthContext) error {
	return anchorWith(a, permOAuthClientRegenerateSecret)
}

// ── Identity provider (iam) ──────────────────────────────────────────────
func CanReadIdentityProviders(a *AuthContext) error   { return anchorWith(a, permIdpView) }
func CanCreateIdentityProviders(a *AuthContext) error { return anchorWith(a, permIdpCreate) }
func CanUpdateIdentityProviders(a *AuthContext) error { return anchorWith(a, permIdpUpdate) }
func CanDeleteIdentityProviders(a *AuthContext) error { return anchorWith(a, permIdpDelete) }

// ── Anchor domain (admin) ────────────────────────────────────────────────
func CanReadAnchorDomains(a *AuthContext) error   { return anchorWith(a, permAnchorDomainView) }
func CanCreateAnchorDomains(a *AuthContext) error { return anchorWith(a, permAnchorDomainCreate) }
func CanUpdateAnchorDomains(a *AuthContext) error { return anchorWith(a, permAnchorDomainUpdate) }
func CanDeleteAnchorDomains(a *AuthContext) error { return anchorWith(a, permAnchorDomainDelete) }

// ── Client auth config (auth) ────────────────────────────────────────────
func CanReadAuthConfigs(a *AuthContext) error   { return anchorWith(a, permClientAuthConfigView) }
func CanCreateAuthConfigs(a *AuthContext) error { return anchorWith(a, permClientAuthConfigCreate) }
func CanUpdateAuthConfigs(a *AuthContext) error { return anchorWith(a, permClientAuthConfigUpdate) }
func CanDeleteAuthConfigs(a *AuthContext) error { return anchorWith(a, permClientAuthConfigDelete) }

// ── Email domain mapping (iam) ───────────────────────────────────────────
func CanReadEmailDomainMappings(a *AuthContext) error {
	return anchorWith(a, permEmailDomainMappingView)
}

func CanCreateEmailDomainMappings(a *AuthContext) error {
	return anchorWith(a, permEmailDomainMappingCreate)
}

func CanUpdateEmailDomainMappings(a *AuthContext) error {
	return anchorWith(a, permEmailDomainMappingUpdate)
}

func CanDeleteEmailDomainMappings(a *AuthContext) error {
	return anchorWith(a, permEmailDomainMappingDelete)
}

// ── Platform config (admin) ──────────────────────────────────────────────
// The per-application access GRANTS fold under the config codes: a grant is
// configuration about configuration, not a resource of its own. The property
// routes keep their own access-grant gate and are deliberately not covered
// here — a non-anchor grant holder acts there without a permission code.
func CanReadPlatformConfig(a *AuthContext) error   { return anchorWith(a, permAdminConfigView) }
func CanUpdatePlatformConfig(a *AuthContext) error { return anchorWith(a, permAdminConfigUpdate) }

// CanRevealPlatformConfigSecret gates reading a SECRET platform-config value
// in plaintext as a platform administrator. Reveal is not implied by
// view/update: a caller must hold platform:admin:config:reveal (super-admin's
// wildcard covers it), at anchor tier.
func CanRevealPlatformConfigSecret(a *AuthContext) error {
	return anchorWith(a, permAdminConfigReveal)
}

// RequireConfigView and RequireConfigUpdate gate reading and writing platform
// config (list, get; set, delete) for an anchor-tier caller. Anchor scope is
// reach, not authority: the caller must hold platform:admin:config:view|update,
// or, as an application's service account bound to specific applications (not
// all-applications access), platform:application-service:config:view|update,
// which the handler then confines to those applications. Callers below anchor
// tier are not decided here: the per-role access grants on the application
// (app_platform_config_access) gate them.
func RequireConfigView(a *AuthContext) error {
	return requireConfig(a, permAdminConfigView, permAppSvcConfigView)
}

// RequireConfigUpdate: see RequireConfigView.
func RequireConfigUpdate(a *AuthContext) error {
	return requireConfig(a, permAdminConfigUpdate, permAppSvcConfigUpdate)
}

func requireConfig(a *AuthContext, adminPerm, appPerm string) error {
	if a != nil && !a.IsAnchor() {
		return nil
	}
	adminErr := anchorWith(a, adminPerm)
	if adminErr == nil {
		return nil
	}
	if a.IsApplicationScoped() && a.HasPermission(appPerm) {
		return nil
	}
	return adminErr
}

// CanRevealApplicationConfigSecret is the application-service counterpart: a
// service account that holds platform:application-service:config:reveal. The
// permission is only half of the rule; the handler then confines the caller to
// the applications it is bound to and, below anchor tier, to the clients it may
// act for (see platformconfig/api authorizeReveal).
func CanRevealApplicationConfigSecret(a *AuthContext) error {
	return requirePermission(a, permAppSvcConfigReveal)
}

// ── CORS origin (admin) ──────────────────────────────────────────────────
func CanReadCorsOrigins(a *AuthContext) error   { return anchorWith(a, permCorsOriginView) }
func CanCreateCorsOrigins(a *AuthContext) error { return anchorWith(a, permCorsOriginCreate) }
func CanDeleteCorsOrigins(a *AuthContext) error { return anchorWith(a, permCorsOriginDelete) }

// ── Login attempts (admin) ───────────────────────────────────────────────
func CanReadLoginAttempts(a *AuthContext) error { return anchorWith(a, permLoginAttemptView) }

// ── Developer portal (developer) ─────────────────────────────────────────
func CanReadDeveloperPortal(a *AuthContext) error { return anchorWith(a, permAppOpenApiView) }
func CanSyncPlatformOpenAPI(a *AuthContext) error { return anchorWith(a, permAppOpenApiSync) }

// ── Principal (user) permissions ─────────────────────────────────────────
func CanReadPrincipals(a *AuthContext) error   { return requirePermission(a, permUserView) }
func CanCreatePrincipals(a *AuthContext) error { return requirePermission(a, permUserCreate) }
func CanUpdatePrincipals(a *AuthContext) error { return requirePermission(a, permUserUpdate) }
func CanDeletePrincipals(a *AuthContext) error { return requirePermission(a, permUserDelete) }

// CanAssignPrincipalRoles gates every change to a user's role set (replace,
// add one, remove one, the roles of a bulk-import row): user:assign-roles
// itself, not user:update (owner ruling 2026-10-11).
func CanAssignPrincipalRoles(a *AuthContext) error {
	return requirePermission(a, permUserAssignRoles)
}

// CanResetUserTwoFactor gates clearing a user's 2FA — their enrolled
// factors, recovery codes and trusted devices: the admin reset-2fa action, a
// send-password-reset that also resets 2FA, and approving a lost-device reset
// (whose link clears 2FA). user:reset-2fa itself, not user:update. Scope is
// checked separately (CanAccessScope / RequireUserAdmin), so a client
// administrator holding it reaches only their own clients' users.
func CanResetUserTwoFactor(a *AuthContext) error {
	return requirePermission(a, permUserReset2FA)
}

// CanManagePrincipalAccess gates every change to which clients a user
// reaches: the scope (CLIENT/PARTNER/ANCHOR, including creating a user with a
// non-CLIENT scope), the home-client association, and granting or revoking
// client access. Anchor tier AND user:manage-access (owner ruling
// 2026-10-25): anchor tier alone no longer suffices, and a client
// administrator never passes, whatever it holds.
func CanManagePrincipalAccess(a *AuthContext) error {
	return anchorWith(a, permUserManageAccess)
}

func CanWritePrincipals(a *AuthContext) error {
	return requireAny(a, permUserCreate, permUserUpdate, permUserDelete)
}

// ── Portal-user permissions (docs/portal-identity-plan.md Phase 2.5 v2) ──
// The portal identity plane is CLIENT-delegable: the caller needs access to
// the target client AND the portal-user permission, whatever its tier. Anchor
// reach covers every client but is not authority: an anchor without the
// permission (a read-only staff role, an application's service account) is
// refused, so a client manages its own portal population and nobody else's.

// CanReadPortalUsers authorizes listing a client's portal identities.
func CanReadPortalUsers(a *AuthContext, clientID string) error {
	if a == nil {
		return usecase.Authorization("UNAUTHENTICATED", "authentication required")
	}
	if !a.CanAccessClient(clientID) {
		return usecase.Authorization("SCOPE_FORBIDDEN", "no access to this client")
	}
	return requireAny(a, permPortalUserView, permPortalUserManage)
}

// CanManagePortalUsers authorizes ensure/invite, suspension, and deletion of
// a client's portal identities.
func CanManagePortalUsers(a *AuthContext, clientID string) error {
	if a == nil {
		return usecase.Authorization("UNAUTHENTICATED", "authentication required")
	}
	if !a.CanAccessClient(clientID) {
		return usecase.Authorization("SCOPE_FORBIDDEN", "no access to this client")
	}
	return requirePermission(a, permPortalUserManage)
}

// ── Field-worker identity permissions ────────────────────────────────────
// Like the portal-user permissions these are CLIENT-delegable: the caller
// needs the permission AND access to the target client. Unlike them, scope
// alone never passes - an anchor needs the permission too (requirePermission's
// rule: scope is reach, roles are authority). Application confinement of
// service accounts is enforced per resource in the use cases.

func fieldClientGate(a *AuthContext, clientID string, perms ...string) error {
	if a == nil {
		return usecase.Authorization("UNAUTHENTICATED", "authentication required")
	}
	if err := requireAny(a, perms...); err != nil {
		return err
	}
	if !a.CanAccessClient(clientID) {
		return usecase.Authorization("SCOPE_FORBIDDEN", "no access to this client")
	}
	return nil
}

// CanReadFieldWorkers authorizes listing and reading a client's field workers.
func CanReadFieldWorkers(a *AuthContext, clientID string) error {
	return fieldClientGate(a, clientID, permFieldWorkerView, permFieldWorkerManage)
}

// CanManageFieldWorkers authorizes ensure, update, PIN reset, unlock, suspend,
// grants and deletion of a client's field workers.
func CanManageFieldWorkers(a *AuthContext, clientID string) error {
	return fieldClientGate(a, clientID, permFieldWorkerManage)
}

// CanImpersonateFieldWorkers authorizes the impersonation powers over a
// client's field workers: granting canImpersonate and minting console sign-in
// codes for a real (non-test) worker.
func CanImpersonateFieldWorkers(a *AuthContext, clientID string) error {
	return fieldClientGate(a, clientID, permFieldWorkerImpersonate)
}

// CanSignInAsFieldWorker authorizes a console sign-in code for a worker:
// the impersonate permission, or (for a test identity only) manage. A service
// account may mint codes for test identities only.
func CanSignInAsFieldWorker(a *AuthContext, clientID string, testIdentity bool) error {
	if testIdentity {
		return fieldClientGate(a, clientID, permFieldWorkerImpersonate, permFieldWorkerManage)
	}
	if err := fieldClientGate(a, clientID, permFieldWorkerImpersonate); err != nil {
		return err
	}
	if a.PrincipalType != PrincipalTypeUser {
		return usecase.Authorization("PRINCIPAL_NOT_HUMAN",
			"only a human principal may sign in as a real field worker; service accounts may do so for test identities")
	}
	return nil
}

// CanReadFieldDevices authorizes listing and reading a client's field devices
// and its field policy.
func CanReadFieldDevices(a *AuthContext, clientID string) error {
	return fieldClientGate(a, clientID, permFieldDeviceView, permFieldDeviceManage)
}

// CanManageFieldDevices authorizes enrolment codes, device suspend/activate/
// revoke, and the client's field policy.
func CanManageFieldDevices(a *AuthContext, clientID string) error {
	return fieldClientGate(a, clientID, permFieldDeviceManage)
}

// CanReadFieldPolicyOverrides authorizes reading the applications' overrides
// of a client's field policy: the field-worker or field-device view or manage
// permission (an application's service account holds field-worker manage) for
// the client. The use case confines an application-confined caller to its own
// applications (docs/field-policy-application-overrides.md section 5).
func CanReadFieldPolicyOverrides(a *AuthContext, clientID string) error {
	return fieldClientGate(a, clientID, permFieldWorkerView, permFieldWorkerManage, permFieldDeviceView, permFieldDeviceManage)
}

// CanManageFieldPolicyOverrides authorizes setting and clearing an
// application's override of a client's field policy: field-worker or
// field-device manage for the client; the use case confines an
// application-confined caller to its own application.
func CanManageFieldPolicyOverrides(a *AuthContext, clientID string) error {
	return fieldClientGate(a, clientID, permFieldWorkerManage, permFieldDeviceManage)
}

// CanLockFieldPolicy authorizes setting a client's field-policy locks: the
// dedicated permission (platform administrators only) for a client the caller
// may act for.
func CanLockFieldPolicy(a *AuthContext, clientID string) error {
	return fieldClientGate(a, clientID, permFieldPolicyLock)
}

// CanManageFieldSharedWorkers authorizes enabling or disabling per-application
// shared field worker accounts: the dedicated permission (platform
// administrators only) for a client the caller may act for.
func CanManageFieldSharedWorkers(a *AuthContext, clientID string) error {
	return fieldClientGate(a, clientID, permFieldPolicySharedWorkers)
}

// CanIntrospectFieldTokens authorizes the permission only; the caller then
// checks the token's own client with CanAccessClient.
func CanIntrospectFieldTokens(a *AuthContext) error {
	return requirePermission(a, permFieldTokenIntrospect)
}

// ── Platform documentation ───────────────────────────────────────────────
// CanReadPlatformDocs gates the embedded docs surface (/api/docs). Anchors
// pass (requirePermission convention — platform staff); the grant exists so
// the surface stays administrators-only for client-scoped users and
// confined tokens, and can be widened later by seeding more roles.
func CanReadPlatformDocs(a *AuthContext) error { return requirePermission(a, permDocsView) }

// CanSyncAppDocs guards POST /api/applications/{appCode}/docs/sync — the
// SDK surface where an application pushes its documentation pages. Anchors
// pass; SDK service accounts hold the application-service grant (and are
// confined to their own app by requireAppAccess at the handler).
func CanSyncAppDocs(a *AuthContext) error { return requireAny(a, permAppSvcDocsSync) }

// CanSyncPush guards POST /api/applications/{appCode}/push/sync — where an application replaces
// its push gateway rules and ticket keys (docs/push-gateway-spec.md section 8). SDK service
// accounts hold the application-service grant and are confined to their own application by
// requireAppAccess at the handler.
func CanSyncPush(a *AuthContext) error { return requireAny(a, permAppSvcPushSync) }

// CanReadClientStates guards GET /api/applications/{appCode}/client-states
// (docs/client-lifecycle-spec.md section 3.3): an application's service account
// holds it through platform:application-service. The handler confines the
// caller to the applications it reaches and, below anchor tier, to the clients
// it may act for.
func CanReadClientStates(a *AuthContext) error {
	return requirePermission(a, permAppSvcClientStateView)
}

// permAppSvcClientStateView reads the clients an application has an
// entitlement row for, with their state.
const permAppSvcClientStateView = "platform:application-service:client-state:view"

// CanSyncMeters guards POST /api/applications/{appCode}/meters/sync (docs/metering-spec.md
// section 2). Application service accounts hold the grant and are confined to their own
// application by requireAppAccess at the handler.
func CanSyncMeters(a *AuthContext) error { return requireAny(a, permAppSvcMetersSync) }

// CanSyncResources guards POST /api/applications/{appCode}/resources/sync
// (docs/mcp-auth-spec.md section 2). Application service accounts hold the grant and are
// confined to their own application by requireAppAccess at the handler.
func CanSyncResources(a *AuthContext) error { return requireAny(a, permAppSvcResourcesSync) }

// CanCheckUsage guards POST /api/usage/check (docs/metering-spec.md section 5.2). The handler
// confines the caller to its own applications' meters and the clients it reaches and they serve.
func CanCheckUsage(a *AuthContext) error { return requireAny(a, permAppSvcUsageCheck) }

// CanReadOwnUsageStatements guards an application service account's read of a statement (spec
// section 6.1): the handler confines it to clients its application serves and to its own lines.
func CanReadOwnUsageStatements(a *AuthContext) error { return requireAny(a, permAppSvcUsageView) }

// CanViewUsage guards the operator's and a billing system's reads of metering (meters, quotas,
// every statement, adjustments): anchor scope and the view permission, which manage and adjust
// imply. The application-service role holds none of them.
func CanViewUsage(a *AuthContext) error {
	if err := RequireAnchor(a); err != nil {
		return err
	}
	return requireAny(a, permAdminUsageView, permAdminUsageManage, permAdminUsageAdjust)
}

// CanManageUsageQuotas guards setting and removing quotas: anchor scope, the manage permission,
// and a person (an operator act, never a service account's, whatever role it is given).
func CanManageUsageQuotas(a *AuthContext) error { return requireUsageOperator(a, permAdminUsageManage) }

// CanAdjustUsage guards recording an adjustment: as CanManageUsageQuotas, with the adjust
// permission.
func CanAdjustUsage(a *AuthContext) error { return requireUsageOperator(a, permAdminUsageAdjust) }

func requireUsageOperator(a *AuthContext, perm string) error {
	if err := RequireAnchor(a); err != nil {
		return err
	}
	if a.PrincipalType == PrincipalTypeService {
		return usecase.Authorization("OPERATOR_REQUIRED", "this is an operator's act; a service account cannot do it")
	}
	return requirePermission(a, perm)
}

// CanSyncMailTypes guards POST /api/applications/{appCode}/mail-types/sync (docs/mail-spec.md
// section 2.2). Application service accounts hold the grant and are confined to their own
// application by requireAppAccess at the handler.
func CanSyncMailTypes(a *AuthContext) error { return requireAny(a, permAppSvcMailTypesSync) }

// CanViewMail guards the operator's reads of mail (types, limits, pauses, domains, senders,
// suppressions, deliveries, settings): anchor scope and the view permission, which manage implies.
// The application-service role holds neither (docs/mail-spec.md section 10).
func CanViewMail(a *AuthContext) error {
	if err := RequireAnchor(a); err != nil {
		return err
	}
	return requireAny(a, permAdminMailView, permAdminMailManage)
}

// CanManageMail guards every operator write of mail: anchor scope, the manage permission, and a
// person (an operator act, never a service account's, whatever role it is given).
func CanManageMail(a *AuthContext) error { return requireUsageOperator(a, permAdminMailManage) }

// CanOffboardClients guards an operator's announcement, list and cancel of a
// client's offboardings (docs/client-lifecycle-spec.md section 5.2): anchor
// tier, access to every application (an application's own service account is
// confined to its application), a human principal, and
// platform:admin:client:offboard, which no built-in role but super-admin
// holds. A service account is refused whatever its roles grant.
func CanOffboardClients(a *AuthContext) error {
	if err := anchorWith(a, permAdminClientOffboard); err != nil {
		return err
	}
	if err := RequireAllApplications(a); err != nil {
		return err
	}
	if a.PrincipalType != PrincipalTypeUser {
		return usecase.Authorization("PRINCIPAL_NOT_HUMAN",
			"only a human operator may offboard a client")
	}
	return nil
}

// CanClaimClientOffboardings and CanReportClientOffboardings guard an
// application's claim and report of an offboarding (section 6): its service
// account holds both through platform:application-service. The handler
// confines the caller to the applications it reaches.
func CanClaimClientOffboardings(a *AuthContext) error {
	return requirePermission(a, permAppSvcClientOffboardingClaim)
}

func CanReportClientOffboardings(a *AuthContext) error {
	return requirePermission(a, permAppSvcClientOffboardingReport)
}

const (
	permAdminClientOffboard           = "platform:admin:client:offboard"
	permAppSvcClientOffboardingClaim  = "platform:application-service:client-offboarding:claim"
	permAppSvcClientOffboardingReport = "platform:application-service:client-offboarding:report"
)

// CanManagePush guards the operator's edit of an application's push limits and pause: the
// permission, and anchor scope (the settings are the operator's call, not the application's).
func CanManagePush(a *AuthContext) error {
	if err := RequireAnchor(a); err != nil {
		return err
	}
	return requirePermission(a, permAdminPushManage)
}

// CanViewPush guards the push console pages (applications, live, recent pushes): anchor scope
// and the view permission, which the manage permission implies.
func CanViewPush(a *AuthContext) error {
	if err := RequireAnchor(a); err != nil {
		return err
	}
	return requireAny(a, permAdminPushView, permAdminPushManage)
}

// CanWriteIdentityProviders covers any of the three IdP writes, for callers
// that gate a mixed handler. The per-verb checks are above.
func CanWriteIdentityProviders(a *AuthContext) error {
	if err := RequireAnchor(a); err != nil {
		return err
	}
	return requireAny(a, permIdpCreate, permIdpUpdate, permIdpDelete)
}

// ── Scheduled job permissions ────────────────────────────────────────────
func CanReadScheduledJobs(a *AuthContext) error { return requirePermission(a, permScheduledJobView) }

func CanCreateScheduledJobs(a *AuthContext) error {
	return requirePermission(a, permScheduledJobCreate)
}

func CanUpdateScheduledJobs(a *AuthContext) error {
	return requirePermission(a, permScheduledJobUpdate)
}

func CanDeleteScheduledJobs(a *AuthContext) error {
	return requirePermission(a, permScheduledJobDelete)
}

func CanWriteScheduledJobs(a *AuthContext) error {
	return requireAny(a, permScheduledJobCreate, permScheduledJobUpdate, permScheduledJobDelete)
}

func CanFireScheduledJobs(a *AuthContext) error { return requirePermission(a, permScheduledJobFire) }

// ── App updates (docs/app-updates-design.md section 10) ─────────────────────

// CanReadAppUpdates gates reading updates, branches and what is live.
func CanReadAppUpdates(a *AuthContext) error { return requirePermission(a, permAppUpdateView) }

// CanPublishAppUpdates gates uploading update files and registering updates,
// and uploading and registering binaries (what a build pipeline publishes).
func CanPublishAppUpdates(a *AuthContext) error { return requirePermission(a, permAppUpdatePublish) }

// CanManageAppInstallLinks gates creating, replacing and removing install links.
func CanManageAppInstallLinks(a *AuthContext) error {
	return requirePermission(a, permAppInstallLinkManage)
}

// CanManageAppUpdateRollouts gates changing a rollout, republishing and rolling back.
func CanManageAppUpdateRollouts(a *AuthContext) error {
	return requirePermission(a, permAppUpdateRollout)
}

// CheckAppUpdateReach is the resource check of every app-update route: anchor
// scope (an update reaches every client's phones, so a client-scoped principal
// may not act whatever it holds) and reach to the application (an
// application's service account only its own; an operator any).
func CheckAppUpdateReach(a *AuthContext, applicationID string) error {
	if !a.IsAnchor() {
		return usecase.Authorization("SCOPE_FORBIDDEN", "app updates need anchor scope")
	}
	if !a.CanAccessApplication(applicationID) {
		return usecase.Authorization("SCOPE_FORBIDDEN", "no access to this application")
	}
	return nil
}

// ── Function permissions (function runner) ───────────────────────────────
// The plan names one coarse "manage" permission for create/update/delete
// (no separate create/update/delete grants, unlike dispatch-pool/scheduled-job)
// — docs/function-runner-plan.md §8.2.
func CanReadFunctions(a *AuthContext) error  { return requirePermission(a, permFunctionView) }
func CanWriteFunctions(a *AuthContext) error { return requirePermission(a, permFunctionManage) }
func CanPublishFunctions(a *AuthContext) error {
	return requirePermission(a, permFunctionPublish)
}

func CanPromoteFunctions(a *AuthContext) error {
	return requirePermission(a, permFunctionPromote)
}

func CanManageFunctionSecrets(a *AuthContext) error {
	return requirePermission(a, permFunctionSecretManage)
}

func CanInvokeFunctionVersions(a *AuthContext) error {
	return requirePermission(a, permFunctionVersionInvoke)
}

// CanManageFunctionDomains gates claiming/releasing a public-routes hostname
// zone (docs/function-runner-plan.md §8, "public routes") — an operator
// action, not delegated by the ordinary function-manage grant.
func CanManageFunctionDomains(a *AuthContext) error {
	return requirePermission(a, permFunctionDomainManage)
}

// CanManageFunctionRoutes gates writing a function's public routes.
func CanManageFunctionRoutes(a *AuthContext) error {
	return requirePermission(a, permFunctionRouteManage)
}

// CanManageFunctionTrace gates switching a function's trace contexts on and off.
func CanManageFunctionTrace(a *AuthContext) error {
	return requirePermission(a, permFunctionTraceManage)
}

// CanViewFunctionTrace gates reading a function's trace contexts and records.
func CanViewFunctionTrace(a *AuthContext) error {
	return requirePermission(a, permFunctionTraceView)
}

// CanEnableFunctionTraceIndefinite gates switching a declared trace context on
// "until switched off" (in addition to CanManageFunctionTrace).
func CanEnableFunctionTraceIndefinite(a *AuthContext) error {
	return requirePermission(a, permFunctionTraceIndefinite)
}

// CanViewFunctionTraceBodies reports whether a may read the sensitive parts of
// trace records: captured request and response bodies, headers and query
// strings, log lines and the data of author trace records (and enable the
// `http` context). Not an error-returning gate: a viewer without it still
// reads the records' metadata, the sensitive parts withheld.
func CanViewFunctionTraceBodies(a *AuthContext) bool {
	return requirePermission(a, permFunctionTraceViewBodies) == nil
}

// RequireFunctionTraceBodies gates enabling the `http` context.
func RequireFunctionTraceBodies(a *AuthContext) error {
	return requirePermission(a, permFunctionTraceViewBodies)
}

// CanControlFunctionRunner gates the control plane a function runner polls
// (docs/function-runner-plan.md §8.3, WP5): desired state, heartbeat,
// artifact download, event emit. Anchor-only in addition to the permission
// (see the handlers), the same posture as CanReadDispatchPools's use on
// /api/dispatch/router-config — the desired document spans every client's
// function secrets and DSNs in the pool, so it is never client-delegable.
func CanControlFunctionRunner(a *AuthContext) error {
	return requirePermission(a, permFunctionRunnerControl)
}

// ── Ingestion permissions ────────────────────────────────────────────────
// Permission only: scope is reach, not authority. Below anchor tier the caller
// then sees and changes only the ingestions of its own clients, and an
// application-scoped service account only its own application's; the
// ingestion package's reach checks apply that.
func CanReadIngestions(a *AuthContext) error    { return requirePermission(a, permIngestionView) }
func CanCreateIngestions(a *AuthContext) error  { return requirePermission(a, permIngestionCreate) }
func CanUpdateIngestions(a *AuthContext) error  { return requirePermission(a, permIngestionUpdate) }
func CanDeleteIngestions(a *AuthContext) error  { return requirePermission(a, permIngestionDelete) }
func CanPromoteIngestions(a *AuthContext) error { return requirePermission(a, permIngestionPromote) }
func CanTestIngestions(a *AuthContext) error    { return requirePermission(a, permIngestionTest) }

// CanManageIngestionTrace gates switching an ingestion's tracing on and off.
func CanManageIngestionTrace(a *AuthContext) error {
	return requirePermission(a, permIngestionTraceManage)
}

// CanViewIngestionTrace gates reading an ingestion's trace window and records.
func CanViewIngestionTrace(a *AuthContext) error {
	return requirePermission(a, permIngestionTraceView)
}

// CanViewIngestionTraceBodies reports whether a may read the sensitive parts
// of trace records: headers, query strings, bodies, payload excerpts and error
// text. Not an error-returning gate: a viewer without it still reads the
// records' metadata, the sensitive parts withheld.
func CanViewIngestionTraceBodies(a *AuthContext) bool {
	return requirePermission(a, permIngestionTraceViewBodies) == nil
}

// RequireIngestionTraceBodies gates switching tracing on: capture records
// bodies, so whoever starts it must be allowed to read them.
func RequireIngestionTraceBodies(a *AuthContext) error {
	return requirePermission(a, permIngestionTraceViewBodies)
}

// CanApplyIngestionSets gates applying or releasing an ingestion set.
func CanApplyIngestionSets(a *AuthContext) error { return requirePermission(a, permIngestionSetApply) }

// CanOperateIngestionRuntime gates the runtime API an ingestion runtime's
// service account calls.
func CanOperateIngestionRuntime(a *AuthContext) error {
	return requirePermission(a, permIngestionRuntimeOper)
}

// RequireIngestionRuntime is the runtime API's whole caller check (owner
// ruling 2026-10-25): the permission, and a principal that is a runtime and
// nothing else. That is a service account (no person runs a runtime), at
// anchor tier (the runtime serves every client, so a client-tier token is a
// forged or mis-provisioned one), and not bound to any application (one fleet
// serves every application's ingestions; an application's own service
// account, or one confined to a list of applications, is not a runtime's).
// An account with access to every application is not bound to one.
func RequireIngestionRuntime(a *AuthContext) error {
	if err := requirePermission(a, permIngestionRuntimeOper); err != nil {
		return err
	}
	switch {
	case a.PrincipalType != PrincipalTypeService:
		return usecase.Authorization("INGESTION_RUNTIME_SERVICE_ACCOUNT_REQUIRED",
			"the ingestion runtime API is for a runtime's service account; this principal is not a service account")
	case !a.IsAnchor():
		return usecase.Authorization("INGESTION_RUNTIME_ANCHOR_REQUIRED",
			"the ingestion runtime API needs an anchor-tier service account; this one is linked to clients")
	case !a.AllApplications && len(a.Applications) > 0:
		return usecase.Authorization("INGESTION_RUNTIME_APPLICATION_BOUND",
			"the ingestion runtime API needs a service account that belongs to no application; this one is bound to one")
	}
	return nil
}

// CanIngestionRuntimeIdentity gates a source the runtime reads with its own
// cloud identity (PermIngestionRuntimeIdentity).
func CanIngestionRuntimeIdentity(a *AuthContext) error {
	return requirePermission(a, PermIngestionRuntimeIdentity)
}

// CanBindIngestionSecrets gates pointing named secrets at a source
// (PermIngestionBindSecrets).
func CanBindIngestionSecrets(a *AuthContext) error {
	return requirePermission(a, PermIngestionBindSecrets)
}

// ── Feature Flags ──────────────────────────────────────────────────────────

// IsFeatureFlagOperator reports whether a holds operator-level authority over
// feature flags (anchor scope + platform:admin:flags:manage).
func IsFeatureFlagOperator(a *AuthContext) bool {
	return a != nil && a.IsAnchor() && a.HasPermission(permAdminFlagsManage)
}

// CanSyncFeatureFlags guards POST /api/applications/{appCode}/flags/sync.
// Application service accounts hold platform:application-service:flags:sync and
// are confined to their bound applications.
func CanSyncFeatureFlags(a *AuthContext) error {
	return requireAny(a, permAppSvcFlagsSync, permAdminFlagsManage)
}

// CanReadFeatureFlagSnapshot guards GET /api/applications/{appCode}/flags/snapshot
// and GET /api/applications/{appCode}/flags/watch.
func CanReadFeatureFlagSnapshot(a *AuthContext) error {
	return requireAny(a, permAppSvcFlagsRead, permAdminFlagsView, permAdminFlagsManage)
}

// CanViewFeatureFlags guards the operator feature-flag read API and console pages:
// anchor scope plus platform:admin:flags:view (implied by manage).
func CanViewFeatureFlags(a *AuthContext) error {
	if err := RequireAnchor(a); err != nil {
		return err
	}
	return requireAny(a, permAdminFlagsView, permAdminFlagsManage)
}

// CanManageFeatureFlags guards operator-only feature-flag mutations (master kill
// switch, global default, global rules, locks, deleting orphaned flags).
func CanManageFeatureFlags(a *AuthContext) error {
	if err := RequireAnchor(a); err != nil {
		return err
	}
	return requirePermission(a, permAdminFlagsManage)
}

// CanSetFeatureFlagClientOverride guards PUT/DELETE
// /api/applications/{appCode}/flags/{key}/clients/{clientId}. Passes for either
// an anchor operator (platform:admin:flags:manage) or a delegated application
// caller (platform:application-service:flags:client-override); resource-level
// governance, lock, and client-confinement rules run inside the operation.
func CanSetFeatureFlagClientOverride(a *AuthContext) error {
	if a == nil {
		return usecase.Authorization("UNAUTHORIZED", "Authentication required")
	}
	if IsFeatureFlagOperator(a) {
		return nil
	}
	return requirePermission(a, permAppSvcFlagsClientOverride)
}
