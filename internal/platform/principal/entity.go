// Package principal is the unified user/service-account aggregate.
//
// Phase 3c scope: core ops (create, update, delete, activate, deactivate,
// reset_password). The following ops are explicitly deferred to a focused
// follow-up because they involve junction-table writes (iam_principal_roles,
// iam_client_access_grants, iam_principal_application_access):
//   - assign_roles
//   - grant_client_access / revoke_client_access
//   - assign_application_access
//   - sync (bulk SDK upsert)
//
// When those land, this entity already carries the fields (Roles,
// AssignedClients, AccessibleApplicationIDs) so the storage layer extends
// in place.
package principal

import (
	"slices"
	"time"

	"github.com/flowcatalyst/flowcatalyst-go/internal/ids"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/serviceaccount"
)

// Type is the principal kind.
type Type string

const (
	TypeUser    Type = "USER"
	TypeService Type = "SERVICE"
)

// ParseType parses a stored type value. Returns ok=false for anything other
// than USER or SERVICE — callers MUST reject on ok=false rather than
// coerce an unrecognised value to USER (X-06: a loud read error, never a
// silent default). Follows the (T, bool) shape of common.ParseOutboxItemType.
func ParseType(s string) (Type, bool) {
	switch Type(s) {
	case TypeUser, TypeService:
		return Type(s), true
	default:
		return "", false
	}
}

// UserScope determines client access level.
type UserScope string

const (
	ScopeAnchor  UserScope = "ANCHOR"
	ScopePartner UserScope = "PARTNER"
	ScopeClient  UserScope = "CLIENT"
)

// ParseScope parses a stored scope value. Returns ok=false for anything
// other than ANCHOR, PARTNER, or CLIENT — callers MUST reject on ok=false
// rather than coerce an unrecognised value to CLIENT (X-06: a loud read
// error, never a silent default — even though CLIENT is the most
// restrictive scope, a bad row must be surfaced, not quietly narrowed).
// Follows the (T, bool) shape of common.ParseOutboxItemType.
func ParseScope(s string) (UserScope, bool) {
	switch UserScope(s) {
	case ScopeAnchor, ScopePartner, ScopeClient:
		return UserScope(s), true
	default:
		return "", false
	}
}

// IsAnchor reports whether the scope can access all clients.
func (s UserScope) IsAnchor() bool { return s == ScopeAnchor }

// CanAccessClient evaluates per-scope client access.
func (s UserScope) CanAccessClient(clientID string, homeClientID *string, assignedClients []string) bool {
	switch s {
	case ScopeAnchor:
		return true
	case ScopePartner:
		return slices.Contains(assignedClients, clientID)
	case ScopeClient:
		fallthrough
	default: // CLIENT
		return homeClientID != nil && *homeClientID == clientID
	}
}

// UserIdentity carries human-user identity fields.
type UserIdentity struct {
	Email         string     `json:"email"`
	EmailVerified bool       `json:"emailVerified"`
	FirstName     *string    `json:"firstName,omitempty"`
	LastName      *string    `json:"lastName,omitempty"`
	PictureURL    *string    `json:"pictureUrl,omitempty"`
	Phone         *string    `json:"phone,omitempty"`
	ExternalID    *string    `json:"externalId,omitempty"`
	Provider      *string    `json:"provider,omitempty"`
	PasswordHash  *string    `json:"passwordHash,omitempty"`
	LastLoginAt   *time.Time `json:"lastLoginAt,omitempty"`
	// DevClientSecretRef is the encrypted client_credentials secret for the
	// self-service developer-token flow — distinct from PasswordHash, never
	// used for interactive login. Nil = no developer credential set.
	DevClientSecretRef       *string    `json:"-"`
	DevClientSecretUpdatedAt *time.Time `json:"devClientSecretUpdatedAt,omitempty"`
}

// NewUserIdentity builds an empty identity with the supplied email.
func NewUserIdentity(email string) *UserIdentity {
	return &UserIdentity{Email: email}
}

// DisplayName picks the best human-readable label.
func (u UserIdentity) DisplayName() string {
	if u.FirstName != nil && u.LastName != nil {
		return *u.FirstName + " " + *u.LastName
	}
	if u.FirstName != nil {
		return *u.FirstName
	}
	if u.LastName != nil {
		return *u.LastName
	}
	return u.Email
}

// ExternalIdentity references the OIDC provider for federated users.
type ExternalIdentity struct {
	ProviderID string `json:"providerId"`
	ExternalID string `json:"externalId"`
}

// Principal is the aggregate root. Unified for users and service accounts.
type Principal struct {
	ID                  ids.PrincipalID                 `json:"id"`
	Type                Type                            `json:"type"`
	Scope               UserScope                       `json:"scope"`
	ClientID            *ids.ClientID                   `json:"clientId,omitempty"`
	ApplicationID       *ids.ApplicationID              `json:"applicationId,omitempty"`
	Name                string                          `json:"name"`
	Active              bool                            `json:"active"`
	UserIdentity        *UserIdentity                   `json:"userIdentity,omitempty"`
	ServiceAccountID    *string                         `json:"serviceAccountId,omitempty"`
	Roles               []serviceaccount.RoleAssignment `json:"roles"`
	AssignedClients     []ids.ClientID                  `json:"assignedClients"`
	ClientIdentifierMap map[ids.ClientID]string         `json:"clientIdentifierMap,omitempty"`
	// ApplicationCodeMap maps accessible application id → application code.
	// Hydrated alongside AccessibleApplicationIDs so the `applications` claim
	// can carry "id:code" pairs, the way `clients` carries "id:identifier" —
	// a consumer then reads the human-meaningful half without a lookup.
	ApplicationCodeMap       map[ids.ApplicationID]string `json:"applicationCodeMap,omitempty"`
	AccessibleApplicationIDs []ids.ApplicationID          `json:"accessibleApplicationIds"`
	// AllApplications grants access to every application (present and future),
	// the application-axis analogue of the anchor client tier. When false, the
	// principal is restricted to AccessibleApplicationIDs. Stored (not derived
	// from Scope) so an anchor-tier service account can be pinned to a single
	// application. See migration 034.
	AllApplications bool `json:"allApplications"`
	// Synthetic marks a non-human test / smoke-test USER principal (migration
	// 186). Synthetic users never receive platform email, cannot hold ANCHOR
	// scope, platform roles, or all-applications access, and emit
	// `"synthetic": true` on minted tokens.
	Synthetic        bool              `json:"synthetic,omitempty"`
	ExternalIdentity *ExternalIdentity `json:"externalIdentity,omitempty"`
	CreatedAt        time.Time         `json:"createdAt"`
	UpdatedAt        time.Time         `json:"updatedAt"`

	// SessionsValidAfter, when set, ends every browser session (fc_session
	// cookie) whose issued-at is before it. Read-only here: it is written only
	// by Repository.InvalidateSessions / the InvalidateSessions flag below, never
	// by an upsert of a previously loaded entity. NULL = no session was ever
	// invalidated. See migration 116.
	SessionsValidAfter *time.Time `json:"-"`
	// InvalidateSessions asks Persist to stamp SessionsValidAfter = now in the
	// same transaction as the rest of the write. Transient: never stored or read.
	InvalidateSessions bool `json:"-"`
}

// SessionStamp is the value stored in sessions_valid_after for an invalidation at
// t: t truncated to the second, the resolution of a session cookie's issued-at,
// so a cookie minted after the invalidation in the same second still counts.
func SessionStamp(t time.Time) time.Time { return t.UTC().Truncate(time.Second) }

// SessionValidAt reports whether a browser session issued at iat still counts for
// this principal. A principal that never had its sessions invalidated accepts
// every session. Otherwise a session issued before the stamp is revoked; both
// sides are compared at one-second resolution, so a cookie minted in the same
// second as the stamp (by the response that caused it) counts. A session with
// no issued-at cannot be shown to postdate the stamp and is revoked.
func (p *Principal) SessionValidAt(iat time.Time) bool {
	if p.SessionsValidAfter == nil {
		return true
	}
	return !iat.Truncate(time.Second).Before(SessionStamp(*p.SessionsValidAfter))
}

// IDStr satisfies usecase.HasID.
func (p Principal) IDStr() string { return string(p.ID) }

// IsUser reports whether this principal is a USER (vs SERVICE).
func (p Principal) IsUser() bool { return p.Type == TypeUser }

// IsService reports whether this principal is a SERVICE account.
func (p Principal) IsService() bool { return p.Type == TypeService }

// IsSynthetic reports whether this principal is a synthetic (test/smoke) user.
func (p Principal) IsSynthetic() bool { return p.Synthetic }

// NewUser constructs a USER-type Principal with the supplied email/scope.
//
// A new user has no application access (AllApplications=false, no access
// rows): access to an application, or to all of them, is an explicit grant
// (PUT /api/principals/{id}/application-access), never a side effect of
// creating or syncing the user. The bootstrap admin (seed, fcdev init) opts in.
func NewUser(email string, scope UserScope) *Principal {
	now := time.Now().UTC()
	identity := NewUserIdentity(email)
	return &Principal{
		ID:                       ids.NewPrincipalID(),
		Type:                     TypeUser,
		Scope:                    scope,
		Name:                     identity.DisplayName(),
		Active:                   true,
		UserIdentity:             identity,
		Roles:                    []serviceaccount.RoleAssignment{},
		AssignedClients:          []ids.ClientID{},
		AccessibleApplicationIDs: []ids.ApplicationID{},
		AllApplications:          false,
		CreatedAt:                now,
		UpdatedAt:                now,
	}
}

// NewService constructs a SERVICE-type Principal.
func NewService(serviceAccountID, name string) *Principal {
	now := time.Now().UTC()
	return &Principal{
		ID:                       ids.NewPrincipalID(),
		Type:                     TypeService,
		Scope:                    ScopeAnchor,
		Name:                     name,
		Active:                   true,
		ServiceAccountID:         &serviceAccountID,
		Roles:                    []serviceaccount.RoleAssignment{},
		AssignedClients:          []ids.ClientID{},
		AccessibleApplicationIDs: []ids.ApplicationID{},
		AllApplications:          true,
		CreatedAt:                now,
		UpdatedAt:                now,
	}
}

// Activate flips Active=true.
func (p *Principal) Activate() {
	p.Active = true
	p.UpdatedAt = time.Now().UTC()
}

// Deactivate flips Active=false and ends the user's browser sessions.
func (p *Principal) Deactivate() {
	p.Active = false
	p.InvalidateSessions = true
	p.UpdatedAt = time.Now().UTC()
}

// SetPasswordHash updates the password hash on the user identity.
func (p *Principal) SetPasswordHash(hash string) {
	if p.UserIdentity == nil {
		p.UserIdentity = NewUserIdentity("")
	}
	p.UserIdentity.PasswordHash = &hash
	p.UpdatedAt = time.Now().UTC()
}

// SetDevClientSecretRef sets (or rotates) the encrypted developer
// client_credentials secret ref.
func (p *Principal) SetDevClientSecretRef(ref string) {
	if p.UserIdentity == nil {
		p.UserIdentity = NewUserIdentity("")
	}
	now := time.Now().UTC()
	p.UserIdentity.DevClientSecretRef = &ref
	p.UserIdentity.DevClientSecretUpdatedAt = &now
	p.UpdatedAt = now
}

// ClearDevClientSecretRef revokes the developer client_credentials secret.
func (p *Principal) ClearDevClientSecretRef() {
	if p.UserIdentity == nil {
		return
	}
	p.UserIdentity.DevClientSecretRef = nil
	p.UserIdentity.DevClientSecretUpdatedAt = nil
	p.UpdatedAt = time.Now().UTC()
}

// HasDevClientSecret reports whether a developer client_credentials secret
// is currently set.
func (p *Principal) HasDevClientSecret() bool {
	return p.UserIdentity != nil && p.UserIdentity.DevClientSecretRef != nil
}
