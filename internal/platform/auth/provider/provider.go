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
	"time"

	"github.com/flowcatalyst/flowcatalyst-go/internal/ids"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/auth/authservice"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/auth/jwtkeys"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/auth/sessiontoken"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/principal"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/role"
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
// (e.g. OAuth access tokens minted by authservice — permissions are
// never baked into the JWT).
func (p *Provider) FlattenPermissions(ctx context.Context, roleNames []string) ([]string, error) {
	return flattenPermissions(ctx, p.roles, roleNames)
}

// flattenPermissions looks up each role by name and concatenates its
// permissions, de-duplicated. Skips roles the repo can't find (a known
// role was deleted out from under the principal) — the principal keeps
// whatever permissions the remaining roles grant.
func flattenPermissions(ctx context.Context, roles *role.Repository, roleNames []string) ([]string, error) {
	if roles == nil || len(roleNames) == 0 {
		return nil, nil
	}
	seen := make(map[string]struct{})
	out := make([]string, 0)
	for _, name := range roleNames {
		r, err := roles.FindByName(ctx, name)
		if err != nil {
			return nil, err
		}
		if r == nil {
			continue
		}
		for _, p := range r.Permissions {
			if _, ok := seen[p]; ok {
				continue
			}
			seen[p] = struct{}{}
			out = append(out, p)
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

// ResolveSessionClaims is ResolveClaims for a session cookie issued at issuedAt
// (see BuildSessionClaims).
func (p *Provider) ResolveSessionClaims(ctx context.Context, principalID string, issuedAt time.Time) (*Claims, error) {
	return BuildSessionClaims(ctx, p.cfg, p.principals, p.roles, principalID, issuedAt)
}

// ResolveClaims is the exported BuildClaims wrapper bound to this
// provider's repos + config. Used by callers that need the flattened
// claim set for a principal (e.g. /auth/login's response body, which
// includes the `permissions` list so the SPA's route guards can run).
func (p *Provider) ResolveClaims(ctx context.Context, principalID string) (*Claims, error) {
	return BuildClaims(ctx, p.cfg, p.principals, p.roles, principalID)
}

// MintSessionToken issues a self-contained JWT access token for the
// supplied principal. Used by /auth/login: the resulting token is set
// as the session cookie. Backed by the sessiontoken package directly, so
// the claim shape is exactly what we put in.
//
// ttl=0 falls back to AccessTokenTTL.
func (p *Provider) MintSessionToken(ctx context.Context, principalID string, ttl time.Duration) (string, error) {
	if ttl <= 0 {
		ttl = p.cfg.AccessTokenTTL
	}
	c, err := BuildClaims(ctx, p.cfg, p.principals, p.roles, principalID)
	if err != nil {
		return "", fmt.Errorf("build claims: %w", err)
	}
	// The session cookie carries ONLY stable identity (subject + email). All
	// mutable authorization data — scope, roles, clients, applications,
	// permissions — is intentionally left out and resolved fresh from the DB on
	// every request by the auth middleware (see middleware.introspect). Two
	// reasons:
	//   1. Correctness: a signed cookie can't be updated until re-login, so
	//      baking in roles/permissions would serve stale authz after a change.
	//   2. Size: the flattened permission set for a privileged principal can
	//      push the JWT past the browser's ~4KB per-cookie limit, making the
	//      browser silently DROP fc_session so the session never establishes.
	return sessiontoken.MintWith(sessiontoken.Claims{
		Subject: c.Subject,
		Email:   c.Email,
	}, p.keys, p.sessionAlg, p.cfg.Issuer, ttl)
}

// ValidateSessionToken verifies a session-cookie JWT (signature + std
// claim checks + issuer/audience expectations) and returns the parsed
// claims. Used by the platform's auth middleware to verify both
// Authorization: Bearer tokens and fc_session cookies. Both transports
// carry tokens signed with the same RSA key (sessiontoken for cookies,
// authservice for /oauth/token), so the signature path lines up — which is
// exactly why the audience expectation matters: OIDC ID tokens minted for
// third-party RPs share that key too and must not validate here.
func (p *Provider) ValidateSessionToken(_ context.Context, token string) (*sessiontoken.Claims, error) {
	return sessiontoken.ValidateWith(token, p.keys, p.acceptAlgs, sessiontoken.Expect{
		Issuer:   p.cfg.Issuer,
		Audience: p.cfg.Audience,
	})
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
