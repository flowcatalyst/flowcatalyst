package oauthapi

import (
	"crypto/rand"
	"encoding/base64"
	"errors"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/flowcatalyst/flowcatalyst-go/internal/ids"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/auth"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/auth/clientmetadata"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/auth/grantstore"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/oauthresource"
	platformmw "github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/middleware"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/ratelimit"
)

// RegisterAuthorizeRoutes mounts GET /oauth/authorize and the consent page of
// metadata clients (GET and POST /oauth/consent). It MUST be mounted
// OUTSIDE the session-auth middleware: an absent/expired session is a
// redirect-to-login case here, not a 401.
func (s *State) RegisterAuthorizeRoutes(r chi.Router) {
	r.Get("/oauth/authorize", s.Authorize)
	r.Get("/oauth/consent", s.ConsentPage)
	r.Post("/oauth/consent", s.ConsentAnswer)
}

// Authorize is GET /oauth/authorize (OAuth2 authorization-code flow with
// PKCE). When the caller already
// has a valid session it issues a code and redirects to redirect_uri;
// otherwise it stashes the request and redirects to the SPA login page.
func (s *State) Authorize(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	responseType := q.Get("response_type")
	clientID := q.Get("client_id")
	redirectURI := q.Get("redirect_uri")
	scope := q.Get("scope")
	stateParam := q.Get("state")
	nonce := q.Get("nonce")
	codeChallenge := q.Get("code_challenge")
	codeChallengeMethod := q.Get("code_challenge_method")
	providerID := q.Get("provider")
	prompt := q.Get("prompt")
	maxAge := q.Get("max_age")
	// Optional tenant-client hint used ONLY to brand the login page
	// (/api/public/login-theme?client=…). Relying-party supplied and
	// deliberately unvalidated against the OAuth client — it selects
	// colours, nothing more, and an unknown value falls back to the
	// platform theme. Malformed values are dropped rather than rejected
	// so a bad hint can never break sign-in.
	clientHint := sanitizeClientHint(q.Get("client"))

	// `state` is mandatory for CSRF protection on the callback. Reject with
	// 400 (not a redirect) — we can't safely bounce the UA without it.
	if strings.TrimSpace(stateParam) == "" {
		writeOAuthError(w, http.StatusBadRequest, "invalid_request", "`state` parameter is required for CSRF protection")
		return
	}

	// Resolve and validate the client + redirect_uri BEFORE any errorRedirect.
	// RFC 6749 §4.1.2.1: when the client is unknown/invalid or the redirect_uri
	// is unregistered, we MUST NOT auto-redirect the user-agent to that URI
	// (open-redirect / phishing vector). Until redirect_uri is matched against
	// the client's registered set, every failure is a direct 4xx, not a bounce.
	client, err := s.findClient(r.Context(), clientID)
	switch {
	case err != nil:
		// A metadata client whose document is unacceptable is a 400 page,
		// never a redirect: its redirect_uris are not to be trusted.
		clientLookupError(err, http.StatusBadRequest).write(w)
		return
	case client == nil:
		writeOAuthError(w, http.StatusBadRequest, "unauthorized_client", "Unknown client")
		return
	case s.throttleClient(w, r, clientID):
		return
	case !client.Active:
		writeOAuthError(w, http.StatusBadRequest, "unauthorized_client", "Client is not active")
		return
	}
	if !redirectAllowed(client, redirectURI) {
		writeOAuthError(w, http.StatusBadRequest, "invalid_request", "Invalid redirect_uri")
		return
	}
	// Plane separation (docs/portal-identity-plan.md Phase 2.5 v2): a
	// portal-flagged client belongs to the portal identity plane and must
	// enter through /portal/authorize — otherwise a misconfigured portal
	// would silently authenticate PLATFORM users (with platform id_tokens)
	// instead of portal identities. Mirrors /portal/authorize refusing
	// ordinary clients.
	if client.PortalClientID != nil && *client.PortalClientID != "" {
		writeOAuthError(w, http.StatusBadRequest, "unauthorized_client", "Portal clients must use /portal/authorize")
		return
	}

	// redirect_uri is now validated against the client — from here on, errors
	// may safely bounce the user-agent back to it with OAuth error params.
	if responseType != "code" {
		s.errorRedirect(w, r, redirectURI, "unsupported_response_type", "Only 'code' response type is supported", stateParam)
		return
	}
	// The authorization-code flow starts here, so the client must be
	// permitted the authorization_code grant.
	if !grantAllowed(client, "authorization_code") {
		s.errorRedirect(w, r, redirectURI, "unauthorized_client", "Client is not permitted to use the authorization_code grant", stateParam)
		return
	}
	if client.PKCERequired && codeChallenge == "" {
		s.errorRedirect(w, r, redirectURI, "invalid_request", "PKCE code_challenge is required", stateParam)
		return
	}
	// Only S256 is offered (discovery advertises S256 only). "plain" is refused
	// per the OAuth 2.0 Security BCP — it offers no protection against a code
	// interceptor who also sees the challenge.
	if codeChallengeMethod != "" && codeChallengeMethod != "S256" {
		s.errorRedirect(w, r, redirectURI, "invalid_request", "Only the S256 code_challenge_method is supported", stateParam)
		return
	}
	// A metadata client registers no scopes: what it asks for is intersected
	// with the person's permissions and shown on the consent page.
	if scope != "" && !client.MetadataDocument {
		if invalid := invalidScopes(scope, client.Scopes); len(invalid) > 0 {
			s.errorRedirect(w, r, redirectURI, "invalid_scope", "Invalid scope(s): "+strings.Join(invalid, ", "), stateParam)
			return
		}
	}
	// The resource the token is for (RFC 8707, docs/mcp-auth-spec.md section
	// 3): absent or the issuer is the platform; anything else must be declared
	// by an application, and a registered client must be allowed to ask for
	// it in a person's name.
	resource, rerr := s.requestedResource(r.Context(), q["resource"])
	if rerr != nil {
		s.errorRedirect(w, r, redirectURI, rerr.Code, derefOr(rerr.Description, ""), stateParam)
		return
	}
	if resource == nil && client.MetadataDocument {
		s.errorRedirect(w, r, redirectURI, "invalid_target", "A client identified by a metadata document must name the resource it wants a token for", stateParam)
		return
	}
	if resource != nil && !resourceAllowedFor(client, resource) {
		s.errorRedirect(w, r, redirectURI, "invalid_target", "This client may not request a token for that resource", stateParam)
		return
	}
	resourceParam := q.Get("resource")

	// Resolve the session once. A session older than max_age must
	// re-authenticate (OIDC Core §3.1.2.1), so treat it as stale below.
	sessTok, sessOldName := s.sessionToken(r)
	var sessSubject string
	var sessIssuedAt time.Time
	sessOK := false
	if sessTok != "" && s.ValidateSession != nil {
		sessSubject, sessIssuedAt, sessOK = s.ValidateSession(r.Context(), sessTok, sessOldName)
	}
	sessionStale := sessOK && maxAgeExceeded(maxAge, sessIssuedAt)

	// prompt handling (OIDC Core §3.1.2.1).
	forceLogin := false
	switch prompt {
	case "none":
		// prompt=none forbids any UI — a missing or stale session is an error.
		if !sessOK || sessionStale {
			s.errorRedirect(w, r, redirectURI, "login_required", "User is not authenticated", stateParam)
			return
		}
	case "login":
		forceLogin = true
	}

	// Authenticated, fresh session → issue the code immediately.
	if !forceLogin && sessOK && !sessionStale {
		if client.MetadataDocument {
			// Never a code without the person's consent, given each time
			// (docs/mcp-auth-spec.md section 4.6).
			if prompt == "none" {
				s.errorRedirect(w, r, redirectURI, "consent_required", "This client needs the person's consent each time", stateParam)
				return
			}
			s.startConsent(w, r, consentRequest{
				client: client, subject: sessSubject, authTime: sessIssuedAt, resource: resource,
				scope: scope, redirectURI: redirectURI, state: stateParam, nonce: nonce,
				codeChallenge: codeChallenge, codeChallengeMethod: codeChallengeMethod,
			})
			return
		}
		code := grantstore.NewAuthorizationCode(randomString(64), ids.OAuthClientID(clientID), sessSubject, redirectURI)
		code.Scope = strPtrOrNil(scope)
		code.Nonce = strPtrOrNil(nonce)
		code.State = strPtrOrNil(stateParam)
		// The session's issue time IS the authentication time — the same value
		// max_age was just checked against. Carrying it on the code means the
		// id_token's auth_time reports when the user actually signed in rather
		// than when the token happened to be minted.
		code.AuthTime = sessIssuedAt
		if resource != nil {
			// A token the person holds no permission for is refused now,
			// not at redemption (docs/mcp-auth-spec.md section 3.3).
			if denied := s.refuseEmptyResourceGrant(w, r, sessSubject, resource, scope, redirectURI, stateParam); denied {
				return
			}
			code.Resource = &resource.URI
		}
		if codeChallenge != "" {
			// Persist the challenge binding unconditionally so PKCE can never be
			// silently stripped by omitting the method — which would otherwise
			// pass the PKCERequired gate above yet store nothing, letting an
			// intercepted code be redeemed without a verifier. An absent method
			// defaults to S256 (not RFC 7636's "plain", which we no longer
			// offer), so a challenge without an explicit method is treated as the
			// secure variant every modern client already uses.
			method := codeChallengeMethod
			if method == "" {
				method = "S256"
			}
			code.CodeChallenge = &codeChallenge
			code.CodeChallengeMethod = &method
		}
		if err := s.AuthCodes.Insert(r.Context(), code); err != nil {
			s.errorRedirect(w, r, redirectURI, "server_error", "Failed to create authorization code", stateParam)
			return
		}
		redirectURL := redirectURI + querySep(redirectURI) + "code=" + pctEncode(code.Code) + "&state=" + pctEncode(stateParam) + s.issParam()
		http.Redirect(w, r, redirectURL, http.StatusTemporaryRedirect) //nolint:gosec // G710: redirectURL is built from a redirect_uri already validated against the client's registered URIs
		return
	}

	if providerID != "" {
		// Direct-IdP entry (docs/portal-identity-plan.md): the downstream app
		// pre-selected an upstream IdP (e.g. a portal's "Login with Acme SSO"
		// button), so skip the SPA login page and chain straight into the OIDC
		// bridge. The bridge stashes these oauth_* params in its login state
		// and, after the IdP callback establishes the session, resumes this
		// /oauth/authorize request so the app receives its code — the same
		// chaining contract the SPA uses. An unknown/misconfigured provider is
		// rejected by the bridge at login start (fail closed, no IdP redirect).
		bridgeURL := "/auth/oidc/login?provider_id=" + pctEncode(providerID) +
			"&oauth_client_id=" + pctEncode(clientID) +
			"&oauth_redirect_uri=" + pctEncode(redirectURI) +
			"&oauth_state=" + pctEncode(stateParam)
		if scope != "" {
			bridgeURL += "&oauth_scope=" + pctEncode(scope)
		}
		if codeChallenge != "" {
			bridgeURL += "&oauth_code_challenge=" + pctEncode(codeChallenge)
		}
		if codeChallengeMethod != "" {
			bridgeURL += "&oauth_code_challenge_method=" + pctEncode(codeChallengeMethod)
		}
		if nonce != "" {
			bridgeURL += "&oauth_nonce=" + pctEncode(nonce)
		}
		if resourceParam != "" {
			bridgeURL += "&oauth_resource=" + pctEncode(resourceParam)
		}
		http.Redirect(w, r, bridgeURL, http.StatusTemporaryRedirect)
		return
	}

	// Not authenticated → stash the request and bounce to the SPA login page.
	// (The provider-direct branch above skips the stash: the bridge's login
	// state carries the whole OAuth chain, and nothing consumes pending-auth
	// rows — the stash exists for wire compatibility.)
	pending := &grantstore.PendingAuth{
		ClientID:            clientID,
		RedirectURI:         redirectURI,
		Scope:               strPtrOrNil(scope),
		CodeChallenge:       strPtrOrNil(codeChallenge),
		CodeChallengeMethod: strPtrOrNil(codeChallengeMethod),
		Nonce:               strPtrOrNil(nonce),
		Resource:            strPtrOrNil(resourceParam),
		CreatedAt:           time.Now().UTC(),
	}
	if err := s.PendingAuth.Insert(r.Context(), stateParam, pending); err != nil {
		s.errorRedirect(w, r, redirectURI, "server_error", "Internal error", stateParam)
		return
	}

	// Redirect to the SPA login page with the OAuth params so it can rebuild
	// the authorize URL after the user signs in.
	loginURL := "/auth/login?oauth=true&response_type=code" +
		"&client_id=" + pctEncode(clientID) +
		"&redirect_uri=" + pctEncode(redirectURI) +
		"&state=" + pctEncode(stateParam)
	if scope != "" {
		loginURL += "&scope=" + pctEncode(scope)
	}
	if codeChallenge != "" {
		loginURL += "&code_challenge=" + pctEncode(codeChallenge)
	}
	if codeChallengeMethod != "" {
		loginURL += "&code_challenge_method=" + pctEncode(codeChallengeMethod)
	}
	if nonce != "" {
		loginURL += "&nonce=" + pctEncode(nonce)
	}
	if resourceParam != "" {
		loginURL += "&resource=" + pctEncode(resourceParam)
	}
	if clientHint != "" {
		loginURL += "&client=" + pctEncode(clientHint)
	}
	http.Redirect(w, r, loginURL, http.StatusTemporaryRedirect)
}

// refuseEmptyResourceGrant redirects with access_denied, and reports true,
// when the signed-in principal holds no permission of the resource's
// application within the requested scope; a lookup failure is server_error.
func (s *State) refuseEmptyResourceGrant(w http.ResponseWriter, r *http.Request, subject string, resource *oauthresource.Resource, scope, redirectURI, stateParam string) bool {
	if s.Principals == nil {
		s.errorRedirect(w, r, redirectURI, "server_error", "Internal error", stateParam)
		return true
	}
	p, err := s.Principals.FindByID(r.Context(), ids.PrincipalID(subject))
	if err != nil || p == nil {
		s.errorRedirect(w, r, redirectURI, "server_error", "Internal error", stateParam)
		return true
	}
	_, _, err = s.resourceGrant(r.Context(), p, resource, scope)
	switch {
	case errors.Is(err, errEmptyGrant):
		s.errorRedirect(w, r, redirectURI, "access_denied", "You hold no permission of the application this resource belongs to", stateParam)
		return true
	case err != nil:
		s.errorRedirect(w, r, redirectURI, "server_error", "Internal error", stateParam)
		return true
	}
	return false
}

// redirectAllowed is the redirect_uri check for /oauth/authorize: the general
// matcher for every client, plus the RFC 8252 loopback-port exception for the
// built-in fcdev client ONLY (keyed on its fixed client_id, so no other
// client, however it is registered in the console, can use it).
func redirectAllowed(client *auth.OAuthClient, redirectURI string) bool {
	if client.MetadataDocument {
		return clientmetadata.RedirectAllowed(redirectURI, client.RedirectURIs)
	}
	if MatchRedirectURI(redirectURI, client.RedirectURIs) {
		return true
	}
	return client.ClientID == auth.FcdevCLIClientID &&
		MatchLoopbackRedirectURI(redirectURI, client.RedirectURIs)
}

// clientHintPattern mirrors the client identifier slug rule enforced at
// creation (lowercase alphanumeric with interior hyphens).
var clientHintPattern = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]*[a-z0-9])?$`)

// sanitizeClientHint returns the login-page branding hint when it looks
// like a client identifier, or "" when it does not. Anything unexpected is
// discarded silently: the hint is cosmetic, so a malformed value must
// degrade to the platform theme rather than fail the authorize request.
func sanitizeClientHint(v string) string {
	v = strings.TrimSpace(v)
	if len(v) == 0 || len(v) > 64 || !clientHintPattern.MatchString(v) {
		return ""
	}
	return v
}

// sessionToken pulls the session JWT from the session cookie (__Host-fc_session,
// else the old fc_session; oldName says which). It does NOT
// fall back to an Authorization: Bearer header: an API access token is not a
// browser sign-in, and accepting one here would let any bearer holder turn
// itself into an authorization code (and from there a full-authority token and
// refresh family).
func (s *State) sessionToken(r *http.Request) (token string, oldName bool) {
	return platformmw.ReadSessionCookie(r)
}

// maxAgeExceeded reports whether the OIDC max_age (seconds) has elapsed
// since the session token was issued. An absent/invalid max_age, or an
// unknown issue time, is treated as "not exceeded" (lenient — max_age is
// optional and we never want to gratuitously force re-login).
func maxAgeExceeded(maxAge string, issuedAt time.Time) bool {
	if maxAge == "" || issuedAt.IsZero() {
		return false
	}
	secs, err := strconv.Atoi(maxAge)
	if err != nil || secs < 0 {
		return false
	}
	return time.Since(issuedAt) > time.Duration(secs)*time.Second
}

// ─── helpers ─────────────────────────────────────────────────────────────

// errorRedirect bounces the user-agent back to redirect_uri with the OAuth
// error params (302-equivalent temporary redirect) and the issuer (RFC 9207).
func (s *State) errorRedirect(w http.ResponseWriter, r *http.Request, redirectURI, errCode, desc, state string) {
	url := redirectURI + querySep(redirectURI) + "error=" + pctEncode(errCode) + "&error_description=" + pctEncode(desc)
	if state != "" {
		url += "&state=" + pctEncode(state)
	}
	url += s.issParam()
	http.Redirect(w, r, url, http.StatusTemporaryRedirect) //nolint:gosec // G710: error redirect to the client's validated redirect_uri
}

// issParam is the "&iss=" member every authorization response carries (RFC
// 9207, docs/mcp-auth-spec.md section 5.2): it tells a client that talks to
// several authorization servers which one answered, so a response cannot be
// passed off as another server's (mix-up). Empty when no issuer is configured.
func (s *State) issParam() string {
	if s.BaseURL == "" {
		return ""
	}
	return "&iss=" + pctEncode(s.BaseURL)
}

// querySep returns the separator to append query params to redirectURI: "&"
// when the URI already carries a query component (RFC 6749 §3.1.2 permits a
// registered redirect endpoint to include its own query, which the AS must
// preserve rather than clobber with a second "?"), otherwise "?".
func querySep(redirectURI string) string {
	if strings.Contains(redirectURI, "?") {
		return "&"
	}
	return "?"
}

func invalidScopes(scope string, clientScopes []string) []string {
	standard := map[string]bool{"openid": true, "profile": true, "email": true, "offline_access": true}
	var invalid []string
	for sc := range strings.FieldsSeq(scope) {
		if standard[sc] {
			continue
		}
		found := slices.Contains(clientScopes, sc)
		if !found {
			invalid = append(invalid, sc)
		}
	}
	return invalid
}

func strPtrOrNil(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// randomString returns a URL-safe random string built from n bytes of
// crypto entropy (base64url, no padding — length ≈ 4n/3). The previous
// charset[b%62] mapping was modulo-biased (256 % 62 ≠ 0 over-weights the
// first 8 charset entries) and silently discarded rand.Read errors; raw
// bytes through base64 are unbiased, and the panic matches the bridge's
// randString posture — a failed CSPRNG is not a condition to limp past
// while minting authorization codes.
func randomString(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic("crypto/rand failed: " + err.Error())
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

// pctEncode percent-encodes per RFC 3986 (unreserved set preserved;
// space → %20, not '+').
func pctEncode(s string) string {
	const hex = "0123456789ABCDEF"
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c >= 'A' && c <= 'Z', c >= 'a' && c <= 'z', c >= '0' && c <= '9',
			c == '-', c == '_', c == '.', c == '~':
			b.WriteByte(c)
		default:
			b.WriteByte('%')
			b.WriteByte(hex[c>>4])
			b.WriteByte(hex[c&0x0F])
		}
	}
	return b.String()
}

// throttleClient charges the cluster-wide per-client_id bucket and writes the
// 429 when it is exhausted. It is called only once client_id has resolved to
// an existing client: an unknown client_id is attacker-chosen, so charging it
// would let one address spend a real client's bucket and 429 its users. An
// unknown id is limited by the per-IP limit alone.
func (s *State) throttleClient(w http.ResponseWriter, r *http.Request, clientID string) bool {
	if rej := ratelimit.Enforce(r.Context(), s.RateLimit, ratelimit.BucketOAuthAuthorizeClient, clientID, s.RateLimitPolicies.OAuthAuthorizeClient); rej != nil {
		ratelimit.WriteTooManyRequests(w, rej.RetryAfterSecs, "rate limit exceeded")
		return true
	}
	return false
}
