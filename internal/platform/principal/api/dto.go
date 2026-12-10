// dto.go contains the wire-format types for the principal API.
package api

import (
	"fmt"

	"github.com/flowcatalyst/flowcatalyst-go/internal/ids"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/principal"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/principal/operations"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/serviceaccount"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/httpcompat"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/jsontime"
)

// CreatePrincipalRequest is the wire body for POST /api/principals.
type CreatePrincipalRequest struct {
	Email    string  `json:"email"`
	Name     *string `json:"name,omitempty"`
	Scope    string  `json:"scope" doc:"Principal scope (ANCHOR, PARTNER, CLIENT)"`
	ClientID *string `json:"clientId,omitempty"`
	Password *string `json:"password,omitempty"`
	IDPType  *string `json:"idpType,omitempty"`
	// SendInvitation, ReturnInviteLink and InviteRedirectURI are USER-only
	// (ignored for service accounts) — see CreateUserRequest's doc comments
	// for the full field semantics and precedence rule; identical here.
	SendInvitation    *bool   `json:"sendInvitation,omitempty"`
	ReturnInviteLink  *bool   `json:"returnInviteLink,omitempty"`
	InviteRedirectURI *string `json:"inviteRedirectUri,omitempty"`
	// Synthetic marks a non-human test / smoke-test user. Synthetic users
	// never receive platform email, cannot hold ANCHOR scope, platform roles,
	// or all-applications access, and auto-generate a strong one-time password
	// when Password is omitted.
	Synthetic *bool `json:"synthetic,omitempty"`
	// GeneratePassword asks the platform to generate a strong 32-char random
	// password and return it once on the response (generatedPassword). Mutually
	// exclusive with Password; suppresses platform email.
	GeneratePassword *bool `json:"generatePassword,omitempty"`
}

func (r CreatePrincipalRequest) toCommand() operations.CreateCommand {
	return operations.CreateCommand{
		Email:            r.Email,
		Name:             r.Name,
		Scope:            r.Scope,
		ClientID:         r.ClientID,
		Password:         r.Password,
		IDPType:          r.IDPType,
		Synthetic:        r.Synthetic != nil && *r.Synthetic,
		GeneratePassword: r.GeneratePassword != nil && *r.GeneratePassword,
	}
}

// CreateUserRequest is the wire body for POST /api/principals/users — the
// SDK create-user shape. `scope` is optional and defaults to CLIENT; the
// email domain never upgrades it (a caller must ASK for ANCHOR/PARTNER, and
// those are only honoured when the domain setup backs them — anchor domain
// / PARTNER mapping). `clientId` accepts either the client's `clt_` id or
// its identifier slug.
type CreateUserRequest struct {
	Email    string  `json:"email"`
	Name     string  `json:"name"`
	Password *string `json:"password,omitempty"`
	// Scope defaults to CLIENT when omitted. ANCHOR requires the email's
	// domain to be a registered anchor domain (or ANCHOR mapping); PARTNER
	// requires a PARTNER email-domain mapping that allows the clientId.
	Scope *string `json:"scope,omitempty" enum:"ANCHOR,PARTNER,CLIENT"`
	// ClientID is the home client: a `clt_` id or the client's identifier
	// (looked up either way; unknown references are rejected).
	ClientID                  *string `json:"clientId,omitempty"`
	EnforcePasswordComplexity *bool   `json:"enforcePasswordComplexity,omitempty"`
	// SendInvitation controls whether the platform emails a newly-created
	// INTERNAL user at all. Defaults to true (omitted == true): a passwordless
	// user gets the "set your password" invite, a user created WITH a password
	// gets the "account created" welcome. Set to false when the calling
	// application is taking over the invitation itself (e.g. it will embed
	// returnInviteLink's link in its own branded email) — false suppresses
	// BOTH the invite and the welcome email; nothing is sent by the platform.
	// Ignored for service-account creates.
	SendInvitation *bool `json:"sendInvitation,omitempty"`
	// ReturnInviteLink, when true, mints a "set your password" invite token
	// and returns the live link as inviteLink in the response — for a
	// passwordless INTERNAL user only (OIDC/federated users have no
	// set-password step; a user created WITH a password has nothing to set).
	// Precedence: returnInviteLink:true ALWAYS suppresses the platform's own
	// invite email, even when sendInvitation is true (unset or true) — the
	// invite token can only be minted once per delivery (minting again to
	// email it would invalidate the very link just returned), so the caller
	// that asks for the link back is presumed to be sending its own email
	// with it. To get the platform-sent invite instead, leave
	// returnInviteLink unset/false. The link is a live 72h bearer credential:
	// treat it exactly like a password — never log it.
	ReturnInviteLink *bool `json:"returnInviteLink,omitempty"`
	// InviteRedirectURI is where the invitee is sent once they have set their
	// password (and enrolled 2FA, when their domain requires it) — typically
	// the calling application's own page, which then starts its own sign-in;
	// it is not an OAuth redirect URI. It rides on the invite token, so it
	// applies to both delivery modes: the platform-sent invite email and
	// returnInviteLink's link. Any absolute http(s) URL is accepted; a
	// malformed value rejects the whole request before the user is created
	// (INVITE_REDIRECT_URI_INVALID). Ignored when no invite is minted (a user
	// created with a password, a federated user, or sendInvitation:false
	// without returnInviteLink). Without it the invitee lands in the platform
	// console.
	InviteRedirectURI *string `json:"inviteRedirectUri,omitempty"`
	// Synthetic marks a non-human test / smoke-test user (see
	// CreatePrincipalRequest.Synthetic).
	Synthetic *bool `json:"synthetic,omitempty"`
	// GeneratePassword generates a strong 32-char random password and returns
	// it once as generatedPassword (see CreatePrincipalRequest.GeneratePassword).
	GeneratePassword *bool `json:"generatePassword,omitempty"`
}

// CreatePrincipalResponse is the wire body for POST /api/principals. It
// mirrors apicommon.CreatedResponse's `id` field but adds the optional
// inviteLink and generatedPassword — a dedicated type rather than growing the
// shared CreatedResponse, since that type is reused by many unrelated create
// endpoints that must never gain these fields.
type CreatePrincipalResponse struct {
	ID string `json:"id"`
	// InviteLink — see CreateUserRequest.ReturnInviteLink's doc comment for
	// the full semantics/precedence. Live 72h bearer credential: never log it.
	InviteLink *string `json:"inviteLink,omitempty"`
	// GeneratedPassword is populated ONLY on the create response when a strong
	// password was generated by the platform (generatePassword:true, or
	// synthetic:true with no password). Shown once — never persisted in
	// plaintext and never returned again. Never log it.
	GeneratedPassword *string `json:"generatedPassword,omitempty"`
}

// UpdatePrincipalRequest is the wire body for PUT /api/principals/{id}. It
// carries only a principal's display + status: the full name (`name`), active
// status (`active`), and `email` as a stable identity assertion. Scope and
// client association are deliberately NOT here — those are sensitive,
// anchor-gated changes served by the /client-access sub-resource (see
// GrantClientAccessRequest's `mode`). A principal in FlowCatalyst is, in
// practice, a full name + email + status, so that's all this endpoint mutates.
type UpdatePrincipalRequest struct {
	Name   *string `json:"name,omitempty"`
	Active *bool   `json:"active,omitempty"`
	Email  *string `json:"email,omitempty" doc:"Optional; asserted against the stored email — a different value is rejected, not treated as a rename"`
}

func (r UpdatePrincipalRequest) toCommand(id ids.PrincipalID) operations.UpdateCommand {
	return operations.UpdateCommand{
		ID:     id,
		Name:   r.Name,
		Active: r.Active,
		Email:  r.Email,
	}
}

// ResetPasswordRequest is the wire body for POST /api/principals/{id}/reset-password.
type ResetPasswordRequest struct {
	NewPassword string `json:"newPassword,omitempty"`
	// GeneratePassword generates a strong 32-char random password, stores its
	// hash, invalidates existing sessions, and returns the plaintext once on
	// the response (generatedPassword). Mutually exclusive with newPassword.
	GeneratePassword *bool `json:"generatePassword,omitempty"`
	// EnforcePasswordComplexity defaults to true (omitted == true): the full
	// central password policy runs (internal/platform/auth/passwordpolicy —
	// 8–128 characters, the common-password blocklist, and not derived from
	// the user's email or name). There are no upper/lower/digit/special
	// character-class rules. When false, the caller (e.g. an SDK application
	// that applies its own policy) opts out entirely and any password of at
	// least 2 characters is accepted. This field MUST exist on the DTO: huma
	// generates schemas with additionalProperties:false, so without it the
	// SDK's body ({newPassword, enforcePasswordComplexity}) is rejected with a
	// "validation failed" 400.
	EnforcePasswordComplexity *bool `json:"enforcePasswordComplexity,omitempty"`
}

// ResetPasswordResponse is the wire body for POST /api/principals/{id}/reset-password.
type ResetPasswordResponse struct {
	Message string `json:"message"`
	// GeneratedPassword is populated ONLY when the request asked for
	// generatePassword:true. One-time disclosure — never log it.
	GeneratedPassword *string `json:"generatedPassword,omitempty"`
}

// AssignPrincipalRolesRequest is the wire body for PUT /api/principals/{id}/roles.
type AssignPrincipalRolesRequest struct {
	Roles []string `json:"roles"`
}

// AssignApplicationAccessRequest is the wire body for
// PUT /api/principals/{id}/application-access.
type AssignApplicationAccessRequest struct {
	ApplicationIDs []string `json:"applicationIds"`
	// AllApplications, when present, sets whether the principal has access to
	// every application (present and future) — the application-axis analogue of
	// the anchor tier. Omitted (nil) leaves the current value unchanged, so a
	// caller that only edits the explicit list never accidentally flips it. Only
	// an assigner that itself holds all-applications access may set it true.
	AllApplications *bool `json:"allApplications,omitempty"`
	// ConfirmSelfRestriction must be true when the caller is removing THEIR OWN
	// all-applications flag (allApplications=false on their own principal):
	// afterwards they can no longer grant all-applications access. Without it the
	// request is rejected 409 SELF_RESTRICTION_REQUIRES_CONFIRMATION. Ignored
	// otherwise.
	ConfirmSelfRestriction *bool `json:"confirmSelfRestriction,omitempty"`
}

// GrantClientAccessRequest is the wire body for
// POST /api/principals/{id}/client-access.
type GrantClientAccessRequest struct {
	ClientID string `json:"clientId"`
}

// ClientAssociationRequest is the wire body for
// PUT /api/principals/{id}/client-association. It changes a principal's scope +
// client with explicit intent. clientId "*" makes the principal an ANCHOR; for a
// specific clientId, mode disambiguates: CHANGE_CLIENT replaces the home client
// (stays CLIENT scope), TO_PARTNER promotes to PARTNER keeping the old client and
// adding the new one. Anchor-gated.
type ClientAssociationRequest struct {
	ClientID string  `json:"clientId" doc:"Target client id, or \"*\" for anchor (all-client) access"`
	Mode     *string `json:"mode,omitempty" doc:"CHANGE_CLIENT | TO_PARTNER — required for a specific clientId, ignored for \"*\""`
}

// PrincipalResponse is the wire shape for a principal. It is intentionally
// flat (matching the fcsdk client + SPA): email/idpType are
// hoisted out of the identity, roles is a plain name list, and the password
// hash is never exposed. Richer per-assignment data is served by the
// dedicated /roles and /client-access sub-resources.
type PrincipalResponse struct {
	ID               string          `json:"id"`
	Type             string          `json:"type"`
	Scope            string          `json:"scope"`
	ClientID         *string         `json:"clientId,omitempty"`
	Name             string          `json:"name"`
	Active           bool            `json:"active"`
	Email            *string         `json:"email,omitempty"`
	IdpType          *string         `json:"idpType,omitempty"`
	Roles            []string        `json:"roles"`
	IsAnchorUser     bool            `json:"isAnchorUser"`
	Synthetic        bool            `json:"synthetic"`
	GrantedClientIDs []string        `json:"grantedClientIds"`
	CreatedAt        httpcompat.Time `json:"createdAt"`
	UpdatedAt        httpcompat.Time `json:"updatedAt"`
	// HasDeveloperCredential/DeveloperCredentialUpdatedAt describe the
	// self-service client_credentials secret — never the secret itself,
	// which is only ever returned once at set/rotate time.
	HasDeveloperCredential       bool             `json:"hasDeveloperCredential"`
	DeveloperCredentialUpdatedAt *httpcompat.Time `json:"developerCredentialUpdatedAt,omitempty"`
	// TwoFactorMethods lists the user's CONFIRMED second factors ("TOTP",
	// "EMAIL_PIN"). Populated only on the single-principal detail read
	// (getByID) — it's empty/absent on list responses to avoid an MFA lookup
	// per row. Empty means the user has no 2FA enrolled.
	TwoFactorMethods []string `json:"twoFactorMethods,omitempty"`
	// InviteLink is populated ONLY on a create-user response, and only when
	// the request asked for returnInviteLink:true (and the user is a
	// passwordless INTERNAL user). It is a live 72h bearer credential — the
	// same "set your password" link the platform would otherwise email —
	// never log it. Absent on every other read of a principal.
	InviteLink *string `json:"inviteLink,omitempty"`
	// GeneratedPassword is populated ONLY on a create-user response when the
	// platform generated a strong password (generatePassword:true, or
	// synthetic:true with no password). Shown once — never log it. Absent on
	// every other read of a principal.
	GeneratedPassword *string `json:"generatedPassword,omitempty"`
	// ServiceAccountID is the linked service account's id for a SERVICE
	// principal (the inverse of ServiceAccountResponse.PrincipalID) — absent
	// for a USER principal. Carried on every read: it's a column on the row
	// already loaded, no extra lookup.
	ServiceAccountID *string `json:"serviceAccountId,omitempty"`
}

// PrincipalVersionResponse is the wire body for
// GET /api/principals/{id}/version — the latest of the principal's own
// updated_at and that of any role it holds. A caller (an SDK's opt-in
// revocation check) treats an UpdatedAt after its token's issued-at as
// "something changed since this token was minted."
type PrincipalVersionResponse struct {
	UpdatedAt httpcompat.Time `json:"updatedAt"`
}

func fromEntity(p *principal.Principal) PrincipalResponse {
	var email, idpType *string
	if p.UserIdentity != nil {
		e := p.UserIdentity.Email
		email = &e
		// Report the actual stored provider (INTERNAL / OIDC). The original
		// implementation hardcoded "INTERNAL" here, which mislabels OIDC-linked
		// users in the admin UI; we surface the real value from the principal's
		// identity (idp_type column → UserIdentity.Provider).
		if p.UserIdentity.Provider != nil && *p.UserIdentity.Provider != "" {
			idpType = p.UserIdentity.Provider
		} else {
			internal := "INTERNAL"
			idpType = &internal
		}
	}
	roles := make([]string, 0, len(p.Roles))
	for _, r := range p.Roles {
		roles = append(roles, r.Role.String())
	}
	granted := p.AssignedClients
	if granted == nil {
		granted = []ids.ClientID{}
	}
	var hasDevCred bool
	var devCredUpdatedAt *httpcompat.Time
	if p.UserIdentity != nil && p.UserIdentity.DevClientSecretRef != nil {
		hasDevCred = true
		if p.UserIdentity.DevClientSecretUpdatedAt != nil {
			v := jsontime.New(*p.UserIdentity.DevClientSecretUpdatedAt)
			devCredUpdatedAt = &v
		}
	}
	return PrincipalResponse{
		ID:                           string(p.ID),
		Type:                         string(p.Type),
		Scope:                        string(p.Scope),
		ClientID:                     ids.StringPtr(p.ClientID),
		Name:                         p.Name,
		Active:                       p.Active,
		Email:                        email,
		IdpType:                      idpType,
		Roles:                        roles,
		IsAnchorUser:                 p.Scope.IsAnchor(),
		Synthetic:                    p.Synthetic,
		GrantedClientIDs:             ids.Strings(granted),
		CreatedAt:                    jsontime.New(p.CreatedAt),
		UpdatedAt:                    jsontime.New(p.UpdatedAt),
		HasDeveloperCredential:       hasDevCred,
		DeveloperCredentialUpdatedAt: devCredUpdatedAt,
		ServiceAccountID:             p.ServiceAccountID,
	}
}

// PrincipalListResponse is the wire shape for GET /api/principals:
// `{principals, total}` rather than the
// platform's generic `{items}` envelope. The SPA's UserListPage reads
// `response.principals` + `response.total` directly.
type PrincipalListResponse struct {
	Principals []PrincipalResponse `json:"principals"`
	Total      int                 `json:"total"`
}

// DeveloperUserListResponse is the wire shape for
// GET /api/principals/developer-users — every USER principal currently
// holding the developer role, for the Developer Users admin page.
type DeveloperUserListResponse struct {
	Principals []PrincipalResponse `json:"principals"`
	Total      int                 `json:"total"`
}

// SetDeveloperCredentialResponse is the wire shape for
// POST /api/principals/{id}/developer-credential. The plaintext client
// secret is only ever returned once, at set/rotate time — never again.
type SetDeveloperCredentialResponse struct {
	ID           string `json:"id"`
	ClientSecret string `json:"clientSecret,omitempty"`
}

// ClientAccessGrantResponse is the wire shape for a single client-access
// grant. Matches the fcsdk client + SPA.
type ClientAccessGrantResponse struct {
	ID        string           `json:"id"`
	ClientID  string           `json:"clientId"`
	GrantedAt httpcompat.Time  `json:"grantedAt"`
	ExpiresAt *httpcompat.Time `json:"expiresAt,omitempty"`
}

func clientAccessGrantFromEntity(g *principal.ClientAccessGrant) ClientAccessGrantResponse {
	return ClientAccessGrantResponse{
		ID:        g.ID,
		ClientID:  g.ClientID.String(),
		GrantedAt: jsontime.New(g.GrantedAt),
	}
}

// ClientAccessGrantListResponse is the wire shape for
// GET /api/principals/{id}/client-access.
type ClientAccessGrantListResponse struct {
	Grants []ClientAccessGrantResponse `json:"grants"`
}

// CheckEmailDomainResponse is the 200 body for
// GET /api/principals/check-email-domain. It is the SUPERSET of two shapes:
//
//   - The slim auth fields (authMethod/loginUrl/idpIssuer) — retained for
//     back-compat. Note the login page does NOT use this endpoint; it checks
//     domains via the separate POST /auth/check-domain handler, so nothing
//     here drives login.
//   - The rich fields the SPA's UserCreatePage needs to preview the new user's
//     derived scope, decide whether a clientId must be supplied, and constrain
//     the client picker. `info`/`warning` are display strings, nullable
//     (serialized as JSON null when absent) to match the SPA's `string | null`.
type CheckEmailDomainResponse struct {
	AuthMethod string `json:"authMethod"` // "internal" | "external"
	LoginURL   string `json:"loginUrl,omitempty"`
	IDPIssuer  string `json:"idpIssuer,omitempty"`

	Domain           string   `json:"domain"`
	AuthProvider     string   `json:"authProvider"` // IdP type: "INTERNAL" | "OIDC" | "SAML"
	IsAnchorDomain   bool     `json:"isAnchorDomain"`
	HasIDPConfig     bool     `json:"hasIdpConfig"`
	EmailExists      bool     `json:"emailExists"`
	Info             *string  `json:"info"`         // display hint; null when none
	Warning          *string  `json:"warning"`      // display warning; null when none
	DerivedScope     string   `json:"derivedScope"` // "ANCHOR" | "PARTNER" | "CLIENT"
	RequiresClientID bool     `json:"requiresClientId"`
	AllowedClientIDs []string `json:"allowedClientIds"`
}

// PrincipalRoleAssignmentDTO is a single role assignment row. Matches the
// fcsdk PrincipalRoleResponse + SPA RoleAssignment.
type PrincipalRoleAssignmentDTO struct {
	ID               string          `json:"id"`
	RoleName         string          `json:"roleName"`
	AssignmentSource string          `json:"assignmentSource"`
	AssignedAt       httpcompat.Time `json:"assignedAt"`
}

// roleAssignmentDTOs builds the wire rows for a principal's roles. The id is
// synthetic (principals don't store a per-assignment id), using the
// "{principalID}-role-{i}" scheme so the SPA has a stable :key.
func roleAssignmentDTOs(principalID ids.PrincipalID, roles []serviceaccount.RoleAssignment) []PrincipalRoleAssignmentDTO {
	out := make([]PrincipalRoleAssignmentDTO, 0, len(roles))
	for i, r := range roles {
		source := "ADMIN"
		if r.AssignmentSource != nil {
			source = *r.AssignmentSource
		}
		out = append(out, PrincipalRoleAssignmentDTO{
			ID:               fmt.Sprintf("%s-role-%d", principalID, i),
			RoleName:         r.Role.String(),
			AssignmentSource: source,
			AssignedAt:       jsontime.New(r.AssignedAt),
		})
	}
	return out
}

// PrincipalRoleListResponse is the wire shape for
// GET /api/principals/{id}/roles.
type PrincipalRoleListResponse struct {
	Roles []PrincipalRoleAssignmentDTO `json:"roles"`
}

// RolesAssignedResponse is the wire shape for PUT /api/principals/{id}/roles.
type RolesAssignedResponse struct {
	Roles   []PrincipalRoleAssignmentDTO `json:"roles"`
	Added   []string                     `json:"added"`
	Removed []string                     `json:"removed"`
}

// AddRoleRequest is the body for POST /api/principals/{id}/roles.
type AddRoleRequest struct {
	Role string `json:"role"`
}

// ApplicationAccessResponse is a single application-access row.
type ApplicationAccessResponse struct {
	ApplicationID   string `json:"applicationId"`
	ApplicationCode string `json:"applicationCode"`
	ApplicationName string `json:"applicationName"`
}

// ApplicationAccessListResponse is the wire shape for
// GET /api/principals/{id}/application-access.
type ApplicationAccessListResponse struct {
	Applications []ApplicationAccessResponse `json:"applications"`
	Total        int                         `json:"total"`
	// AllApplications reports whether the principal has access to every
	// application (present and future) — the application-axis analogue of the
	// anchor tier. When true the explicit Applications list is moot; the UI
	// surfaces this as the "all applications" toggle.
	AllApplications bool `json:"allApplications"`
}

// SetApplicationAccessResponse is the wire shape for
// PUT /api/principals/{id}/application-access.
type SetApplicationAccessResponse struct {
	Applications []ApplicationAccessResponse `json:"applications"`
	Added        int                         `json:"added"`
	Removed      int                         `json:"removed"`
	// AllApplications echoes the principal's all-applications state after the
	// assignment so the caller can reflect it without a follow-up read.
	AllApplications bool `json:"allApplications"`
}

// PrincipalAvailableApplication is a row in the available-apps list.
type PrincipalAvailableApplication struct {
	ID   string `json:"id"`
	Code string `json:"code"`
	Name string `json:"name"`
}

// PrincipalAvailableApplicationsResponse is the wire shape for
// GET /api/principals/{id}/available-applications.
type PrincipalAvailableApplicationsResponse struct {
	Applications []PrincipalAvailableApplication `json:"applications"`
}

// BulkImportRequest is the body of POST /api/principals/bulk-import: a list of
// users to onboard under a single client. Each missing user is created as a
// CLIENT-scope user with the listed roles (validated against the client's
// applications); existing users are skipped.
type BulkImportRequest struct {
	ClientID string           `json:"clientId" doc:"Client all imported users are created under"`
	Users    []BulkImportUser `json:"users"`
}

// BulkImportUser is one CSV row: full name, email, and the roles to assign.
type BulkImportUser struct {
	Name  string   `json:"name"`
	Email string   `json:"email"`
	Roles []string `json:"roles,omitempty" doc:"Role names to assign (pipe-separated in the CSV)"`
}

// BulkImportResult is the per-row outcome.
type BulkImportResult struct {
	Row     int    `json:"row"`
	Email   string `json:"email"`
	Status  string `json:"status" doc:"created | exists | dropped | error"`
	Message string `json:"message,omitempty"`
}

// BulkImportResponse summarises a bulk import.
type BulkImportResponse struct {
	Created int                `json:"created"`
	Skipped int                `json:"skipped"`
	Failed  int                `json:"failed"`
	Results []BulkImportResult `json:"results"`
}

// Limits for POST /api/principals/match-emails.
const (
	maxMatchEmailsTextBytes = 200_000
	maxMatchEmails          = 1000
)

// MatchEmailsRequest is the body of POST /api/principals/match-emails. Both
// fields are optional; every entry of emails and the text go through the same
// parser (principal.ParseEmailList), emails first.
type MatchEmailsRequest struct {
	Text   string   `json:"text,omitempty" doc:"Pasted address list: commas, semicolons, whitespace or 'Name <addr>' entries"`
	Emails []string `json:"emails,omitempty" doc:"Addresses (each entry is parsed like text)"`
}

// MatchEmailsResponse is the outcome, in input order. Unmatched covers both
// unknown addresses and users the caller may not see.
type MatchEmailsResponse struct {
	Matches   []PrincipalResponse `json:"matches"`
	Unmatched []string            `json:"unmatched"`
	Invalid   []string            `json:"invalid"`
}
