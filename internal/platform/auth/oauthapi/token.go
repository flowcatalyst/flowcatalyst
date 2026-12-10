// Package oauthapi is the hand-rolled OAuth2 endpoint surface. It owns
// /oauth/{token,authorize,introspect,revoke,userinfo} end-to-end (the
// former fosite-backed provider was removed — see ADR-0001).
//
// Wire contract notes:
//   - Error bodies are RFC-6749 {error, error_description?} — NOT the
//     platform {error, message} envelope.
//   - Successful token responses carry Cache-Control: no-store and
//     Pragma: no-cache, token_type "Bearer", and expires_in taken from the
//     configured access-token TTL (FC_JWT_ACCESS_TOKEN_TTL_SECS, default 3600).
package oauthapi

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/flowcatalyst/flowcatalyst-go/internal/ids"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/auth"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/auth/accesstokenstore"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/auth/authservice"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/auth/clientmetadata"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/auth/grantstore"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/emaildomainmapping"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/identityprovider"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/loginattempt"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/oauthresource"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/portalidentity"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/principal"
	sharedauth "github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/auth"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/encryption"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/ratelimit"
	"github.com/flowcatalyst/flowcatalyst-go/internal/tsid"
)

// OAuthClientFinder resolves OAuth clients by their public client_id. It is
// satisfied by *auth.OAuthClientRepo in production; narrowing it to an
// interface lets the authorize/token handler tests inject clients (and the
// "unknown client" case) without a database.
type OAuthClientFinder interface {
	FindByClientID(ctx context.Context, clientID string) (*auth.OAuthClient, error)
}

// OAuthClientToucher stamps a client's previous-secret last-use time. Narrowed
// to one method so the token endpoint holds no broader write access than the
// signal needs.
type OAuthClientToucher interface {
	TouchPreviousSecretUsed(ctx context.Context, id string, now, staleBefore time.Time) error
}

// OAuthClientSecretRewriter lazily migrates a client's stored secret ref(s)
// to the "hashed:v1:" keyed-hash form after a successful verify against an
// older (reversibly-encrypted, or hashed-under-a-previous-key) shape.
// Narrowed to these two columns for the same reason as OAuthClientToucher.
// Optional — nil disables the migration: authentication itself is
// unaffected, the row just isn't rewritten this time.
type OAuthClientSecretRewriter interface {
	RewriteSecretRef(ctx context.Context, id, newRef string) error
	RewritePreviousSecretRef(ctx context.Context, id, newRef string) error
}

// State bundles the dependencies the OAuth endpoints need.
type State struct {
	OAuthClients OAuthClientFinder
	// OAuthClientWrites records that a client authenticated with its superseded
	// secret (rotation overlap). Optional — nil disables the signal, leaving
	// authentication itself unchanged.
	OAuthClientWrites OAuthClientToucher
	// SecretRewrites persists the lazy migration of a verified client secret
	// (current or previous) to the hashed form. Optional — see
	// OAuthClientSecretRewriter.
	SecretRewrites OAuthClientSecretRewriter
	Principals     *principal.Repository
	// RevokeAnyClient restores the legacy /oauth/revoke behaviour where any
	// authenticated client may revoke any refresh token it can name. The zero
	// value enforces RFC 7009 §2.1 (a client revokes only its own tokens).
	// FC_OAUTH_REVOKE_ENFORCE_CLIENT=false sets it.
	RevokeAnyClient bool
	// IntrospectClientAuthOnly refuses Bearer-token authentication on
	// /oauth/introspect (client credentials only). Off by default: a Bearer
	// (resource server) may introspect today. FC_OAUTH_INTROSPECT_CLIENT_AUTH_ONLY.
	IntrospectClientAuthOnly bool
	// PortalIdentities resolves PORTAL-plane subjects (ptu_… ids minted by
	// /portal/authorize flows) on the authorization_code grant. Optional —
	// nil rejects portal codes (fail closed).
	PortalIdentities *portalidentity.Repository
	// PortalApps resolves the portal app a portal OAuth client fronts, so
	// redemption re-checks the identity's app grant and the id_token reports
	// the app's code. Optional — nil treats every portal client as legacy
	// client-wide.
	PortalApps *portalidentity.AppRepository
	Auth       *authservice.AuthService
	// FcdevRefreshTTL is the ABSOLUTE refresh-token lifetime for the built-in
	// fcdev CLI client (auth.FcdevCLIClientID), counted from the original
	// sign-in; rotation never extends it. Zero or negative selects
	// auth.DefaultFcdevCLIRefreshTTL. Other clients use grantstore.RefreshTokenTTL.
	FcdevRefreshTTL time.Duration
	AuthCodes       *grantstore.AuthorizationCodeRepository
	RefreshTokens   *grantstore.RefreshTokenRepository
	PendingAuth     *grantstore.PendingAuthRepository
	// AccessTokens stores opaque platform bearer access tokens ("fc_at_...",
	// iam_access_tokens). When set, fcdev-cli receives opaque bearer handles
	// instead of JWTs and /oauth/revoke revokes them immediately.
	AccessTokens *accesstokenstore.Store
	// ValidateOpaqueToken resolves a raw "fc_at_..." opaque bearer token into
	// live AccessTokenClaims (used by /oauth/introspect, /oauth/userinfo, and
	// Bearer auth on /oauth/{introspect,revoke}). Injected from
	// provider.ValidateOpaqueAccessToken.
	ValidateOpaqueToken func(ctx context.Context, raw string) (*authservice.AccessTokenClaims, error)
	// ValidateSession resolves the principal id + token issue time from a
	// session-cookie / bearer token on /oauth/authorize, returning ok=false
	// when the token is absent, invalid, or expired (authorize then
	// redirects to login rather than rejecting). issuedAt drives OIDC
	// max_age enforcement (zero time = unknown). Injected so this package
	// stays decoupled from the session-token validator. oldName is true when the
	// token arrived under the old cookie name (fc_session); the validator applies
	// middleware.SessionCookieAccepted.
	ValidateSession func(ctx context.Context, token string, oldName bool) (subject string, issuedAt time.Time, ok bool)
	// FlattenPermissions resolves a principal's role names into their full
	// permission set (the grant ceiling), used to compute the granted "scope"
	// claim. Injected from provider.FlattenPermissions to keep this package
	// decoupled from the role repository. When nil, scope narrowing is
	// disabled: tokens carry no scope claim and the requested scope parameter
	// is ignored (permissions are then derived downstream from roles).
	FlattenPermissions func(ctx context.Context, roleNames []string) ([]string, error)
	// FilterRolesForApplications resolves role names and keeps only those
	// belonging to one of the supplied application ids. Used to narrow the
	// "roles" claim on a minted ID token to the requesting OAuth client's
	// own application(s) — see mintIDToken. Injected from
	// provider.FilterRolesForApplications; when nil, ID tokens always carry
	// the principal's full (unfiltered) role list.
	FilterRolesForApplications func(ctx context.Context, roleNames []string, appIDs []string) ([]string, error)

	// TouchServiceAccountUsed stamps a service account's last_used_at when its
	// credentials successfully authenticate here. This is the account's
	// day-to-day use — far more of a liveness signal than an admin minting a
	// bearer for it — and without it an account that authenticates constantly
	// but has no webhook credentials would report as never used, which is
	// exactly the account an operator would then wrongly revoke.
	//
	// A func rather than a repo so this package keeps no dependency on the
	// serviceaccount aggregate. Injected from wire; nil disables stamping.
	TouchServiceAccountUsed func(ctx context.Context, serviceAccountID string)
	// Encryption verifies confidential-client secrets (decrypt + compare).
	// May be nil when no app key is configured — confidential auth then
	// fails closed.
	Encryption *encryption.Service
	// Resources resolves the protected resources applications declared, for
	// the resource parameter (RFC 8707, docs/mcp-auth-spec.md section 3).
	// Optional: nil answers every resource other than the platform's own with
	// invalid_target.
	Resources ResourceFinder
	// ClientMetadata resolves clients identified by a Client ID Metadata
	// Document (docs/mcp-auth-spec.md section 4). Nil, or switched off, and a
	// URL client_id is an unknown client.
	ClientMetadata *clientmetadata.Resolver
	// Consents holds the pending consents of metadata clients between
	// /oauth/authorize and /oauth/consent. Required when ClientMetadata is on.
	Consents ConsentStore
	// BaseURL is the external issuer/base URL the discovery document
	// advertises its endpoint URLs from (e.g. https://flowcatalyst.example).
	BaseURL string
	// LoginAttempts records SERVICE_ACCOUNT_TOKEN outcomes on
	// client_credentials. Optional (nil disables recording).
	LoginAttempts *loginattempt.Repository
	// RateLimit is the cluster-wide per-client_id throttle on
	// /oauth/{token,authorize}. Optional (nil disables it; the per-IP
	// middleware layer still applies when mounted).
	RateLimit         ratelimit.Store
	RateLimitPolicies ratelimit.Policies
	// ClientGovernor is the per-instance in-memory per-client_id limiter
	// checked before the distributed RateLimit on /oauth/token (sheds a
	// flood locally before the network round-trip). Optional (nil skips it).
	ClientGovernor *ratelimit.Governor

	// Mappings and IdentityProviders (both optional) tell whether a developer
	// USER is SSO-managed (its email domain is mapped to an OIDC provider), for
	// the sign-in recency rule below.
	Mappings          *emaildomainmapping.Repository
	IdentityProviders *identityprovider.Repository
	// DeveloperCredentialSSOMaxAge (FC_DEVELOPER_CREDENTIAL_SSO_MAX_AGE_DAYS):
	// when > 0, a developer client_credentials request from an SSO-managed user
	// whose last successful interactive sign-in is older than this (or who never
	// signed in) is refused like an inactive principal. 0 disables the refusal;
	// the request is then allowed and, past ssoDeveloperWarnAfter, logged once per
	// principal per process.
	DeveloperCredentialSSOMaxAge time.Duration
}

// ssoStaleWarned holds the principals already warned about (once per process).
var ssoStaleWarned sync.Map

// ssoDeveloperWarnAfter is the last-sign-in age past which, with the refusal off,
// an SSO-managed developer's token request is logged.
const ssoDeveloperWarnAfter = 30 * 24 * time.Hour

// refuseStaleSSODeveloper applies the sign-in recency rule to an authenticated
// developer client_credentials request. It returns true when the request was
// refused (the response is written).
func (s *State) refuseStaleSSODeveloper(w http.ResponseWriter, r *http.Request, p *principal.Principal, req tokenRequest) bool {
	if p.UserIdentity == nil {
		return false
	}
	ssoManaged := p.ExternalIdentity != nil ||
		emaildomainmapping.ManagedByOIDC(r.Context(), s.Mappings, s.IdentityProviders, p.UserIdentity.Email)
	if !ssoManaged {
		return false
	}
	window := s.DeveloperCredentialSSOMaxAge
	enforce := window > 0
	if !enforce {
		window = ssoDeveloperWarnAfter
	}
	recent := false
	if s.LoginAttempts != nil {
		var err error
		recent, err = s.LoginAttempts.HasUserLoginSince(r.Context(), string(p.ID), time.Now().Add(-window))
		if err != nil {
			slog.Warn("developer credential: could not read the last sign-in", "principal", p.ID, "err", err)
			if enforce {
				writeOAuthError(w, http.StatusInternalServerError, "server_error", "")
				return true
			}
			return false
		}
	}
	if recent {
		return false
	}
	if enforce {
		reason := "SSO-managed developer has no recent interactive sign-in"
		s.recordAttempt(r, loginattempt.AttemptDeveloperToken, loginattempt.OutcomeFailure, req.ClientID, ids.StringPtr(&p.ID), &reason)
		writeOAuthError(w, http.StatusUnauthorized, "invalid_client", "Invalid client credentials")
		return true
	}
	if _, loaded := ssoStaleWarned.LoadOrStore(string(p.ID), struct{}{}); !loaded {
		slog.Warn("developer credential used by an SSO-managed user with no sign-in at the identity provider in over 30 days; "+
			"set FC_DEVELOPER_CREDENTIAL_SSO_MAX_AGE_DAYS to refuse such requests",
			"principal", p.ID)
	}
	return false
}

// recordAttempt best-effort logs a login attempt; failures are swallowed
// (a logging miss must never fail the auth flow). No-op when the repo is
// unset. IP and user agent are taken from r the same way the password
// login endpoint takes them (internal/platform/auth/login/endpoint.go),
// so both kinds of row agree: rightmost X-Forwarded-For hop else remote
// address without port, and the User-Agent header — either left nil when
// empty/blank.
func (s *State) recordAttempt(r *http.Request, t loginattempt.AttemptType, outcome loginattempt.Outcome, identifier string, principalID, failureReason *string) {
	if s.LoginAttempts == nil {
		return
	}
	a := loginattempt.New(t, outcome)
	a.Identifier = &identifier
	a.PrincipalID = principalID
	a.FailureReason = failureReason
	if ip := ratelimit.ClientIP(r); ip != "" {
		a.IPAddress = &ip
	}
	if ua := strings.TrimSpace(r.UserAgent()); ua != "" {
		a.UserAgent = &ua
	}
	_ = s.LoginAttempts.Record(r.Context(), a)
}

// RegisterTokenRoutes mounts POST /oauth/token.
func (s *State) RegisterTokenRoutes(r chi.Router) {
	r.Post("/oauth/token", s.Token)
}

// tokenRequest is the parsed /oauth/token request (form-urlencoded).
type tokenRequest struct {
	GrantType    string
	Code         string
	RedirectURI  string
	ClientID     string
	ClientSecret string
	CodeVerifier string
	RefreshToken string
	Scope        string
	// Resources are the resource parameters (RFC 8707); at most one is
	// accepted.
	Resources []string
}

func parseTokenRequest(r *http.Request) (tokenRequest, error) {
	if err := r.ParseForm(); err != nil {
		return tokenRequest{}, err
	}
	return tokenRequest{
		GrantType:    r.PostFormValue("grant_type"),
		Code:         r.PostFormValue("code"),
		RedirectURI:  r.PostFormValue("redirect_uri"),
		ClientID:     r.PostFormValue("client_id"),
		ClientSecret: r.PostFormValue("client_secret"),
		CodeVerifier: r.PostFormValue("code_verifier"),
		RefreshToken: r.PostFormValue("refresh_token"),
		Scope:        r.PostFormValue("scope"),
		Resources:    r.PostForm["resource"],
	}, nil
}

// TokenResponse is the RFC-6749 token success body.
type TokenResponse struct {
	AccessToken  string  `json:"access_token"`
	TokenType    string  `json:"token_type"`
	ExpiresIn    int64   `json:"expires_in"`
	RefreshToken *string `json:"refresh_token,omitempty"`
	// RefreshExpiresIn is the seconds left until the refresh token's family
	// reaches its ABSOLUTE deadline (rotation never extends it). Present
	// whenever a refresh token is. Not part of RFC 6749; same name and meaning
	// as the extension other providers use. Lets a CLI say when the person
	// must sign in again.
	RefreshExpiresIn *int64  `json:"refresh_expires_in,omitempty" doc:"Seconds until the refresh token family's absolute deadline (present with refresh_token)"`
	IDToken          *string `json:"id_token,omitempty"`
	Scope            *string `json:"scope,omitempty"`
}

// Token is POST /oauth/token. It normalises client_secret_basic credentials
// into the request, authenticates the client (except for client_credentials,
// which authenticates inside its handler) then dispatches on grant_type.
func (s *State) Token(w http.ResponseWriter, r *http.Request) {
	req, err := parseTokenRequest(r)
	if err != nil {
		writeOAuthError(w, http.StatusBadRequest, "invalid_request", "Malformed form body")
		return
	}

	// Resolve client_secret_basic into the request up front. The discovery
	// document advertises it alongside client_secret_post, so every
	// client-authenticated grant must honour it — including
	// client_credentials, which authenticates inside its own handler off
	// req.ClientID/ClientSecret and would otherwise reject a Basic-only
	// caller with "Missing client_id". Doing it here (rather than in each
	// grant) also means the per-client_id throttle below sees the caller's
	// real identity instead of skipping an empty client_id.
	//
	// RFC 6749 §3.2.1: a request must not use two client identities, so a
	// body client_id naming a different client than the Basic header is
	// rejected rather than silently overridden.
	if basicID, basicSecret, ok := basicAuthCreds(r); ok {
		if req.ClientID != "" && req.ClientID != basicID {
			writeOAuthError(w, http.StatusBadRequest, "invalid_request",
				"client_id does not match the authenticated client")
			return
		}
		req.ClientID, req.ClientSecret = basicID, basicSecret
	}

	// Per-client_id throttle, charged only when client_id names an existing
	// client (an unknown, attacker-chosen id must not spend a real client's
	// bucket; it is limited by the per-IP limit alone). The in-memory
	// governor sheds a local flood first; the distributed Store is the
	// cluster-wide ceiling. Composes with the per-IP middleware wrapping
	// /oauth/*.
	if req.ClientID != "" && s.clientExists(r.Context(), req.ClientID) {
		if s.ClientGovernor != nil {
			if ok, retry := s.ClientGovernor.Check(req.ClientID); !ok {
				writeOAuthRateLimited(w, retry, "this client_id has exceeded its token endpoint rate limit")
				return
			}
		}
		if rej := ratelimit.Enforce(r.Context(), s.RateLimit, ratelimit.BucketOAuthTokenClient, req.ClientID, s.RateLimitPolicies.OAuthTokenClient); rej != nil {
			writeOAuthRateLimited(w, rej.RetryAfterSecs, "this client_id has exceeded its token endpoint rate limit")
			return
		}
	}

	// Authenticate the client up-front for code/refresh grants;
	// client_credentials does its own auth (including the CONFIDENTIAL check).
	var authenticatedClient *auth.OAuthClient
	if req.GrantType != "client_credentials" {
		c, errResp := s.authenticateClient(r, req.ClientID, req.ClientSecret)
		if errResp != nil {
			errResp.write(w)
			return
		}
		authenticatedClient = c
	}

	// Enforce the client's registered grant-type allowlist for the two
	// client-authenticated grants. client_credentials is checked inside its
	// own handler (it authenticates there).
	if authenticatedClient != nil && !grantAllowed(authenticatedClient, req.GrantType) {
		writeOAuthError(w, http.StatusBadRequest, "unauthorized_client",
			"Client is not permitted to use the '"+req.GrantType+"' grant type")
		return
	}

	// NB: the RFC 6749 §3.2.1 two-identities check lives above, before the
	// throttle — req.ClientID is already normalised to whatever
	// authenticateClient would resolve, so re-comparing it here would be
	// unreachable.

	switch req.GrantType {
	case "authorization_code":
		s.handleAuthorizationCodeGrant(w, r, req, authenticatedClient)
	case "refresh_token":
		s.handleRefreshTokenGrant(w, r, req, authenticatedClient)
	case "client_credentials":
		s.handleClientCredentialsGrant(w, r, req)
	default:
		writeOAuthError(w, http.StatusBadRequest, "unsupported_grant_type",
			"Grant type '"+req.GrantType+"' is not supported")
	}
}

// clientExists reports whether clientID resolves to a client. A lookup error
// counts as "no": the later authentication step surfaces it exactly as before.
func (s *State) clientExists(ctx context.Context, clientID string) bool {
	c, err := s.findClient(ctx, clientID)
	return err == nil && c != nil
}

// ─── client authentication ──────────────────────────────────────────────

// authenticateClient resolves the client from Basic auth or body params
// and verifies the secret for confidential clients.
func (s *State) authenticateClient(r *http.Request, clientIDBody, clientSecretBody string) (*auth.OAuthClient, *oauthError) {
	clientID, clientSecret, ok := basicAuthCreds(r)
	if !ok {
		if clientIDBody == "" {
			return nil, newOAuthError(http.StatusUnauthorized, "invalid_client", "Missing client credentials")
		}
		clientID = clientIDBody
		clientSecret = clientSecretBody
	}

	client, err := s.findClient(r.Context(), clientID)
	if err != nil {
		return nil, clientLookupError(err, http.StatusUnauthorized)
	}
	if client == nil {
		return nil, newOAuthError(http.StatusUnauthorized, "invalid_client", "Unknown client")
	}
	if !client.Active {
		return nil, newOAuthError(http.StatusUnauthorized, "invalid_client", "Client is not active")
	}

	// Public client (no stored secret) must not present one.
	if client.SecretRef == nil {
		if clientSecret != "" {
			return nil, newOAuthError(http.StatusUnauthorized, "invalid_client",
				"Public clients must not provide a client_secret")
		}
		return client, nil
	}

	// Confidential client: verify the provided secret against the
	// encrypted ref (decrypt + compare).
	if clientSecret == "" {
		return nil, newOAuthError(http.StatusUnauthorized, "invalid_client",
			"Client secret required for confidential clients")
	}
	if !s.acceptClientSecret(r.Context(), client, clientSecret) {
		return nil, newOAuthError(http.StatusUnauthorized, "invalid_client", "Invalid client credentials")
	}
	return client, nil
}

// acceptClientSecret verifies provided against the client's current secret and,
// failing that, against a previous secret whose rotation overlap is still open.
// The overlap is what lets a fleet holding the old secret be rolled gradually
// instead of being cut off the instant rotate returns.
//
// Both branches always run a constant-time compare: returning early on a
// current-secret match would make a still-valid old secret measurably slower
// than a new one, which leaks where a client sits in its rotation.
//
// A match against a ref that isn't yet the current hashed:v1: form (an older
// encrypted ref, or one hashed under a superseded key) is migrated in place —
// best-effort, after both compares have already run and authentication has
// already succeeded, so a migration failure never turns into a login failure.
func (s *State) acceptClientSecret(ctx context.Context, client *auth.OAuthClient, provided string) bool {
	var currentOK, currentRehash bool
	if client.SecretRef != nil {
		currentOK, currentRehash = s.verifyClientSecret(*client.SecretRef, provided)
	}

	var usedPrevious, previousRehash bool
	if prev := client.UsablePreviousSecretRef(); prev != nil {
		// Both compares always run — see above. Record the FACT of the match
		// here but branch on it only after, so accepting an old secret is not
		// measurably slower than accepting a new one.
		usedPrevious, previousRehash = s.verifyClientSecret(*prev, provided)
	}

	if usedPrevious {
		s.notePreviousSecretUsed(ctx, client.ID)
	}
	if currentOK && currentRehash {
		s.rewriteClientSecretRef(ctx, client.ID, provided)
	}
	if usedPrevious && previousRehash {
		s.rewritePreviousClientSecretRef(ctx, client.ID, provided)
	}
	return currentOK || usedPrevious
}

// rewriteClientSecretRef persists the lazy migration of client's CURRENT
// secret to its hashed:v1: form. Best-effort: failures are logged and
// dropped, never surfaced — the caller has already authenticated.
func (s *State) rewriteClientSecretRef(ctx context.Context, clientID, plaintext string) {
	if s.SecretRewrites == nil {
		return
	}
	if err := s.SecretRewrites.RewriteSecretRef(ctx, clientID, s.Encryption.Hash(plaintext)); err != nil {
		slog.Warn("could not migrate client secret to hashed form", "oauth_client_id", clientID, "err", err)
	}
}

// rewritePreviousClientSecretRef is rewriteClientSecretRef for the
// rotation-overlap secret.
func (s *State) rewritePreviousClientSecretRef(ctx context.Context, clientID, plaintext string) {
	if s.SecretRewrites == nil {
		return
	}
	if err := s.SecretRewrites.RewritePreviousSecretRef(ctx, clientID, s.Encryption.Hash(plaintext)); err != nil {
		slog.Warn("could not migrate client's previous secret to hashed form", "oauth_client_id", clientID, "err", err)
	}
}

// rewriteDevClientSecretRef is rewriteClientSecretRef for a developer's
// self-service client_credentials secret (principal.DevClientSecretRef).
// Best-effort: failures are logged and dropped — the caller has already
// authenticated.
func (s *State) rewriteDevClientSecretRef(ctx context.Context, principalID, plaintext string) {
	if s.Principals == nil {
		return
	}
	if err := s.Principals.RewriteDevClientSecretRef(ctx, ids.PrincipalID(principalID), s.Encryption.Hash(plaintext)); err != nil {
		slog.Warn("could not migrate developer client secret to hashed form", "principal_id", principalID, "err", err)
	}
}

// previousSecretTouchInterval coalesces the last-used stamp. A fleet mid-rollout
// can authenticate thousands of times an hour on the old secret; the UI only
// needs "recently or not", so one write a minute per client is plenty.
const previousSecretTouchInterval = time.Minute

// notePreviousSecretUsed records that a client authenticated with its superseded
// secret, which is what turns "how long is left?" into "is anyone still there?".
//
// Deliberately records the client identity and the time and NOTHING else — never
// the secret, the ref, or any prefix of either. Best-effort: a failure here must
// never fail an otherwise valid authentication, so it is logged and dropped.
func (s *State) notePreviousSecretUsed(ctx context.Context, clientID string) {
	if s.OAuthClientWrites == nil {
		return
	}
	now := time.Now().UTC()
	if err := s.OAuthClientWrites.TouchPreviousSecretUsed(
		ctx, clientID, now, now.Add(-previousSecretTouchInterval),
	); err != nil {
		slog.Warn("could not record previous-secret use", "oauth_client_id", clientID, "err", err)
		return
	}
	slog.Info("client authenticated with its superseded secret",
		"oauth_client_id", clientID, "at", now)
}

// verifyClientSecret checks provided against the stored secretRef — either
// the current "hashed:v1:" keyed-hash form (MAC compare) or an older
// reversibly-encrypted one (decrypt then constant-time compare) — via
// encryption.Service.VerifySecret. Fails closed when no encryption service
// is configured. rehash reports whether secretRef should be rewritten to
// the hashed form under the current key; see acceptClientSecret.
func (s *State) verifyClientSecret(secretRef, provided string) (ok, rehash bool) {
	if s.Encryption == nil {
		return false, false
	}
	return s.Encryption.VerifySecret(secretRef, provided)
}

// basicAuthCreds decodes an HTTP Basic Authorization header
// (base64(client_id:client_secret)). Returns ok=false when the header is
// absent or not Basic.
func basicAuthCreds(r *http.Request) (id, secret string, ok bool) {
	h := r.Header.Get("Authorization")
	// RFC 7617: the auth-scheme token ("Basic") is case-insensitive.
	scheme, enc, found := strings.Cut(h, " ")
	if !found || !strings.EqualFold(scheme, "Basic") {
		return "", "", false
	}
	decoded, err := base64.StdEncoding.DecodeString(enc)
	if err != nil {
		return "", "", false
	}
	id, secret, found = strings.Cut(string(decoded), ":")
	if !found {
		return "", "", false
	}
	// RFC 6749 §2.3.1: the client_id and client_secret are
	// application/x-www-form-urlencoded before being joined and base64-encoded,
	// so each part must be URL-decoded. Compliant clients (openid-client, etc.)
	// encode reserved chars; without decoding, such secrets/ids never match.
	// Decode defensively: a malformed escape leaves the original untouched.
	if dec, derr := url.QueryUnescape(id); derr == nil {
		id = dec
	}
	if dec, derr := url.QueryUnescape(secret); derr == nil {
		secret = dec
	}
	return id, secret, true
}

// ─── client_credentials grant ───────────────────────────────────────────

func (s *State) handleClientCredentialsGrant(w http.ResponseWriter, r *http.Request, req tokenRequest) {
	if req.ClientID == "" {
		writeOAuthError(w, http.StatusBadRequest, "invalid_request", "Missing client_id")
		return
	}
	if req.ClientSecret == "" {
		writeOAuthError(w, http.StatusBadRequest, "invalid_request", "Missing client_secret")
		return
	}

	client, err := s.OAuthClients.FindByClientID(r.Context(), req.ClientID)
	if err != nil {
		writeOAuthError(w, http.StatusInternalServerError, "server_error", "")
		return
	}
	if client == nil {
		// No matching OAuth client. If client_id looks like a User principal's
		// own id, try the self-service developer credential path — client_id =
		// the principal's own id (tsid prefix prn_), client_secret = a
		// dedicated, rotatable secret set via the Developer Users page /
		// Profile (never the user's login password). Distinct prefixes
		// (oac_ vs prn_) mean the two client_id spaces never collide.
		if strings.HasPrefix(req.ClientID, tsid.Principal.Prefix()+"_") {
			s.handleDeveloperCredentialGrant(w, r, req)
			return
		}
		writeOAuthError(w, http.StatusUnauthorized, "invalid_client", "Invalid client credentials")
		return
	}
	if !client.Active {
		writeOAuthError(w, http.StatusUnauthorized, "invalid_client", "Invalid client credentials")
		return
	}
	if client.ClientType != auth.OAuthClientConfidential {
		writeOAuthError(w, http.StatusUnauthorized, "unauthorized_client",
			"Public clients cannot use client_credentials grant")
		return
	}
	if !grantAllowed(client, "client_credentials") {
		reason := "client_credentials grant not permitted for this client"
		s.recordAttempt(r, loginattempt.AttemptServiceAccountToken, loginattempt.OutcomeFailure, req.ClientID, nil, &reason)
		writeOAuthError(w, http.StatusUnauthorized, "unauthorized_client",
			"Client is not permitted to use the client_credentials grant type")
		return
	}
	if client.SecretRef == nil {
		writeOAuthError(w, http.StatusUnauthorized, "invalid_client", "Invalid client credentials")
		return
	}
	// Accepts a previous secret inside its rotation overlap — this is the
	// machine-to-machine grant, so it is the path a fleet mid-rollout uses.
	if !s.acceptClientSecret(r.Context(), client, req.ClientSecret) {
		reason := "Invalid client secret"
		s.recordAttempt(r, loginattempt.AttemptServiceAccountToken, loginattempt.OutcomeFailure, req.ClientID, nil, &reason)
		writeOAuthError(w, http.StatusUnauthorized, "invalid_client", "Invalid client credentials")
		return
	}

	if client.PrincipalID == nil {
		// A confidential client with no linked principal is a client-side
		// misconfiguration (RFC 6749 §5.2), not a server fault — 400
		// unauthorized_client, not 500.
		reason := "Client not properly configured (no linked principal)"
		s.recordAttempt(r, loginattempt.AttemptServiceAccountToken, loginattempt.OutcomeFailure, req.ClientID, nil, &reason)
		writeOAuthError(w, http.StatusBadRequest, "unauthorized_client", "Client is not configured for this grant")
		return
	}
	p, err := s.Principals.FindByID(r.Context(), ids.PrincipalID(*client.PrincipalID))
	if err != nil {
		writeOAuthError(w, http.StatusInternalServerError, "server_error", "")
		return
	}
	if p == nil {
		// Same client-side misconfiguration as above: the linked principal
		// doesn't exist (dangling reference), so the client is still not
		// configured for this grant — not a server fault.
		reason := "Client not properly configured (linked principal not found)"
		s.recordAttempt(r, loginattempt.AttemptServiceAccountToken, loginattempt.OutcomeFailure, req.ClientID, nil, &reason)
		writeOAuthError(w, http.StatusBadRequest, "unauthorized_client", "Client is not configured for this grant")
		return
	}
	if !p.Active {
		writeOAuthError(w, http.StatusUnauthorized, "invalid_client", "Service account is not active")
		return
	}

	s.mintClientCredentialsToken(w, r, p, req, client, loginattempt.AttemptServiceAccountToken,
		"the service account's granted permissions")
}

// developerRoleName is the seeded role (internal/platform/seed/roles.go)
// that gates the self-service developer client_credentials flow.
const developerRoleName = "platform:developer"

// handleDeveloperCredentialGrant is the principal-as-client_id branch of
// client_credentials: client_id is a USER principal's own id, client_secret
// is their dedicated developer secret (internal/platform/principal — set via
// SetDeveloperCredential). The developer role is re-verified live here (not
// just "does a secret exist") so revoking the role cuts off new tokens
// immediately, independent of whether the secret row still exists.
func (s *State) handleDeveloperCredentialGrant(w http.ResponseWriter, r *http.Request, req tokenRequest) {
	p, err := s.Principals.FindByID(r.Context(), ids.PrincipalID(req.ClientID))
	if err != nil {
		writeOAuthError(w, http.StatusInternalServerError, "server_error", "")
		return
	}
	if p == nil || !p.Active || p.Type != principal.TypeUser {
		writeOAuthError(w, http.StatusUnauthorized, "invalid_client", "Invalid client credentials")
		return
	}
	hasDeveloperRole := false
	for _, ra := range p.Roles {
		if ra.Role.String() == developerRoleName {
			hasDeveloperRole = true
			break
		}
	}
	if !hasDeveloperRole {
		writeOAuthError(w, http.StatusUnauthorized, "invalid_client", "Invalid client credentials")
		return
	}
	if p.UserIdentity == nil || p.UserIdentity.DevClientSecretRef == nil {
		writeOAuthError(w, http.StatusUnauthorized, "invalid_client", "Invalid client credentials")
		return
	}
	devOK, devRehash := s.verifyClientSecret(*p.UserIdentity.DevClientSecretRef, req.ClientSecret)
	if !devOK {
		reason := "Invalid developer client secret"
		s.recordAttempt(r, loginattempt.AttemptDeveloperToken, loginattempt.OutcomeFailure, req.ClientID, ids.StringPtr(&p.ID), &reason)
		writeOAuthError(w, http.StatusUnauthorized, "invalid_client", "Invalid client credentials")
		return
	}
	// The secret is right; an SSO-managed user must also still be signing in
	// through the identity provider (a disabled IdP account stops doing so).
	if s.refuseStaleSSODeveloper(w, r, p, req) {
		return
	}
	if devRehash {
		s.rewriteDevClientSecretRef(r.Context(), string(p.ID), req.ClientSecret)
	}

	// No OAuth client is in hand on the developer path (client_id is the
	// principal's own id): the platform default algorithm signs the token.
	s.mintClientCredentialsToken(w, r, p, req, nil, loginattempt.AttemptDeveloperToken,
		"your granted permissions")
}

// mintClientCredentialsToken is the scope-computation + JWT-mint + response
// tail shared by both client_credentials identity paths (OAuth client →
// SERVICE principal, and the developer-credential → USER principal) — the
// resulting AccessTokenClaims are structurally identical either way; only
// the principal loaded (and hence its type/roles/permissions) differs.
// deniedScopeSubject customises the invalid_scope message's tail
// ("the service account's granted permissions" vs "your granted permissions").
func (s *State) mintClientCredentialsToken(
	w http.ResponseWriter, r *http.Request,
	p *principal.Principal, req tokenRequest, client *auth.OAuthClient,
	attemptType loginattempt.AttemptType, deniedScopeSubject string,
) {
	res, oerr := s.requestedResource(r.Context(), req.Resources)
	if oerr != nil {
		oerr.write(w)
		return
	}
	if res != nil {
		s.mintClientCredentialsResourceToken(w, r, p, req, client, res, attemptType)
		return
	}
	granted, explicit, err := s.grantedScope(r.Context(), p, req.Scope)
	if err != nil {
		writeOAuthError(w, http.StatusInternalServerError, "server_error", "")
		return
	}
	if explicit && len(granted) == 0 {
		// The caller explicitly requested permission scopes but holds none of
		// them — a scope request can't escalate, so this is a client error.
		reason := "requested scope exceeds granted permissions"
		s.recordAttempt(r, attemptType, loginattempt.OutcomeFailure, req.ClientID, ids.StringPtr(&p.ID), &reason)
		writeOAuthError(w, http.StatusBadRequest, "invalid_scope",
			"Requested scope exceeds "+deniedScopeSubject)
		return
	}
	// Do not dump the principal's entire flattened permission ceiling into the
	// JWT scope claim when no permission scopes were requested: for a
	// super-admin that claim alone exceeds 15 KB and trips AWS ALB's 16 KB
	// header limit. The platform middleware and downstream apps derive
	// permissions from the roles claim when scope is omitted; explicit scope
	// requests (and single-app RFC 8707 resource tokens) still emit narrowed
	// scopes.
	if !explicit {
		granted = nil
	}
	accessToken, err := s.Auth.GenerateAccessTokenWithScopeAlg(p, granted, accessTokenAlgOf(client))
	if err != nil {
		if client != nil {
			logUnavailableAccessTokenAlg(r.Context(), err, client.ClientID, client.AccessTokenSignedResponseAlg)
		}
		writeOAuthError(w, http.StatusInternalServerError, "server_error", "")
		return
	}
	s.recordAttempt(r, attemptType, loginattempt.OutcomeSuccess, req.ClientID, ids.StringPtr(&p.ID), nil)
	// A service account just authenticated. (The developer-credential path
	// through here is a USER principal with no linked account, so this is a
	// no-op for it.) Best-effort — never fail a token on a bookkeeping write.
	if s.TouchServiceAccountUsed != nil && p.ServiceAccountID != nil {
		s.TouchServiceAccountUsed(r.Context(), *p.ServiceAccountID)
	}
	writeToken(w, TokenResponse{
		AccessToken: accessToken,
		TokenType:   "Bearer",
		ExpiresIn:   s.Auth.AccessTokenTTLSecs(),
		Scope:       scopeResponse(granted),
	})
}

// mintClientCredentialsResourceToken is the client_credentials tail for a
// token bound to a protected resource (docs/mcp-auth-spec.md section 3.3):
// narrowed to the resource's application, refused with invalid_scope when
// that leaves no permission.
func (s *State) mintClientCredentialsResourceToken(
	w http.ResponseWriter, r *http.Request,
	p *principal.Principal, req tokenRequest, client *auth.OAuthClient, res *oauthresource.Resource,
	attemptType loginattempt.AttemptType,
) {
	accessToken, granted, err := s.mintResourceToken(r.Context(), p, res, req.Scope, "", accessTokenAlgOf(client))
	if errors.Is(err, errEmptyGrant) {
		reason := "no permission of the resource's application is granted"
		s.recordAttempt(r, attemptType, loginattempt.OutcomeFailure, req.ClientID, ids.StringPtr(&p.ID), &reason)
		writeOAuthError(w, http.StatusBadRequest, "invalid_scope",
			"No permission of the resource's application is granted to this client")
		return
	}
	if err != nil {
		writeOAuthError(w, http.StatusInternalServerError, "server_error", "")
		return
	}
	s.recordAttempt(r, attemptType, loginattempt.OutcomeSuccess, req.ClientID, ids.StringPtr(&p.ID), nil)
	if s.TouchServiceAccountUsed != nil && p.ServiceAccountID != nil {
		s.TouchServiceAccountUsed(r.Context(), *p.ServiceAccountID)
	}
	writeToken(w, TokenResponse{
		AccessToken: accessToken,
		TokenType:   "Bearer",
		ExpiresIn:   s.Auth.AccessTokenTTLSecs(),
		Scope:       scopeResponse(granted),
	})
}

// ─── authorization_code grant ───────────────────────────────────────────

func (s *State) handleAuthorizationCodeGrant(w http.ResponseWriter, r *http.Request, req tokenRequest, client *auth.OAuthClient) {
	if req.Code == "" {
		writeOAuthError(w, http.StatusBadRequest, "invalid_request", "Missing 'code' parameter")
		return
	}

	// Atomically consume the code (single-use enforcement).
	code, err := s.AuthCodes.FindAndConsume(r.Context(), req.Code)
	if err != nil {
		writeOAuthError(w, http.StatusInternalServerError, "server_error", "")
		return
	}
	if code == nil {
		writeOAuthError(w, http.StatusBadRequest, "invalid_grant", "Invalid or expired authorization code")
		return
	}
	if code.IsExpired() {
		writeOAuthError(w, http.StatusBadRequest, "invalid_grant", "Authorization code has expired")
		return
	}
	// Bind the code to the AUTHENTICATED client identity (resolved from
	// Basic auth or body by authenticateClient), not the body client_id: a
	// different valid client could otherwise authenticate as itself while
	// echoing the victim's client_id in the body and redeem a code that was
	// never issued to it. (handleTokenEndpoint guarantees client != nil for
	// this grant; the nil check is belt-and-braces.)
	if client == nil || client.ClientID != string(code.ClientID) {
		writeOAuthError(w, http.StatusBadRequest, "invalid_grant", "Client ID mismatch")
		return
	}
	if req.RedirectURI != code.RedirectURI {
		writeOAuthError(w, http.StatusBadRequest, "invalid_grant", "Redirect URI mismatch")
		return
	}

	if code.CodeChallenge != nil {
		if errResp := verifyPKCE(*code.CodeChallenge, code.CodeChallengeMethod, req.CodeVerifier); errResp != nil {
			errResp.write(w)
			return
		}
	}

	// Portal-plane subject (docs/portal-identity-plan.md Phase 2.5 v2): the
	// code was minted by a /portal/authorize flow for a portal identity, not
	// a principal. Same machinery, separate population: identity-only access
	// token, id_token from the portal identity (empty roles), and NO refresh
	// token — the portal app's own session is the session.
	if strings.HasPrefix(code.PrincipalID, portalSubjectPrefix) {
		s.redeemPortalCode(w, r, code, client)
		return
	}

	p, err := s.Principals.FindByID(r.Context(), ids.PrincipalID(code.PrincipalID))
	if err != nil {
		writeOAuthError(w, http.StatusInternalServerError, "server_error", "")
		return
	}
	if p == nil {
		writeOAuthError(w, http.StatusBadRequest, "invalid_grant", "Principal not found")
		return
	}
	// A code outlives the sign-in that earned it by minutes; an account
	// deactivated in between must not turn it into tokens (the refresh grant
	// below makes the same check).
	if !p.Active {
		writeOAuthError(w, http.StatusBadRequest, "invalid_grant", "Account is not active")
		return
	}

	scope := ""
	if code.Scope != nil {
		scope = *code.Scope
	}

	// A code issued for a protected resource redeems only for it (RFC 8707,
	// docs/mcp-auth-spec.md section 3.2).
	res, oerr := s.boundResource(r.Context(), code.Resource, req.Resources)
	if oerr != nil {
		oerr.write(w)
		return
	}

	// Prepare any offline_access refresh token in memory first so its
	// token_family id is available to bind an opaque access token (fcdev-cli)
	// for cascade revocation on logout / reuse detection. The row is inserted
	// only after access-token validation/minting succeeds.
	var refreshRaw string
	var refreshEntity *grantstore.RefreshToken
	tokenFamily := ""
	if scopeHas(scope, "offline_access") {
		raw, entity, err := grantstore.GenerateTokenPair(string(p.ID))
		if err != nil {
			writeOAuthError(w, http.StatusInternalServerError, "server_error", "")
			return
		}
		cid := string(code.ClientID)
		entity.OAuthClientID = &cid
		entity.Scopes = strings.Fields(scope)
		// Root a rotation family on this first token so every later rotation
		// can be traced to it and the whole family revoked if a rotated-out
		// token is ever replayed (reuse detection in handleRefreshTokenGrant).
		fam := entity.ID
		entity.TokenFamily = &fam
		// The fcdev CLI client has its own absolute lifetime. Rotate copies
		// ExpiresAt forward unchanged, so setting it here fixes the family's
		// deadline for good.
		if client.ClientID == auth.FcdevCLIClientID {
			entity.ExpiresAt = entity.CreatedAt.Add(s.fcdevRefreshTTL())
		}
		// Carry the sign-in time onto the family so a refreshed id_token's
		// auth_time still points at the original authentication.
		entity.AuthTime = code.AuthTime
		entity.Resource = code.Resource
		refreshRaw = raw
		refreshEntity = entity
		tokenFamily = fam
	}

	// Interactive logins receive an IDENTITY access token by default: no
	// roles, scope, or permissions, and rejected by the platform API
	// middleware — the relying party authenticates the user from the
	// id_token and runs its own session. A trusted first-party client
	// flagged apiAccess instead receives an authority-bearing token whose
	// roles/scope/applications are narrowed to the client's own
	// application(s) — see mintInteractiveAccessToken. A code for a
	// resource yields a token for that resource alone, narrowed to its
	// application (mintResourceToken).
	var accessToken string
	responseScope := code.Scope
	if res != nil {
		var granted []string
		accessToken, granted, err = s.mintResourceToken(r.Context(), p, res, scope, client.ClientID, accessTokenAlgOf(client))
		if errors.Is(err, errEmptyGrant) {
			writeOAuthError(w, http.StatusBadRequest, "invalid_grant", "No permission of the resource's application is granted")
			return
		}
		responseScope = resourceScopeResponse(scope, granted)
	} else {
		accessToken, err = s.mintInteractiveAccessTokenWithFamily(r.Context(), p, client, scope, tokenFamily)
		if errors.Is(err, errEmptyGrant) {
			writeOAuthError(w, http.StatusBadRequest, "invalid_scope", "Requested scope exceeds your granted permissions")
			return
		}
	}
	if err != nil {
		writeOAuthError(w, http.StatusInternalServerError, "server_error", "")
		return
	}

	var idToken *string
	if scopeHas(scope, "openid") {
		t, err := s.mintIDToken(r.Context(), p, string(code.ClientID), client, code.Nonce, code.AuthTime)
		if err != nil {
			writeOAuthError(w, http.StatusInternalServerError, "server_error", "")
			return
		}
		idToken = &t
	}

	var refreshToken *string
	var refreshExpiresIn *int64
	if refreshEntity != nil {
		if err := s.RefreshTokens.Insert(r.Context(), refreshEntity); err != nil {
			writeOAuthError(w, http.StatusInternalServerError, "server_error", "")
			return
		}
		refreshToken = &refreshRaw
		refreshExpiresIn = secsUntil(refreshEntity.ExpiresAt)
	}

	writeToken(w, TokenResponse{
		AccessToken:      accessToken,
		TokenType:        "Bearer",
		ExpiresIn:        s.Auth.AccessTokenTTLSecs(),
		RefreshToken:     refreshToken,
		RefreshExpiresIn: refreshExpiresIn,
		IDToken:          idToken,
		Scope:            responseScope,
	})
}

// secsUntil is the whole seconds from now until t, floored at zero.
func secsUntil(t time.Time) *int64 {
	n := max(int64(time.Until(t).Seconds()), 0)
	return &n
}

// fcdevRefreshTTL is the configured absolute refresh lifetime of the fcdev
// CLI client, defaulting when unset.
func (s *State) fcdevRefreshTTL() time.Duration {
	if s.FcdevRefreshTTL > 0 {
		return s.FcdevRefreshTTL
	}
	return auth.DefaultFcdevCLIRefreshTTL
}

// ─── refresh_token grant ────────────────────────────────────────────────

func (s *State) handleRefreshTokenGrant(w http.ResponseWriter, r *http.Request, req tokenRequest, authenticatedClient *auth.OAuthClient) {
	if req.RefreshToken == "" {
		writeOAuthError(w, http.StatusBadRequest, "invalid_request", "Missing refresh_token parameter")
		return
	}

	// Shared rotation core (grantstore.Rotate): BCP reuse detection, revoke-
	// before-reissue, scope/client/family lineage, replaced-by linking. The
	// client-binding check runs as the authorize hook so a binding failure
	// rotates nothing.
	errClientBinding := errors.New("client binding mismatch")
	var resourceRefusal *oauthError
	errResource := errors.New("resource mismatch")
	res, err := grantstore.Rotate(r.Context(), s.RefreshTokens, req.RefreshToken,
		func(stored *grantstore.RefreshToken) error {
			// A family is bound to its resource for life (RFC 8707,
			// docs/mcp-auth-spec.md section 3.4): checked before the rotation,
			// so a refused request consumes nothing.
			if oerr := checkBoundResource(s, stored.Resource, req.Resources); oerr != nil {
				resourceRefusal = oerr
				return errResource
			}
			// A token issued to a client may only be refreshed by that client.
			if stored.OAuthClientID != nil {
				var requesting string
				if authenticatedClient != nil {
					requesting = authenticatedClient.ClientID
				}
				if requesting != *stored.OAuthClientID {
					return errClientBinding
				}
			}
			return nil
		})
	// RFC 6749 §5.2: every token-endpoint error is 400 except invalid_client
	// (which MAY be 401). invalid_grant is therefore a 400 — matching what the
	// authorization_code grant already returns for the same error code.
	if errors.Is(err, errClientBinding) {
		writeOAuthError(w, http.StatusBadRequest, "invalid_grant", "Token was not issued to this client")
		return
	}
	if errors.Is(err, errResource) {
		resourceRefusal.write(w)
		return
	}
	if err != nil {
		writeOAuthError(w, http.StatusInternalServerError, "server_error", "")
		return
	}
	if res.RevokedFamily != "" && s.AccessTokens != nil {
		// BCP §4.14.2 reuse detection revoked the refresh family; cut off all
		// opaque access tokens belonging to that family immediately too.
		_, _ = s.AccessTokens.RevokeByFamily(r.Context(), res.RevokedFamily)
	}
	if res.Stored == nil {
		writeOAuthError(w, http.StatusBadRequest, "invalid_grant", "Invalid or expired refresh token")
		return
	}
	stored := res.Stored

	p, err := s.Principals.FindByID(r.Context(), ids.PrincipalID(stored.PrincipalID))
	if err != nil {
		writeOAuthError(w, http.StatusInternalServerError, "server_error", "")
		return
	}
	if p == nil {
		writeOAuthError(w, http.StatusBadRequest, "invalid_grant", "Principal not found")
		return
	}
	if !p.Active {
		writeOAuthError(w, http.StatusBadRequest, "invalid_grant", "Account is not active")
		return
	}

	// A refresh token is only ever issued to an interactive login (the
	// client_credentials grant mints none), so the refreshed access token
	// follows the same rule as the original: identity-only by default,
	// authority-bearing (narrowed) for an apiAccess client — re-derived
	// from the CURRENT principal, so role changes take effect on refresh.
	refreshClient := authenticatedClient
	if refreshClient == nil && stored.OAuthClientID != nil {
		if c, cerr := s.findClient(r.Context(), *stored.OAuthClientID); cerr == nil {
			refreshClient = c
		}
	}
	// A family bound to a resource re-mints for that resource from the
	// CURRENT roles (a role removed since is a permission gone now).
	resource, oerr := s.boundResource(r.Context(), stored.Resource, nil)
	if oerr != nil {
		oerr.write(w)
		return
	}
	var accessToken string
	var resourceScope *string
	if resource != nil {
		azp := ""
		if stored.OAuthClientID != nil {
			azp = *stored.OAuthClientID
		}
		var granted []string
		accessToken, granted, err = s.mintResourceToken(r.Context(), p, resource, strings.Join(stored.Scopes, " "), azp, accessTokenAlgOf(refreshClient))
		if errors.Is(err, errEmptyGrant) {
			writeOAuthError(w, http.StatusBadRequest, "invalid_grant", "No permission of the resource's application is granted")
			return
		}
		resourceScope = resourceScopeResponse(strings.Join(stored.Scopes, " "), granted)
	} else {
		family := ""
		if res.New != nil && res.New.TokenFamily != nil {
			family = *res.New.TokenFamily
		}
		accessToken, err = s.mintInteractiveAccessTokenWithFamily(r.Context(), p, refreshClient, strings.Join(stored.Scopes, " "), family)
		if errors.Is(err, errEmptyGrant) {
			writeOAuthError(w, http.StatusBadRequest, "invalid_grant", "Requested scope exceeds your granted permissions")
			return
		}
	}
	if err != nil {
		writeOAuthError(w, http.StatusInternalServerError, "server_error", "")
		return
	}

	// ID token only when the original scope had openid AND we have a real
	// client_id for the audience. Non-fatal on failure.
	var idToken *string
	if scopesContain(stored.Scopes, "openid") && stored.OAuthClientID != nil {
		if t, err := s.mintIDToken(r.Context(), p, *stored.OAuthClientID, authenticatedClient, nil, stored.AuthTime); err == nil {
			idToken = &t
		}
	}

	// The rotated refresh token (scopes + client binding + family preserved,
	// replaced-by link recorded) was issued inside grantstore.Rotate.
	var scope *string
	if len(stored.Scopes) > 0 {
		j := strings.Join(stored.Scopes, " ")
		scope = &j
	}
	if resource != nil {
		scope = resourceScope
	}

	writeToken(w, TokenResponse{
		AccessToken:      accessToken,
		TokenType:        "Bearer",
		ExpiresIn:        s.Auth.AccessTokenTTLSecs(),
		RefreshToken:     &res.NewRaw,
		RefreshExpiresIn: secsUntil(res.New.ExpiresAt),
		IDToken:          idToken,
		Scope:            scope,
	})
}

// ─── PKCE ────────────────────────────────────────────────────────────────

// verifyPKCE validates code_verifier against the stored challenge. S256 only:
// /oauth/authorize and the portal authorize refuse any other
// code_challenge_method (discovery advertises S256 alone), so a stored
// "plain" — or any other method — is refused here too rather than honoured
// as a raw string compare.
func verifyPKCE(challenge string, method *string, verifier string) *oauthError {
	if verifier == "" {
		return newOAuthError(http.StatusBadRequest, "invalid_grant", "Missing code_verifier")
	}
	if len(verifier) < 43 || len(verifier) > 128 {
		return newOAuthError(http.StatusBadRequest, "invalid_grant", "code_verifier must be 43-128 characters")
	}
	for i := 0; i < len(verifier); i++ {
		if !isUnreserved(verifier[i]) {
			return newOAuthError(http.StatusBadRequest, "invalid_grant", "code_verifier contains invalid characters")
		}
	}
	// Authorize persists an explicit method (an absent one is stored as S256,
	// never RFC 7636's "plain" default), so a real code always carries S256
	// here. An absent method on a stored code only guards malformed/corrupt
	// input and gets the S256 interpretation.
	if method != nil && *method != "" && *method != "S256" {
		return newOAuthError(http.StatusBadRequest, "invalid_grant", "Unsupported code_challenge_method (only S256 is accepted)")
	}
	sum := sha256.Sum256([]byte(verifier))
	computed := base64.RawURLEncoding.EncodeToString(sum[:])
	// Constant-time compare: don't leak match-prefix timing.
	if subtle.ConstantTimeCompare([]byte(computed), []byte(challenge)) != 1 {
		return newOAuthError(http.StatusBadRequest, "invalid_grant", "Invalid code_verifier")
	}
	return nil
}

func isUnreserved(b byte) bool {
	switch {
	case b >= 'A' && b <= 'Z', b >= 'a' && b <= 'z', b >= '0' && b <= '9':
		return true
	case b == '-' || b == '.' || b == '_' || b == '~':
		return true
	default:
		return false
	}
}

// ─── helpers ─────────────────────────────────────────────────────────────

// grantAllowed reports whether the client's registered grant-type
// allowlist (oauth_client_grant_types, managed via the admin API) permits
// the given grant. An empty allowlist means the client never declared one
// — e.g. registered before grant-type enforcement existed — and is treated
// as unrestricted so those clients keep working; a non-empty list is
// enforced strictly. Shared by /oauth/authorize (authorization_code) and
// /oauth/token (all grants).
func grantAllowed(client *auth.OAuthClient, grant string) bool {
	if client == nil || len(client.GrantTypes) == 0 {
		return true
	}
	return slices.Contains(client.GrantTypes, grant)
}

// oidcReservedScopes are OAuth/OIDC flow scopes that are NOT authorization
// permissions. They drive separate behaviour (openid → id_token,
// offline_access → refresh_token) and are excluded from permission-scope
// narrowing so a login requesting only "openid profile" isn't mistaken for a
// permission request that intersects the ceiling to nothing.
var oidcReservedScopes = map[string]struct{}{
	"openid": {}, "profile": {}, "email": {}, "address": {}, "phone": {}, "offline_access": {},
}

// grantedScope computes the permission set to embed in a minted access token's
// "scope" claim: the principal's full permission ceiling (flattened from its
// roles), optionally narrowed to the intersection with the requested
// permission scopes.
//
//   - no permission scopes requested (OIDC flow scopes aside) → the full
//     ceiling, the conventional client_credentials / login default.
//   - permission scopes requested → only those the ceiling authorises;
//     requests for permissions the principal lacks are silently dropped, so a
//     scope request can never escalate beyond the principal's roles. This
//     holds at every tier: an anchor principal's scope claim is bounded by
//     the permissions its roles actually grant, so the claim always describes
//     real authority rather than whatever was asked for — the same rule the
//     platform's own permission gates apply (auth.requirePermission checks
//     permissions only; anchor tier is reach across clients, not authority).
//     explicit reports whether any permission scopes were requested, so
//     callers can reject an empty intersection with invalid_scope.
//
// Returns (nil, false, nil) when scope support is unwired (FlattenPermissions
// nil): callers then mint with no scope claim (legacy behaviour, permissions
// derived downstream from roles).
func (s *State) grantedScope(ctx context.Context, p *principal.Principal, requested string) (granted []string, explicit bool, err error) {
	if s.FlattenPermissions == nil {
		return nil, false, nil
	}
	ceiling, err := s.FlattenPermissions(ctx, roleNamesOf(p))
	if err != nil {
		return nil, false, err
	}
	var reqPerms []string
	for f := range strings.FieldsSeq(requested) {
		if _, reserved := oidcReservedScopes[f]; reserved {
			continue
		}
		reqPerms = append(reqPerms, f)
	}
	if len(reqPerms) == 0 {
		return ceiling, false, nil
	}
	granted = make([]string, 0, len(reqPerms))
	for _, r := range reqPerms {
		if sharedauth.Grants(ceiling, r) {
			granted = append(granted, r)
		}
	}
	return granted, true, nil
}

// mintIDToken issues an OIDC ID token addressed to clientIDForAud, confined to
// what the relying party is entitled to know.
//
// The ID token is an assertion TO the application about its own user: it says
// what that user holds inside the application's walls, and must not describe
// anything outside them. So for an app-scoped client (ApplicationIDs
// configured) both authority claims are narrowed to that client's
// application(s):
//
//   - roles: only those bound to the client's applications (needs
//     FilterRolesForApplications wired; without it the full list is kept,
//     preserving previous behaviour rather than failing closed).
//   - applications / all_applications: the user's accessible applications
//     INTERSECTED with the client's, all-applications forced off — the same
//     confinement mintInteractiveAccessToken applies, via the same helper.
//     This needs no role resolution, so it holds whether or not the filter is
//     wired.
//
// A client with no ApplicationIDs (the default, unrestricted case) gets the
// principal's full, unfiltered claims.
//
// The token is signed with the client's id_token_signed_response_alg (RS256
// when unset). A client set to an algorithm this server has no key for gets
// an error, not a silent RS256 token (see authservice.ErrSigningAlgUnavailable).
func (s *State) mintIDToken(ctx context.Context, p *principal.Principal, clientIDForAud string, client *auth.OAuthClient, nonce *string, authTime time.Time) (string, error) {
	alg := idTokenAlgOf(client)
	tok, err := s.mintIDTokenWith(ctx, p, clientIDForAud, client, nonce, authTime, alg)
	logUnavailableIDTokenAlg(ctx, err, clientIDForAud, alg)
	return tok, err
}

func (s *State) mintIDTokenWith(ctx context.Context, p *principal.Principal, clientIDForAud string, client *auth.OAuthClient, nonce *string, authTime time.Time, alg string) (string, error) {
	if client == nil || len(client.ApplicationIDs) == 0 {
		return s.Auth.GenerateIDTokenWithRoles(p, clientIDForAud, nonce, roleNamesOf(p), authTime, alg)
	}

	scoped, roles, err := s.confineToClient(ctx, p, client)
	if err != nil {
		return "", err
	}
	return s.Auth.GenerateIDTokenWithRoles(scoped, clientIDForAud, nonce, roles, authTime, alg)
}

// idTokenAlgOf is the client's chosen ID-token signing algorithm ("" = default).
func idTokenAlgOf(client *auth.OAuthClient) string {
	if client == nil {
		return ""
	}
	return client.IDTokenSignedResponseAlg
}

// accessTokenAlgOf is the client's chosen access-token signing algorithm
// ("" = the platform default).
func accessTokenAlgOf(client *auth.OAuthClient) string {
	if client == nil {
		return ""
	}
	return client.AccessTokenSignedResponseAlg
}

// logUnavailableAccessTokenAlg names the cause of the server_error a client
// gets when it is set to an access-token algorithm this server holds no key for.
func logUnavailableAccessTokenAlg(ctx context.Context, err error, clientID, alg string) {
	if errors.Is(err, authservice.ErrSigningAlgUnavailable) {
		slog.ErrorContext(ctx, "access token not issued: the client's access_token_signed_response_alg has no signing key on this server (configure an ML-DSA signing key, or set the client back to the platform default)",
			"client_id", clientID, "alg", alg)
	}
}

// logUnavailableIDTokenAlg names the cause of the server_error a client gets
// when it is set to an ID-token algorithm this server holds no key for.
func logUnavailableIDTokenAlg(ctx context.Context, err error, clientID, alg string) {
	if errors.Is(err, authservice.ErrSigningAlgUnavailable) {
		slog.ErrorContext(ctx, "ID token not issued: the client's id_token_signed_response_alg has no signing key on this server (configure FLOWCATALYST_JWT_MLDSA_PRIVATE_KEY, or set the client back to RS256)",
			"client_id", clientID, "alg", alg)
	}
}

// confineToClient returns the principal as an app-scoped client is entitled to
// see it: a copy whose application access is intersected with the client's
// (all-applications forced off), plus the role list narrowed to the client's
// applications. The caller must have established that client is app-scoped.
//
// The single definition of "what this relying party may know about its user",
// shared by the id_token mint and /oauth/userinfo so the two cannot drift.
// Role narrowing needs role→application resolution and keeps the full list
// when that is unwired; application confinement is set arithmetic and always
// applies.
func (s *State) confineToClient(ctx context.Context, p *principal.Principal, client *auth.OAuthClient) (*principal.Principal, []string, error) {
	// Shallow copy: only the application-scope fields are replaced, and the
	// synthetic value never reaches the principal store.
	scoped := *p
	scoped.AllApplications = false
	scoped.AccessibleApplicationIDs = ids.Typed[ids.ApplicationID](intersectApps(p, client.ApplicationIDs))

	roles := roleNamesOf(p)
	if s.FilterRolesForApplications != nil {
		filtered, err := s.FilterRolesForApplications(ctx, roles, client.ApplicationIDs)
		if err != nil {
			return nil, nil, err
		}
		roles = filtered
	}
	return &scoped, roles, nil
}

// roleNamesOf extracts a principal's assigned role names.
func roleNamesOf(p *principal.Principal) []string {
	out := make([]string, 0, len(p.Roles))
	for _, ra := range p.Roles {
		out = append(out, ra.Role.String())
	}
	return out
}

// scopeResponse renders a granted permission set as the optional response
// `scope` field, nil when empty.
func scopeResponse(granted []string) *string {
	if len(granted) == 0 {
		return nil
	}
	j := strings.Join(granted, " ")
	return &j
}

func scopeHas(scope, want string) bool { return scopesContain(strings.Fields(scope), want) }

func scopesContain(scopes []string, want string) bool {
	return slices.Contains(scopes, want)
}

// oauthError is an RFC-6749 error body plus its HTTP status.
type oauthError struct {
	status      int
	Code        string  `json:"error"`
	Description *string `json:"error_description,omitempty"`
}

func newOAuthError(status int, code, description string) *oauthError {
	e := &oauthError{status: status, Code: code}
	if description != "" {
		e.Description = &description
	}
	return e
}

func (e *oauthError) write(w http.ResponseWriter) {
	writeOAuthError(w, e.status, e.Code, derefOr(e.Description, ""))
}

// writeOAuthRateLimited emits a 429 in the RFC-6749 error shape the token
// endpoint uses ({"error":"rate_limit_exceeded", "error_description":...})
// with a Retry-After header — distinct from the platform {"error":"TOO_MANY_REQUESTS"}
// envelope used by non-OAuth endpoints.
func writeOAuthRateLimited(w http.ResponseWriter, retryAfterSecs uint32, description string) {
	if retryAfterSecs < 1 {
		retryAfterSecs = 1
	}
	w.Header().Set("Retry-After", strconv.FormatUint(uint64(retryAfterSecs), 10))
	writeOAuthError(w, http.StatusTooManyRequests, "rate_limit_exceeded", description)
}

func writeOAuthError(w http.ResponseWriter, status int, code, description string) {
	body := map[string]any{"error": code}
	if description != "" {
		body["error_description"] = description
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Pragma", "no-cache")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

func writeToken(w http.ResponseWriter, resp TokenResponse) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Pragma", "no-cache")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(resp)
}

func derefOr(s *string, def string) string {
	if s == nil {
		return def
	}
	return *s
}
