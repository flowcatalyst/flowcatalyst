// Package sessiontoken is the platform's session-cookie JWT layer.
//
// Split from the OAuth 2.0 surface by design (see ADR-0001): the
// cookie/middleware path is small enough that we own it end-to-end. The
// OAuth endpoints (/oauth/token, /oauth/authorize, /oauth/introspect, …)
// live in auth/oauthapi; session tokens — minted on /auth/login,
// validated by the auth middleware — live here.
//
// Wire format: a JWT with the FlowCatalyst-standard claim shape, HS256 with a
// keyring kid (RS256 before the keyring; those still verify until they expire):
//
//	{
//	  "iss":   <Issuer>,
//	  "sub":   <principal id>,
//	  "iat":   <unix>,
//	  "exp":   <unix>,
//	  "nbf":   <unix>,
//	  "tier":  "ANCHOR" | "PARTNER" | "CLIENT",
//	  "scope": "perm:a:b:c perm:d:e:f"   (space-delimited granted permissions),
//	  "email": "...",
//	  "clients":     [...],
//	  "roles":       [...],
//	  "applications": [...]
//	}
//
// Same claim names + types the auth middleware reads, so session-cookie
// tokens and authservice-minted OAuth tokens are interchangeable to
// downstream consumers. Note: "tier" carries the tenancy tier (formerly the
// "scope" claim) and "scope" now carries OAuth permission scopes — the field
// names changed together across sessiontoken and authservice.
package sessiontoken

import (
	"crypto/rsa"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/auth/compactjws"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/auth/jwtkeys"
)

// Claims is the payload sessiontoken mints + reads. Mirrors the
// fields populated by provider.BuildClaims so callers don't have to
// translate.
type Claims struct {
	Subject      string
	Scope        string
	Email        string
	Clients      []string
	Roles        []string
	Applications []string
	// AllApplications grants access to every application (present and future);
	// when true the Applications list is not a restriction. Rides the
	// "all_applications" claim.
	AllApplications bool
	Permissions     []string
	// TokenUse is the "token_use" claim. On Bearer access tokens it is
	// authservice.TokenUseAPI or TokenUseIdentity; the auth middleware rejects
	// an "identity" bearer as an API credential. Empty for session cookies and
	// legacy tokens minted before the marker existed.
	TokenUse string
	// HasAudience is true when the token carried a non-empty "aud" claim. Session
	// cookies are minted without one; every access token the platform mints carries
	// the platform audience. Together with TokenUse it tells the two apart.
	HasAudience bool
	// PrincipalType is the "type" claim ("USER" | "SERVICE") that
	// authservice access tokens carry. Empty for session cookies (always a
	// USER) and tokens without it.
	PrincipalType string
	// HostCookie is the "host_cookie" claim: set on every token Mint writes, it says
	// the token was minted by a platform that names the session cookie __Host- on
	// HTTPS. Absent (false) on tokens minted before that. Mint ignores the field.
	HostCookie bool
	// IssuedAt is the token's `iat` (when it was minted ≈ login time).
	// Zero if the token carried no iat. Used for OIDC max_age enforcement.
	IssuedAt time.Time
	// ExpiresAt is the token's `exp`; zero if it carried none.
	ExpiresAt time.Time
	// Alg is the verified token's JWS alg (set by Validate; Mint ignores it).
	Alg string
	// OpaqueBearer is true when this Claims came from a server-side opaque
	// access token ("fc_at_...", iam_access_tokens). The auth middleware then
	// resolves live authority from the database/cache via
	// provider.ResolveOpaqueBearerClaims (intersected with ScopeMask when
	// non-empty) rather than reading static JWT claims.
	OpaqueBearer bool
	// OAuthClientID is the OAuth client that minted an opaque bearer token
	// (e.g. "fcdev-cli").
	OAuthClientID string
	// ScopeMask is the optional permission narrowing ceiling recorded on an
	// opaque bearer token (nil/empty = full live principal permissions).
	ScopeMask []string
}

// TokenUseIdentity is the "token_use" value marking an access token that
// carries no authority and must not be accepted as a platform API bearer.
// Kept in sync with authservice.TokenUseIdentity (the mint side).
const TokenUseIdentity = "identity"

// TokenUseAPI is the "token_use" value marking an authority-bearing access
// token. Kept in sync with authservice.TokenUseAPI.
const TokenUseAPI = "api"

// IsAPICredential reports whether a token's "token_use" marker admits it as a
// platform API credential. It looks at the marker alone and so cannot tell a
// session token from a legacy API token; transports use IsSessionToken /
// IsAPIBearer instead. It is an ALLOWLIST: the "api" marker, or no marker
// at all (session cookies and legacy tokens minted before the field existed).
// Every other value (identity, a future class such as "field", anything
// unknown) is refused, so a new token class is closed to the API by default.
func IsAPICredential(tokenUse string) bool {
	return tokenUse == "" || tokenUse == TokenUseAPI
}

// tokenUseClientAssertion is the "token_use" of a federated client assertion.
// Kept in sync with authservice.TokenUseClientAssertion (the mint side).
const tokenUseClientAssertion = "client_assertion"

// TokenUseSession is the "token_use" value reserved for session tokens. It is
// accepted for forward compatibility only; nothing mints it today (a session
// cookie carries no marker, and its readers on older instances must keep reading it).
const TokenUseSession = "session"

// IsSessionToken reports whether c is a session token: the only class the
// fc_session cookie transport (and /oauth/authorize's SSO session) accepts. A
// session token is marked "session", or is marker-less AND carries no "aud"
// claim (what Mint produces).
func IsSessionToken(c *Claims) bool {
	if c == nil {
		return false
	}
	return c.TokenUse == TokenUseSession || (c.TokenUse == "" && !c.HasAudience)
}

// IsAPIBearer reports whether c is an API access token: the only class the
// Authorization: Bearer transport accepts. It is marked "api", or is a legacy
// marker-less token that carries an "aud" claim. A session token, an identity
// token and any other class are not API bearers.
func IsAPIBearer(c *Claims) bool {
	if c == nil {
		return false
	}
	return c.TokenUse == TokenUseAPI || (c.TokenUse == "" && c.HasAudience)
}

// Mint signs a JWT with the supplied claims using an RSA key (RS256, no kid).
// ttl == 0 mints a token with no expiry (use only in tests). Negative ttl mints
// an already-expired token (also test-only). Session-cookie callers must pass a
// positive ttl. The platform mints with MintWith; Mint remains for tests and
// tools that hold one RSA key.
func Mint(c Claims, key *rsa.PrivateKey, issuer string, ttl time.Duration) (string, error) {
	if key == nil {
		return "", errors.New("sessiontoken: signing key is nil")
	}
	return MintWith(c, jwtkeys.NewStatic([]jwtkeys.Key{{Alg: jwtkeys.RS256, Private: key, Public: &key.PublicKey}}, nil), jwtkeys.RS256, issuer, ttl)
}

// MintWith signs a session token with keys' signing key for alg, stamping its
// kid. The platform signs session cookies HS256 with a keyring key: only the
// platform verifies them, and an HMAC key is affected neither by advances in
// factoring nor by quantum computers.
func MintWith(c Claims, keys jwtkeys.Set, alg, issuer string, ttl time.Duration) (string, error) {
	if keys == nil {
		return "", errors.New("sessiontoken: signing key is nil")
	}
	if c.Subject == "" {
		return "", errors.New("sessiontoken: subject is required")
	}

	now := time.Now().UTC()
	mc := jwt.MapClaims{
		"iss":  issuer,
		"sub":  c.Subject,
		"iat":  now.Unix(),
		"nbf":  now.Unix(),
		"tier": c.Scope, // tenancy tier (ANCHOR|PARTNER|CLIENT)
		// Marker: minted by a platform that names the cookie __Host- on HTTPS.
		"host_cookie": true,
	}
	if ttl != 0 {
		mc["exp"] = now.Add(ttl).Unix()
	}
	if c.Email != "" {
		mc["email"] = c.Email
	}
	if len(c.Clients) > 0 {
		mc["clients"] = c.Clients
	}
	if len(c.Roles) > 0 {
		mc["roles"] = c.Roles
	}
	if len(c.Applications) > 0 {
		mc["applications"] = c.Applications
	}
	mc["all_applications"] = c.AllApplications
	// Granted permissions ride the OAuth "scope" claim as a space-delimited
	// string (the standard scope wire form), not a JSON array.
	if len(c.Permissions) > 0 {
		mc["scope"] = strings.Join(c.Permissions, " ")
	}

	signed, err := jwtkeys.Sign(keys, alg, mc, nil)
	if err != nil {
		return "", fmt.Errorf("sessiontoken: sign: %w", err)
	}
	return signed, nil
}

// Expect carries the issuer/audience expectations Validate enforces on top
// of signature + time checks. Empty fields skip that check (test
// convenience; production callers must set both).
type Expect struct {
	// Issuer, when set, must equal the token's iss claim exactly.
	Issuer string
	// Audience, when set, is the PLATFORM audience: a token carrying an aud
	// claim must include it. Tokens with NO aud claim pass — session cookies
	// are minted without one.
	//
	// This is the cross-purpose guard: every JWT the platform mints (session
	// cookies, access tokens, OIDC ID tokens for third-party RPs) is signed
	// with the same RSA key, so signature+exp alone would let an ID token —
	// aud = the relying party's client_id, handed to an external service —
	// replay as a full platform bearer for its lifetime. Access tokens carry
	// aud = the platform audience and pass; ID tokens don't, and are
	// rejected here.
	Audience string
}

// Validate verifies the JWT signature + standard claim checks (exp,
// nbf, iat) plus the Expect issuer/audience rules, and returns the parsed
// Claims.
//
// key must be the public half of the key Mint used. Returns a wrapped
// error from jwt.Parse on signature / expiry failures so callers can
// pattern-match via errors.Is(err, jwt.ErrTokenExpired) etc.
func Validate(token string, key *rsa.PublicKey, expect Expect) (*Claims, error) {
	if key == nil {
		return nil, errors.New("sessiontoken: verification key is nil")
	}
	return ValidateWith(token, jwtkeys.NewStatic(nil, []jwtkeys.Key{{Alg: jwtkeys.RS256, Public: key}}), []string{jwtkeys.RS256}, expect)
}

// ValidateWith is Validate over a key Set: a token verifies when its alg is
// one of accept and a key of that alg (and kid) in keys verifies it. The
// platform accepts RS256 and EdDSA bearers and HS256 session cookies (and
// RS256 session cookies minted before the switch to HS256).
func ValidateWith(token string, keys jwtkeys.Set, accept []string, expect Expect) (*Claims, error) {
	if keys == nil {
		return nil, errors.New("sessiontoken: verification key is nil")
	}
	// Only the issued spelling verifies: no other last character of the
	// signature, no padding, no line break (compactjws).
	if err := compactjws.Check(token); err != nil {
		return nil, err
	}
	parsed, err := jwt.Parse(token, jwtkeys.Keyfunc(keys, accept),
		jwt.WithValidMethods(accept),
		jwt.WithStrictDecoding(),
	)
	if err != nil {
		return nil, err
	}
	if !parsed.Valid {
		return nil, errors.New("sessiontoken: token is invalid")
	}
	mc, ok := parsed.Claims.(jwt.MapClaims)
	if !ok {
		return nil, errors.New("sessiontoken: unexpected claims type")
	}

	// A client assertion (authservice.SignClientAssertion) is signed with the
	// platform key and issuer for an external provider's token endpoint; it is
	// never a platform credential, whatever Expect asks for.
	if stringClaim(mc, "token_use") == tokenUseClientAssertion {
		return nil, errors.New("sessiontoken: a client assertion is not a platform credential")
	}
	// A half-authenticated 2FA token (mfatoken, HS256 like a session cookie
	// but under another secret) carries "prp"; no platform credential does.
	if _, ok := mc["prp"]; ok {
		return nil, errors.New("sessiontoken: a 2FA pending/enrol token is not a platform credential")
	}
	if expect.Issuer != "" {
		if iss := stringClaim(mc, "iss"); iss != expect.Issuer {
			return nil, errors.New("sessiontoken: issuer not accepted")
		}
	}
	if expect.Audience != "" {
		if auds := audienceClaim(mc); len(auds) > 0 && !slices.Contains(auds, expect.Audience) {
			return nil, errors.New("sessiontoken: audience not accepted (not a platform token)")
		}
	}

	out := &Claims{
		Subject:         stringClaim(mc, "sub"),
		Scope:           stringClaim(mc, "tier"), // tenancy tier
		Email:           stringClaim(mc, "email"),
		Clients:         stringSliceClaim(mc, "clients"),
		Roles:           stringSliceClaim(mc, "roles"),
		Applications:    stringSliceClaim(mc, "applications"),
		AllApplications: boolClaim(mc, "all_applications"),
		// Granted permissions arrive on the space-delimited "scope" claim.
		Permissions:   strings.Fields(stringClaim(mc, "scope")),
		TokenUse:      stringClaim(mc, "token_use"),
		HasAudience:   len(audienceClaim(mc)) > 0,
		PrincipalType: stringClaim(mc, "type"),
		HostCookie:    boolClaim(mc, "host_cookie"),
		IssuedAt:      unixClaim(mc, "iat"),
		ExpiresAt:     unixClaim(mc, "exp"),
		Alg:           parsed.Method.Alg(),
	}
	if out.Subject == "" {
		return nil, errors.New("sessiontoken: token is missing sub claim")
	}
	return out, nil
}

func stringClaim(mc jwt.MapClaims, key string) string {
	if v, ok := mc[key].(string); ok {
		return v
	}
	return ""
}

func boolClaim(mc jwt.MapClaims, key string) bool {
	if v, ok := mc[key].(bool); ok {
		return v
	}
	return false
}

// audienceClaim reads the aud claim in either RFC 7519 wire form: a bare
// string (what the platform mints) or an array of strings.
func audienceClaim(mc jwt.MapClaims) []string {
	switch v := mc["aud"].(type) {
	case string:
		if v == "" {
			return nil
		}
		return []string{v}
	case []string:
		return v
	case []any:
		out := make([]string, 0, len(v))
		for _, e := range v {
			if s, ok := e.(string); ok {
				out = append(out, s)
			}
		}
		return out
	default:
		return nil
	}
}

// unixClaim reads a numeric Unix-seconds claim. JWT numeric claims
// round-trip through JSON as float64. Returns the zero time if absent.
func unixClaim(mc jwt.MapClaims, key string) time.Time {
	switch v := mc[key].(type) {
	case float64:
		return time.Unix(int64(v), 0).UTC()
	case int64:
		return time.Unix(v, 0).UTC()
	default:
		return time.Time{}
	}
}

// stringSliceClaim coerces a claim into []string. Tokens we mint emit
// []string; tokens round-tripped through JSON arrive as []any with
// string elements (this is the standard JWT MapClaims quirk).
func stringSliceClaim(mc jwt.MapClaims, key string) []string {
	v, ok := mc[key]
	if !ok {
		return nil
	}
	switch x := v.(type) {
	case []string:
		return append([]string(nil), x...)
	case []any:
		out := make([]string, 0, len(x))
		for _, e := range x {
			if s, ok := e.(string); ok {
				out = append(out, s)
			}
		}
		return out
	default:
		return nil
	}
}
