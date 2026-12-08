// Package auth houses:
//
//   - OAuthClient (entries for SDK consumers issued tokens via OAuth)
//   - AnchorDomain (email domains that grant anchor scope on signup)
//   - ClientAuthConfig (per-tenant auth configuration with optional IDP)
//   - IdpRoleMapping (external IDP role name → platform role name)
//
// Plus runtime adapters for:
//
//   - The OAuth/OIDC provider role (hand-rolled in auth/oauthapi)
//   - The OIDC client role / bridge to external IDPs (coreos/go-oidc)
//
// Token issuance, validation, refresh, and the OIDC login flow are handled
// by auth/oauthapi + auth/authservice (see docs/architecture.md §Auth).
// This subdomain owns the admin-side CRUD of the OAuth/IDP configuration
// plus the storage adapters that oauthapi/authservice call into.
package auth

import (
	"strings"
	"time"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/credentialpublish"
	"github.com/flowcatalyst/flowcatalyst-go/internal/tsid"
)

// ── OAuthClient ───────────────────────────────────────────────────────────

// OAuthClientType is PUBLIC (no secret — SPA/mobile) or CONFIDENTIAL (server-side).
type OAuthClientType string

const (
	OAuthClientPublic       OAuthClientType = "PUBLIC"
	OAuthClientConfidential OAuthClientType = "CONFIDENTIAL"
)

// ParseOAuthClientType parses a stored/wire client-type value. Returns
// ok=false for anything other than PUBLIC or CONFIDENTIAL — callers MUST
// reject on ok=false rather than coerce an unrecognised value to PUBLIC
// (X-06: a loud read error, never a silent default — and PUBLIC is the
// LESS trusted type, so a coerced default here would be a security
// regression, not just a display bug). Follows the (T, bool) shape of
// common.ParseOutboxItemType.
func ParseOAuthClientType(s string) (OAuthClientType, bool) {
	switch OAuthClientType(s) {
	case OAuthClientPublic, OAuthClientConfidential:
		return OAuthClientType(s), true
	default:
		return "", false
	}
}

// OAuthClient is a registered client of the OAuth provider.
// Maps to oauth_clients.
type OAuthClient struct {
	ID         string          `json:"id"`
	ClientID   string          `json:"clientId"`
	ClientName string          `json:"clientName"`
	ClientType OAuthClientType `json:"clientType"`
	// SecretRef stores the client_secret for CONFIDENTIAL clients as a
	// reversibly-encrypted blob (AES-GCM via the encryption package)
	// in oauth_clients.client_secret_ref. Verification
	// decrypts and compares; nil for PUBLIC. Set via rotate-secret.
	SecretRef *string `json:"-"`
	// PreviousSecretRef is the immediately-prior secret, kept acceptable until
	// PreviousSecretExpiresAt so a rotation doesn't cut off every service still
	// holding the old value. Exactly one is honoured at a time. Read it through
	// UsablePreviousSecretRef, which enforces the expiry.
	PreviousSecretRef       *string    `json:"-"`
	PreviousSecretExpiresAt *time.Time `json:"-"`
	// PreviousSecretLastUsedAt is when the superseded secret was last accepted.
	// NULL means nobody has used it since the rotation — which, together with
	// the expiry, is what makes "is it safe to revoke?" answerable before the
	// window closes rather than after the 401s start.
	PreviousSecretLastUsedAt *time.Time `json:"-"`
	RedirectURIs             []string   `json:"redirectUris"`
	// PostLogoutRedirectURIs is the OIDC RP-Initiated Logout whitelist
	// (oauth_client_post_logout_redirect_uris). /auth/oidc/session/end
	// validates a supplied post_logout_redirect_uri against this list.
	PostLogoutRedirectURIs []string `json:"postLogoutRedirectUris"`
	GrantTypes             []string `json:"grantTypes"` // "authorization_code", "client_credentials", "refresh_token"
	Scopes                 []string `json:"scopes"`
	// AllowedOrigins is the CORS origin allowlist
	// (oauth_client_allowed_origins).
	AllowedOrigins []string `json:"allowedOrigins"`
	// ApplicationIDs scopes the client to specific applications
	// (oauth_client_application_ids).
	ApplicationIDs []string `json:"applicationIds"`
	// PKCERequired gates whether /oauth/authorize demands a code_challenge.
	// Maps to oauth_clients.pkce_required (DEFAULT TRUE).
	PKCERequired bool    `json:"pkceRequired"`
	Active       bool    `json:"active"`
	PrincipalID  *string `json:"principalId,omitempty"` // owning principal (for token-issued-on-behalf claims)
	// PortalClientID, when set, marks this OAuth client as a PORTAL entry
	// point owned by that tenant client: it is admitted to /portal/authorize
	// and refused at /oauth/authorize. NULL = ordinary first-party client.
	PortalClientID *string `json:"portalClientId,omitempty"`
	// PortalAppID links a portal client to the portal app (portal_apps) it
	// fronts: logins through it require an app grant and the id_token
	// carries the app's code. Requires PortalClientID = the app's client.
	// NULL on a portal client = legacy client-wide portal (no grant check).
	PortalAppID *string `json:"portalAppId,omitempty"`
	// APIAccess restores authority-bearing access tokens for this client's
	// interactive logins: authorization_code/refresh mint token_use=api
	// tokens (roles/scope/applications narrowed to the client's
	// ApplicationIDs) instead of identity-only tokens. Trusted first-party
	// clients only; mutually exclusive with PortalClientID.
	APIAccess bool `json:"apiAccess"`
	// MetadataDocument marks a client resolved from a Client ID Metadata
	// Document (docs/mcp-auth-spec.md section 4): ClientID is its URL, it is
	// public, its redirect URIs are compared exactly (a loopback one on any
	// port), and it is never stored. Never set on a stored client.
	MetadataDocument bool `json:"-"`
	// IDTokenSignedResponseAlg is the algorithm that signs this client's ID tokens
	// (oauth_clients.id_token_signed_response_alg). "" means RS256.
	IDTokenSignedResponseAlg string `json:"idTokenSignedResponseAlg,omitempty"`
	// AccessTokenSignedResponseAlg is the algorithm that signs access tokens
	// minted for this client (oauth_clients.access_token_signed_response_alg).
	// "" means the platform default (FC_JWT_ACCESS_TOKEN_ALG).
	AccessTokenSignedResponseAlg string    `json:"accessTokenSignedResponseAlg,omitempty"`
	CreatedAt                    time.Time `json:"createdAt"`
	UpdatedAt                    time.Time `json:"updatedAt"`
	// Publish is the credential publishing the operation that changed this
	// client wants queued; Persist hands it to credentialpublish.QueueInTx in the
	// same transaction. Only the operations set it, so a loaded client saved
	// again queues nothing.
	Publish credentialpublish.Pending `json:"-"`
}

// IDStr satisfies usecase.HasID.
func (c OAuthClient) IDStr() string { return c.ID }

// NewOAuthClient constructs an OAuthClient with sensible defaults.
func NewOAuthClient(clientID, name string, t OAuthClientType) *OAuthClient {
	now := time.Now().UTC()
	return &OAuthClient{
		ID:                     tsid.Generate(tsid.OAuthClient),
		ClientID:               clientID,
		ClientName:             name,
		ClientType:             t,
		RedirectURIs:           []string{},
		PostLogoutRedirectURIs: []string{},
		GrantTypes:             []string{},
		Scopes:                 []string{},
		AllowedOrigins:         []string{},
		ApplicationIDs:         []string{},
		PKCERequired:           true,
		Active:                 true,
		CreatedAt:              now,
		UpdatedAt:              now,
	}
}

// ── AnchorDomain ──────────────────────────────────────────────────────────

// AnchorDomain is an email domain that grants ANCHOR scope at signup.
// Maps to tnt_anchor_domains.
type AnchorDomain struct {
	ID        string    `json:"id"`
	Domain    string    `json:"domain"`
	CreatedAt time.Time `json:"createdAt"`
	UpdatedAt time.Time `json:"updatedAt"`
}

// IDStr satisfies usecase.HasID.
func (a AnchorDomain) IDStr() string { return a.ID }

// NewAnchorDomain constructs an AnchorDomain, lower-casing the input.
func NewAnchorDomain(domain string) *AnchorDomain {
	now := time.Now().UTC()
	return &AnchorDomain{
		ID:        tsid.Generate(tsid.AnchorDomain),
		Domain:    strings.ToLower(strings.TrimSpace(domain)),
		CreatedAt: now,
		UpdatedAt: now,
	}
}

// MatchesEmail reports whether the given email ends in @<domain>.
func (a *AnchorDomain) MatchesEmail(email string) bool {
	return strings.HasSuffix(strings.ToLower(email), "@"+a.Domain)
}

// ── ClientAuthConfig ──────────────────────────────────────────────────────

// AuthProvider identifies how users in this config authenticate.
type AuthProvider string

const (
	ProviderInternal AuthProvider = "INTERNAL"
	ProviderOIDC     AuthProvider = "OIDC"
)

// ParseAuthProvider parses a stored/wire provider value. Returns ok=false
// for anything other than INTERNAL or OIDC — callers MUST reject on
// ok=false rather than coerce an unrecognised value to INTERNAL (X-06: a
// loud read error, never a silent default). Follows the (T, bool) shape of
// common.ParseOutboxItemType.
func ParseAuthProvider(s string) (AuthProvider, bool) {
	switch AuthProvider(s) {
	case ProviderInternal, ProviderOIDC:
		return AuthProvider(s), true
	default:
		return "", false
	}
}

// AuthConfigType is the scope of an auth config (ANCHOR/PARTNER/CLIENT).
type AuthConfigType string

const (
	ConfigAnchor  AuthConfigType = "ANCHOR"
	ConfigPartner AuthConfigType = "PARTNER"
	ConfigClient  AuthConfigType = "CLIENT"
)

// ParseAuthConfigType parses a stored/wire config-type value. Returns
// ok=false for anything other than ANCHOR, PARTNER, or CLIENT — callers
// MUST reject on ok=false rather than coerce an unrecognised value to
// CLIENT (X-06: a loud read error, never a silent default). Follows the
// (T, bool) shape of common.ParseOutboxItemType.
func ParseAuthConfigType(s string) (AuthConfigType, bool) {
	switch AuthConfigType(s) {
	case ConfigAnchor, ConfigPartner, ConfigClient:
		return AuthConfigType(s), true
	default:
		return "", false
	}
}

// ClientAuthConfig is a per-domain auth configuration: which IDP serves
// users from this email domain, with what scope, granting access to which
// clients. Maps to tnt_client_auth_configs.
type ClientAuthConfig struct {
	ID                  string         `json:"id"`
	EmailDomain         string         `json:"emailDomain"`
	ConfigType          AuthConfigType `json:"configType"`
	PrimaryClientID     *string        `json:"primaryClientId,omitempty"`
	AdditionalClientIDs []string       `json:"additionalClientIds"`
	GrantedClientIDs    []string       `json:"grantedClientIds"`
	AuthProvider        AuthProvider   `json:"authProvider"`
	OIDCIssuerURL       *string        `json:"oidcIssuerUrl,omitempty"`
	OIDCClientID        *string        `json:"oidcClientId,omitempty"`
	OIDCMultiTenant     bool           `json:"oidcMultiTenant"`
	OIDCIssuerPattern   *string        `json:"oidcIssuerPattern,omitempty"`
	OIDCClientSecretRef *string        `json:"oidcClientSecretRef,omitempty"`
	CreatedAt           time.Time      `json:"createdAt"`
	UpdatedAt           time.Time      `json:"updatedAt"`
}

// IDStr satisfies usecase.HasID.
func (c ClientAuthConfig) IDStr() string { return c.ID }

// NewClientAuthConfig constructs an INTERNAL-provider config.
func NewClientAuthConfig(emailDomain string, configType AuthConfigType) *ClientAuthConfig {
	now := time.Now().UTC()
	return &ClientAuthConfig{
		ID:                  tsid.Generate(tsid.ClientAuthConfig),
		EmailDomain:         strings.ToLower(strings.TrimSpace(emailDomain)),
		ConfigType:          configType,
		AdditionalClientIDs: []string{},
		GrantedClientIDs:    []string{},
		AuthProvider:        ProviderInternal,
		CreatedAt:           now,
		UpdatedAt:           now,
	}
}

// ── IdpRoleMapping ────────────────────────────────────────────────────────

// IdpRoleMapping translates an external IDP role name to a platform role
// name. Maps to oauth_idp_role_mappings.
type IdpRoleMapping struct {
	ID               string    `json:"id"`
	IdpType          string    `json:"idpType"`          // e.g. "keycloak", "entra"
	IdpRoleName      string    `json:"idpRoleName"`      // upstream role name
	PlatformRoleName string    `json:"platformRoleName"` // FlowCatalyst role name (app:role)
	CreatedAt        time.Time `json:"createdAt"`
	UpdatedAt        time.Time `json:"updatedAt"`
}

// IDStr satisfies usecase.HasID.
func (m IdpRoleMapping) IDStr() string { return m.ID }

// NewIdpRoleMapping constructs an IdpRoleMapping.
func NewIdpRoleMapping(idpType, idpRoleName, platformRoleName string) *IdpRoleMapping {
	now := time.Now().UTC()
	return &IdpRoleMapping{
		ID:               tsid.Generate(tsid.IdpRoleMapping),
		IdpType:          idpType,
		IdpRoleName:      idpRoleName,
		PlatformRoleName: platformRoleName,
		CreatedAt:        now,
		UpdatedAt:        now,
	}
}

// ── Lifecycle helpers ─────────────────────────────────────────────────────

// Activate flips an OAuthClient to Active=true.
func (c *OAuthClient) Activate() {
	c.Active = true
	c.UpdatedAt = time.Now().UTC()
}

// Deactivate flips an OAuthClient to Active=false.
func (c *OAuthClient) Deactivate() {
	c.Active = false
	c.UpdatedAt = time.Now().UTC()
}

// SetSecretRef records an encrypted secret reference with no overlap window,
// discarding any in-flight previous secret. This is the provisioning path (a
// brand-new client has no prior secret to honour) and the immediate-cutover
// path for a secret believed compromised. Rotation that should stay
// gracefully available uses RotateSecretRef instead.
//
// The plaintext lives only in memory long enough to return it once via the
// rotate API.
func (c *OAuthClient) SetSecretRef(ref string) {
	c.SecretRef = &ref
	c.PreviousSecretRef = nil
	c.PreviousSecretExpiresAt = nil
	c.PreviousSecretLastUsedAt = nil
	c.UpdatedAt = time.Now().UTC()
}

// RotateSecretRef installs ref as the current secret and keeps the outgoing one
// acceptable for graceFor, so a fleet holding the old secret can be rolled
// gradually instead of all at once. A non-positive graceFor — or a client with
// no current secret to demote — degrades to SetSecretRef's hard cutover.
//
// Returns the instant the outgoing secret lapses, or nil when none was kept.
func (c *OAuthClient) RotateSecretRef(ref string, graceFor time.Duration) *time.Time {
	now := time.Now().UTC()
	if graceFor <= 0 || c.SecretRef == nil {
		c.SetSecretRef(ref)
		return nil
	}
	// Demote the outgoing secret rather than appending to a history: exactly
	// one previous secret is honoured at a time, so rotating twice inside a
	// window retires the older one immediately.
	expires := now.Add(graceFor)
	c.PreviousSecretRef = c.SecretRef
	c.PreviousSecretExpiresAt = &expires
	c.PreviousSecretLastUsedAt = nil // a fresh overlap starts unused
	c.SecretRef = &ref
	c.UpdatedAt = now
	return &expires
}

// RevokePreviousSecret ends an in-flight overlap immediately, so the superseded
// secret stops authenticating before its window would have lapsed. No-op when
// no previous secret is held; reports whether one was actually dropped.
func (c *OAuthClient) RevokePreviousSecret() bool {
	if c.PreviousSecretRef == nil {
		return false
	}
	c.PreviousSecretRef = nil
	c.PreviousSecretExpiresAt = nil
	c.PreviousSecretLastUsedAt = nil
	c.UpdatedAt = time.Now().UTC()
	return true
}

// UsablePreviousSecretRef returns the previous secret reference while its
// overlap window is still open, else nil. Verification must go through this
// rather than reading PreviousSecretRef directly — an expired ref is still
// present in the row until the purger clears it.
func (c *OAuthClient) UsablePreviousSecretRef() *string {
	if c.PreviousSecretRef == nil || c.PreviousSecretExpiresAt == nil {
		return nil
	}
	if !time.Now().UTC().Before(*c.PreviousSecretExpiresAt) {
		return nil
	}
	return c.PreviousSecretRef
}

// ID-token signing algorithms an OAuth client may select (OIDC
// id_token_signed_response_alg). Empty means the default, RS256.
const (
	IDTokenAlgRS256   = "RS256"
	IDTokenAlgEdDSA   = "EdDSA"
	IDTokenAlgMLDSA65 = "ML-DSA-65"
)

// ValidIDTokenSigningAlg reports whether alg is a selectable ID-token signing
// algorithm ("" counts: it means RS256).
func ValidIDTokenSigningAlg(alg string) bool {
	switch alg {
	case "", IDTokenAlgRS256, IDTokenAlgEdDSA, IDTokenAlgMLDSA65:
		return true
	}
	return false
}

// Access-token signing algorithms an OAuth client may select
// (access_token_signed_response_alg). Empty means the platform default.
// EdDSA is deliberately not selectable per client.
const (
	AccessTokenAlgRS256   = "RS256"
	AccessTokenAlgMLDSA65 = "ML-DSA-65"
)

// ValidAccessTokenSigningAlg reports whether alg is a selectable per-client
// access-token signing algorithm ("" counts: it means the platform default).
func ValidAccessTokenSigningAlg(alg string) bool {
	switch alg {
	case "", AccessTokenAlgRS256, AccessTokenAlgMLDSA65:
		return true
	}
	return false
}

// SigningAlgs are the optional signing algorithms this deployment has turned
// on (FC_JWT_MLDSA_ENABLED). The zero value is every optional algorithm off.
type SigningAlgs struct {
	// MLDSA65 is true when ML-DSA-65 keys exist, are published and may be
	// selected by an OAuth client.
	MLDSA65 bool
}

// Allows reports whether an OAuth client may select alg: every algorithm but
// ML-DSA-65 always, ML-DSA-65 only when it is enabled. It does not check that
// alg is a known algorithm (ValidIDTokenSigningAlg and
// ValidAccessTokenSigningAlg do).
func (a SigningAlgs) Allows(alg string) bool {
	return alg != IDTokenAlgMLDSA65 || a.MLDSA65
}
