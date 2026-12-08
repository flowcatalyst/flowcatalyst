// dto.go contains the wire-format types for the auth admin API.
package api

import (
	"time"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/auth"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/auth/operations"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/httpcompat"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/jsontime"
)

// ── OAuthClient ───────────────────────────────────────────────────────────

// CreateOAuthClientRequest is the wire body for POST /api/oauth-clients.
// The OAuth2 client_id is NOT part of the request: it is always
// backend-generated as a branded TSID (`oac_…`), exactly like the
// service-account and login-client provision flows. Internal callers that
// pre-generate one set it on the operations command directly.
type CreateOAuthClientRequest struct {
	ClientName   string   `json:"clientName"`
	ClientType   string   `json:"clientType" doc:"PUBLIC or CONFIDENTIAL"`
	RedirectURIs []string `json:"redirectUris,omitempty"`
	GrantTypes   []string `json:"grantTypes,omitempty"`
	// DefaultScopes is the client's scope list — the single wire name, matching
	// UpdateOAuthClientRequest and OAuthClientResponse so a read-modify-write
	// round trip is lossless.
	DefaultScopes []string `json:"defaultScopes,omitempty"`
	// PKCERequired toggles whether /oauth/authorize demands a code_challenge.
	// Pointer so an omitted value keeps the entity's type-derived default
	// rather than forcing false.
	PKCERequired *bool `json:"pkceRequired,omitempty"`
	// IDTokenSignedResponseAlg selects the algorithm that signs ID tokens issued
	// to this client. Omitted = RS256.
	IDTokenSignedResponseAlg *string `json:"idTokenSignedResponseAlg,omitempty" enum:"RS256,EdDSA,ML-DSA-65" doc:"Algorithm that signs ID tokens issued to this client (OIDC id_token_signed_response_alg). Default RS256; EdDSA is Ed25519 (RFC 8037); ML-DSA-65 is post-quantum (FIPS 204)."`
	// AccessTokenSignedResponseAlg selects the algorithm that signs access tokens
	// issued to this client. Omitted = the platform default.
	AccessTokenSignedResponseAlg *string `json:"accessTokenSignedResponseAlg,omitempty" enum:"RS256,ML-DSA-65" doc:"Algorithm that signs access tokens issued to this client. Omitted = the platform default (FC_JWT_ACCESS_TOKEN_ALG, RS256 unless overridden); ML-DSA-65 is post-quantum (FIPS 204). Choose ML-DSA-65 only when every service that verifies this client's access tokens can verify ML-DSA-65."`
	// PostLogoutRedirectURIs is the OIDC RP-Initiated Logout whitelist,
	// persisted and validated by /auth/oidc/session/end.
	PostLogoutRedirectURIs []string `json:"postLogoutRedirectUris,omitempty"`
	// AllowedOrigins is the CORS origin allowlist (persisted).
	AllowedOrigins []string `json:"allowedOrigins,omitempty"`
	// ApplicationIDs scopes the client to specific applications (persisted).
	ApplicationIDs []string `json:"applicationIds,omitempty"`
	PrincipalID    *string  `json:"principalId,omitempty"`
	// PortalClientID marks this OAuth client as a portal entry point owned
	// by that tenant client (admitted to /portal/authorize, refused at
	// /oauth/authorize).
	PortalClientID *string `json:"portalClientId,omitempty"`
	// PortalAppID links this portal client to one of the client's portal
	// apps (logins then need the app grant; the id_token carries its code).
	// Implies portalClientId = the app's client.
	PortalAppID *string `json:"portalAppId,omitempty"`
	// APIAccess opts this trusted first-party client into authority-bearing
	// interactive access tokens (token_use=api, narrowed to the client's
	// applications). Mutually exclusive with portalClientId.
	APIAccess *bool `json:"apiAccess,omitempty"`
	// PublishCredentials copies a CONFIDENTIAL client's id and secret to the
	// configured parameter store; a client belonging to a service account is
	// published with it.
	PublishCredentials *bool   `json:"publishCredentials,omitempty" doc:"Also publish the client id and secret to the configured store (Parameter Store). Omitted takes the platform default (never for a PUBLIC client or one belonging to a service account); true is refused 400 CREDENTIAL_PUBLISHING_UNAVAILABLE when publishing is not configured, CREDENTIAL_PUBLISHING_NOT_CONFIDENTIAL for a PUBLIC client, CREDENTIAL_PUBLISHING_LINKED for a service account's client."`
	PublishBasePath    *string `json:"publishBasePath,omitempty" doc:"Replaces the template's path before the credential name; must lie under the platform's publishing prefix."`
}

func (r CreateOAuthClientRequest) toCommand() operations.CreateOAuthClientCommand {
	return operations.CreateOAuthClientCommand{
		ClientName:                   r.ClientName,
		ClientType:                   r.ClientType,
		RedirectURIs:                 r.RedirectURIs,
		PostLogoutRedirectURIs:       r.PostLogoutRedirectURIs,
		GrantTypes:                   r.GrantTypes,
		Scopes:                       r.DefaultScopes,
		AllowedOrigins:               r.AllowedOrigins,
		ApplicationIDs:               r.ApplicationIDs,
		PrincipalID:                  r.PrincipalID,
		PKCERequired:                 r.PKCERequired,
		IDTokenSignedResponseAlg:     r.IDTokenSignedResponseAlg,
		AccessTokenSignedResponseAlg: r.AccessTokenSignedResponseAlg,
		PortalClientID:               r.PortalClientID,
		PortalAppID:                  r.PortalAppID,
		APIAccess:                    r.APIAccess,
		PublishCredentials:           r.PublishCredentials,
		PublishBasePath:              r.PublishBasePath,
	}
}

// UpdateOAuthClientRequest is the wire body for PUT /api/oauth-clients/{id}.
// The SPA sends `defaultScopes` (the same wire name as OAuthClientResponse and
// CreateOAuthClientRequest) and `pkceRequired`; both are accepted here so the
// body validates (the schema is additionalProperties:false, so unknown fields
// would otherwise 400).
type UpdateOAuthClientRequest struct {
	ClientName             *string  `json:"clientName,omitempty"`
	RedirectURIs           []string `json:"redirectUris,omitempty"`
	PostLogoutRedirectURIs []string `json:"postLogoutRedirectUris,omitempty"`
	GrantTypes             []string `json:"grantTypes,omitempty"`
	// DefaultScopes is the client's scope list (matches
	// OAuthClientResponse.defaultScopes and CreateOAuthClientRequest).
	DefaultScopes  []string `json:"defaultScopes,omitempty"`
	AllowedOrigins []string `json:"allowedOrigins,omitempty"`
	ApplicationIDs []string `json:"applicationIds,omitempty"`
	// PKCERequired toggles whether /oauth/authorize demands a code_challenge.
	PKCERequired *bool `json:"pkceRequired,omitempty"`
	// IDTokenSignedResponseAlg: RS256, EdDSA or ML-DSA-65; empty string resets to the
	// default (RS256); omitted keeps. Validated by the operation.
	IDTokenSignedResponseAlg *string `json:"idTokenSignedResponseAlg,omitempty" doc:"Algorithm that signs ID tokens issued to this client: RS256, EdDSA or ML-DSA-65. Empty string resets to the default (RS256); omitted keeps the current value."`
	// AccessTokenSignedResponseAlg: RS256 or ML-DSA-65; empty string resets to the
	// platform default; omitted keeps. Validated by the operation.
	AccessTokenSignedResponseAlg *string `json:"accessTokenSignedResponseAlg,omitempty" doc:"Algorithm that signs access tokens issued to this client: RS256 or ML-DSA-65. Empty string resets to the platform default; omitted keeps the current value. Choose ML-DSA-65 only when every service that verifies this client's access tokens can verify ML-DSA-65."`
	// PortalClientID marks this OAuth client as a portal entry point owned by
	// that tenant client (empty string clears the flag; omitted keeps it).
	PortalClientID *string `json:"portalClientId,omitempty"`
	// PortalAppID links a portal app (empty string unlinks; omitted keeps).
	// Implies portalClientId = the app's client.
	PortalAppID *string `json:"portalAppId,omitempty"`
	// APIAccess opts into authority-bearing interactive access tokens.
	APIAccess *bool `json:"apiAccess,omitempty"`
}

func (r UpdateOAuthClientRequest) toCommand(id string) operations.UpdateOAuthClientCommand {
	return operations.UpdateOAuthClientCommand{
		ID:                           id,
		ClientName:                   r.ClientName,
		RedirectURIs:                 r.RedirectURIs,
		PostLogoutRedirectURIs:       r.PostLogoutRedirectURIs,
		GrantTypes:                   r.GrantTypes,
		Scopes:                       r.DefaultScopes,
		AllowedOrigins:               r.AllowedOrigins,
		ApplicationIDs:               r.ApplicationIDs,
		PKCERequired:                 r.PKCERequired,
		IDTokenSignedResponseAlg:     r.IDTokenSignedResponseAlg,
		AccessTokenSignedResponseAlg: r.AccessTokenSignedResponseAlg,
		PortalClientID:               r.PortalClientID,
		PortalAppID:                  r.PortalAppID,
		APIAccess:                    r.APIAccess,
	}
}

// OAuthClientApplicationRef is the {id, name} shape the SPA's ApplicationRef
// expects (oauth-clients.ts:5-8). Built from the client's applicationIds by
// State.fillApplicationRefs, which resolves each id to its application name.
type OAuthClientApplicationRef struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// OAuthClientResponse mirrors the SPA's OAuthClient (oauth-clients.ts:10-26).
// Several fields have no backing column on the Go auth.OAuthClient entity and
// are emitted as safe defaults (see oauthClientFromEntity) so the SPA — which
// reads e.g. data.applications.length unconditionally — never crashes.
type OAuthClientResponse struct {
	ID                     string   `json:"id"`
	ClientID               string   `json:"clientId"`
	ClientName             string   `json:"clientName"`
	ClientType             string   `json:"clientType"`
	RedirectURIs           []string `json:"redirectUris"`
	PostLogoutRedirectURIs []string `json:"postLogoutRedirectUris"`
	AllowedOrigins         []string `json:"allowedOrigins"`
	GrantTypes             []string `json:"grantTypes"`
	// DefaultScopes is the entity's Scopes slice (renamed for the SPA).
	DefaultScopes []string `json:"defaultScopes"`
	// PKCERequired mirrors the entity's pkce_required flag.
	PKCERequired bool `json:"pkceRequired"`
	// IDTokenSignedResponseAlg is the effective ID-token signing algorithm
	// (RS256 when none is set).
	IDTokenSignedResponseAlg string `json:"idTokenSignedResponseAlg" enum:"RS256,EdDSA,ML-DSA-65" doc:"Algorithm that signs ID tokens issued to this client (OIDC id_token_signed_response_alg)."`
	// AccessTokenSignedResponseAlg is the client's chosen access-token signing
	// algorithm; absent when the client follows the platform default.
	AccessTokenSignedResponseAlg string   `json:"accessTokenSignedResponseAlg,omitempty" enum:"RS256,ML-DSA-65" doc:"Algorithm that signs access tokens issued to this client; absent = the platform default."`
	ApplicationIDs               []string `json:"applicationIds"`
	// Applications is the {id, name} display form of ApplicationIDs,
	// populated by State.fillApplicationRefs (a deleted application falls
	// back to its id as the name). The SPA list page reads
	// data.applications.length unconditionally, so it MUST be present.
	Applications []OAuthClientApplicationRef `json:"applications"`
	Active       bool                        `json:"active"`
	// ServiceAccountPrincipalID maps from the entity's PrincipalID.
	ServiceAccountPrincipalID *string `json:"serviceAccountPrincipalId,omitempty"`
	// PortalClientID marks a portal entry point (see the create request).
	PortalClientID *string `json:"portalClientId,omitempty"`
	// PortalAppID is the linked portal app (see the create request).
	PortalAppID *string `json:"portalAppId,omitempty"`
	// APIAccess mirrors the entity flag (see the create request).
	APIAccess bool `json:"apiAccess"`
	// PreviousSecretExpiresAt is when a rotation overlap lapses. ABSENT means
	// there is no overlap in flight — not that one expired — so a client rotated
	// with graceSeconds:0 must not render a stale countdown.
	PreviousSecretExpiresAt *jsontime.Time `json:"previousSecretExpiresAt,omitempty"`
	// PreviousSecretLastUsedAt is when the superseded secret was last accepted.
	// NULL means nobody has used it since the rotation — the reassuring state,
	// and the difference between "safe to revoke" and "someone hasn't
	// redeployed". Paired with the expiry it answers the whole question: how
	// long is left, and is anyone still there.
	PreviousSecretLastUsedAt *jsontime.Time  `json:"previousSecretLastUsedAt,omitempty"`
	CreatedAt                httpcompat.Time `json:"createdAt"`
	UpdatedAt                httpcompat.Time `json:"updatedAt"`
}

func oauthClientFromEntity(c *auth.OAuthClient) OAuthClientResponse {
	uris := c.RedirectURIs
	if uris == nil {
		uris = []string{}
	}
	grants := c.GrantTypes
	if grants == nil {
		grants = []string{}
	}
	scopes := c.Scopes
	if scopes == nil {
		scopes = []string{}
	}
	plUris := c.PostLogoutRedirectURIs
	if plUris == nil {
		plUris = []string{}
	}
	origins := c.AllowedOrigins
	if origins == nil {
		origins = []string{}
	}
	appIDs := c.ApplicationIDs
	if appIDs == nil {
		appIDs = []string{}
	}
	return OAuthClientResponse{
		ID:                           c.ID,
		ClientID:                     c.ClientID,
		ClientName:                   c.ClientName,
		ClientType:                   string(c.ClientType),
		RedirectURIs:                 uris,
		PostLogoutRedirectURIs:       plUris,
		AllowedOrigins:               origins,
		GrantTypes:                   grants,
		DefaultScopes:                scopes,
		PKCERequired:                 c.PKCERequired,
		IDTokenSignedResponseAlg:     effectiveIDTokenAlg(c.IDTokenSignedResponseAlg),
		AccessTokenSignedResponseAlg: c.AccessTokenSignedResponseAlg,
		ApplicationIDs:               appIDs,
		Applications:                 []OAuthClientApplicationRef{},
		Active:                       c.Active,
		ServiceAccountPrincipalID:    c.PrincipalID,
		PortalClientID:               c.PortalClientID,
		PortalAppID:                  c.PortalAppID,
		APIAccess:                    c.APIAccess,
		CreatedAt:                    jsontime.New(c.CreatedAt),
		UpdatedAt:                    jsontime.New(c.UpdatedAt),
		// Only surfaced while an overlap is actually in flight: absent must mean
		// "no overlap", never "an overlap that lapsed", or the drawer would show
		// a countdown for a client rotated with an immediate cutover.
		PreviousSecretExpiresAt:  optJSONTime(c.UsablePreviousSecretRef() != nil, c.PreviousSecretExpiresAt),
		PreviousSecretLastUsedAt: optJSONTime(c.UsablePreviousSecretRef() != nil, c.PreviousSecretLastUsedAt),
	}
}

// optJSONTime renders t only when the overlap it describes is live.
func optJSONTime(live bool, t *time.Time) *jsontime.Time {
	if !live || t == nil {
		return nil
	}
	v := jsontime.New(*t)
	return &v
}

// OAuthClientListResponse is the wire shape for GET /api/oauth-clients:
// `{clients}` (no total). SPA's
// OAuthClientListPage reads `response.clients`.
type OAuthClientListResponse struct {
	Clients []OAuthClientResponse `json:"clients"`
}

// CreateOAuthClientResponse is the wire shape for POST /api/oauth-clients.
// The SPA reads response.client.* and response.clientSecret
// (oauth-clients.ts:56-60, OAuthClientCreatePage.vue:176-184).
// The client_secret plaintext is only emitted once, on creation.
type CreateOAuthClientResponse struct {
	Client       OAuthClientResponse `json:"client"`
	ClientSecret string              `json:"clientSecret,omitempty"`
}

// RotateOAuthClientSecretResponse is returned on rotate. The SPA reads
// {clientId, clientSecret} (oauth-clients.ts:62-65) — note clientId is the
// public client_id string, not the internal id.
type RotateOAuthClientSecretResponse struct {
	ClientID     string `json:"clientId"`
	ClientSecret string `json:"clientSecret,omitempty"`
	// PreviousSecretExpiresAt is when the superseded secret stops being
	// accepted. Omitted when the rotation was an immediate cutover, which is
	// how a caller tells the two apart.
	PreviousSecretExpiresAt *jsontime.Time `json:"previousSecretExpiresAt,omitempty"`
}

// RotateOAuthClientSecretRequest is the optional body for rotate-secret. Sent
// body-less, the outgoing secret keeps working for the default overlap.
type RotateOAuthClientSecretRequest struct {
	// GraceSeconds is how long the outgoing secret stays acceptable. Omit for
	// the default overlap; 0 cuts over immediately, dropping the old secret on
	// the spot — the right choice when it may be compromised.
	GraceSeconds *int64 `json:"graceSeconds,omitempty"`
}

// ── AnchorDomain ──────────────────────────────────────────────────────────

// CreateAnchorDomainRequest is the wire body for POST /api/anchor-domains.
type CreateAnchorDomainRequest struct {
	Domain string `json:"domain"`
}

func (r CreateAnchorDomainRequest) toCommand() operations.CreateAnchorDomainCommand {
	return operations.CreateAnchorDomainCommand{Domain: r.Domain}
}

// UpdateAnchorDomainRequest is the wire body for PUT /api/anchor-domains/{id}.
type UpdateAnchorDomainRequest struct {
	Domain string `json:"domain"`
}

func (r UpdateAnchorDomainRequest) toCommand(id string) operations.UpdateAnchorDomainCommand {
	return operations.UpdateAnchorDomainCommand{ID: id, Domain: r.Domain}
}

// AnchorDomainResponse mirrors auth.AnchorDomain.
type AnchorDomainResponse struct {
	ID        string          `json:"id"`
	Domain    string          `json:"domain"`
	CreatedAt httpcompat.Time `json:"createdAt"`
	UpdatedAt httpcompat.Time `json:"updatedAt"`
}

func anchorDomainFromEntity(a *auth.AnchorDomain) AnchorDomainResponse {
	return AnchorDomainResponse{
		ID:        a.ID,
		Domain:    a.Domain,
		CreatedAt: jsontime.New(a.CreatedAt),
		UpdatedAt: jsontime.New(a.UpdatedAt),
	}
}

// AnchorDomainListResponse is the wire shape for GET /api/anchor-domains.
type AnchorDomainListResponse struct {
	Items []AnchorDomainResponse `json:"items"`
}

// ── ClientAuthConfig ──────────────────────────────────────────────────────

// CreateAuthConfigRequest is the wire body for POST /api/auth-configs.
type CreateAuthConfigRequest struct {
	EmailDomain         string   `json:"emailDomain"`
	ConfigType          string   `json:"configType"`
	PrimaryClientID     *string  `json:"primaryClientId,omitempty"`
	AdditionalClientIDs []string `json:"additionalClientIds,omitempty"`
	GrantedClientIDs    []string `json:"grantedClientIds,omitempty"`
	AuthProvider        string   `json:"authProvider"`
	OIDCIssuerURL       *string  `json:"oidcIssuerUrl,omitempty"`
	OIDCClientID        *string  `json:"oidcClientId,omitempty"`
	OIDCMultiTenant     bool     `json:"oidcMultiTenant"`
	OIDCIssuerPattern   *string  `json:"oidcIssuerPattern,omitempty"`
	OIDCClientSecretRef *string  `json:"oidcClientSecretRef,omitempty"`
}

func (r CreateAuthConfigRequest) toCommand() operations.CreateAuthConfigCommand {
	return operations.CreateAuthConfigCommand{
		EmailDomain:         r.EmailDomain,
		ConfigType:          r.ConfigType,
		PrimaryClientID:     r.PrimaryClientID,
		AdditionalClientIDs: r.AdditionalClientIDs,
		GrantedClientIDs:    r.GrantedClientIDs,
		AuthProvider:        r.AuthProvider,
		OIDCIssuerURL:       r.OIDCIssuerURL,
		OIDCClientID:        r.OIDCClientID,
		OIDCMultiTenant:     r.OIDCMultiTenant,
		OIDCIssuerPattern:   r.OIDCIssuerPattern,
		OIDCClientSecretRef: r.OIDCClientSecretRef,
	}
}

// UpdateAuthConfigRequest is the wire body for PUT /api/auth-configs/{id}.
type UpdateAuthConfigRequest struct {
	PrimaryClientID     *string  `json:"primaryClientId,omitempty"`
	AdditionalClientIDs []string `json:"additionalClientIds,omitempty"`
	GrantedClientIDs    []string `json:"grantedClientIds,omitempty"`
	AuthProvider        *string  `json:"authProvider,omitempty"`
	OIDCIssuerURL       *string  `json:"oidcIssuerUrl,omitempty"`
	OIDCClientID        *string  `json:"oidcClientId,omitempty"`
	OIDCMultiTenant     *bool    `json:"oidcMultiTenant,omitempty"`
	OIDCIssuerPattern   *string  `json:"oidcIssuerPattern,omitempty"`
	OIDCClientSecretRef *string  `json:"oidcClientSecretRef,omitempty"`
}

func (r UpdateAuthConfigRequest) toCommand(id string) operations.UpdateAuthConfigCommand {
	return operations.UpdateAuthConfigCommand{
		ID:                  id,
		PrimaryClientID:     r.PrimaryClientID,
		AdditionalClientIDs: r.AdditionalClientIDs,
		GrantedClientIDs:    r.GrantedClientIDs,
		AuthProvider:        r.AuthProvider,
		OIDCIssuerURL:       r.OIDCIssuerURL,
		OIDCClientID:        r.OIDCClientID,
		OIDCMultiTenant:     r.OIDCMultiTenant,
		OIDCIssuerPattern:   r.OIDCIssuerPattern,
		OIDCClientSecretRef: r.OIDCClientSecretRef,
	}
}

// AuthConfigResponse mirrors auth.ClientAuthConfig.
type AuthConfigResponse struct {
	ID                  string          `json:"id"`
	EmailDomain         string          `json:"emailDomain"`
	ConfigType          string          `json:"configType"`
	PrimaryClientID     *string         `json:"primaryClientId,omitempty"`
	AdditionalClientIDs []string        `json:"additionalClientIds"`
	GrantedClientIDs    []string        `json:"grantedClientIds"`
	AuthProvider        string          `json:"authProvider"`
	OIDCIssuerURL       *string         `json:"oidcIssuerUrl,omitempty"`
	OIDCClientID        *string         `json:"oidcClientId,omitempty"`
	OIDCMultiTenant     bool            `json:"oidcMultiTenant"`
	OIDCIssuerPattern   *string         `json:"oidcIssuerPattern,omitempty"`
	OIDCClientSecretRef *string         `json:"oidcClientSecretRef,omitempty"`
	CreatedAt           httpcompat.Time `json:"createdAt"`
	UpdatedAt           httpcompat.Time `json:"updatedAt"`
}

func authConfigFromEntity(c *auth.ClientAuthConfig) AuthConfigResponse {
	addl := c.AdditionalClientIDs
	if addl == nil {
		addl = []string{}
	}
	granted := c.GrantedClientIDs
	if granted == nil {
		granted = []string{}
	}
	return AuthConfigResponse{
		ID:                  c.ID,
		EmailDomain:         c.EmailDomain,
		ConfigType:          string(c.ConfigType),
		PrimaryClientID:     c.PrimaryClientID,
		AdditionalClientIDs: addl,
		GrantedClientIDs:    granted,
		AuthProvider:        string(c.AuthProvider),
		OIDCIssuerURL:       c.OIDCIssuerURL,
		OIDCClientID:        c.OIDCClientID,
		OIDCMultiTenant:     c.OIDCMultiTenant,
		OIDCIssuerPattern:   c.OIDCIssuerPattern,
		OIDCClientSecretRef: c.OIDCClientSecretRef,
		CreatedAt:           jsontime.New(c.CreatedAt),
		UpdatedAt:           jsontime.New(c.UpdatedAt),
	}
}

// AuthConfigListResponse is the wire shape for GET /api/auth-configs.
type AuthConfigListResponse struct {
	Items []AuthConfigResponse `json:"items"`
}

// ── IdpRoleMapping ────────────────────────────────────────────────────────

// CreateIdpRoleMappingRequest is the wire body for POST /api/idp-role-mappings.
type CreateIdpRoleMappingRequest struct {
	IdpType          string `json:"idpType"`
	IdpRoleName      string `json:"idpRoleName"`
	PlatformRoleName string `json:"platformRoleName"`
}

func (r CreateIdpRoleMappingRequest) toCommand() operations.CreateIdpRoleMappingCommand {
	return operations.CreateIdpRoleMappingCommand{
		IdpType:          r.IdpType,
		IdpRoleName:      r.IdpRoleName,
		PlatformRoleName: r.PlatformRoleName,
	}
}

// IdpRoleMappingResponse mirrors auth.IdpRoleMapping.
type IdpRoleMappingResponse struct {
	ID               string          `json:"id"`
	IdpType          string          `json:"idpType"`
	IdpRoleName      string          `json:"idpRoleName"`
	PlatformRoleName string          `json:"platformRoleName"`
	CreatedAt        httpcompat.Time `json:"createdAt"`
	UpdatedAt        httpcompat.Time `json:"updatedAt"`
}

func idpRoleMappingFromEntity(m *auth.IdpRoleMapping) IdpRoleMappingResponse {
	return IdpRoleMappingResponse{
		ID:               m.ID,
		IdpType:          m.IdpType,
		IdpRoleName:      m.IdpRoleName,
		PlatformRoleName: m.PlatformRoleName,
		CreatedAt:        jsontime.New(m.CreatedAt),
		UpdatedAt:        jsontime.New(m.UpdatedAt),
	}
}

// IdpRoleMappingListResponse is the wire shape for GET /api/idp-role-mappings.
type IdpRoleMappingListResponse struct {
	Items []IdpRoleMappingResponse `json:"items"`
}

func effectiveIDTokenAlg(alg string) string {
	if alg == "" {
		return auth.IDTokenAlgRS256
	}
	return alg
}
