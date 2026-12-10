// Package provider hosts the JWT claims projection and session-cookie
// token helpers shared across FlowCatalyst's auth surfaces. The OAuth/OIDC
// HTTP endpoints are hand-rolled in internal/platform/auth/oauthapi
// (token/authorize/introspect/revoke/userinfo + .well-known), backed by
// authservice (token mint/validate) and grantstore (codes/refresh).
//
// What remains here:
//
//	Config              — issuer + signing key + access-token TTL
//	Claims, BuildClaims — project a principal onto the JWT claim shape
//	FlattenPermissions  — resolve role names → permission set
//	Mint/ValidateSessionToken — /auth/login session cookies
//	SigningKey, Issuer, AccessTokenTTL — shared config accessors
package provider

import (
	"context"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"github.com/flowcatalyst/flowcatalyst-go/internal/ids"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/auth/accesstokenstore"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/auth/authcache"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/auth/authservice"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/auth/jwtkeys"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/auth/sessionstore"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/auth/sessiontoken"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/principal"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/role"
	sharedauth "github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/auth"
)

// Config bundles the construction-time settings for the auth provider.
type Config struct {
	// Issuer is the JWT iss claim, e.g. "https://flowcatalyst.example.com".
	Issuer string

	// Audience is the platform audience enforced on bearer validation: a
	// token carrying an aud claim must include it (tokens without aud —
	// session cookies — pass). Defaults to Issuer, matching authservice's
	// wiring. This is what keeps OIDC ID tokens minted for third-party RPs
	// (aud = their client_id, same signing key) from replaying as platform
	// bearers.
	Audience string

	// AccessTokenTTL is how long access tokens are valid.
	AccessTokenTTL time.Duration

	// SigningKey is the RS256 private key used to sign JWTs. PEM-encoded.
	// Used only when Keys is nil (a static, single-key provider).
	SigningKey []byte

	// Keys, when set, is the key Set to sign and verify with (the platform's
	// rotating keyring); SigningKey is then ignored.
	Keys jwtkeys.Set
	// SessionAlg is the algorithm session cookies are minted with when Keys is
	// set: HS256 (the keyring's session key). Default RS256.
	SessionAlg string
	// AcceptAlgs are the algorithms ValidateSessionToken accepts when Keys is
	// set (session cookies and bearers both). Default [RS256].
	AcceptAlgs []string

	// Sessions is the server-side record behind the session cookie (iam_sessions).
	// MintSessionToken needs it; without it minting a session fails.
	Sessions *sessionstore.Store
	// AccessTokens is the server-side record behind opaque platform bearer
	// access tokens ("fc_at_...", iam_access_tokens).
	AccessTokens *accesstokenstore.Store
	// AuthCache, when set and enabled, caches principal authority, role
	// permissions, and opaque token handles in-process with PG LISTEN/NOTIFY
	// invalidation across replicas.
	AuthCache *authcache.Cache
	// HostCookie reports, at mint time, whether this process issues Secure session
	// cookies (the session row's host_cookie flag). Nil means false.
	HostCookie func() bool
}

// Claims is the FlowCatalyst-specific JWT payload. These fields are
// projected onto the wire token by the token-issuing layer (authservice
// for /oauth/token, sessiontoken for /auth/login cookies). Keep names in
// sync with what SDK consumers expect.
type Claims struct {
	Issuer       string
	Subject      string
	Audience     string
	Scope        string   // "ANCHOR" | "PARTNER" | "CLIENT"
	Clients      []string // tenant IDs accessible
	Roles        []string
	Applications []string
	// AllApplications grants access to every application (present and future);
	// when true Applications is not a restriction.
	AllApplications bool
	Permissions     []string // de-duplicated, flattened from Roles
	Email           string
	Name            string // user display name (OIDC "name" claim)

	// OIDC ID-token-specific claims. These are populated only when the
	// caller is minting an ID token, not a plain access token. The ID token
	// carries this set (nonce, azp, auth_time, email_verified);
	// acr/amr are deliberately left off.
	Nonce           string // OIDC nonce echoed from the authorize request
	AuthorizedParty string // OIDC "azp" — typically the client_id
	AuthTime        int64  // OIDC "auth_time" — Unix seconds
	EmailVerified   *bool  // OIDC "email_verified" — pointer to distinguish "unset"
}

// BuildClaims projects a principal onto our Claims shape. roles may be
// nil — in that case Permissions is left empty (handlers without
// permission gates still work, gated handlers reject with
// PERMISSION_REQUIRED).
func BuildClaims(ctx context.Context, cfg Config, principals *principal.Repository, roles *role.Repository, principalID string) (*Claims, error) {
	p, err := loadActivePrincipal(ctx, principals, principalID)
	if err != nil {
		return nil, err
	}
	return claimsFor(ctx, cfg, roles, p)
}

// ErrSessionRevoked: the session cookie was minted before the principal's
// sessions were invalidated (password change/reset, 2FA reset, deactivation).
var ErrSessionRevoked = errors.New("session was issued before the principal's sessions were invalidated")

// BuildSessionClaims is BuildClaims for a session cookie issued at issuedAt: it
// additionally refuses a session issued before the principal's
// sessions_valid_after stamp (ErrSessionRevoked). The caller treats that exactly
// as it treats a deactivated principal.
func BuildSessionClaims(ctx context.Context, cfg Config, principals *principal.Repository, roles *role.Repository, principalID string, issuedAt time.Time) (*Claims, error) {
	p, err := loadActivePrincipal(ctx, principals, principalID)
	if err != nil {
		return nil, err
	}
	if !p.SessionValidAt(issuedAt) {
		return nil, ErrSessionRevoked
	}
	return claimsFor(ctx, cfg, roles, p)
}

func loadActivePrincipal(ctx context.Context, principals *principal.Repository, principalID string) (*principal.Principal, error) {
	p, err := principals.FindByID(ctx, ids.PrincipalID(principalID))
	if err != nil {
		return nil, err
	}
	if p == nil {
		return nil, errors.New("principal not found")
	}
	if !p.Active {
		return nil, errors.New("principal is deactivated")
	}
	return p, nil
}

func claimsFor(ctx context.Context, cfg Config, roles *role.Repository, p *principal.Principal) (*Claims, error) {
	roleNames := make([]string, 0, len(p.Roles))
	for _, ra := range p.Roles {
		roleNames = append(roleNames, ra.Role.String())
	}
	clients := append([]string(nil), ids.Strings(p.AssignedClients)...)
	if p.ClientID != nil && *p.ClientID != "" {
		clients = append(clients, string(*p.ClientID))
	}
	// Same wire shape as the OAuth tokens ("id:code" pairs, or "*"), so a
	// session cookie and a bearer are interchangeable to consumers.
	apps := authservice.ApplicationsClaim(p)
	email := ""
	if p.UserIdentity != nil {
		email = p.UserIdentity.Email
	}
	perms, err := flattenPermissions(ctx, roles, roleNames)
	if err != nil {
		return nil, fmt.Errorf("flatten permissions: %w", err)
	}
	return &Claims{
		Issuer:          cfg.Issuer,
		Subject:         string(p.ID),
		Scope:           string(p.Scope),
		Clients:         clients,
		Roles:           roleNames,
		Applications:    apps,
		AllApplications: p.AllApplications,
		Permissions:     perms,
		Email:           email,
		Name:            p.Name,
	}, nil
}

// FlattenPermissions resolves a principal's role names into their
// de-duplicated permission set. The auth middleware calls this to derive
// permissions for tokens that carry roles but no permissions claim
// (e.g. unscoped client_credentials JWTs). When AuthCache is enabled, each
// role's permissions are served from the in-process cache and invalidated on
// role mutations via PG LISTEN/NOTIFY.
func (p *Provider) FlattenPermissions(ctx context.Context, roleNames []string) ([]string, error) {
	return flattenPermissionsCached(ctx, p.roles, p.cfg.AuthCache, roleNames)
}

// flattenPermissions looks up each role by name and concatenates its
// permissions, de-duplicated. Skips roles the repo can't find (a known
// role was deleted out from under the principal) — the principal keeps
// whatever permissions the remaining roles grant.
func flattenPermissions(ctx context.Context, roles *role.Repository, roleNames []string) ([]string, error) {
	return flattenPermissionsCached(ctx, roles, nil, roleNames)
}

func flattenPermissionsCached(ctx context.Context, roles *role.Repository, cache *authcache.Cache, roleNames []string) ([]string, error) {
	if roles == nil || len(roleNames) == 0 {
		return nil, nil
	}
	seen := make(map[string]struct{})
	out := make([]string, 0)
	for _, name := range roleNames {
		var perms []string
		if cached, found, hit := cache.GetRole(name); hit {
			if !found {
				continue
			}
			perms = cached
		} else {
			r, err := roles.FindByName(ctx, name)
			if err != nil {
				return nil, err
			}
			if r == nil {
				cache.SetRole(name, nil, false)
				continue
			}
			cache.SetRole(name, r.Permissions, true)
			perms = r.Permissions
		}
		for _, perm := range perms {
			if _, ok := seen[perm]; ok {
				continue
			}
			seen[perm] = struct{}{}
			out = append(out, perm)
		}
	}
	return out, nil
}

// FilterRolesForApplications resolves role names and keeps only those bound
// to one of appIDs. Platform roles (ApplicationID == nil) are dropped — they
// aren't scoped to any single application, so they never belong on a
// third-party relying party's narrowed ID token. Skips roles the repo can't
// find, matching flattenPermissions.
func (p *Provider) FilterRolesForApplications(ctx context.Context, roleNames []string, appIDs []string) ([]string, error) {
	return filterRolesForApplications(ctx, p.roles, roleNames, appIDs)
}

// roleLookup is the narrow slice of the role repository that
// filterRolesForApplications needs — declared here so the filter logic is
// unit-testable without a database. *role.Repository satisfies it.
type roleLookup interface {
	FindByName(ctx context.Context, name string) (*role.Role, error)
	FindByShortNameInApps(ctx context.Context, shortName string, appIDs []string) (*role.Role, error)
}

func filterRolesForApplications(ctx context.Context, roles roleLookup, roleNames []string, appIDs []string) ([]string, error) {
	if roles == nil || len(roleNames) == 0 || len(appIDs) == 0 {
		return nil, nil
	}
	allowed := make(map[string]struct{}, len(appIDs))
	for _, id := range appIDs {
		allowed[id] = struct{}{}
	}
	out := make([]string, 0, len(roleNames))
	for _, name := range roleNames {
		r, err := roles.FindByName(ctx, name)
		if err != nil {
			return nil, err
		}
		// SDK-synced principal assignments store the bare short name (e.g.
		// "hr-manager") rather than the canonical prefixed name
		// ("hr:hr-manager"), so an exact FindByName misses. Fall back to
		// resolving the short name within the requesting client's applications.
		if r == nil {
			r, err = roles.FindByShortNameInApps(ctx, name, appIDs)
			if err != nil {
				return nil, err
			}
		}
		if r == nil || r.ApplicationID == nil {
			continue
		}
		if _, ok := allowed[string(*r.ApplicationID)]; ok {
			// Emit the role's CANONICAL name — the same "{applicationCode}:{role}"
			// string iam_roles stores and every other mint path already carries.
			//
			// This deliberately no longer short-names. Narrowing decides WHICH
			// roles a client sees; it must not also change what they are called,
			// or the same principal's role reaches two relying parties under two
			// different spellings depending on whether their client happens to be
			// app-scoped. Consumers that key an RBAC catalogue by the app-local
			// name strip the prefix themselves — they know their own application
			// code, and the platform cannot know which form a given consumer wants.
			out = append(out, r.Name)
		}
	}
	return out, nil
}

// Provider bundles the session/claims helpers plus the deps the HTTP
// layer needs (principal + role repos for BuildClaims, config for TTLs).
type Provider struct {
	cfg        Config
	principals *principal.Repository
	roles      *role.Repository
	// keys is the Set session cookies are signed with and every platform
	// token is verified against — the same Set authservice uses, so JWKS,
	// bearer and cookie validation line up.
	keys       jwtkeys.Set
	sessionAlg string
	acceptAlgs []string
}

// NewProvider parses the RSA signing key and wires the claims/session
// helpers. Returns an error if the RSA key is missing or malformed.
func NewProvider(cfg Config, principals *principal.Repository, roles *role.Repository) (*Provider, error) {
	keys, sessionAlg, accept := cfg.Keys, cfg.SessionAlg, cfg.AcceptAlgs
	if keys == nil {
		key, err := parseRSAPrivateKey(cfg.SigningKey)
		if err != nil {
			return nil, fmt.Errorf("auth provider: %w", err)
		}
		keys = jwtkeys.NewStatic([]jwtkeys.Key{{Alg: jwtkeys.RS256, Private: key, Public: &key.PublicKey}}, nil)
		sessionAlg, accept = jwtkeys.RS256, []string{jwtkeys.RS256}
	}
	if sessionAlg == "" {
		sessionAlg = jwtkeys.RS256
	}
	if len(accept) == 0 {
		accept = []string{jwtkeys.RS256}
	}
	if cfg.AccessTokenTTL == 0 {
		cfg.AccessTokenTTL = 1 * time.Hour
	}
	if cfg.Audience == "" {
		cfg.Audience = cfg.Issuer
	}
	return &Provider{
		cfg:        cfg,
		keys:       keys,
		sessionAlg: sessionAlg,
		acceptAlgs: accept,
		principals: principals,
		roles:      roles,
	}, nil
}

// SigningKey is the current RS256 signing key (nil when the Set holds none).
// A moment's view: with a rotating keyring it changes, so only tests and
// single-key tools should hold on to it.
func (p *Provider) SigningKey() *rsa.PrivateKey {
	k, ok := p.keys.Signing(jwtkeys.RS256)
	if !ok {
		return nil
	}
	rk, _ := k.Private.(*rsa.PrivateKey)
	return rk
}

// Issuer returns the configured JWT issuer claim.
func (p *Provider) Issuer() string { return p.cfg.Issuer }

// AccessTokenTTL returns the configured access-token lifetime.
func (p *Provider) AccessTokenTTL() time.Duration { return p.cfg.AccessTokenTTL }

// AccessTokens returns the opaque access-token store, or nil when unconfigured.
func (p *Provider) AccessTokens() *accesstokenstore.Store { return p.cfg.AccessTokens }

// AuthCache returns the in-process authority cache, or nil when unconfigured.
func (p *Provider) AuthCache() *authcache.Cache { return p.cfg.AuthCache }

// ErrInvalidOpaqueToken: an opaque "fc_at_..." bearer token is unknown,
// revoked, or expired.
var ErrInvalidOpaqueToken = errors.New("invalid or expired access token")

func (p *Provider) resolveAuthority(ctx context.Context, principalID string) (*authcache.Authority, error) {
	if a, ok := p.cfg.AuthCache.GetAuthority(principalID); ok {
		if !a.Active {
			return nil, errors.New("principal is deactivated")
		}
		return a, nil
	}
	pr, err := p.principals.FindByID(ctx, ids.PrincipalID(principalID))
	if err != nil {
		return nil, err
	}
	if pr == nil {
		return nil, errors.New("principal not found")
	}
	if !pr.Active {
		p.cfg.AuthCache.SetAuthority(&authcache.Authority{
			PrincipalID: string(pr.ID),
			Active:      false,
		})
		return nil, errors.New("principal is deactivated")
	}
	roleNames := make([]string, 0, len(pr.Roles))
	for _, ra := range pr.Roles {
		roleNames = append(roleNames, ra.Role.String())
	}
	clients := append([]string(nil), ids.Strings(pr.AssignedClients)...)
	if pr.ClientID != nil && *pr.ClientID != "" {
		clients = append(clients, string(*pr.ClientID))
	}
	email := ""
	if pr.UserIdentity != nil {
		email = pr.UserIdentity.Email
	}
	perms, err := flattenPermissionsCached(ctx, p.roles, p.cfg.AuthCache, roleNames)
	if err != nil {
		return nil, fmt.Errorf("flatten permissions: %w", err)
	}
	a := &authcache.Authority{
		PrincipalID:        string(pr.ID),
		PrincipalType:      string(pr.Type),
		Active:             true,
		Scope:              string(pr.Scope),
		Clients:            clients,
		ClientClaims:       authservice.ClientsClaim(pr),
		Roles:              roleNames,
		Applications:       authservice.ApplicationsClaim(pr),
		AllApplications:    pr.AllApplications,
		Permissions:        perms,
		Email:              email,
		Name:               pr.Name,
		SessionsValidAfter: pr.SessionsValidAfter,
	}
	p.cfg.AuthCache.SetAuthority(a)
	return a, nil
}

func (p *Provider) authorityToClaims(a *authcache.Authority, perms []string) *Claims {
	return &Claims{
		Issuer:          p.cfg.Issuer,
		Subject:         a.PrincipalID,
		Scope:           a.Scope,
		Clients:         a.Clients,
		Roles:           a.Roles,
		Applications:    a.Applications,
		AllApplications: a.AllApplications,
		Permissions:     perms,
		Email:           a.Email,
		Name:            a.Name,
	}
}

func sessionValidAt(validAfter *time.Time, iat time.Time) bool {
	if validAfter == nil {
		return true
	}
	return !iat.Truncate(time.Second).Before(principal.SessionStamp(*validAfter))
}

// intersectScopeMask computes the effective permission set for an opaque bearer
// token carrying an explicit narrowing scopeMask: only permissions satisfied by
// BOTH the principal's live permissions and the token's scopeMask survive
// (honouring wildcards symmetrically in either set).
func intersectScopeMask(livePerms, scopeMask []string) []string {
	if len(scopeMask) == 0 {
		return livePerms
	}
	seen := make(map[string]struct{}, len(scopeMask))
	out := make([]string, 0, len(scopeMask))
	add := func(perm string) {
		if _, ok := seen[perm]; ok {
			return
		}
		seen[perm] = struct{}{}
		out = append(out, perm)
	}
	for _, m := range scopeMask {
		if sharedauth.Grants(livePerms, m) {
			add(m)
		}
	}
	for _, live := range livePerms {
		if sharedauth.Grants(scopeMask, live) {
			add(live)
		}
	}
	return out
}

// ResolveSessionClaims is ResolveClaims for a session cookie issued at issuedAt
// (see BuildSessionClaims). Served through AuthCache when enabled.
func (p *Provider) ResolveSessionClaims(ctx context.Context, principalID string, issuedAt time.Time) (*Claims, error) {
	a, err := p.resolveAuthority(ctx, principalID)
	if err != nil {
		return nil, err
	}
	if !sessionValidAt(a.SessionsValidAfter, issuedAt) {
		return nil, ErrSessionRevoked
	}
	return p.authorityToClaims(a, a.Permissions), nil
}

// ResolveOpaqueBearerClaims resolves live authority for an opaque "fc_at_..."
// bearer token minted at issuedAt with optional scopeMask narrowing. Returns
// the projected claims and principal type ("USER" | "SERVICE").
func (p *Provider) ResolveOpaqueBearerClaims(ctx context.Context, principalID string, issuedAt time.Time, scopeMask []string) (*Claims, string, error) {
	a, err := p.resolveAuthority(ctx, principalID)
	if err != nil {
		return nil, "", err
	}
	if !sessionValidAt(a.SessionsValidAfter, issuedAt) {
		return nil, "", ErrSessionRevoked
	}
	perms := a.Permissions
	if len(scopeMask) > 0 {
		perms = intersectScopeMask(a.Permissions, scopeMask)
	}
	return p.authorityToClaims(a, perms), a.PrincipalType, nil
}

// ValidateOpaqueAccessToken validates a raw "fc_at_..." opaque access token
// and projects live principal authority onto authservice.AccessTokenClaims for
// OAuth endpoints (/oauth/introspect, /oauth/userinfo, and Bearer auth on
// /oauth/{introspect,revoke}).
func (p *Provider) ValidateOpaqueAccessToken(ctx context.Context, raw string) (*authservice.AccessTokenClaims, error) {
	if p.cfg.AccessTokens == nil || !accesstokenstore.IsOpaqueToken(raw) {
		return nil, ErrInvalidOpaqueToken
	}
	tok, err := p.cfg.AccessTokens.Lookup(ctx, raw)
	if errors.Is(err, accesstokenstore.ErrNotFound) {
		return nil, ErrInvalidOpaqueToken
	}
	if err != nil {
		return nil, err
	}
	a, err := p.resolveAuthority(ctx, tok.PrincipalID)
	if err != nil {
		return nil, err
	}
	if !sessionValidAt(a.SessionsValidAfter, tok.CreatedAt) {
		return nil, ErrSessionRevoked
	}
	scopeStr := ""
	if len(tok.ScopeMask) > 0 {
		scopeStr = strings.Join(intersectScopeMask(a.Permissions, tok.ScopeMask), " ")
	}
	var emailPtr *string
	if a.Email != "" {
		e := a.Email
		emailPtr = &e
	}
	var azpPtr *string
	if tok.OAuthClientID != "" {
		c := tok.OAuthClientID
		azpPtr = &c
	}
	return &authservice.AccessTokenClaims{
		RegisteredClaims: jwt.RegisteredClaims{
			Issuer:    p.cfg.Issuer,
			Subject:   a.PrincipalID,
			IssuedAt:  jwt.NewNumericDate(tok.CreatedAt),
			ExpiresAt: jwt.NewNumericDate(tok.ExpiresAt),
		},
		Aud:             p.cfg.Audience,
		PrincipalType:   a.PrincipalType,
		Tier:            a.Scope,
		Scope:           scopeStr,
		Email:           emailPtr,
		Name:            a.Name,
		Clients:         a.ClientClaims,
		Roles:           a.Roles,
		Applications:    a.Applications,
		AllApplications: a.AllApplications,
		AZP:             azpPtr,
		TokenUse:        authservice.TokenUseAPI,
	}, nil
}

// ResolveClaims is the exported BuildClaims wrapper bound to this
// provider's repos + config. Used by callers that need the flattened
// claim set for a principal (e.g. /auth/login's response body, which
// includes the `permissions` list so the SPA's route guards can run).
func (p *Provider) ResolveClaims(ctx context.Context, principalID string) (*Claims, error) {
	a, err := p.resolveAuthority(ctx, principalID)
	if err != nil {
		return nil, err
	}
	return p.authorityToClaims(a, a.Permissions), nil
}

// MintSessionToken starts a browser session for the principal and returns the
// session cookie's value: an opaque random handle, backed by an iam_sessions row
// (see sessionstore). The cookie carries nothing else: all mutable authorization
// data (tier, roles, clients, applications, permissions) is resolved fresh from
// the database on every request by the auth middleware (middleware.introspect),
// so a role change takes effect at once and the cookie stays 43 characters.
//
// ttl <= 0 falls back to AccessTokenTTL.
func (p *Provider) MintSessionToken(ctx context.Context, principalID string, ttl time.Duration) (string, error) {
	if p.cfg.Sessions == nil {
		return "", errors.New("session store is not configured")
	}
	if ttl <= 0 {
		ttl = p.cfg.AccessTokenTTL
	}
	// Refuse a principal that is gone or deactivated, as before.
	if _, err := loadActivePrincipal(ctx, p.principals, principalID); err != nil {
		return "", fmt.Errorf("build claims: %w", err)
	}
	host := p.cfg.HostCookie != nil && p.cfg.HostCookie()
	return p.cfg.Sessions.Create(ctx, principalID, ttl, host)
}

// ErrNoSession: the cookie value is not a live session.
var ErrNoSession = errors.New("no live session")

// ValidateSessionToken resolves a session cookie or an API bearer value to claims.
//
//   - A value shaped like a handle (43 base64url characters) is looked up in
//     iam_sessions; absent or expired is ErrNoSession. The claims carry only the
//     subject and the session's created/expiry times and host-cookie flag: roles
//     and permissions are resolved from the database by the middleware.
//   - TRANSITIONAL: anything else is verified as a JWT, exactly as before. Session
//     cookies minted by the release before opaque handles are JWTs and stay valid
//     until they expire (at most the session TTL); API access tokens are JWTs too
//     (the middleware decides which class each transport accepts). Once every
//     replica runs the handle release and one session TTL has passed, no JWT
//     session cookie is left, but the JWT path stays for bearers.
//
// A handle is never an API bearer: the bearer transport calls ValidateBearerToken.
func (p *Provider) ValidateSessionToken(ctx context.Context, token string) (*sessiontoken.Claims, error) {
	if accesstokenstore.IsOpaqueToken(token) {
		return nil, errors.New("an opaque API access token is not a session cookie")
	}
	if sessionstore.IsHandle(token) {
		if p.cfg.Sessions == nil {
			return nil, ErrNoSession
		}
		s, err := p.cfg.Sessions.Lookup(ctx, token)
		if errors.Is(err, sessionstore.ErrNotFound) {
			return nil, ErrNoSession
		}
		if err != nil {
			return nil, err
		}
		return &sessiontoken.Claims{
			Subject:    s.PrincipalID,
			TokenUse:   sessiontoken.TokenUseSession,
			HostCookie: s.HostCookie,
			IssuedAt:   s.CreatedAt,
			ExpiresAt:  s.ExpiresAt,
		}, nil
	}
	return p.validateJWT(token)
}

// ValidateBearerToken validates an Authorization: Bearer value. A session
// handle (43 chars) is refused without touching the database; an opaque
// platform access token ("fc_at_...") is resolved via iam_access_tokens; any
// other value is verified as a JWT.
func (p *Provider) ValidateBearerToken(ctx context.Context, token string) (*sessiontoken.Claims, error) {
	if sessionstore.IsHandle(token) {
		return nil, errors.New("a session handle is not an API bearer token")
	}
	if accesstokenstore.IsOpaqueToken(token) {
		if p.cfg.AccessTokens == nil {
			return nil, ErrInvalidOpaqueToken
		}
		tok, err := p.cfg.AccessTokens.Lookup(ctx, token)
		if errors.Is(err, accesstokenstore.ErrNotFound) {
			return nil, ErrInvalidOpaqueToken
		}
		if err != nil {
			return nil, err
		}
		return &sessiontoken.Claims{
			Subject:       tok.PrincipalID,
			TokenUse:      sessiontoken.TokenUseAPI,
			HasAudience:   true,
			OpaqueBearer:  true,
			OAuthClientID: tok.OAuthClientID,
			ScopeMask:     tok.ScopeMask,
			IssuedAt:      tok.CreatedAt,
			ExpiresAt:     tok.ExpiresAt,
		}, nil
	}
	return p.ValidateSessionToken(ctx, token)
}

func (p *Provider) validateJWT(token string) (*sessiontoken.Claims, error) {
	return sessiontoken.ValidateWith(token, p.keys, p.acceptAlgs, sessiontoken.Expect{
		Issuer:   p.cfg.Issuer,
		Audience: p.cfg.Audience,
	})
}

// EndSession ends the server-side session behind a cookie value: it deletes the
// row for a handle. A JWT session cookie of the previous release, an unknown
// handle and a database error are all no-ops for the caller (sign-out must not
// fail; an error is logged).
func (p *Provider) EndSession(ctx context.Context, token string) {
	if p == nil || p.cfg.Sessions == nil || !sessionstore.IsHandle(token) {
		return
	}
	if err := p.cfg.Sessions.End(ctx, token); err != nil {
		slog.Warn("end session failed", "err", err)
	}
}

// parseRSAPrivateKey accepts PKCS#1 or PKCS#8 PEM blocks.
func parseRSAPrivateKey(pemBytes []byte) (*rsa.PrivateKey, error) {
	if len(pemBytes) == 0 {
		return nil, errors.New("signing key is empty")
	}
	block, _ := pem.Decode(pemBytes)
	if block == nil {
		return nil, errors.New("no PEM block found")
	}
	if k, err := x509.ParsePKCS1PrivateKey(block.Bytes); err == nil {
		return k, nil
	}
	any8, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("parse pkcs8: %w", err)
	}
	rsaKey, ok := any8.(*rsa.PrivateKey)
	if !ok {
		return nil, errors.New("private key is not RSA")
	}
	return rsaKey, nil
}
