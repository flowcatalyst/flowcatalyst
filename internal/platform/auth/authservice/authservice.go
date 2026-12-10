// Package authservice owns JWT token
// generation and validation for the OAuth/OIDC surface (the former
// fosite-backed JWT strategy was removed — see ADR-0001).
//
// It supports RS256 (RSA) for production and HS256 (HMAC) for
// development, plus JWT key rotation: it signs with the current key and
// validates against the current key and any previous keys. The JWKS
// endpoint exposes all active public keys so clients can verify tokens
// signed by either key during rotation.
//
// The claim shapes (AccessTokenClaims, IDTokenClaims) are a wire
// contract — what introspection echoes and what consumers decode —
// and must not drift.
package authservice

import (
	"crypto/rsa"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"github.com/flowcatalyst/flowcatalyst-go/internal/ids"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/auth/compactjws"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/auth/jwtkeys"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/principal"
	"github.com/flowcatalyst/flowcatalyst-go/internal/tsid"
)

// Token-use markers carried on the "token_use" claim of a minted access
// token. They partition access tokens into two disjoint classes:
//
//   - TokenUseAPI  — carries the principal's authority (roles/scope/
//     permissions/applications/clients) and MAY be presented as a platform
//     API bearer. Minted only for client_credentials (service accounts +
//     self-service developer users) and the first-party dashboard
//     client-switch / refresh paths.
//   - TokenUseIdentity — minted for an interactive login (authorization_code
//     and its refresh). Carries NO authority; the platform API middleware
//     rejects it. It exists only to satisfy the OAuth2 required access_token
//     response field and the OIDC UserInfo endpoint. Relying-party apps
//     authenticate the user from the id_token and run their own session.
//
// The string values are a wire contract; sessiontoken.TokenUseIdentity must
// stay in sync (the middleware reads it there).
const (
	TokenUseAPI      = "api"
	TokenUseIdentity = "identity"
)

// Sentinel errors for token validation failures. Callers translate
// these to HTTP status codes
// (TokenExpired/InvalidToken → 401).
var (
	// ErrTokenExpired indicates the JWT's exp has passed.
	ErrTokenExpired = errors.New("token expired")
	// ErrInvalidToken indicates a signature/issuer/audience failure.
	ErrInvalidToken = errors.New("invalid token")
)

// AccessTokenClaims is the JWT payload for access tokens. The embedded
// RegisteredClaims supplies iss/sub/exp/iat/nbf/jti; the custom Aud
// field shadows RegisteredClaims.Audience (same "aud" json tag at a
// shallower depth) so audiences serialize as a bare string (the wire
// contract) rather than golang-jwt's default array form.
type AccessTokenClaims struct {
	jwt.RegisteredClaims

	// Aud is the single-valued audience (bare string on the wire).
	Aud string `json:"aud"`

	// PrincipalType is "USER" or "SERVICE" (serialized as "type").
	PrincipalType string `json:"type"`

	// Tier is the tenancy tier: "ANCHOR" | "PARTNER" | "CLIENT". (Formerly
	// carried on the "scope" claim; renamed so "scope" can hold real OAuth
	// scopes — see the Scope field below. This diverges from the historical
	// wire contract by design.)
	Tier string `json:"tier"`

	// Scope is the granted OAuth scope: a space-delimited list of permission
	// codes (the principal's ceiling, optionally narrowed to the requested
	// scope at mint time). Omitted when the token carries no scope claim, in
	// which case permissions are derived downstream from Roles.
	Scope string `json:"scope,omitempty"`

	// Email is the user email; omitted for SERVICE principals.
	Email *string `json:"email,omitempty"`

	// Name is the principal display name (always present).
	Name string `json:"name"`

	// Clients is the client access list: ["*"] for anchor, "id:identifier"
	// pairs otherwise. Always emitted (possibly empty array).
	Clients []string `json:"clients"`

	// Roles is the assigned role names. Always emitted.
	Roles []string `json:"roles"`

	// Applications is the principal's accessible application ids (the
	// iam_principal_application_access bindings). Always emitted (possibly
	// empty); ignored when AllApplications is true.
	Applications []string `json:"applications"`

	// AllApplications grants access to every application (present and future) —
	// the application-axis analogue of the anchor tier. When true the
	// Applications list is not a restriction.
	AllApplications bool `json:"all_applications"`

	// AZP is the OAuth client the token was minted for ("authorized party").
	// Present on tokens issued through an OAuth client; absent for session
	// tokens and the client_credentials grant, where the client IS the
	// principal. /oauth/userinfo reads it to confine its answer to the same
	// application scope the client's id_token was confined to.
	AZP *string `json:"azp,omitempty"`

	// TokenUse is the access-token class marker (TokenUseAPI / TokenUseIdentity).
	// Omitted on legacy tokens minted before the marker existed; the middleware
	// treats an absent marker permissively and rejects only an explicit
	// "identity". See the TokenUse* constants.
	TokenUse string `json:"token_use,omitempty"`

	// Synthetic marks a non-human test / smoke-test principal. Omitted when
	// false so normal user and service tokens stay wire-identical.
	Synthetic bool `json:"synthetic,omitempty"`
}

// IDTokenClaims is the JWT payload for OIDC ID tokens. It
// omits nbf/jti (the embedded RegisteredClaims fields stay unset and are
// dropped by omitempty) and carries the OIDC standard claims plus the
// FlowCatalyst custom claims.
type IDTokenClaims struct {
	jwt.RegisteredClaims

	// Aud is the relying-party client_id (bare string).
	Aud string `json:"aud"`

	AuthTime      *int64   `json:"auth_time,omitempty"`
	Nonce         *string  `json:"nonce,omitempty"`
	Name          *string  `json:"name,omitempty"`
	Email         *string  `json:"email,omitempty"`
	EmailVerified *bool    `json:"email_verified,omitempty"`
	UpdatedAt     *int64   `json:"updated_at,omitempty"`
	ACR           *string  `json:"acr,omitempty"`
	AMR           []string `json:"amr,omitempty"`
	AZP           *string  `json:"azp,omitempty"`

	// PrincipalType is "USER" or "SERVICE" (serialized as "type").
	PrincipalType string `json:"type"`
	// Tier is the tenancy tier (ANCHOR|PARTNER|CLIENT). Renamed from the
	// former "scope" claim — see AccessTokenClaims.Tier.
	Tier string `json:"tier"`
	// ClientID is the home client id; omitted when absent.
	ClientID *string `json:"client_id,omitempty"`
	// Roles, Applications, Clients always emitted (possibly empty).
	Roles        []string `json:"roles"`
	Applications []string `json:"applications"`
	// AllApplications — see AccessTokenClaims.AllApplications.
	AllApplications bool     `json:"all_applications"`
	Clients         []string `json:"clients"`
	// Synthetic marks a non-human test / smoke-test principal. Omitted when
	// false so normal user ID tokens stay wire-identical.
	Synthetic bool `json:"synthetic,omitempty"`

	// Portal-plane logins through an app-linked portal OAuth client report
	// which portal the user signed in to (omitted otherwise).
	PortalAppCode  *string `json:"portal_app_code,omitempty"`
	PortalAppID    *string `json:"portal_app_id,omitempty"`
	PortalClientID *string `json:"portal_client_id,omitempty"`
}

// PortalIDClaims are the portal-plane additions to an ID token.
type PortalIDClaims struct {
	// ClientID is the tenant client whose portal identity signed in.
	ClientID string
	// AppID/AppCode name the portal app (empty for a legacy client-wide
	// portal OAuth client).
	AppID   string
	AppCode string
}

// Config bundles the construction-time settings. TTLs are in seconds.
type Config struct {
	// RSAPrivateKeyPEM / RSAPublicKeyPEM enable RS256 when both are set.
	RSAPrivateKeyPEM string
	// RSAPublicKeyPEM is the current verification key (PEM).
	RSAPublicKeyPEM string
	// RSAPublicKeyPreviousPEM enables validation-only rotation when set.
	RSAPublicKeyPreviousPEM string

	// MLDSAPrivateKeyPEM, when set, adds an ML-DSA-65 key (PKCS#8 seed PEM)
	// that OAuth clients may choose for their ID tokens (see mldsa.go). It
	// needs RS256: an HS256 service has no JWKS to publish it in.
	MLDSAPrivateKeyPEM string
	// MLDSAPublicKeyPreviousPEM publishes a retired ML-DSA-65 public key
	// (PKIX PEM) in the JWKS during a rotation.
	MLDSAPublicKeyPreviousPEM string

	// AccessTokenAlg is the platform default for access tokens: RS256 (the
	// default), EdDSA or ML-DSA-65 (see CheckAccessTokenAlg). Every platform
	// verifier accepts all three, so switching is safe for the platform itself;
	// external verifiers (the SDKs) must support the algorithm first. An OAuth
	// client's own access_token_signed_response_alg overrides it. A configured
	// algorithm with no signing key fails closed (ErrSigningAlgUnavailable): it
	// is never replaced by RS256. Not used by a secret-only (HS256) service.
	AccessTokenAlg string

	// SecretKey is the HS256 fallback secret (used when RSA keys absent).
	SecretKey string

	// Issuer is the JWT `iss` claim.
	Issuer string
	// Audience is the access-token `aud` claim and the value validated on
	// access-token verification.
	Audience string

	// AccessTokenExpirySecs is the access-token lifetime (default 3600).
	AccessTokenExpirySecs int64
	// SessionTokenExpirySecs is the session-cookie lifetime (default 86400).
	SessionTokenExpirySecs int64
	// RefreshTokenExpirySecs is the refresh-token lifetime (default 7d — the
	// absolute family cap enforced by grantstore, see RefreshTokenTTL).
	RefreshTokenExpirySecs int64
	// IDTokenExpirySecs is the OIDC ID token lifetime (default 300). Kept
	// short and independent of AccessTokenExpirySecs: the ID token is only
	// ever used once, at login, to prove authentication to the relying
	// party — never as a bearer credential for later API calls (that's the
	// access token's job) — so there's no reason to keep it valid for an
	// hour.
	IDTokenExpirySecs int64
}

// DefaultConfig returns the canonical defaults.
func DefaultConfig() Config {
	return Config{
		Issuer:                 "flowcatalyst",
		Audience:               "flowcatalyst",
		AccessTokenExpirySecs:  3600,
		SessionTokenExpirySecs: 86400,
		RefreshTokenExpirySecs: 86400 * 7,
		IDTokenExpirySecs:      300,
	}
}

// applyDefaults fills every zero field from DefaultConfig, so the two can
// never disagree (they once did: 30-day vs 7-day refresh tokens).
func (c *Config) applyDefaults() {
	d := DefaultConfig()
	if c.Issuer == "" {
		c.Issuer = d.Issuer
	}
	if c.Audience == "" {
		c.Audience = d.Audience
	}
	if c.AccessTokenExpirySecs == 0 {
		c.AccessTokenExpirySecs = d.AccessTokenExpirySecs
	}
	if c.SessionTokenExpirySecs == 0 {
		c.SessionTokenExpirySecs = d.SessionTokenExpirySecs
	}
	if c.RefreshTokenExpirySecs == 0 {
		c.RefreshTokenExpirySecs = d.RefreshTokenExpirySecs
	}
	if c.IDTokenExpirySecs == 0 {
		c.IDTokenExpirySecs = d.IDTokenExpirySecs
	}
}

// AuthService manages token generation + validation. Construct via New,
// NewWithRSA, NewWithSecret or NewWithKeys.
type AuthService struct {
	config Config

	// keys is where every signing and verification key comes from: a
	// jwtkeys.Static built from configuration, or the rotating keyring.
	keys jwtkeys.Set
	// defaultAlg signs access tokens, field tokens, client assertions and
	// (unless the client chose otherwise) ID tokens: RS256, or HS256 on a
	// secret-only development service.
	defaultAlg string
	// bearerAlgs are the algorithms ValidateToken accepts.
	bearerAlgs []string
}

// NewWithRSA builds an RS256 service from PEM key material.
func NewWithRSA(config Config, privateKeyPEM, publicKeyPEM string) (*AuthService, error) {
	config.applyDefaults()
	priv, err := jwtkeys.ParsePrivate(jwtkeys.RS256, "", []byte(privateKeyPEM))
	if err != nil {
		return nil, fmt.Errorf("invalid RSA private key: %w", err)
	}
	pub, err := jwtkeys.ParsePublic(jwtkeys.RS256, "", []byte(publicKeyPEM))
	if err != nil {
		return nil, fmt.Errorf("invalid RSA public key: %w", err)
	}
	if !jwtkeys.SamePublic(priv.Public, pub.Public) {
		return nil, errors.New("RSA public key does not belong to the RSA private key")
	}
	priv.KID = jwtkeys.LegacyRSAKeyID(priv.Public.(*rsa.PublicKey))
	return NewWithKeys(config, jwtkeys.NewStatic([]jwtkeys.Key{priv}, nil), jwtkeys.RS256), nil
}

// NewWithSecret builds an HS256 service from the config's SecretKey
// (development only: nothing is published, so no relying party can verify).
func NewWithSecret(config Config) *AuthService {
	config.applyDefaults()
	secret := []byte(config.SecretKey)
	return NewWithKeys(config, jwtkeys.NewStatic([]jwtkeys.Key{{Alg: jwtkeys.HS256, Private: secret, Public: secret}}, nil), jwtkeys.HS256)
}

// NewWithKeys builds a service over a key Set. defaultAlg is RS256 for every
// real deployment (HS256 only for the secret-only development service).
func NewWithKeys(config Config, keys jwtkeys.Set, defaultAlg string) *AuthService {
	config.applyDefaults()
	bearer := []string{defaultAlg}
	if defaultAlg == jwtkeys.RS256 {
		// Access tokens may move to EdDSA (Config.AccessTokenAlg) or, per OAuth
		// client, to ML-DSA-65 (access_token_signed_response_alg); a platform
		// bearer of any verifies, each only against a key the keyring publishes.
		// HS256 never does: it is the session cookie's, and those are not bearers.
		bearer = []string{jwtkeys.RS256, jwtkeys.EdDSA, jwtkeys.MLDSA65}
	}
	return &AuthService{config: config, keys: keys, defaultAlg: defaultAlg, bearerAlgs: bearer}
}

// New builds a service using RSA when an RSA private key is present
// (deriving the public key if not supplied), falling back to HS256
// otherwise. Loads the previous RSA key for rotation when configured.
func New(config Config) (*AuthService, error) {
	// RSA configured: it MUST succeed, or we fail closed. Silently downgrading
	// to HS256 on a bad key — and, when no SecretKey is set, to an EMPTY-secret
	// HS256 — would turn a key misconfiguration into trivially forgeable
	// tokens. Refuse to start instead.
	if config.RSAPrivateKeyPEM != "" {
		set, err := StaticKeys(config)
		if err != nil {
			return nil, err
		}
		return NewWithKeys(config, set, jwtkeys.RS256), nil
	}
	if config.MLDSAPrivateKeyPEM != "" {
		return nil, errors.New("an ML-DSA key needs an RSA signing key beside it (HS256 publishes no JWKS)")
	}
	// No RSA configured → HS256 (development only). Refuse an empty secret,
	// which would make every token forgeable by anyone.
	if config.SecretKey == "" {
		return nil, errors.New("no signing key configured: set an RSA private key (production) or a non-empty HS256 SecretKey (development)")
	}
	return NewWithSecret(config), nil
}

// StaticKeys builds the configuration-driven key Set: the RSA signing key
// (kid = jwtkeys.LegacyRSAKeyID), the optional ML-DSA-65 key, and the previous
// public keys of each, which verify and are published but never sign. A
// previous key equal to a current one is dropped with a warning: one key is
// published once, under one kid.
func StaticKeys(config Config) (*jwtkeys.Static, error) {
	rsaKey, err := jwtkeys.ParsePrivate(jwtkeys.RS256, "", []byte(config.RSAPrivateKeyPEM))
	if err != nil {
		return nil, fmt.Errorf("initialise RS256 signer: invalid RSA private key: %w", err)
	}
	if config.RSAPublicKeyPEM != "" {
		pub, err := jwtkeys.ParsePublic(jwtkeys.RS256, "", []byte(config.RSAPublicKeyPEM))
		if err != nil {
			return nil, fmt.Errorf("initialise RS256 signer: invalid RSA public key: %w", err)
		}
		if !jwtkeys.SamePublic(rsaKey.Public, pub.Public) {
			return nil, errors.New("initialise RS256 signer: RSA public key does not belong to the RSA private key")
		}
	}
	rsaKey.KID = jwtkeys.LegacyRSAKeyID(rsaKey.Public.(*rsa.PublicKey))
	signing := []jwtkeys.Key{rsaKey}
	var previous []jwtkeys.Key
	if config.RSAPublicKeyPreviousPEM != "" {
		prev, err := jwtkeys.ParsePublic(jwtkeys.RS256, "", []byte(config.RSAPublicKeyPreviousPEM))
		if err != nil {
			return nil, fmt.Errorf("load previous RSA key: %w", err)
		}
		prev.KID = jwtkeys.LegacyRSAKeyID(prev.Public.(*rsa.PublicKey))
		if jwtkeys.SamePublic(prev.Public, rsaKey.Public) {
			slog.Warn("previous RSA public key is the current signing key; not publishing it twice (FLOWCATALYST_JWT_PREVIOUS_PUBLIC_KEY should hold the RETIRED key, or be unset)", "kid", rsaKey.KID)
		} else {
			previous = append(previous, prev)
		}
	}
	if config.MLDSAPrivateKeyPEM != "" {
		ml, err := jwtkeys.ParsePrivate(jwtkeys.MLDSA65, "", []byte(config.MLDSAPrivateKeyPEM))
		if err != nil {
			return nil, fmt.Errorf("load ML-DSA key: %w", err)
		}
		if ml.KID, err = jwtkeys.Thumbprint(ml.Public); err != nil {
			return nil, err
		}
		signing = append(signing, ml)
		if config.MLDSAPublicKeyPreviousPEM != "" {
			prev, err := jwtkeys.ParsePublic(jwtkeys.MLDSA65, "", []byte(config.MLDSAPublicKeyPreviousPEM))
			if err != nil {
				return nil, fmt.Errorf("load previous ML-DSA key: %w", err)
			}
			if prev.KID, err = jwtkeys.Thumbprint(prev.Public); err != nil {
				return nil, err
			}
			if jwtkeys.SamePublic(prev.Public, ml.Public) {
				slog.Warn("previous ML-DSA public key is the current signing key; not publishing it twice")
			} else {
				previous = append(previous, prev)
			}
		}
	}
	return jwtkeys.NewStatic(signing, previous), nil
}

// Keys is the service's key Set (shared with the session-cookie layer).
func (s *AuthService) Keys() jwtkeys.Set { return s.keys }

// KeyID returns the kid access tokens are signed with ("" when none).
func (s *AuthService) KeyID() string {
	k, _ := s.keys.Signing(s.accessAlg())
	return k.KID
}

// Algorithm returns the default signing algorithm: "RS256" or "HS256".
func (s *AuthService) Algorithm() string { return s.defaultAlg }

// CheckAccessTokenAlg reports whether alg is a value the platform default for
// access tokens (FC_JWT_ACCESS_TOKEN_ALG) may take: unset, RS256, EdDSA or
// ML-DSA-65. HS256 is the session cookie's and never signs an access token.
func CheckAccessTokenAlg(alg string) error {
	switch alg {
	case "", jwtkeys.RS256, jwtkeys.EdDSA, jwtkeys.MLDSA65:
		return nil
	}
	return fmt.Errorf("access-token algorithm %q: want %s, %s or %s", alg, jwtkeys.RS256, jwtkeys.EdDSA, jwtkeys.MLDSA65)
}

// accessAlg is the platform default for access tokens: Config.AccessTokenAlg
// (EdDSA or ML-DSA-65) on an RS256 service, else the service's own default.
// Whether a key exists for it is accessAlgFor's concern, so a configured
// algorithm is never quietly replaced by another.
func (s *AuthService) accessAlg() string {
	if a := s.config.AccessTokenAlg; s.defaultAlg == jwtkeys.RS256 && (a == jwtkeys.EdDSA || a == jwtkeys.MLDSA65) {
		return a
	}
	return s.defaultAlg
}

// CanSignAccessTokens reports whether this service holds a signing key for the
// platform default access-token algorithm.
func (s *AuthService) CanSignAccessTokens() bool {
	_, ok := s.keys.Signing(s.accessAlg())
	return ok
}

// BearerAlgs lists the algorithms the platform accepts on an API bearer. A
// token in one still needs a published key of that algorithm to verify.
func (s *AuthService) BearerAlgs() []string { return slices.Clone(s.bearerAlgs) }

// accessAlgFor is the algorithm an access token is signed with. clientAlg is
// the OAuth client's access_token_signed_response_alg: "" (also: no client in
// hand) follows the platform default (accessAlg); a set value must be one of
// the explicitly allowed per-client algorithms (RS256 or ML-DSA-65) on an
// RS256 service. Either way it fails closed with ErrSigningAlgUnavailable when
// the algorithm is disallowed or this service holds no active signing key for
// it, never falling back to another one or signing an access token with the
// session-cookie HS256 key.
func (s *AuthService) accessAlgFor(clientAlg string) (string, error) {
	if clientAlg == "" {
		a := s.accessAlg()
		if _, ok := s.keys.Signing(a); !ok {
			return "", fmt.Errorf("%w: %q", ErrSigningAlgUnavailable, a)
		}
		return a, nil
	}
	if s.defaultAlg == jwtkeys.RS256 {
		switch clientAlg {
		case jwtkeys.RS256, jwtkeys.MLDSA65:
			if _, ok := s.keys.Signing(clientAlg); ok {
				return clientAlg, nil
			}
		}
	}
	return "", fmt.Errorf("%w: %q", ErrSigningAlgUnavailable, clientAlg)
}

// AccessTokenSigningAlgs lists the algorithms access tokens can be signed
// with, the platform default (Config.AccessTokenAlg) first: RS256, ML-DSA-65
// when the keyring holds an active key for it, and EdDSA only when it is the
// platform default. What discovery advertises as access_token_signing_alg_values_supported.
func (s *AuthService) AccessTokenSigningAlgs() []string {
	algs := []string{s.accessAlg()}
	if s.defaultAlg == jwtkeys.RS256 {
		if !slices.Contains(algs, jwtkeys.RS256) {
			algs = append(algs, jwtkeys.RS256)
		}
		if _, ok := s.keys.Signing(jwtkeys.MLDSA65); ok && !slices.Contains(algs, jwtkeys.MLDSA65) {
			algs = append(algs, jwtkeys.MLDSA65)
		}
	}
	return algs
}

// AccessTokenTTLSecs is the configured access-token lifetime. Token responses
// derive their `expires_in` from this rather than repeating a literal, so the
// advertised lifetime can never disagree with the `exp` actually minted.
func (s *AuthService) AccessTokenTTLSecs() int64 { return s.config.AccessTokenExpirySecs }

// AllJWKSKeys returns every published public key as a JWK: RSA, then Ed25519,
// then ML-DSA; current and retired. Empty for HS256.
func (s *AuthService) AllJWKSKeys() []jwtkeys.JWK {
	var out []jwtkeys.JWK
	for _, k := range s.keys.Published() {
		if j, err := jwtkeys.PublicJWK(k); err == nil {
			out = append(out, j)
		}
	}
	return out
}

// GenerateAccessToken mints a short-lived, authority-bearing access token for
// API calls (TokenUseAPI).
func (s *AuthService) GenerateAccessToken(p *principal.Principal) (string, error) {
	return s.generateTokenWithExpiry(p, s.config.AccessTokenExpirySecs, nil, true, "", "")
}

// GenerateAccessTokenWithScope mints a short-lived, authority-bearing access
// token (TokenUseAPI) whose "scope" claim carries the supplied granted
// permissions (space-delimited). Callers compute the granted set as the
// principal's permission ceiling intersected with any requested scope; passing
// nil/empty is equivalent to GenerateAccessToken (no scope claim). Used by the
// client_credentials grant.
func (s *AuthService) GenerateAccessTokenWithScope(p *principal.Principal, scope []string) (string, error) {
	return s.generateTokenWithExpiry(p, s.config.AccessTokenExpirySecs, scope, true, "", "")
}

// GenerateAccessTokenWithScopeAlg is GenerateAccessTokenWithScope for a token
// minted for an OAuth client, signed with the client's
// access_token_signed_response_alg ("" = the platform default). No azp: the
// client_credentials grant has never carried one.
func (s *AuthService) GenerateAccessTokenWithScopeAlg(p *principal.Principal, scope []string, alg string) (string, error) {
	return s.generateTokenWithExpiry(p, s.config.AccessTokenExpirySecs, scope, true, "", alg)
}

// GenerateAccessTokenWithScopeFor is GenerateAccessTokenWithScope for a token
// minted through an OAuth client, stamping azp so /oauth/userinfo can confine
// its answer to that client's applications. alg is the client's
// access_token_signed_response_alg ("" = the platform default).
func (s *AuthService) GenerateAccessTokenWithScopeFor(p *principal.Principal, scope []string, clientID, alg string) (string, error) {
	return s.generateTokenWithExpiry(p, s.config.AccessTokenExpirySecs, scope, true, clientID, alg)
}

// GenerateResourceAccessToken mints an authority-bearing access token
// (TokenUseAPI) bound to one protected resource (RFC 8707,
// docs/mcp-auth-spec.md section 3.3): aud is the resource's canonical URI and
// not the platform audience, so the platform's own API and every ordinary
// bearer check refuse it; it is good only at that resource. The caller has
// narrowed p to the resource's application and computed scope. azp is the
// OAuth client for an interactive grant, "" for client_credentials.
func (s *AuthService) GenerateResourceAccessToken(p *principal.Principal, scope []string, azp, resource string) (string, error) {
	return s.GenerateResourceAccessTokenAlg(p, scope, azp, resource, "")
}

// GenerateResourceAccessTokenAlg is GenerateResourceAccessToken signed with alg
// (the client's access_token_signed_response_alg; "" = the platform default).
func (s *AuthService) GenerateResourceAccessTokenAlg(p *principal.Principal, scope []string, azp, resource, alg string) (string, error) {
	if resource == "" || resource == s.config.Audience {
		return "", errors.New("a resource token needs a resource other than the platform")
	}
	return s.mintAccessTokenFor(subjectOf(p), s.config.AccessTokenExpirySecs, scope, true, azp, resource, alg)
}

// GenerateIdentityAccessToken mints the access token an interactive login
// (authorization_code / its refresh) must return per OAuth2 §5.1, marked
// TokenUseIdentity and stripped of ALL authority — no scope, roles,
// permissions, applications, or client-access claims. The platform API
// middleware rejects it, so it cannot be replayed as an API credential; its
// only uses are proving authentication at /oauth/userinfo and letting the
// relying-party app read the principal's identity. Apps obtain the user's
// roles from the (per-application-narrowed) id_token, not from this token.
func (s *AuthService) GenerateIdentityAccessToken(p *principal.Principal) (string, error) {
	return s.generateTokenWithExpiry(p, s.config.AccessTokenExpirySecs, nil, false, "", "")
}

// GenerateIdentityAccessTokenFor is GenerateIdentityAccessToken for a token
// minted through an OAuth client, stamping azp. Without it /oauth/userinfo
// cannot tell which relying party is asking, and so cannot confine its answer
// the way that client's id_token was confined. alg is the client's
// access_token_signed_response_alg ("" = the platform default).
func (s *AuthService) GenerateIdentityAccessTokenFor(p *principal.Principal, clientID, alg string) (string, error) {
	return s.generateTokenWithExpiry(p, s.config.AccessTokenExpirySecs, nil, false, clientID, alg)
}

// PortalSubject is a portal identity as a token subject. It is not a
// principal: its id is a "ptu_" id of its own kind, it has no roles, clients or
// applications, and it is never looked up in the principal store — so it must
// not travel as a principal.Principal, whose ID is a PrincipalID.
type PortalSubject struct {
	ID        string
	Name      string
	Email     string
	UpdatedAt time.Time
}

// subject is who a token is about: the identity fields every token carries,
// plus — for a real principal — the principal its authority claims are read
// from. p is nil for a portal identity, which carries no authority.
type subject struct {
	id        string
	name      string
	email     *string
	updatedAt time.Time
	ptype     string
	tier      string
	p         *principal.Principal
}

func subjectOf(p *principal.Principal) subject {
	return subject{
		id: string(p.ID), name: p.Name, email: principalEmail(p), updatedAt: p.UpdatedAt,
		ptype: string(p.Type), tier: string(p.Scope), p: p,
	}
}

func (ps PortalSubject) subject() subject {
	var email *string
	if ps.Email != "" {
		e := ps.Email
		email = &e
	}
	// Portal identities are presented as plain USER subjects with no tier.
	return subject{id: ps.ID, name: ps.Name, email: email, updatedAt: ps.UpdatedAt, ptype: string(principal.TypeUser)}
}

// GeneratePortalAccessToken mints the identity access token for a portal
// login, bound to the OAuth client (azp) like every other interactive
// identity token.
func (s *AuthService) GeneratePortalAccessToken(sub PortalSubject, clientID, alg string) (string, error) {
	return s.mintAccessToken(sub.subject(), s.config.AccessTokenExpirySecs, nil, false, clientID, alg)
}

// GenerateSessionToken mints a longer-lived, authority-bearing token for cookie
// sessions.
func (s *AuthService) GenerateSessionToken(p *principal.Principal) (string, error) {
	return s.generateTokenWithExpiry(p, s.config.SessionTokenExpirySecs, nil, true, "", "")
}

// generateTokenWithExpiry builds and signs an access token. When authoritative
// is true the token carries the principal's full authority and is marked
// TokenUseAPI; when false it carries only identity (sub/tier/type/name/email),
// emits empty authority arrays, and is marked TokenUseIdentity.
func (s *AuthService) generateTokenWithExpiry(p *principal.Principal, expirySecs int64, scope []string, authoritative bool, azp, alg string) (string, error) {
	return s.mintAccessToken(subjectOf(p), expirySecs, scope, authoritative, azp, alg)
}

// mintAccessToken is generateTokenWithExpiry for any subject. An authoritative
// token needs a principal to read authority from; a portal identity has none.
// alg is the OAuth client's access_token_signed_response_alg ("" = the
// platform default); see accessAlgFor.
func (s *AuthService) mintAccessToken(sub subject, expirySecs int64, scope []string, authoritative bool, azp, alg string) (string, error) {
	return s.mintAccessTokenFor(sub, expirySecs, scope, authoritative, azp, s.config.Audience, alg)
}

// mintAccessTokenFor is mintAccessToken with the audience given.
func (s *AuthService) mintAccessTokenFor(sub subject, expirySecs int64, scope []string, authoritative bool, azp, aud, alg string) (string, error) {
	if authoritative && sub.p == nil {
		return "", errors.New("authoritative token requires a principal")
	}
	now := time.Now().UTC()
	exp := now.Add(time.Duration(expirySecs) * time.Second)

	claims := AccessTokenClaims{
		Issuer:        s.config.Issuer,
		Subject:       sub.id,
		ExpiresAt:     jwt.NewNumericDate(exp),
		IssuedAt:      jwt.NewNumericDate(now),
		NotBefore:     jwt.NewNumericDate(now),
		ID:            tsid.GenerateUntyped(),
		Aud:           aud,
		PrincipalType: sub.ptype,
		Tier:          sub.tier,
		Email:         sub.email,
		Name:          sub.name,
		// Emit empty (non-nil) authority arrays by default so the wire shape is
		// stable; the authoritative branch overwrites them.
		Clients:      []string{},
		Roles:        []string{},
		Applications: []string{},
	}
	if azp != "" {
		claims.AZP = &azp
	}
	if sub.p != nil && sub.p.Synthetic {
		claims.Synthetic = true
	}
	if authoritative {
		claims.TokenUse = TokenUseAPI
		claims.Scope = strings.Join(scope, " ")
		claims.Clients = buildClients(sub.p)
		claims.Roles = roleNames(sub.p)
		claims.Applications = appAccessOf(sub.p)
		claims.AllApplications = sub.p.AllApplications
	} else {
		claims.TokenUse = TokenUseIdentity
	}
	signAlg, err := s.accessAlgFor(alg)
	if err != nil {
		return "", err
	}
	return jwtkeys.Sign(s.keys, signAlg, claims, nil)
}

// GenerateIDToken mints an OIDC ID token addressed to clientID, echoing
// the supplied nonce when present, with the principal's full role list and
// auth_time defaulted to now (see generateIDToken).
func (s *AuthService) GenerateIDToken(p *principal.Principal, clientID string, nonce *string) (string, error) {
	return s.generateIDToken(p, clientID, nonce, roleNames(p), time.Time{}, "")
}

// GenerateIDTokenWithRoles mints an OIDC ID token like GenerateIDToken but
// with the Roles claim overridden. Callers narrow the principal's roles to
// the requesting OAuth client's application(s) so a third-party relying
// party only sees roles (and the permissions they imply) relevant to its
// own application, not roles from unrelated applications the principal
// also holds.
//
// authTime is when the user actually authenticated; pass the zero time when
// that is unknown and it falls back to now.
//
// alg is the client's id_token_signed_response_alg ("" = the default, RS256).
// An algorithm with no key here fails with ErrSigningAlgUnavailable.
func (s *AuthService) GenerateIDTokenWithRoles(p *principal.Principal, clientID string, nonce *string, roles []string, authTime time.Time, alg string) (string, error) {
	return s.generateIDToken(p, clientID, nonce, roles, authTime, alg)
}

// generateIDToken builds and signs the ID token.
//
// auth_time reports when the user SIGNED IN, not when this token was minted —
// an RP evaluates max_age against it, so re-stamping it on every mint (which
// is what happened before authTime was threaded through) made a long-running
// session look freshly authenticated on every refresh. A zero authTime means
// the caller could not determine it and falls back to now.
//
// updated_at likewise reports the principal's real last modification, so an RP
// watching it for profile changes doesn't see one on every login.
func (s *AuthService) generateIDToken(p *principal.Principal, clientID string, nonce *string, roles []string, authTime time.Time, alg string) (string, error) {
	return s.signIDToken(s.idTokenClaims(subjectOf(p), clientID, nonce, roles, authTime), alg)
}

// GeneratePortalIDToken mints the ID token for a portal-plane login: the
// synthetic portal-identity view as subject, an EMPTY roles claim (portal
// roles are portal-side data), and the portal client/app claims. alg is as
// for GenerateIDTokenWithRoles.
func (s *AuthService) GeneratePortalIDToken(sub PortalSubject, clientID string, nonce *string, authTime time.Time, portal PortalIDClaims, alg string) (string, error) {
	claims := s.idTokenClaims(sub.subject(), clientID, nonce, []string{}, authTime)
	if portal.ClientID != "" {
		claims.PortalClientID = &portal.ClientID
	}
	if portal.AppCode != "" {
		claims.PortalAppCode = &portal.AppCode
		claims.PortalAppID = &portal.AppID
	}
	return s.signIDToken(claims, alg)
}

// idTokenClaims builds (without signing) the ID token claim set.
func (s *AuthService) idTokenClaims(sub subject, clientID string, nonce *string, roles []string, authTime time.Time) IDTokenClaims {
	if roles == nil {
		roles = []string{}
	}
	now := time.Now().UTC()
	exp := now.Add(time.Duration(s.config.IDTokenExpirySecs) * time.Second)
	if authTime.IsZero() {
		authTime = now
	}
	authTimeUnix := authTime.Unix()
	updatedAtUnix := sub.updatedAt.UTC().Unix()
	if sub.updatedAt.IsZero() {
		updatedAtUnix = now.Unix()
	}

	email := sub.email
	var emailVerified *bool
	if email != nil {
		v := true
		emailVerified = &v
	}
	name := sub.name
	azp := clientID

	// A portal identity has no principal, hence no home client, applications
	// or client list: those claims are present but empty.
	var homeClient *string
	apps, clients := []string{}, []string{}
	allApps := false
	if sub.p != nil {
		homeClient = ids.StringPtr(sub.p.ClientID)
		apps, clients, allApps = appAccessOf(sub.p), buildClients(sub.p), sub.p.AllApplications
	}

	claims := IDTokenClaims{
		Issuer:          s.config.Issuer,
		Subject:         sub.id,
		ExpiresAt:       jwt.NewNumericDate(exp),
		IssuedAt:        jwt.NewNumericDate(now),
		Aud:             clientID,
		AuthTime:        &authTimeUnix,
		Nonce:           nonce,
		Name:            &name,
		Email:           email,
		EmailVerified:   emailVerified,
		UpdatedAt:       &updatedAtUnix,
		AZP:             &azp,
		PrincipalType:   sub.ptype,
		Tier:            sub.tier,
		ClientID:        homeClient,
		Roles:           roles,
		Applications:    apps,
		AllApplications: allApps,
		Clients:         clients,
		Synthetic:       sub.p != nil && sub.p.Synthetic,
	}
	return claims
}

// TokenUseClientAssertion marks a JWT minted by SignClientAssertion: an RFC 7523
// client assertion the platform presents to an external OIDC provider's token
// endpoint, never a credential for this platform. Its aud is the provider's
// (not the platform audience) and every platform validator refuses it.
const TokenUseClientAssertion = "client_assertion"

// ClientAssertionClaims is the wire shape of a federated client assertion.
type ClientAssertionClaims struct {
	jwt.RegisteredClaims

	// Aud shadows RegisteredClaims.Audience so it serializes as a bare string.
	Aud      string `json:"aud"`
	TokenUse string `json:"token_use"`
}

// ErrClientAssertionNeedsRSA is SignClientAssertion's refusal on an HS256
// service: an external provider verifies the assertion against our JWKS, which
// publishes RSA keys only.
var ErrClientAssertionNeedsRSA = errors.New("client assertions need RS256 signing (an RSA key); this service signs HS256")

// SignClientAssertion mints an RFC 7523 client assertion for a federated
// credential at an external OIDC provider: iss = the platform issuer, sub and
// aud as given, a fresh jti, iat = nbf = now, exp = now + ttl, and
// token_use = "client_assertion". It is signed with the platform signing key
// (the kid in the header names the key in /.well-known/jwks.json). It refuses
// unless the service signs RS256.
func (s *AuthService) SignClientAssertion(sub, aud string, ttl time.Duration) (string, error) {
	if s.defaultAlg != jwtkeys.RS256 {
		return "", ErrClientAssertionNeedsRSA
	}
	now := time.Now().UTC()
	// RS256 always, whatever access tokens use: external providers (Entra)
	// accept RS256 client assertions only.
	return jwtkeys.Sign(s.keys, jwtkeys.RS256, ClientAssertionClaims{
		Issuer:    s.config.Issuer,
		Subject:   sub,
		ExpiresAt: jwt.NewNumericDate(now.Add(ttl)),
		IssuedAt:  jwt.NewNumericDate(now),
		NotBefore: jwt.NewNumericDate(now),
		ID:        tsid.GenerateUntyped(),
		Aud:       aud,
		TokenUse:  TokenUseClientAssertion,
	}, nil)
}

// ValidateToken verifies an access token's signature, issuer, audience,
// and expiry, trying the current key first then previous keys (rotation).
func (s *AuthService) ValidateToken(token string) (*AccessTokenClaims, error) {
	// Only the issued spelling verifies (compactjws).
	if err := compactjws.Check(token); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidToken, err)
	}
	claims := &AccessTokenClaims{}
	_, err := jwt.ParseWithClaims(token, claims,
		jwtkeys.Keyfunc(s.keys, s.bearerAlgs),
		jwt.WithValidMethods(s.bearerAlgs),
		jwt.WithIssuer(s.config.Issuer),
		jwt.WithStrictDecoding(),
	)
	if err != nil {
		if errors.Is(err, jwt.ErrTokenExpired) {
			return nil, ErrTokenExpired
		}
		return nil, fmt.Errorf("%w: %w", ErrInvalidToken, err)
	}
	// aud lives in a custom field (RegisteredClaims.Audience is shadowed), so
	// audience must be checked here rather than via jwt.WithAudience.
	if claims.Aud != s.config.Audience {
		return nil, fmt.Errorf("%w: audience mismatch", ErrInvalidToken)
	}
	// A client assertion is signed with this same key and issuer; the audience
	// above already refuses it, and this is the second guard.
	if claims.TokenUse == TokenUseClientAssertion {
		return nil, fmt.Errorf("%w: a client assertion is not a platform credential", ErrInvalidToken)
	}
	return claims, nil
}

// HasClientAccess reports whether the claims grant access to clientID,
// handling both plain ids and "id:identifier" pairs and the "*" wildcard.
func (s *AuthService) HasClientAccess(claims *AccessTokenClaims, clientID string) bool {
	for _, c := range claims.Clients {
		if c == "*" || c == clientID || strings.HasPrefix(c, clientID+":") {
			return true
		}
	}
	return false
}

// HasRole reports whether the claims carry the named role.
func (s *AuthService) HasRole(claims *AccessTokenClaims, role string) bool {
	return slices.Contains(claims.Roles, role)
}

// IsAnchor reports whether the claims are for an anchor-tier principal.
func (s *AuthService) IsAnchor(claims *AccessTokenClaims) bool { return claims.Tier == "ANCHOR" }

// ─── principal → claim helpers ──────────────────────────────────────────

func principalEmail(p *principal.Principal) *string {
	if p.UserIdentity != nil && p.UserIdentity.Email != "" {
		e := p.UserIdentity.Email
		return &e
	}
	return nil
}

func roleNames(p *principal.Principal) []string {
	out := make([]string, 0, len(p.Roles))
	for _, ra := range p.Roles {
		out = append(out, ra.Role.String())
	}
	return out
}

// ClientsClaim exposes the `clients` claim shape for callers that assemble the
// same authority view outside a token mint (/oauth/userinfo). Exported so the
// wire shape has ONE definition and the two cannot drift.
func ClientsClaim(p *principal.Principal) []string { return buildClients(p) }

// ApplicationsClaim exposes the `applications` claim shape, for the same
// reason as ClientsClaim.
func ApplicationsClaim(p *principal.Principal) []string { return appAccessOf(p) }

// buildClients builds the client-access list:
// anchor → ["*"]; partner → assigned clients mapped to "id:identifier";
// client → the home client id mapped likewise.
func buildClients(p *principal.Principal) []string {
	switch p.Scope {
	case principal.ScopeAnchor:
		return []string{"*"}
	case principal.ScopePartner:
		out := make([]string, 0, len(p.AssignedClients))
		for _, id := range p.AssignedClients {
			out = append(out, clientPair(p, string(id)))
		}
		return out
	case principal.ScopeClient:
		fallthrough
	default: // CLIENT
		out := make([]string, 0, 1)
		if p.ClientID != nil {
			out = append(out, clientPair(p, string(*p.ClientID)))
		}
		return out
	}
}

func clientPair(p *principal.Principal, id string) string {
	if ident, ok := p.ClientIdentifierMap[ids.ClientID(id)]; ok {
		return id + ":" + ident
	}
	return id
}

// appAccessOf builds the `applications` claim — the principal's real
// application scope, honoured by resource-level authorization
// (auth.AuthContext.CanAccessApplication) and the /me application list.
//
// Shape mirrors `clients`: ["*"] when the principal reaches every application,
// otherwise "id:code" pairs so a consumer reads the human-meaningful half
// without a lookup. An application whose code could not be resolved degrades
// to the bare id rather than being dropped.
//
// The all_applications boolean is still emitted alongside for consumers that
// predate the "*" sentinel; it is deprecated and will be removed once they
// have moved.
func appAccessOf(p *principal.Principal) []string {
	if p.AllApplications {
		return []string{allApplicationsSentinel}
	}
	if len(p.AccessibleApplicationIDs) == 0 {
		return []string{}
	}
	out := make([]string, 0, len(p.AccessibleApplicationIDs))
	for _, id := range p.AccessibleApplicationIDs {
		if code, ok := p.ApplicationCodeMap[id]; ok && code != "" {
			out = append(out, string(id)+":"+code)
			continue
		}
		out = append(out, string(id))
	}
	return out
}

// allApplicationsSentinel is the `applications` entry meaning "every
// application, present and future" — the same wildcard `clients` uses for an
// anchor principal.
const allApplicationsSentinel = "*"

// ExtractBearerToken returns the token after a "Bearer " prefix, or ""
// when the header isn't a bearer credential.
func ExtractBearerToken(authHeader string) string {
	const prefix = "Bearer "
	if strings.HasPrefix(authHeader, prefix) {
		return authHeader[len(prefix):]
	}
	return ""
}
