package bridge

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/flowcatalyst/flowcatalyst-go/internal/ids"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/auth"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/auth/oauthapi"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/client"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/emaildomainmapping"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/identityprovider"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/loginattempt"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/portalauth"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/portalidentity"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/principal"
	principalops "github.com/flowcatalyst/flowcatalyst-go/internal/platform/principal/operations"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/role"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/httperror"
	platformmw "github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/middleware"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/ratelimit"
	"github.com/flowcatalyst/go-sdk/usecase"
	"github.com/flowcatalyst/go-sdk/usecaseop"
	"github.com/flowcatalyst/go-sdk/usecasepgx"
)

// LoginEndpoint serves the OIDC bridge HTTP surface:
//
//	GET  /auth/oidc/login
//	GET  /auth/oidc/callback
//
// The `/auth/oidc/*` paths are the wire contract the frontend and
// SDK clients are built against.
//
// /auth/check-domain is owned by the login package, not the bridge —
// it does the email-domain-mapping lookup and only needs the bridge for
// the redirect URL it returns.
//
// The handlers do the redirect-and-exchange dance; the per-request
// session-cookie write (and any consent UI) is owned by the
// SessionWriter callback the platform server installs.
type LoginEndpoint struct {
	bridge       *Bridge
	states       *LoginStateRepo
	principals   *principal.Repository
	mappings     *emaildomainmapping.Repository
	roles        *role.Repository
	idpMappings  *auth.IdpRoleMappingRepo
	uow          *usecasepgx.UnitOfWork
	oauthClients *auth.OAuthClientRepo

	// SessionWriter is called after the callback exchange completes
	// successfully. It receives the resolved principal ID + the
	// redirect-back URL the front-channel should land on next, and must
	// either set a session cookie + redirect, or render a server-rendered
	// response. The default implementation just emits a 200 with the
	// principal ID — replace at startup.
	SessionWriter func(w http.ResponseWriter, r *http.Request, principalID string, returnURL string)

	// OnSignOut, when set, is called with the request of every RP-initiated logout (before the
	// cookie is cleared), so the push gateway can end the signed-out principal's streams.
	OnSignOut func(r *http.Request)
	// SessionEnder, when set, ends the server-side session behind the cookie on
	// every RP-initiated logout (after OnSignOut, before the cookies are cleared).
	SessionEnder platformmw.SessionEnder

	// ExternalBaseURL, when set (wire.go supplies the configured public
	// base), pins the OIDC callback URL the IdP redirects to. Without it
	// the URL falls back to being derived from X-Forwarded-Proto/Host —
	// forwardable, client-controllable headers that don't belong in a
	// security-relevant URL. Set at startup alongside SessionWriter.
	ExternalBaseURL string

	// CookieSecure mirrors the flag the SessionWriter sets on the session
	// cookie. The logout clear must carry the same attributes as the set —
	// some browsers treat a Secure and a non-Secure cookie of the same name
	// as distinct, leaving the real session cookie standing after "logout".
	CookieSecure bool

	// RejectUnverifiedEmail refuses an SSO login when the IdP explicitly sends
	// email_verified=false. An absent claim is always accepted (many IdPs omit
	// it). Off by default (FC_OIDC_REJECT_UNVERIFIED_EMAIL).
	RejectUnverifiedEmail bool

	// LoginAttempts records USER_LOGIN outcomes for the OIDC callback
	// (docs/spec/sso-login-attempts.md): one row per accepted or refused
	// identity the IdP sent us, employee-plane only — a login state that
	// routes to the portal sink (handlePortalCallback) writes no row at
	// all, success or failure. Optional; nil disables recording (the
	// callback behaves exactly as before this field existed).
	LoginAttempts *loginattempt.Repository

	// Portal wires the PORTAL-plane SSO reuse of this bridge
	// (docs/portal-identity-plan.md Phase 2.5 v2): /portal/auth/oidc/login
	// starts a handshake whose state carries PortalClientID; the shared
	// callback then routes into the portal sink (JIT portal identity + code
	// issuance, no fc_session). Optional — nil disables the portal routes
	// and the callback refuses portal-flagged states (fail closed).
	Portal *PortalBridge
}

// PortalBridge bundles the portal plane's deps for the bridge's SSO reuse.
type PortalBridge struct {
	Flows      *portalauth.FlowRepo
	Identities *portalidentity.Repository
	Clients    *client.Repository
	// Apps resolves the portal app an OAuth client fronts: a login through
	// an app-linked client needs the identity to hold that app's grant (a
	// first SSO login JIT-grants it).
	Apps *portalidentity.AppRepository
	// IssueCode is portalauth.State.IssueCode — mints the chained
	// authorization code with a portal-identity subject.
	IssueCode func(r *http.Request, flow *portalauth.LoginFlow, subjectID string) (string, error)
	// Issuer is sent as iss on the error redirects to a portal app (RFC 9207);
	// IssueCode adds it to a code's redirect.
	Issuer string
}

// NewLoginEndpoint wires the bridge HTTP handlers. The mappings repo
// and UoW power the auto-provisioning path in handleCallback — when a
// successful OIDC handshake yields an email that doesn't match a
// FlowCatalyst principal, the bridge creates one using the scope and
// primary-client-id carried by the matching email-domain mapping. The
// idpMappings repo + roles repo power the IDP role-sync that runs on
// every callback (both new and existing users) when the identity provider
// has sync_roles_from_idp enabled: the roles claim is translated through
// oauth_idp_role_mappings, filtered through the provider's allowed_role_ids
// (role TSIDs, resolved to names), and applied with source=IDP_SYNC so
// admin-assigned roles aren't trampled.
func NewLoginEndpoint(
	b *Bridge,
	states *LoginStateRepo,
	principals *principal.Repository,
	mappings *emaildomainmapping.Repository,
	roles *role.Repository,
	idpMappings *auth.IdpRoleMappingRepo,
	uow *usecasepgx.UnitOfWork,
	oauthClients *auth.OAuthClientRepo,
) *LoginEndpoint {
	return &LoginEndpoint{
		bridge:       b,
		states:       states,
		principals:   principals,
		mappings:     mappings,
		roles:        roles,
		idpMappings:  idpMappings,
		uow:          uow,
		oauthClients: oauthClients,
		SessionWriter: func(w http.ResponseWriter, _ *http.Request, principalID string, returnURL string) {
			if returnURL != "" {
				http.Redirect(w, nil, returnURL, http.StatusFound)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]string{"principalId": principalID})
		},
	}
}

// RegisterRoutes mounts the OIDC bridge endpoints. /auth/check-domain
// is intentionally NOT registered here — the login package owns that
// path and uses identity_provider / email_domain_mapping to compute
// the redirect URL the SPA follows back into this bridge.
func (e *LoginEndpoint) RegisterRoutes(r chi.Router) {
	r.Get("/auth/oidc/login", e.handleLogin)
	r.Get("/auth/oidc/callback", e.handleCallback)
	r.Get("/auth/oidc/session/end", e.handleSessionEnd)
}

// handleSessionEnd implements OIDC RP-Initiated Logout 1.0. It always clears
// the fc_session cookie, and when a post_logout_redirect_uri is supplied it
// verifies the URI is registered for the requesting client before redirecting.
// The client is identified via the `aud` claim of id_token_hint, or via an
// explicit client_id parameter (the spec-sanctioned alternative) when no hint
// is sent. The registered whitelist — matched by MatchRedirectURI,
// which is URL-component-aware and blocks host-confusion — is the security
// boundary (not the token signature, which is intentionally not verified), so a
// URI we cannot tie to a client's whitelist is refused rather than redirected
// to (CWE-601 open-redirect defence).
func (e *LoginEndpoint) handleSessionEnd(w http.ResponseWriter, r *http.Request) {
	if e.OnSignOut != nil {
		e.OnSignOut(r)
	}
	// End the session on the server before the browser's copy is cleared.
	platformmw.EndRequestSessions(r, e.SessionEnder)
	// Always clear the session cookie — with the same attributes the
	// SessionWriter set it with (notably Secure), or the clear may not
	// match the original cookie.
	platformmw.ExpireSessionCookies(w, e.CookieSecure)

	q := r.URL.Query()
	redirectURI := q.Get("post_logout_redirect_uri")
	idTokenHint := q.Get("id_token_hint")
	clientIDParam := q.Get("client_id")
	state := q.Get("state")

	// No redirect requested — session ended.
	if redirectURI == "" {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(map[string]string{"message": "Session ended"})
		return
	}

	reject := func(reason string) {
		slog.Warn("rejected post_logout_redirect_uri", "redirect_uri", redirectURI, "reason", reason)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(map[string]string{
			"error":             "invalid_request",
			"error_description": "Invalid post_logout_redirect_uri: " + reason,
		})
	}

	// Identify the requesting client to scope the post_logout_redirect_uri
	// whitelist check. Prefer the id_token_hint's aud (OIDC RP-Initiated
	// Logout), and accept an explicit client_id as the spec-sanctioned
	// alternative when no hint is supplied. The registered whitelist — not the
	// hint — is the security boundary, and the hint is not signature-verified,
	// so either identifier is equally acceptable here.
	clientID := ""
	if idTokenHint != "" {
		clientID = extractAudFromIDTokenHint(idTokenHint)
	}
	if clientID == "" {
		clientID = clientIDParam
	}
	if clientID == "" {
		reject("id_token_hint or client_id is required to verify post_logout_redirect_uri")
		return
	}
	client, err := e.oauthClients.FindByClientID(r.Context(), clientID)
	if err != nil {
		reject("internal error verifying client")
		return
	}
	if client == nil {
		reject("id_token_hint audience does not match any registered client")
		return
	}
	if !oauthapi.MatchRedirectURI(redirectURI, client.PostLogoutRedirectURIs) {
		reject("not in the client's registered post_logout_redirect_uris")
		return
	}

	target := redirectURI
	if state != "" {
		sep := "?"
		if strings.Contains(target, "?") {
			sep = "&"
		}
		target += sep + "state=" + url.QueryEscape(state)
	}
	http.Redirect(w, r, target, http.StatusSeeOther) //nolint:gosec // G710: post-login redirect to the validated redirect target
}

// extractAudFromIDTokenHint pulls the `aud` (client_id) claim from an
// id_token_hint WITHOUT verifying its signature — the registered
// post_logout_redirect_uris whitelist is the security boundary, not the
// hint. Returns "" on any structural malformation. `aud` may be a string or an array of
// strings (OIDC Core §2); for an array the first entry is used.
func extractAudFromIDTokenHint(token string) string {
	parts := strings.Split(token, ".")
	if len(parts) < 2 {
		return ""
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return ""
	}
	var claims struct {
		Aud json.RawMessage `json:"aud"`
	}
	if err := json.Unmarshal(payload, &claims); err != nil {
		return ""
	}
	var s string
	if err := json.Unmarshal(claims.Aud, &s); err == nil {
		return s
	}
	var arr []string
	if err := json.Unmarshal(claims.Aud, &arr); err == nil && len(arr) > 0 {
		return arr[0]
	}
	return ""
}

// handleLogin starts an OIDC login. Two entry modes:
//
//   - ?domain=X — home-realm discovery via email-domain mapping (the SPA
//     login path for client-employee SSO). Uses snake_case `return_url`,
//     and `domain` over `email` so users don't leak
//     the local part.
//   - ?provider_id=idp_… — provider-direct (docs/portal-identity-plan.md): a
//     portal app names the upstream IdP explicitly; no email-domain mapping
//     is consulted. The login state carries an EMPTY mapping id, which is
//     what routes the callback down the portal (null-client JIT) path.
//
// Both modes generate state/nonce/PKCE verifier, persist the state row, then
// 302-redirect to the IDP's authorize URL.
func (e *LoginEndpoint) handleLogin(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	providerID := q.Get("provider_id")
	domain := q.Get("domain")
	if domain == "" {
		// Back-compat: also accept ?email= and derive the domain.
		if email := q.Get("email"); email != "" {
			domain = emailDomain(email)
		}
	}
	returnURL := q.Get("return_url")
	if returnURL == "" {
		returnURL = q.Get("returnUrl") // tolerate camelCase legacy callers
	}
	if domain == "" && providerID == "" {
		httperror.Write(w, httperror.BadRequest("DOMAIN_REQUIRED", "domain or provider_id query param is required"))
		return
	}

	var (
		oidcClient *resolved
		idpID      string
		mappingID  string
	)
	if providerID != "" {
		res, idp, err := e.bridge.ResolveByProviderID(r.Context(), providerID)
		if errors.Is(err, ErrProviderHasNoEmailDomains) {
			slog.Warn("provider-direct OIDC login refused: identity provider has no email domain", "identity_provider", providerID)
			httperror.Write(w, httperror.BadRequest("IDP_NO_EMAIL_DOMAINS", idpNoEmailDomainsMsg))
			return
		}
		if err != nil {
			httperror.Write(w, usecase.Internal("OIDC_RESOLVE_FAILED",
				"OIDC could not be initialised for this provider", err))
			return
		}
		oidcClient, idpID = res, idp.ID
		// mappingID stays "" — the provider-direct marker the callback keys on.
	} else {
		// Resolve uses email; synthesise one with a throwaway local-part.
		res, idp, mapping, err := e.bridge.ResolveForEmail(r.Context(), "x@"+domain)
		if errors.Is(err, ErrEmailDomainNotMapped) {
			// A user's typo or a stale link, not a server fault: 404, as the
			// Rust platform answers (owner ruling 2026-09-25 item 8). Go used
			// to answer 500 OIDC_RESOLVE_FAILED (API parity run 6).
			slog.Info("OIDC login for an email domain with no mapping", "domain", domain)
			httperror.Write(w, usecase.NotFound("EMAIL_DOMAIN_NOT_MAPPED",
				"No authentication configuration found for domain: "+domain))
			return
		}
		if err != nil {
			// A real failure (client-secret decrypt, issuer discovery, lookup) —
			// surface it as an init error with the cause logged, not a misleading
			// "not configured". A domain genuinely lacking an OIDC provider is the
			// resolved==nil case below.
			httperror.Write(w, usecase.Internal("OIDC_RESOLVE_FAILED",
				"OIDC could not be initialised for this domain", err))
			return
		}
		if res == nil {
			httperror.Write(w, httperror.BadRequest("OIDC_NOT_CONFIGURED",
				"OIDC is not configured for this domain"))
			return
		}
		oidcClient, idpID, mappingID = res, idp.ID, mapping.ID
	}

	state := randString(32)
	nonce := randString(32)
	verifier := randString(64)
	challenge := pkceChallenge(verifier)
	loginState := NewLoginState(state, domain, idpID, mappingID, nonce, verifier)
	if returnURL != "" {
		loginState.ReturnURL = &returnURL
	}
	// OAuth chaining: when this SSO login was started inside an /oauth/authorize
	// flow (a downstream app using FlowCatalyst as its IdP), the SPA forwards the
	// OAuth request params here so the callback can resume /oauth/authorize and
	// issue the code back to the app.
	loginState.OAuthClientID = optParam(q, "oauth_client_id")
	loginState.OAuthRedirectURI = optParam(q, "oauth_redirect_uri")
	loginState.OAuthScope = optParam(q, "oauth_scope")
	loginState.OAuthState = optParam(q, "oauth_state")
	loginState.OAuthCodeChallenge = optParam(q, "oauth_code_challenge")
	loginState.OAuthCodeChallengeMethod = optParam(q, "oauth_code_challenge_method")
	loginState.OAuthNonce = optParam(q, "oauth_nonce")
	loginState.OAuthResource = optParam(q, "oauth_resource")
	if err := e.states.Insert(r.Context(), loginState); err != nil {
		httperror.Write(w, usecase.Internal("OIDC_STATE", "persist state failed", err))
		return
	}
	// Bind the state to this browser: the callback requires this cookie
	// (login_binding.go).
	http.SetCookie(w, e.loginBindingCookie(state))

	redirectURI := e.absoluteCallbackURL(r)
	authURL := oidcClient.AuthCodeURL(state, redirectURI) +
		"&nonce=" + url.QueryEscape(nonce) +
		"&code_challenge=" + url.QueryEscape(challenge) +
		"&code_challenge_method=S256"
	http.Redirect(w, r, authURL, http.StatusFound) //nolint:gosec // G710: authURL is the upstream IdP authorize URL resolved from server config, not user input
}

// handleCallback completes the login: validate state, exchange code,
// verify ID token, resolve/create the FlowCatalyst principal, and hand
// off to SessionWriter.
func (e *LoginEndpoint) handleCallback(w http.ResponseWriter, r *http.Request) {
	state := r.URL.Query().Get("state")
	code := r.URL.Query().Get("code")
	if state == "" || code == "" {
		httperror.Write(w, httperror.BadRequest("MISSING_PARAM", "state and code are required"))
		return
	}

	// Atomically consume the state: single-use, replay-proof, and rejects an
	// expired row — all in one DELETE … RETURNING. Consuming up-front (rather
	// than deleting at the end) means a failed callback can't be retried with
	// the same state.
	loginState, err := e.states.Consume(r.Context(), state)
	if err != nil {
		httperror.Write(w, usecase.Internal("OIDC_STATE", "lookup state failed", err))
		return
	}
	if loginState == nil {
		// Unknown, already-consumed (replay), or expired — indistinguishable by
		// design, all rejected.
		httperror.Write(w, httperror.BadRequest("INVALID_STATE", "unknown or expired login session"))
		return
	}

	// The state must have been started in this browser (login_binding.go):
	// otherwise this is someone else's callback link, and completing it would
	// sign this browser in to their account (login CSRF). Checked after the
	// consume, so a refused link is spent. No login-attempt row: nothing has
	// named an identity yet.
	bound := e.loginBoundToBrowser(r, state)
	e.clearLoginBinding(w, state)
	if !bound {
		slog.Warn("OIDC callback refused: the login was not started in this browser",
			"identityProviderId", loginState.IdentityProviderID)
		httperror.Write(w, httperror.BadRequest("LOGIN_NOT_STARTED_HERE",
			"This sign-in was not started in this browser. Start the sign-in again."))
		return
	}

	// A login state that routes to the portal completion (handlePortalCallback
	// below) never writes a login-attempt row, success or failure
	// (docs/spec/sso-login-attempts.md — employee plane only). Known as soon
	// as the state is consumed, so every refusal from here on can gate on it.
	isPortal := loginState.PortalClientID != nil && *loginState.PortalClientID != ""

	// Re-resolve the OIDC client the same way the login started: an empty
	// mapping id marks a provider-direct (portal) login, which never consults
	// the email-domain mapping table. providerDirect drives the trust-binding
	// and provisioning branches below.
	providerDirect := loginState.EmailDomainMappingID == ""
	var (
		oidcClient *resolved
		idp        *identityprovider.IdentityProvider
		mapping    *emaildomainmapping.EmailDomainMapping
	)
	if providerDirect {
		res, resolvedIdp, err := e.bridge.ResolveByProviderID(r.Context(), loginState.IdentityProviderID)
		if errors.Is(err, ErrProviderHasNoEmailDomains) {
			// The IdP lost its last domain while the user was at the IdP.
			slog.Warn("provider-direct OIDC callback refused: identity provider has no email domain", "identity_provider", loginState.IdentityProviderID)
			httperror.Write(w, usecase.Authorization("IDP_NO_EMAIL_DOMAINS", idpNoEmailDomainsMsg))
			return
		}
		if err != nil {
			httperror.Write(w, usecase.Internal("OIDC_RESOLVE_FAILED",
				"OIDC could not be initialised for this provider", err))
			return
		}
		oidcClient, idp = res, resolvedIdp
	} else {
		res, resolvedIdp, resolvedMapping, err := e.bridge.ResolveForEmail(r.Context(),
			"x@"+loginState.EmailDomain)
		if err != nil {
			httperror.Write(w, usecase.Internal("OIDC_RESOLVE_FAILED",
				"OIDC could not be initialised for this domain", err))
			return
		}
		if res == nil || resolvedMapping == nil {
			httperror.Write(w, httperror.BadRequest("OIDC_NOT_CONFIGURED",
				"OIDC is not configured for this domain"))
			return
		}
		// resolvedIdp is captured (previously discarded) so the UserLoggedIn
		// event emitted below (docs/spec/oidc-logged-in-event.md) can carry
		// the identity provider's code on the mapping-based path too.
		oidcClient, idp, mapping = res, resolvedIdp, resolvedMapping
	}

	redirectURI := e.absoluteCallbackURL(r)
	tok, err := oidcClient.Exchange(r.Context(), code, redirectURI, loginState.CodeVerifier)
	if err != nil {
		httperror.Write(w, usecase.Internal("OIDC_EXCHANGE", "code exchange failed", err))
		return
	}
	rawIDToken, ok := tok.Extra("id_token").(string)
	if !ok || rawIDToken == "" {
		httperror.Write(w, httperror.BadRequest("NO_ID_TOKEN", "IDP did not return id_token"))
		return
	}
	idToken, err := oidcClient.VerifyIDToken(r.Context(), rawIDToken)
	if err != nil {
		// Unverified — never record the presented (untrusted) token's claims
		// as an identifier here.
		e.recordSSOAttempt(r, isPortal, loginattempt.OutcomeFailure, nil, nil, "SSO: id_token verification failed")
		httperror.Write(w, usecase.Authorization("OIDC_VERIFY", "id_token verification failed: "+err.Error()))
		return
	}
	var claims struct {
		Email             string   `json:"email"`
		Name              string   `json:"name"`
		PreferredUsername string   `json:"preferred_username"`
		Tid               string   `json:"tid"`
		Nonce             string   `json:"nonce"`
		Roles             []string `json:"roles"`
		// Raw: IdPs send a bool or the strings "true"/"false" (Cognito).
		EmailVerified json.RawMessage `json:"email_verified"`
	}
	if err := idToken.Claims(&claims); err != nil {
		// Malformed claims yield no usable identifier. Recorded as a
		// verification failure, the same row Java writes (its claim parse
		// is part of id_token verification).
		e.recordSSOAttempt(r, isPortal, loginattempt.OutcomeFailure, nil, nil, "SSO: id_token verification failed")
		httperror.Write(w, httperror.BadRequest("OIDC_CLAIMS", "id_token claims malformed"))
		return
	}
	if claims.Nonce != loginState.Nonce {
		// The id_token is already signature-verified at this point, so its
		// email/preferred_username claim is a trustworthy identifier even
		// though the nonce itself didn't match.
		nonceIdentifier := claims.Email
		if nonceIdentifier == "" {
			nonceIdentifier = claims.PreferredUsername
		}
		var identifier *string
		if nonceIdentifier != "" {
			identifier = &nonceIdentifier
		}
		e.recordSSOAttempt(r, isPortal, loginattempt.OutcomeFailure, identifier, nil, "SSO: nonce mismatch")
		httperror.Write(w, usecase.Authorization("NONCE_MISMATCH", "nonce did not match"))
		return
	}

	// Resolve the user's email — some IdPs only populate preferred_username.
	email := claims.Email
	if email == "" {
		email = claims.PreferredUsername
	}
	if email == "" {
		e.recordSSOAttempt(r, isPortal, loginattempt.OutcomeFailure, nil, nil, "SSO: no email claim")
		httperror.Write(w, usecase.Authorization("NO_EMAIL", "id_token has no email / preferred_username claim"))
		return
	}

	if e.RejectUnverifiedEmail && claimExplicitlyFalse(claims.EmailVerified) {
		e.recordSSOAttempt(r, isPortal, loginattempt.OutcomeFailure, &email, nil, "SSO: email not verified by the IdP")
		httperror.Write(w, usecase.Authorization("EMAIL_NOT_VERIFIED", "the identity provider reports this email address as unverified"))
		return
	}

	// Reject Entra external/guest accounts (#EXT# UPNs): their identity is owned
	// by another organisation and falls outside this domain's trust boundary.
	if strings.Contains(strings.ToLower(email), "#ext#") {
		e.recordSSOAttempt(r, isPortal, loginattempt.OutcomeFailure, &email, nil, "SSO: external guest account")
		httperror.Write(w, usecase.Authorization("EXTERNAL_GUEST", "external guest accounts are not supported"))
		return
	}

	// Tenant binding — which check applies depends on how the login started:
	//
	// Mapping-based (SPA home-realm) logins: a multi-tenant
	// IdP's shared keys sign tokens from ANY tenant, so pin the token two ways:
	//   1. The token's email domain MUST equal the login domain — an email
	//      domain is verified inside its owning tenant.
	//   2. If the mapping pins an explicit tenant (required_oidc_tenant_id), the
	//      token's `tid` claim MUST match it exactly.
	//
	// Provider-direct logins have no login domain and no mapping id in the
	// state; the binding is the email-domain mappings that point at this IdP
	// (an IdP authenticates the domains it owns, nothing else):
	//   1. The token's email domain MUST be one of the IdP's domains — an
	//      IdP that owns none refuses everything.
	//   2. That domain's mapping MUST exist and point at THIS IdP.
	//   3. If the mapping pins a tenant, the token's `tid` MUST match it.
	if providerDirect {
		domain := emailDomain(email)
		if !domainAllowed(domain, idp.AllowedEmailDomains) {
			e.recordSSOAttempt(r, isPortal, loginattempt.OutcomeFailure, &email, nil, "SSO: email domain not allowed")
			httperror.Write(w, usecase.Authorization("EMAIL_DOMAIN_MISMATCH",
				"the token's email domain is not allowed for this identity provider"))
			return
		}
		dm, err := e.bridge.MappingForDomain(r.Context(), domain)
		if err != nil {
			httperror.Write(w, usecase.Internal("REPO", "email domain mapping lookup failed", err))
			return
		}
		if dm == nil || dm.IdentityProviderID != idp.ID {
			e.recordSSOAttempt(r, isPortal, loginattempt.OutcomeFailure, &email, nil, "SSO: email domain not allowed")
			httperror.Write(w, usecase.Authorization("EMAIL_DOMAIN_MISMATCH",
				"the token's email domain is not allowed for this identity provider"))
			return
		}
		if !e.checkTenantPin(w, r, isPortal, dm, claims.Tid, email) {
			return
		}
	} else {
		if !strings.EqualFold(emailDomain(email), loginState.EmailDomain) {
			e.recordSSOAttempt(r, isPortal, loginattempt.OutcomeFailure, &email, nil, "SSO: email domain not allowed")
			httperror.Write(w, usecase.Authorization("EMAIL_DOMAIN_MISMATCH",
				"the token's email domain does not match the login domain"))
			return
		}
		if !e.checkTenantPin(w, r, isPortal, mapping, claims.Tid, email) {
			return
		}
	}

	// Portal-plane handshake → the portal sink: JIT portal identity + code
	// issuance for the flow's client, no principal, no fc_session.
	if loginState.PortalClientID != nil && *loginState.PortalClientID != "" {
		e.handlePortalCallback(w, r, loginState, email, claims.Name)
		return
	}

	// Resolve or create the FlowCatalyst principal: lookup by email; if
	// missing, auto-provision using the scope + primary-client-id from
	// the email-domain mapping. Then translate IDP roles → platform
	// roles (filtered by the identity provider's allowed_role_ids) and
	// apply via SyncIdpRoles. Existing users get the same role sync — if HR
	// removed someone from a group upstream, their next login drops the
	// corresponding platform role.
	p, err := e.principals.FindByEmail(r.Context(), email)
	if err != nil {
		httperror.Write(w, usecase.Internal("REPO", "principal lookup failed", err))
		return
	}
	if p == nil {
		if providerDirect {
			// Portal JIT provisioning: an INERT identity (null-client, no
			// roles, no app access — see CreatePortalUser). What this user may
			// do is entirely the consuming portal app's membership data; the
			// platform only records that the person authenticated.
			p, err = e.autoProvisionPortal(r.Context(), email)
		} else {
			p, err = e.autoProvision(r.Context(), email, loginState.EmailDomainMappingID)
		}
		if err != nil {
			// A refused provisioning attempt (4xx, e.g. MAPPING_GONE) is an
			// identity being refused; an Internal (500) fault is
			// infrastructure noise and is not recorded
			// (docs/spec/sso-login-attempts.md).
			if isProvisioningRefusal(err) {
				e.recordSSOAttempt(r, isPortal, loginattempt.OutcomeFailure, &email, nil, "SSO: account provisioning refused")
			}
			httperror.Write(w, err)
			return
		}
	} else if herr := e.principals.LowercaseEmail(r.Context(), p); herr != nil {
		// Self-heal a legacy mixed-case row in place. Non-fatal: the user is
		// already authenticated; if the write fails we just retry next login.
		slog.Warn("OIDC login: email lowercase self-heal failed; continuing",
			"principalId", p.ID, "err", herr)
	}
	// IDP→platform role sync is a mapping-flow feature: provider-direct logins
	// have no mapping (and portal roles are portal-side data), so skipping it
	// guarantees a portal IdP can never grant platform roles — the role-sync
	// config now lives on the IdP itself, which a provider-direct login DOES
	// carry, so the guard is what keeps portal logins out of it.
	if !providerDirect {
		if err := e.syncIdpRoles(r.Context(), p, claims.Roles, loginState.IdentityProviderID, mapping); err != nil {
			// Role sync failure shouldn't block login — the principal is
			// already valid. Log and continue with whatever role set is in
			// place. The role sync is a best-effort step after auth.
			slog.Warn("OIDC role sync failed; continuing without role update",
				"principalId", p.ID, "err", err)
		}
	}

	// The state row was already consumed atomically up-front, so no cleanup here.

	// Decide where to send the now-authenticated user (the SessionWriter sets the
	// session cookie first, then redirects here):
	//   1. a chained OAuth login (started inside /oauth/authorize) resumes that
	//      flow so the downstream app receives its code;
	//   2. otherwise a safe same-site relative return_url (absolute / "//host" /
	//      backslash forms are open-redirect vectors and are dropped);
	//   3. otherwise the dashboard, so a plain SSO login lands somewhere useful.
	target := "/dashboard"
	switch {
	case loginState.OAuthClientID != nil && *loginState.OAuthClientID != "":
		target = buildAuthorizeRedirect(loginState)
	case loginState.ReturnURL != nil:
		if safe := safeRelativeReturnURL(*loginState.ReturnURL); safe != "" {
			target = safe
		}
	}

	// Emit platform:iam:user:logged-in (docs/spec/oidc-logged-in-event.md):
	// after every check above has passed and the session is about to be
	// established, before the redirect. OIDC logins only — the portal-plane
	// callback already returned earlier and never reaches here.
	e.emitUserLoggedIn(r.Context(), p, !providerDirect, email, idp, idToken, tok)

	// Record the accepted identity next to the logged-in emit
	// (docs/spec/sso-login-attempts.md). isPortal is always false on this
	// path — the portal sink returned earlier — kept for symmetry with the
	// refusal call sites above.
	e.recordSSOAttempt(r, isPortal, loginattempt.OutcomeSuccess, &email, ids.StringPtr(&p.ID), "")

	e.SessionWriter(w, r, string(p.ID), target)
}

// buildAuthorizeRedirect resumes a chained OAuth flow: a relative /oauth/authorize
// URL carrying the stored OAuth request params, so the downstream app's code is
// issued once the session cookie is in place.
func buildAuthorizeRedirect(s *OIDCLoginState) string {
	u := "/oauth/authorize?response_type=code&client_id=" + url.QueryEscape(*s.OAuthClientID)
	add := func(key string, val *string) {
		if val != nil && *val != "" {
			u += "&" + key + "=" + url.QueryEscape(*val)
		}
	}
	add("redirect_uri", s.OAuthRedirectURI)
	add("scope", s.OAuthScope)
	add("state", s.OAuthState)
	add("code_challenge", s.OAuthCodeChallenge)
	add("code_challenge_method", s.OAuthCodeChallengeMethod)
	add("nonce", s.OAuthNonce)
	add("resource", s.OAuthResource)
	return u
}

// optParam returns a pointer to q[key], or nil when the param is absent/empty.
func optParam(q url.Values, key string) *string {
	if v := q.Get(key); v != "" {
		return &v
	}
	return nil
}

// safeRelativeReturnURL returns u only when it is a safe same-site relative
// path — it must start with a single "/" and not "//" or "/\" (which browsers
// treat as host-relative and would redirect off-site). Anything else → "".
func safeRelativeReturnURL(u string) string {
	if u == "" || u[0] != '/' || strings.HasPrefix(u, "//") || strings.HasPrefix(u, "/\\") {
		return ""
	}
	// Browsers drop ASCII tab/CR/LF anywhere in a URL, so "/<TAB>/evil.com"
	// is read as "//evil.com". No legitimate return path carries a control
	// character, so refuse any.
	for i := 0; i < len(u); i++ {
		if u[i] < 0x20 || u[i] == 0x7f {
			return ""
		}
	}
	return u
}

// recordSSOAttempt best-effort records a USER_LOGIN row for an OIDC callback
// (docs/spec/sso-login-attempts.md): outcome, an optional identifier (nil
// when no verified claim exists for the refusal, e.g. a signature failure),
// an optional principal id (success only), and a failure reason. IP and user
// agent are taken from r the same way the password-login endpoint takes
// them (internal/platform/auth/login/endpoint.go recordAttempt): the
// rightmost X-Forwarded-For hop, and the trimmed User-Agent header, so all
// three login surfaces agree on what "the client" means. No-op when
// LoginAttempts is unset, or when isPortal — a login state that routes to
// the portal completion writes no row at all, success or failure. A write
// failure is logged at WARN and never changes the response.
func (e *LoginEndpoint) recordSSOAttempt(r *http.Request, isPortal bool, outcome loginattempt.Outcome, identifier, principalID *string, failureReason string) {
	if e.LoginAttempts == nil || isPortal {
		return
	}
	a := loginattempt.New(loginattempt.AttemptUserLogin, outcome)
	if identifier != nil {
		norm := strings.ToLower(strings.TrimSpace(*identifier))
		a.Identifier = &norm
	}
	a.PrincipalID = principalID
	if ip := ratelimit.ClientIP(r); ip != "" {
		a.IPAddress = &ip
	}
	if ua := strings.TrimSpace(r.UserAgent()); ua != "" {
		a.UserAgent = &ua
	}
	if failureReason != "" {
		a.FailureReason = &failureReason
	}
	if err := e.LoginAttempts.Record(r.Context(), a); err != nil {
		slog.Warn("failed to record SSO login attempt", "outcome", outcome, "err", err)
	}
}

// isProvisioningRefusal reports whether err is a 4xx usecase.Error — an
// account-provisioning refusal such as MAPPING_GONE — as opposed to an
// Internal (500) infrastructure fault, which docs/spec/sso-login-attempts.md
// says must not be recorded.
func isProvisioningRefusal(err error) bool {
	ue := usecase.AsError(err)
	return ue != nil && ue.HTTPStatus() < 500
}

// autoProvision creates a Principal for `email` using the scope +
// primary-client-id carried by the EmailDomainMapping that drove this
// login. Returns the newly-created Principal, or an error suitable for
// surfacing to the user. The mapping ID is the same one the bridge
// resolved at login-time and persisted in the login_state row.
//
// Roles are intentionally NOT assigned here. The IDP-claim-derived role
// sync is a separate follow-up step. The provisioned user has no
// roles and will only be useful for flows that don't depend on
// platform-permission gating (typical first-login UX).
func (e *LoginEndpoint) autoProvision(ctx context.Context, email, mappingID string) (*principal.Principal, error) {
	mapping, err := e.mappings.FindByID(ctx, mappingID)
	if err != nil {
		return nil, usecase.Internal("REPO", "email_domain_mapping lookup failed", err)
	}
	if mapping == nil {
		return nil, usecase.Authorization("MAPPING_GONE",
			"The email-domain mapping that drove this login no longer exists; cannot auto-provision")
	}

	idpType := "OIDC"
	cmd := principalops.CreateCommand{
		Email:    email,
		Scope:    string(mapping.ScopeType),
		ClientID: ids.StringPtr(mapping.PrimaryClientID),
		IDPType:  &idpType,
	}
	// The execution context's PrincipalID is empty — the new user is
	// being created by the system in response to a self-service login,
	// not by an authenticated actor. Audit rows will record an empty
	// principal — the convention for self-provisioning.
	ec := usecase.NewExecutionContext("")
	event, err := usecaseop.Run(ctx, e.uow, principalops.CreateUser(e.principals), cmd, ec)
	if err != nil {
		return nil, err
	}
	created, err := e.principals.FindByID(ctx, event.UserID)
	if err != nil {
		return nil, usecase.Internal("REPO", "post-create principal lookup failed", err)
	}
	if created == nil {
		// Shouldn't happen — Persist just succeeded.
		return nil, usecase.Internal("REPO", "post-create principal missing", errors.New("not found"))
	}
	return created, nil
}

// autoProvisionPortal creates the inert portal identity for a
// provider-direct login (CreatePortalUser: scope CLIENT, client_id NULL, no
// roles, AllApplications=false). Same system-actor convention as
// autoProvision: an empty ExecutionContext principal id.
func (e *LoginEndpoint) autoProvisionPortal(ctx context.Context, email string) (*principal.Principal, error) {
	provider := "OIDC"
	cmd := principalops.CreatePortalUserCommand{
		Email:    email,
		Provider: &provider,
	}
	ec := usecase.NewExecutionContext("")
	event, err := usecaseop.Run(ctx, e.uow, principalops.CreatePortalUser(e.principals), cmd, ec)
	if err != nil {
		return nil, err
	}
	created, err := e.principals.FindByID(ctx, event.UserID)
	if err != nil {
		return nil, usecase.Internal("REPO", "post-create principal lookup failed", err)
	}
	if created == nil {
		return nil, usecase.Internal("REPO", "post-create principal missing", errors.New("not found"))
	}
	return created, nil
}

const idpNoEmailDomainsMsg = "This identity provider has no email domain mapped to it, so it cannot be used to sign in"

// checkTenantPin applies a mapping's required_oidc_tenant_id to the token's
// tid claim. It returns false after writing the refusal. Shared by the mapping
// and provider-direct branches so they cannot drift.
func (e *LoginEndpoint) checkTenantPin(w http.ResponseWriter, r *http.Request, isPortal bool, mapping *emaildomainmapping.EmailDomainMapping, tid, email string) bool {
	if mapping == nil || mapping.RequiredOIDCTenantID == nil || *mapping.RequiredOIDCTenantID == "" {
		return true
	}
	if tid == "" {
		e.recordSSOAttempt(r, isPortal, loginattempt.OutcomeFailure, &email, nil, "SSO: tenant mismatch")
		httperror.Write(w, usecase.Authorization("TENANT_MISMATCH", "id_token has no tenant id (tid) claim"))
		return false
	}
	if tid != *mapping.RequiredOIDCTenantID {
		e.recordSSOAttempt(r, isPortal, loginattempt.OutcomeFailure, &email, nil, "SSO: tenant mismatch")
		httperror.Write(w, usecase.Authorization("TENANT_MISMATCH", "id_token tenant does not match the configured tenant"))
		return false
	}
	return true
}

// domainAllowed reports whether the email domain is in the IdP's
// allowed_email_domains list (case-insensitive).
func domainAllowed(domain string, allowed []string) bool {
	for _, a := range allowed {
		if strings.EqualFold(domain, a) {
			return true
		}
	}
	return false
}

// syncIdpRoles translates the IDP `roles` claim through
// oauth_idp_role_mappings, filters by the identity provider's allowed-roles
// list (when non-empty), and applies the resulting platform-role set with
// source=IDP_SYNC. Preserves admin-assigned roles untouched. Skipped entirely
// when the provider has role sync disabled (sync_roles_from_idp = false) —
// the user's existing roles, however sourced, are left alone.
//
// An empty claim is a valid input: the user lost every group
// upstream, so all their IDP-sourced platform roles should drop. The
// caller treats any error here as non-fatal — the principal is
// already authenticated; we just log and continue.
func (e *LoginEndpoint) syncIdpRoles(ctx context.Context, p *principal.Principal, idpRoles []string, idpID string, mapping *emaildomainmapping.EmailDomainMapping) error {
	idp, err := e.bridge.idps.FindByID(ctx, idpID)
	if err != nil {
		return usecase.Internal("REPO", "identity_provider lookup failed", err)
	}
	if idp == nil {
		// Provider vanished between login and callback. Drop all
		// IDP-sourced roles defensively — we can't validate the claim
		// without its config.
		return e.applySyncIdpRoles(ctx, p, nil)
	}
	if !idp.SyncRolesFromIDP {
		return nil
	}

	// A provider speaking for a client or partner domain, with role sync on
	// and no allow-list, could grant any platform role that any provider's
	// role mapping names. Saving that is refused now; one stored earlier keeps
	// working, warned about once, until FC_OIDC_ROLE_SYNC_REQUIRE_ALLOWLIST
	// makes it grant nothing. (Provider-direct logins never reach this.)
	if idp.RoleSyncUnrestricted() && (mapping == nil || mapping.ScopeType != emaildomainmapping.ScopeAnchor) {
		refuse := roleSyncRequireAllowList.Load()
		warnRoleSyncNoAllowListOnce(idp, refuse)
		if refuse {
			idpRoles = nil
		}
	}

	// Load every IDP role mapping; in-memory filter (deliberately not
	// filtered by IDP type — see IdpRoleMappingRepo).
	allMappings, err := e.idpMappings.FindAll(ctx)
	if err != nil {
		return usecase.Internal("REPO", "idp_role_mappings list failed", err)
	}
	byIdpRoleName := make(map[string]string, len(allMappings))
	for _, m := range allMappings {
		byIdpRoleName[m.IdpRoleName] = m.PlatformRoleName
	}

	// The allow-list stores role TSIDs (stable across renames); the claim
	// translation yields role NAMES. Resolve ids → names once so the filter
	// compares like with like. (The pre-040 per-domain filter compared ids
	// against names directly and silently rejected everything.)
	allowedSet := make(map[string]struct{}, len(idp.AllowedRoleIDs))
	for _, roleID := range idp.AllowedRoleIDs {
		ro, err := e.roles.FindByID(ctx, roleID)
		if err != nil {
			return usecase.Internal("REPO", "allowed role lookup failed", err)
		}
		if ro == nil {
			slog.Warn("identity provider allow-list references a missing role; skipping entry",
				"identityProviderId", idp.ID, "roleId", roleID)
			continue
		}
		allowedSet[ro.Name] = struct{}{}
	}
	hasAllowList := len(idp.AllowedRoleIDs) > 0

	authorized := make(map[string]struct{}, len(idpRoles))
	for _, idpRole := range idpRoles {
		platformRole, ok := byIdpRoleName[idpRole]
		if !ok {
			// Unknown role — logged at warn as a security
			// rejection (without the email: the principal ID
			// already identifies the user without putting PII in the logs).
			slog.Warn("REJECTED unauthorized IDP role: not found in idp_role_mappings",
				"principalId", p.ID, "idpRole", idpRole)
			continue
		}
		if hasAllowList {
			if _, ok := allowedSet[platformRole]; !ok {
				slog.Debug("skipped IDP role: not in identity provider allowed_role_ids",
					"principalId", p.ID, "idpRole", idpRole, "platformRole", platformRole)
				continue
			}
		}
		authorized[platformRole] = struct{}{}
	}
	platformRoles := make([]string, 0, len(authorized))
	for r := range authorized {
		// F33: a mapping whose platform role no longer exists (deleted or
		// renamed since the mapping was written, which checked it) is stale.
		// Skip it with a warning: failing here would drop the user's whole
		// IdP role sync, the other roles included.
		if _, err := role.ResolveName(ctx, e.roles, r); err != nil {
			if uerr := usecase.AsError(err); uerr != nil && uerr.Kind == usecase.KindValidation {
				slog.Warn("skipped IDP role mapping: its platform role does not exist (stale mapping)",
					"principalId", p.ID, "platformRole", r, "code", uerr.Code)
				continue
			}
			return err
		}
		platformRoles = append(platformRoles, r)
	}
	return e.applySyncIdpRoles(ctx, p, platformRoles)
}

func (e *LoginEndpoint) applySyncIdpRoles(ctx context.Context, p *principal.Principal, platformRoles []string) error {
	cmd := principalops.SyncIdpRolesCommand{
		UserID:        p.ID,
		PlatformRoles: platformRoles,
	}
	// The actor here is the system, not an authenticated user — match
	// the auto-provision pattern of an empty principal id.
	ec := usecase.NewExecutionContext("")
	if _, err := usecaseop.Run(ctx, e.uow, principalops.SyncIdpRoles(e.principals, e.roles), cmd, ec); err != nil {
		return err
	}
	return nil
}

// ── helpers ──────────────────────────────────────────────────────────────

// absoluteCallbackURL derives the public-facing /auth/oidc/callback URL the
// IDP will redirect to. Prefers the configured ExternalBaseURL — request
// headers (X-Forwarded-Proto/Host, Host) are forwardable and client-
// controllable, so deriving a security-relevant URL from them is a last
// resort kept only for unconfigured dev setups. (The blast radius of a
// spoofed host is bounded — IdPs only redirect to registered URIs — but the
// header trust is gratuitous when the public base is known.)
func (e *LoginEndpoint) absoluteCallbackURL(r *http.Request) string {
	if e.ExternalBaseURL != "" {
		return strings.TrimRight(e.ExternalBaseURL, "/") + "/auth/oidc/callback"
	}
	scheme := "https"
	if fwd := r.Header.Get("X-Forwarded-Proto"); fwd != "" {
		scheme = fwd
	} else if r.TLS == nil {
		scheme = "http"
	}
	host := r.Host
	if fwd := r.Header.Get("X-Forwarded-Host"); fwd != "" {
		host = fwd
	}
	return scheme + "://" + host + "/auth/oidc/callback"
}

// randString returns a URL-safe base64 string with at least n bytes of
// entropy. Crypto-grade.
func randString(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic("rand failed: " + err.Error())
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

// pkceChallenge returns the S256 PKCE challenge for the given verifier.
func pkceChallenge(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

// ── portal plane SSO (docs/portal-identity-plan.md Phase 2.5 v2) ─────────

// RegisterPortalRoutes mounts the portal plane's SSO start. The callback is
// the shared /auth/oidc/callback (it is the redirect URI registered at every
// IdP); portal states are routed by their PortalClientID marker.
func (e *LoginEndpoint) RegisterPortalRoutes(r chi.Router) {
	r.Get("/portal/auth/oidc/login", e.handlePortalOIDCLogin)
}

// handlePortalOIDCLogin starts a PORTAL-plane IdP handshake: it consumes the
// portal login flow (single-use), requires an external (OIDC) provider —
// any OIDC IdP may serve any portal, an IdP is an authenticator, not a
// per-client resource — and parks the flow's OAuth chain on a
// portal-flagged OIDC state.
func (e *LoginEndpoint) handlePortalOIDCLogin(w http.ResponseWriter, r *http.Request) {
	if e.Portal == nil {
		httperror.Write(w, usecase.Internal("PORTAL_DISABLED", "portal login is not configured", nil))
		return
	}
	q := r.URL.Query()
	flowID := q.Get("flow")
	providerID := q.Get("provider_id")
	if flowID == "" || providerID == "" {
		httperror.Write(w, httperror.BadRequest("MISSING_PARAM", "flow and provider_id are required"))
		return
	}
	flow, err := e.Portal.Flows.Consume(r.Context(), flowID)
	if err != nil {
		httperror.Write(w, usecase.Internal("FLOW", "flow lookup failed", err))
		return
	}
	if flow == nil {
		httperror.Write(w, httperror.BadRequest("FLOW_EXPIRED", "The login flow has expired — return to the portal and try again"))
		return
	}

	oidcClient, idp, err := e.bridge.ResolveByProviderID(r.Context(), providerID)
	if errors.Is(err, ErrProviderHasNoEmailDomains) {
		slog.Warn("provider-direct portal login refused: identity provider has no email domain", "identity_provider", providerID)
		httperror.Write(w, httperror.BadRequest("IDP_NO_EMAIL_DOMAINS", idpNoEmailDomainsMsg))
		return
	}
	if err != nil {
		httperror.Write(w, usecase.Internal("OIDC_RESOLVE_FAILED",
			"OIDC could not be initialised for this provider", err))
		return
	}
	// Any OIDC IdP may serve any portal flow — an IdP authenticates its own
	// domains, nothing more; which client's portal identity the login yields
	// comes from the flow. The trust boundary is the callback's
	// allowed-email-domains check, which stops an IdP asserting emails
	// outside the domains it owns.
	if idp.Type != identityprovider.TypeOIDC {
		httperror.Write(w, usecase.Authorization("IDP_NOT_EXTERNAL",
			"this identity provider does not support SSO"))
		return
	}

	state := randString(32)
	nonce := randString(32)
	verifier := randString(64)
	challenge := pkceChallenge(verifier)
	loginState := NewLoginState(state, "", idp.ID, "", nonce, verifier)
	loginState.PortalClientID = &flow.PortalClientID
	loginState.OAuthClientID = &flow.OAuthClientID
	loginState.OAuthRedirectURI = &flow.RedirectURI
	loginState.OAuthScope = flow.Scope
	loginState.OAuthState = &flow.State
	loginState.OAuthCodeChallenge = flow.CodeChallenge
	loginState.OAuthCodeChallengeMethod = flow.CodeChallengeMethod
	loginState.OAuthNonce = flow.Nonce
	if err := e.states.Insert(r.Context(), loginState); err != nil {
		httperror.Write(w, usecase.Internal("OIDC_STATE", "persist state failed", err))
		return
	}
	// Bind the state to this browser: the callback requires this cookie
	// (login_binding.go).
	http.SetCookie(w, e.loginBindingCookie(state))

	redirectURI := e.absoluteCallbackURL(r)
	authURL := oidcClient.AuthCodeURL(state, redirectURI) +
		"&nonce=" + url.QueryEscape(nonce) +
		"&code_challenge=" + url.QueryEscape(challenge) +
		"&code_challenge_method=S256"
	http.Redirect(w, r, authURL, http.StatusFound) //nolint:gosec // G710: authURL is the upstream IdP authorize URL resolved from server config, not user input
}

// handlePortalCallback is the portal sink for a verified IdP callback: the
// domain trust binding has already been enforced (portal states are
// provider-direct, so the IdP's allowed_email_domains check ran). It
// JIT-creates the portal identity for the flow's client on first login,
// refuses suspended identities, mints the chained code with the
// portal-identity subject, and redirects — never writing fc_session.
func (e *LoginEndpoint) handlePortalCallback(w http.ResponseWriter, r *http.Request, loginState *OIDCLoginState, email, name string) {
	if e.Portal == nil {
		httperror.Write(w, usecase.Internal("PORTAL_DISABLED", "portal login is not configured", nil))
		return
	}
	if loginState.OAuthClientID == nil || loginState.OAuthRedirectURI == nil || loginState.OAuthState == nil {
		httperror.Write(w, httperror.BadRequest("PORTAL_STATE_INVALID", "portal login state is missing its OAuth chain"))
		return
	}
	portalClientID := *loginState.PortalClientID

	// The portal app this OAuth client fronts (nil = legacy client-wide
	// portal: no grant required).
	var app *portalidentity.App
	if e.Portal.Apps != nil {
		a, aerr := e.Portal.Apps.FindByOAuthClientID(r.Context(), *loginState.OAuthClientID)
		if aerr != nil {
			httperror.Write(w, usecase.Internal("PORTAL_APP", "portal app lookup failed", aerr))
			return
		}
		app = a
	}
	if app != nil && !app.Active {
		e.portalErrorRedirect(w, r, loginState, "access_denied", "This portal is not currently available")
		return
	}

	ident, err := e.Portal.Identities.FindByClientAndEmail(r.Context(), portalClientID, email)
	if err != nil {
		httperror.Write(w, usecase.Internal("IDENTITY", "identity lookup failed", err))
		return
	}
	switch {
	case ident == nil:
		// First login: JIT-create via the Ensure operation (event + audit).
		// System actor — the human just authenticated at their org's IdP.
		var namePtr *string
		if strings.TrimSpace(name) != "" {
			trimmed := strings.TrimSpace(name)
			namePtr = &trimmed
		}
		ev, eerr := usecaseop.Run(r.Context(), e.uow,
			portalidentity.Ensure(e.Portal.Identities, e.Portal.Clients, e.Portal.Apps),
			portalidentity.EnsureCommand{
				ClientID: portalClientID, Email: email, Name: namePtr,
				Source: string(portalidentity.SourceJIT),
				// First login JIT-grants the app it came through.
				PortalAppID: appIDOf(app),
			}, usecase.NewExecutionContext(""))
		if eerr != nil {
			httperror.Write(w, eerr)
			return
		}
		ident, err = e.Portal.Identities.FindByID(r.Context(), ev.IdentityID)
		if err != nil || ident == nil {
			httperror.Write(w, usecase.Internal("IDENTITY", "post-create identity lookup failed", err))
			return
		}
	case ident.Status != portalidentity.StatusActive:
		// Suspended stays suspended — an SSO login must never self-reactivate.
		e.portalErrorRedirect(w, r, loginState, "access_denied", "This account is suspended for this portal")
		return
	case app != nil && !ident.HasApp(app.ID):
		// An existing identity (e.g. one granted another of the client's
		// portals) is not JIT-granted this one — access is the portal's call.
		e.portalErrorRedirect(w, r, loginState, "access_denied", "You don't have access to this portal")
		return
	}

	flow := &portalauth.LoginFlow{
		OAuthClientID:       *loginState.OAuthClientID,
		PortalClientID:      portalClientID,
		RedirectURI:         *loginState.OAuthRedirectURI,
		Scope:               loginState.OAuthScope,
		State:               *loginState.OAuthState,
		Nonce:               loginState.OAuthNonce,
		CodeChallenge:       loginState.OAuthCodeChallenge,
		CodeChallengeMethod: loginState.OAuthCodeChallengeMethod,
	}
	redirectURL, err := e.Portal.IssueCode(r, flow, ident.ID)
	if err != nil {
		httperror.Write(w, usecase.Internal("CODE", "could not issue the authorization code", err))
		return
	}
	_ = e.Portal.Identities.TouchLastLogin(r.Context(), ident.ID)
	http.Redirect(w, r, redirectURL, http.StatusFound) //nolint:gosec // G710: redirect target is built from the OAuth redirect_uri validated at /portal/authorize
}

// portalErrorRedirect bounces the user-agent back to the portal app with
// OAuth error params (the redirect_uri was validated at /portal/authorize).
func (e *LoginEndpoint) portalErrorRedirect(w http.ResponseWriter, r *http.Request, loginState *OIDCLoginState, code, desc string) {
	uri := *loginState.OAuthRedirectURI
	sep := "?"
	if strings.Contains(uri, "?") {
		sep = "&"
	}
	u := uri + sep + "error=" + url.QueryEscape(code) +
		"&error_description=" + url.QueryEscape(desc) +
		"&state=" + url.QueryEscape(*loginState.OAuthState) + portalauth.IssParam(e.Portal.Issuer)
	http.Redirect(w, r, u, http.StatusFound) //nolint:gosec // G710: redirect target validated at /portal/authorize
}

// appIDOf is the app's id, or "" for a legacy client-wide portal.
func appIDOf(app *portalidentity.App) string {
	if app == nil {
		return ""
	}
	return app.ID
}

// claimExplicitlyFalse reports whether a JSON claim is the boolean false or the
// string "false" (any case). An absent, null or any other value is not false.
func claimExplicitlyFalse(raw json.RawMessage) bool {
	if strings.TrimSpace(string(raw)) == "null" {
		return false
	}
	var b bool
	if json.Unmarshal(raw, &b) == nil {
		return !b
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return strings.EqualFold(strings.TrimSpace(s), "false")
	}
	return false
}
