// Package api serves the unauthenticated /auth/password-reset/* flow:
// request → (email link) → validate → confirm. Tokens are stored as
// lowercase-hex SHA-256 hashes; the raw token is only ever in the reset link.
package api

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/flowcatalyst/flowcatalyst-go/internal/ids"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/auth/login"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/auth/mfatoken"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/auth/passwordhash"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/auth/passwordpolicy"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/auth/twofa"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/branding"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/mfa"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/notify"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/passwordreset"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/portalidentity"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/principal"
	principalops "github.com/flowcatalyst/flowcatalyst-go/internal/platform/principal/operations"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/resetapproval"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/email"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/httperror"
	platformmw "github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/middleware"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/ratelimit"
	"github.com/flowcatalyst/flowcatalyst-go/internal/tsid"
	"github.com/flowcatalyst/go-sdk/usecase"
	"github.com/flowcatalyst/go-sdk/usecaseop"
	"github.com/flowcatalyst/go-sdk/usecasepgx"
)

// resetTokenTTL is the single-use token lifetime (15 min).
const resetTokenTTL = 15 * time.Minute

// inviteTokenTTL is the first-time "set your password" lifetime — longer than a
// reset so a newly-invited user has time to act on the email.
const inviteTokenTTL = 72 * time.Hour

// maxFactorAttempts caps wrong TOTP guesses against a factor-gated reset
// token before the principal's whole token set is burned. The confirm step
// deliberately keeps the token alive on a wrong code so a legitimate user can
// retry — but unbounded retries against a 6-digit keyspace inside the 15-min
// TTL is a brute-force window. Matches the MFA email-PIN ceiling (5).
const maxFactorAttempts = 5

// Emailer delivers the reset link to the user. Optional: when nil the token is
// still created and stored (best-effort delivery: email failure is logged,
// not propagated). Use NewEmailer to build one from an
// email.Service (wired in WirePlatform from the SMTP_* env).
type Emailer interface {
	SendResetLink(ctx context.Context, to, resetLink string) error
	SendInviteLink(ctx context.Context, to, inviteLink string) error
	// SendPortalInviteLink is the PORTAL-identity invite: neutral "Portal"
	// framing (no platform brand/logo, no 2FA copy — portal identities have
	// none). Portals that want real branding use returnInviteLink instead.
	SendPortalInviteLink(ctx context.Context, to, inviteLink string) error
	// SendPortalResetLink is the PORTAL-identity forgot-password email —
	// same neutral framing as the portal invite.
	SendPortalResetLink(ctx context.Context, to, resetLink string) error
	// SendPortalSSOInvite is the invite for a portal user whose email domain
	// is owned by their organisation's IdP: no password to set — the button
	// goes straight to the portal, where SSO signs them in (JIT-creating the
	// identity on first login).
	SendPortalSSOInvite(ctx context.Context, to, portalURL string) error
}

// linkEmailer wraps an email.Service and renders the reset/invite emails using
// the platform login theme (logo + colours), falling back to the defaults when
// no theme is configured. brand may be nil (then defaults are always used).
type linkEmailer struct {
	svc   email.Service
	brand branding.Reader
}

// NewEmailer adapts an email.Service to the Emailer interface. brand resolves
// the per-business theme (logo/colours) applied to the email; pass the platform
// config repository (it satisfies branding.Reader), or nil for defaults only.
func NewEmailer(svc email.Service, brand branding.Reader) Emailer {
	return linkEmailer{svc: svc, brand: brand}
}

func (e linkEmailer) SendResetLink(ctx context.Context, to, resetLink string) error {
	theme := branding.LoadTheme(ctx, e.brand)
	return e.svc.Send(ctx, email.Message{
		To:      to,
		Subject: "Reset your password",
		HTMLBody: theme.RenderEmail(branding.EmailContent{
			Heading:     "Reset your password",
			Intro:       "We received a request to reset your password. Click the button below to choose a new one.",
			ButtonLabel: "Reset password",
			ButtonURL:   resetLink,
			AfterButton: []string{
				"This link expires in 15 minutes.",
				"If you didn't request this, you can safely ignore this email.",
			},
		}),
	})
}

func (e linkEmailer) SendInviteLink(ctx context.Context, to, inviteLink string) error {
	theme := branding.LoadTheme(ctx, e.brand)
	return e.svc.Send(ctx, email.Message{
		To:      to,
		Subject: "Set your password",
		HTMLBody: theme.RenderEmail(branding.EmailContent{
			Heading:     "Welcome to " + theme.BrandName,
			Intro:       "An account has been created for you. Click the button below to set your password and sign in.",
			ButtonLabel: "Set your password",
			ButtonURL:   inviteLink,
			AfterButton: []string{
				"If two-factor authentication is required for your organisation, you'll be guided through setting it up.",
				"This link expires in 72 hours.",
			},
		}),
	})
}

// SendPortalInviteLink renders the portal invite with neutral framing: the
// platform's colours (they read fine anywhere) but brand text "Portal", no
// logo, and no 2FA guidance.
func (e linkEmailer) SendPortalInviteLink(ctx context.Context, to, inviteLink string) error {
	platform := branding.LoadTheme(ctx, e.brand)
	theme := branding.Theme{
		BrandName:    "Portal",
		PrimaryColor: platform.PrimaryColor,
		AccentColor:  platform.AccentColor,
		FooterText:   "This is an automated message. Please do not reply to this email.",
	}
	return e.svc.Send(ctx, email.Message{
		To:      to,
		Subject: "Join the portal",
		HTMLBody: theme.RenderEmail(branding.EmailContent{
			Heading:     "You've been invited to the portal",
			Intro:       "A portal account has been created for you. Click the button below to choose a password and sign in.",
			ButtonLabel: "Join the portal",
			ButtonURL:   inviteLink,
			AfterButton: []string{
				"This link expires in 72 hours.",
			},
		}),
	})
}

// SendPortalResetLink renders the portal forgot-password email with the same
// neutral framing as the portal invite.
func (e linkEmailer) SendPortalResetLink(ctx context.Context, to, resetLink string) error {
	platform := branding.LoadTheme(ctx, e.brand)
	theme := branding.Theme{
		BrandName:    "Portal",
		PrimaryColor: platform.PrimaryColor,
		AccentColor:  platform.AccentColor,
		FooterText:   "This is an automated message. Please do not reply to this email.",
	}
	return e.svc.Send(ctx, email.Message{
		To:      to,
		Subject: "Reset your password",
		HTMLBody: theme.RenderEmail(branding.EmailContent{
			Heading:     "Reset your password",
			Intro:       "We received a request to reset your portal password. Click the button below to choose a new one.",
			ButtonLabel: "Reset password",
			ButtonURL:   resetLink,
			AfterButton: []string{
				"This link expires in 15 minutes.",
				"If you didn't request this, you can safely ignore this email.",
			},
		}),
	})
}

// SendPortalSSOInvite renders the SSO-org portal invite: neutral framing,
// no set-password step — the button opens the portal, whose login routes
// the user to their organisation's sign-in.
func (e linkEmailer) SendPortalSSOInvite(ctx context.Context, to, portalURL string) error {
	platform := branding.LoadTheme(ctx, e.brand)
	theme := branding.Theme{
		BrandName:    "Portal",
		PrimaryColor: platform.PrimaryColor,
		AccentColor:  platform.AccentColor,
		FooterText:   "This is an automated message. Please do not reply to this email.",
	}
	return e.svc.Send(ctx, email.Message{
		To:      to,
		Subject: "You've been invited",
		HTMLBody: theme.RenderEmail(branding.EmailContent{
			Heading:     "You've been invited",
			Intro:       "You've been given access to a customer portal. Open it and sign in with your organisation account — no password setup needed.",
			ButtonLabel: "Open the portal",
			ButtonURL:   portalURL,
		}),
	})
}

// principalEmailer mints a reset token for a principal and emails the link. It
// implements principal/operations.PasswordResetEmailer, powering the admin
// trigger POST /api/principals/{id}/send-password-reset. Lives here so it can
// reuse the token generation/hashing + the same email template.
type principalEmailer struct {
	tokens *passwordreset.Repository
	base   string
	mail   Emailer
}

// NewPrincipalEmailer adapts the token repo + email.Service to the admin
// SendResetEmail(ctx, principal) shape. brand resolves the per-business theme
// applied to the email (pass the platform config repo, or nil for defaults).
func NewPrincipalEmailer(tokens *passwordreset.Repository, baseURL string, svc email.Service, brand branding.Reader) *principalEmailer {
	return &principalEmailer{tokens: tokens, base: baseURL, mail: NewEmailer(svc, brand)}
}

// SendResetEmail creates a fresh single-use token for p and emails the link.
// reset2FA flags the token to also clear the user's 2FA on confirm.
func (e *principalEmailer) SendResetEmail(ctx context.Context, p *principal.Principal, reset2FA bool) error {
	if p == nil || p.UserIdentity == nil || strings.TrimSpace(p.UserIdentity.Email) == "" {
		return nil
	}
	if err := e.tokens.DeleteByPrincipalID(ctx, string(p.ID)); err != nil {
		return err
	}
	raw, err := generateRawToken()
	if err != nil {
		return err
	}
	tok := passwordreset.New(string(p.ID), hashToken(raw), time.Now().UTC().Add(resetTokenTTL))
	tok.Reset2FA = reset2FA
	if err := e.tokens.Insert(ctx, tok); err != nil {
		return err
	}
	link := strings.TrimRight(e.base, "/") + "/auth/reset-password?token=" + raw
	return e.mail.SendResetLink(ctx, p.UserIdentity.Email, link)
}

// mintInviteLink invalidates any outstanding tokens, mints a fresh
// longer-lived invite token (optionally carrying a post-set-password
// redirect), and returns the set-password link. Shared by every invite
// delivery mode.
func (e *principalEmailer) mintInviteLink(ctx context.Context, subjectID string, redirectURI *string) (string, error) {
	if err := e.tokens.DeleteByPrincipalID(ctx, subjectID); err != nil {
		return "", err
	}
	raw, err := generateRawToken()
	if err != nil {
		return "", err
	}
	tok := passwordreset.New(subjectID, hashToken(raw), time.Now().UTC().Add(inviteTokenTTL))
	tok.Purpose = passwordreset.PurposeInvite
	tok.RedirectURI = redirectURI
	if err := e.tokens.Insert(ctx, tok); err != nil {
		return "", err
	}
	// Invites land on the SPA's set-password framing of the shared page —
	// same machinery, first-time copy ("set" not "reset").
	return strings.TrimRight(e.base, "/") + "/auth/set-password?token=" + raw, nil
}

// SendPortalReset mints a 15-minute reset token for a PORTAL identity
// (keyed by its ptu_ id — the confirm flow branches on the prefix) and
// emails the neutral portal reset link. redirectURI is followed after the
// reset completes, landing the user back at their portal.
func (e *principalEmailer) SendPortalReset(ctx context.Context, identityID, emailAddr string, redirectURI *string) error {
	if err := e.tokens.DeleteByPrincipalID(ctx, identityID); err != nil {
		return err
	}
	raw, err := generateRawToken()
	if err != nil {
		return err
	}
	tok := passwordreset.New(identityID, hashToken(raw), time.Now().UTC().Add(resetTokenTTL))
	tok.RedirectURI = redirectURI
	if err := e.tokens.Insert(ctx, tok); err != nil {
		return err
	}
	link := strings.TrimRight(e.base, "/") + "/auth/reset-password?token=" + raw
	return e.mail.SendPortalResetLink(ctx, emailAddr, link)
}

// SendPortalSSOInvite emails the SSO-org invite (no token minted — there is
// no password to set).
func (e *principalEmailer) SendPortalSSOInvite(ctx context.Context, emailAddr, portalURL string) error {
	return e.mail.SendPortalSSOInvite(ctx, emailAddr, portalURL)
}

// PortalInviteLink mints a set-password invite for a PORTAL identity (the
// token keys the ptu_ id; the confirm flow branches on the prefix) and
// returns the link WITHOUT emailing it — the portal-managed invite path —
// plus when it expires (recorded on the identity for the admin state).
func (e *principalEmailer) PortalInviteLink(ctx context.Context, identityID string, redirectURI *string) (string, time.Time, error) {
	expires := time.Now().UTC().Add(inviteTokenTTL)
	link, err := e.mintInviteLink(ctx, identityID, redirectURI)
	return link, expires, err
}

// SendPortalInvite mints the portal invite and emails it via the platform
// mailer (the default delivery when the portal doesn't send its own).
func (e *principalEmailer) SendPortalInvite(ctx context.Context, identityID, email string, redirectURI *string) (time.Time, error) {
	expires := time.Now().UTC().Add(inviteTokenTTL)
	link, err := e.mintInviteLink(ctx, identityID, redirectURI)
	if err != nil {
		return time.Time{}, err
	}
	return expires, e.mail.SendPortalInviteLink(ctx, email, link)
}

// SendInvite mints a longer-lived invite token and emails a "set your password"
// link to a newly-created internal user. Same set-password page as reset, so
// the confirm flow (and its 2FA enrollment gate) is shared.
func (e *principalEmailer) SendInvite(ctx context.Context, p *principal.Principal) error {
	return e.SendInviteRedirect(ctx, p, nil)
}

// SendInviteRedirect is SendInvite with an optional post-set-password
// redirect stored on the token (portal invites that chain back into the
// portal's OAuth login). The caller has already validated redirectURI.
func (e *principalEmailer) SendInviteRedirect(ctx context.Context, p *principal.Principal, redirectURI *string) error {
	if p == nil || p.UserIdentity == nil || strings.TrimSpace(p.UserIdentity.Email) == "" {
		return nil
	}
	link, err := e.mintInviteLink(ctx, string(p.ID), redirectURI)
	if err != nil {
		return err
	}
	return e.mail.SendInviteLink(ctx, p.UserIdentity.Email, link)
}

// InviteLink mints the invite token and returns the set-password link
// WITHOUT emailing it — the portal-managed invite path (the portal composes
// its own branded email around the link). The link is a live 72h bearer
// credential: hand it only to the anchor-gated API caller, never log it.
func (e *principalEmailer) InviteLink(ctx context.Context, p *principal.Principal, redirectURI *string) (string, error) {
	if p == nil || p.UserIdentity == nil || strings.TrimSpace(p.UserIdentity.Email) == "" {
		return "", nil
	}
	return e.mintInviteLink(ctx, string(p.ID), redirectURI)
}

// State holds the deps the password-reset handlers reach into.
type State struct {
	Principals      *principal.Repository
	Tokens          *passwordreset.Repository
	UoW             *usecasepgx.UnitOfWork
	ExternalBaseURL string  // base for the reset link (e.g. cfg.JWTIssuer)
	Emailer         Emailer // optional; nil = no delivery
	// PortalIdentities resolves PORTAL-plane subjects (ptu_… reset tokens
	// minted by /api/portal-users invites). Optional — nil rejects portal
	// tokens at confirm (fail closed).
	PortalIdentities *portalidentity.Repository

	// 2FA integration (all optional). When MFA + MFATokens are wired, the
	// confirm step clears 2FA on a reset_2fa token, revokes remembered devices,
	// and returns enrollment_required when the domain compels a second factor.
	MFA            *mfa.Service
	MFATokens      *mfatoken.Issuer
	Policy         twofa.Policy
	Notifier       *notify.Notifier
	EnrollTokenTTL time.Duration // default 30m

	// RefreshTokens (optional) revokes the principal's refresh tokens after a
	// successful reset — same hygiene as the self-service change-password
	// path: a credential change must cut off whoever held the old one.
	RefreshTokens RefreshTokenRevoker

	// Passkeys (optional) makes a registered passkey a strong factor: a user
	// holding one gets a factor-gated link, confirmed with a passkey assertion
	// (POST /auth/password-reset/passkey/begin, then confirm with the
	// assertion). Nil: only TOTP counts.
	Passkeys PasskeyFactor

	// Lost-device approval queue (Phase 8). When Approvals is wired, a
	// self-service reset for a user with no strong factor files a request here
	// and notifies the user's client-administrators (found via ClientAdmins)
	// instead of issuing a token. All optional.
	//
	// Only consulted when RequireStrongFactorForReset is true.
	Approvals    *resetapproval.Repository
	ClientAdmins ClientAdminFinder
	ApprovalTTL  time.Duration // default 72h

	// RequireStrongFactorForReset is the plan's stricter rule
	// (docs/auth-hardening-plan.md goal 2), opt-in (owner ruling 2026-11-09:
	// a user without a strong factor keeps the emailed reset). On, a self-service reset
	// for a user with no strong factor (no authenticator app, no passkey —
	// including a user whose only 2FA is the email PIN) is routed to the
	// client-admin approval queue instead of emailing a link; a user with no
	// home client (anchor and partner users) gets no link and no request —
	// an administrator sends them a reset from the console. Off, such a user
	// gets the conventional emailed link, which alone authorises the reset.
	// Users who DO hold a strong factor must prove it at confirm time either
	// way. fc-server sets it from FC_PASSWORD_RESET_REQUIRE_STRONG_FACTOR
	// (default false).
	RequireStrongFactorForReset bool

	// Sessions mints the platform session-cookie JWT. Optional: when nil,
	// confirmReset never signs the user in itself (today's behaviour). When
	// wired, a successful confirm of an INVITE-purpose token (the
	// create-your-password flow — see POST /auth/password-setup/request)
	// additionally establishes an fc_session cookie, so the SPA doesn't have
	// to bounce the user through /auth/login with a password they were never
	// asked to type inline. Satisfied by *provider.Provider (the same one
	// backing the login package's completeLogin).
	Sessions SessionMinter
	// CookieSecure flips the session cookie's Secure flag — mirrors
	// login.Config.CookieSecure and MUST be given the same value (false in
	// fcdev/HTTP localhost, true behind HTTPS).
	CookieSecure bool

	// RateLimit + RateLimitPolicies throttle the two request routes per IP and
	// per email, and cap failed factor proofs per principal at confirm. Optional:
	// nil RateLimit disables all three (fails open like every other limiter).
	RateLimit         ratelimit.Store
	RateLimitPolicies ratelimit.Policies

	// Go starts the detached mail send. Optional; nil means `go fn()`. A test
	// replaces it to run the send inline or to wait for it.
	Go func(fn func())
}

// SessionMinter mints the signed session-cookie JWT for a principal.
// *provider.Provider (internal/platform/auth/provider) implements it —
// declared here as the narrow per-consumer interface so this package
// doesn't depend on the provider package concretely.
type SessionMinter interface {
	MintSessionToken(ctx context.Context, principalID string, ttl time.Duration) (string, error)
}

// ClientAdminFinder returns the email addresses of the client-administrators of
// a client (to notify them of a pending reset). The principal repo implements
// it.
type ClientAdminFinder interface {
	FindClientAdminEmails(ctx context.Context, clientID string) ([]string, error)
}

// RefreshTokenRevoker revokes every active refresh token for a principal.
// *grantstore.RefreshTokenRepository implements it; declared here as the
// narrow per-consumer interface so this package doesn't depend on the
// grantstore concretely.
type RefreshTokenRevoker interface {
	RevokeAllForPrincipal(ctx context.Context, principalID string) (int64, error)
}

func (s *State) enrollTTL() time.Duration {
	if s.EnrollTokenTTL > 0 {
		return s.EnrollTokenTTL
	}
	return 30 * time.Minute
}

// RegisterRoutes mounts the unauthenticated endpoints. Mount OUTSIDE the
// auth middleware (alongside /auth/login).
func RegisterRoutes(r chi.Router, s *State) {
	r.Post("/auth/password-reset/request", s.requestReset)
	r.Get("/auth/password-reset/validate", s.validateToken)
	r.Post("/auth/password-reset/confirm", s.confirmReset)
	// The passkey proof of a factor-gated reset: an assertion challenge bound
	// to the token's principal, answered in the confirm body.
	r.Post("/auth/password-reset/passkey/begin", s.passkeyBegin)
	// Create-your-password: an internal USER created via the SDK with the
	// invite email suppressed asks, from the login page, to be emailed a
	// set-password link. Shares the reset/confirm machinery (same token
	// table, same "invite" purpose, same set-password page) — this is just
	// an alternate entry point into minting that invite token.
	r.Post("/auth/password-setup/request", s.requestPasswordSetup)
}

type messageResponse struct {
	Message string `json:"message"`
}

type validateTokenResponse struct {
	Valid bool `json:"valid"`
	// Reason is null when valid (the wire contract emits null, not absent) → no omitempty.
	Reason *string `json:"reason"`
	// RequiresFactor tells the page to ask for a strong factor on confirm.
	RequiresFactor bool `json:"requiresFactor"`
	// FactorMethods lists the strong factors the user holds, so the page
	// offers the matching proof: "TOTP" (an authenticator code) and/or
	// "PASSKEY" (a passkey assertion). Only on a valid factor-gated token.
	FactorMethods []string `json:"factorMethods,omitempty"`
	// Portal marks a PORTAL-identity token: the set-password page then shows
	// portal framing (no platform branding).
	Portal bool `json:"portal,omitempty"`
	// Email is the account the token sets a password for, on a valid token
	// only. The page puts it in an autocomplete="username" field so a password
	// manager saves the new password against the right account. The link went
	// to this mailbox, so its holder learns nothing new.
	Email string `json:"email,omitempty"`
}

// ── POST /auth/password-reset/request ───────────────────────────────────────

// requestReset issues a reset token for the email's account, if any. Uses the
// silent-success pattern: it always returns the same message regardless of
// whether the account exists, so the endpoint can't enumerate accounts.
func (s *State) requestReset(w http.ResponseWriter, r *http.Request) {
	if s.rejectIP(w, r) {
		return
	}
	var body struct {
		Email string `json:"email"`
		// RedirectURI is where to send the user once the reset completes —
		// the OAuth authorize round-trip they were in the middle of when they
		// clicked "Forgot password" on the login page (owner, 2026-09-22: a
		// user signing in to another application via our IdP lost where they
		// were going). Only a same-origin /oauth/authorize URL is accepted;
		// anything else is dropped silently and the reset behaves as before.
		RedirectURI *string `json:"redirectUri"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		httperror.Write(w, usecase.Validation("INVALID_BODY", "malformed request body"))
		return
	}
	// Over the per-email limit: answer exactly as for an accepted request and do
	// nothing else. Checked before any token is touched, so a flood of requests
	// can neither invalidate a pending link nor mint a fresh factor budget.
	if !s.emailOverLimit(r.Context(), body.Email) {
		if err := s.tryIssueToken(r.Context(), strings.TrimSpace(body.Email), resetReturnURL(body.RedirectURI)); err != nil {
			slog.Warn("password reset request error (suppressed)", "err", err)
		}
	}
	writeJSON(w, http.StatusOK, messageResponse{
		Message: "If an account exists, a reset email has been sent.",
	})
}

// tryIssueToken looks up the principal by email and, when eligible, invalidates
// any outstanding tokens, mints + stores a fresh one (15-min TTL), and emails
// the link best-effort. Errors are returned to the caller for suppressed
// logging — they never reach the client (anti-enumeration).
func (s *State) tryIssueToken(ctx context.Context, email string, redirectURI *string) error {
	if email == "" {
		return nil
	}
	p, err := s.Principals.FindByEmail(ctx, email)
	if err != nil {
		return err
	}
	if p == nil {
		// Log the domain only: the full address is PII, and on this branch
		// it's an arbitrary unverified string a caller chose to submit —
		// logging it verbatim turns the logs into a write target.
		slog.Warn("password reset requested for unknown email", "domain", emailDomain(email))
		return nil
	}
	// Eligibility (mirrors the admin send-password-reset op): USER, has email,
	// not OIDC-federated. Ineligible → silent-success to the caller, but never
	// silent in the logs: an operator chasing "no reset email arrived" needs
	// to see that the account was skipped and why (owner, 2026-09-22). The
	// reason is a class, never the address.
	if reason := ineligibleForReset(p); reason != "" {
		slog.Info("password reset requested for an ineligible account; no email sent",
			"principal", p.ID, "reason", reason)
		return nil
	}

	// A user WITH a strong factor (authenticator app or passkey) must prove it
	// at confirm time, so a compromised inbox alone can't reset the password.
	// A user WITHOUT one goes to the client-admin approval queue when
	// RequireStrongFactorForReset is on (the plan's rule); with it off the
	// emailed link alone authorises the reset. Either way, a Require2FA-domain
	// user who isn't enrolled is forced into 2FA setup at confirm time
	// (postResetTwoFactor).
	strong := s.hasStrongFactor(ctx, string(p.ID))
	if !strong && s.RequireStrongFactorForReset {
		return s.queueApproval(ctx, p)
	}

	if err := s.Tokens.DeleteByPrincipalID(ctx, string(p.ID)); err != nil {
		return err
	}
	raw, err := generateRawToken()
	if err != nil {
		return err
	}
	tok := passwordreset.New(string(p.ID), hashToken(raw), time.Now().UTC().Add(resetTokenTTL))
	tok.RequiresFactor = strong
	// Carried to the confirm response (resp.RedirectURI) so the SPA resumes
	// the authorize round-trip — /oauth/authorize sends a user with no session
	// back to the login page with the same OAuth params, and one with a
	// session straight on to the application.
	tok.RedirectURI = redirectURI
	if err := s.Tokens.Insert(ctx, tok); err != nil {
		return err
	}

	// Best-effort delivery, off the request path — never fail (or slow) the
	// request on email.
	if s.Emailer != nil {
		link := strings.TrimRight(s.ExternalBaseURL, "/") + "/auth/reset-password?token=" + raw
		to := p.UserIdentity.Email
		s.sendInBackground(ctx, string(p.ID), func(c context.Context) error {
			return s.Emailer.SendResetLink(c, to, link)
		})
	}
	return nil
}

// ── POST /auth/password-setup/request ───────────────────────────────────────

// requestPasswordSetup emails a "create your password" link to an internal
// USER who has never set a password — the create-your-password flow the SPA
// offers from the login page when /auth/check-domain reports
// passwordSetupRequired (see login.Endpoint.withPasswordSetupRequired, which
// this eligibility check deliberately mirrors). Silent-success like
// requestReset: the response never reveals whether the account exists or was
// eligible.
func (s *State) requestPasswordSetup(w http.ResponseWriter, r *http.Request) {
	if s.rejectIP(w, r) {
		return
	}
	var body struct {
		Email       string  `json:"email"`
		RedirectURI *string `json:"redirectUri"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		httperror.Write(w, usecase.Validation("INVALID_BODY", "malformed request body"))
		return
	}
	// Same per-email rule as requestReset: over the limit is indistinguishable
	// from an accepted request and leaves any pending 72-hour invite alone.
	if !s.emailOverLimit(r.Context(), body.Email) {
		if err := s.tryIssuePasswordSetupInvite(r.Context(), strings.TrimSpace(body.Email), body.RedirectURI); err != nil {
			slog.Warn("password setup request error (suppressed)", "err", err)
		}
	}
	writeJSON(w, http.StatusOK, messageResponse{
		Message: "If your account needs a password, we've emailed you a link to create it.",
	})
}

// tryIssuePasswordSetupInvite looks up the principal by email and, only when
// eligible, mints a fresh invite token (via the same machinery as an
// admin/SDK-triggered invite) carrying redirectURI — validated as a safe
// same-site-relative path, silently dropped otherwise — and emails the
// existing "set your password" link. Errors are returned to the caller for
// suppressed logging only; they never reach the client (anti-enumeration).
func (s *State) tryIssuePasswordSetupInvite(ctx context.Context, email string, redirectURI *string) error {
	email = strings.ToLower(strings.TrimSpace(email))
	if email == "" || s.Emailer == nil {
		return nil
	}
	p, err := s.Principals.FindByEmail(ctx, email)
	if err != nil {
		return err
	}
	if !passwordSetupEligible(p) {
		return nil
	}
	// Mirrors handleCheckDomain's authMethod=="internal" resolution: an
	// unmapped domain, or one mapped to a non-OIDC identity provider.
	if s.Policy.Mappings != nil && !s.Policy.Evaluate(ctx, email).Internal {
		return nil
	}

	var redirect *string
	if redirectURI != nil {
		if safe := safeRelativeReturnURL(*redirectURI); safe != "" {
			redirect = &safe
		}
	}

	if strings.TrimSpace(p.UserIdentity.Email) == "" {
		return nil
	}
	pe := &principalEmailer{tokens: s.Tokens, base: s.ExternalBaseURL, mail: s.Emailer}
	link, err := pe.mintInviteLink(ctx, string(p.ID), redirect)
	if err != nil {
		return err
	}
	to := p.UserIdentity.Email
	s.sendInBackground(ctx, string(p.ID), func(c context.Context) error {
		return s.Emailer.SendInviteLink(c, to, link)
	})
	return nil
}

// passwordSetupEligible reports whether p is an internal (password) USER
// principal who has never set a password: Active, UserIdentity != nil,
// UserIdentity.PasswordHash == nil, no linked ExternalIdentity, and not
// provisioned via OIDC (UserIdentity.Provider != "OIDC"). Deliberately kept
// in lockstep with login.Endpoint.withPasswordSetupRequired's rule — the two
// endpoints must agree on who gets the "create your password" offer.
func passwordSetupEligible(p *principal.Principal) bool {
	if p == nil || !p.Active || !p.IsUser() || p.Synthetic || p.UserIdentity == nil {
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

// safeRelativeReturnURL returns u only when it is a safe same-site relative
// path — it must start with a single "/" and not "//" or "/\" (which
// browsers treat as host-relative and would redirect off-site). Anything
// else → "". Copied from
// internal/platform/auth/bridge/login_endpoint.go's rule of the same name
// (unexported there; duplicated rather than exported cross-package).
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

// resetReturnURL is the stricter rule for a self-service password reset's
// post-reset redirect: only the OAuth authorize round-trip the user was in
// the middle of. A reset is requested by anyone who knows an email address,
// so its redirect must not be a general "send me anywhere on this origin" —
// the authorize endpoint validates its own client_id/redirect_uri, which is
// the only reason this one is safe to honour. nil for anything else.
func resetReturnURL(u *string) *string {
	if u == nil {
		return nil
	}
	safe := safeRelativeReturnURL(strings.TrimSpace(*u))
	if safe == "" || !strings.HasPrefix(safe, "/oauth/authorize?") || len(safe) > 4096 {
		return nil
	}
	return &safe
}

// ineligibleForReset names why a self-service reset cannot be issued for p, or
// "" when it can. The reasons are the eligibility rule's own clauses.
func ineligibleForReset(p *principal.Principal) string {
	switch {
	case !p.IsUser():
		return "not a USER principal"
	case p.Synthetic:
		return "synthetic test account (emails suppressed)"
	case p.ExternalIdentity != nil:
		return "OIDC-federated (signs in through an external identity provider; has no platform password)"
	case p.UserIdentity == nil || strings.TrimSpace(p.UserIdentity.Email) == "":
		return "no email address on the account"
	}
	return ""
}

// queueApproval files a lost-device reset for client-admin approval and notifies
// the user's client-administrators. Internal users with no home client (anchor
// and partner users) get no request — the plan expects them to be
// OIDC-federated; an administrator sends them a reset from the console. Never
// silent: each skip is logged with its reason (the caller still answers the
// generic message). Best-effort throughout.
func (s *State) queueApproval(ctx context.Context, p *principal.Principal) error {
	if s.Approvals == nil {
		slog.Warn("password reset not issued: the user has no strong factor and the approval queue is not wired",
			"principal", p.ID)
		return nil
	}
	if p.ClientID == nil {
		slog.Info("password reset not issued: the user has no strong factor (authenticator app or passkey) and no home client whose administrators could approve it; an administrator can send a reset from the console",
			"principal", p.ID, "scope", p.Scope)
		return nil
	}
	if pending, _ := s.Approvals.HasPending(ctx, string(p.ID)); pending {
		slog.Info("password reset already awaiting approval; no new request filed", "principal", p.ID)
		return nil
	}
	req := resetapproval.New(string(p.ID), ids.StringPtr(p.ClientID), s.approvalTTL())
	if err := s.Approvals.Insert(ctx, req); err != nil {
		return err
	}
	slog.Info("password reset queued for client-admin approval (no strong factor)",
		"principal", p.ID, "request", req.ID, "client", *p.ClientID)
	if s.ClientAdmins != nil && s.Notifier != nil {
		admins, err := s.ClientAdmins.FindClientAdminEmails(ctx, string(*p.ClientID))
		if err != nil {
			slog.Warn("reset approval: could not find the client's administrators to notify", "request", req.ID, "err", err)
		}
		if len(admins) == 0 {
			slog.Warn("reset approval: the client has no administrator to notify; it waits in the console's Reset Approvals",
				"request", req.ID, "client", *p.ClientID)
		}
		link := strings.TrimRight(s.ExternalBaseURL, "/") + "/authentication/reset-approvals/" + req.ID
		for _, addr := range admins {
			s.Notifier.ResetApprovalNeeded(ctx, addr, link)
		}
	}
	return nil
}

func (s *State) approvalTTL() time.Duration {
	if s.ApprovalTTL > 0 {
		return s.ApprovalTTL
	}
	return 72 * time.Hour
}

// ── GET /auth/password-reset/validate?token= ────────────────────────────────

func (s *State) validateToken(w http.ResponseWriter, r *http.Request) {
	t, err := s.Tokens.FindByTokenHash(r.Context(), hashToken(r.URL.Query().Get("token")))
	switch {
	case err != nil:
		slog.Warn("token validation error", "err", err)
		writeJSON(w, http.StatusOK, validateTokenResponse{Valid: false, Reason: new("not_found")})
	case t == nil:
		writeJSON(w, http.StatusOK, validateTokenResponse{Valid: false, Reason: new("not_found")})
	case t.IsExpired():
		writeJSON(w, http.StatusOK, validateTokenResponse{Valid: false, Reason: new("expired")})
	default:
		portal := strings.HasPrefix(t.PrincipalID, portalSubjectPrefix)
		resp := validateTokenResponse{
			Valid: true, Reason: nil, RequiresFactor: t.RequiresFactor,
			Portal: portal, Email: s.tokenEmail(r.Context(), t.PrincipalID, portal),
		}
		if t.RequiresFactor && !portal {
			resp.FactorMethods = s.factorMethods(r.Context(), t.PrincipalID)
		}
		writeJSON(w, http.StatusOK, resp)
	}
}

// tokenEmail is the email of the account a token belongs to, or "" when it
// cannot be read (the page then shows the form without it; confirm decides).
func (s *State) tokenEmail(ctx context.Context, subjectID string, portal bool) string {
	if portal {
		if s.PortalIdentities == nil {
			return ""
		}
		ident, err := s.PortalIdentities.FindByID(ctx, subjectID)
		if err != nil || ident == nil {
			return ""
		}
		return ident.Email
	}
	p, err := s.Principals.FindByID(ctx, ids.PrincipalID(subjectID))
	if err != nil || p == nil || p.UserIdentity == nil {
		return ""
	}
	return p.UserIdentity.Email
}

// ── POST /auth/password-reset/confirm ───────────────────────────────────────

func (s *State) confirmReset(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Token      string `json:"token"`
		Password   string `json:"password"`
		FactorCode string `json:"factorCode"`
		// The passkey proof of a factor-gated reset: the state id from
		// POST /auth/password-reset/passkey/begin and the browser's
		// navigator.credentials.get() answer. Used instead of factorCode.
		PasskeyStateID    string          `json:"passkeyStateId"`
		PasskeyCredential json.RawMessage `json:"passkeyCredential"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		httperror.Write(w, usecase.Validation("INVALID_BODY", "malformed request body"))
		return
	}

	t, err := s.Tokens.FindByTokenHash(r.Context(), hashToken(body.Token))
	if err != nil {
		httperror.Write(w, usecase.Internal("REPO", "token lookup failed", err))
		return
	}
	if t == nil {
		httperror.Write(w, usecase.Validation("INVALID_TOKEN", "Invalid or expired reset token."))
		return
	}
	if t.IsExpired() {
		_ = s.Tokens.DeleteByPrincipalID(r.Context(), t.PrincipalID) // best-effort cleanup
		httperror.Write(w, usecase.Validation("EXPIRED_TOKEN", "Reset token has expired."))
		return
	}

	// PORTAL-plane token (ptu_… subject): set the portal identity's password
	// and finish — no 2FA gate (deferred for portal users), same policy.
	if strings.HasPrefix(t.PrincipalID, portalSubjectPrefix) {
		s.confirmPortalReset(w, r, t, body.Password)
		return
	}

	// Strong-factor gate (Phase 8): a factor-flagged token additionally requires
	// a valid authenticator (TOTP) code or a passkey assertion. We do NOT
	// consume the token on a failed factor, so the user can retry — up to
	// maxFactorAttempts failures, after which the principal's token set is
	// burned and a fresh link is required. Email PIN is never accepted here.
	if t.RequiresFactor {
		usePasskey := body.PasskeyStateID != "" || len(body.PasskeyCredential) > 0
		if (usePasskey && s.Passkeys == nil) || (!usePasskey && s.MFA == nil) {
			httperror.Write(w, usecase.Validation("FACTOR_REQUIRED", "Two-factor verification is required."))
			return
		}
		if t.FactorAttempts >= maxFactorAttempts || s.factorBudgetSpent(r.Context(), t.PrincipalID) {
			// Defense in depth: an exhausted token that somehow survived the
			// burn below is dead on arrival. The per-principal budget makes
			// the same refusal whatever token is presented: a fresh link
			// resets the per-token counter, not this one.
			_ = s.Tokens.DeleteByPrincipalID(r.Context(), t.PrincipalID)
			httperror.Write(w, usecase.Validation("INVALID_TOKEN", "Invalid or expired reset token."))
			return
		}
		var ok bool
		var verr error
		if usePasskey {
			ok, verr = s.Passkeys.VerifyAssertion(r.Context(), t.PrincipalID, body.PasskeyStateID, body.PasskeyCredential)
		} else {
			ok, verr = s.MFA.VerifyTOTP(r.Context(), t.PrincipalID, strings.TrimSpace(body.FactorCode))
		}
		if verr != nil {
			httperror.Write(w, usecase.Internal("MFA", "factor verification failed", verr))
			return
		}
		if !ok {
			s.noteFactorFailure(r.Context(), t.PrincipalID)
			n, ierr := s.Tokens.IncrementFactorAttempts(r.Context(), t.ID)
			if ierr != nil {
				slog.Warn("factor attempt increment failed", "token", t.ID, "err", ierr)
			}
			if ierr == nil && n >= maxFactorAttempts {
				slog.Warn("password-reset factor attempts exhausted; burning token set",
					"principal", t.PrincipalID)
				_ = s.Tokens.DeleteByPrincipalID(r.Context(), t.PrincipalID)
				httperror.Write(w, usecase.Validation("INVALID_TOKEN", "Invalid or expired reset token."))
				return
			}
			if usePasskey {
				httperror.Write(w, usecase.Validation("INVALID_FACTOR", "Passkey verification failed."))
				return
			}
			httperror.Write(w, usecase.Validation("INVALID_FACTOR", "Invalid authenticator code."))
			return
		}
	}

	// The password write + UserPasswordReset event + audit log commit
	// atomically via ResetPassword. The unauthenticated reset is "system".
	ec := usecase.NewExecutionContext("system")
	if _, err := usecaseop.Run(r.Context(), s.UoW, principalops.ResetPassword(s.Principals),
		principalops.ResetPasswordCommand{ID: ids.PrincipalID(t.PrincipalID), NewPassword: body.Password}, ec); err != nil {
		httperror.Write(w, err)
		return
	}

	// Invalidate the whole token set for this principal (single-use). Best
	// effort: the password is already changed if this fails.
	if err := s.Tokens.DeleteByPrincipalID(r.Context(), t.PrincipalID); err != nil {
		slog.Warn("failed to clear consumed reset tokens", "principal", t.PrincipalID, "err", err)
	}
	slog.Info("password reset completed", "principal", t.PrincipalID)

	// Post-reset side effects (best-effort) + the 2FA enrollment gate.
	resp := s.postResetTwoFactor(r.Context(), t)
	// Invites may carry a post-set-password redirect, validated at mint time:
	// portal invites against the owning client's portal OAuth clients (see
	// docs/portal-identity-plan.md Phase 2.5), create-user's
	// inviteRedirectUri as an absolute http(s) URL set by the creating caller.
	// The SPA follows it once the flow fully completes (immediately on "ok";
	// after enrollment when the 2FA gate fires).
	resp.RedirectURI = t.RedirectURI

	// Create-your-password sign-in: a completed INVITE confirm (never
	// "reset" — that keeps today's reset UX) that finished plain "ok" (never
	// enrollment_required — that flow mints its own session once enrollment
	// completes) additionally establishes the platform session cookie, so
	// the SPA lands the user signed in without a follow-up /auth/login call
	// the invite flow never asked them to make. Skipped whenever the
	// principal's domain requires 2FA — minting here would bypass that
	// challenge entirely.
	if shouldAttemptSessionMint(t.Purpose, resp.Status, s.Sessions != nil) {
		s.maybeEstablishSession(w, r, t.PrincipalID, &resp)
	}

	writeJSON(w, http.StatusOK, resp)
}

// shouldAttemptSessionMint is the top-level gate on the create-your-password
// session mint: only an INVITE-purpose token whose confirm finished plain
// "ok" (never "reset" — keeps today's reset UX; never "enrollment_required"
// — that flow mints its own session once enrollment completes), with a
// Sessions minter actually wired. Pulled out as a pure predicate so this part
// of the rule is unit-testable without a DB; the remaining condition (the
// principal's domain must not require 2FA) is checked in
// maybeEstablishSession, which needs the mapping/IdP repositories.
func shouldAttemptSessionMint(purpose passwordreset.Purpose, status string, sessionsWired bool) bool {
	return sessionsWired && purpose == passwordreset.PurposeInvite && status == "ok"
}

// maybeEstablishSession mints the fc_session cookie for principalID and sets
// resp.SessionEstablished, unless the principal's email domain requires 2FA
// (see State.Sessions' doc comment for the full gating rule, enforced by the
// caller). Best-effort: a lookup or mint failure just leaves the user to sign
// in normally — the password write already succeeded.
func (s *State) maybeEstablishSession(w http.ResponseWriter, r *http.Request, principalID string, resp *confirmResponse) {
	ctx := r.Context()
	p, err := s.Principals.FindByID(ctx, ids.PrincipalID(principalID))
	if err != nil || p == nil {
		return
	}
	emailAddr := ""
	if p.UserIdentity != nil {
		emailAddr = p.UserIdentity.Email
	}
	if s.Policy.Mappings != nil && s.Policy.Evaluate(ctx, emailAddr).Requires2FA() {
		return
	}
	establishSession(w, r, s.Sessions, s.CookieSecure, string(p.ID), resp)
}

func establishSession(w http.ResponseWriter, r *http.Request, sessions SessionMinter, secure bool, principalID string, resp *confirmResponse) {
	// Rotation: end any prior browser session carried on the request before
	// minting its replacement.
	if ender, ok := sessions.(platformmw.SessionEnder); ok {
		platformmw.EndRequestSessions(r, ender)
	}
	token, err := sessions.MintSessionToken(r.Context(), principalID, login.SessionTTL)
	if err != nil {
		slog.Warn("post-invite session mint failed", "principal", principalID, "err", err)
		return
	}
	http.SetCookie(w, platformmw.SessionCookie(token, secure, login.SessionTTL, true))
	resp.SessionEstablished = true
}

// confirmResponse is the confirm body, extended with the optional 2FA
// enrollment hand-off. status is "ok" or "enrollment_required".
type confirmResponse struct {
	Status         string   `json:"status"`
	Message        string   `json:"message"`
	EnrollToken    string   `json:"enrollToken,omitempty"`
	AllowedMethods []string `json:"allowedMethods,omitempty"`
	// Portal marks a PORTAL-identity confirm: with no RedirectURI the SPA
	// must NOT bounce to the platform login (which cannot sign portal
	// users in) — it shows "return to your portal" instead.
	Portal bool `json:"portal,omitempty"`
	// RedirectURI, when present, is where the SPA sends the user after the
	// reset (and any required 2FA enrollment) completes — the portal-invite
	// chain back into the portal's OAuth login.
	RedirectURI *string `json:"redirectUri,omitempty"`
	// SessionEstablished is true when this confirm also set the fc_session
	// cookie: an INVITE-purpose (create-your-password) confirm that finished
	// "ok" for a principal whose domain doesn't require 2FA. The SPA can then
	// treat the user as signed in immediately, instead of bouncing them
	// through /auth/login. Never set for a "reset" purpose token, for
	// enrollment_required, for a 2FA-required domain, or for a portal token.
	SessionEstablished bool `json:"sessionEstablished,omitempty"`
}

// postResetTwoFactor runs the after-reset security side effects — optional 2FA
// clear (reset_2fa tokens), trusted-device revocation, the password-changed
// notification — then decides whether the user must now enroll a second factor.
func (s *State) postResetTwoFactor(ctx context.Context, t *passwordreset.Token) confirmResponse {
	ok := confirmResponse{Status: "ok", Message: "Password reset successfully."}

	p, err := s.Principals.FindByID(ctx, ids.PrincipalID(t.PrincipalID))
	if err != nil || p == nil {
		return ok
	}
	emailAddr := ""
	if p.UserIdentity != nil {
		emailAddr = p.UserIdentity.Email
	}

	if s.MFA != nil {
		// reset_2fa tokens clear all enrolled factors → forces re-enrollment.
		if t.Reset2FA {
			if err := s.MFA.ResetAll(ctx, string(p.ID)); err != nil {
				slog.Warn("2FA reset during password reset failed", "principal", p.ID, "err", err)
			} else {
				s.Notifier.TwoFactorReset(ctx, emailAddr)
			}
		}
		// Any password change invalidates remembered devices (hygiene).
		if err := s.MFA.RevokeAllTrustedDevices(ctx, string(p.ID)); err != nil {
			slog.Warn("revoke trusted devices failed", "principal", p.ID, "err", err)
		}
	}
	// Refresh tokens minted under the old credential die with it — same
	// posture as the self-service change-password path. Best-effort.
	if s.RefreshTokens != nil {
		if _, err := s.RefreshTokens.RevokeAllForPrincipal(ctx, string(p.ID)); err != nil {
			slog.Warn("revoke refresh tokens after reset failed", "principal", p.ID, "err", err)
		}
	}
	s.Notifier.PasswordChanged(ctx, emailAddr)

	// Enrollment gate: an internal 2FA-required user who isn't enrolled must set
	// up a factor before they can sign in — hand back an enroll token so the SPA
	// goes straight into setup.
	if s.MFA == nil || s.MFATokens == nil {
		return ok
	}
	ev := s.Policy.Evaluate(ctx, emailAddr)
	if !ev.Requires2FA() {
		return ok
	}
	enrolled, err := s.MFA.HasConfirmedMethod(ctx, string(p.ID))
	if err != nil {
		slog.Warn("2FA enrollment check failed", "principal", p.ID, "err", err)
		return ok
	}
	if enrolled {
		return ok
	}
	tok, err := s.MFATokens.Mint(string(p.ID), mfatoken.PurposeEnroll, s.enrollTTL())
	if err != nil {
		slog.Error("mint enroll token failed", "principal", p.ID, "err", err)
		return ok
	}
	return confirmResponse{
		Status:         "enrollment_required",
		Message:        "Password set. Set up two-factor authentication to finish.",
		EnrollToken:    tok,
		AllowedMethods: ev.AllowedMethods(),
	}
}

// ── helpers ─────────────────────────────────────────────────────────────────

// emailDomain returns the part after the last '@' (empty when absent) — the
// log-safe slice of an address: enough signal for "who is probing the reset
// endpoint" without recording the PII half.
func emailDomain(email string) string {
	if i := strings.LastIndexByte(email, '@'); i >= 0 && i+1 < len(email) {
		return email[i+1:]
	}
	return ""
}

// hashToken returns the lowercase-hex SHA-256 of the raw token (the stored
// token_hash).
func hashToken(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

// generateRawToken returns 32 cryptographically-random bytes as URL-safe
// base64 (no padding) — 43 chars.
func generateRawToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// portalSubjectPrefix identifies portal-identity subjects on reset tokens
// (the ptu_ TSID prefix).
var portalSubjectPrefix = tsid.PortalUser.Prefix() + "_"

// confirmPortalReset completes a portal invite/reset: password policy, hash,
// write, burn the token set. Portal identities have no 2FA (deferred) and no
// factor gate; the response carries the invite's validated redirect so the
// SPA chains the user straight back into the portal's login.
func (s *State) confirmPortalReset(w http.ResponseWriter, r *http.Request, t *passwordreset.Token, password string) {
	if s.PortalIdentities == nil {
		httperror.Write(w, usecase.Validation("INVALID_TOKEN", "Invalid or expired reset token."))
		return
	}
	ident, err := s.PortalIdentities.FindByID(r.Context(), t.PrincipalID)
	if err != nil {
		httperror.Write(w, usecase.Internal("REPO", "identity lookup failed", err))
		return
	}
	if ident == nil || ident.Status != portalidentity.StatusActive {
		httperror.Write(w, usecase.Validation("INVALID_TOKEN", "Invalid or expired reset token."))
		return
	}
	// Wrap the policy violation as a usecase Validation error — a bare
	// *passwordpolicy.Violation satisfies `error` but httperror.Write can't
	// classify it and would emit a generic 500 (the bug this comment pins:
	// name-in-password on the portal set-password page returned INTERNAL).
	if v := passwordpolicy.Validate(password, ident.Email, ident.Name); v != nil {
		httperror.Write(w, usecase.Validation(v.Code, v.Message))
		return
	}
	hash, err := passwordhash.Hash(password)
	if err != nil {
		httperror.Write(w, usecase.Internal("HASH", "could not hash the password", err))
		return
	}
	if err := s.PortalIdentities.SetPasswordHash(r.Context(), ident.ID, hash); err != nil {
		httperror.Write(w, usecase.Internal("REPO", "could not store the password", err))
		return
	}
	if err := s.Tokens.DeleteByPrincipalID(r.Context(), ident.ID); err != nil {
		slog.Warn("failed to clear consumed portal reset tokens", "identity", ident.ID, "err", err)
	}
	slog.Info("portal password set", "identity", ident.ID)
	// Same hygiene as the employee confirm path: the account holder learns
	// their credential changed. Best-effort, neutral portal framing.
	s.Notifier.PortalPasswordChanged(r.Context(), ident.Email)
	writeJSON(w, http.StatusOK, confirmResponse{
		Status:      "ok",
		Message:     "Password set successfully.",
		RedirectURI: t.RedirectURI,
		Portal:      true,
	})
}
