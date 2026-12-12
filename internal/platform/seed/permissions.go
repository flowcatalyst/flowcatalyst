package seed

// Permission identifiers. Keep the string values
// byte-identical across releases: existing rows in
// iam_role_permissions reference these strings, and the SDK pins its
// permission checks against them.
//
// Naming follows the permission contexts (admin/iam/auth/applicationService/developer).

// Admin context — clients, applications, config.
const (
	// Client
	permAdminClientRead       = "platform:admin:client:view"
	permAdminClientCreate     = "platform:admin:client:create"
	permAdminClientUpdate     = "platform:admin:client:update"
	permAdminClientDelete     = "platform:admin:client:delete"
	permAdminClientManage     = "platform:admin:client:manage"
	permAdminClientActivate   = "platform:admin:client:activate"
	permAdminClientSuspend    = "platform:admin:client:suspend"
	permAdminClientDeactivate = "platform:admin:client:deactivate"
	// permAdminClientOffboard announces and cancels a client's offboarding
	// (docs/client-lifecycle-spec.md section 5.2). Held by no built-in role
	// but super-admin, through its wildcard (decision D6); never by a service
	// account.
	permAdminClientOffboard = "platform:admin:client:offboard"

	// Anchor domain
	permAdminAnchorDomainRead   = "platform:admin:anchor-domain:view"
	permAdminAnchorDomainCreate = "platform:admin:anchor-domain:create"
	permAdminAnchorDomainUpdate = "platform:admin:anchor-domain:update"
	permAdminAnchorDomainDelete = "platform:admin:anchor-domain:delete"
	permAdminAnchorDomainManage = "platform:admin:anchor-domain:manage"

	// Application
	permAdminApplicationRead          = "platform:admin:application:view"
	permAdminApplicationCreate        = "platform:admin:application:create"
	permAdminApplicationUpdate        = "platform:admin:application:update"
	permAdminApplicationDelete        = "platform:admin:application:delete"
	permAdminApplicationManage        = "platform:admin:application:manage"
	permAdminApplicationActivate      = "platform:admin:application:activate"
	permAdminApplicationDeactivate    = "platform:admin:application:deactivate"
	permAdminApplicationEnableClient  = "platform:admin:application:enable-client"
	permAdminApplicationDisableClient = "platform:admin:application:disable-client"

	// Event type (stored under messaging context)
	permAdminEventTypeRead         = "platform:messaging:event-type:view"
	permAdminEventTypeCreate       = "platform:messaging:event-type:create"
	permAdminEventTypeUpdate       = "platform:messaging:event-type:update"
	permAdminEventTypeDelete       = "platform:messaging:event-type:delete"
	permAdminEventTypeManage       = "platform:messaging:event-type:manage"
	permAdminEventTypeArchive      = "platform:messaging:event-type:archive"
	permAdminEventTypeManageSchema = "platform:messaging:event-type:manage-schema"
	permAdminEventTypeSync         = "platform:messaging:event-type:sync"

	// Process
	permAdminProcessRead    = "platform:messaging:process:view"
	permAdminProcessCreate  = "platform:messaging:process:create"
	permAdminProcessUpdate  = "platform:messaging:process:update"
	permAdminProcessDelete  = "platform:messaging:process:delete"
	permAdminProcessManage  = "platform:messaging:process:manage"
	permAdminProcessArchive = "platform:messaging:process:archive"
	permAdminProcessSync    = "platform:messaging:process:sync"

	// Dispatch pool
	permAdminDispatchPoolRead   = "platform:messaging:dispatch-pool:view"
	permAdminDispatchPoolCreate = "platform:messaging:dispatch-pool:create"
	permAdminDispatchPoolUpdate = "platform:messaging:dispatch-pool:update"
	permAdminDispatchPoolDelete = "platform:messaging:dispatch-pool:delete"
	permAdminDispatchPoolManage = "platform:messaging:dispatch-pool:manage"
	permAdminDispatchPoolSync   = "platform:messaging:dispatch-pool:sync"

	// Dispatch job descriptor (the display names of dispatch job codes)
	permAdminDispatchJobDescriptorRead   = "platform:messaging:dispatch-job-descriptor:view"
	permAdminDispatchJobDescriptorCreate = "platform:messaging:dispatch-job-descriptor:create"
	permAdminDispatchJobDescriptorUpdate = "platform:messaging:dispatch-job-descriptor:update"
	permAdminDispatchJobDescriptorDelete = "platform:messaging:dispatch-job-descriptor:delete"

	// Connection
	permAdminConnectionRead   = "platform:messaging:connection:view"
	permAdminConnectionCreate = "platform:messaging:connection:create"
	permAdminConnectionUpdate = "platform:messaging:connection:update"
	permAdminConnectionDelete = "platform:messaging:connection:delete"
	permAdminConnectionManage = "platform:messaging:connection:manage"
	permAdminConnectionSync   = "platform:messaging:connection:sync"

	// Subscription
	permAdminSubscriptionRead   = "platform:messaging:subscription:view"
	permAdminSubscriptionCreate = "platform:messaging:subscription:create"
	permAdminSubscriptionUpdate = "platform:messaging:subscription:update"
	permAdminSubscriptionDelete = "platform:messaging:subscription:delete"
	permAdminSubscriptionManage = "platform:messaging:subscription:manage"
	permAdminSubscriptionSync   = "platform:messaging:subscription:sync"

	// Event
	permAdminEventRead    = "platform:messaging:event:view"
	permAdminEventViewRaw = "platform:messaging:event:view-raw"

	// Dispatch job
	permAdminDispatchJobRead    = "platform:messaging:dispatch-job:view"
	permAdminDispatchJobViewRaw = "platform:messaging:dispatch-job:view-raw"
	// The write actions on a dispatch job, each its own permission (they were
	// all dispatch-job:view before the split). redrive-completed re-delivers
	// jobs that already succeeded: no built-in role holds it (super-admin's
	// wildcard does); grant it deliberately.
	permAdminDispatchJobRequeue         = "platform:messaging:dispatch-job:requeue"
	permAdminDispatchJobRedriveComplete = "platform:messaging:dispatch-job:redrive-completed"
	permAdminDispatchJobCancel          = "platform:messaging:dispatch-job:cancel"
	permAdminDispatchJobComplete        = "platform:messaging:dispatch-job:complete"
	permAdminDispatchJobEditPayload     = "platform:messaging:dispatch-job:edit-payload"

	// Scheduled job
	permAdminScheduledJobRead         = "platform:messaging:scheduled-job:view"
	permAdminScheduledJobCreate       = "platform:messaging:scheduled-job:create"
	permAdminScheduledJobUpdate       = "platform:messaging:scheduled-job:update"
	permAdminScheduledJobDelete       = "platform:messaging:scheduled-job:delete"
	permAdminScheduledJobPause        = "platform:messaging:scheduled-job:pause"
	permAdminScheduledJobFire         = "platform:messaging:scheduled-job:fire"
	permAdminScheduledJobManage       = "platform:messaging:scheduled-job:manage"
	permAdminScheduledJobSync         = "platform:messaging:scheduled-job:sync"
	permAdminScheduledJobInstanceRead = "platform:messaging:scheduled-job-instance:view"

	// Identity provider
	permAdminIdentityProviderRead   = "platform:iam:idp:view"
	permAdminIdentityProviderCreate = "platform:iam:idp:create"
	permAdminIdentityProviderUpdate = "platform:iam:idp:update"
	permAdminIdentityProviderDelete = "platform:iam:idp:delete"
	permAdminIdentityProviderManage = "platform:iam:idp:manage"

	// Email-domain mapping
	permAdminEmailDomainMappingRead   = "platform:iam:email-domain-mapping:view"
	permAdminEmailDomainMappingCreate = "platform:iam:email-domain-mapping:create"
	permAdminEmailDomainMappingUpdate = "platform:iam:email-domain-mapping:update"
	permAdminEmailDomainMappingDelete = "platform:iam:email-domain-mapping:delete"
	permAdminEmailDomainMappingManage = "platform:iam:email-domain-mapping:manage"

	// Service account
	permAdminServiceAccountRead   = "platform:iam:service-account:view"
	permAdminServiceAccountCreate = "platform:iam:service-account:create"
	permAdminServiceAccountUpdate = "platform:iam:service-account:update"
	permAdminServiceAccountDelete = "platform:iam:service-account:delete"
	permAdminServiceAccountManage = "platform:iam:service-account:manage"

	// CORS
	permAdminCorsOriginRead   = "platform:admin:cors-origin:view"
	permAdminCorsOriginCreate = "platform:admin:cors-origin:create"
	permAdminCorsOriginDelete = "platform:admin:cors-origin:delete"
	permAdminCorsOriginManage = "platform:admin:cors-origin:manage"

	// Login + audit
	permAdminLoginAttemptRead = "platform:admin:login-attempt:view"

	// Platform documentation (embedded docs served at /api/docs)
	permAdminDocsRead       = "platform:admin:docs:view"
	permAdminAuditLogRead   = "platform:admin:audit-log:view"
	permAdminAuditLogExport = "platform:admin:audit-log:export"

	// Config
	permAdminConfigRead   = "platform:admin:config:view"
	permAdminConfigUpdate = "platform:admin:config:update"
	// permAdminConfigReveal reads a SECRET platform-config value in plaintext
	// (GET .../secret). Not part of any seeded role: super-admin's wildcard
	// covers it; an application's own service account may reveal its own
	// application's secrets without it (see platformconfig/api reveal).
	permAdminConfigReveal = "platform:admin:config:reveal"

	// Batch
	permAdminBatchEventsWrite       = "platform:messaging:batch:events-write"
	permAdminBatchDispatchJobsWrite = "platform:messaging:batch:dispatch-jobs-write"
	permAdminBatchAuditLogsWrite    = "platform:admin:batch:audit-logs-write"

	// Push gateway (docs/push-gateway-spec.md section 4, ruling 5): listen to every client's
	// pushes on one stream (a stream for the platform client). Never implied by anchor scope or by
	// any other permission; super-admin's wildcard covers it. Four segments, like every platform
	// permission (the spec's three-segment name could never match platform:*:*:*).
	permPushStreamAllClients = "platform:push:stream:all-clients"
	// Push gateway ingest: POST /api/push/batch, the counterpart of events-write. Held by an
	// application's own service account (its outbox processor delivers PUSH rows with it); the
	// handler confines an application-scoped caller to its own applications' topics.
	permAdminBatchPushWrite = "platform:messaging:batch:push-write"
	// Operators edit a push application's limits and pause, switch its trace window and send a
	// test push (anchor scope is also required).
	permAdminPushManage = "platform:admin:push:manage"
	// Operators read the push console pages: applications, live streams, recent pushes (anchor
	// scope is also required; manage implies it).
	permAdminPushView = "platform:admin:push:view"

	// Metering (docs/metering-spec.md section 7). Ingest of USAGE rows is the counterpart of
	// events-write; the application-service grants below are confined by their handlers to the
	// caller's own applications' meters and the clients those applications serve. The operator
	// permissions also require anchor scope.
	permAdminBatchUsageWrite = "platform:messaging:batch:usage-write"
	permAppSvcMetersSync     = "platform:application-service:meters:sync"
	permAppSvcUsageCheck     = "platform:application-service:usage:check"
	permAppSvcUsageView      = "platform:application-service:usage:view"
	permAdminUsageView       = "platform:admin:usage:view"
	permAdminUsageManage     = "platform:admin:usage:manage"
	permAdminUsageAdjust     = "platform:admin:usage:adjust"

	// Mail (docs/mail-spec.md section 10). Ingest of MAIL rows is the counterpart of events-write;
	// the mail-type sync is confined by its handler to the caller's own applications. The operator
	// permissions also require anchor scope, and every write is a person's.
	permAdminBatchMailWrite = "platform:messaging:batch:mail-write"
	permAppSvcMailTypesSync = "platform:application-service:mail-types:sync"
	permAdminMailView       = "platform:admin:mail:view"
	permAdminMailManage     = "platform:admin:mail:manage"
	// Protected resources (docs/mcp-auth-spec.md section 2): an application declares the URIs
	// it serves as an OAuth resource server; the handler confines it to its own applications.
	permAppSvcResourcesSync = "platform:application-service:resources:sync"

	// Feature flags (docs/contracts/flags.md): platform operator view and manage permissions.
	permAdminFlagsView   = "platform:admin:flags:view"
	permAdminFlagsManage = "platform:admin:flags:manage"

	// Function (function runner) — docs/function-runner-plan.md §8.2: the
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
	// claiming a hostname zone, and pointing a route at a function — operator
	// actions granted where dispatch-pool admin perms are (messaging-admin).
	permFunctionDomainManage = "platform:function:domain:manage"
	permFunctionRouteManage  = "platform:function:route:manage"
	// permFunctionRunnerControl gates the control-plane routes a deployed
	// function runner polls (/control/functions/… — WP5): desired state,
	// heartbeat, artifact download, event emit. Held only by
	// platform:function-runner, never by a human role.
	permFunctionRunnerControl = "platform:function:runner:control"
	// permFunctionTrace* gate function trace logs
	// (docs/function-trace-design.md section 1).
	permFunctionTraceManage     = "platform:function:trace:manage"
	permFunctionTraceView       = "platform:function:trace:view"
	permFunctionTraceViewBodies = "platform:function:trace:view-bodies"
	// permFunctionTraceIndefinite switches a declared context on "until
	// switched off" (capped at FC_FUNCTIONS_TRACE_INDEFINITE_MAX_DAYS).
	permFunctionTraceIndefinite = "platform:function:trace:indefinite"

	// App updates (docs/app-updates-design.md section 10): over-the-air
	// updates of an application's phone apps. Every route also needs anchor
	// scope and reach to the application, so an application's service account
	// (which holds all three through platform:application-service) acts on its
	// own application only.
	permAppUpdateView    = "platform:app-update:update:view"
	permAppUpdatePublish = "platform:app-update:update:publish"
	permAppUpdateRollout = "platform:app-update:rollout:manage"
	// permAppInstallLinkManage: create, replace and remove the install links
	// of phone-app binaries (section 14). Operators only: the application's
	// service account publishes binaries (permAppUpdatePublish) but does not
	// hold this.
	permAppInstallLinkManage = "platform:app-update:install-link:manage"

	// Ingestion (docs/ingestion-design.md section 4): the ingestion subdomain,
	// four segments like every platform permission. update includes pause and
	// resume; route gates creating or changing an ingestion of a source kind
	// that declares it needs it (camel-route); runtime:operate is the runtime
	// API, held only by platform:ingestion-runtime, never by a human role.
	permIngestionView           = "platform:ingestion:ingestion:view"
	permIngestionCreate         = "platform:ingestion:ingestion:create"
	permIngestionUpdate         = "platform:ingestion:ingestion:update"
	permIngestionDelete         = "platform:ingestion:ingestion:delete"
	permIngestionPromote        = "platform:ingestion:ingestion:promote"
	permIngestionTest           = "platform:ingestion:ingestion:test"
	permIngestionRoute          = "platform:ingestion:ingestion:route"
	permIngestionSetApply       = "platform:ingestion:set:apply"
	permIngestionRuntimeOperate = "platform:ingestion:runtime:operate"
	// runtime-identity gates an SQS or S3 source without a credential (the
	// runtime fleet reads it with its own AWS identity); bind-secrets gates a
	// definition that names secrets and points them somewhere new. Both are
	// read paths into what the runtime holds, so only the admin role (and
	// super-admin's wildcard) has runtime-identity, and bind-secrets is the
	// admin's and the route author's (a pipeline's role: every text setting
	// of a route counts as a secret name), never the operator's.
	permIngestionRuntimeIdentity = "platform:ingestion:ingestion:runtime-identity"
	permIngestionBindSecrets     = "platform:ingestion:ingestion:bind-secrets"
	// permIngestionTrace* gate ingestion traces
	// (docs/ingestion-trace-design.md section 1, decision 8).
	permIngestionTraceManage     = "platform:ingestion:trace:manage"
	permIngestionTraceView       = "platform:ingestion:trace:view"
	permIngestionTraceViewBodies = "platform:ingestion:trace:view-bodies"
)

// IAM context — users, roles, access control.
const (
	permIAMUserRead        = "platform:iam:user:view"
	permIAMUserCreate      = "platform:iam:user:create"
	permIAMUserUpdate      = "platform:iam:user:update"
	permIAMUserDelete      = "platform:iam:user:delete"
	permIAMUserManage      = "platform:iam:user:manage"
	permIAMUserActivate    = "platform:iam:user:activate"
	permIAMUserDeactivate  = "platform:iam:user:deactivate"
	permIAMUserAssignRoles = "platform:iam:user:assign-roles"
	// Clearing a user's 2FA (factors, recovery codes, trusted devices): the
	// admin reset-2fa action, a send-password-reset that also resets 2FA, and
	// approving a lost-device reset (which clears 2FA). Held by iam-admin and
	// client-admin (docs/auth-hardening-plan.md 8a); migration 113 grants it to
	// every role that held user:update, which gated these actions before.
	permIAMUserReset2FA = "platform:iam:user:reset-2fa"
	// Changing a user's tier (CLIENT/PARTNER/ANCHOR) or client reach (home
	// client, client access grants); owner ruling 2026-10-25. Never in
	// client-admin.
	permIAMUserManageAccess   = "platform:iam:user:manage-access"
	permIAMRoleRead           = "platform:iam:role:view"
	permIAMRoleCreate         = "platform:iam:role:create"
	permIAMRoleUpdate         = "platform:iam:role:update"
	permIAMRoleDelete         = "platform:iam:role:delete"
	permIAMRoleManage         = "platform:iam:role:manage"
	permIAMClientAccessGrant  = "platform:iam:client-access:grant"
	permIAMClientAccessRevoke = "platform:iam:client-access:revoke"
	permIAMClientAccessRead   = "platform:iam:client-access:view"
	permIAMPermissionRead     = "platform:iam:permission:view"
)

// Auth context — OAuth clients + per-tenant auth configs.
const (
	permAuthClientAuthConfigRead        = "platform:auth:client-auth-config:view"
	permAuthClientAuthConfigCreate      = "platform:auth:client-auth-config:create"
	permAuthClientAuthConfigUpdate      = "platform:auth:client-auth-config:update"
	permAuthClientAuthConfigDelete      = "platform:auth:client-auth-config:delete"
	permAuthClientAuthConfigManage      = "platform:auth:client-auth-config:manage"
	permAuthOAuthClientRead             = "platform:auth:oauth-client:view"
	permAuthOAuthClientCreate           = "platform:auth:oauth-client:create"
	permAuthOAuthClientUpdate           = "platform:auth:oauth-client:update"
	permAuthOAuthClientDelete           = "platform:auth:oauth-client:delete"
	permAuthOAuthClientManage           = "platform:auth:oauth-client:manage"
	permAuthOAuthClientRegenerateSecret = "platform:auth:oauth-client:regenerate-secret"
)

// Developer portal.
const (
	permDeveloperApplicationOpenAPIView   = "platform:developer:application-openapi:view"
	permDeveloperApplicationOpenAPISync   = "platform:developer:application-openapi:sync"
	permDeveloperApplicationOpenAPIManage = "platform:developer:application-openapi:manage"
	// permDeveloperAPICredentialManage gates self-service developer
	// client_credentials tokens: create/rotate/revoke your OWN credential.
	// Resource-level enforcement (self vs admin-on-behalf-of) lives in the
	// use case's Authorize phase, not here.
	permDeveloperAPICredentialManage = "platform:developer:api-credential:manage"

	// Portal identity plane (docs/portal-identity-plan.md Phase 2.5 v2).
	permPortalUserView   = "platform:iam:portal-user:view"
	permPortalUserManage = "platform:iam:portal-user:manage"

	// Field-worker identity plane (docs/field-worker-identity-p1-spec.md).
	permFieldWorkerView   = "platform:iam:field-worker:view"
	permFieldWorkerManage = "platform:iam:field-worker:manage"
	// permFieldWorkerImpersonate lets a holder act as a field worker: grant
	// canImpersonate and mint console sign-in codes
	// (docs/field-worker-sign-in-options-spec.md section 4).
	permFieldWorkerImpersonate = "platform:iam:field-worker:impersonate"
	permFieldDeviceView        = "platform:iam:field-device:view"
	permFieldDeviceManage      = "platform:iam:field-device:manage"
	permFieldTokenIntrospect   = "platform:iam:field-token:introspect"
	// permFieldPolicyLock locks members of a client's field policy against
	// its applications' overrides (docs/field-policy-application-overrides.md
	// section 3): platform administrators only.
	permFieldPolicyLock = "platform:iam:field-policy:lock"
	// permFieldPolicySharedWorkers enables or disables shared (non-individual)
	// field worker accounts for a client's application: platform administrators
	// only.
	permFieldPolicySharedWorkers = "platform:iam:field-policy:shared-workers"
)

// Application-service permissions — scoped to a single application via SDK.
var permsApplicationService = []string{
	"platform:application-service:event:create",
	"platform:application-service:event-type:view",
	"platform:application-service:event-type:create",
	"platform:application-service:event-type:update",
	"platform:application-service:event-type:delete",
	"platform:application-service:subscription:view",
	"platform:application-service:subscription:create",
	"platform:application-service:subscription:update",
	"platform:application-service:subscription:delete",
	"platform:application-service:connection:view",
	"platform:application-service:connection:create",
	"platform:application-service:connection:update",
	"platform:application-service:connection:delete",
	"platform:application-service:role:view",
	"platform:application-service:role:create",
	"platform:application-service:role:update",
	"platform:application-service:role:delete",
	"platform:application-service:permission:view",
	"platform:application-service:permission:sync",
	"platform:application-service:scheduled-job-instance:write",
	"platform:application-service:docs:sync",
	"platform:application-service:scheduled-job:sync",
	// Look up and fire its own application's scheduled jobs (confined to the
	// applications the account is bound to).
	"platform:application-service:scheduled-job:fire",
	"platform:application-service:process:view",
	"platform:application-service:process:sync",
	// Read and write its own application's platform config (list, get, set,
	// delete). Confined to the applications the account is bound to.
	"platform:application-service:config:view",
	"platform:application-service:config:update",
	// Read a SECRET platform-config value of its own application in plaintext
	// (GET /api/config/.../secret). Confined to the applications the account is
	// bound to and, below anchor tier, to the clients it may act for.
	"platform:application-service:config:reveal",
	// Read its own application (and that application's client configs and
	// roles). Confined to the applications the service account is bound to by
	// auth.CanReadApplication; it is not a grant to read every application.
	"platform:application-service:application:view",
	// Publish its own application's OpenAPI document (the SDK definitions
	// sync). The handler confines it to the applications it is bound to.
	"platform:application-service:application-openapi:sync",
	// Sync its own application's dispatch pools. The messaging permission
	// itself (the sync route has no application-service variant): the
	// handler confines the caller to its bound applications and the use case
	// to pools that application owns (F19).
	permAdminDispatchPoolSync,
	// Each application delivers its own outbox with its own service-account
	// credentials. The batch endpoints confine an application-scoped caller to
	// items belonging to its own applications (sdk.AppScope), so these grants
	// do not widen reach.
	permAdminBatchEventsWrite,
	permAdminBatchDispatchJobsWrite,
	permAdminBatchAuditLogsWrite,
	permAdminBatchPushWrite,
	// Metering: deliver its own USAGE rows, sync its own meters, check its clients' quotas and
	// read the statements of the clients it serves (its own lines only). Migration 141 grants
	// them to existing deployments.
	permAdminBatchUsageWrite,
	permAppSvcMetersSync,
	permAppSvcUsageCheck,
	permAppSvcUsageView,
	// Mail: deliver its own MAIL rows and sync its own mail types. Migration 152 grants them to
	// existing deployments.
	permAdminBatchMailWrite,
	permAppSvcMailTypesSync,
	// Declare its own protected resources (its MCP endpoint), confined to its bound
	// applications. Migration 171 grants it to existing deployments.
	permAppSvcResourcesSync,
	// Sync its own application's push rules and ticket keys (the gateway's POST
	// /api/applications/{appCode}/push/sync), confined to its bound applications.
	"platform:application-service:push:sync",
	// Read the clients its own application has an entitlement row for, with
	// their state and revision (docs/client-lifecycle-spec.md section 3),
	// confined to its bound applications.
	"platform:application-service:client-state:view",
	// Claim and report its own application's offboardings of a client
	// (docs/client-lifecycle-spec.md section 6), confined to its bound
	// applications.
	"platform:application-service:client-offboarding:claim",
	"platform:application-service:client-offboarding:report",
	// Feature flags (docs/contracts/flags.md): sync code-declared flags, fetch
	// snapshots / watch SSE revisions, and set/delete delegated overrides on
	// CLIENT_MANAGED unlocked flags for enabled clients of its bound application.
	"platform:application-service:flags:sync",
	"platform:application-service:flags:read",
	"platform:application-service:flags:client-override",
	// An application's own admin pages call the platform as its service
	// account (F20). Reads of its own events and dispatch jobs, and the users
	// and invitations of its own enabled clients: each confined by the
	// handler to the applications the account is bound to.
	"platform:application-service:event:view",
	"platform:application-service:dispatch-job:view",
	"platform:application-service:user:view",
	"platform:application-service:user:create",
	"platform:application-service:invitation:view",
	"platform:application-service:invitation:manage",
	// Publish, roll out and roll back its own application's phone-app updates
	// (docs/app-updates-design.md): the routes confine an application-scoped
	// caller to its own application.
	permAppUpdateView,
	permAppUpdatePublish,
	permAppUpdateRollout,
}

// Wildcard.
const permAdminAll = "platform:*:*:*"
