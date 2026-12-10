// Package api wires the WebAuthn HTTP routes under /auth/webauthn/* via huma.
//
// Six endpoints:
//
//	POST /auth/webauthn/register/begin          — issue registration challenge
//	POST /auth/webauthn/register/complete       — verify attestation, persist
//	POST /auth/webauthn/authenticate/begin      — issue authentication challenge
//	POST /auth/webauthn/authenticate/complete   — verify assertion, set session
//	GET  /auth/webauthn/credentials             — list user's passkeys
//	DELETE /auth/webauthn/credentials/{id}      — revoke a passkey
package api

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/go-webauthn/webauthn/protocol"
	gowebauthn "github.com/go-webauthn/webauthn/webauthn"

	"github.com/flowcatalyst/flowcatalyst-go/internal/ids"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/auth/loginbackoff"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/auth/provider"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/emaildomainmapping"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/identityprovider"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/loginattempt"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/notify"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/principal"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/apiroute"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/auth"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/clientaddr"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/encryption"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/httperror"
	platformmw "github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/middleware"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/webauthn"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/webauthn/operations"
	"github.com/flowcatalyst/go-sdk/usecase"
	"github.com/flowcatalyst/go-sdk/usecaseop"
	"github.com/flowcatalyst/go-sdk/usecasepgx"
)

// State bundles deps.
type State struct {
	Service    *webauthn.Service
	Principals *principal.Repository
	// Mappings and IdentityProviders (both optional) tell which accounts are
	// SSO-managed: those authenticate at their identity provider, so a passkey can
	// neither be registered for them nor used to sign them in.
	Mappings          *emaildomainmapping.Repository
	IdentityProviders *identityprovider.Repository
	Creds             *webauthn.Repository
	UoW               *usecasepgx.UnitOfWork

	// Provider mints the fc_session JWT issued on a successful passkey
	// login — the same token platformmw.Authenticator verifies for
	// password and Bearer auth. Required by authenticate/complete to
	// establish a session; without it the browser "logs in" but holds no
	// cookie, so it has no permissions and bounces to /login on reload.
	Provider *provider.Provider
	// CookieSecure flips the session cookie's Secure flag (false on
	// fcdev's HTTP localhost, true on fc-server's HTTPS). Mirrors
	// login.Config.CookieSecure.
	CookieSecure bool
	// SessionTTL is the session cookie lifetime. Defaults to 24h when zero
	// (matches login.SessionTTL).
	SessionTTL time.Duration
	// Notifier (optional) sends the best-effort "a new passkey was registered"
	// security email after a successful registration.
	Notifier *notify.Notifier

	// LoginAttempts (optional) records passkey sign-in outcomes alongside
	// password logins, so /auth/login-history shows them and the
	// per-(email, IP) brute-force backoff covers the passkey path too.
	// Mirrors login.Config.LoginAttempts — nil disables both.
	LoginAttempts *loginattempt.Repository
	// BackoffPolicy tunes the failed-attempt backoff (shared with the
	// password path so failures on either count against the same budget).
	BackoffPolicy loginbackoff.Policy
}

const tag = "webauthn"

// ssoManaged reports whether p's credentials live with a federated identity
// provider (a linked external identity, or an email domain mapped to an OIDC
// provider): the same rule change-password applies.
func (s *State) ssoManaged(ctx context.Context, p *principal.Principal) bool {
	if p.ExternalIdentity != nil {
		return true
	}
	return p.UserIdentity != nil &&
		emaildomainmapping.ManagedByOIDC(ctx, s.Mappings, s.IdentityProviders, p.UserIdentity.Email)
}

// errSSOManaged is the refusal a passkey registration gets for an SSO-managed user.
func errSSOManaged() error {
	return usecase.Validation("SSO_MANAGED", "Passkeys are managed by your identity provider and cannot be registered here.")
}

// Register mounts the WebAuthn endpoints.
func Register(api huma.API, s *State) {
	g := apiroute.New(api, tag)
	apiroute.Post(g, "webauthnRegisterBegin", "/auth/webauthn/register/begin", "Begin a WebAuthn registration ceremony", http.StatusOK, s.registerBegin)
	apiroute.Post(g, "webauthnRegisterComplete", "/auth/webauthn/register/complete", "Complete a WebAuthn registration ceremony", http.StatusOK, s.registerComplete)
	apiroute.Post(g, "webauthnAuthenticateBegin", "/auth/webauthn/authenticate/begin", "Begin a WebAuthn authentication ceremony", http.StatusOK, s.authenticateBegin)
	apiroute.Post(g, "webauthnAuthenticateComplete", "/auth/webauthn/authenticate/complete", "Complete a WebAuthn authentication ceremony", http.StatusOK, s.authenticateComplete)
	apiroute.Get(g, "listWebauthnCredentials", "/auth/webauthn/credentials", "List the current user's WebAuthn credentials", s.listCredentials)
	apiroute.Delete(g, "deleteWebauthnCredential", "/auth/webauthn/credentials/{id}", "Revoke a WebAuthn credential", http.StatusNoContent, s.deleteCredential)
}

// ── register ─────────────────────────────────────────────────────────────

type registerBeginInput struct {
	Body RegisterBeginRequest
}

type registerBeginOutput struct {
	Body RegisterBeginResponse
}

func (s *State) registerBegin(ctx context.Context, in *registerBeginInput) (*registerBeginOutput, error) {
	if err := platformmw.RefuseBearer(ctx); err != nil {
		return nil, err
	}
	if err := platformmw.RequireRecentSignIn(ctx); err != nil {
		return nil, err
	}
	ac := auth.FromContext(ctx)
	if ac == nil || ac.PrincipalID == "" {
		return nil, usecase.Authorization("UNAUTHENTICATED", "authentication required")
	}
	p, err := s.Principals.FindByID(ctx, ids.PrincipalID(ac.PrincipalID))
	if err != nil || p == nil {
		return nil, httperror.NotFound("Principal", ac.PrincipalID)
	}
	if s.ssoManaged(ctx, p) {
		return nil, errSSOManaged()
	}
	email := ""
	if p.UserIdentity != nil {
		email = p.UserIdentity.Email
	}
	displayName := p.Name
	if in.Body.DisplayName != nil && *in.Body.DisplayName != "" {
		displayName = *in.Body.DisplayName
	}

	existing, err := s.Service.Credentials().LibraryCredentialsByPrincipal(ctx, string(p.ID))
	if err != nil {
		return nil, usecase.Internal("REPO", "list credentials failed", err)
	}
	user := &webauthn.PrincipalUser{
		PrincipalID: string(p.ID),
		DisplayName: displayName,
		Username:    email,
		Credentials: existing,
	}
	// No excludeCredentials. This is an explicit "add another passkey" action,
	// so it must not be blocked just because the user already holds a credential
	// on this authenticator — with exclusions the browser throws
	// InvalidStateError ("authenticator previously registered"). Omitting them
	// lets a password manager, phone, or extra security key each add a passkey.
	options, sessionData, err := s.Service.WebAuthn().BeginRegistration(user)
	if err != nil {
		return nil, usecase.Internal("WEBAUTHN", "begin registration failed", err)
	}
	stateID := newUUID()
	if err := s.Service.Ceremonies().StoreRegistration(ctx, stateID, string(p.ID), sessionData, &displayName); err != nil {
		return nil, usecase.Internal("REPO", "store ceremony failed", err)
	}
	return &registerBeginOutput{Body: RegisterBeginResponse{StateID: stateID, Options: options}}, nil
}

type registerCompleteInput struct {
	Body RegisterCompleteRequest
}

type registerCompleteOutput struct {
	Body RegisterCompleteResponse
}

func (s *State) registerComplete(ctx context.Context, in *registerCompleteInput) (*registerCompleteOutput, error) {
	if err := platformmw.RefuseBearer(ctx); err != nil {
		return nil, err
	}
	if err := platformmw.RequireRecentSignIn(ctx); err != nil {
		return nil, err
	}
	ac := auth.FromContext(ctx)
	if ac == nil || ac.PrincipalID == "" {
		return nil, usecase.Authorization("UNAUTHENTICATED", "authentication required")
	}

	if cur, ferr := s.Principals.FindByID(ctx, ids.PrincipalID(ac.PrincipalID)); ferr == nil && cur != nil && s.ssoManaged(ctx, cur) {
		return nil, errSSOManaged()
	}

	// A passkey must carry a non-empty name so the owner can tell their
	// credentials apart when managing/revoking them. Validated before the
	// ceremony state is consumed so a name-less attempt can be retried.
	name := ""
	if in.Body.Name != nil {
		name = strings.TrimSpace(*in.Body.Name)
	}
	if name == "" {
		return nil, httperror.BadRequest("NAME_REQUIRED", "a passkey name is required")
	}

	consumed, err := s.Service.Ceremonies().ConsumeRegistration(ctx, in.Body.StateID)
	if err != nil || consumed == nil {
		return nil, httperror.BadRequest("STATE_NOT_FOUND",
			"registration ceremony state not found or expired")
	}
	if consumed.PrincipalID != ac.PrincipalID {
		return nil, httperror.Forbidden("registration ceremony belongs to a different principal")
	}

	p, err := s.Principals.FindByID(ctx, ids.PrincipalID(consumed.PrincipalID))
	if err != nil || p == nil {
		return nil, httperror.NotFound("Principal", consumed.PrincipalID)
	}
	user := &webauthn.PrincipalUser{PrincipalID: string(p.ID), DisplayName: p.Name}

	parsed, err := protocol.ParseCredentialCreationResponseBody(io.NopCloser(bytes.NewReader(in.Body.Credential)))
	if err != nil {
		return nil, httperror.BadRequest("INVALID_CREDENTIAL", err.Error())
	}
	cred, err := s.Service.WebAuthn().CreateCredential(user, consumed.Session, parsed)
	if err != nil {
		return nil, httperror.BadRequest("ATTESTATION_INVALID", err.Error())
	}

	ec := usecase.NewExecutionContext(ac.PrincipalID)
	event, err := usecaseop.Run(ctx, s.UoW, operations.Register(s.Creds),
		operations.RegisterCommand{StateID: in.Body.StateID, Response: *cred, Name: &name}, ec)
	if err != nil {
		return nil, err
	}
	if p.UserIdentity != nil {
		s.Notifier.NewPasskey(ctx, p.UserIdentity.Email)
	}
	return &registerCompleteOutput{Body: RegisterCompleteResponse{CredentialID: event.CredentialID}}, nil
}

// ── authenticate ─────────────────────────────────────────────────────────

type authenticateBeginInput struct {
	Body AuthenticateBeginRequest
}

type authenticateBeginOutput struct {
	Body AuthenticateBeginResponse
}

func (s *State) authenticateBegin(ctx context.Context, in *authenticateBeginInput) (*authenticateBeginOutput, error) {
	if in.Body.Email == "" {
		return nil, httperror.BadRequest("EMAIL_REQUIRED", "email is required")
	}

	// Brute-force backoff, same store/policy/keys as the password path —
	// failed passkey completes (recorded in authenticateComplete) and failed
	// password logins count against one shared (email, IP) budget. Note this
	// is not an enumeration oracle: failures are only ever recorded for real
	// principals after a real ceremony, so probing unknown emails never
	// trips it.
	if s.LoginAttempts != nil {
		ip, _ := clientaddr.FromContext(ctx)
		if d, derr := loginbackoff.Check(ctx, s.LoginAttempts, s.BackoffPolicy, in.Body.Email, ip); derr == nil && !d.Allowed {
			return nil, huma.Error429TooManyRequests("Too many failed attempts — try again later")
		}
	}

	p, _ := s.Principals.FindByEmail(ctx, in.Body.Email)
	// An SSO-managed account authenticates at its identity provider: answer
	// exactly as for an unknown email, so this endpoint does not reveal which
	// emails are SSO-managed.
	if p == nil || !p.Active || s.ssoManaged(ctx, p) {
		return &authenticateBeginOutput{Body: AuthenticateBeginResponse{StateID: newUUID(), Options: decoyChallenge(s.Service.RPID(), in.Body.Email)}}, nil
	}
	creds, err := s.Service.Credentials().LibraryCredentialsByPrincipal(ctx, string(p.ID))
	if err != nil || len(creds) == 0 {
		return &authenticateBeginOutput{Body: AuthenticateBeginResponse{StateID: newUUID(), Options: decoyChallenge(s.Service.RPID(), in.Body.Email)}}, nil
	}
	user := &webauthn.PrincipalUser{
		PrincipalID: string(p.ID),
		DisplayName: p.Name,
		Credentials: creds,
	}
	options, sessionData, err := s.Service.WebAuthn().BeginLogin(user)
	if err != nil {
		return nil, usecase.Internal("WEBAUTHN", "begin login failed", err)
	}
	stateID := newUUID()
	if err := s.Service.Ceremonies().StoreAuthentication(ctx, stateID, ids.StringPtr(&p.ID), sessionData); err != nil {
		return nil, usecase.Internal("REPO", "store ceremony failed", err)
	}
	return &authenticateBeginOutput{Body: AuthenticateBeginResponse{StateID: stateID, Options: options}}, nil
}

type authenticateCompleteInput struct {
	// Telemetry-only header (hidden from the OpenAPI doc — not part of the
	// wire contract): recorded on the sign-in attempt.
	UserAgent string `header:"User-Agent" hidden:"true"`
	// Incoming Cookie header (hidden from the OpenAPI doc — not part of the
	// wire contract): used to end any prior browser session before minting a
	// replacement.
	Cookie string `header:"Cookie" hidden:"true"`
	Body   AuthenticateCompleteRequest
}

// recordPasskeyAttempt writes a USER_LOGIN attempt for a passkey sign-in so
// /auth/login-history (keyed on the lower-cased email identifier) includes
// passkey activity and failures feed the shared login backoff. Best-effort;
// nil repo or principal-without-email are silent no-ops.
func (s *State) recordPasskeyAttempt(ctx context.Context, p *principal.Principal, in *authenticateCompleteInput, outcome loginattempt.Outcome, failureReason string) {
	if s.LoginAttempts == nil || p == nil || p.UserIdentity == nil || p.UserIdentity.Email == "" {
		return
	}
	email := strings.ToLower(strings.TrimSpace(p.UserIdentity.Email))
	a := loginattempt.New(loginattempt.AttemptUserLogin, outcome)
	a.Identifier = &email
	a.PrincipalID = ids.StringPtr(&p.ID)
	if ip, _ := clientaddr.FromContext(ctx); ip != "" {
		a.IPAddress = &ip
	}
	if in.UserAgent != "" {
		ua := in.UserAgent
		a.UserAgent = &ua
	}
	if failureReason != "" {
		a.FailureReason = &failureReason
	}
	_ = s.LoginAttempts.Record(ctx, a)
}

type authenticateCompleteOutput struct {
	// SetCookie carries the fc_session cookie so a passkey login
	// establishes a session exactly like POST /auth/login. huma maps this
	// field to the Set-Cookie response header.
	SetCookie string `header:"Set-Cookie"`
	Body      WebauthnAuthenticateCompleteResponse
}

func (s *State) authenticateComplete(ctx context.Context, in *authenticateCompleteInput) (*authenticateCompleteOutput, error) {
	// On success we mint an fc_session JWT and return it as a Set-Cookie,
	// so a passkey login establishes a session exactly like POST
	// /auth/login. The
	// SPA seeds permissions:[] from this response and then loads the real
	// set from /auth/me using the cookie — so the cookie, not the body, is
	// what unblocks the user. Without it the browser appears logged in but
	// has no session: no permissions, and a reload bounces to /login.
	consumed, err := s.Service.Ceremonies().ConsumeAuthentication(ctx, in.Body.StateID)
	if err != nil || consumed == nil || consumed.PrincipalID == nil {
		return nil, invalidCredentialsErr()
	}
	p, err := s.Principals.FindByID(ctx, ids.PrincipalID(*consumed.PrincipalID))
	if err != nil || p == nil || !p.Active || s.ssoManaged(ctx, p) {
		return nil, invalidCredentialsErr()
	}
	creds, err := s.Service.Credentials().LibraryCredentialsByPrincipal(ctx, string(p.ID))
	if err != nil || len(creds) == 0 {
		return nil, invalidCredentialsErr()
	}
	user := &webauthn.PrincipalUser{
		PrincipalID: string(p.ID),
		DisplayName: p.Name,
		Credentials: creds,
	}
	parsed, err := protocol.ParseCredentialRequestResponseBody(io.NopCloser(bytes.NewReader(in.Body.Credential)))
	if err != nil {
		s.recordPasskeyAttempt(ctx, p, in, loginattempt.OutcomeFailure, "Invalid passkey")
		return nil, invalidCredentialsErr()
	}
	cred, err := s.Service.WebAuthn().ValidateLogin(user, consumed.Session, parsed)
	if err != nil {
		// The failed assertion feeds the shared (email, IP) backoff the
		// password path uses, and shows in the user's sign-in history.
		s.recordPasskeyAttempt(ctx, p, in, loginattempt.OutcomeFailure, "Invalid passkey")
		return nil, invalidCredentialsErr()
	}

	// A signature counter that did not advance means the authenticator (or a
	// clone of it) replayed an old state. The library reports it as a flag,
	// not an error, so it has to be checked here (WebAuthn L3 §7.2 step 22).
	if cred.Authenticator.CloneWarning {
		slog.Warn("webauthn: signature counter regression; assertion refused", "principal", p.ID)
		s.recordPasskeyAttempt(ctx, p, in, loginattempt.OutcomeFailure, "Passkey signature counter regression")
		return nil, invalidCredentialsErr()
	}
	s.persistAssertion(ctx, p, in.Body.StateID, cred)

	var email *string
	if p.UserIdentity != nil && p.UserIdentity.Email != "" {
		e := p.UserIdentity.Email
		email = &e
	}
	roles := make([]string, 0, len(p.Roles))
	for _, r := range p.Roles {
		roles = append(roles, r.Role.String())
	}

	// Establish the session: mint the fc_session JWT and serialize it as a
	// Set-Cookie with the same attributes as POST /auth/login.
	if s.Provider == nil {
		return nil, usecase.Internal("WIRING", "session provider not configured", nil)
	}
	ttl := s.SessionTTL
	if ttl <= 0 {
		ttl = 24 * time.Hour
	}
	// Rotation: end any prior browser session carried on the request before
	// minting its replacement.
	endPriorSessions(ctx, in.Cookie, s.Provider)
	token, err := s.Provider.MintSessionToken(ctx, string(p.ID), ttl)
	if err != nil {
		return nil, usecase.Internal("MINT_FAILED", "failed to mint session token", err)
	}
	// Session established — record the successful sign-in (the password
	// path records at the same point, after the mint).
	s.recordPasskeyAttempt(ctx, p, in, loginattempt.OutcomeSuccess, "")
	cookie := platformmw.SessionCookie(token, s.CookieSecure, ttl, true)

	return &authenticateCompleteOutput{
		SetCookie: cookie.String(),
		Body: WebauthnAuthenticateCompleteResponse{
			PrincipalID: string(p.ID),
			Email:       email,
			Name:        p.Name,
			Roles:       roles,
		},
	}, nil
}

// persistAssertion stores the post-assertion credential state (signature
// counter, backup flags, last_used_at) on the persisted credential the
// assertion was made with. Persistence failure is non-fatal: the session is
// still issued. The credential must belong to p; anything else is skipped.
func (s *State) persistAssertion(ctx context.Context, p *principal.Principal, stateID string, cred *gowebauthn.Credential) {
	stored, err := s.Service.Credentials().FindByCredentialID(ctx, cred.ID)
	if err != nil || stored == nil || stored.PrincipalID != string(p.ID) {
		slog.Warn("webauthn: could not locate the asserted credential to record its counter", "principal", p.ID, "err", err)
		return
	}
	ec := usecase.NewExecutionContext(string(p.ID))
	if _, err := usecaseop.Run(ctx, s.UoW, operations.Authenticate(s.Creds),
		operations.AuthenticateCommand{StateID: stateID, UpdatedCredential: *cred, PersistedCredentialID: stored.ID}, ec); err != nil {
		slog.Warn("webauthn: persisting the signature counter failed", "principal", p.ID, "err", err)
	}
}

// ── credentials list / delete ────────────────────────────────────────────

type emptyInput struct{}

type listCredsOutput struct {
	Body []WebauthnCredentialSummary
}

func (s *State) listCredentials(ctx context.Context, _ *emptyInput) (*listCredsOutput, error) {
	ac := auth.FromContext(ctx)
	if ac == nil || ac.PrincipalID == "" {
		return nil, usecase.Authorization("UNAUTHENTICATED", "authentication required")
	}
	rows, err := s.Service.Credentials().FindByPrincipal(ctx, ac.PrincipalID)
	if err != nil {
		return nil, usecase.Internal("REPO", "list credentials failed", err)
	}
	out := make([]WebauthnCredentialSummary, 0, len(rows))
	for i := range rows {
		out = append(out, credentialSummaryFromEntity(&rows[i]))
	}
	return &listCredsOutput{Body: out}, nil
}

type deleteCredInput struct {
	ID string `path:"id"`
}

type emptyOutput struct{}

func (s *State) deleteCredential(ctx context.Context, in *deleteCredInput) (*emptyOutput, error) {
	if err := platformmw.RefuseBearer(ctx); err != nil {
		return nil, err
	}
	if err := platformmw.RequireRecentSignIn(ctx); err != nil {
		return nil, err
	}
	ac := auth.FromContext(ctx)
	if ac == nil || ac.PrincipalID == "" {
		return nil, usecase.Authorization("UNAUTHENTICATED", "authentication required")
	}
	// Ownership check: a principal may only revoke their OWN passkeys.
	// Confirm the credential is in the caller's set before revoking, so a
	// caller can't delete another user's credential by guessing its id.
	// (NotFound rather than Forbidden — don't reveal other users' credentials.)
	owned, err := s.Service.Credentials().FindByPrincipal(ctx, ac.PrincipalID)
	if err != nil {
		return nil, usecase.Internal("REPO", "find credentials failed", err)
	}
	found := false
	for i := range owned {
		if owned[i].ID == in.ID {
			found = true
			break
		}
	}
	if !found {
		return nil, httperror.NotFound("Credential", in.ID)
	}
	ec := usecase.NewExecutionContext(ac.PrincipalID)
	if _, err := usecaseop.Run(ctx, s.UoW, operations.Revoke(s.Creds),
		operations.RevokeCommand{ID: in.ID}, ec); err != nil {
		return nil, err
	}
	return &emptyOutput{}, nil
}

// ── helpers ──────────────────────────────────────────────────────────────

// endPriorSessions revokes any server-side browser session carried on the
// incoming Cookie header before a passkey sign-in mints its replacement.
func endPriorSessions(ctx context.Context, cookieHeader string, ender platformmw.SessionEnder) {
	if cookieHeader == "" || ender == nil {
		return
	}
	req := (&http.Request{Header: http.Header{"Cookie": {cookieHeader}}}).WithContext(ctx)
	platformmw.EndRequestSessions(req, ender)
}

func invalidCredentialsErr() error {
	return usecase.Authorization("INVALID_CREDENTIALS", "Invalid credentials.")
}

func newUUID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

// decoyChallenge builds an assertion challenge for the unknown-user / no-usable-
// credential case so the response is indistinguishable from a real one (anti-
// enumeration) — same shape, a random challenge, the REAL rpId, and one
// allowCredentials entry (a real non-discoverable challenge lists the user's
// credential ids). It must carry the configured rpId: an empty rpId makes the
// browser throw "The RP ID \"\" is invalid for this domain", which both breaks
// the flow and reveals the decoy. Completion then fails like a wrong passkey.
//
// The decoy credential id is NOT random per call: a real account lists the same
// ids every time, so a fresh one on each call would tell the two apart with two
// requests. It is an HMAC of the lower-cased, trimmed email under a server-side
// key, so an unknown email gets the same id on every call (the challenge, like
// a real one, differs per call).
func decoyChallenge(rpID, email string) map[string]any {
	chal := make([]byte, 32)
	_, _ = rand.Read(chal)
	return map[string]any{
		"publicKey": map[string]any{
			"challenge": base64.RawURLEncoding.EncodeToString(chal),
			"timeout":   60000,
			"rpId":      rpID,
			"allowCredentials": []any{
				map[string]any{
					"type": "public-key",
					"id":   base64.RawURLEncoding.EncodeToString(decoyCredentialID(decoyKey(), email)),
				},
			},
			"userVerification": "preferred",
		},
	}
}

// decoyCredentialID is the 32-byte decoy credential id for email under key.
func decoyCredentialID(key []byte, email string) []byte {
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(strings.ToLower(strings.TrimSpace(email))))
	return mac.Sum(nil)
}

// decoyKey is the HMAC key behind the decoy ids: derived from the app key for
// this purpose (so every replica and every restart answers alike), or, when no
// app key is configured, random for the life of the process.
var decoyKey = sync.OnceValue(func() []byte {
	if appKey, _ := encryption.AppKeysFromEnv(); appKey != "" {
		if k, _, err := encryption.DeriveKeys(appKey, nil, "fc-passkey-decoy"); err == nil {
			return k
		}
	}
	k := make([]byte, 32)
	_, _ = rand.Read(k)
	return k
})
