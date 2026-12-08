package oauthapi

import (
	"net/http"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/auth"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/auth/authservice"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/auth/grantstore"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/portalidentity"
	"github.com/flowcatalyst/flowcatalyst-go/internal/tsid"
)

// portalSubjectPrefix identifies portal-identity subjects on authorization
// codes (the ptu_ TSID prefix).
var portalSubjectPrefix = tsid.PortalUser.Prefix() + "_"

// redeemPortalCode completes the authorization_code grant for a PORTAL-plane
// subject. The identity must still exist and be ACTIVE, and — when the
// OAuth client fronts a portal app — still hold that app's grant (a
// suspension, offboarding or revocation between code issuance and
// redemption bites here). Token shapes: identity-only access token
// (authority-free, as every interactive login), id_token minted from the
// portal identity with an EMPTY roles claim plus the portal client/app
// claims, and never a refresh token.
func (s *State) redeemPortalCode(w http.ResponseWriter, r *http.Request, code *grantstore.AuthorizationCode, client *auth.OAuthClient) {
	if s.PortalIdentities == nil {
		writeOAuthError(w, http.StatusBadRequest, "invalid_grant", "Portal subjects are not supported")
		return
	}
	ident, err := s.PortalIdentities.FindByID(r.Context(), code.PrincipalID)
	if err != nil {
		writeOAuthError(w, http.StatusInternalServerError, "server_error", "")
		return
	}
	if ident == nil || ident.Status != portalidentity.StatusActive {
		writeOAuthError(w, http.StatusBadRequest, "invalid_grant", "Portal identity not found or suspended")
		return
	}

	portal := authservice.PortalIDClaims{ClientID: ident.ClientID}
	if s.PortalApps != nil {
		app, aerr := s.PortalApps.FindByOAuthClientID(r.Context(), client.ClientID)
		if aerr != nil {
			writeOAuthError(w, http.StatusInternalServerError, "server_error", "")
			return
		}
		if app != nil {
			if !app.Active || !ident.HasApp(app.ID) {
				writeOAuthError(w, http.StatusBadRequest, "invalid_grant", "Portal identity has no access to this portal")
				return
			}
			portal.AppID, portal.AppCode = app.ID, app.Code
		}
	}

	// The identity as a token subject, not as a principal: its id is a "ptu_"
	// id of its own kind and it never touches the principal store. sub = the
	// ptu_ id.
	//
	// UpdatedAt is the identity's own: the id_token's updated_at must
	// report a real profile change, not every login (a zero value would be
	// replaced with the mint time).
	synth := authservice.PortalSubject{
		ID:        ident.ID,
		Name:      ident.Name,
		Email:     ident.Email,
		UpdatedAt: ident.UpdatedAt,
	}
	// Client-bound, like every other interactive identity token: azp lets
	// /oauth/userinfo tell which relying party is asking.
	accessToken, err := s.Auth.GeneratePortalAccessToken(synth, client.ClientID, client.AccessTokenSignedResponseAlg)
	if err != nil {
		logUnavailableAccessTokenAlg(r.Context(), err, client.ClientID, client.AccessTokenSignedResponseAlg)
		writeOAuthError(w, http.StatusInternalServerError, "server_error", "")
		return
	}
	scope := ""
	if code.Scope != nil {
		scope = *code.Scope
	}
	var idToken *string
	if scopeHas(scope, "openid") {
		t, terr := s.Auth.GeneratePortalIDToken(synth, string(code.ClientID), code.Nonce, code.AuthTime, portal, client.IDTokenSignedResponseAlg)
		if terr != nil {
			logUnavailableIDTokenAlg(r.Context(), terr, client.ClientID, client.IDTokenSignedResponseAlg)
			writeOAuthError(w, http.StatusInternalServerError, "server_error", "")
			return
		}
		idToken = &t
	}

	writeToken(w, TokenResponse{
		AccessToken: accessToken,
		TokenType:   "Bearer",
		ExpiresIn:   s.Auth.AccessTokenTTLSecs(),
		IDToken:     idToken,
		Scope:       code.Scope,
	})
}
