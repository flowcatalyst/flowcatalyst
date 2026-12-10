// Package login wires the SPA's session-cookie authentication surface:
//
//	POST /auth/check-domain     — does this email use password or SSO?
//	POST /auth/login            — password → session cookie + JSON principal
//	POST /auth/logout           — clear the session cookie
//	GET  /auth/me               — read the current cookie, return principal
//
// The session cookie
// is a JWT minted via provider.MintSessionToken so the existing
// platformmw.Authenticator can verify it identically to a Bearer
// Authorization header.
package login

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/flowcatalyst/flowcatalyst-go/internal/ids"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/audit"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/auth/authservice"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/auth/grantstore"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/auth/loginbackoff"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/auth/mfatoken"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/auth/passwordhash"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/auth/provider"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/auth/twofa"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/emaildomainmapping"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/identityprovider"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/loginattempt"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/mfa"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/notify"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/principal"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/auth"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/httperror"
	platformmw "github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/middleware"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/ratelimit"
	"github.com/flowcatalyst/go-sdk/usecase"
)

// SessionTTL is the session cookie (and session JWT) lifetime. Default 24h;
// fc-server sets it once at startup from OIDC_SESSION_TTL, before any route
// that reads it is wired.
var SessionTTL = 24 * time.Hour

// Config bundles the dependencies the handlers need.
type Config struct {
	Provider          *provider.Provider
	Principals        *principal.Repository
	Mappings          *emaildomainmapping.Repository
	IdentityProviders *identityprovider.Repository

	// RefreshTokens + Auth back POST /auth/refresh (dashboard refresh-token
	// rotation). Optional: when either is nil the route is not registered.
	RefreshTokens *grantstore.RefreshTokenRepository
	Auth          *authservice.AuthService

	// CookieSecure flips the cookie Secure flag. False in fcdev (HTTP
	// localhost). True in fc-server (HTTPS).
	CookieSecure bool

	// OnSignOut, when set, is called with the request of every sign-out (before the cookie is
	// cleared), so the push gateway can end the signed-out principal's streams. Optional.
	OnSignOut func(r *http.Request)

	// LoginAttempts records USER_LOGIN outcomes and feeds the brute-force
	// backoff. Optional (nil disables backoff + recording).
	LoginAttempts *loginattempt.Repository
	// BackoffPolicy tunes the failed-login backoff/ceiling.
	BackoffPolicy loginbackoff.Policy

	// MFA + MFATokens back the 2FA flow. When MFA or MFATokens is nil the
	// /auth/2fa/* routes are not mounted and login never challenges (2FA
	// disabled). A passkey does NOT exempt the password path: a passkey user
	// who chooses to sign in with a password must still complete 2FA — so the
	// webauthn repo plays no part here (passkey LOGIN bypasses 2FA on its own
	// route).
	MFA       *mfa.Service
	MFATokens *mfatoken.Issuer
	// Notifier sends best-effort 2FA security emails (enrolled, recovery codes,
	// trusted device). Optional — nil is a safe no-op.
	Notifier *notify.Notifier
	// Audit (optional) records 2FA state changes (enroll / remove / regenerate)
	// to the audit trail. Challenge success/failure is already in login attempts.
	Audit *audit.Repository
	// PendingTokenTTL / EnrollTokenTTL bound the short-lived between-step
	// tokens. Zero falls back to defaults (10m / 30m).
	PendingTokenTTL time.Duration
	EnrollTokenTTL  time.Duration

	// CredentialGuard (optional) wraps POST /auth/login and the public
	// /auth/2fa/* routes, the ones that sign a browser in: the server passes
	// platformmw.CredentialCSRF (login CSRF). Nil mounts them unguarded.
	CredentialGuard func(http.Handler) http.Handler
	// SignInLimit (optional) is the per-IP limiter in front of the same
	// routes as CredentialGuard (and outside it): each request can spend an
	// Argon2id verify. Nil mounts them unlimited.
	SignInLimit func(http.Handler) http.Handler
	// CheckDomainGuard (optional) wraps both methods of /auth/check-domain —
	// the server passes the per-IP rate limiter. Nil mounts it unguarded.
	CheckDomainGuard func(http.Handler) http.Handler
}

// Endpoint is the bag of HTTP handlers.
type Endpoint struct {
	cfg Config
	// tf is the second-factor flow (nil when MFA isn't wired).
	tf *TwoFactor
}

// New builds an Endpoint.
func New(cfg Config) *Endpoint {
	e := &Endpoint{cfg: cfg}
	if cfg.MFA != nil {
		e.tf = &TwoFactor{
			MFA:      cfg.MFA,
			Policy:   twofa.Policy{Mappings: cfg.Mappings, IDPs: cfg.IdentityProviders},
			Attempts: cfg.LoginAttempts, Backoff: cfg.BackoffPolicy,
			Notifier: cfg.Notifier, Audit: cfg.Audit,
			CookieSecure:    cfg.CookieSecure,
			PendingTokenTTL: cfg.PendingTokenTTL, EnrollTokenTTL: cfg.EnrollTokenTTL,
		}
		// Interface fields stay nil (not a typed nil) when unwired.
		if cfg.MFATokens != nil {
			e.tf.Tokens = cfg.MFATokens
		}
		if cfg.Principals != nil {
			e.tf.Principals = cfg.Principals
		}
		if cfg.Provider != nil {
			e.tf.Sessions = cfg.Provider
		}
	}
	return e
}

// RegisterRoutes mounts the four endpoints on r. Convenience that calls
// both RegisterPublicRoutes and RegisterAuthenticatedRoutes on the same
// router — callers that DON'T put the router behind an auth middleware
// can use this. fc-server/fcdev split the two to keep check-domain +
// login outside the auth gate.
func (e *Endpoint) RegisterRoutes(r chi.Router) {
	e.RegisterPublicRoutes(r)
	e.RegisterAuthenticatedRoutes(r)
}

// RegisterPublicRoutes mounts the endpoints that must be reachable
// without an existing session:
//
//	POST /auth/check-domain  — pre-flight to choose password vs SSO
//	POST /auth/login         — issues the session cookie
//	POST /auth/logout        — accepts stale/missing cookies (clears anyway)
//
// Callers should mount these OUTSIDE any bearer-token middleware so a
// stale fc_session cookie from a previous run doesn't 401 the request
// before the SPA can re-authenticate.
func (e *Endpoint) RegisterPublicRoutes(r chi.Router) {
	cd := r
	if e.cfg.CheckDomainGuard != nil {
		cd = r.With(e.cfg.CheckDomainGuard)
	}
	cd.Post("/auth/check-domain", e.handleCheckDomain)
	// GET variant is a distinct
	// (legacy) query-param shape. See handleCheckDomainQuery.
	cd.Get("/auth/check-domain", e.handleCheckDomainQuery)
	// The routes that sign a browser in take the credential guard (login
	// CSRF: JSON only, refused when a browser says another origin sent it).
	// Logout issues nothing, check-domain reads, and refresh answers tokens
	// in the body without a cookie, so they are not guarded.
	signIn := r
	if e.cfg.SignInLimit != nil {
		// Outermost: shed an over-limit address before the CSRF check or any
		// body parsing, let alone a password verify.
		signIn = signIn.With(e.cfg.SignInLimit)
	}
	if e.cfg.CredentialGuard != nil {
		signIn = signIn.With(e.cfg.CredentialGuard)
	}
	signIn.Post("/auth/login", e.handleLogin)
	r.Post("/auth/logout", e.handleLogout)
	// 2FA challenge + enrollment endpoints (no-op when MFA isn't wired).
	e.RegisterTwoFactorRoutes(signIn)
	// /auth/refresh rotates a refresh token without an existing session, so
	// it lives on the public router. Only mounted when its deps are wired.
	if e.cfg.RefreshTokens != nil && e.cfg.Auth != nil {
		r.Post("/auth/refresh", e.handleRefresh)
	}
}

// RegisterAuthenticatedRoutes mounts the endpoint that requires an
// authenticated context. Mount on a router scoped to the auth middleware
// so the AuthContext is populated by the time handleMe runs.
func (e *Endpoint) RegisterAuthenticatedRoutes(r chi.Router) {
	r.Get("/auth/me", e.handleMe)
	// Self-service password change (Profile screen). Requires the current
	// password and — when the user has 2FA enrolled — a current second factor.
	r.Post("/auth/change-password", e.handleChangePassword)
	r.Post("/auth/change-password/send-email-code", e.handleChangePasswordSendEmailCode)
	// Recent sign-in activity for the Profile screen's session view.
	r.Get("/auth/login-history", e.handleLoginHistory)
	// Session-gated 2FA self-service (Profile screen). No-op when MFA unwired.
	e.RegisterTwoFactorSelfServiceRoutes(r)
}

// ── /auth/check-domain ───────────────────────────────────────────────────

// checkDomainResponse matches what the SPA expects (auth.ts):
//
//	{ "authMethod": "internal" | "external", "loginUrl"?, "idpIssuer"?, "passwordSetupRequired"? }
type checkDomainResponse struct {
	AuthMethod string `json:"authMethod"`
	LoginURL   string `json:"loginUrl,omitempty"`
	IDPIssuer  string `json:"idpIssuer,omitempty"`
	// PasswordSetupRequired is true when this is an internal (password) USER
	// principal who has never set a password — an application created them
	// via the SDK with the invite email suppressed. The SPA offers "Create
	// your password" (which emails a set-password link — see
	// POST /auth/password-setup/request) instead of a password prompt.
	// Never set on the "external" branch.
	PasswordSetupRequired bool `json:"passwordSetupRequired,omitempty"`
}

func (e *Endpoint) handleCheckDomain(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Email string `json:"email"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		httperror.Write(w, httperror.BadRequest("INVALID_JSON", err.Error()))
		return
	}
	email := strings.TrimSpace(body.Email)
	if email == "" {
		httperror.Write(w, httperror.BadRequest("EMAIL_REQUIRED", "email is required"))
		return
	}
	at := strings.IndexByte(email, '@')
	if at < 0 || at == len(email)-1 {
		// Don't leak that the domain is malformed — fall back to internal
		// so the SPA shows a password prompt.
		writeJSON(w, http.StatusOK, e.withPasswordSetupRequired(r, checkDomainResponse{AuthMethod: "internal"}, email))
		return
	}
	domain := strings.ToLower(email[at+1:])

	edm, err := e.cfg.Mappings.FindByEmailDomain(r.Context(), domain)
	if err != nil || edm == nil {
		writeJSON(w, http.StatusOK, e.withPasswordSetupRequired(r, checkDomainResponse{AuthMethod: "internal"}, email))
		return
	}
	idp, err := e.cfg.IdentityProviders.FindByID(r.Context(), edm.IdentityProviderID)
	if err != nil || idp == nil {
		writeJSON(w, http.StatusOK, e.withPasswordSetupRequired(r, checkDomainResponse{AuthMethod: "internal"}, email))
		return
	}

	resp := checkDomainResponse{AuthMethod: "internal"}
	if idp.Type == identityprovider.TypeOIDC {
		resp.AuthMethod = "external"
		// LoginURL points to the OIDC bridge at
		// /auth/oidc/login. Pass the domain (not email) so we don't
		// leak the local-part through the redirect chain.
		resp.LoginURL = "/auth/oidc/login?domain=" + encodeURI(domain)
		if idp.OIDCIssuerURL != nil {
			resp.IDPIssuer = *idp.OIDCIssuerURL
		}
	} else {
		resp = e.withPasswordSetupRequired(r, resp, email)
	}
	writeJSON(w, http.StatusOK, resp)
}

// withPasswordSetupRequired sets PasswordSetupRequired on resp when email
// resolves (case-insensitively) to an internal (password) USER principal who
// has never set a password: Active, UserIdentity != nil,
// UserIdentity.PasswordHash == nil, no linked ExternalIdentity, and not
// provisioned via OIDC (UserIdentity.Provider != "OIDC"). Only called on
// branches where authMethod is already "internal" — never set alongside
// "external".
//
// This is a UX hint, not a security decision: any lookup error, or a hit
// against the login rate limiter, fails towards the ordinary password
// prompt (flag omitted) rather than surfacing the eligibility check itself
// as a signal.
func (e *Endpoint) withPasswordSetupRequired(r *http.Request, resp checkDomainResponse, email string) checkDomainResponse {
	if e.cfg.Principals == nil {
		return resp
	}
	email = strings.ToLower(strings.TrimSpace(email))
	if email == "" {
		return resp
	}
	// check-domain has no failure/success outcome of its own to record
	// against, so there's no dedicated per-email limiter for it. Reuse the
	// login package's existing per-(email, IP) brute-force backoff
	// read-only, as the general login rate limiter, to throttle this
	// account-existence signal the same way a wrong password would be.
	if e.cfg.LoginAttempts != nil {
		if d, err := loginbackoff.Check(r.Context(), e.cfg.LoginAttempts, e.cfg.BackoffPolicy, email, clientIP(r)); err == nil && !d.Allowed {
			return resp
		}
	}
	p, err := e.cfg.Principals.FindByEmail(r.Context(), email)
	if err != nil || p == nil {
		return resp
	}
	resp.PasswordSetupRequired = isPasswordSetupEligible(p)
	return resp
}

// isPasswordSetupEligible reports whether p is an internal (password) USER
// principal who has never set a password: Active, UserIdentity != nil,
// UserIdentity.PasswordHash == nil, no linked ExternalIdentity, and not
// provisioned via OIDC (UserIdentity.Provider != "OIDC"). Pulled out as a
// pure predicate so the rule is unit-testable without a principal
// repository/DB. Kept in lockstep with
// passwordresetapi.passwordSetupEligible — the two endpoints must agree on
// who gets the "create your password" offer.
func isPasswordSetupEligible(p *principal.Principal) bool {
	if p == nil || !p.Active || !p.IsUser() || p.UserIdentity == nil {
		return false
	}
	if p.UserIdentity.PasswordHash != nil || p.ExternalIdentity != nil {
		return false
	}
	if p.UserIdentity.Provider != nil && *p.UserIdentity.Provider == "OIDC" {
		return false
	}
	return true
}

// ── GET /auth/check-domain (legacy query variant) ─────────────────────────

// domainCheckResponse is the legacy GET wire shape:
// {domain, authMethod, providerId?, authorizationUrl?} with authMethod in
// SCREAMING_SNAKE_CASE (INTERNAL|OIDC). Distinct from checkDomainResponse
// (the POST variant the SPA uses, which returns authMethod internal|external
// + loginUrl). Kept for parity with clients that use the GET form.
type domainCheckResponse struct {
	Domain           string  `json:"domain"`
	AuthMethod       string  `json:"authMethod"`
	ProviderID       *string `json:"providerId,omitempty"`
	AuthorizationURL *string `json:"authorizationUrl,omitempty"`
}

func (e *Endpoint) handleCheckDomainQuery(w http.ResponseWriter, r *http.Request) {
	email := r.URL.Query().Get("email")
	domain := ""
	if at := strings.IndexByte(email, '@'); at >= 0 && at < len(email)-1 {
		domain = strings.ToLower(email[at+1:])
	}
	resp := domainCheckResponse{Domain: domain, AuthMethod: "INTERNAL"}
	if domain != "" {
		if edm, err := e.cfg.Mappings.FindByEmailDomain(r.Context(), domain); err == nil && edm != nil {
			if idp, err := e.cfg.IdentityProviders.FindByID(r.Context(), edm.IdentityProviderID); err == nil && idp != nil {
				pid := idp.ID
				resp.ProviderID = &pid
				if idp.Type == identityprovider.TypeOIDC {
					resp.AuthMethod = "OIDC"
				}
				if idp.OIDCIssuerURL != nil {
					au := strings.TrimRight(*idp.OIDCIssuerURL, "/") + "/authorize"
					resp.AuthorizationURL = &au
				}
			}
		}
	}
	writeJSON(w, http.StatusOK, resp)
}

// ── POST /auth/refresh ─────────────────────────────────────────────────────

type refreshRequest struct {
	RefreshToken string `json:"refreshToken"`
}

// tokenRefreshResponse is the /auth/refresh wire shape (camelCase).
type tokenRefreshResponse struct {
	AccessToken  string `json:"accessToken"`
	TokenType    string `json:"tokenType"`
	ExpiresIn    int64  `json:"expiresIn"`
	RefreshToken string `json:"refreshToken"`
}

// errOAuthBoundToken rejects OAuth-client-bound tokens on /auth/refresh: this
// endpoint performs no client authentication, so accepting a bound token here
// would bypass the client-binding check the /oauth/token refresh grant
// enforces (a stolen confidential-client token could be refreshed without the
// client secret). Bound tokens must refresh via /oauth/token.
var errOAuthBoundToken = errors.New("token is bound to an OAuth client")

// handleRefresh exchanges a refresh token for a new access+refresh pair,
// rotating the presented token via the shared grantstore.Rotate (reuse
// detection + family tracking + scope/client lineage — same contract as the
// /oauth/token refresh grant).
func (e *Endpoint) handleRefresh(w http.ResponseWriter, r *http.Request) {
	var req refreshRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httperror.Write(w, httperror.BadRequest("INVALID_JSON", err.Error()))
		return
	}
	if req.RefreshToken == "" {
		writeUnauthorized(w, "Invalid or expired refresh token")
		return
	}

	res, err := grantstore.Rotate(r.Context(), e.cfg.RefreshTokens, req.RefreshToken,
		func(stored *grantstore.RefreshToken) error {
			if stored.OAuthClientID != nil {
				return errOAuthBoundToken
			}
			return nil
		})
	if errors.Is(err, errOAuthBoundToken) {
		writeUnauthorized(w, "Token was not issued to this client")
		return
	}
	if err != nil {
		httperror.Write(w, err)
		return
	}
	if res.Stored == nil {
		writeUnauthorized(w, "Invalid or expired refresh token")
		return
	}

	p, err := e.cfg.Principals.FindByID(r.Context(), ids.PrincipalID(res.Stored.PrincipalID))
	if err != nil {
		httperror.Write(w, err)
		return
	}
	if p == nil {
		writeUnauthorized(w, "Invalid or expired refresh token")
		return
	}
	if !p.Active {
		writeUnauthorized(w, "Account is not active")
		return
	}

	accessToken, err := e.cfg.Auth.GenerateAccessToken(p)
	if err != nil {
		httperror.Write(w, err)
		return
	}

	writeJSON(w, http.StatusOK, tokenRefreshResponse{
		AccessToken:  accessToken,
		TokenType:    "Bearer",
		ExpiresIn:    e.cfg.Auth.AccessTokenTTLSecs(),
		RefreshToken: res.NewRaw,
	})
}

// ── /auth/login ──────────────────────────────────────────────────────────

type loginRequest struct {
	Email      string `json:"email"`
	Password   string `json:"password"`
	RememberMe bool   `json:"rememberMe"`
}

// loginResponse is the login body the SPA expects,
// extended with `permissions` so route guards can run without a
// follow-up round-trip: the flattened permission set gives the SPA's
// permission store + router guards what they need at sign-in.
type loginResponse struct {
	// Status is "ok" for a completed login. The 2FA-pending responses use
	// twoFactorResponse with status "mfa_required" / "enrollment_required".
	Status      string   `json:"status"`
	PrincipalID string   `json:"principalId"`
	Name        string   `json:"name"`
	Email       string   `json:"email"`
	Roles       []string `json:"roles"`
	Permissions []string `json:"permissions"`
	ClientID    *string  `json:"clientId"`
	// Tier, Clients, Applications, and AllApplications describe the caller's
	// effective tenancy and application reach (omitted when empty/false on
	// responses that don't populate them).
	Tier            string   `json:"tier,omitempty"`
	Clients         []string `json:"clients,omitempty"`
	Applications    []string `json:"applications,omitempty"`
	AllApplications bool     `json:"allApplications,omitempty"`
	// RecoveryCodes is populated only by the enroll-and-complete path, the one
	// time a freshly-generated backup-code set is returned to the user.
	RecoveryCodes []string `json:"recoveryCodes,omitempty"`
	// SsoManaged is true when the account authenticates through a federated
	// identity provider (linked external identity, or email domain mapped to
	// an OIDC provider). The SPA hides password self-service for such users;
	// /auth/change-password enforces the same rule server-side.
	SsoManaged bool `json:"ssoManaged"`
}

// buildPermissionList flattens the principal's roles into the permission
// list the SPA expects. Adds the literal "*" sentinel when the user
// holds the global wildcard so the SPA's `permissions.includes("*")`
// fast-path (in router/guards.ts) accepts the user without needing to
// duplicate the 4-segment pattern-matching here.
func buildPermissionList(claims *provider.Claims) []string {
	if claims == nil {
		return nil
	}
	return permissionList(claims.Permissions)
}

func permissionList(perms []string) []string {
	if len(perms) == 0 {
		return []string{}
	}
	out := append([]string(nil), perms...)
	if slices.Contains(perms, "platform:*:*:*") {
		out = append(out, "*")
	}
	return out
}

func (e *Endpoint) handleLogin(w http.ResponseWriter, r *http.Request) {
	var req loginRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httperror.Write(w, httperror.BadRequest("INVALID_JSON", err.Error()))
		return
	}
	// Lower-case up front so the backoff identifier matches across attempts:
	// emails are stored lower-cased (FindByEmail lower-cases for lookup), and
	// failures recorded under the typed casing would otherwise let an
	// attacker dodge the per-email ceiling by rotating case.
	email := strings.ToLower(strings.TrimSpace(req.Email))
	if email == "" || req.Password == "" {
		// Constant-shape error — don't leak which field is missing.
		writeUnauthorized(w, "Invalid credentials")
		return
	}
	ip := clientIP(r)

	// Brute-force backoff: per-(email, IP) exponential delay + per-email
	// global ceiling. Runs before credentials are evaluated.
	if e.cfg.LoginAttempts != nil {
		if d, err := loginbackoff.Check(r.Context(), e.cfg.LoginAttempts, e.cfg.BackoffPolicy, email, ip); err == nil && !d.Allowed {
			writeTooManyRequests(w, d.RetryAfterSecs)
			return
		}
	}

	// rejectInvalid records a failed USER_LOGIN attempt and returns 401.
	rejectInvalid := func() {
		e.recordAttempt(r.Context(), loginattempt.OutcomeFailure, email, nil, ip, "Invalid credentials")
		writeUnauthorized(w, "Invalid credentials")
	}

	// SSO enforcement: a domain mapped to an OIDC identity provider
	// authenticates there — the password path is closed even for users who
	// still carry a hash from before the domain moved. Without this,
	// check-domain only *steers* the SPA and "moved to SSO" is not a security
	// statement. The error is explicit (not the generic 401): the domain's
	// auth method is public knowledge via check-domain, so there is nothing
	// to hide, and the SPA can point the user at SSO.
	if at := strings.IndexByte(email, '@'); at >= 0 && at < len(email)-1 {
		domain := email[at+1:]
		if edm, derr := e.cfg.Mappings.FindByEmailDomain(r.Context(), domain); derr == nil && edm != nil {
			if idp, ierr := e.cfg.IdentityProviders.FindByID(r.Context(), edm.IdentityProviderID); ierr == nil && idp != nil && idp.Type == identityprovider.TypeOIDC {
				e.recordAttempt(r.Context(), loginattempt.OutcomeFailure, email, nil, ip, "SSO required")
				httperror.Write(w, usecase.Authorization("SSO_REQUIRED",
					"This email domain signs in through its identity provider; password login is disabled"))
				return
			}
		}
	}

	p, err := e.cfg.Principals.FindByEmail(r.Context(), email)
	if err != nil || p == nil || !p.Active || p.UserIdentity == nil || p.UserIdentity.PasswordHash == nil {
		// Spend the same Argon2id cost as a real verify so response time
		// doesn't reveal whether this email is registered (user-enumeration
		// timing oracle). Covers not-found, deactivated, and SSO-only (no
		// password hash) accounts alike.
		if cerr := passwordhash.EqualizeTimingContext(r.Context(), req.Password); cerr != nil {
			writeVerifyAborted(w, cerr)
			return
		}
		rejectInvalid()
		return
	}
	if err := passwordhash.VerifyContext(r.Context(), req.Password, *p.UserIdentity.PasswordHash); err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			writeVerifyAborted(w, err)
			return
		}
		rejectInvalid()
		return
	}

	// Transparent migration: if the stored hash is a legacy/foreign format (an
	// upstream Laravel bcrypt or argon2i hash, or off-params argon2id), re-encode
	// it to the native scheme now that we hold the plaintext. Best-effort — a
	// persist failure must not block a valid login.
	if passwordhash.NeedsRehash(*p.UserIdentity.PasswordHash) {
		if newHash, herr := passwordhash.Hash(req.Password); herr == nil {
			if uerr := e.cfg.Principals.UpdatePasswordHash(r.Context(), p.ID, newHash); uerr != nil {
				slog.Warn("password rehash persist failed; login continues", "principal", p.ID, "err", uerr)
			}
		}
	}

	// Same best-effort migration for a legacy mixed-case email: normalise it now
	// that the user has authenticated. No-op when already lower-case.
	if herr := e.cfg.Principals.LowercaseEmail(r.Context(), p); herr != nil {
		slog.Warn("email lowercase self-heal failed; login continues", "principal", p.ID, "err", herr)
	}

	// Second-factor gate. When MFA is wired and applies to this user, return a
	// pending/enrollment challenge instead of a session — the /auth/2fa/* flow
	// then completes the login (and records the success). We fail CLOSED: an
	// evaluation error denies rather than silently bypassing 2FA.
	if e.tf != nil && e.cfg.MFATokens != nil {
		handled, err := e.maybeChallenge2FA(w, r, p)
		if err != nil {
			slog.Error("2FA evaluation failed; denying login", "principal", p.ID, "err", err)
			writeJSON(w, http.StatusInternalServerError, map[string]any{
				"code":    "MFA_EVAL_FAILED",
				"message": "could not evaluate two-factor requirement",
			})
			return
		}
		if handled {
			return
		}
	}

	e.completeLogin(w, r, p)
}

// completeLogin completes a password sign-in that owes no second factor: the
// session cookie and the success record (issueSession, which the 2FA flow uses
// too), then the OK login payload.
func (e *Endpoint) completeLogin(w http.ResponseWriter, r *http.Request, p *principal.Principal) {
	if err := issueSession(w, r, e.cfg.Provider, e.cfg.LoginAttempts, e.cfg.CookieSecure, SessionTTL, p); err != nil {
		// The credentials already verified — a mint failure here is a
		// server-side fault (signing key missing/unreadable), not something the
		// caller can correct, so it must not be reported as a 400. Internal also
		// keeps the underlying error off the wire while still logging it.
		// Matches the webauthn login path, which classifies this as Internal.
		httperror.Write(w, usecase.Internal("MINT_FAILED", "failed to mint session token", err))
		return
	}
	e.writeLoginOK(w, r, p, nil)
}

// writeLoginOK writes the OK login payload for p, whose session cookie is
// already set. recoveryCodes is non-nil only on the enroll-and-complete path
// (the one time a freshly-generated backup-code set is surfaced).
func (e *Endpoint) writeLoginOK(w http.ResponseWriter, r *http.Request, p *principal.Principal, recoveryCodes []string) {
	email := emailOf(p)
	claims, err := e.cfg.Provider.ResolveClaims(r.Context(), string(p.ID))
	if err != nil {
		// Auth succeeded but we couldn't load roles/permissions — log
		// and continue with an empty permission list. The user is signed
		// in (cookie set) and can refresh; better than 500ing here.
		claims = &provider.Claims{}
	}
	roles := make([]string, 0, len(p.Roles))
	for _, ra := range p.Roles {
		roles = append(roles, ra.Role.String())
	}
	writeJSON(w, http.StatusOK, loginResponse{
		Status:        "ok",
		PrincipalID:   string(p.ID),
		Name:          p.Name,
		Email:         email,
		Roles:         roles,
		Permissions:   buildPermissionList(claims),
		ClientID:      ids.StringPtr(p.ClientID),
		RecoveryCodes: recoveryCodes,
		SsoManaged:    e.ssoManaged(r.Context(), p),
	})
}

// ssoManaged reports whether the account's credentials live with a federated
// identity provider rather than the platform: the principal carries a linked
// external identity, or its email domain is mapped to an OIDC provider — the
// same rule that closes the password login path in handleLogin. Such users
// manage any password at the provider, so password self-service is closed.
func (e *Endpoint) ssoManaged(ctx context.Context, p *principal.Principal) bool {
	if p.ExternalIdentity != nil {
		return true
	}
	if p.UserIdentity == nil {
		return false
	}
	return emaildomainmapping.ManagedByOIDC(ctx, e.cfg.Mappings, e.cfg.IdentityProviders, p.UserIdentity.Email)
}

// ── /auth/logout ─────────────────────────────────────────────────────────

func (e *Endpoint) handleLogout(w http.ResponseWriter, r *http.Request) {
	if e.cfg.OnSignOut != nil {
		e.cfg.OnSignOut(r)
	}
	// End the session on the server before the browser's copy is cleared, so a
	// copy of the cookie taken earlier is refused too.
	platformmw.EndRequestSessions(r, e.cfg.Provider)
	platformmw.ExpireSessionCookies(w, e.cfg.CookieSecure)
	w.WriteHeader(http.StatusNoContent)
}

// ── /auth/me ─────────────────────────────────────────────────────────────

// meResponse matches the LoginResponse shape — same fields the SPA
// stores on first sign-in, so checkSession() returns directly comparable
// data when the page is reloaded.
func (e *Endpoint) handleMe(w http.ResponseWriter, r *http.Request) {
	ac := auth.FromContext(r.Context())
	if ac == nil || ac.PrincipalID == "" {
		writeUnauthorized(w, "Not authenticated")
		return
	}
	// Reload the principal so we return fresh name / active state /
	// roles rather than whatever was stamped on the JWT minutes ago.
	p, err := e.cfg.Principals.FindByID(r.Context(), ids.PrincipalID(ac.PrincipalID))
	if err != nil {
		httperror.Write(w, err)
		return
	}
	if p == nil || !p.Active {
		writeUnauthorized(w, "Not authenticated")
		return
	}
	email := ""
	if p.UserIdentity != nil {
		email = p.UserIdentity.Email
	}

	var (
		roles   []string
		perms   []string
		tier    string
		clients []string
		apps    []string
		allApps bool
	)
	if platformmw.AuthenticatedByBearer(r.Context()) {
		// Return the bearer token's EFFECTIVE authority (live ∩ scope_mask for
		// opaque tokens, or narrowed claims for scoped JWTs) so callers like
		// `fcdev whoami` see what the presented credential actually grants.
		roles = append([]string(nil), ac.Roles...)
		if roles == nil {
			roles = []string{}
		}
		perms = permissionList(ac.Permissions)
		tier = string(ac.Scope)
		if tier == "" {
			tier = string(p.Scope)
		}
		clients = append([]string(nil), ac.Clients...)
		apps = append([]string(nil), ac.Applications...)
		allApps = ac.AllApplications
	} else {
		claims, err := e.cfg.Provider.ResolveClaims(r.Context(), string(p.ID))
		if err != nil {
			claims = &provider.Claims{}
		}
		roles = make([]string, 0, len(p.Roles))
		for _, ra := range p.Roles {
			roles = append(roles, ra.Role.String())
		}
		perms = buildPermissionList(claims)
		tier = claims.Scope
		if tier == "" {
			tier = string(p.Scope)
		}
		clients = append([]string(nil), claims.Clients...)
		parsedApps, parsedAll := auth.ParseApplicationsClaim(claims.Applications)
		apps = parsedApps
		allApps = parsedAll || claims.AllApplications
	}
	writeJSON(w, http.StatusOK, loginResponse{
		PrincipalID:     string(p.ID),
		Name:            p.Name,
		Email:           email,
		Roles:           roles,
		Permissions:     perms,
		ClientID:        ids.StringPtr(p.ClientID),
		Tier:            tier,
		Clients:         clients,
		Applications:    apps,
		AllApplications: allApps,
		SsoManaged:      e.ssoManaged(r.Context(), p),
	})
}

// ── helpers ──────────────────────────────────────────────────────────────

// writeJSON renders v as a JSON response body with the supplied status.
func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// recordAttempt best-effort logs a USER_LOGIN outcome. No-op when the repo
// is unset; logging failures never fail the request.
func (e *Endpoint) recordAttempt(ctx context.Context, outcome loginattempt.Outcome, email string, principalID *string, ip, failureReason string) {
	recordLoginAttempt(ctx, e.cfg.LoginAttempts, outcome, email, principalID, ip, failureReason)
}

// clientIP extracts the best-effort client IP. Delegates to the canonical
// ratelimit.ClientIP (rightmost X-Forwarded-For hop — see its doc for why
// leftmost is spoofable) so the backoff keys and the per-IP rate limiter
// always agree on what "the client's IP" means.
func clientIP(r *http.Request) string { return ratelimit.ClientIP(r) }

// writeTooManyRequests emits a 429 with a Retry-After header (the
// backoff rejection).
func writeTooManyRequests(w http.ResponseWriter, retryAfterSecs uint32) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Retry-After", strconv.FormatUint(uint64(retryAfterSecs), 10))
	w.WriteHeader(http.StatusTooManyRequests)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"code":    "TOO_MANY_REQUESTS",
		"message": "too many failed login attempts; try again later",
	})
}

// writeUnauthorized emits a 401 with the platform's error envelope.
// 401 isn't part of the usecase.Error → status table (which only maps
// validation/forbidden/notfound/conflict/businessrule), so we render
// the envelope manually.
// writeVerifyAborted answers a login whose password check could not run because
// the request's context ended while it waited for a verification slot. It is a
// server-side failure, not a wrong password, and is not recorded as an attempt.
func writeVerifyAborted(w http.ResponseWriter, err error) {
	slog.Warn("password verification abandoned", "err", err)
	writeJSON(w, http.StatusInternalServerError, map[string]any{
		"code":    "INTERNAL_ERROR",
		"message": "could not verify credentials",
	})
}

func writeUnauthorized(w http.ResponseWriter, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("WWW-Authenticate", `Cookie realm="fc_session"`)
	w.WriteHeader(http.StatusUnauthorized)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"code":    "UNAUTHENTICATED",
		"message": msg,
	})
}

// encodeURI minimally URL-encodes the value for use in a query string.
// We avoid net/url.QueryEscape so the '+' for spaces is suppressed —
// emails don't contain '+' commonly and this keeps the URL readable.
func encodeURI(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z',
			r >= 'A' && r <= 'Z',
			r >= '0' && r <= '9',
			r == '-', r == '_', r == '.', r == '~', r == '@':
			b.WriteRune(r)
		default:
			b.WriteString(percentEncode(r))
		}
	}
	return b.String()
}

func percentEncode(r rune) string {
	const hex = "0123456789ABCDEF"
	if r < 0x80 {
		return string([]byte{'%', hex[r>>4], hex[r&0x0F]})
	}
	// UTF-8 encode then percent-encode each byte.
	buf := make([]byte, 4)
	n := utf8Encode(buf, r)
	out := make([]byte, 0, n*3)
	for i := range n {
		out = append(out, '%', hex[buf[i]>>4], hex[buf[i]&0x0F])
	}
	return string(out)
}

func utf8Encode(buf []byte, r rune) int {
	switch {
	case r < 0x80:
		buf[0] = byte(r)
		return 1
	case r < 0x800:
		buf[0] = 0xC0 | byte(r>>6)
		buf[1] = 0x80 | byte(r&0x3F)
		return 2
	case r < 0x10000:
		buf[0] = 0xE0 | byte(r>>12)
		buf[1] = 0x80 | byte((r>>6)&0x3F)
		buf[2] = 0x80 | byte(r&0x3F)
		return 3
	default:
		buf[0] = 0xF0 | byte(r>>18)
		buf[1] = 0x80 | byte((r>>12)&0x3F)
		buf[2] = 0x80 | byte((r>>6)&0x3F)
		buf[3] = 0x80 | byte(r&0x3F)
		return 4
	}
}
