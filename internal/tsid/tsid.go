// Package tsid is the FlowCatalyst platform's typed-entity overlay on
// top of the SDK's Crockford Base32 TSID primitives
// (pkg/fcsdk/tsid). The primitives — GenerateRaw, GenerateUntyped,
// encodeCrockford, decodeCrockford, ToLong, FromLong — live in the SDK
// so consumer apps can mint and validate IDs in the same format the
// platform issues. This package adds the FlowCatalyst-specific
// EntityType catalog + its three-character prefixes (Client → "clt",
// Principal → "prn", etc.) — domain knowledge that does not belong in
// the generic SDK module.
//
// Layout (defined in pkg/fcsdk/tsid):
//
//	bits 63..22  timestamp (42 bits, millis since epoch)
//	bits 21..10  sequence  (12 bits)
//	bits  9..0   random    (10 bits)
package tsid

import (
	"github.com/flowcatalyst/go-sdk/tsid"
)

// EntityType is a strongly-typed enum of platform-known entity prefixes.
type EntityType int

const (
	Client EntityType = iota
	Principal
	Application
	ServiceAccount
	Role
	Permission
	OAuthClient
	AuthCode
	LoginAttempt
	ClientAuthConfig
	AppClientConfig
	IdpRoleMapping
	CorsOrigin
	AnchorDomain
	IdentityProvider
	EmailDomainMapping
	ClientAccessGrant
	EventType
	Event
	EventRead
	Connection
	Subscription
	DispatchPool
	DispatchJob
	DispatchJobRead
	Schema
	AuditLog
	PlatformConfig
	ConfigAccess
	PasswordResetToken
	WebauthnCredential
	ScheduledJob
	ScheduledJobInstance
	ScheduledJobInstanceLog
	ApplicationOpenApiSpec
	Process
	OAuthAccessToken
	OAuthRefreshToken
	// 2FA / MFA entities back a net-new feature. Appended at the end so
	// existing prefixes keep their iota positions.
	// See docs/2fa-implementation-plan.md.
	MfaMethod
	MfaRecoveryCode
	MfaEmailPin
	MfaTrustedDevice
	ResetApprovalRequest
	// PortalUser backs portal identities (portal_identities) — see
	// docs/portal-identity-plan.md Phase 2.5 v2.
	PortalUser
	// AppDoc backs application-synced documentation pages (app_docs).
	AppDoc
	// PortalApp backs a client's portal applications (portal_apps) — the
	// named portals a client runs, each reached through linked OAuth clients.
	PortalApp
	// Function, FunctionVersion, and FunctionRunner back the function-runner
	// subsystem (fng_functions, fng_versions, fng_runners) — see
	// docs/function-runner-plan.md §8.1. Aliases, settings, and pool
	// revisions have no synthetic id of their own (their primary keys are
	// natural composites), so they get no EntityType here.
	Function
	FunctionVersion
	FunctionRunner
	// FunctionDomain and FunctionRoute back the function runner's public
	// routes (fng_domains, fng_routes) — see
	// docs/function-runner-plan.md §8 (public routes).
	FunctionDomain
	FunctionRoute
	// Ingestion and friends back the ing_* tables — see
	// docs/ingestion-design.md section 3. Runtime ids, state keys and
	// route states have natural keys and get no EntityType.
	Ingestion
	IngestionVersion
	IngestionSet
	IngestionSetApply
	IngestionFailure
	IngestionTest
	// FieldWorker, FieldDevice, FieldEnrolmentCode and FieldSession back the
	// field-worker identity plane (field_identities, field_devices,
	// field_enrolment_codes, field_sessions) - docs/field-worker-identity-design.md.
	FieldWorker
	FieldDevice
	FieldEnrolmentCode
	FieldSession
	// FieldBadge and FieldSignInCode back field_badges and field_sign_in_codes
	// - docs/field-worker-sign-in-options-spec.md.
	FieldBadge
	FieldSignInCode
	// AppUpdate backs app_updates: one over-the-air update (or rollback) of a
	// phone app - docs/app-updates-design.md.
	AppUpdate
	// AppBinary and AppInstallLink back app_binaries and app_install_links: a
	// published phone-app binary and the link that installs it -
	// docs/app-updates-design.md section 14.
	AppBinary
	AppInstallLink
	// IdentityProviderCertificate backs oauth_identity_provider_certificates.
	IdentityProviderCertificate
	// FieldUnlockKey backs field_unlock_keys: a worker's biometric-gated key on
	// a PERSONAL device - docs/field-unlock-keys-spec.md.
	FieldUnlockKey
	// DispatchJobDescriptor backs msg_dispatch_job_descriptors: the display
	// name of a dispatch job code (internal/platform/dispatchjobdescriptor).
	DispatchJobDescriptor
	// Meter, UsageQuota, UsageStatement and UsageAdjustment back usage_meters, usage_quotas,
	// usage_statements and usage_adjustments - docs/metering-spec.md.
	Meter
	UsageQuota
	UsageStatement
	UsageAdjustment
	// ClientOffboarding backs tnt_client_offboardings: an operator's
	// announcement that one application must destroy one client's data by a
	// date - docs/client-lifecycle-spec.md section 5.
	ClientOffboarding
	// MailType, MailDelivery, MailDomain, MailSender, MailLimit, MailPause and MailSuppression back
	// mail_types, mail_deliveries, mail_domains, mail_senders, mail_limits, mail_pauses and
	// mail_suppressions - docs/mail-spec.md.
	MailType
	MailDelivery
	MailDomain
	MailSender
	MailLimit
	MailPause
	MailSuppression
	// OAuthResource backs oauth_resources: a URI an application serves as an
	// OAuth resource server - docs/mcp-auth-spec.md section 2.
	OAuthResource
	// FeatureFlag and FeatureFlagOverride back ffg_flags and
	// ffg_client_overrides (internal/platform/featureflag).
	FeatureFlag
	FeatureFlagOverride
	// SubscriptionReplay backs msg_subscription_replays: one operator-requested
	// replay of a subscription's missed events (internal/platform/subscription).
	SubscriptionReplay
	// ProcessScenario, ProcessManager, ProcessManagerVersion and ProcessManagerInstance
	// back pm_scenarios, pm_managers, pm_versions and pm_instances
	// (docs/process-managers-spec.md).
	ProcessScenario
	ProcessManager
	ProcessManagerVersion
	ProcessManagerInstance
)

// Prefix returns the 3-character prefix for this entity type. These are
// the canonical platform-wide prefixes — they must never drift.
func (e EntityType) Prefix() string {
	switch e {
	case Client:
		return "clt"
	case Principal:
		return "prn"
	case Application:
		return "app"
	case ServiceAccount:
		return "sac"
	case Role:
		return "rol"
	case Permission:
		return "prm"
	case OAuthClient:
		return "oac"
	case AuthCode:
		return "acd"
	case LoginAttempt:
		return "lat"
	case ClientAuthConfig:
		return "cac"
	case AppClientConfig:
		return "apc"
	case IdpRoleMapping:
		return "irm"
	case CorsOrigin:
		return "cor"
	case AnchorDomain:
		return "anc"
	case IdentityProvider:
		return "idp"
	case EmailDomainMapping:
		return "edm"
	case ClientAccessGrant:
		return "gnt"
	case EventType:
		return "evt"
	case Event:
		return "evn"
	case EventRead:
		return "evr"
	case Connection:
		return "con"
	case Subscription:
		return "sub"
	case DispatchPool:
		return "dpl"
	case DispatchJob:
		return "djb"
	case DispatchJobRead:
		return "djr"
	case Schema:
		return "sch"
	case AuditLog:
		return "aud"
	case PlatformConfig:
		return "pcf"
	case ConfigAccess:
		return "cfa"
	case PasswordResetToken:
		return "prt"
	case WebauthnCredential:
		return "pkc"
	case ScheduledJob:
		return "sjb"
	case ScheduledJobInstance:
		return "sji"
	case ScheduledJobInstanceLog:
		return "sjl"
	case ApplicationOpenApiSpec:
		return "oas"
	case Process:
		return "prc"
	case OAuthAccessToken:
		return "oat"
	case OAuthRefreshToken:
		return "ort"
	case MfaMethod:
		return "mfm"
	case MfaRecoveryCode:
		return "mrc"
	case MfaEmailPin:
		return "mep"
	case MfaTrustedDevice:
		return "mtd"
	case ResetApprovalRequest:
		return "rar"
	case PortalUser:
		return "ptu"
	case AppDoc:
		return "doc"
	case PortalApp:
		return "pta"
	case Function:
		return "fnc"
	case FunctionVersion:
		return "fnv"
	case FunctionRunner:
		return "fnr"
	case FunctionDomain:
		return "fdm"
	case FunctionRoute:
		return "frt"
	case Ingestion:
		return "ing"
	case IngestionVersion:
		return "inv"
	case IngestionSet:
		return "ins"
	case IngestionSetApply:
		return "isa"
	case IngestionFailure:
		return "ifl"
	case IngestionTest:
		return "itr"
	case FieldWorker:
		return "fwu"
	case FieldDevice:
		return "fwd"
	case FieldEnrolmentCode:
		return "fwe"
	case FieldSession:
		return "fws"
	case FieldBadge:
		return "fwb"
	case FieldSignInCode:
		return "fwi"
	case AppUpdate:
		return "upd"
	case AppBinary:
		return "bin"
	case AppInstallLink:
		return "lnk"
	case IdentityProviderCertificate:
		return "ipc"
	case FieldUnlockKey:
		return "fwk"
	case DispatchJobDescriptor:
		return "djd"
	case Meter:
		return "mtr"
	case UsageQuota:
		return "uqt"
	case UsageStatement:
		return "ust"
	case UsageAdjustment:
		return "uad"
	case ClientOffboarding:
		return "cof"
	case MailType:
		return "mlt"
	case MailDelivery:
		return "mld"
	case MailDomain:
		return "mdm"
	case MailSender:
		return "msn"
	case MailLimit:
		return "mlm"
	case MailPause:
		return "mps"
	case MailSuppression:
		return "msp"
	case OAuthResource:
		return "ors"
	case FeatureFlag:
		return "ffg"
	case FeatureFlagOverride:
		return "ffo"
	case SubscriptionReplay:
		return "srp"
	case ProcessScenario:
		return "pms"
	case ProcessManager:
		return "pmm"
	case ProcessManagerVersion:
		return "pmv"
	case ProcessManagerInstance:
		return "pmi"
	default:
		return "unk"
	}
}

// Generate returns a typed TSID: "{prefix}_{raw}".
func Generate(e EntityType) string {
	return tsid.GenerateWithPrefix(e.Prefix())
}

// The following are re-exports of the SDK primitives so existing
// internal callers continue to compile without churn. Prefer the SDK
// package (pkg/fcsdk/tsid) directly in new code.

// GenerateWithPrefix returns a typed TSID with a custom prefix.
func GenerateWithPrefix(prefix string) string { return tsid.GenerateWithPrefix(prefix) }

// GenerateUntyped returns a raw 13-character TSID with no prefix.
func GenerateUntyped() string { return tsid.GenerateUntyped() }

// GenerateRaw produces the 13-character Crockford Base32 TSID.
func GenerateRaw() string { return tsid.GenerateRaw() }

// ToLong converts a TSID string (typed or raw) to its numeric form.
func ToLong(s string) (int64, bool) { return tsid.ToLong(s) }

// FromLong converts a numeric TSID to its raw string form (no prefix).
func FromLong(v int64) string { return tsid.FromLong(v) }
